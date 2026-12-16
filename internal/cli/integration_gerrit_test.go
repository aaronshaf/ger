//go:build integration

package cli

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aaronshaf/ger/internal/apperr"
	"github.com/aaronshaf/ger/internal/config"
)

type localGerritEnv struct {
	host         string
	username     string
	password     string
	reviewer     string
	reviewerPass string
}

func requireLocalGerrit(t *testing.T) localGerritEnv {
	t.Helper()
	host := strings.TrimSpace(os.Getenv("GER_INTEGRATION_HOST"))
	user := strings.TrimSpace(os.Getenv("GER_INTEGRATION_USERNAME"))
	pass := strings.TrimSpace(os.Getenv("GER_INTEGRATION_PASSWORD"))
	reviewer := strings.TrimSpace(os.Getenv("GER_INTEGRATION_REVIEWER"))
	reviewerPass := strings.TrimSpace(os.Getenv("GER_INTEGRATION_REVIEWER_PASSWORD"))

	if host == "" || user == "" || pass == "" {
		t.Skip("GER_INTEGRATION_HOST/USERNAME/PASSWORD not set; run `make integration-gerrit`")
	}

	// Hard safety guard: never allow integration tests to hit a non-local Gerrit server.
	u, err := url.Parse(host)
	if err != nil {
		t.Fatalf("invalid GER_INTEGRATION_HOST %q: %v", host, err)
	}
	hostname := strings.ToLower(u.Hostname())
	isLocal := hostname == "127.0.0.1" || hostname == "localhost" || hostname == "::1" || strings.HasSuffix(hostname, ".localhost")
	if !isLocal {
		t.Fatalf("refusing to run integration tests against non-local host %q (only localhost/*.localhost/127.0.0.1/::1 allowed)", host)
	}
	if reviewer == "" {
		reviewer = "bob"
	}
	return localGerritEnv{
		host:         strings.TrimRight(host, "/"),
		username:     user,
		password:     pass,
		reviewer:     reviewer,
		reviewerPass: reviewerPass,
	}
}

func gerritAdminAPI(t *testing.T, g localGerritEnv, method, path, body string) []byte {
	t.Helper()
	var bodyReader io.Reader
	if body != "" {
		bodyReader = strings.NewReader(body)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, g.host+path, bodyReader)
	if err != nil {
		t.Fatalf("build request %s %s: %v", method, path, err)
	}
	req.SetBasicAuth(g.username, g.password)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("request %s %s failed: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response %s %s: %v", method, path, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		t.Fatalf("%s %s returned HTTP %d: %s", method, path, resp.StatusCode, string(data))
	}
	return bytes.TrimPrefix(data, []byte(")]}'\n"))
}

func assertIntegrationXML(t *testing.T, raw string) {
	t.Helper()
	dec := xml.NewDecoder(strings.NewReader(raw))
	var elems int
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("invalid XML: %v\n%s", err, raw)
		}
		if _, ok := tok.(xml.StartElement); ok {
			elems++
		}
	}
	if elems == 0 {
		t.Fatalf("XML output had zero elements:\n%s", raw)
	}
}

