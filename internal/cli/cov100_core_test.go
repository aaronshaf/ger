package cli

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/aaronshaf/ger/internal/apperr"
	"github.com/aaronshaf/ger/internal/config"
	"github.com/aaronshaf/ger/internal/fakegerrit"
	"github.com/aaronshaf/ger/internal/gerrit"
	"github.com/aaronshaf/ger/internal/git"
)

func cov100DropConfig(t *testing.T) {
	t.Helper()
	home := os.Getenv("HOME")
	if err := os.Remove(filepath.Join(home, ".ger", "config.json")); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

func cov100AddDiffBaseFiles(srv *fakegerrit.Server, names ...string) {
	for _, n := range names {
		srv.BaseFiles["12345:2"][n] = gerrit.FileInfo{Status: "M", LinesInserted: 1}
		srv.BaseFileDiffs["2:"+n] = &gerrit.FileDiffContent{
			Content: []gerrit.DiffContentSection{{AB: []string{"line one", "line two"}}},
		}
	}
}

// cov100PointConfigAt swaps ~/.ger/config.json host to point at proxyURL.
func cov100PointConfigAt(t *testing.T, proxyURL string) {
	t.Helper()
	home := os.Getenv("HOME")
	cfgPath := filepath.Join(home, ".ger", "config.json")
	cfgBytes, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(cfgBytes, &cfg); err != nil {
		t.Fatal(err)
	}
	oldHost, _ := cfg["host"].(string)
	if oldHost == "" {
		t.Fatal("config host missing")
	}
	if err := os.WriteFile(cfgPath, []byte(strings.Replace(string(cfgBytes), oldHost, proxyURL, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
}

// cov100ProxyFailGetChangeOnly returns a proxy that 500s GET /a/changes/{id} detail only.
func cov100ProxyFailGetChangeOnly(t *testing.T, inner *fakegerrit.Server) *httptest.Server {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/a/changes/") {
			rest := strings.TrimPrefix(r.URL.Path, "/a/changes/")
			if rest != "" && !strings.Contains(rest, "/") {
				http.Error(w, "simulated GetChange failure", http.StatusInternalServerError)
				return
			}
		}
		inner.Server.Config.Handler.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)
	return ts
}

func TestCov100StateAndVotePaths(t *testing.T) {
	home := t.TempDir()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/a/") {
			http.NotFound(w, r)
			return
		}
		if user, pass, ok := r.BasicAuth(); !ok || user != fakegerrit.Username || pass != fakegerrit.Password {
			http.Error(w, "auth", http.StatusUnauthorized)
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/a/changes/42" {
			http.NotFound(w, r)
			return
		}
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/abandon") {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_, _ = w.Write([]byte(")]}'\n{}\n"))
			return
		}
		if r.Method == http.MethodPost && (strings.HasSuffix(r.URL.Path, "/wip") || strings.HasSuffix(r.URL.Path, "/ready")) {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_, _ = w.Write([]byte(")]}'\n{}\n"))
			return
		}
		http.Error(w, "not found", http.StatusNotFound)
	}))
	t.Cleanup(ts.Close)
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GER_CONFIG_DIR", "")
	writeTestConfig(t, home, ts.URL)

	r := runCLI(t, "", "", "abandon", "42", "-m", "bye", "--xml")
	r.wantCode(t, 0)
	r.wantOut(t, "<change_id>42</change_id>", "<message><![CDATA[bye]]></message>")

	r = runCLI(t, "", "", "abandon", "42", "-m", "done")
	r.wantCode(t, 0)
	r.wantOut(t, "Abandoned change 42", "Message: done")

	runCLI(t, "", "", "set-wip", "42", "-m", "wip", "--json").wantOut(t, `"change_id": "42"`, `"message": "wip"`)
	runCLI(t, "", "", "set-wip", "42", "--xml", "-m", "wip").wantOut(t, "<change_id>42</change_id>", "<message><![CDATA[wip]]></message>")
	runCLI(t, "", "", "set-wip", "42", "-m", "wip").wantOut(t, "Marked change 42", "Message: wip")

	cov100DropConfig(t)
	runCLI(t, "", "", "abandon", "12345").wantCode(t, 2)
	runCLI(t, "", "", "restore", "12345").wantCode(t, 2)
	runCLI(t, "", "", "set-ready", "12345").wantCode(t, 2)
	runCLI(t, "", "", "rebase", "12345").wantCode(t, 2)
	runCLI(t, "", "", "submit", "12345").wantCode(t, 2)
	runCLI(t, "", "", "topic", "12345").wantCode(t, 2)
	runCLI(t, "", "", "vote", "12345", "--code-review", "1").wantCode(t, 2)

	setupTestServer(t)
	runCLI(t, t.TempDir(), "", "abandon").wantCode(t, 1)
	runCLI(t, t.TempDir(), "", "restore").wantCode(t, 1)
	runCLI(t, t.TempDir(), "", "rebase").wantCode(t, 1)
	runCLI(t, t.TempDir(), "", "submit").wantCode(t, 1)
	runCLI(t, t.TempDir(), "", "topic").wantCode(t, 1)
	runCLI(t, t.TempDir(), "", "vote", "--code-review", "1").wantCode(t, 1)

	runCLI(t, "", "", "rebase", "12345", "--base", "main").wantOut(t, "Base: main")

	srv, _ := setupTestServer(t)
	f := false
	srv.Changes["12345"].Submittable = &f
	srv.Changes["12345"].Status = "MERGED"
	mergeable := false
	srv.Changes["12345"].Mergeable = &mergeable
	runCLI(t, "", "", "submit", "12345").wantCode(t, apperr.ExitError)

	srv2, _ := setupTestServer(t)
	f = false
	srv2.Changes["12345"].Submittable = &f
	srv2.Changes["12345"].Status = "NEW"
	mergeable = false
	srv2.Changes["12345"].Mergeable = &mergeable
	srv2.StatusHooks["mergeable"] = http.StatusInternalServerError
	runCLI(t, "", "", "submit", "12345", "--json").wantOut(t, "merge conflicts")

	srv2b, _ := setupTestServer(t)
	srv2b.Changes["12345"].Submittable = &f
	srv2b.Changes["12345"].Status = "NEW"
	srv2b.Changes["12345"].Mergeable = nil
	tsBlock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/mergeable") {
			<-r.Context().Done()
			return
		}
		srv2b.Server.Config.Handler.ServeHTTP(w, r)
	}))
	t.Cleanup(tsBlock.Close)
	cfgBytes, _ := os.ReadFile(filepath.Join(os.Getenv("HOME"), ".ger", "config.json"))
	_ = os.WriteFile(filepath.Join(os.Getenv("HOME"), ".ger", "config.json"), []byte(strings.Replace(string(cfgBytes), srv2b.URL, tsBlock.URL, 1)), 0o600)
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(20*time.Millisecond, cancel)
	var errb strings.Builder
	env := &Env{Stdin: strings.NewReader(""), Stdout: &strings.Builder{}, Stderr: &errb, Sleep: func(context.Context, time.Duration) error { return nil }}
	if code := Execute(ctx, []string{"submit", "12345"}, env); code != apperr.ExitInterrupted {
		t.Fatalf("canceled submit exit = %d stderr=%q", code, errb.String())
	}

	setupTestServer(t)

	srv4, _ := setupTestServer(t)
	tr := true
	srv4.Changes["12345"].Submittable = &tr
	srv4.StatusHooks["/submit"] = http.StatusInternalServerError
	runCLI(t, "", "", "submit", "12345").wantCode(t, apperr.ExitNetwork)

	srv5, _ := setupTestServer(t)
	srv5.StatusHooks["/topic"] = http.StatusInternalServerError
	runCLI(t, "", "", "topic", "12345", "--delete").wantCode(t, apperr.ExitNetwork)
	srv5.StatusHooks["/topic"] = 0
	delete(srv5.Topics, "12345")
	srv5.StatusHooks["topic"] = http.StatusInternalServerError
	runCLI(t, "", "", "topic", "12345", "x").wantCode(t, apperr.ExitNetwork)

	srv6, _ := setupTestServer(t)
	srv6.StatusHooks["/revisions/current/review"] = http.StatusInternalServerError
	runCLI(t, "", "", "vote", "12345", "--code-review", "2", "-m", "LGTM", "--xml").wantCode(t, apperr.ExitNetwork)
	setupTestServer(t)
	runCLI(t, "", "", "vote", "12345", "--code-review", "2", "-m", "LGTM").wantOut(t, "Message: LGTM")
}

