//go:build integration

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aaronshaf/ger/internal/apperr"
	"github.com/aaronshaf/ger/internal/mcp"
)

type mcpSyncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (w *mcpSyncBuf) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.Write(p)
}

func (w *mcpSyncBuf) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.String()
}

func parseMCPResponsesByID(t *testing.T, raw string) map[int]map[string]any {
	t.Helper()
	out := make(map[int]map[string]any)
	for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var msg map[string]any
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			t.Fatalf("invalid MCP JSON line %q: %v", line, err)
		}
		idVal, ok := msg["id"].(float64)
		if !ok {
			continue
		}
		out[int(idVal)] = msg
	}
	return out
}

func requireMCPResultMap(t *testing.T, byID map[int]map[string]any, id int, label string) map[string]any {
	t.Helper()
	msg, ok := byID[id]
	if !ok {
		t.Fatalf("missing MCP response for id=%d (%s)", id, label)
	}
	if errObj, hasErr := msg["error"]; hasErr && errObj != nil {
		t.Fatalf("unexpected MCP error for id=%d (%s): %v", id, label, errObj)
	}
	res, ok := msg["result"].(map[string]any)
	if !ok {
		t.Fatalf("expected result object for id=%d (%s), got %T: %v", id, label, msg["result"], msg)
	}
	return res
}

func assertIntegrationJSONObject(t *testing.T, label, raw string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatalf("%s invalid JSON: %v\n%s", label, err, raw)
	}
	return m
}

// gerritAtLeast reports whether serverVersion is at least wantMajor.wantMinor
// (e.g. "3.11.2" -> 3.11, "3.6.8-rc1" -> 3.6).
func gerritAtLeast(version string, wantMajor, wantMinor int) bool {
	v := strings.TrimSpace(version)
	if v == "" {
		return false
	}
	parts := strings.SplitN(v, ".", 3)
	if len(parts) < 2 {
		return false
	}
	major, err := strconv.Atoi(parts[0])
	if err != nil {
		return false
	}
	minorStr := parts[1]
	for i, r := range minorStr {
		if r < '0' || r > '9' {
			minorStr = minorStr[:i]
			break
		}
	}
	minor, err := strconv.Atoi(minorStr)
	if err != nil {
		return false
	}
	if major != wantMajor {
		return major > wantMajor
	}
	return minor >= wantMinor
}

