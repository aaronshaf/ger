package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aaronshaf/ger/internal/config"
	"github.com/aaronshaf/ger/internal/fakegerrit"
	"github.com/aaronshaf/ger/internal/gerrit"
)

type covA100Handle func(w http.ResponseWriter, r *http.Request, fwd http.Handler) bool

// covA100Proxy routes the test config through a proxy; handle returns true when it answers.
func covA100Proxy(t *testing.T, srv *fakegerrit.Server, handle covA100Handle) {
	t.Helper()
	target, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	fwd := httputil.NewSingleHostReverseProxy(target)
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if handle != nil && handle(w, r, fwd) {
			return
		}
		fwd.ServeHTTP(w, r)
	}))
	t.Cleanup(front.Close)
	var cfg map[string]string
	if err := json.Unmarshal([]byte(srv.ConfigJSON()), &cfg); err != nil {
		t.Fatal(err)
	}
	cfg["host"] = front.URL
	covA100WriteConfig(t, os.Getenv("HOME"), cfg)
}

func covA100WriteConfig(t *testing.T, home string, cfg map[string]string) {
	t.Helper()
	dir := filepath.Join(home, ".ger")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// covA100Home isolates HOME and clears Gerrit env vars. It writes no config file.
func covA100Home(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GER_CONFIG_DIR", "")
	t.Setenv("NO_COLOR", "1")
	t.Setenv("GERRIT_HOST", "")
	t.Setenv("GERRIT_USERNAME", "")
	t.Setenv("GERRIT_PASSWORD", "")
	return home
}

// covA100Stub serves h as the Gerrit host and returns a runner for CLI invocations.
func covA100Stub(t *testing.T, h http.HandlerFunc) func(t *testing.T, args ...string) cliResult {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	home := covA100Home(t)
	covA100WriteConfig(t, home, map[string]string{"host": srv.URL, "username": "alice", "password": "pw"})
	return func(t *testing.T, args ...string) cliResult {
		return runCLI(t, t.TempDir(), "", args...)
	}
}

func covA100Reply(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write([]byte(")]}'\n" + body))
}

func covA100Fail(t *testing.T, r cliResult, sub string) {
	t.Helper()
	if r.code == 0 {
		t.Fatalf("exit 0, want failure\nstdout:\n%s\nstderr:\n%s", r.stdout, r.stderr)
	}
	if sub != "" && !strings.Contains(r.stdout+r.stderr, sub) {
		t.Fatalf("output missing %q\nstdout:\n%s\nstderr:\n%s", sub, r.stdout, r.stderr)
	}
}

func covA100OK(t *testing.T, r cliResult) {
	t.Helper()
	if r.code != 0 {
		t.Fatalf("exit %d, want 0\nstdout:\n%s\nstderr:\n%s", r.code, r.stdout, r.stderr)
	}
}

func covA100AddChange(srv *fakegerrit.Server, num int, updated string) {
	c := *srv.Changes["12345"]
	c.Number = num
	c.ID = "demo-repo~main~" + strconv.Itoa(num)
	c.Updated = updated
	srv.Changes[strconv.Itoa(num)] = &c
}

type covA100ErrReader struct{}

func (covA100ErrReader) Read([]byte) (int, error) { return 0, errors.New("stdin broke") }

// covA100Canceled runs Execute with an already-canceled context.
func covA100Canceled(t *testing.T, workDir string, args ...string) cliResult {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var out, errb bytes.Buffer
	env := &Env{
		Stdin:   strings.NewReader(""),
		Stdout:  &out,
		Stderr:  &errb,
		WorkDir: workDir,
		Sleep:   func(context.Context, time.Duration) error { return nil },
	}
	code := Execute(ctx, args, env)
	return cliResult{stdout: out.String(), stderr: errb.String(), code: code}
}

func TestCov100AdminReadProjectHelpers(t *testing.T) {
	setupTestServer(t)
	var buf bytes.Buffer
	env := &Env{Stdout: &buf, Stderr: &buf, Version: "test"}

	attachProjectsAdminCmds(nil, env)

	writeMapXML(env, "  ", map[string]any{"bad": make(chan int)})
	writeMapXML(env, "  ", nil)
	if buf.Len() != 0 {
		t.Fatalf("writeMapXML wrote output for unmarshalable or nil input: %q", buf.String())
	}

	emitListResult(env, true, false, "project_list_result", "items", nil)
	if !strings.Contains(buf.String(), "[]") {
		t.Fatalf("emitListResult JSON nil items: %q", buf.String())
	}
	buf.Reset()
	emitListResult(env, false, true, "project_list_result", "items", nil)
	if !strings.Contains(buf.String(), "<count>0</count>") {
		t.Fatalf("emitListResult XML nil items: %q", buf.String())
	}
}

func TestCov100AdminReadProjectsSetErrors(t *testing.T) {
	for _, tc := range []struct {
		name string
		hook string
		args []string
	}{
		{"description set", "/description", []string{"projects", "description", "demo-repo", "new text"}},
		{"parent set", "/parent", []string{"projects", "parent", "demo-repo", "All-Projects"}},
		{"head set", "/HEAD", []string{"projects", "head", "demo-repo", "refs/heads/main"}},
		{"config set-json", "/config", []string{"projects", "config", "demo-repo", "--set-json", "{}"}},
		{"access set-json", "/access", []string{"projects", "access", "demo-repo", "--set-json", "{}"}},
		{"access check-account", "check.access", []string{"projects", "access", "demo-repo", "--check-account", "alice"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, _ := setupTestServer(t)
			srv.StatusHooks[tc.hook] = http.StatusInternalServerError
			covA100Fail(t, runCLI(t, t.TempDir(), "", tc.args...), "")
		})
	}
}

func TestCov100AdminReadProjectsStubbed(t *testing.T) {
	run := covA100Stub(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		case strings.HasSuffix(r.URL.Path, "/content"):
			_, _ = w.Write([]byte(")]}'\n" + "Ym9keQ=="))
		case strings.Contains(r.URL.Path, "/tags/"):
			covA100Reply(w, `{"ref":"refs/tags/v1","revision":"abc"}`)
		default:
			covA100Reply(w, "null")
		}
	})

	for _, tc := range []struct {
		name string
		args []string
		ok   bool
		want string
	}{
		{"branches reflog null list", []string{"projects", "branches", "reflog", "demo-repo", "main"}, true, ""},
		{"dashboards list null list", []string{"projects", "dashboards", "list", "demo-repo"}, true, ""},
		{"labels list null list", []string{"projects", "labels", "list", "demo-repo"}, true, ""},
		{"submit-requirements list null list", []string{"projects", "submit-requirements", "list", "demo-repo"}, true, ""},
		{"tags create json", []string{"projects", "tags", "create", "demo-repo", "v1", "--revision", "abc", "--json"}, true, "refs/tags/v1"},
		{"commits cat xml", []string{"projects", "commits", "cat", "demo-repo", "abc", "a.txt", "--xml"}, true, "<content>"},
		{"dashboards delete xml", []string{"projects", "dashboards", "delete", "demo-repo", "d1", "--xml"}, true, "<deleted>true</deleted>"},
		{"labels delete pretty", []string{"projects", "labels", "delete", "demo-repo", "Foo"}, true, "Deleted"},
		{"submit-requirements delete pretty", []string{"projects", "submit-requirements", "delete", "demo-repo", "Foo"}, true, "Deleted"},
		{"branches mergeable without source", []string{"projects", "branches", "mergeable", "demo-repo", "main"}, false, "--source is required"},
		{"tags create without revision", []string{"projects", "tags", "create", "demo-repo", "v1"}, false, "--revision is required"},
		{"cherry-pick without branch", []string{"projects", "commits", "cherry-pick", "demo-repo", "abc"}, false, "--branch is required"},
		{"submit-requirements create invalid json", []string{"projects", "submit-requirements", "create", "demo-repo", "Foo", "--input", "{bad"}, false, ""},
		{"access invalid set-json", []string{"projects", "access", "demo-repo", "--set-json", "{bad"}, false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := run(t, tc.args...)
			if !tc.ok {
				covA100Fail(t, r, tc.want)
				return
			}
			covA100OK(t, r)
			if tc.want != "" && !strings.Contains(r.stdout, tc.want) {
				t.Fatalf("stdout missing %q:\n%s", tc.want, r.stdout)
			}
		})
	}
}