func TestCov100ActionsDraftsCatCommentReview(t *testing.T) {
	setupTestServer(t)
	cov100DropConfig(t)
	runCLI(t, "", "", "revert", "12345").wantCode(t, 2)
	runCLI(t, "", "", "move", "12345", "--branch", "x").wantCode(t, 2)
	runCLI(t, "", "", "cherry-pick", "12345", "--branch", "x").wantCode(t, 2)
	runCLI(t, "", "", "private", "12345").wantCode(t, 2)
	runCLI(t, t.TempDir(), "", "revert").wantCode(t, 1)
	runCLI(t, t.TempDir(), "", "move", "--branch", "b").wantCode(t, 1)
	runCLI(t, t.TempDir(), "", "cherry-pick", "--branch", "b").wantCode(t, 1)
	runCLI(t, t.TempDir(), "", "private").wantCode(t, 1)

	setupTestServer(t)
	runCLI(t, "", "", "cherry-pick", "12345", "--branch", " ").wantCode(t, 64)

	srv, _ := setupTestServer(t)
	srv.StatusHooks["/revert"] = http.StatusInternalServerError
	runCLI(t, "", "", "revert", "12345").wantCode(t, apperr.ExitNetwork)
	srv.StatusHooks["/move"] = http.StatusInternalServerError
	runCLI(t, "", "", "move", "12345", "--branch", "rel").wantCode(t, apperr.ExitNetwork)
	srv.StatusHooks["/cherrypick"] = http.StatusInternalServerError
	runCLI(t, "", "", "cherry-pick", "12345", "--branch", "rel").wantCode(t, apperr.ExitNetwork)
	srv.StatusHooks["/private"] = http.StatusInternalServerError
	runCLI(t, "", "", "private", "12345").wantCode(t, apperr.ExitNetwork)
	srv.StatusHooks["/private"] = 0
	srv.StatusHooks["/unprivate"] = http.StatusInternalServerError
	runCLI(t, "", "", "private", "12345", "--remove").wantCode(t, apperr.ExitNetwork)

	setupTestServer(t)
	runCLI(t, "", "", "drafts").wantCode(t, 1)
	runCLI(t, "", "", "drafts", "add", "12345", "--reply-to", " ", "--file", "x", "-m", "m").wantCode(t, 64)
	runCLI(t, "", "", "drafts", "delete", " ", "-c", "12345").wantCode(t, 64)
	runCLI(t, "", "", "drafts", "delete", "d1", "-c", "12345", "--patchset", "0").wantCode(t, 64)
	runCLI(t, "", "", "cat", " ", "-c", "12345").wantCode(t, 64)

	cov100DropConfig(t)
	runCLI(t, "", "", "drafts", "12345").wantCode(t, 2)
	runCLI(t, "", "", "drafts", "add", "12345", "--file", "x", "-m", "m").wantCode(t, 2)
	runCLI(t, "", "", "drafts", "publish", "12345").wantCode(t, 2)
	runCLI(t, "", "", "cat", "x.go", "-c", "12345").wantCode(t, 2)
	runCLI(t, t.TempDir(), "", "drafts").wantCode(t, 1)
	runCLI(t, t.TempDir(), "", "cat", "main.go").wantCode(t, 1)

	srv2, _ := setupTestServer(t)
	srv2.Drafts["12345"] = map[string][]gerrit.CommentInfo{
		"src/cache.go": {{
			ID: "draft_side_reply", PatchSet: 2, Side: "REVISION", InReplyTo: "c_threadB_root",
			Line: 10, Message: "draft side",
		}},
	}
	runCLI(t, "", "", "drafts", "12345", "--xml").wantOut(t, "<side>REVISION</side>", "<in_reply_to>")

	srv3, _ := setupTestServer(t)
	srv3.StatusHooks["/drafts"] = http.StatusInternalServerError
	runCLI(t, "", "", "drafts", "add", "12345", "--file", "main.go", "-m", "x").wantCode(t, apperr.ExitNetwork)
	srv3.StatusHooks["/drafts"] = 0
	srv3.StatusHooks["/comments"] = http.StatusInternalServerError
	runCLI(t, "", "", "drafts", "add", "12345", "--reply-to", "c_threadB_root", "-m", "x").wantCode(t, apperr.ExitNetwork)

	srv4, _ := setupTestServer(t)
	srv4.StatusHooks["/revisions/3/drafts/d_ps3_1"] = http.StatusInternalServerError
	runCLI(t, "", "", "drafts", "delete", "d_ps3_1", "-c", "12345").wantCode(t, apperr.ExitNetwork)

	cov100DropConfig(t)
	runCLI(t, "", "", "drafts", "delete", "d_ps3_1", "-c", "12345").wantCode(t, 2)

	srv5, _ := setupTestServer(t)
	srv5.StatusHooks["/revisions/current/review"] = http.StatusInternalServerError
	runCLI(t, "", "", "drafts", "publish", "12345", "-m", "hi", "--notify", "owner", "--xml").wantCode(t, apperr.ExitNetwork)

	_, _ = setupTestServer(t)
	runCLI(t, "", "", "drafts", "publish", "12345", "--notify", "owner").wantOut(t, "Notify: OWNER")

	setupTestServer(t)
	runCLI(t, "", "", "cat", "src/cache.go", "-c", "12345", "--parent", "1", "--json").wantOut(t, `"parent": 1`)
	runCLI(t, "", "", "cat", "src/cache.go", "-c", "12345", "--parent", "1", "--xml").wantOut(t, "<parent>1</parent>")

	srv6, _ := setupTestServer(t)
	runCLI(t, "", "", "drafts", "add", "12345", "--file", "main.go", "--line", "3", "-m", "line draft")
	runCLI(t, "", "", "drafts", "add", "12345", "--file", "main.go", "--unresolved=false", "-m", "resolved draft", "--json").wantCode(t, 0)
	srv6.StatusHooks["/revisions/"] = http.StatusInternalServerError
	runCLI(t, "", "", "drafts", "add", "12345", "--file", "main.go", "-m", "fail").wantCode(t, apperr.ExitNetwork)

	if _, _, err := parseBatchPayload(`{"message":"top","comments": broken}`); err == nil {
		t.Fatal("expected invalid object wrapper error")
	}

	setupTestServer(t)
	runCLI(t, "", "", "comment", "12345").wantCode(t, 64)
	cov100DropConfig(t)
	runCLI(t, "", "", "comment", "12345", "-m", "x").wantCode(t, 2)

	setupTestServer(t)
	envStdin := &Env{Stdin: cov95FailingReader{}, Stdout: &strings.Builder{}, Stderr: &strings.Builder{}}
	cmd := newCommentCmd(envStdin)
	cmd.SetArgs([]string{"12345"})
	cmd.SetOut(envStdin.Stdout)
	cmd.SetErr(envStdin.Stderr)
	if err := cmd.ExecuteContext(context.Background()); err == nil {
		t.Fatal("expected stdin read error")
	}

	runCLI(t, "", "", "comment", "12345", "--reply-to", "c_threadB_root", "-m", "x").wantCode(t, 0)

	srv7, _ := setupTestServer(t)
	srv7.StatusHooks["/comments"] = http.StatusInternalServerError
	runCLI(t, "", "", "comment", "12345", "--reply-to", "c_threadB_root", "-m", "x").wantCode(t, apperr.ExitNetwork)

	srv8, _ := setupTestServer(t)
	ts8 := cov100ProxyFailGetChangeOnly(t, srv8)
	cov100PointConfigAt(t, ts8.URL)
	runCLI(t, "", "", "comment", "12345", "--reply-to", "c_threadB_root", "-m", "x").wantCode(t, apperr.ExitNetwork)

	srv8b, _ := setupTestServer(t)
	srv8b.StatusHooks["/revisions/2/review"] = http.StatusInternalServerError
	runCLI(t, "", "", "comment", "12345", "--reply-to", "c_threadB_root", "-m", "x").wantCode(t, apperr.ExitNetwork)

	srv9, _ := setupTestServer(t)
	srv9.StatusHooks["/revisions/current/review"] = http.StatusInternalServerError
	runCLI(t, "", "", "comment", "12345", "--file", "src/cache.go", "--line", "10", "-m", "inline").wantCode(t, apperr.ExitNetwork)

	longMsg := strings.Repeat("こ", 60)
	srv10, _ := setupTestServer(t)
	srv10.StatusHooks["/revisions/current/review"] = http.StatusInternalServerError
	r := runCLI(t, "", "", "comment", "12345", "-m", longMsg)
	r.wantCode(t, apperr.ExitNetwork)
	if !strings.Contains(r.stderr, "...") {
		t.Fatalf("expected truncated preview in error, got %q", r.stderr)
	}

	setupTestServer(t)
	runCLI(t, "", "", "comment", "12345", "--file", "src/cache.go", "-m", "file only").wantOut(t, "File: src/cache.go", "Message: file only")

	setupTestServer(t)
	cov100DropConfig(t)
	batch := `[{"file":"src/cache.go","line":10,"message":"b","side":"REVISION"}]`
	runCLI(t, "", batch, "comment", "12345", "--batch").wantCode(t, 2)

	srv11, _ := setupTestServer(t)
	srv11.StatusHooks["/comments"] = http.StatusInternalServerError
	replyBatch := `[{"in_reply_to":"c_commit_ps1","message":"fail"}]`
	runCLI(t, "", replyBatch, "comment", "12345", "--batch").wantCode(t, apperr.ExitNetwork)

	srv12, _ := setupTestServer(t)
	srv12.StatusHooks["/changes/12345"] = http.StatusInternalServerError
	runCLI(t, "", batch, "comment", "12345", "--batch").wantCode(t, apperr.ExitNetwork)

	mixed := `[{"in_reply_to":"c_commit_ps1","message":"ps1"},{"file":"src/cache.go","line":5,"message":"cur","side":"REVISION"}]`
	srv13, _ := setupTestServer(t)
	srv13.StatusHooks["/revisions/1/review"] = 0
	srv13.StatusHooks["/revisions/3/review"] = http.StatusInternalServerError
	runCLI(t, "", mixed, "comment", "12345", "--batch").wantCode(t, apperr.ExitNetwork)

	setupTestServer(t)
	runCLI(t, "", batch, "comment", "12345", "--batch", "--xml").wantOut(t, "<side>REVISION</side>")
	runCLI(t, "", mixed, "comment", "12345", "--batch").wantOut(t, "patchset(s)")

	runCLI(t, "", "", "review", "12345", "--code-review", "1").wantCode(t, 0)
	cov100DropConfig(t)
	runCLI(t, "", "", "review", "12345", "-m", "x").wantCode(t, 2)

	setupTestServer(t)
	rReview := runCLI(t, "", "", "review", "12345", "--remove-attention", " ")
	rReview.wantCode(t, 64)

	ctx2, cancel2 := context.WithCancel(context.Background())
	cancel2()
	env2 := &Env{Stdin: strings.NewReader(""), Stdout: &strings.Builder{}, Stderr: &strings.Builder{}}
	if code := Execute(ctx2, []string{"review", "12345", "-m", "x"}, env2); code != apperr.ExitInterrupted {
		t.Fatalf("review stdin cancel exit = %d", code)
	}

	srv14, _ := setupTestServer(t)
	srv14.StatusHooks["/comments"] = http.StatusInternalServerError
	runCLI(t, "", `[{"in_reply_to":"c_commit_ps1","message":"fail"}]`, "review", "12345", "--batch", "--code-review", "2").wantCode(t, apperr.ExitNetwork)

	srv15, _ := setupTestServer(t)
	srv15.StatusHooks["/revisions/1/review"] = 0
	srv15.StatusHooks["/revisions/3/review"] = http.StatusInternalServerError
	oldPS := `[{"in_reply_to":"c_commit_ps1","message":"on ps1"}]`
	runCLI(t, "", oldPS, "review", "12345", "--batch", "--code-review", "2", "-m", "hi").wantCode(t, apperr.ExitNetwork)

	setupTestServer(t)
	wrapper := `{"message":"from stdin","comments":[{"file":"src/cache.go","line":2,"message":"n"}]}`
	runCLI(t, "", wrapper, "review", "12345", "--batch", "--code-review", "1", "--json").wantOut(t, `"message": "from stdin"`)

	srv16, _ := setupTestServer(t)
	srv16.StatusHooks["/revisions/current/review"] = http.StatusInternalServerError
	runCLI(t, "", "", "review", "12345", "-m", "fail").wantCode(t, apperr.ExitNetwork)

	setupTestServer(t)
	runCLI(t, "", "", "review", "12345", "-m", "w", "--wip", "--json").wantOut(t, `"wip": true`)
	runCLI(t, "", "", "review", "12345", "-m", "w", "--ready", "--notify", "owner", "--tag", "mytag", "--xml").
		wantOut(t, "<ready>true</ready>", "<notify>OWNER</notify>", "<tag><![CDATA[mytag]]></tag>")
	runCLI(t, "", "", "review", "12345", "-m", "w", "--ready", "--notify", "owner", "--tag", "mytag").
		wantOut(t, "State: ready", "Notify: OWNER", "Tag: mytag")
	runCLI(t, "", "", "review", "12345", "-m", "w", "--wip").wantOut(t, "State: wip")
}