func TestLocalGerritFullAPIIntegration(t *testing.T) {
	g := requireLocalGerrit(t)
	setupIsolatedGerritConfig(t, g)

	workDir := t.TempDir()
	suffix := strconv.FormatInt(time.Now().UnixNano(), 10)
	project := "ger-fullapi-" + suffix

	rCfgVer := runCLI(t, workDir, "", "config", "version", "--json")
	rCfgVer.wantCode(t, apperr.ExitOK)
	cfgVerObj := assertIntegrationJSONObject(t, "config version", rCfgVer.stdout)
	serverVersion, _ := cfgVerObj["version"].(string)
	if serverVersion == "" || !strings.Contains(serverVersion, ".") {
		t.Fatalf("expected non-empty dotted Gerrit server version, got %q", serverVersion)
	}

	// 1. Generic `ger api` escape hatch (GET, PUT, query params, --json, --xml, --raw, --anonymous).
	t.Run("ger api escape hatch", func(t *testing.T) {

		rVer := runCLI(t, workDir, "", "api", "GET", "/config/server/version", "--json")
		rVer.wantCode(t, apperr.ExitOK)
		rVer.wantOut(t, serverVersion)

		rAnon := runCLI(t, workDir, "", "api", "/config/server/version", "--anonymous", "--raw")
		rAnon.wantCode(t, apperr.ExitOK)
		rAnon.wantOut(t, ")]}'", serverVersion)

		rXML := runCLI(t, workDir, "", "api", "/accounts/self", "--xml")
		rXML.wantCode(t, apperr.ExitOK)
		assertIntegrationXML(t, rXML.stdout)
		rXML.wantOut(t, "Administrator")
	})

	// 2. Access, Config, and Plugins admin APIs.
	t.Run("access config and plugins", func(t *testing.T) {
		rAcc := runCLI(t, workDir, "", "access", "--project", "All-Projects", "--json")
		rAcc.wantCode(t, apperr.ExitOK)
		assertIntegrationJSONObject(t, "access", rAcc.stdout)
		rAcc.wantOut(t, "All-Projects")

		rAccXML := runCLI(t, workDir, "", "access", "--project", "All-Projects", "--xml")
		rAccXML.wantCode(t, apperr.ExitOK)
		assertIntegrationXML(t, rAccXML.stdout)

		// Grant accessDatabase capability to Administrators on All-Projects so
		// `config check-consistency` runs live (and simultaneously test `projects access --set-json`).
		adminGrpData := gerritAdminAPI(t, g, http.MethodGet, "/a/groups/Administrators", "")
		var adminGrp struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(adminGrpData, &adminGrp); err != nil || adminGrp.ID == "" {
			t.Fatalf("failed to resolve Administrators group UUID: %v %s", err, string(adminGrpData))
		}
		grantAccessJSON := fmt.Sprintf(`{"add":{"GLOBAL_CAPABILITIES":{"permissions":{"accessDatabase":{"rules":{%q:{"action":"ALLOW"}}}}}}}`, adminGrp.ID)
		runCLI(t, workDir, "", "projects", "access", "All-Projects", "--set-json", grantAccessJSON, "--json").wantCode(t, apperr.ExitOK)

		for _, args := range [][]string{
			{"config", "version", "--json"},
			{"config", "info", "--json"},
			{"config", "info", "--xml"},
			{"config", "summary", "--json"},
			{"config", "summary", "--xml"},
			{"config", "caches", "--json"},
			{"config", "caches", "get", "projects", "--json"},
			{"config", "caches", "flush", "projects", "--json"},
			{"config", "tasks", "--json"},
			{"config", "top-menus", "--json"},
			{"config", "capabilities", "--json"},
			{"config", "check-consistency", "--accounts", "--external-ids", "--json"},
			{"config", "check-consistency", "--accounts", "--external-ids", "--xml"},
			{"config", "reload", "--json"},
			{"plugins", "--all", "--json"},
			{"plugins", "--all", "--xml"},
			{"plugins", "list", "--all", "--json"},
		} {
			r := runCLI(t, workDir, "", args...)
			r.wantCode(t, apperr.ExitOK)
			if args[len(args)-1] == "--xml" {
				assertIntegrationXML(t, r.stdout)
			} else {
				obj := assertIntegrationJSONObject(t, strings.Join(args, " "), r.stdout)
				if len(args) >= 2 && args[0] == "config" && args[1] == "summary" {
					if _, ok := obj["summary"].(map[string]any); !ok {
						t.Fatalf("config summary --json expected object summary, got %T: %s", obj["summary"], r.stdout)
					}
				}
			}
		}

		// Inspect one installed plugin status (Gerrit bundles core plugins like commit-message-length-validator).
		rPlugins := runCLI(t, workDir, "", "plugins", "--all", "--json")
		rPlugins.wantCode(t, apperr.ExitOK)
		var pResp struct {
			Plugins []struct {
				ID string `json:"id"`
			} `json:"plugins"`
		}
		if err := json.Unmarshal([]byte(rPlugins.stdout), &pResp); err != nil {
			t.Fatalf("plugins --all --json unmarshal failed: %v\n%s", err, rPlugins.stdout)
		}
		if len(pResp.Plugins) == 0 {
			t.Fatalf("expected at least one bundled plugin, got 0:\n%s", rPlugins.stdout)
		}
		pid := pResp.Plugins[0].ID
		runCLI(t, workDir, "", "plugins", "status", pid, "--json").wantCode(t, apperr.ExitOK)
	})

	// 3. Projects full API: create, get, description, parent, head, config, children, access,
	//    branches, tags, commits, dashboards, labels, submit-requirements, gc, index, stats.
	t.Run("projects branches tags commits labels and access", func(t *testing.T) {
		rCreate := runCLI(t, workDir, "", "projects", "create", project,
			"--description", "Full API integration project",
			"--empty-commit",
			"--json",
		)
		rCreate.wantCode(t, apperr.ExitOK)
		rCreate.wantOut(t, project)

		runCLI(t, workDir, "", "projects", "get", project, "--json").wantCode(t, apperr.ExitOK)
		rProjXML := runCLI(t, workDir, "", "projects", "get", project, "--xml")
		rProjXML.wantCode(t, apperr.ExitOK)
		assertIntegrationXML(t, rProjXML.stdout)

		runCLI(t, workDir, "", "projects", "description", project, "Updated description", "--json").wantCode(t, apperr.ExitOK)
		rDesc := runCLI(t, workDir, "", "projects", "description", project, "--json")
		rDesc.wantCode(t, apperr.ExitOK)
		rDesc.wantOut(t, "Updated description")

		rParent := runCLI(t, workDir, "", "projects", "parent", project, "--json")
		rParent.wantCode(t, apperr.ExitOK)
		rParent.wantOut(t, "All-Projects")

		rHead := runCLI(t, workDir, "", "projects", "head", project, "--json")
		rHead.wantCode(t, apperr.ExitOK)
		rHead.wantOut(t, "refs/heads/")

		runCLI(t, workDir, "", "projects", "config", project, "--json").wantCode(t, apperr.ExitOK)
		runCLI(t, workDir, "", "projects", "children", "All-Projects", "--json").wantCode(t, apperr.ExitOK)
		runCLI(t, workDir, "", "projects", "access", project, "--json").wantCode(t, apperr.ExitOK)
		rProjAccXML := runCLI(t, workDir, "", "projects", "access", project, "--xml")
		rProjAccXML.wantCode(t, apperr.ExitOK)
		assertIntegrationXML(t, rProjAccXML.stdout)
		runCLI(t, workDir, "", "projects", "access", project, "--check-account", "admin", "--ref", "refs/heads/master", "--permission", "read", "--json").wantCode(t, apperr.ExitOK)
		runCLI(t, workDir, "", "projects", "gc", project, "--json").wantCode(t, apperr.ExitOK)
		runCLI(t, workDir, "", "projects", "index", project, "--json").wantCode(t, apperr.ExitOK)
		runCLI(t, workDir, "", "projects", "index", project, "--async", "--json").wantCode(t, apperr.ExitOK)
		runCLI(t, workDir, "", "projects", "index", project, "--changes", "--json").wantCode(t, apperr.ExitOK)
		runCLI(t, workDir, "", "projects", "stats", project, "--json").wantCode(t, apperr.ExitOK)

		// Branches CRUD + reflog.
		runCLI(t, workDir, "", "projects", "branches", "create", project, "release", "--revision", "HEAD", "--json").wantCode(t, apperr.ExitOK)
		rBrList := runCLI(t, workDir, "", "projects", "branches", "list", project, "--json")
		rBrList.wantCode(t, apperr.ExitOK)
		rBrList.wantOut(t, "refs/heads/release")
		rBrGet := runCLI(t, workDir, "", "projects", "branches", "get", project, "release", "--json")
		rBrGet.wantCode(t, apperr.ExitOK)
		runCLI(t, workDir, "", "projects", "branches", "reflog", project, "release", "--json").wantCode(t, apperr.ExitOK)
		rReflogHuman := runCLI(t, workDir, "", "projects", "branches", "reflog", project, "release")
		rReflogHuman.wantCode(t, apperr.ExitOK)
		if strings.TrimSpace(rReflogHuman.stdout) == "" {
			t.Fatalf("expected non-empty human reflog output")
		}
		runCLI(t, workDir, "", "projects", "branches", "mergeable", project, "master", "--source", "release", "--json").wantCode(t, apperr.ExitOK)

		// Tags CRUD.
		runCLI(t, workDir, "", "projects", "tags", "create", project, "v0.1.0", "--revision", "HEAD", "-m", "initial tag", "--json").wantCode(t, apperr.ExitOK)
		rTags := runCLI(t, workDir, "", "projects", "tags", "list", project, "--json")
		rTags.wantCode(t, apperr.ExitOK)
		rTags.wantOut(t, "refs/tags/v0.1.0")
		runCLI(t, workDir, "", "projects", "tags", "get", project, "v0.1.0", "--json").wantCode(t, apperr.ExitOK)
		runCLI(t, workDir, "", "projects", "tags", "delete", project, "v0.1.0", "--json").wantCode(t, apperr.ExitOK)

		// Dashboards & Labels & Submit Requirements.
		runCLI(t, workDir, "", "projects", "dashboards", "list", project, "--json").wantCode(t, apperr.ExitOK)
		runCLI(t, workDir, "", "projects", "labels", "list", project, "--inherited", "--json").wantCode(t, apperr.ExitOK)
		runCLI(t, workDir, "", "projects", "labels", "create", project, "QA-Verified",
			"--input", `{"values":{"-1":"Fails QA"," 0":"No score","+1":"Passes QA"},"function":"NoBlock"}`,
			"--json",
		).wantCode(t, apperr.ExitOK)
		runCLI(t, workDir, "", "projects", "labels", "set", project, "QA-Verified",
			"--input", `{"values":{"-1":"Fails QA"," 0":"No score","+1":"Verified by QA"},"function":"NoBlock"}`,
			"--json",
		).wantCode(t, apperr.ExitOK)
		rLabelXML := runCLI(t, workDir, "", "projects", "labels", "get", project, "QA-Verified", "--xml")
		rLabelXML.wantCode(t, apperr.ExitOK)
		assertIntegrationXML(t, rLabelXML.stdout)
		runCLI(t, workDir, "", "projects", "labels", "delete", project, "QA-Verified", "--json").wantCode(t, apperr.ExitOK)
		if gerritAtLeast(serverVersion, 3, 8) {
			runCLI(t, workDir, "", "projects", "submit-requirements", "list", project, "--inherited", "--json").wantCode(t, apperr.ExitOK)
			runCLI(t, workDir, "", "projects", "submit-requirements", "create", project, "QA-Gate",
				"--input", `{"name":"QA-Gate","description":"QA gate","submittability_expression":"label:Code-Review=MAX","allow_override_in_child_projects":true}`,
				"--json",
			).wantCode(t, apperr.ExitOK)
			rSRGetXML := runCLI(t, workDir, "", "projects", "submit-requirements", "get", project, "QA-Gate", "--xml")
			rSRGetXML.wantCode(t, apperr.ExitOK)
			assertIntegrationXML(t, rSRGetXML.stdout)
			runCLI(t, workDir, "", "projects", "submit-requirements", "set", project, "QA-Gate",
				"--input", `{"name":"QA-Gate","description":"Updated QA gate","submittability_expression":"label:Code-Review=MAX","allow_override_in_child_projects":false}`,
				"--json",
			).wantCode(t, apperr.ExitOK)
			runCLI(t, workDir, "", "projects", "submit-requirements", "delete", project, "QA-Gate", "--json").wantCode(t, apperr.ExitOK)
		} else {
			// /submit_requirements REST endpoint was introduced in Gerrit 3.8; accept 404 on 3.6.x.
			rSR := runCLI(t, workDir, "", "projects", "submit-requirements", "list", project, "--inherited", "--json")
			if rSR.code != apperr.ExitOK && rSR.code != apperr.ExitNotFound {
				t.Fatalf("projects submit-requirements unexpected exit %d: %s %s", rSR.code, rSR.stdout, rSR.stderr)
			}
		}
	})

	// 4. Groups CRUD + members + subgroups + audit log + index.
	t.Run("groups full admin API", func(t *testing.T) {
		groupName := "ger-team-" + suffix
		subGroupName := "ger-sub-" + suffix

		rGrp := runCLI(t, workDir, "", "groups", "create", groupName, "--description", "Integration group", "--visible-to-all", "--json")
		rGrp.wantCode(t, apperr.ExitOK)
		rGrp.wantOut(t, groupName)

		runCLI(t, workDir, "", "groups", "create", subGroupName, "--json").wantCode(t, apperr.ExitOK)
		runCLI(t, workDir, "", "groups", "description", groupName, "Updated group desc", "--json").wantCode(t, apperr.ExitOK)
		rDesc := runCLI(t, workDir, "", "groups", "description", groupName, "--json")
		rDesc.wantCode(t, apperr.ExitOK)
		rDesc.wantOut(t, "Updated group desc")

		runCLI(t, workDir, "", "groups", "owner", groupName, "--json").wantCode(t, apperr.ExitOK)
		runCLI(t, workDir, "", "groups", "options", groupName, "--json").wantCode(t, apperr.ExitOK)
		runCLI(t, workDir, "", "groups", "options", groupName, "--visible-to-all=false", "--json").wantCode(t, apperr.ExitOK)

		runCLI(t, workDir, "", "groups", "add-members", groupName, g.reviewer, "--json").wantCode(t, apperr.ExitOK)
		runCLI(t, workDir, "", "groups", "remove-members", groupName, g.reviewer, "--json").wantCode(t, apperr.ExitOK)

		runCLI(t, workDir, "", "groups", "add-subgroups", groupName, subGroupName, "--json").wantCode(t, apperr.ExitOK)
		rSubs := runCLI(t, workDir, "", "groups", "subgroups", groupName, "--json")
		rSubs.wantCode(t, apperr.ExitOK)
		rSubs.wantOut(t, subGroupName)
		runCLI(t, workDir, "", "groups", "remove-subgroups", groupName, subGroupName, "--json").wantCode(t, apperr.ExitOK)

		runCLI(t, workDir, "", "groups", "audit-log", groupName, "--json").wantCode(t, apperr.ExitOK)
		rAuditXML := runCLI(t, workDir, "", "groups", "audit-log", groupName, "--xml")
		rAuditXML.wantCode(t, apperr.ExitOK)
		assertIntegrationXML(t, rAuditXML.stdout)
		runCLI(t, workDir, "", "groups", "index", groupName, "--json").wantCode(t, apperr.ExitOK)

		renamed := groupName + "-renamed"
		runCLI(t, workDir, "", "groups", "rename", groupName, renamed, "--json").wantCode(t, apperr.ExitOK)
	})

	// 5. Accounts full API (search, get, create, name, status, emails, prefs, watched, capabilities, groups, active, external-ids, index).
	t.Run("accounts full API", func(t *testing.T) {
		newUser := "carol" + suffix[len(suffix)-6:]
		rNewUser := runCLI(t, workDir, "", "accounts", "create", newUser, "--name", "Carol Tester", "--email", newUser+"@example.com", "--json")
		rNewUser.wantCode(t, apperr.ExitOK)
		var createdAcct struct {
			Result struct {
				AccountID int `json:"_account_id"`
			} `json:"result"`
		}
		if err := json.Unmarshal([]byte(rNewUser.stdout), &createdAcct); err != nil || createdAcct.Result.AccountID <= 0 {
			t.Fatalf("expected _account_id in accounts create output: %v\n%s", err, rNewUser.stdout)
		}
		newUserID := strconv.Itoa(createdAcct.Result.AccountID)

		rSearch := runCLI(t, workDir, "", "accounts", "search", newUser, "--details", "--json")
		rSearch.wantCode(t, apperr.ExitOK)
		rSearch.wantOut(t, "Carol Tester")

		runCLI(t, workDir, "", "accounts", "get", newUser, "--detail", "--json").wantCode(t, apperr.ExitOK)
		rAcctXML := runCLI(t, workDir, "", "accounts", "get", newUser, "--detail", "--xml")
		rAcctXML.wantCode(t, apperr.ExitOK)
		assertIntegrationXML(t, rAcctXML.stdout)
		runCLI(t, workDir, "", "accounts", "name", newUser, "--set", "Carol Updated", "--json").wantCode(t, apperr.ExitOK)
		rName := runCLI(t, workDir, "", "accounts", "name", newUser, "--json")
		rName.wantCode(t, apperr.ExitOK)
		rName.wantOut(t, "Carol Updated")

		runCLI(t, workDir, "", "accounts", "status", newUser, "--set", "In Integration", "--json").wantCode(t, apperr.ExitOK)
		rSt := runCLI(t, workDir, "", "accounts", "status", newUser, "--json")
		rSt.wantCode(t, apperr.ExitOK)
		rSt.wantOut(t, "In Integration")

		runCLI(t, workDir, "", "accounts", "emails", newUser, "--json").wantCode(t, apperr.ExitOK)
		runCLI(t, workDir, "", "accounts", "emails", "add", newUser+"-alt@example.com", newUser, "--no-confirm", "--json").wantCode(t, apperr.ExitOK)
		runCLI(t, workDir, "", "accounts", "emails", "prefer", newUser+"-alt@example.com", newUser, "--json").wantCode(t, apperr.ExitOK)
		runCLI(t, workDir, "", "accounts", "emails", "delete", newUser+"@example.com", newUser, "--json").wantCode(t, apperr.ExitOK)

		runCLI(t, workDir, "", "accounts", "ssh-keys", newUser, "--json").wantCode(t, apperr.ExitOK)
		// GPG keys return 404 when receive.enableSignedPush is disabled on the server.
		rGPG := runCLI(t, workDir, "", "accounts", "gpg-keys", newUser, "--json")
		if rGPG.code != apperr.ExitOK && rGPG.code != apperr.ExitNotFound {
			t.Fatalf("accounts gpg-keys unexpected exit %d: %s %s", rGPG.code, rGPG.stdout, rGPG.stderr)
		}
		runCLI(t, workDir, "", "accounts", "prefs", newUser, "--json").wantCode(t, apperr.ExitOK)
		runCLI(t, workDir, "", "accounts", "diff-prefs", newUser, "--json").wantCode(t, apperr.ExitOK)
		runCLI(t, workDir, "", "accounts", "edit-prefs", newUser, "--json").wantCode(t, apperr.ExitOK)

		watchJSON := fmt.Sprintf(`[{"project":%q,"notify_new_changes":true}]`, project)
		runCLI(t, workDir, "", "accounts", "watched", newUser, "--set-json", watchJSON, "--json").wantCode(t, apperr.ExitOK)
		rWatch := runCLI(t, workDir, "", "accounts", "watched", newUser, "--json")
		rWatch.wantCode(t, apperr.ExitOK)
		rWatch.wantOut(t, project)
		runCLI(t, workDir, "", "accounts", "watched", newUser, "--delete-json", watchJSON, "--json").wantCode(t, apperr.ExitOK)

		runCLI(t, workDir, "", "accounts", "capabilities", "self", "--json").wantCode(t, apperr.ExitOK)
		runCLI(t, workDir, "", "accounts", "groups", "self", "--json").wantCode(t, apperr.ExitOK)
		runCLI(t, workDir, "", "accounts", "active", newUser, "--json").wantCode(t, apperr.ExitOK)
		runCLI(t, workDir, "", "accounts", "active", newUser, "--disable", "--json").wantCode(t, apperr.ExitOK)
		// Gerrit requires numeric account ID to address an inactive account.
		runCLI(t, workDir, "", "accounts", "active", newUserID, "--enable", "--json").wantCode(t, apperr.ExitOK)
		runCLI(t, workDir, "", "accounts", "external-ids", newUser, "--json").wantCode(t, apperr.ExitOK)
		runCLI(t, workDir, "", "accounts", "http-password", newUser, "--generate", "--json").wantCode(t, apperr.ExitOK)
		runCLI(t, workDir, "", "accounts", "http-password", newUser, "--delete", "--json").wantCode(t, apperr.ExitOK)
		runCLI(t, workDir, "", "accounts", "index", newUser, "--json").wantCode(t, apperr.ExitOK)
	})

	// 6. Extended Changes API: create-change, commit-msg, edit (put/show/cat/rename/message/publish/delete),
	//    blame, messages, votes list/delete, actions, description, ignore, mark-reviewed, assignee,
	//    check, index, stars, archive, submit -> included-in, commits API, and delete-change!
	t.Run("changes ext edits blame votes messages stars and delete", func(t *testing.T) {
		rCreateCh := runCLI(t, workDir, "", "create-change",
			"--project", project,
			"--branch", "master",
			"--subject", "feat: server-created change",
			"--json",
		)
		rCreateCh.wantCode(t, apperr.ExitOK)
		var chPayload struct {
			ChangeNumber int `json:"change_number"`
		}
		if err := json.Unmarshal([]byte(rCreateCh.stdout), &chPayload); err != nil || chPayload.ChangeNumber <= 0 {
			t.Fatalf("unexpected create-change output: %v\n%s", err, rCreateCh.stdout)
		}
		chNum := strconv.Itoa(chPayload.ChangeNumber)

		// Change Edits workflow: put file -> show -> cat -> rename -> message -> publish (creates PS2!).
		fileBody := "package fullapi\n\nfunc Hello() string { return \"world\" }\n"
		runCLI(t, workDir, "", "edit", "put", chNum, "hello.go", "--data", fileBody, "--json").wantCode(t, apperr.ExitOK)
		rEditShow := runCLI(t, workDir, "", "edit", "show", chNum, "--json")
		rEditShow.wantCode(t, apperr.ExitOK)
		rEditShow.wantOut(t, "hello.go")

		rEditCat := runCLI(t, workDir, "", "edit", "cat", chNum, "hello.go")
		rEditCat.wantCode(t, apperr.ExitOK)
		if rEditCat.stdout != fileBody {
			t.Errorf("edit cat got %q, want %q", rEditCat.stdout, fileBody)
		}

		runCLI(t, workDir, "", "edit", "rename", chNum, "hello.go", "greet.go", "--json").wantCode(t, apperr.ExitOK)
		runCLI(t, workDir, "", "edit", "message", chNum, "--json").wantCode(t, apperr.ExitOK)
		runCLI(t, workDir, "", "edit", "publish", chNum, "--json").wantCode(t, apperr.ExitOK)

		// Start a second edit and delete it cleanly.
		runCLI(t, workDir, "", "edit", "put", chNum, "temp.txt", "--data", "scratch\n", "--json").wantCode(t, apperr.ExitOK)
		runCLI(t, workDir, "", "edit", "delete-file", chNum, "temp.txt", "--json").wantCode(t, apperr.ExitOK)
		runCLI(t, workDir, "", "edit", "delete", chNum, "--json").wantCode(t, apperr.ExitOK)

		// Commit message, patchset description, actions, blame, messages, check, index, pure-revert.
		runCLI(t, workDir, "", "commit-msg", chNum, "--json").wantCode(t, apperr.ExitOK)
		runCLI(t, workDir, "", "bugs", chNum, "--json").wantCode(t, apperr.ExitOK)
		rCMXML := runCLI(t, workDir, "", "commit-msg", chNum, "--xml")
		rCMXML.wantCode(t, apperr.ExitOK)
		assertIntegrationXML(t, rCMXML.stdout)
		runCLI(t, workDir, "", "description", chNum, "--set", "added greet.go", "--json").wantCode(t, apperr.ExitOK)
		rDesc := runCLI(t, workDir, "", "description", chNum, "--json")
		rDesc.wantCode(t, apperr.ExitOK)
		rDesc.wantOut(t, "added greet.go")

		runCLI(t, workDir, "", "actions", chNum, "--patchset", "2", "--json").wantCode(t, apperr.ExitOK)
		runCLI(t, workDir, "", "blame", chNum, "greet.go", "--json").wantCode(t, apperr.ExitOK)
		rBlameXML := runCLI(t, workDir, "", "blame", chNum, "greet.go", "--xml")
		rBlameXML.wantCode(t, apperr.ExitOK)
		assertIntegrationXML(t, rBlameXML.stdout)
		runCLI(t, workDir, "", "messages", chNum, "--json").wantCode(t, apperr.ExitOK)
		rMsgsXML := runCLI(t, workDir, "", "messages", chNum, "--xml")
		rMsgsXML.wantCode(t, apperr.ExitOK)
		assertIntegrationXML(t, rMsgsXML.stdout)
		runCLI(t, workDir, "", "merge-list", chNum, "--links", "--json").wantCode(t, apperr.ExitOK)
		runCLI(t, workDir, "", "check", chNum, "--json").wantCode(t, apperr.ExitOK)
		runCLI(t, workDir, "", "index", chNum, "--json").wantCode(t, apperr.ExitOK)

		// Ignore / unignore and mark-reviewed / unreviewed must run as a non-owner ("bob").
		if g.reviewerPass != "" {
			t.Run("non-owner ignore and mark-reviewed", func(t *testing.T) {
				t.Setenv("GER_CONFIG_DIR", t.TempDir())
				t.Setenv("GERRIT_HOST", g.host)
				t.Setenv("GERRIT_USERNAME", g.reviewer)
				t.Setenv("GERRIT_PASSWORD", g.reviewerPass)

				// Change-level /ignore was removed in Gerrit 3.7+.
				rIgn := runCLI(t, workDir, "", "ignore", chNum, "--json")
				if gerritAtLeast(serverVersion, 3, 7) {
					if rIgn.code != apperr.ExitOK && rIgn.code != apperr.ExitNotFound {
						t.Fatalf("ignore unexpected exit %d: %s %s", rIgn.code, rIgn.stdout, rIgn.stderr)
					}
					rUnign := runCLI(t, workDir, "", "ignore", chNum, "--unignore", "--json")
					if rUnign.code != apperr.ExitOK && rUnign.code != apperr.ExitNotFound {
						t.Fatalf("ignore --unignore unexpected exit %d: %s %s", rUnign.code, rUnign.stdout, rUnign.stderr)
					}
				} else {
					rIgn.wantCode(t, apperr.ExitOK)
					runCLI(t, workDir, "", "ignore", chNum, "--unignore", "--json").wantCode(t, apperr.ExitOK)
				}
				// Change-level /reviewed was removed in Gerrit 3.6 in favor of Attention Set; accept 404.
				rRev := runCLI(t, workDir, "", "mark-reviewed", chNum, "--json")
				if rRev.code != apperr.ExitOK && rRev.code != apperr.ExitNotFound {
					t.Fatalf("mark-reviewed unexpected exit %d: %s %s", rRev.code, rRev.stdout, rRev.stderr)
				}
				rUnrev := runCLI(t, workDir, "", "mark-reviewed", chNum, "--unreviewed", "--json")
				if rUnrev.code != apperr.ExitOK && rUnrev.code != apperr.ExitNotFound {
					t.Fatalf("mark-reviewed --unreviewed unexpected exit %d: %s %s", rUnrev.code, rUnrev.stdout, rUnrev.stderr)
				}
			})
		}

		runCLI(t, workDir, "", "accounts", "stars", "add", chNum, "--json").wantCode(t, apperr.ExitOK)
		rStars := runCLI(t, workDir, "", "accounts", "stars", "--json")
		rStars.wantCode(t, apperr.ExitOK)
		rStars.wantOut(t, "feat: server-created change")
		runCLI(t, workDir, "", "accounts", "stars", "remove", chNum, "--json").wantCode(t, apperr.ExitOK)

		// /assignee was removed in Gerrit 3.7+ in favor of Attention Set.
		if gerritAtLeast(serverVersion, 3, 7) {
			rAsgn := runCLI(t, workDir, "", "assignee", chNum, "--set", g.reviewer, "--json")
			if rAsgn.code != apperr.ExitOK && rAsgn.code != apperr.ExitNotFound {
				t.Fatalf("assignee --set unexpected exit %d: %s %s", rAsgn.code, rAsgn.stdout, rAsgn.stderr)
			}
		} else {
			runCLI(t, workDir, "", "assignee", chNum, "--set", g.reviewer, "--json").wantCode(t, apperr.ExitOK)
			rAsgn := runCLI(t, workDir, "", "assignee", chNum, "--json")
			rAsgn.wantCode(t, apperr.ExitOK)
			rAsgn.wantOut(t, "Bob Reviewer")
			runCLI(t, workDir, "", "assignee", chNum, "--delete", "--json").wantCode(t, apperr.ExitOK)
		}

		// Votes list & delete (both bodyless DELETE and POST /delete with --notify).
		runCLI(t, workDir, "", "vote", chNum, "--code-review", "+1", "--json").wantCode(t, apperr.ExitOK)
		rVotes := runCLI(t, workDir, "", "votes", chNum, "admin", "--json")
		rVotes.wantCode(t, apperr.ExitOK)
		rVotes.wantOut(t, "Code-Review")
		rVotesXML := runCLI(t, workDir, "", "votes", chNum, "admin", "--xml")
		rVotesXML.wantCode(t, apperr.ExitOK)
		assertIntegrationXML(t, rVotesXML.stdout)
		runCLI(t, workDir, "", "votes", "delete", chNum, "admin", "Code-Review", "--notify", "none", "--json").wantCode(t, apperr.ExitOK)
		runCLI(t, workDir, "", "vote", chNum, "--code-review", "+1", "--json").wantCode(t, apperr.ExitOK)
		runCLI(t, workDir, "", "votes", "delete", chNum, "admin", "Code-Review", "--json").wantCode(t, apperr.ExitOK)

		// Revision archive written to file.
		arcPath := filepath.Join(t.TempDir(), "rev.tgz")
		runCLI(t, workDir, "", "archive", chNum, "--format", "tgz", "-o", arcPath, "--json").wantCode(t, apperr.ExitOK)
		info, err := os.Stat(arcPath)
		if err != nil || info.Size() == 0 {
			t.Fatalf("expected non-empty archive at %s: err=%v", arcPath, err)
		}

		// Approve & submit -> verify `included-in` + `projects commits` + `projects branches cat`!
		runCLI(t, workDir, "", "vote", chNum, "--code-review", "+2", "--json").wantCode(t, apperr.ExitOK)
		runCLI(t, workDir, "", "submit", chNum, "--json").wantCode(t, apperr.ExitOK)

		rIncIn := runCLI(t, workDir, "", "included-in", chNum, "--json")
		rIncIn.wantCode(t, apperr.ExitOK)
		rIncIn.wantOut(t, "master")
		rIncXML := runCLI(t, workDir, "", "included-in", chNum, "--xml")
		rIncXML.wantCode(t, apperr.ExitOK)
		assertIntegrationXML(t, rIncXML.stdout)

		// Revert the merged change and verify `ger pure-revert` returns true!
		rRev := runCLI(t, workDir, "", "revert", chNum, "-m", "pure revert check", "--json")
		rRev.wantCode(t, apperr.ExitOK)
		var revObj struct {
			RevertNumber int `json:"revert_number"`
		}
		if err := json.Unmarshal([]byte(rRev.stdout), &revObj); err != nil || revObj.RevertNumber <= 0 {
			t.Fatalf("unexpected revert output: %v\n%s", err, rRev.stdout)
		}
		rPure := runCLI(t, workDir, "", "pure-revert", strconv.Itoa(revObj.RevertNumber), "--json")
		rPure.wantCode(t, apperr.ExitOK)
		rPure.wantOut(t, `"is_pure_revert": true`)

		// Check branch file content and commit endpoints on the merged commit.
		rBrCat := runCLI(t, workDir, "", "projects", "branches", "cat", project, "master", "greet.go")
		rBrCat.wantCode(t, apperr.ExitOK)
		if rBrCat.stdout != fileBody {
			t.Errorf("branches cat got %q, want %q", rBrCat.stdout, fileBody)
		}

		brData := gerritAdminAPI(t, g, http.MethodGet, "/a/projects/"+project+"/branches/master", "")
		var brInfo struct {
			Revision string `json:"revision"`
		}
		if err := json.Unmarshal(brData, &brInfo); err != nil || brInfo.Revision == "" {
			t.Fatalf("failed to parse master revision: %v %s", err, string(brData))
		}
		runCLI(t, workDir, "", "projects", "commits", "get", project, brInfo.Revision, "--json").wantCode(t, apperr.ExitOK)
		runCLI(t, workDir, "", "projects", "commits", "in", project, brInfo.Revision, "--json").wantCode(t, apperr.ExitOK)
		runCLI(t, workDir, "", "projects", "commits", "files", project, brInfo.Revision, "--json").wantCode(t, apperr.ExitOK)
		rComCat := runCLI(t, workDir, "", "projects", "commits", "cat", project, brInfo.Revision, "greet.go")
		rComCat.wantCode(t, apperr.ExitOK)
		if rComCat.stdout != fileBody {
			t.Errorf("commits cat got %q, want %q", rComCat.stdout, fileBody)
		}
		runCLI(t, workDir, "", "projects", "commits", "cherry-pick", project, brInfo.Revision, "--branch", "release", "--json").wantCode(t, apperr.ExitOK)

		// Create a throwaway change and delete it via `ger delete-change`.
		rTmp := runCLI(t, workDir, "", "create-change", "--project", project, "--branch", "master", "--subject", "chore: throwaway", "--json")
		rTmp.wantCode(t, apperr.ExitOK)
		var tmpPayload struct {
			ChangeNumber int `json:"change_number"`
		}
		if err := json.Unmarshal([]byte(rTmp.stdout), &tmpPayload); err != nil || tmpPayload.ChangeNumber <= 0 {
			t.Fatalf("unexpected throwaway create-change output: %v\n%s", err, rTmp.stdout)
		}
		runCLI(t, workDir, "", "delete-change", strconv.Itoa(tmpPayload.ChangeNumber), "--json").wantCode(t, apperr.ExitOK)
	})

	// 7. Built-in `ger mcp` stdio server live against real local Gerrit.
	t.Run("ger mcp stdio server", func(t *testing.T) {
		rCreateMCP := runCLI(t, workDir, "", "create-change",
			"--project", project,
			"--branch", "master",
			"--subject", "feat: mcp live integration change",
			"--json",
		)
		rCreateMCP.wantCode(t, apperr.ExitOK)
		var mcpChPayload struct {
			ChangeNumber int `json:"change_number"`
		}
		if err := json.Unmarshal([]byte(rCreateMCP.stdout), &mcpChPayload); err != nil || mcpChPayload.ChangeNumber <= 0 {
			t.Fatalf("unexpected create-change output: %v\n%s", err, rCreateMCP.stdout)
		}
		mcpChNum := strconv.Itoa(mcpChPayload.ChangeNumber)
		mcpFileBody := "package fullapi\n\nfunc MCPLive() string { return \"ok\" }\n"
		runCLI(t, workDir, "", "edit", "put", mcpChNum, "mcp_live.go", "--data", mcpFileBody, "--json").wantCode(t, apperr.ExitOK)
		runCLI(t, workDir, "", "edit", "publish", mcpChNum, "--json").wantCode(t, apperr.ExitOK)

		mcpInput1 := strings.Join([]string{
			`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2026-07-28"}}`,
			`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
			`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
			`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"gerrit_api","arguments":{"method":"GET","path":"/config/server/version"}}}`,
			`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"gerrit_search","arguments":{"query":"is:open","limit":10}}}`,
			`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"gerrit_show","arguments":{"change_id":"` + mcpChNum + `","no_diff":true}}}`,
			`{"jsonrpc":"2.0","id":6,"method":"resources/list"}`,
			`{"jsonrpc":"2.0","id":7,"method":"resources/templates/list"}`,
			`{"jsonrpc":"2.0","id":8,"method":"resources/read","params":{"uri":"gerrit://schema/types.d.ts"}}`,
			`{"jsonrpc":"2.0","id":9,"method":"resources/read","params":{"uri":"gerrit://schema/tools.json"}}`,
			`{"jsonrpc":"2.0","id":10,"method":"resources/read","params":{"uri":"gerrit://changes/` + mcpChNum + `"}}`,
			`{"jsonrpc":"2.0","id":11,"method":"resources/read","params":{"uri":"gerrit://changes/` + mcpChNum + `/comments"}}`,
			`{"jsonrpc":"2.0","id":12,"method":"resources/read","params":{"uri":"gerrit://changes/` + mcpChNum + `/files"}}`,
			`{"jsonrpc":"2.0","id":13,"method":"prompts/list"}`,
			`{"jsonrpc":"2.0","id":14,"method":"prompts/get","params":{"name":"review-change","arguments":{"change_id":"` + mcpChNum + `"}}}`,
			`{"jsonrpc":"2.0","id":15,"method":"events/list"}`,
			`{"jsonrpc":"2.0","id":16,"method":"events/poll","params":{"name":"gerrit.comment.created","arguments":{"change_id":"` + mcpChNum + `"}}}`,
		}, "\n") + "\n"
		rMCP := runCLI(t, workDir, mcpInput1, "mcp")
		rMCP.wantCode(t, apperr.ExitOK)

		byID := parseMCPResponsesByID(t, rMCP.stdout)
		if len(byID) != 16 {
			t.Fatalf("expected 16 MCP responses, got %d:\n%s", len(byID), rMCP.stdout)
		}

		// initialize capabilities
		initRes := requireMCPResultMap(t, byID, 1, "initialize")
		if initRes["protocolVersion"] != "2026-07-28" {
			t.Fatalf("expected protocolVersion 2026-07-28, got %v", initRes["protocolVersion"])
		}
		caps, _ := initRes["capabilities"].(map[string]any)
		resCap, _ := caps["resources"].(map[string]any)
		if subscribe, _ := resCap["subscribe"].(bool); !subscribe {
			t.Fatalf("expected capabilities.resources.subscribe == true, got %v", caps["resources"])
		}
		if _, ok := caps["prompts"].(map[string]any); !ok {
			t.Fatalf("expected capabilities.prompts, got %v", caps["prompts"])
		}
		if _, ok := caps["logging"].(map[string]any); !ok {
			t.Fatalf("expected capabilities.logging, got %v", caps["logging"])
		}
		exts, _ := caps["extensions"].(map[string]any)
		if _, ok := exts["io.modelcontextprotocol/events"]; !ok {
			t.Fatalf("expected io.modelcontextprotocol/events capability, got %v", exts)
		}

		// tools/list: 11 tools including gerrit_profiles, each with non-empty outputSchema
		toolsRes := requireMCPResultMap(t, byID, 2, "tools/list")
		toolsList, _ := toolsRes["tools"].([]any)
		if len(toolsList) != 13 {
			t.Fatalf("expected 13 tools, got %d", len(toolsList))
		}
		seenTools := make(map[string]bool, len(toolsList))
		for _, item := range toolsList {
			toolMap, _ := item.(map[string]any)
			name, _ := toolMap["name"].(string)
			seenTools[name] = true
			outSchema, _ := toolMap["outputSchema"].(map[string]any)
			props, _ := outSchema["properties"].(map[string]any)
			if len(outSchema) == 0 || len(props) == 0 {
				t.Fatalf("tool %q missing non-empty outputSchema: %v", name, toolMap["outputSchema"])
			}
		}
		for _, wantTool := range []string{"gerrit_show", "gerrit_api", "gerrit_profiles"} {
			if !seenTools[wantTool] {
				t.Fatalf("tools/list missing %q: %v", wantTool, seenTools)
			}
		}

		// tools/call: gerrit_api, gerrit_search, gerrit_show
		apiRes := requireMCPResultMap(t, byID, 3, "gerrit_api")
		if isErr, _ := apiRes["isError"].(bool); isErr {
			t.Fatalf("gerrit_api returned isError=true: %v", apiRes)
		}
		apiContent, _ := apiRes["content"].([]any)
		if len(apiContent) == 0 || !strings.Contains(fmt.Sprint(apiContent[0]), serverVersion) {
			t.Fatalf("expected server version %q in gerrit_api result: %v", serverVersion, apiRes)
		}

		searchRes := requireMCPResultMap(t, byID, 4, "gerrit_search")
		if isErr, _ := searchRes["isError"].(bool); isErr {
			t.Fatalf("gerrit_search returned isError=true: %v", searchRes)
		}
		searchSC, _ := searchRes["structuredContent"].(map[string]any)
		if searchSC["status"] != "success" {
			t.Fatalf("expected gerrit_search structuredContent.status == success, got %v", searchSC)
		}
		if changes, _ := searchSC["changes"].([]any); len(changes) == 0 {
			t.Fatalf("expected at least 1 open change from gerrit_search is:open, got %v", searchSC)
		}

		showRes := requireMCPResultMap(t, byID, 5, "gerrit_show")
		if isErr, _ := showRes["isError"].(bool); isErr {
			t.Fatalf("gerrit_show returned isError=true: %v", showRes)
		}
		showSC, _ := showRes["structuredContent"].(map[string]any)
		if showSC["status"] != "success" {
			t.Fatalf("expected gerrit_show structuredContent.status == success, got %v", showSC)
		}
		showChange, _ := showSC["change"].(map[string]any)
		if num, _ := showChange["number"].(float64); int(num) != mcpChPayload.ChangeNumber {
			t.Fatalf("expected gerrit_show change number %d, got %v", mcpChPayload.ChangeNumber, showChange["number"])
		}

		// resources/list & resources/templates/list
		resList := requireMCPResultMap(t, byID, 6, "resources/list")
		staticResSlice, _ := resList["resources"].([]any)
		seenStaticURIs := make(map[string]bool, len(staticResSlice))
		for _, item := range staticResSlice {
			m, _ := item.(map[string]any)
			u, _ := m["uri"].(string)
			seenStaticURIs[u] = true
		}
		for _, wantURI := range []string{
			"gerrit://schema/types.d.ts",
			"gerrit://schema/tools.json",
			"gerrit://mine",
			"gerrit://incoming",
			"gerrit://profiles",
		} {
			if !seenStaticURIs[wantURI] {
				t.Fatalf("resources/list missing %q: %v", wantURI, seenStaticURIs)
			}
		}

		tmplList := requireMCPResultMap(t, byID, 7, "resources/templates/list")
		tmplSlice, _ := tmplList["resourceTemplates"].([]any)
		seenTmpls := make(map[string]bool, len(tmplSlice))
		for _, item := range tmplSlice {
			m, _ := item.(map[string]any)
			u, _ := m["uriTemplate"].(string)
			seenTmpls[u] = true
		}
		for _, wantTmpl := range []string{
			"gerrit://changes/{change_id}",
			"gerrit://changes/{change_id}/comments",
			"gerrit://changes/{change_id}/files",
		} {
			if !seenTmpls[wantTmpl] {
				t.Fatalf("resources/templates/list missing %q: %v", wantTmpl, seenTmpls)
			}
		}

		// resources/read
		readResourceText := func(id int, label string) string {
			res := requireMCPResultMap(t, byID, id, label)
			contents, _ := res["contents"].([]any)
			if len(contents) == 0 {
				t.Fatalf("empty contents for %s: %v", label, res)
			}
			c0, _ := contents[0].(map[string]any)
			txt, _ := c0["text"].(string)
			return txt
		}
		typesText := readResourceText(8, "resources/read types.d.ts")
		if !strings.Contains(typesText, "declare namespace gerrit") || !strings.Contains(typesText, "Promise<GerritShowResult>") {
			t.Fatalf("unexpected types.d.ts content:\n%s", typesText)
		}
		toolsCatalogText := readResourceText(9, "resources/read tools.json")
		if !strings.Contains(toolsCatalogText, `"eventTypes"`) {
			t.Fatalf("expected eventTypes in tools.json:\n%s", toolsCatalogText)
		}
		assertIntegrationJSONObject(t, "tools.json", toolsCatalogText)

		changeResText := readResourceText(10, "resources/read change")
		changeResObj := assertIntegrationJSONObject(t, "change resource", changeResText)
		if changeResObj["status"] != "success" || !strings.Contains(changeResText, "feat: mcp live integration change") {
			t.Fatalf("unexpected change resource content:\n%s", changeResText)
		}
		commentsResText := readResourceText(11, "resources/read comments")
		commentsResObj := assertIntegrationJSONObject(t, "comments resource", commentsResText)
		if commentsResObj["status"] != "success" {
			t.Fatalf("unexpected comments resource content:\n%s", commentsResText)
		}
		filesResText := readResourceText(12, "resources/read files")
		filesResObj := assertIntegrationJSONObject(t, "files resource", filesResText)
		if filesResObj["status"] != "success" || !strings.Contains(filesResText, "mcp_live.go") {
			t.Fatalf("unexpected files resource content:\n%s", filesResText)
		}

		// prompts/list & prompts/get
		promptsRes := requireMCPResultMap(t, byID, 13, "prompts/list")
		promptsSlice, _ := promptsRes["prompts"].([]any)
		seenPrompts := make(map[string]bool, len(promptsSlice))
		for _, item := range promptsSlice {
			m, _ := item.(map[string]any)
			n, _ := m["name"].(string)
			seenPrompts[n] = true
		}
		for _, wantPrompt := range []string{"review-change", "address-comments", "summarize-change", "triage-incoming"} {
			if !seenPrompts[wantPrompt] {
				t.Fatalf("prompts/list missing %q: %v", wantPrompt, seenPrompts)
			}
		}
		promptGetRes := requireMCPResultMap(t, byID, 14, "prompts/get")
		promptMsgs, _ := promptGetRes["messages"].([]any)
		if len(promptMsgs) == 0 || !strings.Contains(fmt.Sprint(promptMsgs[0]), mcpChNum) {
			t.Fatalf("expected change number %s in prompts/get response: %v", mcpChNum, promptGetRes)
		}

		// Live SEP-3415 MCP Events: events/list + baseline events/poll
		evListRes := requireMCPResultMap(t, byID, 15, "events/list")
		evTypes, _ := evListRes["eventTypes"].([]any)
		if len(evTypes) != 3 {
			t.Fatalf("expected 3 event types, got %d: %v", len(evTypes), evTypes)
		}
		seenEventTypes := make(map[string]bool, len(evTypes))
		for _, item := range evTypes {
			m, _ := item.(map[string]any)
			n, _ := m["name"].(string)
			seenEventTypes[n] = true
		}
		for _, wantEv := range []string{"gerrit.change.updated", "gerrit.comment.created", "gerrit.incoming.updated"} {
			if !seenEventTypes[wantEv] {
				t.Fatalf("events/list missing %q: %v", wantEv, seenEventTypes)
			}
		}

		pollBaselineRes := requireMCPResultMap(t, byID, 16, "events/poll baseline")
		cursor1, _ := pollBaselineRes["cursor"].(string)
		if cursor1 == "" {
			t.Fatalf("expected non-empty baseline cursor, got %v", pollBaselineRes)
		}
		if evs, _ := pollBaselineRes["events"].([]any); len(evs) != 0 {
			t.Fatalf("expected 0 events in baseline poll without include_initial, got %v", evs)
		}

		// Post a real live comment on mcpChNum, then poll with cursor1 + test include_initial on gerrit.change.updated.
		runCLI(t, workDir, "", "comment", mcpChNum, "--file", "mcp_live.go", "--line", "3", "-m", "MCP live event test", "--json").wantCode(t, apperr.ExitOK)

		pollCommentParams, _ := json.Marshal(map[string]any{
			"name":      "gerrit.comment.created",
			"arguments": map[string]any{"change_id": mcpChNum},
			"cursor":    cursor1,
		})
		pollChangeParams, _ := json.Marshal(map[string]any{
			"name":            "gerrit.change.updated",
			"arguments":       map[string]any{"change_id": mcpChNum},
			"include_initial": true,
		})
		mcpInput2 := strings.Join([]string{
			`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2026-07-28"}}`,
			fmt.Sprintf(`{"jsonrpc":"2.0","id":20,"method":"events/poll","params":%s}`, pollCommentParams),
			fmt.Sprintf(`{"jsonrpc":"2.0","id":21,"method":"events/poll","params":%s}`, pollChangeParams),
		}, "\n") + "\n"
		rMCP2 := runCLI(t, workDir, mcpInput2, "mcp")
		rMCP2.wantCode(t, apperr.ExitOK)
		byID2 := parseMCPResponsesByID(t, rMCP2.stdout)

		pollCommentRes := requireMCPResultMap(t, byID2, 20, "events/poll gerrit.comment.created")
		commentEvents, _ := pollCommentRes["events"].([]any)
		if len(commentEvents) != 1 {
			t.Fatalf("expected 1 new comment event, got %d: %v", len(commentEvents), pollCommentRes)
		}
		ev0, _ := commentEvents[0].(map[string]any)
		if ev0["eventId"] == "" || ev0["timestamp"] == "" || ev0["cursor"] == "" || ev0["cursor"] == cursor1 {
			t.Fatalf("unexpected comment event envelope: %v", ev0)
		}
		evData, _ := ev0["data"].(map[string]any)
		if evData["message"] != "MCP live event test" {
			t.Fatalf("expected event data.message == %q, got %v", "MCP live event test", evData)
		}
		if newCur, _ := pollCommentRes["cursor"].(string); newCur == "" || newCur == cursor1 {
			t.Fatalf("expected updated cursor != %q, got %q", cursor1, newCur)
		}

		pollChangeRes := requireMCPResultMap(t, byID2, 21, "events/poll gerrit.change.updated include_initial")
		changeEvents, _ := pollChangeRes["events"].([]any)
		if len(changeEvents) != 1 {
			t.Fatalf("expected 1 initial change.updated event, got %d: %v", len(changeEvents), pollChangeRes)
		}
		chEv0, _ := changeEvents[0].(map[string]any)
		chData, _ := chEv0["data"].(map[string]any)
		if num, _ := chData["change_number"].(float64); int(num) != mcpChPayload.ChangeNumber {
			t.Fatalf("expected change_number %d, got %v", mcpChPayload.ChangeNumber, chData["change_number"])
		}
		if chData["status"] != "NEW" {
			t.Fatalf("expected status NEW, got %v", chData["status"])
		}

		// Live Resource Subscription: resources/subscribe -> notifications/resources/updated
		pr, pw := io.Pipe()
		outBuf := &mcpSyncBuf{}
		srv := mcp.NewServer("test", func(ctx context.Context, args []string, stdin, wd, profile string) (string, string, int) {
			var stdoutBuf, stderrBuf bytes.Buffer
			targetWD := workDir
			if strings.TrimSpace(wd) != "" {
				targetWD = wd
			}
			childEnv := &Env{
				Stdin:   strings.NewReader(stdin),
				Stdout:  &stdoutBuf,
				Stderr:  &stderrBuf,
				WorkDir: targetWD,
				Profile: profile,
				Sleep:   func(context.Context, time.Duration) error { return nil },
			}
			code := Execute(ctx, args, childEnv)
			return stdoutBuf.String(), stderrBuf.String(), code
		}, mcp.WithPollInterval(50*time.Millisecond))

		serveCtx, serveCancel := context.WithCancel(context.Background())
		defer serveCancel()
		serveDone := make(chan error, 1)
		go func() {
			serveDone <- srv.Serve(serveCtx, pr, outBuf)
		}()

		waitForOut := func(desc string, pred func(string) bool) {
			t.Helper()
			deadline := time.Now().Add(5 * time.Second)
			for !pred(outBuf.String()) {
				if time.Now().After(deadline) {
					t.Fatalf("timed out waiting for %s; output:\n%s", desc, outBuf.String())
				}
				time.Sleep(20 * time.Millisecond)
			}
		}

		subURI := "gerrit://changes/" + mcpChNum + "/comments"
		if _, err := io.WriteString(pw, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2026-07-28"}}`+"\n"); err != nil {
			t.Fatal(err)
		}
		waitForOut("initialize response", func(s string) bool {
			_, ok := parseMCPResponsesByID(t, s)[1]
			return ok
		})

		if _, err := io.WriteString(pw, fmt.Sprintf(`{"jsonrpc":"2.0","id":2,"method":"resources/subscribe","params":{"uri":%q}}`, subURI)+"\n"); err != nil {
			t.Fatal(err)
		}
		waitForOut("resources/subscribe response", func(s string) bool {
			by := parseMCPResponsesByID(t, s)
			if _, ok := by[2]; ok {
				requireMCPResultMap(t, by, 2, "resources/subscribe")
				return true
			}
			return false
		})

		runCLI(t, workDir, "", "comment", mcpChNum, "--file", "mcp_live.go", "--line", "1", "-m", "MCP live subscription test", "--json").wantCode(t, apperr.ExitOK)

		waitForOut("notifications/resources/updated for "+subURI, func(s string) bool {
			for _, line := range strings.Split(strings.TrimSpace(s), "\n") {
				line = strings.TrimSpace(line)
				if line == "" {
					continue
				}
				var msg map[string]any
				if err := json.Unmarshal([]byte(line), &msg); err != nil {
					continue
				}
				if msg["method"] != "notifications/resources/updated" {
					continue
				}
				params, _ := msg["params"].(map[string]any)
				if params["uri"] == subURI {
					return true
				}
			}
			return false
		})

		if _, err := io.WriteString(pw, fmt.Sprintf(`{"jsonrpc":"2.0","id":3,"method":"resources/unsubscribe","params":{"uri":%q}}`, subURI)+"\n"); err != nil {
			t.Fatal(err)
		}
		waitForOut("resources/unsubscribe response", func(s string) bool {
			by := parseMCPResponsesByID(t, s)
			if _, ok := by[3]; ok {
				requireMCPResultMap(t, by, 3, "resources/unsubscribe")
				return true
			}
			return false
		})

		if err := pw.Close(); err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-serveDone:
			if err != nil {
				t.Fatalf("Serve returned error after clean close: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("Serve did not exit within 5s after closing pipe")
		}
	})
}
