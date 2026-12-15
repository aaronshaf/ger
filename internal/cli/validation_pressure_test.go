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
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aaronshaf/ger/internal/apperr"
	"github.com/aaronshaf/ger/internal/fakegerrit"
	"github.com/aaronshaf/ger/internal/gerrit"
)

func assertValidJSONError(t *testing.T, raw string) {
	t.Helper()
	var env map[string]any
	if err := json.Unmarshal([]byte(raw), &env); err != nil {
		t.Fatalf("expected valid JSON error object, parse failed: %v\nraw:\n%s", err, raw)
	}
	if env["status"] != "error" {
		t.Fatalf("JSON error status = %v, want \"error\"\nraw:\n%s", env["status"], raw)
	}
	errMsg, _ := env["error"].(string)
	if strings.TrimSpace(errMsg) == "" {
		t.Fatalf("JSON error has empty error field\nraw:\n%s", raw)
	}
}

func assertValidXMLError(t *testing.T, raw string) {
	t.Helper()
	dec := xml.NewDecoder(strings.NewReader(raw))
	var (
		curElem string
		status  string
		errText string
	)
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("XML error failed xml.NewDecoder: %v\nraw:\n%s", err, raw)
		}
		switch el := tok.(type) {
		case xml.StartElement:
			curElem = el.Name.Local
		case xml.EndElement:
			curElem = ""
		case xml.CharData:
			txt := strings.TrimSpace(string(el))
			if txt == "" {
				continue
			}
			switch curElem {
			case "status":
				status += txt
			case "error":
				errText += txt
			}
		}
	}
	if status != "error" {
		t.Fatalf("XML error status = %q, want \"error\"\nraw:\n%s", status, raw)
	}
	if strings.TrimSpace(errText) == "" {
		t.Fatalf("XML error has empty <error> element\nraw:\n%s", raw)
	}
}

func assertNoSecretLeak(t *testing.T, res cliResult, secret string, forbidden ...string) {
	t.Helper()
	all := append([]string{secret}, forbidden...)
	for _, needle := range all {
		if needle == "" {
			continue
		}
		if strings.Contains(res.stdout, needle) {
			t.Fatalf("CREDENTIAL LEAK in stdout (%q):\n%s", needle, res.stdout)
		}
		if strings.Contains(res.stderr, needle) {
			t.Fatalf("CREDENTIAL LEAK in stderr (%q):\n%s", needle, res.stderr)
		}
	}
}