func TestCov100CommentsAndSetup(t *testing.T) {
	srv, _ := setupTestServer(t)
	srv.Comments["12345"]["src/cache.go"][0].PatchSet = 0
	runCLI(t, "", "", "comments", "12345", "--json").wantCode(t, 0)

	srv2, _ := setupTestServer(t)
	srv2.RobotComments["12345"] = map[string][]gerrit.RobotCommentInfo{
		"src/cache.go": {{
			RobotID: "",
			CommentInfo: gerrit.CommentInfo{
				ID: "r0", Line: 5, Message: "robot said",
			},
		}},
	}
	runCLI(t, "", "", "comments", "12345", "--robot").wantOut(t, "Robot")

	cov100DropConfig(t)
	runCLI(t, "", "", "comments", "12345").wantCode(t, 2)
	runCLI(t, t.TempDir(), "", "comments").wantCode(t, 1)

	srv3, _ := setupTestServer(t)
	srv3.StatusHooks["/robotcomments"] = http.StatusInternalServerError
	runCLI(t, "", "", "comments", "12345", "--robot").wantCode(t, apperr.ExitNetwork)

	srv4, _ := setupTestServer(t)
	ts4 := cov100ProxyFailGetChangeOnly(t, srv4)
	cov100PointConfigAt(t, ts4.URL)
	runCLI(t, "", "", "comments", "12345", "--current").wantCode(t, apperr.ExitNetwork)

	srv5, _ := setupTestServer(t)
	ch := srv5.Changes["12345"]
	ch.CurrentRevision = "missing"
	srv5.Comments["12345"] = map[string][]gerrit.CommentInfo{
		"src/cache.go": {{ID: "only_ps2", PatchSet: 2, Message: "ps2 only"}},
	}
	runCLI(t, "", "", "comments", "12345", "--current", "--json").wantOut(t, `"id": "only_ps2"`)

	srv6, _ := setupTestServer(t)
	srv6.Comments["12345"] = map[string][]gerrit.CommentInfo{}
	runCLI(t, "", "", "comments", "12345", "--unresolved").wantOut(t, "No unresolved comments")
	runCLI(t, "", "", "comments", "12345", "--patchset", "9").wantOut(t, "No comments found on patchset 9")

	setupTestServer(t)
	oldTerm := isTerminal
	oldPass := readPassword
	oldNGC := newGerritClient
	t.Cleanup(func() {
		isTerminal = oldTerm
		readPassword = oldPass
		newGerritClient = oldNGC
	})

	isTerminal = func(int) bool { return true }
	readPassword = func(int) ([]byte, error) { return []byte(fakegerrit.Password), nil }
	stdinPath := filepath.Join(t.TempDir(), "tty-stdin")
	if err := os.WriteFile(stdinPath, []byte("\n\n\n\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	osFile, err := os.Open(stdinPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = osFile.Close() })
	var out strings.Builder
	env := &Env{Stdin: osFile, Stdout: &out, Stderr: &strings.Builder{}, Version: "test"}
	if err := runSetup(context.Background(), env); err != nil {
		t.Fatalf("runSetup: %v", err)
	}
	if !strings.Contains(out.String(), "Successfully authenticated") {
		t.Fatalf("TTY setup out: %s", out.String())
	}

	setupTestServer(t)
	isTerminal = func(int) bool { return true }
	readPassword = func(int) ([]byte, error) { return []byte(""), nil }
	stdinPath2 := filepath.Join(t.TempDir(), "tty-stdin2")
	if err := os.WriteFile(stdinPath2, []byte("\n\n\n\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	osFile2, err := os.Open(stdinPath2)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = osFile2.Close() })
	out2 := &strings.Builder{}
	if err := runSetup(context.Background(), &Env{Stdin: osFile2, Stdout: out2, Stderr: &strings.Builder{}, Version: "test"}); err != nil {
		t.Fatalf("runSetup keep password: %v", err)
	}

	setupTestServer(t)
	isTerminal = func(int) bool { return true }
	readPassword = func(int) ([]byte, error) { return nil, errors.New("tty fail") }
	stdinPath3 := filepath.Join(t.TempDir(), "tty-stdin3")
	if err := os.WriteFile(stdinPath3, []byte("\n\n\n\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	osFile3, err := os.Open(stdinPath3)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = osFile3.Close() })
	if err := runSetup(context.Background(), &Env{Stdin: osFile3, Stdout: &strings.Builder{}, Stderr: &strings.Builder{}, Version: "test"}); err == nil || !strings.Contains(err.Error(), "Setup cancelled") {
		t.Fatalf("want setup cancelled from readPassword, got %v", err)
	}

	isTerminal = func(int) bool { return true }
	newGerritClient = func(*config.Config, string) (*gerrit.Client, error) {
		return nil, errors.New("client build failed")
	}
	srvSetup, srvHome := setupTestServer(t)
	if err := os.Remove(filepath.Join(srvHome, ".ger", "config.json")); err != nil {
		t.Fatal(err)
	}
	r := runCLI(t, "", srvSetup.URL+"\nalice\n"+fakegerrit.Password+"\n\n", "setup")
	if r.code == 0 {
		t.Fatalf("expected setup failure, got success: %s", r.stdout)
	}
	if !strings.Contains(r.stderr, "client build failed") && !strings.Contains(r.stdout+r.stderr, "client build failed") {
		t.Fatalf("expected client error: %q %q", r.stdout, r.stderr)
	}
}

func TestCov100GitOpenAndDiff(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX git helpers")
	}
	covGTEnv(t)

	r := covGTNewRepo(t, true)
	base := r.srv.Changes["12345"]
	revInfo := base.Revisions["rev3sha"]
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if !strings.HasPrefix(req.URL.Path, "/a/") {
			http.NotFound(w, req)
			return
		}
		if user, pass, ok := req.BasicAuth(); !ok || user != fakegerrit.Username || pass != fakegerrit.Password {
			http.Error(w, "auth", http.StatusUnauthorized)
			return
		}
		path := strings.TrimPrefix(req.URL.Path, "/a/changes/")
		if req.Method == http.MethodGet && strings.HasPrefix(path, "12345") {
			ch := *base
			if strings.Contains(req.URL.RawQuery, "ALL_REVISIONS") {
				ch.Revisions = map[string]*gerrit.RevisionInfo{"rev3sha": revInfo}
				ch.CurrentRevision = "rev3sha"
			} else {
				ch.CurrentRevision = "rev3sha"
				ch.Revisions = nil
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_, _ = w.Write([]byte(")]}'\n"))
			_ = json.NewEncoder(w).Encode(ch)
			return
		}
		r.srv.Server.Config.Handler.ServeHTTP(w, req)
	}))
	t.Cleanup(ts.Close)
	gerDir := filepath.Join(os.Getenv("HOME"), ".ger")
	cfg, _ := os.ReadFile(filepath.Join(gerDir, "config.json"))
	cfg = []byte(strings.Replace(string(cfg), r.srv.URL, ts.URL, 1))
	_ = os.WriteFile(filepath.Join(gerDir, "config.json"), cfg, 0o600)
	runCLI(t, r.clone, "", "checkout", "12345").wantCode(t, 0)

	r2 := covGTNewRepo(t, true)
	r2.srv.Changes["12345"].CurrentRevision = ""
	r2.srv.Changes["12345"].Revisions = map[string]*gerrit.RevisionInfo{}
	runCLI(t, r2.clone, "", "checkout", "12345").wantCode(t, apperr.ExitNotFound)

	r3 := covGTNewRepo(t, true)
	r3.srv.Changes["12345"].Revisions["rev3sha"].Ref = "refs/heads/main"
	runCLI(t, r3.clone, "", "checkout", "12345").wantCode(t, 64)

	r4 := covGTNewRepo(t, true)
	r4.srv.Changes["12345"].Branch = "-evil"
	runCLI(t, r4.clone, "", "checkout", "12345").wantCode(t, 64)

	for _, n := range []int{-1, 0, 1, 12345, math.MinInt, math.MaxInt} {
		bn := fmt.Sprintf("review/%d", n)
		if err := git.ValidateGitSafe(bn, "branch name"); err != nil {
			rBn := covGTNewRepo(t, true)
			rBn.srv.Changes["12345"].Number = n
			runCLI(t, rBn.clone, "", "checkout", "12345").wantCode(t, 64)
			break
		}
	}

	r5 := covGTNewRepo(t, true)
	r5.setOrigin(r5.bare)
	runCLI(t, r5.clone, "", "checkout", "12345").wantCode(t, 0)

	realGit, _ := exec.LookPath("git")
	detachFail := fmt.Sprintf(`#!/bin/sh
if [ "$1" = "checkout" ] && [ "$2" = "FETCH_HEAD" ]; then exit 1; fi
exec %q "$@"
`, realGit)
	resetFail := fmt.Sprintf(`#!/bin/sh
if [ "$1" = "reset" ] && [ "$2" = "--hard" ] && [ "$3" = "FETCH_HEAD" ]; then exit 1; fi
exec %q "$@"
`, realGit)
	detachWrap := t.TempDir()
	if err := os.WriteFile(filepath.Join(detachWrap, "git"), []byte(detachFail), 0o755); err != nil {
		t.Fatal(err)
	}
	oldPath := os.Getenv("PATH")
	r6 := covGTNewRepo(t, true)
	t.Setenv("PATH", detachWrap+string(os.PathListSeparator)+oldPath)
	runCLI(t, r6.clone, "", "checkout", "12345/2", "--detach").wantCode(t, 1)

	resetWrap := t.TempDir()
	if err := os.WriteFile(filepath.Join(resetWrap, "git"), []byte(resetFail), 0o755); err != nil {
		t.Fatal(err)
	}
	r7 := covGTNewRepo(t, true)
	covGTSetupCheckout(t, r7)
	t.Setenv("PATH", resetWrap+string(os.PathListSeparator)+oldPath)
	runCLI(t, r7.clone, "", "checkout", "12345").wantCode(t, 1)

	rCherry := covGTNewRepo(t, true)
	runCLI(t, rCherry.clone, "", "cherry", "12345").wantCode(t, 0)

	rCherryFail := covGTNewRepo(t, true)
	rCherryFail.srv.Changes["12345"].CurrentRevision = ""
	rCherryFail.srv.Changes["12345"].Revisions = map[string]*gerrit.RevisionInfo{}
	runCLI(t, rCherryFail.clone, "", "cherry", "12345").wantCode(t, apperr.ExitNotFound)

	rCherryBad := covGTNewRepo(t, true)
	badRev := &gerrit.RevisionInfo{Number: 3, Ref: "refs/heads/main"}
	rCherryBad.srv.Changes["12345"].CurrentRevision = "rev3sha"
	rCherryBad.srv.Changes["12345"].Revisions = map[string]*gerrit.RevisionInfo{"rev3sha": badRev}
	runCLI(t, rCherryBad.clone, "", "cherry", "12345").wantCode(t, 64)

	inner := fakegerrit.New()
	t.Cleanup(inner.Close)
	tlsSrv := httptest.NewTLSServer(inner.Server.Config.Handler)
	t.Cleanup(tlsSrv.Close)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	writeTestConfig(t, home, tlsSrv.URL)
	oldNGC := newGerritClient
	t.Cleanup(func() { newGerritClient = oldNGC })
	newGerritClient = func(cfg *config.Config, ua string) (*gerrit.Client, error) {
		if err := cfg.Validate(); err != nil {
			return nil, err
		}
		tr := defaultTransportFromCLI()
		tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // test TLS
		return gerrit.NewClientWith(cfg.NormalizedHost(), cfg.AuthHeader(), tr), nil
	}
	openDir := t.TempDir()
	openOK := filepath.Join(openDir, "open")
	if runtime.GOOS != "darwin" {
		openOK = filepath.Join(openDir, "xdg-open")
	}
	if err := os.WriteFile(openOK, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	failDir := t.TempDir()
	openBad := filepath.Join(failDir, "open")
	if runtime.GOOS != "darwin" {
		openBad = filepath.Join(failDir, "xdg-open")
	}
	_ = os.WriteFile(openBad, []byte("#!/bin/sh\nexit 1\n"), 0o755)
	t.Setenv("PATH", openDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	ok := runCLI(t, t.TempDir(), "", "open", "12345")
	ok.wantCode(t, 0)
	ok.wantOut(t, "Opened: https://")

	t.Setenv("PATH", failDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	bad := runCLI(t, t.TempDir(), "", "open", "12345")
	bad.wantCode(t, apperr.ExitInternal)

	srvD, _ := setupTestServer(t)
	names := make([]string, 0, 12)
	for i := range 12 {
		names = append(names, fmt.Sprintf("docs/extra%02d.md", i))
	}
	cov100AddDiffBaseFiles(srvD, names...)

	srvSlow, _ := setupTestServer(t)
	slowNames := make([]string, 0, 8)
	for i := range 8 {
		slowNames = append(slowNames, fmt.Sprintf("docs/slow%02d.md", i))
	}
	cov100AddDiffBaseFiles(srvSlow, slowNames...)
	block := make(chan struct{})
	tsSlow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/files/") && strings.Contains(req.URL.Path, "/diff") {
			select {
			case <-req.Context().Done():
				return
			case <-block:
				return
			}
		}
		srvSlow.Server.Config.Handler.ServeHTTP(w, req)
	}))
	t.Cleanup(tsSlow.Close)
	cov100PointConfigAt(t, tsSlow.URL)
	ctxSlow, cancelSlow := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = Execute(ctxSlow, []string{"diff", "12345", "--base", "2"}, &Env{
			Stdin: strings.NewReader(""), Stdout: &strings.Builder{}, Stderr: &strings.Builder{},
		})
	}()
	time.Sleep(40 * time.Millisecond)
	cancelSlow()
	close(block)
	<-done
}

func TestCov100MoreGaps(t *testing.T) {
	setupTestServer(t)
	single := `[{"file":"src/cache.go","line":10,"message":"only one","side":"REVISION"}]`
	runCLI(t, "", single, "comment", "12345", "--batch").wantOut(t, "Posted 1 line comment(s)")

	setupTestServer(t)
	runCLI(t, "", "", "drafts", "add", "12345", "--reply-to", "no_such_id", "-m", "x").wantCode(t, apperr.ExitNotFound)
	runCLI(t, "", "piped body\n", "drafts", "add", "12345", "--file", "src/cache.go", "--json").wantCode(t, 0)

	srv, _ := setupTestServer(t)
	srv.StatusHooks["/drafts"] = http.StatusInternalServerError
	runCLI(t, "", "", "drafts", "delete", "draft_2_1", "-c", "12345").wantCode(t, apperr.ExitNetwork)

	setupTestServer(t)
	ctxPub, cancelPub := context.WithCancel(context.Background())
	cancelPub()
	if code := Execute(ctxPub, []string{"drafts", "publish", "12345"}, &Env{
		Stdin: strings.NewReader(""), Stdout: &strings.Builder{}, Stderr: &strings.Builder{},
	}); code != apperr.ExitInterrupted {
		t.Fatalf("drafts publish cancel exit = %d", code)
	}

	srv2, _ := setupTestServer(t)
	srv2.StatusHooks["/changes/12345"] = http.StatusInternalServerError
	runCLI(t, "", `[{"file":"src/cache.go","line":2,"message":"n"}]`, "comment", "12345", "--batch").wantCode(t, apperr.ExitNetwork)

	srv3, _ := setupTestServer(t)
	srv3.StatusHooks["/changes/12345"] = http.StatusInternalServerError
	runCLI(t, "", `[{"file":"x","line":1,"message":"m"}]`, "review", "12345", "--batch", "-m", "x").wantCode(t, apperr.ExitNetwork)

	oldTerm := isTerminal
	t.Cleanup(func() { isTerminal = oldTerm })
	isTerminal = func(int) bool { return false }
	srv4, home4 := setupTestServer(t)
	if err := os.Remove(filepath.Join(home4, ".ger", "config.json")); err != nil {
		t.Fatal(err)
	}
	prompt := srv4.URL + "\nalice\n" + fakegerrit.Password + "\n\n"
	runCLI(t, "", prompt, "setup").wantOut(t, "Successfully authenticated")

	srv5, _ := setupTestServer(t)
	srv5.StatusHooks["/topic"] = http.StatusInternalServerError
	runCLI(t, "", "", "topic", "12345").wantCode(t, apperr.ExitNetwork)

	cov100DropConfig(t)
	for _, args := range [][]string{
		{"abandon"}, {"restore"}, {"set-wip"}, {"vote", "--code-review", "1"},
		{"drafts"}, {"drafts", "add", "1", "--file", "x", "-m", "m"},
		{"drafts", "delete", "id"}, {"drafts", "publish"},
	} {
		if r := runCLI(t, "", "", args...); r.code == apperr.ExitOK {
			t.Fatalf("%v: expected config error, got ok", args)
		}
	}

}

func TestCov100FinalBlocks(t *testing.T) {
	setupTestServer(t)
	runCLI(t, "", "", "abandon", "12345").wantOut(t, "Abandoned change 12345", "feat: add widget caching")

	setupTestServer(t)
	runCLI(t, "", "", "vote", "12345", "--code-review", "1", "-m", "LGTM", "--xml").wantOut(t, "<message><![CDATA[LGTM]]></message>")

	setupTestServer(t)
	runCLI(t, "", "", "drafts", "publish", "12345", "-m", "ship", "--notify", "owner", "--xml").wantOut(t, "<notify>OWNER</notify>")

	cov100DropConfig(t)
	for _, args := range [][]string{{"comment", "-m", "x"}, {"drafts", "add", "--file", "x", "-m", "m"}, {"drafts", "delete", "d1"}} {
		if r := runCLI(t, t.TempDir(), "", args...); r.code == apperr.ExitOK {
			t.Fatalf("%v: expected error", args)
		}
	}

	setupTestServer(t)
	env := &Env{Stdin: cov95FailingReader{}, Stdout: &strings.Builder{}, Stderr: &strings.Builder{}}
	if code := Execute(context.Background(), []string{"comment", "12345", "--batch"}, env); code == apperr.ExitOK {
		t.Fatal("expected batch stdin error")
	}

	setupTestServer(t)
	if code := Execute(context.Background(), []string{"comment", "12345", "--batch"}, &Env{
		Stdin: strings.NewReader("{bad json"), Stdout: &strings.Builder{}, Stderr: &strings.Builder{},
	}); code == apperr.ExitOK {
		t.Fatal("expected batch parse error")
	}

	setupTestServer(t)
	srvC, _ := setupTestServer(t)
	tsC := cov100ProxyFailGetChangeOnly(t, srvC)
	cov100PointConfigAt(t, tsC.URL)
	runCLI(t, "", "", "comment", "12345", "--reply-to", "c_threadB_root", "-m", "x").wantCode(t, apperr.ExitNetwork)

	setupTestServer(t)
	srv2, _ := setupTestServer(t)
	srv2.StatusHooks["/changes/12345"] = http.StatusInternalServerError
	runCLI(t, "", "", "comment", "12345", "--file", "src/cache.go", "--line", "5", "-m", "x").wantCode(t, apperr.ExitNetwork)

	setupTestServer(t)
	srv3, _ := setupTestServer(t)
	ts3 := cov100ProxyFailGetChangeOnly(t, srv3)
	cov100PointConfigAt(t, ts3.URL)
	runCLI(t, "", "", "comments", "12345", "--current").wantCode(t, apperr.ExitNetwork)

	setupTestServer(t)
	if code := Execute(context.Background(), []string{"drafts", "add", "12345", "--file", "x"}, &Env{
		Stdin: cov95FailingReader{}, Stdout: &strings.Builder{}, Stderr: &strings.Builder{},
	}); code == apperr.ExitOK {
		t.Fatal("expected drafts add stdin error")
	}

	setupTestServer(t)
	srv4, _ := setupTestServer(t)
	srv4.StatusHooks["/revisions/3/drafts/d_ps3_1"] = http.StatusInternalServerError
	if r := runCLI(t, "", "", "drafts", "delete", "d_ps3_1", "-c", "12345"); r.code == apperr.ExitOK {
		t.Fatalf("expected delete draft API error, got ok")
	}

	cov100DropConfig(t)
	runCLI(t, "", "", "drafts", "delete", "d_ps3_1", "-c", "12345").wantCode(t, 2)

	setupTestServer(t)
	runCLI(t, t.TempDir(), "", "review", "-m", "x").wantCode(t, 1)
	setupTestServer(t)
	if code := Execute(context.Background(), []string{"review", "12345", "--ready"}, &Env{
		Stdin: cov95FailingReader{}, Stdout: &strings.Builder{}, Stderr: &strings.Builder{},
	}); code == apperr.ExitOK {
		t.Fatal("expected review stdin read error")
	}

	setupTestServer(t)
	if code := Execute(context.Background(), []string{"review", "12345", "--batch"}, &Env{
		Stdin: cov95FailingReader{}, Stdout: &strings.Builder{}, Stderr: &strings.Builder{},
	}); code == apperr.ExitOK {
		t.Fatal("review batch stdin error")
	}
	if code := Execute(context.Background(), []string{"review", "12345", "--batch"}, &Env{
		Stdin: strings.NewReader("not-json"), Stdout: &strings.Builder{}, Stderr: &strings.Builder{},
	}); code == apperr.ExitOK {
		t.Fatal("review batch parse error")
	}

	setupTestServer(t)
	if r := runCLI(t, "", `[{"in_reply_to":"missing_id","message":"bad"}]`, "review", "12345", "--batch", "-m", "x"); r.code == apperr.ExitOK {
		t.Fatal("expected review batch resolve error")
	}

	setupTestServer(t)
	srv5, _ := setupTestServer(t)
	srv5.StatusHooks["/revisions/2/review"] = http.StatusInternalServerError
	multi := `[{"in_reply_to":"c_commit_ps1","message":"ps1"},{"in_reply_to":"c_ps_level_ps2","message":"ps2"}]`
	runCLI(t, "", multi, "review", "12345", "--batch", "-m", "sum").wantCode(t, apperr.ExitNetwork)

	setupTestServer(t)
	oldTerm := isTerminal
	oldPass := readPassword
	t.Cleanup(func() { isTerminal = oldTerm; readPassword = oldPass })
	isTerminal = func(int) bool { return true }
	readPassword = func(int) ([]byte, error) { return nil, errors.New("tty fail") }
	stdinTTY := filepath.Join(t.TempDir(), "tty-final")
	if err := os.WriteFile(stdinTTY, []byte("\n\n\n\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	of, err := os.Open(stdinTTY)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = of.Close() })
	if err := runSetup(context.Background(), &Env{Stdin: of, Stdout: &strings.Builder{}, Stderr: &strings.Builder{}, Version: "test"}); err == nil || !strings.Contains(err.Error(), "Setup cancelled") {
		t.Fatalf("expected readPassword setup error, got %v", err)
	}
}

func defaultTransportFromCLI() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	return t
}