func TestCov100AdminReadMutatingEndpointsSurfaceServerErrors(t *testing.T) {
	for _, args := range [][]string{
		{"accounts", "emails", "delete", "a@example.com", "1000"},
		{"accounts", "emails", "prefer", "a@example.com", "1000"},
		{"accounts", "ssh-keys", "delete", "1", "1000"},
		{"accounts", "stars", "add", "I0123456789abcdef", "1000"},
		{"accounts", "stars", "remove", "I0123456789abcdef", "1000"},
		{"accounts", "active", "1000", "--disable"},
		{"accounts", "http-password", "1000", "--delete"},
		{"accounts", "index", "1000"},
		{"groups", "remove-members", "g1", "alice"},
		{"groups", "remove-subgroups", "g1", "sub1"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			srv, _ := setupTestServer(t)
			srv.StatusHooks["/"] = http.StatusInternalServerError
			covA100Fail(t, runCLI(t, t.TempDir(), "", args...), "")
		})
	}
}

func TestCov100AdminReadAttentionAndHashtags(t *testing.T) {
	t.Run("attention outside repo without change id", func(t *testing.T) {
		setupTestServer(t)
		covA100Fail(t, runCLI(t, t.TempDir(), "", "attention"), "Change ID is required")
	})
	t.Run("attention canceled while resolving change", func(t *testing.T) {
		setupTestServer(t)
		covA100Fail(t, covA100Canceled(t, t.TempDir(), "attention"), "")
	})
	t.Run("attention without config", func(t *testing.T) {
		covA100Home(t)
		covA100Fail(t, runCLI(t, t.TempDir(), "", "attention", "12345"), "")
	})
	t.Run("attention add invalid notify", func(t *testing.T) {
		setupTestServer(t)
		covA100Fail(t, runCLI(t, t.TempDir(), "", "attention", "add", "bob", "-c", "12345", "--notify", "bogus"), "")
	})
	t.Run("attention add canceled while resolving change", func(t *testing.T) {
		setupTestServer(t)
		covA100Fail(t, covA100Canceled(t, t.TempDir(), "attention", "add", "bob"), "")
	})
	t.Run("attention add outside repo without change id", func(t *testing.T) {
		setupTestServer(t)
		covA100Fail(t, runCLI(t, t.TempDir(), "", "attention", "add", "bob"), "Change ID is required")
	})
	t.Run("attention add without config", func(t *testing.T) {
		covA100Home(t)
		covA100Fail(t, runCLI(t, t.TempDir(), "", "attention", "add", "bob", "-c", "12345"), "")
	})
	t.Run("attention remove lookup failure", func(t *testing.T) {
		srv, _ := setupTestServer(t)
		srv.StatusHooks["/attention"] = http.StatusInternalServerError
		covA100Fail(t, runCLI(t, t.TempDir(), "", "attention", "remove", "bob", "-c", "12345"), "")
	})
	t.Run("attention remove matches key without account id", func(t *testing.T) {
		srv, _ := setupTestServer(t)
		srv.AttentionSet["12345"] = map[string]gerrit.AttentionSetEntry{
			"bob": {Account: gerrit.AccountInfo{Username: "bob"}, Reason: "review"},
		}
		covA100OK(t, runCLI(t, t.TempDir(), "", "attention", "remove", "bob", "-c", "12345"))
	})
	t.Run("hashtags canceled while resolving change", func(t *testing.T) {
		setupTestServer(t)
		covA100Fail(t, covA100Canceled(t, t.TempDir(), "hashtags"), "")
	})
	t.Run("hashtags outside repo without change id", func(t *testing.T) {
		setupTestServer(t)
		covA100Fail(t, runCLI(t, t.TempDir(), "", "hashtags"), "Change ID is required")
	})
	t.Run("hashtags without config", func(t *testing.T) {
		covA100Home(t)
		covA100Fail(t, runCLI(t, t.TempDir(), "", "hashtags", "12345"), "")
	})
}