func TestCredentialNonLeakageAudit(t *testing.T) {
	const secret = "SUPER_SECRET_GER_PASS_998877"
	secretB64 := base64.StdEncoding.EncodeToString([]byte(secret))
	basicB64 := base64.StdEncoding.EncodeToString([]byte(fakegerrit.Username + ":" + secret))

	backend := fakegerrit.New()
	defer backend.Close()

	var forceStatus atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if code := forceStatus.Load(); code != 0 {
			http.Error(w, fmt.Sprintf("simulated HTTP %d", code), int(code))
			return
		}
		u, p, ok := r.BasicAuth()
		if !ok || u != fakegerrit.Username || p != secret {
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		clone := r.Clone(r.Context())
		clone.SetBasicAuth(fakegerrit.Username, fakegerrit.Password)
		backend.Server.Config.Handler.ServeHTTP(w, clone)
	}))
	defer proxy.Close()

	closedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	closedURL := closedSrv.URL
	closedSrv.Close()

	setupMode := func(t *testing.T, useConfigFile bool, hostURL string) {
		t.Helper()
		home := t.TempDir()
		cfgDir := filepath.Join(home, ".ger")
		t.Setenv("HOME", home)
		t.Setenv("GER_CONFIG_DIR", cfgDir)
		t.Setenv("NO_COLOR", "1")
		if useConfigFile {
			t.Setenv("GERRIT_HOST", "")
			t.Setenv("GERRIT_USERNAME", "")
			t.Setenv("GERRIT_PASSWORD", "")
			if err := os.MkdirAll(cfgDir, 0o700); err != nil {
				t.Fatal(err)
			}
			cfgJSON, _ := json.Marshal(map[string]string{
				"host":     hostURL,
				"username": fakegerrit.Username,
				"password": secret,
			})
			if err := os.WriteFile(filepath.Join(cfgDir, "config.json"), cfgJSON, 0o600); err != nil {
				t.Fatal(err)
			}
		} else {
			t.Setenv("GERRIT_HOST", hostURL)
			t.Setenv("GERRIT_USERNAME", fakegerrit.Username)
			t.Setenv("GERRIT_PASSWORD", secret)
		}
	}

	nonRepoDir := t.TempDir()

	scenarios := []struct {
		name     string
		status   int32
		useClose bool
		args     []string
		wantCode int
	}{
		{"success_show", 0, false, []string{"show", "12345"}, apperr.ExitOK},
		{"success_list", 0, false, []string{"list"}, apperr.ExitOK},
		{"success_status", 0, false, []string{"status"}, apperr.ExitOK},
		{"success_doctor", 0, false, []string{"doctor"}, apperr.ExitOK},
		{"auth_401", http.StatusUnauthorized, false, []string{"show", "12345"}, apperr.ExitAuth},
		{"not_found_404", 0, false, []string{"show", "99999"}, apperr.ExitNotFound},
		{"server_500", http.StatusInternalServerError, false, []string{"show", "12345"}, apperr.ExitNetwork},
		{"invalid_flags", 0, false, []string{"show", "12345", "--bogus-flag"}, apperr.ExitUsage},
		{"network_refused", 0, true, []string{"status"}, apperr.ExitNetwork},
	}

	modes := []struct {
		name  string
		flags []string
	}{
		{"pretty", nil},
		{"json", []string{"--json"}},
		{"xml", []string{"--xml"}},
	}

	for _, useCfg := range []bool{false, true} {
		sourceName := "env"
		if useCfg {
			sourceName = "config_file"
		}
		t.Run(sourceName, func(t *testing.T) {
			for _, sc := range scenarios {
				for _, m := range modes {
					targetURL := proxy.URL
					if sc.useClose {
						targetURL = closedURL
					}
					setupMode(t, useCfg, targetURL)
					forceStatus.Store(sc.status)

					args := append(append([]string(nil), sc.args...), m.flags...)
					res := runCLI(t, nonRepoDir, "", args...)
					assertNoSecretLeak(t, res, secret, secretB64, basicB64)
					if res.code != sc.wantCode {
						t.Errorf("%s/%s/%s: code=%d want=%d\nstdout:\n%s\nstderr:\n%s",
							sourceName, sc.name, m.name, res.code, sc.wantCode, res.stdout, res.stderr)
					}
				}
			}
		})
	}

	// Credentials embedded in GERRIT_HOST must never leak via validation errors.
	t.Run("embedded_credentials_in_host", func(t *testing.T) {
		for _, m := range modes {
			setupMode(t, false, "https://alice:"+secret+"@gerrit.example.test")
			args := append([]string{"show", "12345"}, m.flags...)
			res := runCLI(t, nonRepoDir, "", args...)
			assertNoSecretLeak(t, res, secret, secretB64, basicB64)
			res.wantCode(t, apperr.ExitConfig)
		}
	})
}

