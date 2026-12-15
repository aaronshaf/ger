package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/aaronshaf/ger/internal/apperr"
	"github.com/aaronshaf/ger/internal/gerrit"
	"github.com/aaronshaf/ger/internal/output"
	"github.com/spf13/cobra"
)

func runSubCmd(t *testing.T, env *Env, cmd *cobra.Command, args ...string) cliResult {
	t.Helper()
	var out, errb bytes.Buffer
	env.Stdout = &out
	env.Stderr = &errb
	cmd.SetOut(&out)
	cmd.SetErr(&errb)
	cmd.SetArgs(args)
	cmd.SetContext(context.Background())
	err := cmd.Execute()
	code := 0
	if err != nil {
		code = apperr.ExitCode(err)
		if code == 0 {
			code = 1
		}
	}
	return cliResult{stdout: out.String(), stderr: errb.String(), code: code}
}

func testEnv() *Env {
	return &Env{
		Stdin: strings.NewReader(""),
		Sleep: func(context.Context, time.Duration) error { return nil },
	}
}

func TestListTriageFlagsServerLimitAndBadges(t *testing.T) {
	srv, _ := setupTestServer(t)
	ch := srv.Changes["12345"]
	ch.WorkInProgress = true

	rAttn := runCLI(t, "", "", "list", "--attention", "-n", "5", "--json")
	rAttn.wantCode(t, 0)
	rAttn.wantOut(t, `"number": 12345`)

	var gotLimit bool
	for _, req := range srv.GetRequests() {
		if req.Method == "GET" && strings.Contains(req.Query, "n=5") &&
			strings.Contains(req.Query, "attention%3Aalice") {
			gotLimit = true
		}
	}
	if !gotLimit {
		t.Fatalf("expected list request with n=5 and attention:alice query; requests: %+v", srv.GetRequests())
	}

	rNoWip := runCLI(t, "", "", "mine", "--no-wip")
	rNoWip.wantCode(t, 0)
	foundNoWip := false
	for _, req := range srv.GetRequests() {
		if strings.Contains(req.Query, "-is%3Awip") || strings.Contains(req.Query, "-is:wip") {
			foundNoWip = true
		}
	}
	if !foundNoWip {
		t.Fatal("expected mine query to include -is:wip")
	}

	rPretty := runCLI(t, "", "", "list")
	rPretty.wantCode(t, 0)
	rPretty.wantOut(t, "★", "💬3", "[WIP]")
}

func TestListEnrichedJSONAndXML(t *testing.T) {
	srv, _ := setupTestServer(t)
	srv.Changes["12345"].WorkInProgress = true

	rJSON := runCLI(t, "", "", "list", "--json")
	rJSON.wantCode(t, 0)
	for _, key := range []string{
		`"work_in_progress"`, `"submittable"`, `"unresolved_comment_count": 3`,
		`"insertions": 45`, `"deletions": 8`, `"topic": "caching"`,
		`"hashtags"`, `"current_patchset": 3`, `"attention"`,
	} {
		rJSON.wantOut(t, key)
	}

	rXML := runCLI(t, "", "", "incoming", "--xml")
	rXML.wantCode(t, 0)
	rXML.wantOut(t,
		"<work_in_progress>true</work_in_progress>",
		"<submittable>true</submittable>",
		"<unresolved_comment_count>3</unresolved_comment_count>",
		"<topic>caching</topic>",
		"<current_patchset>3</current_patchset>",
	)
}

func TestSearchServerSideLimit(t *testing.T) {
	srv, _ := setupTestServer(t)
	runCLI(t, "", "", "search", "is:open", "-n", "5", "--json").wantCode(t, 0)
	found := false
	for _, req := range srv.GetRequests() {
		if req.Method == "GET" && strings.Contains(req.Path, "/changes/") && strings.Contains(req.Query, "n=5") {
			found = true
		}
	}
	if !found {
		t.Fatal("expected search list request with n=5")
	}
}

func TestAttentionCommand(t *testing.T) {
	setupTestServer(t)
	env := testEnv()

	listJSON := runSubCmd(t, env, newAttentionCmd(env), "12345", "--json")
	listJSON.wantCode(t, 0)
	listJSON.wantOut(t, `"status": "success"`, `"change_id": "12345"`, `"count": 1`, "alice@example.com")

	listXML := runSubCmd(t, env, newAttentionCmd(env), "12345", "--xml")
	listXML.wantCode(t, 0)
	listXML.wantOut(t, "<attention_result>", "<count>1</count>", "<reason>")

	listPretty := runSubCmd(t, env, newAttentionCmd(env), "12345")
	listPretty.wantCode(t, 0)
	listPretty.wantOut(t, "Alice Example <alice@example.com>", "Bob Reviewer replied")

	addJSON := runSubCmd(t, env, newAttentionCmd(env), "add", "bob", "-c", "12345", "--json")
	addJSON.wantCode(t, 0)
	addJSON.wantOut(t, `"action": "add"`, `"user": "bob"`)

	removeXML := runSubCmd(t, env, newAttentionCmd(env), "remove", "alice", "-c", "12345", "--xml")
	removeXML.wantCode(t, 0)
	removeXML.wantOut(t, "<action>remove</action>", "CDATA[alice]")
}