func TestCov100AdminReadAttentionHelpers(t *testing.T) {
	setupTestServer(t)

	tied := sortAttentionEntries(map[string]gerrit.AttentionSetEntry{
		"b": {Account: gerrit.AccountInfo{Name: "Same"}},
		"a": {Account: gerrit.AccountInfo{Name: "Same"}},
	})
	if len(tied) != 2 || tied[0].key != "a" || tied[1].key != "b" {
		t.Fatalf("tie-break order = %#v", tied)
	}

	var buf bytes.Buffer
	env := &Env{Stdout: &buf, Stderr: &buf, Version: "test"}
	rows := []attentionRow{
		{key: "a", account: gerrit.AccountInfo{Name: "Amy"}, reason: "review", updated: "2026-01-12 15:30:00.000000000"},
		{key: "b", account: gerrit.AccountInfo{Name: "Zed"}},
	}
	if err := renderAttentionList(env, "12345", rows, false, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "Amy") || !strings.Contains(buf.String(), "Zed") {
		t.Fatalf("pretty attention output:\n%s", buf.String())
	}

	ordered := sortedAttentionEntries(map[string]gerrit.AttentionSetEntry{
		"x": {Account: gerrit.AccountInfo{AccountID: 2, Name: "Same"}},
		"y": {Account: gerrit.AccountInfo{AccountID: 1, Name: "Same"}},
	})
	if len(ordered) != 2 || ordered[0].Account.AccountID != 1 {
		t.Fatalf("sortedAttentionEntries = %#v", ordered)
	}
}