func TestAdversarialInputAndBoundaryValidationMatrix(t *testing.T) {
	srv, _ := setupTestServer(t)

	t.Run("weird file paths round-trip and traversal safety", func(t *testing.T) {
		weirdPaths := []string{
			"dir with spaces/a#b?c%2F.go",
			"日本語/ファイル.go",
		}
		for _, p := range weirdPaths {
			wantContent := "package weird // " + p + "\n"
			srv.FileContents[p] = wantContent
			srv.FileDiffs[p] = &gerrit.FileDiffContent{
				Content: []gerrit.DiffContentSection{
					{AB: []string{"package weird"}, A: []string{"// old"}, B: []string{"// " + p}},
				},
			}

			rCat := runCLI(t, "", "", "cat", "12345", p, "--json")
			rCat.wantCode(t, apperr.ExitOK)
			var catJSON struct {
				Status  string `json:"status"`
				File    string `json:"file"`
				Content string `json:"content"`
			}
			if err := json.Unmarshal([]byte(rCat.stdout), &catJSON); err != nil {
				t.Fatalf("cat %q JSON parse err: %v\n%s", p, err, rCat.stdout)
			}
			if catJSON.File != p || catJSON.Content != wantContent {
				t.Fatalf("cat %q got file=%q content=%q", p, catJSON.File, catJSON.Content)
			}

			rDiff := runCLI(t, "", "", "diff", "12345", "--file", p, "--json")
			rDiff.wantCode(t, apperr.ExitOK)
			rDiff.wantOut(t, "+"+"// "+p)

			rComment := runCLI(t, "", "", "comment", "12345", "--file", p, "--line", "1", "-m", "note for "+p, "--json")
			rComment.wantCode(t, apperr.ExitOK)

			rDraft := runCLI(t, "", "", "drafts", "add", "12345", "--file", p, "--line", "1", "-m", "draft for "+p, "--json")
			rDraft.wantCode(t, apperr.ExitOK)
		}

		// Path traversal string "../escape" must be safely URL-escaped (never traversing segments).
		reqsBefore := len(srv.GetRequests())
		rEscCat := runCLI(t, "", "", "cat", "12345", "../escape", "--json")
		rEscCat.wantCode(t, apperr.ExitNotFound)
		assertValidJSONError(t, rEscCat.stdout)

		rEscDiff := runCLI(t, "", "", "diff", "12345", "--file", "../escape", "--xml")
		rEscDiff.wantCode(t, apperr.ExitNotFound)
		assertValidXMLError(t, rEscDiff.stdout)

		var sawEscCat, sawEscDiff bool
		for _, req := range srv.GetRequests()[reqsBefore:] {
			if req.Path == "/a/changes/12345/revisions/current/files/../escape/content" {
				sawEscCat = true
			}
			if req.Path == "/a/changes/12345/revisions/current/files/../escape/diff" {
				sawEscDiff = true
			}
		}
		if !sawEscCat || !sawEscDiff {
			t.Errorf("expected non-traversed /files/../escape requests (cat=%v diff=%v), got %+v",
				sawEscCat, sawEscDiff, srv.GetRequests()[reqsBefore:])
		}

		rEscComment := runCLI(t, "", "", "comment", "12345", "--file", "../escape", "--line", "1", "-m", "escape check", "--json")
		rEscComment.wantCode(t, apperr.ExitOK)
		rEscDraft := runCLI(t, "", "", "drafts", "add", "12345", "--file", "../escape", "--line", "1", "-m", "escape draft", "--json")
		rEscDraft.wantCode(t, apperr.ExitOK)

		posted := srv.GetPostedReviews()
		if len(posted) == 0 || len(posted[len(posted)-1].Body.Comments["../escape"]) != 1 {
			t.Fatalf("expected posted comment keyed by literal ../escape, got %+v", posted)
		}
	})

	t.Run("boundary and negative numeric flags", func(t *testing.T) {
		usageCases := []struct {
			name string
			args []string
		}{
			{"show_patchset_neg1", []string{"show", "12345", "--patchset", "-1"}},
			{"show_patchset_0", []string{"show", "12345", "--patchset", "0"}},
			{"diff_patchset_neg1", []string{"diff", "12345", "--patchset", "-1"}},
			{"diff_patchset_0", []string{"diff", "12345", "--patchset", "0"}},
			{"cat_patchset_neg1", []string{"cat", "12345", "src/cache.go", "--patchset", "-1"}},
			{"cat_patchset_0", []string{"cat", "12345", "src/cache.go", "--patchset", "0"}},
			{"cat_parent_neg1", []string{"cat", "12345", "src/cache.go", "--parent", "-1"}},
			{"cat_parent_0", []string{"cat", "12345", "src/cache.go", "--parent", "0"}},
			{"comments_patchset_neg1", []string{"comments", "12345", "--patchset", "-1"}},
			{"comments_patchset_0", []string{"comments", "12345", "--patchset", "0"}},
			{"related_patchset_neg1", []string{"related", "12345", "--patchset", "-1"}},
			{"files_patchset_0", []string{"files", "12345", "--patchset", "0"}},
			{"cherry_pick_patchset_neg1", []string{"cherry-pick", "12345", "--branch", "rel", "--patchset", "-1"}},
			{"comment_line_neg5", []string{"comment", "12345", "--file", "src/cache.go", "--line", "-5", "-m", "hi"}},
			{"drafts_add_line_neg5", []string{"drafts", "add", "12345", "--file", "src/cache.go", "--line", "-5", "-m", "hi"}},
			{"drafts_add_patchset_0", []string{"drafts", "add", "12345", "--file", "src/cache.go", "--patchset", "0", "-m", "hi"}},
			{"analyze_max_days_0_unknown", []string{"analyze", "--max-days", "0"}},
			{"list_max_days_0_unknown", []string{"list", "--max-days", "0"}},
		}

		for _, tc := range usageCases {
			t.Run(tc.name, func(t *testing.T) {
				runCLI(t, "", "", tc.args...).wantCode(t, apperr.ExitUsage)

				if strings.Contains(tc.name, "unknown") {
					// Put --json/--xml before the unknown flag so pflag parses the format flag first.
					jsonArgs := append([]string{tc.args[0], "--json"}, tc.args[1:]...)
					rJSON := runCLI(t, "", "", jsonArgs...)
					rJSON.wantCode(t, apperr.ExitUsage)
					assertValidJSONError(t, rJSON.stdout)

					xmlArgs := append([]string{tc.args[0], "--xml"}, tc.args[1:]...)
					rXML := runCLI(t, "", "", xmlArgs...)
					rXML.wantCode(t, apperr.ExitUsage)
					assertValidXMLError(t, rXML.stdout)
					return
				}

				rJSON := runCLI(t, "", "", append(append([]string(nil), tc.args...), "--json")...)
				rJSON.wantCode(t, apperr.ExitUsage)
				assertValidJSONError(t, rJSON.stdout)

				rXML := runCLI(t, "", "", append(append([]string(nil), tc.args...), "--xml")...)
				rXML.wantCode(t, apperr.ExitUsage)
				assertValidXMLError(t, rXML.stdout)
			})
		}

		// --limit -1 falls back cleanly to default limit (25) rather than panicking or sending n=-1.
		reqsBeforeLimit := len(srv.GetRequests())
		for _, cmdArgs := range [][]string{
			{"list", "--limit", "-1", "--json"},
			{"search", "owner:alice", "--limit", "-1", "--json"},
			{"groups", "--limit", "-1", "--json"},
		} {
			r := runCLI(t, "", "", cmdArgs...)
			r.wantCode(t, apperr.ExitOK)
		}
		for _, req := range srv.GetRequests()[reqsBeforeLimit:] {
			if strings.Contains(req.Query, "n=-1") {
				t.Errorf("negative limit leaked into request query: %+v", req)
			}
		}

		// build-status clamps --interval -1 and --timeout 0 safely.
		runCLI(t, "", "", "build-status", "12345", "--interval", "-1", "--timeout", "0").wantCode(t, apperr.ExitOK)
	})

	t.Run("conflicting and invalid flags", func(t *testing.T) {
		for _, sub := range [][]string{
			{"show", "12345"},
			{"list"},
			{"comments", "12345"},
			{"drafts", "12345"},
			{"files", "12345"},
			{"revisions", "12345"},
			{"related", "12345"},
			{"diff", "12345"},
			{"cat", "12345", "src/cache.go"},
			{"review", "12345", "-m", "hi"},
			{"vote", "12345", "--code-review", "1"},
		} {
			args := append(append([]string(nil), sub...), "--json", "--xml")
			runCLI(t, "", "", args...).wantCode(t, apperr.ExitUsage)
		}

		invalidCases := []struct {
			name string
			args []string
		}{
			{"review_ready_wip", []string{"review", "12345", "--ready", "--wip", "-m", "hi"}},
			{"comments_ported_robot", []string{"comments", "12345", "--ported", "--robot"}},
			{"review_invalid_drafts", []string{"review", "12345", "-m", "hi", "--drafts", "foo"}},
			{"review_invalid_notify", []string{"review", "12345", "-m", "hi", "--notify", "BAR"}},
			{"drafts_publish_invalid_notify", []string{"drafts", "publish", "12345", "--notify", "BAR"}},
			{"add_reviewer_invalid_notify", []string{"add-reviewer", "12345", "bob@example.com", "--notify", "BAR"}},
			{"revert_invalid_notify", []string{"revert", "12345", "--notify", "BAR"}},
			{"cherry_pick_invalid_notify", []string{"cherry-pick", "12345", "--branch", "rel", "--notify", "BAR"}},
			{"vote_unknown_vote_flag", []string{"vote", "12345", "--vote", "+2"}},
			{"vote_malformed_label_no_sep", []string{"vote", "12345", "--label", "badfmt"}},
			{"vote_malformed_label_empty_name", []string{"vote", "12345", "--label", "=2"}},
			{"vote_malformed_label_nonint", []string{"vote", "12345", "--label", "Code-Review=abc"}},
			{"review_malformed_label", []string{"review", "12345", "--label", "badfmt"}},
			{"review_malformed_label_nonint", []string{"review", "12345", "--label", "Verified:nope"}},
		}
		for _, tc := range invalidCases {
			t.Run(tc.name, func(t *testing.T) {
				runCLI(t, "", "", tc.args...).wantCode(t, apperr.ExitUsage)

				if strings.Contains(tc.name, "unknown") {
					jsonArgs := append([]string{tc.args[0], "--json"}, tc.args[1:]...)
					rJSON := runCLI(t, "", "", jsonArgs...)
					rJSON.wantCode(t, apperr.ExitUsage)
					assertValidJSONError(t, rJSON.stdout)

					xmlArgs := append([]string{tc.args[0], "--xml"}, tc.args[1:]...)
					rXML := runCLI(t, "", "", xmlArgs...)
					rXML.wantCode(t, apperr.ExitUsage)
					assertValidXMLError(t, rXML.stdout)
					return
				}

				rJSON := runCLI(t, "", "", append(append([]string(nil), tc.args...), "--json")...)
				rJSON.wantCode(t, apperr.ExitUsage)
				assertValidJSONError(t, rJSON.stdout)

				rXML := runCLI(t, "", "", append(append([]string(nil), tc.args...), "--xml")...)
				rXML.wantCode(t, apperr.ExitUsage)
				assertValidXMLError(t, rXML.stdout)
			})
		}
	})

	t.Run("strict JSON and XML error envelopes across HTTP failures", func(t *testing.T) {
		// 404 Not Found
		r404JSON := runCLI(t, "", "", "show", "99999", "--json")
		r404JSON.wantCode(t, apperr.ExitNotFound)
		assertValidJSONError(t, r404JSON.stdout)

		r404XML := runCLI(t, "", "", "show", "99999", "--xml")
		r404XML.wantCode(t, apperr.ExitNotFound)
		assertValidXMLError(t, r404XML.stdout)

		// 401 Auth
		srv.StatusHooks["/changes/"] = http.StatusUnauthorized
		r401JSON := runCLI(t, "", "", "show", "12345", "--json")
		r401JSON.wantCode(t, apperr.ExitAuth)
		assertValidJSONError(t, r401JSON.stdout)

		r401XML := runCLI(t, "", "", "show", "12345", "--xml")
		r401XML.wantCode(t, apperr.ExitAuth)
		assertValidXMLError(t, r401XML.stdout)

		// 500 Server Error
		srv.StatusHooks["/changes/"] = http.StatusInternalServerError
		r500JSON := runCLI(t, "", "", "show", "12345", "--json")
		r500JSON.wantCode(t, apperr.ExitNetwork)
		assertValidJSONError(t, r500JSON.stdout)

		r500XML := runCLI(t, "", "", "show", "12345", "--xml")
		r500XML.wantCode(t, apperr.ExitNetwork)
		assertValidXMLError(t, r500XML.stdout)
		delete(srv.StatusHooks, "/changes/")
	})
}

