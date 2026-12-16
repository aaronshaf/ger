//go:build integration

package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aaronshaf/ger/internal/apperr"
)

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
		mcpInput := strings.Join([]string{
			`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
			`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
			`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
			`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"gerrit_api","arguments":{"method":"GET","path":"/config/server/version"}}}`,
			`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"gerrit_search","arguments":{"query":"project:` + project + `","limit":5}}}`,
		}, "\n") + "\n"
		rMCP := runCLI(t, workDir, mcpInput, "mcp")
		rMCP.wantCode(t, apperr.ExitOK)
		lines := strings.Split(strings.TrimSpace(rMCP.stdout), "\n")
		if len(lines) != 4 {
			t.Fatalf("expected 4 MCP responses, got %d:\n%s", len(lines), rMCP.stdout)
		}
		if !strings.Contains(lines[0], `"2025-06-18"`) {
			t.Fatalf("unexpected MCP initialize response: %s", lines[0])
		}
		if !strings.Contains(lines[1], `"gerrit_show"`) || !strings.Contains(lines[1], `"gerrit_api"`) {
			t.Fatalf("unexpected MCP tools/list response: %s", lines[1])
		}
		if !strings.Contains(lines[2], serverVersion) || !strings.Contains(lines[2], `"isError":false`) {
			t.Fatalf("expected server version %q in MCP gerrit_api response: %s", serverVersion, lines[2])
		}
		if !strings.Contains(lines[3], `"structuredContent"`) || !strings.Contains(lines[3], `"isError":false`) {
			t.Fatalf("expected structuredContent in MCP gerrit_search response: %s", lines[3])
		}
	})
}