func TestCov100AdminReadShowRenderBranches(t *testing.T) {
	yes, no := true, false
	ch := &gerrit.ChangeInfo{
		Number:         12345,
		Subject:        "feat: add widget caching",
		Project:        "demo-repo",
		Branch:         "main",
		Status:         "NEW",
		Owner:          &gerrit.AccountInfo{Name: "Alice"},
		Created:        "2026-01-10 10:00:00.000000000",
		Updated:        "2026-01-12 15:30:00.000000000",
		WorkInProgress: true,
		IsPrivate:      true,
		Submittable:    &no,
		Mergeable:      &yes,
		SubmitRequirements: []gerrit.SubmitRequirementResultInfo{{
			Name:                           "Code-Review",
			Status:                         "UNSATISFIED",
			SubmittabilityExpressionResult: &gerrit.SubmitRequirementExpressionResult{ErrorMessage: "missing vote"},
		}},
	}
	d := showData{
		ch: ch,
		messages: []gerrit.MessageInfo{
			{ID: "m1", Message: "Build", Date: "2026-01-12 15:00:00.000000000", Author: &gerrit.AccountInfo{Name: "CI"}},
			{ID: "m2", Message: "Patch Set 2: looks good", Date: "2026-01-12 15:10:00.000000000", Author: &gerrit.AccountInfo{Name: "Bob"}, Tag: "autogenerated:review"},
		},
	}

	var buf bytes.Buffer
	env := &Env{Stdout: &buf, Stderr: &buf, Version: "test"}

	renderShowPretty(env, d)
	out := buf.String()
	for _, want := range []string{"Work in progress: yes", "Private: yes", "Submittable: no", "Mergeable: yes"} {
		if !strings.Contains(out, want) {
			t.Errorf("pretty output missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "Build") {
		t.Errorf("pretty output kept short Build message:\n%s", out)
	}

	buf.Reset()
	renderShowJSON(env, d)
	if !strings.Contains(buf.String(), "missing vote") || !strings.Contains(buf.String(), "autogenerated:review") {
		t.Errorf("JSON output missing SR error or message tag:\n%s", buf.String())
	}

	buf.Reset()
	renderShowXML(env, d)
	if !strings.Contains(buf.String(), "<error_message>") || !strings.Contains(buf.String(), "<tag>autogenerated:review</tag>") {
		t.Errorf("XML output missing SR error or message tag:\n%s", buf.String())
	}
}

func TestCov100AdminReadShowFetchErrors(t *testing.T) {
	t.Run("outside repo without change id", func(t *testing.T) {
		setupTestServer(t)
		covA100Fail(t, runCLI(t, t.TempDir(), "", "show"), "")
	})
	t.Run("patch fetch fails", func(t *testing.T) {
		srv, _ := setupTestServer(t)
		srv.StatusHooks["/patch"] = http.StatusInternalServerError
		covA100Fail(t, runCLI(t, t.TempDir(), "", "show", "12345"), "")
	})
	t.Run("comment fetch fails", func(t *testing.T) {
		srv, _ := setupTestServer(t)
		srv.StatusHooks["/comments"] = http.StatusInternalServerError
		covA100Fail(t, runCLI(t, t.TempDir(), "", "show", "12345"), "")
	})
}

func TestCov100AdminReadReviewers(t *testing.T) {
	t.Run("files outside repo", func(t *testing.T) {
		setupTestServer(t)
		covA100Fail(t, runCLI(t, t.TempDir(), "", "files"), "")
	})
	t.Run("files without config", func(t *testing.T) {
		covA100Home(t)
		covA100Fail(t, runCLI(t, t.TempDir(), "", "files", "12345"), "")
	})
	t.Run("files empty status defaults to M", func(t *testing.T) {
		srv, _ := setupTestServer(t)
		srv.Files["12345"]["empty-status.txt"] = gerrit.FileInfo{}
		r := runCLI(t, t.TempDir(), "", "files", "12345")
		covA100OK(t, r)
		if !strings.Contains(r.stdout, "M empty-status.txt") {
			t.Fatalf("pretty files output:\n%s", r.stdout)
		}
	})
	t.Run("reviewers outside repo", func(t *testing.T) {
		setupTestServer(t)
		covA100Fail(t, runCLI(t, t.TempDir(), "", "reviewers"), "")
	})
	t.Run("reviewers without config", func(t *testing.T) {
		covA100Home(t)
		covA100Fail(t, runCLI(t, t.TempDir(), "", "reviewers", "12345"), "")
	})
	t.Run("add-reviewer without config", func(t *testing.T) {
		covA100Home(t)
		covA100Fail(t, runCLI(t, t.TempDir(), "", "add-reviewer", "bob", "-c", "12345"), "")
	})
	t.Run("add-reviewer batch member fails", func(t *testing.T) {
		srv, _ := setupTestServer(t)
		srv.StatusHooks["/reviewers"] = http.StatusInternalServerError
		r := runCLI(t, t.TempDir(), "", "add-reviewer", "bob", "carol", "-c", "12345")
		for _, want := range []string{"Failed to add bob", "Failed to add carol"} {
			if !strings.Contains(r.stdout+r.stderr, want) {
				t.Errorf("add-reviewer output missing %q\nstdout:\n%s\nstderr:\n%s", want, r.stdout, r.stderr)
			}
		}
	})
	t.Run("remove-reviewer invalid notify", func(t *testing.T) {
		setupTestServer(t)
		covA100Fail(t, runCLI(t, t.TempDir(), "", "remove-reviewer", "bob", "-c", "12345", "--notify", "bogus"), "")
	})
	t.Run("remove-reviewer without config", func(t *testing.T) {
		covA100Home(t)
		covA100Fail(t, runCLI(t, t.TempDir(), "", "remove-reviewer", "bob", "-c", "12345"), "")
	})
}

func TestCov100AdminReadListAndSearch(t *testing.T) {
	srv, _ := setupTestServer(t)
	covA100AddChange(srv, 55555, "2026-01-13 10:00:00.000000000")
	covA100AddChange(srv, 66666, "2026-01-14 10:00:00.000000000")
	// fakegerrit honors n, so drop it to exercise client-side truncation.
	covA100Proxy(t, srv, func(w http.ResponseWriter, r *http.Request, _ http.Handler) bool {
		if r.URL.Query().Has("n") {
			q := r.URL.Query()
			q.Del("n")
			r.URL.RawQuery = q.Encode()
		}
		return false
	})

	for _, tc := range []struct {
		name string
		args []string
	}{
		{"list empty status defaults to open", []string{"list", "--status", ""}},
		{"team filter appended", []string{"team", "--filter", "topic:caching"}},
		{"list truncates server result", []string{"list", "--limit", "1"}},
		{"list detailed separates changes", []string{"list", "--detailed"}},
		{"search truncates server result", []string{"search", "--limit", "1"}},
		{"search sorts changes within a project", []string{"search"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			covA100OK(t, runCLI(t, t.TempDir(), "", tc.args...))
		})
	}

	t.Run("list without config", func(t *testing.T) {
		covA100Home(t)
		covA100Fail(t, runCLI(t, t.TempDir(), "", "list"), "")
	})
	t.Run("search without config", func(t *testing.T) {
		covA100Home(t)
		covA100Fail(t, runCLI(t, t.TempDir(), "", "search"), "")
	})

	if got := attentionAccountNames(gerrit.ChangeInfo{}); got != nil {
		t.Fatalf("attentionAccountNames(empty) = %v, want nil", got)
	}
	bob := gerrit.ChangeInfo{AttentionSet: map[string]gerrit.AttentionSetEntry{
		"k": {Account: gerrit.AccountInfo{Username: "bob"}},
	}}
	if userInAttentionSet(bob, "alice") {
		t.Fatal("userInAttentionSet matched a user who is not in the set")
	}
}

func TestCov100AdminReadProjectsGroupsFallbacks(t *testing.T) {
	t.Run("projects without config", func(t *testing.T) {
		covA100Home(t)
		covA100Fail(t, runCLI(t, t.TempDir(), "", "projects"), "")
	})
	t.Run("groups without config", func(t *testing.T) {
		covA100Home(t)
		covA100Fail(t, runCLI(t, t.TempDir(), "", "groups"), "")
	})
	t.Run("groups-show without config", func(t *testing.T) {
		covA100Home(t)
		covA100Fail(t, runCLI(t, t.TempDir(), "", "groups-show", "x"), "")
	})
	t.Run("groups-members without config", func(t *testing.T) {
		covA100Home(t)
		covA100Fail(t, runCLI(t, t.TempDir(), "", "groups-members", "x"), "")
	})
	t.Run("groups without name and detail fallbacks", func(t *testing.T) {
		srv, _ := setupTestServer(t)
		yes := true
		srv.Groups["nameless-group"] = gerrit.GroupDetailInfo{
			GroupInfo: gerrit.GroupInfo{
				ID:        "uuid-nameless",
				Options:   &gerrit.GroupOptions{VisibleToAll: &yes},
				CreatedOn: "2026-01-01 00:00:00.000000000",
			},
			Includes: []gerrit.GroupInfo{{ID: "sub-uuid"}},
		}
		srv.Groups[""] = gerrit.GroupDetailInfo{GroupInfo: gerrit.GroupInfo{ID: "uuid-blank-key"}}
		list := runCLI(t, t.TempDir(), "", "groups")
		covA100OK(t, list)
		if !strings.Contains(list.stdout, "uuid-blank-key") {
			t.Errorf("groups listing should show the ID for an unnamed group:\n%s", list.stdout)
		}

		r := runCLI(t, t.TempDir(), "", "groups-show", "nameless-group")
		covA100OK(t, r)
		for _, want := range []string{"Group: uuid-nameless", "Visible to all: Yes", "Created: 2026-01-01", "sub-uuid"} {
			if !strings.Contains(r.stdout, want) {
				t.Errorf("groups-show missing %q:\n%s", want, r.stdout)
			}
		}
	})
}

func TestCov100AdminReadRevisionsAndRelated(t *testing.T) {
	t.Run("revisions outside repo", func(t *testing.T) {
		setupTestServer(t)
		covA100Fail(t, runCLI(t, t.TempDir(), "", "revisions"), "")
	})
	t.Run("revisions without config", func(t *testing.T) {
		covA100Home(t)
		covA100Fail(t, runCLI(t, t.TempDir(), "", "revisions", "12345"), "")
	})
	t.Run("revisions truncates long sha in pretty output", func(t *testing.T) {
		srv, _ := setupTestServer(t)
		long := "abcdef0123456789abcdef0123456789abcdef01"
		srv.Changes["12345"].Revisions[long] = &gerrit.RevisionInfo{
			Number: 4,
			Ref:    "refs/changes/45/12345/4",
			Commit: &gerrit.CommitInfo{Commit: long, Subject: "long sha"},
		}
		r := runCLI(t, t.TempDir(), "", "revisions", "12345")
		covA100OK(t, r)
		if !strings.Contains(r.stdout, "abcdef0") || strings.Contains(r.stdout, long) {
			t.Fatalf("revisions pretty output should use a 7-char sha:\n%s", r.stdout)
		}
	})
	t.Run("related outside repo", func(t *testing.T) {
		setupTestServer(t)
		covA100Fail(t, runCLI(t, t.TempDir(), "", "related"), "")
	})
	t.Run("related without config", func(t *testing.T) {
		covA100Home(t)
		covA100Fail(t, runCLI(t, t.TempDir(), "", "related", "12345"), "")
	})
	t.Run("related with patchset", func(t *testing.T) {
		setupTestServer(t)
		covA100OK(t, runCLI(t, t.TempDir(), "", "related", "12345", "--patchset", "2"))
	})
	t.Run("related fetch fails", func(t *testing.T) {
		srv, _ := setupTestServer(t)
		srv.StatusHooks["/related"] = http.StatusInternalServerError
		covA100Fail(t, runCLI(t, t.TempDir(), "", "related", "12345"), "")
	})
	t.Run("related null response", func(t *testing.T) {
		srv, _ := setupTestServer(t)
		covA100Proxy(t, srv, func(w http.ResponseWriter, r *http.Request, _ http.Handler) bool {
			if strings.HasSuffix(r.URL.Path, "/related") {
				covA100Reply(w, "null")
				return true
			}
			return false
		})
		covA100OK(t, runCLI(t, t.TempDir(), "", "related", "12345"))
	})
	t.Run("related canceled after submitted-together request", func(t *testing.T) {
		setupTestServer(t)
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)

		var closedCount atomic.Int32
		ready := make(chan struct{})
		origNewClient := newGerritClient
		t.Cleanup(func() { newGerritClient = origNewClient })
		newGerritClient = func(cfg *config.Config, ua string) (*gerrit.Client, error) {
			rt := covA100RoundTripFunc(func(req *http.Request) (*http.Response, error) {
				if strings.HasSuffix(req.URL.Path, "/submitted_together") {
					select {
					case <-ready:
					case <-time.After(5 * time.Second):
					}
					cancel()
					return nil, context.Canceled
				}
				resp, err := http.DefaultTransport.RoundTrip(req)
				if err != nil {
					return nil, err
				}
				resp.Body = &covA100NotifyCloseBody{
					ReadCloser: resp.Body,
					onClose: func() {
						if closedCount.Add(1) == 2 {
							close(ready)
						}
					},
				}
				return resp, nil
			})
			return gerrit.NewClientWith(cfg.NormalizedHost(), cfg.AuthHeader(), rt), nil
		}

		var out, errb bytes.Buffer
		env := &Env{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errb, Sleep: func(context.Context, time.Duration) error { return nil }}
		if code := Execute(ctx, []string{"related", "12345"}, env); code == 0 {
			t.Fatalf("related succeeded after cancellation\nstdout:\n%s\nstderr:\n%s", out.String(), errb.String())
		}
	})
}

type covA100RoundTripFunc func(*http.Request) (*http.Response, error)

func (f covA100RoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type covA100NotifyCloseBody struct {
	io.ReadCloser
	once    sync.Once
	onClose func()
}

func (b *covA100NotifyCloseBody) Close() error {
	err := b.ReadCloser.Close()
	b.once.Do(b.onClose)
	return err
}

type covA100TriggerReader struct {
	r      io.Reader
	once   sync.Once
	onRead func()
}

func (tr *covA100TriggerReader) Read(p []byte) (int, error) {
	tr.once.Do(tr.onRead)
	return tr.r.Read(p)
}

func TestCov100AdminReadTreeErrors(t *testing.T) {
	t.Run("invalid gerrit ref from server", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		r.srv.Changes["12345"].Revisions["rev3sha"].Ref = "not-a-gerrit-ref"
		covA100Fail(t, runCLI(t, r.clone, "", "tree", "setup", "12345"), "Invalid Gerrit ref")
	})
	t.Run("worktree add fails on a dangling symlink at the target path", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		dir := filepath.Join(r.clone, ".ger")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(r.clone, "missing-target"), filepath.Join(dir, "12345")); err != nil {
			t.Fatal(err)
		}
		covA100Fail(t, runCLI(t, r.clone, "", "tree", "setup", "12345"), "Failed to create worktree")
	})
}