func TestHashtagsCommand(t *testing.T) {
	setupTestServer(t)
	env := testEnv()

	getPretty := runSubCmd(t, env, newHashtagsCmd(env), "12345")
	getPretty.wantCode(t, 0)
	getPretty.wantOut(t, "cache", "perf")

	getJSON := runSubCmd(t, env, newHashtagsCmd(env), "12345", "--json")
	getJSON.wantCode(t, 0)
	var payload map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(getJSON.stdout)), &payload); err != nil {
		t.Fatal(err)
	}
	if payload["status"] != "success" {
		t.Fatalf("status = %v", payload["status"])
	}

	addRemoveJSON := runSubCmd(t, env, newHashtagsCmd(env), "12345", "--add", "new-tag", "--remove", "cache", "--json")
	addRemoveJSON.wantCode(t, 0)
	addRemoveJSON.wantOut(t, `"hashtags"`)

	addRemoveXML := runSubCmd(t, env, newHashtagsCmd(env), "12345", "--add", "extra", "--xml")
	addRemoveXML.wantCode(t, 0)
	addRemoveXML.wantOut(t, "<hashtags_result>", "<tag>")
}

func TestHashtagsEmptyAfterRemoveAll(t *testing.T) {
	srv, _ := setupTestServer(t)
	srv.Hashtags["12345"] = []string{"only-one"}
	env := testEnv()
	r := runSubCmd(t, env, newHashtagsCmd(env), "12345", "--remove", "only-one")
	r.wantCode(t, 0)
	r.wantOut(t, "No hashtags set")
}

func TestAttentionEmpty(t *testing.T) {
	srv, _ := setupTestServer(t)
	srv.AttentionSet["12345"] = map[string]gerrit.AttentionSetEntry{}
	env := testEnv()
	r := runSubCmd(t, env, newAttentionCmd(env), "12345")
	r.wantCode(t, 0)
	r.wantOut(t, "Attention set is empty")
}

func TestListJSONAttentionFieldSorted(t *testing.T) {
	srv, _ := setupTestServer(t)
	ch := srv.Changes["12345"]
	ch.AttentionSet = map[string]gerrit.AttentionSetEntry{
		"1002": {Account: gerrit.AccountInfo{AccountID: 1002, Username: "bob", Name: "Bob"}},
		"1001": {Account: gerrit.AccountInfo{AccountID: 1001, Username: "alice", Name: "Alice"}},
	}
	r := runCLI(t, "", "", "list", "--json")
	r.wantCode(t, 0)
	var out struct {
		Changes []map[string]any `json:"changes"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &out); err != nil {
		t.Fatal(err)
	}
	att, ok := out.Changes[0]["attention"].([]any)
	if !ok || len(att) != 2 {
		t.Fatalf("attention = %v", out.Changes[0]["attention"])
	}
	if att[0] != "alice" || att[1] != "bob" {
		t.Fatalf("attention order = %v", att)
	}
}

func TestAttentionRemovePropagatesAPIError(t *testing.T) {
	srv, _ := setupTestServer(t)
	srv.StatusHooks["/attention/1001"] = 403
	r := runCLI(t, "", "", "attention", "remove", "alice", "-c", "12345")
	if r.code == 0 {
		t.Fatalf("expected non-zero exit code when DELETE /attention fails, got 0 (stdout=%q stderr=%q)", r.stdout, r.stderr)
	}
	if r.code != 3 {
		t.Errorf("expected auth exit code 3 for HTTP 403, got %d (stderr=%q)", r.code, r.stderr)
	}
}

func TestListTableANSIBadgeTruncationPreservesSubjectBudget(t *testing.T) {
	var out bytes.Buffer
	env := &Env{Stdout: &out, Stderr: &bytes.Buffer{}}
	unresolved := 3
	ch := gerrit.ChangeInfo{
		Number:                 12345,
		Subject:                "feat: preserve full visible subject width with ansi badges",
		WorkInProgress:         true,
		UnresolvedCommentCount: &unresolved,
		AttentionSet: map[string]gerrit.AttentionSetEntry{
			"1001": {Account: gerrit.AccountInfo{AccountID: 1001, Username: "alice"}},
		},
	}
	renderListTable(env, output.Styler{Enabled: true}, []gerrit.ChangeInfo{ch}, "alice", false)
	plain := output.StripANSI(out.String())
	// Badges are "[WIP] ★ 💬3 " (11 runes), leaving 47 runes of the 58-col subject budget.
	// Before the fix, ANSI escape sequences ate ~26 runes and truncated around "feat: preserve full v…".
	if !strings.Contains(plain, "[WIP] ★ 💬3 feat: preserve full visible subject width with") {
		t.Fatalf("ANSI badges prematurely truncated subject:\n%s", plain)
	}
}