func TestConcurrentCLIExecuteIsolation(t *testing.T) {
	srv, _ := setupTestServer(t)
	wantFileContent := srv.FileContents["src/cache.go"]

	type cmdSpec struct {
		name string
		args []string
		want string
	}
	specs := []cmdSpec{
		{"show", []string{"show", "12345", "--json"}, `"subject": "feat: add widget caching"`},
		{"list", []string{"list", "--json"}, `"changes"`},
		{"comments", []string{"comments", "12345", "--json"}, `"comment_count"`},
		{"drafts", []string{"drafts", "12345", "--json"}, `"draft_count"`},
		{"files", []string{"files", "12345", "--json"}, `"files"`},
		{"revisions", []string{"revisions", "12345", "--json"}, `"revisions"`},
		{"related", []string{"related", "12345", "--json"}, `"related":`},
		{"cat", []string{"cat", "12345", "src/cache.go"}, wantFileContent},
	}

	const workers = 20
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		errs []string
	)
	record := func(msg string) {
		mu.Lock()
		errs = append(errs, msg)
		mu.Unlock()
	}

	ctx := context.Background()
	for i := range workers {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			spec := specs[id%len(specs)]
			var out, errb bytes.Buffer
			env := &Env{
				Stdin:  strings.NewReader(""),
				Stdout: &out,
				Stderr: &errb,
				Sleep:  func(context.Context, time.Duration) error { return nil },
			}
			code := Execute(ctx, spec.args, env)
			if code != apperr.ExitOK {
				record(fmt.Sprintf("worker %d (%s): exit=%d stderr=%q", id, spec.name, code, errb.String()))
				return
			}
			if errb.Len() != 0 {
				record(fmt.Sprintf("worker %d (%s): unexpected stderr=%q", id, spec.name, errb.String()))
				return
			}
			stdout := out.String()
			if spec.name == "cat" {
				if stdout != spec.want {
					record(fmt.Sprintf("worker %d (cat): stdout=%q want=%q", id, stdout, spec.want))
				}
				return
			}
			var parsed map[string]any
			if err := json.Unmarshal([]byte(stdout), &parsed); err != nil {
				record(fmt.Sprintf("worker %d (%s): invalid JSON: %v\n%s", id, spec.name, err, stdout))
				return
			}
			if parsed["status"] != "success" {
				record(fmt.Sprintf("worker %d (%s): status=%v", id, spec.name, parsed["status"]))
				return
			}
			if !strings.Contains(stdout, spec.want) {
				record(fmt.Sprintf("worker %d (%s): missing %q in:\n%s", id, spec.name, spec.want, stdout))
			}
		}(i)
	}
	wg.Wait()

	if len(errs) > 0 {
		t.Fatalf("concurrent Execute failures (%d):\n%s", len(errs), strings.Join(errs, "\n"))
	}
}