func TestCov100AdminReadDoctor(t *testing.T) {
	t.Run("nil account summary", func(t *testing.T) {
		if got := formatAccountSummary(nil); got != "authenticated" {
			t.Fatalf("formatAccountSummary(nil) = %q", got)
		}
	})

	checkStatus := func(checks []doctorCheck, name string) doctorCheck {
		t.Helper()
		for _, c := range checks {
			if c.Name == name {
				return c
			}
		}
		t.Fatalf("doctor check %q missing from %#v", name, checks)
		return doctorCheck{}
	}

	t.Run("client construction fails", func(t *testing.T) {
		setupTestServer(t)
		orig := newGerritClient
		newGerritClient = func(*config.Config, string) (*gerrit.Client, error) {
			return nil, errors.New("client boom")
		}
		t.Cleanup(func() { newGerritClient = orig })

		var buf bytes.Buffer
		env := &Env{WorkDir: t.TempDir(), Stdout: &buf, Stderr: &buf, Version: "test"}
		c := checkStatus(runDoctorChecks(context.Background(), env), "gerrit_auth")
		if c.Status != "fail" || !strings.Contains(c.Detail, "client boom") {
			t.Fatalf("gerrit_auth = %#v", c)
		}
	})

	t.Run("server version fails after auth", func(t *testing.T) {
		srv, _ := setupTestServer(t)
		srv.StatusHooks["/config/server"] = http.StatusInternalServerError
		var buf bytes.Buffer
		env := &Env{WorkDir: t.TempDir(), Stdout: &buf, Stderr: &buf, Version: "test"}
		c := checkStatus(runDoctorChecks(context.Background(), env), "server_version")
		if c.Status != "fail" {
			t.Fatalf("server_version = %#v", c)
		}
	})

	t.Run("commit-msg hook path is a file", func(t *testing.T) {
		setupTestServer(t)
		repo := t.TempDir()
		if out, err := exec.Command("git", "init", "-q", repo).CombinedOutput(); err != nil {
			t.Fatalf("git init: %v\n%s", err, out)
		}
		hooks := filepath.Join(repo, ".git", "hooks")
		if err := os.RemoveAll(hooks); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(hooks, []byte("not a directory\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		env := &Env{WorkDir: repo, Stdout: &buf, Stderr: &buf, Version: "test"}
		c := checkStatus(runDoctorChecks(context.Background(), env), "commit_msg_hook")
		if c.Status != "warn" {
			t.Fatalf("commit_msg_hook = %#v", c)
		}
	})
}

func TestCov100AdminReadChangesExtAndAdmin(t *testing.T) {
	if isHex40(strings.Repeat("g", 40)) {
		t.Fatal("isHex40 accepted non-hex characters")
	}

	t.Run("create-change surfaces server error", func(t *testing.T) {
		srv, _ := setupTestServer(t)
		srv.StatusHooks["/changes"] = http.StatusInternalServerError
		covA100Fail(t, runCLI(t, t.TempDir(), "", "create-change", "--project", "demo-repo", "--branch", "main", "--subject", "x"), "")
	})

	t.Run("edit put stdin read error", func(t *testing.T) {
		setupTestServer(t)
		var out, errb bytes.Buffer
		env := &Env{Stdin: covA100ErrReader{}, Stdout: &out, Stderr: &errb, Sleep: func(context.Context, time.Duration) error { return nil }}
		if code := Execute(context.Background(), []string{"edit", "put", "12345", "file.txt"}, env); code == 0 {
			t.Fatalf("edit put succeeded with unreadable stdin\nstdout:\n%s\nstderr:\n%s", out.String(), errb.String())
		}
	})

	t.Run("check with null problems", func(t *testing.T) {
		srv, _ := setupTestServer(t)
		covA100Proxy(t, srv, func(w http.ResponseWriter, r *http.Request, _ http.Handler) bool {
			if strings.HasSuffix(r.URL.Path, "/check") {
				covA100Reply(w, `{"_number":12345,"problems":null}`)
				return true
			}
			return false
		})
		covA100OK(t, runCLI(t, t.TempDir(), "", "check", "12345"))
	})

	t.Run("config check-consistency rejects --fix without --changes", func(t *testing.T) {
		setupTestServer(t)
		covA100Fail(t, runCLI(t, t.TempDir(), "", "config", "check-consistency", "--accounts", "--fix"), "--fix requires --changes")
	})
}

func TestCov100AdminReadCI(t *testing.T) {
	t.Run("retrigger prompt cannot save config", func(t *testing.T) {
		srv, _ := setupTestServer(t)
		cfgDir := t.TempDir()
		b, err := json.Marshal(map[string]string{"host": srv.URL, "username": "alice", "password": "pw"})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(cfgDir, "config.json"), b, 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("GER_CONFIG_DIR", cfgDir)
		notADir := filepath.Join(t.TempDir(), "not-a-dir")
		if err := os.WriteFile(notADir, []byte("file"), 0o600); err != nil {
			t.Fatal(err)
		}
		var out, errb bytes.Buffer
		env := &Env{
			Stdin: &covA100TriggerReader{
				r: strings.NewReader("recheck\n"),
				onRead: func() {
					t.Setenv("GER_CONFIG_DIR", notADir)
				},
			},
			Stdout: &out,
			Stderr: &errb,
			Sleep:  func(context.Context, time.Duration) error { return nil },
		}
		code := Execute(context.Background(), []string{"retrigger", "12345"}, env)
		if code == 0 || !strings.Contains(errb.String(), "Failed to create config directory") {
			t.Fatalf("expected config write failure, got code=%d stderr=%q", code, errb.String())
		}
	})

	t.Run("extract-url outside repo without change id", func(t *testing.T) {
		setupTestServer(t)
		covA100Fail(t, runCLI(t, t.TempDir(), "", "extract-url", "foo"), "")
	})
	t.Run("extract-url without config", func(t *testing.T) {
		covA100Home(t)
		covA100Fail(t, runCLI(t, t.TempDir(), "", "extract-url", "foo", "12345"), "")
	})
	t.Run("extract-url comment fetch fails", func(t *testing.T) {
		srv, _ := setupTestServer(t)
		srv.StatusHooks["/comments"] = http.StatusInternalServerError
		covA100Fail(t, runCLI(t, t.TempDir(), "", "extract-url", "foo", "12345", "--include-comments"), "")
	})
}

func TestCov100AdminReadRootSeams(t *testing.T) {
	t.Run("version from build info", func(t *testing.T) {
		if Version != "" {
			t.Skip("Version set at build time")
		}
		orig := readBuildInfo
		readBuildInfo = func() (*debug.BuildInfo, bool) {
			return &debug.BuildInfo{Main: debug.Module{Version: "v9.9.9"}}, true
		}
		t.Cleanup(func() { readBuildInfo = orig })
		if got := resolveVersion(); got != "v9.9.9" {
			t.Fatalf("resolveVersion() = %q, want v9.9.9", got)
		}
	})

	t.Run("client construction error reaches command", func(t *testing.T) {
		setupTestServer(t)
		orig := newGerritClient
		newGerritClient = func(*config.Config, string) (*gerrit.Client, error) {
			return nil, errors.New("client boom")
		}
		t.Cleanup(func() { newGerritClient = orig })
		covA100Fail(t, runCLI(t, t.TempDir(), "", "show", "12345"), "client boom")
	})

	t.Run("terminal stdin is not read", func(t *testing.T) {
		f, err := os.Open(os.DevNull)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = f.Close() })
		orig := isTerminal
		isTerminal = func(int) bool { return true }
		t.Cleanup(func() { isTerminal = orig })

		env := &Env{Stdin: f}
		data, ok, err := env.readPipedStdin(context.Background())
		if err != nil || ok || data != "" {
			t.Fatalf("readPipedStdin(tty) = %q, %v, %v; want empty, false, nil", data, ok, err)
		}
	})

	t.Run("trees propagates git worktree list failure", func(t *testing.T) {
		binDir := t.TempDir()
		fakeGit := filepath.Join(binDir, "git")
		script := "#!/bin/sh\nif [ \"$1\" = \"worktree\" ]; then\n  echo \"worktree failure\" >&2\n  exit 1\nfi\necho true\nexit 0\n"
		if err := os.WriteFile(fakeGit, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
		covA100Fail(t, runCLI(t, t.TempDir(), "", "trees"), "Failed to list worktrees")
	})
}