func runGitLocal(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Administrator",
		"GIT_AUTHOR_EMAIL=admin@example.com",
		"GIT_COMMITTER_NAME=Administrator",
		"GIT_COMMITTER_EMAIL=admin@example.com",
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s in %s failed: %v\n%s", strings.Join(args, " "), dir, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func setupIsolatedGerritConfig(t *testing.T, g localGerritEnv) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("GER_CONFIG_DIR", filepath.Join(home, ".ger"))
	t.Setenv("GER_PROFILE", "")
	t.Setenv("NO_COLOR", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_TERMINAL_PROMPT", "0")
	t.Setenv("GERRIT_HOST", "")
	t.Setenv("GERRIT_USERNAME", "")
	t.Setenv("GERRIT_PASSWORD", "")
	t.Setenv("GERRIT_RETRIGGER_COMMENT", "")

	if err := config.Write(&config.Config{
		Host:     g.host,
		Username: g.username,
		Password: g.password,
	}); err != nil {
		t.Fatalf("write isolated config: %v", err)
	}
}

func cloneLocalProject(t *testing.T, g localGerritEnv, project string) string {
	t.Helper()
	authHeader := "Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte(g.username+":"+g.password))
	cloneDir := filepath.Join(t.TempDir(), project)
	remoteURL := fmt.Sprintf("%s/a/%s", g.host, project)
	runGitLocal(t, filepath.Dir(cloneDir), "-c", "http.extraHeader="+authHeader, "clone", remoteURL, cloneDir)
	// Store auth header only in this throwaway clone's local .git/config so remote URL stays credential-free.
	runGitLocal(t, cloneDir, "config", "http.extraHeader", authHeader)
	runGitLocal(t, cloneDir, "config", "user.name", "Administrator")
	runGitLocal(t, cloneDir, "config", "user.email", "admin@example.com")
	runGitLocal(t, cloneDir, "config", "commit.gpgsign", "false")
	return cloneDir
}

func TestLocalGerritIntegration(t *testing.T) {
	g := requireLocalGerrit(t)
	setupIsolatedGerritConfig(t, g)

	// Create a fresh Gerrit project with an initial commit and a second branch ("release").
	project := fmt.Sprintf("ger-int-%d", time.Now().UnixNano())
	gerritAdminAPI(t, g, http.MethodPut, "/a/projects/"+project, `{"create_empty_commit":true}`)
	gerritAdminAPI(t, g, http.MethodPut, "/a/projects/"+project+"/branches/release", `{"revision":"HEAD"}`)

	repoDir := cloneLocalProject(t, g, project)
	defaultBranch := runGitLocal(t, repoDir, "rev-parse", "--abbrev-ref", "HEAD")

	// 1. Health, status, projects, groups.
	t.Run("doctor status projects groups", func(t *testing.T) {
		rDoc := runCLI(t, repoDir, "", "doctor", "--json")
		rDoc.wantCode(t, apperr.ExitOK)
		rDoc.wantOut(t, `"gerrit_auth"`, `"server_version"`, `"git_remote"`)

		rDocXML := runCLI(t, repoDir, "", "doctor", "--xml")
		rDocXML.wantCode(t, apperr.ExitOK)
		assertIntegrationXML(t, rDocXML.stdout)

		rStatus := runCLI(t, repoDir, "", "status", "--json")
		rStatus.wantCode(t, apperr.ExitOK)
		rStatus.wantOut(t, `"connected": true`, `"status": "success"`)

		rProj := runCLI(t, repoDir, "", "projects", "--json")
		rProj.wantCode(t, apperr.ExitOK)
		rProj.wantOut(t, project)

		rGroups := runCLI(t, repoDir, "", "groups", "--json")
		rGroups.wantCode(t, apperr.ExitOK)
		rGroups.wantOut(t, "Administrators")
	})

	// 2. Install real commit-msg hook, commit, and push Change #1 via ger push.
	rHook := runCLI(t, repoDir, "", "install-hook")
	rHook.wantCode(t, apperr.ExitOK)

	helloV1 := "package demo\n\nfunc Greeting() string {\n\treturn \"hello v1\"\n}\n"
	if err := os.WriteFile(filepath.Join(repoDir, "hello.go"), []byte(helloV1), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitLocal(t, repoDir, "add", "hello.go")
	runGitLocal(t, repoDir, "commit", "-m", "feat: add demo greeting")
	commitMsg := runGitLocal(t, repoDir, "log", "-1", "--format=%B")
	if !strings.Contains(commitMsg, "Change-Id: I") {
		t.Fatalf("real commit-msg hook did not inject Change-Id:\n%s", commitMsg)
	}

	rPush := runCLI(t, repoDir, "", "push")
	rPush.wantCode(t, apperr.ExitOK)

	// Resolve the change number created by ger push via `ger show --json` using HEAD Change-Id auto-detection!
	rShowAuto := runCLI(t, repoDir, "", "show", "--json")
	rShowAuto.wantCode(t, apperr.ExitOK)
	var showPayload struct {
		Status string `json:"status"`
		Change struct {
			Number    int    `json:"number"`
			Subject   string `json:"subject"`
			Status    string `json:"status"`
			Mergeable *bool  `json:"mergeable"`
		} `json:"change"`
	}
	if err := json.Unmarshal([]byte(rShowAuto.stdout), &showPayload); err != nil {
		t.Fatalf("parse show --json: %v\n%s", err, rShowAuto.stdout)
	}
	if showPayload.Change.Number <= 0 || showPayload.Change.Subject != "feat: add demo greeting" {
		t.Fatalf("unexpected show payload: %+v", showPayload)
	}
	changeNum := strconv.Itoa(showPayload.Change.Number)
	t.Logf("Created real local Gerrit change #%s in project %s (branch %s)", changeNum, project, defaultBranch)

	// 3. Read commands & strict JSON/XML contracts against real Gerrit responses.
	t.Run("read commands and XML/JSON contracts", func(t *testing.T) {
		for _, args := range [][]string{
			{"show", changeNum},
			{"show", changeNum, "--no-diff", "--json"},
			{"show", changeNum, "--xml"},
			{"list", "--json"},
			{"mine", "--xml"},
			{"search", "project:" + project, "--json"},
			{"files", changeNum, "--json"},
			{"files", changeNum, "--xml"},
			{"diff", changeNum, "--json"},
			{"diff", changeNum, "--xml"},
			{"revisions", changeNum, "--json"},
			{"revisions", changeNum, "--xml"},
			{"related", changeNum, "--json"},
			{"related", changeNum, "--xml"},
		} {
			res := runCLI(t, repoDir, "", args...)
			res.wantCode(t, apperr.ExitOK)
			if len(args) > 0 && args[len(args)-1] == "--xml" {
				assertIntegrationXML(t, res.stdout)
			}
			if len(args) > 0 && args[len(args)-1] == "--json" {
				var obj map[string]any
				if err := json.Unmarshal([]byte(res.stdout), &obj); err != nil {
					t.Errorf("invalid JSON for %v: %v\n%s", args, err, res.stdout)
				}
			}
		}

		// Raw `ger cat` matches exact committed bytes.
		rCatRaw := runCLI(t, repoDir, "", "cat", changeNum, "hello.go")
		rCatRaw.wantCode(t, apperr.ExitOK)
		if rCatRaw.stdout != helloV1 {
			t.Errorf("cat raw mismatch:\ngot:  %q\nwant: %q", rCatRaw.stdout, helloV1)
		}
		rCatJSON := runCLI(t, repoDir, "", "cat", changeNum, "hello.go", "--json")
		rCatJSON.wantCode(t, apperr.ExitOK)
		rCatJSON.wantOut(t, `"file": "hello.go"`, `hello v1`)

		rCatXML := runCLI(t, repoDir, "", "cat", changeNum, "hello.go", "--xml")
		rCatXML.wantCode(t, apperr.ExitOK)
		assertIntegrationXML(t, rCatXML.stdout)
	})

	// 4. Topic, hashtags, WIP/ready, private.
	t.Run("topic hashtags wip private", func(t *testing.T) {
		runCLI(t, repoDir, "", "topic", changeNum, "ger-smoke-topic", "--json").wantCode(t, apperr.ExitOK)
		rTopic := runCLI(t, repoDir, "", "topic", changeNum, "--json")
		rTopic.wantCode(t, apperr.ExitOK)
		rTopic.wantOut(t, `"topic": "ger-smoke-topic"`)

		runCLI(t, repoDir, "", "hashtags", changeNum, "--add", "smoke-tag", "--json").wantCode(t, apperr.ExitOK)
		rTags := runCLI(t, repoDir, "", "hashtags", changeNum, "--json")
		rTags.wantCode(t, apperr.ExitOK)
		rTags.wantOut(t, `"smoke-tag"`)
		runCLI(t, repoDir, "", "hashtags", changeNum, "--remove", "smoke-tag", "--json").wantCode(t, apperr.ExitOK)

		runCLI(t, repoDir, "", "set-wip", changeNum, "--json").wantCode(t, apperr.ExitOK)
		runCLI(t, repoDir, "", "set-ready", changeNum, "--json").wantCode(t, apperr.ExitOK)

		runCLI(t, repoDir, "", "private", changeNum, "-m", "private test", "--json").wantCode(t, apperr.ExitOK)
		runCLI(t, repoDir, "", "private", changeNum, "--remove", "--json").wantCode(t, apperr.ExitOK)
	})

	// 5. Drafts (add, list, delete, publish) + comments + replies + batch comments.
	t.Run("drafts comments replies and batch", func(t *testing.T) {
		rAddDel := runCLI(t, repoDir, "", "drafts", "add", changeNum, "--file", "hello.go", "--line", "3", "-m", "draft to delete", "--json")
		rAddDel.wantCode(t, apperr.ExitOK)
		var draftResp struct {
			Draft struct {
				ID string `json:"id"`
			} `json:"draft"`
		}
		if err := json.Unmarshal([]byte(rAddDel.stdout), &draftResp); err != nil || draftResp.Draft.ID == "" {
			t.Fatalf("expected draft ID in response: %v\n%s", err, rAddDel.stdout)
		}

		rDraftsList := runCLI(t, repoDir, "", "drafts", changeNum, "--xml")
		rDraftsList.wantCode(t, apperr.ExitOK)
		assertIntegrationXML(t, rDraftsList.stdout)
		rDraftsList.wantOut(t, "draft to delete")

		runCLI(t, repoDir, "", "drafts", "delete", draftResp.Draft.ID, "--change", changeNum, "--json").wantCode(t, apperr.ExitOK)

		// Add another draft and publish it via `ger drafts publish`.
		runCLI(t, repoDir, "", "drafts", "add", changeNum, "--file", "hello.go", "--line", "4", "-m", "published draft note", "--json").wantCode(t, apperr.ExitOK)
		runCLI(t, repoDir, "", "drafts", "publish", changeNum, "-m", "publishing drafts", "--json").wantCode(t, apperr.ExitOK)

		// Inline comment + threaded reply.
		runCLI(t, repoDir, "", "comment", changeNum, "--file", "hello.go", "--line", "3", "-m", "root inline comment", "--unresolved", "--json").wantCode(t, apperr.ExitOK)

		rComments := runCLI(t, repoDir, "", "comments", changeNum, "--json")
		rComments.wantCode(t, apperr.ExitOK)
		var commentsResp struct {
			Comments []struct {
				ID      string `json:"id"`
				Message string `json:"message"`
			} `json:"comments"`
		}
		if err := json.Unmarshal([]byte(rComments.stdout), &commentsResp); err != nil {
			t.Fatalf("parse comments --json: %v\n%s", err, rComments.stdout)
		}
		rootID := ""
		for _, c := range commentsResp.Comments {
			if c.Message == "root inline comment" {
				rootID = c.ID
				break
			}
		}
		if rootID == "" {
			t.Fatalf("did not find root inline comment in %+v", commentsResp.Comments)
		}

		runCLI(t, repoDir, "", "comment", changeNum, "--reply-to", rootID, "-m", "addressed in reply", "--unresolved=false", "--json").wantCode(t, apperr.ExitOK)

		// Batch comment from stdin.
		batchJSON := `{"message":"batch review","comments":[{"file":"hello.go","line":1,"message":"package name looks good"}]}`
		runCLI(t, repoDir, batchJSON, "comment", changeNum, "--batch", "--json").wantCode(t, apperr.ExitOK)

		rCommentsXML := runCLI(t, repoDir, "", "comments", changeNum, "--xml")
		rCommentsXML.wantCode(t, apperr.ExitOK)
		assertIntegrationXML(t, rCommentsXML.stdout)
		rCommentsXML.wantOut(t, "published draft note", "addressed in reply", "package name looks good")
	})

	// 6. Reviewers & attention set with real second account (`bob`).
	t.Run("reviewers and attention set", func(t *testing.T) {
		runCLI(t, repoDir, "", "add-reviewer", "-c", changeNum, g.reviewer, "--json").wantCode(t, apperr.ExitOK)
		rBadRev := runCLI(t, repoDir, "", "add-reviewer", "-c", changeNum, "nonexistent-user-xyz", "--json")
		rBadRev.wantCode(t, apperr.ExitError)
		rBadRev.wantOut(t, `"partial_failure"`)
		rRevs := runCLI(t, repoDir, "", "reviewers", changeNum, "--json")
		rRevs.wantCode(t, apperr.ExitOK)
		rRevs.wantOut(t, "Bob Reviewer")

		rRevsXML := runCLI(t, repoDir, "", "reviewers", changeNum, "--xml")
		rRevsXML.wantCode(t, apperr.ExitOK)
		assertIntegrationXML(t, rRevsXML.stdout)

		// Adding a reviewer automatically adds them to Gerrit's attention set;
		// remove first so re-adding with a custom reason exercises both endpoints.
		runCLI(t, repoDir, "", "attention", "remove", g.reviewer, "--change", changeNum, "--reason", "clearing auto-add", "--json").wantCode(t, apperr.ExitOK)
		rAttEmpty := runCLI(t, repoDir, "", "attention", changeNum, "--json")
		rAttEmpty.wantCode(t, apperr.ExitOK)
		rAttEmpty.wantOut(t, `"count": 0`)

		runCLI(t, repoDir, "", "attention", "add", g.reviewer, "--change", changeNum, "--reason", "please take a look", "--json").wantCode(t, apperr.ExitOK)
		rAtt := runCLI(t, repoDir, "", "attention", changeNum, "--json")
		rAtt.wantCode(t, apperr.ExitOK)
		rAtt.wantOut(t, "Bob Reviewer", "please take a look")

		rAttXML := runCLI(t, repoDir, "", "attention", changeNum, "--xml")
		rAttXML.wantCode(t, apperr.ExitOK)
		assertIntegrationXML(t, rAttXML.stdout)

		runCLI(t, repoDir, "", "attention", "remove", g.reviewer, "--change", changeNum, "--reason", "resolved", "--json").wantCode(t, apperr.ExitOK)

		// Exercise real two-account review using the second local reviewer account ("bob").
		if g.reviewerPass != "" {
			t.Run("reviewer incoming and vote", func(t *testing.T) {
				t.Setenv("GER_CONFIG_DIR", t.TempDir())
				t.Setenv("GERRIT_HOST", g.host)
				t.Setenv("GERRIT_USERNAME", g.reviewer)
				t.Setenv("GERRIT_PASSWORD", g.reviewerPass)

				rInc := runCLI(t, repoDir, "", "incoming", "--json")
				rInc.wantCode(t, apperr.ExitOK)
				rInc.wantOut(t, `"feat: add demo greeting"`)

				runCLI(t, repoDir, "", "vote", changeNum, "--code-review", "+1", "--json").wantCode(t, apperr.ExitOK)
			})
		}
	})

	// 7. Patchset 2: amend & push, inter-patchset diff/files/cat, ported comments.
	helloV2 := "package demo\n\nfunc Greeting() string {\n\treturn \"hello v2\"\n}\n"
	if err := os.WriteFile(filepath.Join(repoDir, "hello.go"), []byte(helloV2), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitLocal(t, repoDir, "add", "hello.go")
	runGitLocal(t, repoDir, "commit", "--amend", "--no-edit")
	runCLI(t, repoDir, "", "push").wantCode(t, apperr.ExitOK)

	t.Run("patchset 2 inter-patchset diff files cat and ported comments", func(t *testing.T) {
		rRevs := runCLI(t, repoDir, "", "revisions", changeNum, "--json")
		rRevs.wantCode(t, apperr.ExitOK)
		rRevs.wantOut(t, `"number": 1`, `"number": 2`)

		rDiffBase := runCLI(t, repoDir, "", "diff", changeNum, "--base", "1")
		rDiffBase.wantCode(t, apperr.ExitOK)
		rDiffBase.wantOut(t, `-	return "hello v1"`, `+	return "hello v2"`)

		rFilesBase := runCLI(t, repoDir, "", "files", changeNum, "--base", "1", "--patchset", "2", "--json")
		rFilesBase.wantCode(t, apperr.ExitOK)
		rFilesBase.wantOut(t, `"hello.go"`)

		rCatPS1 := runCLI(t, repoDir, "", "cat", changeNum, "hello.go", "--patchset", "1")
		rCatPS1.wantCode(t, apperr.ExitOK)
		if rCatPS1.stdout != helloV1 {
			t.Errorf("cat --patchset 1 got %q, want %q", rCatPS1.stdout, helloV1)
		}
		rCatPS2 := runCLI(t, repoDir, "", "cat", changeNum, "hello.go", "--patchset", "2")
		rCatPS2.wantCode(t, apperr.ExitOK)
		if rCatPS2.stdout != helloV2 {
			t.Errorf("cat --patchset 2 got %q, want %q", rCatPS2.stdout, helloV2)
		}

		rPorted := runCLI(t, repoDir, "", "comments", changeNum, "--ported", "--json")
		rPorted.wantCode(t, apperr.ExitOK)
		rPortedXML := runCLI(t, repoDir, "", "comments", changeNum, "--ported", "--xml")
		rPortedXML.wantCode(t, apperr.ExitOK)
		assertIntegrationXML(t, rPortedXML.stdout)
	})

	// 8. Checkout in a fresh clone against real local Gerrit.
	t.Run("checkout in fresh clone", func(t *testing.T) {
		secondClone := cloneLocalProject(t, g, project)
		rCO := runCLI(t, secondClone, "", "checkout", changeNum)
		rCO.wantCode(t, apperr.ExitOK)
		gotBytes, err := os.ReadFile(filepath.Join(secondClone, "hello.go"))
		if err != nil {
			t.Fatalf("read checked-out hello.go: %v", err)
		}
		if string(gotBytes) != helloV2 {
			t.Errorf("checked-out hello.go = %q, want %q", string(gotBytes), helloV2)
		}
	})

	// 9. Submit pre-check blocked -> atomic review -> vote +2 -> real submit!
	t.Run("review vote and submit", func(t *testing.T) {
		rBlocked := runCLI(t, repoDir, "", "submit", changeNum, "--json")
		if rBlocked.code == apperr.ExitOK {
			t.Fatalf("expected submit before Code-Review+2 to be blocked, stdout:\n%s", rBlocked.stdout)
		}

		runCLI(t, repoDir, "", "review", changeNum,
			"--code-review", "+1",
			"-m", "atomic review check",
			"--omit-duplicates",
			"--ignore-attention-rules",
			"--json",
		).wantCode(t, apperr.ExitOK)

		runCLI(t, repoDir, "", "vote", changeNum, "--code-review", "+2", "--json").wantCode(t, apperr.ExitOK)

		rSubmit := runCLI(t, repoDir, "", "submit", changeNum, "--json")
		rSubmit.wantCode(t, apperr.ExitOK)

		rAfter := runCLI(t, repoDir, "", "show", changeNum, "--no-diff", "--json")
		rAfter.wantCode(t, apperr.ExitOK)
		rAfter.wantOut(t, `"status": "MERGED"`)
	})

	// 10. Server-side actions: revert, abandon, restore, cherry-pick, move.
	t.Run("revert abandon restore cherry-pick and move", func(t *testing.T) {
		rRev := runCLI(t, repoDir, "", "revert", changeNum, "-m", "integration revert", "--json")
		rRev.wantCode(t, apperr.ExitOK)
		var revPayload struct {
			RevertNumber int `json:"revert_number"`
		}
		if err := json.Unmarshal([]byte(rRev.stdout), &revPayload); err != nil || revPayload.RevertNumber <= 0 {
			t.Fatalf("unexpected revert output: %v\n%s", err, rRev.stdout)
		}
		revNum := strconv.Itoa(revPayload.RevertNumber)

		runCLI(t, repoDir, "", "abandon", revNum, "-m", "abandoning revert", "--json").wantCode(t, apperr.ExitOK)
		runCLI(t, repoDir, "", "restore", revNum, "-m", "restoring revert", "--json").wantCode(t, apperr.ExitOK)
		runCLI(t, repoDir, "", "abandon", revNum, "-m", "cleanup", "--json").wantCode(t, apperr.ExitOK)

		rCP := runCLI(t, repoDir, "", "cherry-pick", changeNum, "--branch", "release", "--json")
		rCP.wantCode(t, apperr.ExitOK)
		rCP.wantOut(t, `"branch": "release"`)

		// Push a second independent change on defaultBranch and move it to "release".
		moveRepo := cloneLocalProject(t, g, project)
		runCLI(t, moveRepo, "", "install-hook").wantCode(t, apperr.ExitOK)
		if err := os.WriteFile(filepath.Join(moveRepo, "move.txt"), []byte("move me\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runGitLocal(t, moveRepo, "add", "move.txt")
		runGitLocal(t, moveRepo, "commit", "-m", "feat: movable change")
		runCLI(t, moveRepo, "", "push").wantCode(t, apperr.ExitOK)

		rShow2 := runCLI(t, moveRepo, "", "show", "--no-diff", "--json")
		rShow2.wantCode(t, apperr.ExitOK)
		var p2 struct {
			Change struct {
				Number int `json:"number"`
			} `json:"change"`
		}
		if err := json.Unmarshal([]byte(rShow2.stdout), &p2); err != nil || p2.Change.Number <= 0 {
			t.Fatalf("unexpected second change show: %v\n%s", err, rShow2.stdout)
		}
		num2 := strconv.Itoa(p2.Change.Number)
		rMove := runCLI(t, moveRepo, "", "move", num2, "--branch", "release", "--json")
		rMove.wantCode(t, apperr.ExitOK)
		rMove.wantOut(t, `"branch": "release"`)
	})

	// 11. Real Gerrit error envelopes (404 Not Found, 401 Unauthorized).
	t.Run("real Gerrit 404 and 401 error contracts", func(t *testing.T) {
		r404JSON := runCLI(t, repoDir, "", "show", "999999999", "--json")
		r404JSON.wantCode(t, apperr.ExitNotFound)
		assertValidJSONError(t, r404JSON.stdout)

		r404XML := runCLI(t, repoDir, "", "show", "999999999", "--xml")
		r404XML.wantCode(t, apperr.ExitNotFound)
		assertValidXMLError(t, r404XML.stdout)

		// Override with bad password via isolated env vars -> real Gerrit 401.
		t.Setenv("GER_CONFIG_DIR", t.TempDir())
		t.Setenv("GERRIT_HOST", g.host)
		t.Setenv("GERRIT_USERNAME", g.username)
		t.Setenv("GERRIT_PASSWORD", "definitely-wrong-password")
		r401Status := runCLI(t, repoDir, "", "status", "--json")
		r401Status.wantCode(t, apperr.ExitAuth)
		r401Status.wantOut(t, `"connected": false`, `"status": "error"`)

		r401Show := runCLI(t, repoDir, "", "show", changeNum, "--json")
		r401Show.wantCode(t, apperr.ExitAuth)
		assertValidJSONError(t, r401Show.stdout)
	})
}
