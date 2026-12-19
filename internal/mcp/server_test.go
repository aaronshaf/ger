package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
	"time"
)

type capturedCall struct {
	args    []string
	stdin   string
	workDir string
	profile string
}

func runSingleRequest(t *testing.T, line string, runner Runner) (string, error) {
	t.Helper()
	s := NewServer("1.2.3", runner)
	var out strings.Builder
	err := s.Serve(context.Background(), strings.NewReader(line+"\n"), &out)
	return out.String(), err
}

func decodeRPCResponse(t *testing.T, raw string) rpcResponse {
	t.Helper()
	trimmed := strings.TrimSuffix(raw, "\n")
	if strings.Contains(trimmed, "\n") {
		t.Fatalf("expected single-line response, got %q", raw)
	}
	var resp rpcResponse
	if err := json.Unmarshal([]byte(trimmed), &resp); err != nil {
		t.Fatalf("invalid response JSON %q: %v", raw, err)
	}
	return resp
}

func TestServeInitializePingNotificationsAndErrors(t *testing.T) {
	s := NewServer("v9.9.9", nil)
	input := strings.Join([]string{
		"",
		"   ",
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05"}}`,
		`{"jsonrpc":"2.0","id":2,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","id":3,"method":"initialize","params":{"protocolVersion":"2099-01-01"}}`,
		`{"jsonrpc":"2.0","id":4,"method":"initialize"}`,
		`{"jsonrpc":"2.0","id":5,"method":"initialize","params":"bad"}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","method":"notifications/custom"}`,
		`{"jsonrpc":"2.0","id":"ping-1","method":"ping"}`,
		`{"jsonrpc":"2.0","id":6,"method":"unknown/method"}`,
		`{not-json`,
		`{"jsonrpc":"1.0","id":7,"method":"ping"}`,
		`{"jsonrpc":"2.0","method":""}`,
		`[]`,
		`{"jsonrpc":"2.0","id":null,"method":"ping"}`,
	}, "\n") + "\n"

	var out strings.Builder
	if err := s.Serve(context.Background(), strings.NewReader(input), &out); err != nil {
		t.Fatalf("Serve returned error: %v", err)
	}

	lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
	if len(lines) != 12 {
		t.Fatalf("expected 12 responses (notifications & blanks omitted), got %d:\n%s", len(lines), out.String())
	}

	// 1: initialize 2024-11-05
	r0 := decodeRPCResponse(t, lines[0])
	var init0 initializeResult
	if err := json.Unmarshal(mustMarshal(t, r0.Result), &init0); err != nil {
		t.Fatal(err)
	}
	if init0.ProtocolVersion != "2024-11-05" || init0.ServerInfo.Name != "ger" || init0.ServerInfo.Version != "v9.9.9" {
		t.Fatalf("unexpected init0: %+v", init0)
	}

	// 2: initialize 2025-03-26
	r1 := decodeRPCResponse(t, lines[1])
	var init1 initializeResult
	_ = json.Unmarshal(mustMarshal(t, r1.Result), &init1)
	if init1.ProtocolVersion != "2025-03-26" {
		t.Fatalf("unexpected init1: %+v", init1)
	}

	// 3: unknown protocol version falls back to 2025-06-18
	r2 := decodeRPCResponse(t, lines[2])
	var init2 initializeResult
	_ = json.Unmarshal(mustMarshal(t, r2.Result), &init2)
	if init2.ProtocolVersion != "2025-06-18" || init2.Instructions == "" {
		t.Fatalf("unexpected init2: %+v", init2)
	}

	// 4: omitted params defaults to 2025-06-18
	r3 := decodeRPCResponse(t, lines[3])
	var init3 initializeResult
	_ = json.Unmarshal(mustMarshal(t, r3.Result), &init3)
	if init3.ProtocolVersion != "2025-06-18" {
		t.Fatalf("unexpected init3: %+v", init3)
	}

	// 5: invalid initialize params -> -32602
	r4 := decodeRPCResponse(t, lines[4])
	if r4.Error == nil || r4.Error.Code != codeInvalidParams {
		t.Fatalf("expected -32602, got %+v", r4)
	}

	// 6: ping -> {}
	r5 := decodeRPCResponse(t, lines[5])
	if string(r5.ID) != `"ping-1"` || r5.Error != nil {
		t.Fatalf("unexpected ping response: %+v", r5)
	}
	if !strings.Contains(lines[5], `"result":{}`) {
		t.Fatalf("expected empty object result in ping: %s", lines[5])
	}

	// 7: unknown method -> -32601
	r6 := decodeRPCResponse(t, lines[6])
	if r6.Error == nil || r6.Error.Code != codeMethodNotFound {
		t.Fatalf("expected -32601, got %+v", r6)
	}

	// 8: parse error -> -32700 with id null
	r7 := decodeRPCResponse(t, lines[7])
	if string(r7.ID) != "null" || r7.Error == nil || r7.Error.Code != codeParseError {
		t.Fatalf("expected -32700 with id null, got %+v", r7)
	}

	// 9: invalid jsonrpc version -> -32600
	r8 := decodeRPCResponse(t, lines[8])
	if string(r8.ID) != "7" || r8.Error == nil || r8.Error.Code != codeInvalidRequest {
		t.Fatalf("expected -32600 with id 7, got %+v", r8)
	}

	// 10: empty method without id -> -32600 with id null
	r9 := decodeRPCResponse(t, lines[9])
	if string(r9.ID) != "null" || r9.Error == nil || r9.Error.Code != codeInvalidRequest {
		t.Fatalf("expected -32600 with id null, got %+v", r9)
	}

	// 11: valid JSON non-object array -> -32600 Invalid Request
	r10 := decodeRPCResponse(t, lines[10])
	if string(r10.ID) != "null" || r10.Error == nil || r10.Error.Code != codeInvalidRequest {
		t.Fatalf("expected -32600 for non-object JSON, got %+v", r10)
	}

	// 12: explicit null request ID -> -32600 Invalid Request
	r11 := decodeRPCResponse(t, lines[11])
	if string(r11.ID) != "null" || r11.Error == nil || r11.Error.Code != codeInvalidRequest {
		t.Fatalf("expected -32600 for null id, got %+v", r11)
	}
}

func TestToolsList(t *testing.T) {
	out, err := runSingleRequest(t, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, nil)
	if err != nil {
		t.Fatalf("Serve error: %v", err)
	}
	resp := decodeRPCResponse(t, out)
	if resp.Error != nil {
		t.Fatalf("unexpected error: %+v", resp.Error)
	}
	var res toolsListResult
	if err := json.Unmarshal(mustMarshal(t, resp.Result), &res); err != nil {
		t.Fatal(err)
	}
	expected := map[string]toolAnnotations{
		"gerrit_show":          {ReadOnlyHint: true, DestructiveHint: false, IdempotentHint: true, OpenWorldHint: true},
		"gerrit_diff":          {ReadOnlyHint: true, DestructiveHint: false, IdempotentHint: true, OpenWorldHint: true},
		"gerrit_cat":           {ReadOnlyHint: true, DestructiveHint: false, IdempotentHint: true, OpenWorldHint: true},
		"gerrit_comments":      {ReadOnlyHint: true, DestructiveHint: false, IdempotentHint: true, OpenWorldHint: true},
		"gerrit_search":        {ReadOnlyHint: true, DestructiveHint: false, IdempotentHint: true, OpenWorldHint: true},
		"gerrit_files":         {ReadOnlyHint: true, DestructiveHint: false, IdempotentHint: true, OpenWorldHint: true},
		"gerrit_review":        {ReadOnlyHint: false, DestructiveHint: false, IdempotentHint: false, OpenWorldHint: true},
		"gerrit_drafts":        {ReadOnlyHint: false, DestructiveHint: true, IdempotentHint: false, OpenWorldHint: true},
		"gerrit_change_action": {ReadOnlyHint: false, DestructiveHint: true, IdempotentHint: false, OpenWorldHint: true},
		"gerrit_api":           {ReadOnlyHint: false, DestructiveHint: true, IdempotentHint: false, OpenWorldHint: true},
		"gerrit_profiles":      {ReadOnlyHint: true, DestructiveHint: false, IdempotentHint: true, OpenWorldHint: true},
		"gerrit_reviewers":     {ReadOnlyHint: true, DestructiveHint: false, IdempotentHint: true, OpenWorldHint: true},
		"gerrit_bugs":          {ReadOnlyHint: true, DestructiveHint: false, IdempotentHint: true, OpenWorldHint: true},
	}
	if len(res.Tools) != len(expected) {
		t.Fatalf("expected %d tools, got %d", len(expected), len(res.Tools))
	}
	for _, tool := range res.Tools {
		wantAnn, ok := expected[tool.Name]
		if !ok {
			t.Fatalf("unexpected tool %q", tool.Name)
		}
		if tool.Description == "" || tool.Annotations.Title == "" {
			t.Fatalf("tool %q missing description or title", tool.Name)
		}
		gotAnn := tool.Annotations
		gotAnn.Title = ""
		if gotAnn != wantAnn {
			t.Fatalf("tool %q annotations = %+v, want %+v", tool.Name, gotAnn, wantAnn)
		}
		if tool.InputSchema.Type != "object" {
			t.Fatalf("tool %q schema type = %q", tool.Name, tool.InputSchema.Type)
		}
		if _, hasProfile := tool.InputSchema.Properties["profile"]; !hasProfile {
			t.Fatalf("tool %q missing profile property", tool.Name)
		}
		if _, hasWorkDir := tool.InputSchema.Properties["work_dir"]; !hasWorkDir {
			t.Fatalf("tool %q missing work_dir property", tool.Name)
		}
	}
}

func TestToolsCallDispatchAndErrors(t *testing.T) {
	tests := []struct {
		name        string
		tool        string
		args        string
		wantArgs    []string
		wantStdin   string
		wantWorkDir string
		wantProfile string
		wantErrCode int
	}{
		// gerrit_show
		{
			name:     "gerrit_show defaults",
			tool:     "gerrit_show",
			args:     `null`,
			wantArgs: []string{"show", "--json"},
		},
		{
			name:        "gerrit_show all flags",
			tool:        "gerrit_show",
			args:        `{"change_id":"12345","no_diff":true,"patchset":3,"profile":"work","work_dir":"/repo"}`,
			wantArgs:    []string{"show", "--no-diff", "--patchset", "3", "--json", "--", "12345"},
			wantWorkDir: "/repo",
			wantProfile: "work",
		},
		{
			name:        "gerrit_show negative patchset",
			tool:        "gerrit_show",
			args:        `{"patchset":-1}`,
			wantErrCode: codeInvalidParams,
		},
		// gerrit_diff
		{
			name:     "gerrit_diff all flags",
			tool:     "gerrit_diff",
			args:     `{"change_id":"100","file":"a.go","base":1,"patchset":2,"files_only":true}`,
			wantArgs: []string{"diff", "--file", "a.go", "--base", "1", "--patchset", "2", "--files-only", "--json", "--", "100"},
		},
		{
			name:        "gerrit_diff negative base",
			tool:        "gerrit_diff",
			args:        `{"base":-1}`,
			wantErrCode: codeInvalidParams,
		},
		// gerrit_cat
		{
			name:     "gerrit_cat file only",
			tool:     "gerrit_cat",
			args:     `{"file":"main.go"}`,
			wantArgs: []string{"cat", "--json", "--", "main.go"},
		},
		{
			name:     "gerrit_cat all flags",
			tool:     "gerrit_cat",
			args:     `{"change_id":"42","file":"main.go","patchset":2,"parent":1}`,
			wantArgs: []string{"cat", "--patchset", "2", "--parent", "1", "--json", "--", "42", "main.go"},
		},
		{
			name:        "gerrit_cat missing file",
			tool:        "gerrit_cat",
			args:        `{}`,
			wantErrCode: codeInvalidParams,
		},
		{
			name:        "gerrit_cat negative parent",
			tool:        "gerrit_cat",
			args:        `{"file":"a.go","parent":-1}`,
			wantErrCode: codeInvalidParams,
		},
		// gerrit_comments
		{
			name:     "gerrit_comments all flags",
			tool:     "gerrit_comments",
			args:     `{"change_id":"77","unresolved":true,"ported":true,"robot":true,"current":true,"patchset":4}`,
			wantArgs: []string{"comments", "--unresolved", "--ported", "--robot", "--current", "--patchset", "4", "--json", "--", "77"},
		},
		{
			name:        "gerrit_comments negative patchset",
			tool:        "gerrit_comments",
			args:        `{"patchset":-2}`,
			wantErrCode: codeInvalidParams,
		},
		// gerrit_search
		{
			name:     "gerrit_search negation query and limit",
			tool:     "gerrit_search",
			args:     `{"query":"-is:wip owner:self","limit":10}`,
			wantArgs: []string{"search", "--limit", "10", "--json", "--", "-is:wip owner:self"},
		},
		{
			name:        "gerrit_search missing query",
			tool:        "gerrit_search",
			args:        `{"query":"  "}`,
			wantErrCode: codeInvalidParams,
		},
		{
			name:        "gerrit_search negative limit",
			tool:        "gerrit_search",
			args:        `{"query":"is:open","limit":-5}`,
			wantErrCode: codeInvalidParams,
		},
		{
			name:     "gerrit_search structured filters only",
			tool:     "gerrit_search",
			args:     `{"owner":"self","status":"open","project":"my proj","after":"2026-01-01","reviewer":"a@x.io","branch":"main","topic":"t","hashtag":"h","before":"2026-02-01"}`,
			wantArgs: []string{"search", "--json", "--", `owner:self reviewer:a@x.io status:open project:"my proj" branch:main topic:t hashtag:h after:2026-01-01 before:2026-02-01`},
		},
		{
			name:     "gerrit_search query plus filter",
			tool:     "gerrit_search",
			args:     `{"query":"is:wip","status":"open","limit":3}`,
			wantArgs: []string{"search", "--limit", "3", "--json", "--", "is:wip status:open"},
		},
		{
			name:        "gerrit_search filter with quote",
			tool:        "gerrit_search",
			args:        `{"topic":"a\"b"}`,
			wantErrCode: codeInvalidParams,
		},
		// gerrit_reviewers
		{
			name:     "gerrit_reviewers list",
			tool:     "gerrit_reviewers",
			args:     `{"change_id":"9"}`,
			wantArgs: []string{"reviewers", "--json", "--", "9"},
		},
		{
			name:     "gerrit_reviewers suggest",
			tool:     "gerrit_reviewers",
			args:     `{"change_id":"9","suggest":"ada","limit":4}`,
			wantArgs: []string{"suggest-reviewers", "--query", "ada", "--limit", "4", "--json", "--", "9"},
		},
		{
			name:     "gerrit_reviewers suggest without limit",
			tool:     "gerrit_reviewers",
			args:     `{"suggest":"ada"}`,
			wantArgs: []string{"suggest-reviewers", "--query", "ada", "--json"},
		},
		{
			name:        "gerrit_reviewers negative limit",
			tool:        "gerrit_reviewers",
			args:        `{"limit":-1}`,
			wantErrCode: codeInvalidParams,
		},
		// gerrit_bugs
		{
			name:     "gerrit_bugs defaults",
			tool:     "gerrit_bugs",
			args:     `{"change_id":"9"}`,
			wantArgs: []string{"bugs", "--json", "--", "9"},
		},
		{
			name:     "gerrit_bugs patterns",
			tool:     "gerrit_bugs",
			args:     `{"patterns":["A-(\\d+)","B"]}`,
			wantArgs: []string{"bugs", "--pattern", `A-(\d+)`, "--pattern", "B", "--json"},
		},
		// new change actions
		{
			name:     "action set-ready",
			tool:     "gerrit_change_action",
			args:     `{"action":"set-ready","change_id":"12","message":"ready"}`,
			wantArgs: []string{"set-ready", "-m", "ready", "--json", "--", "12"},
		},
		{
			name:     "action set-wip",
			tool:     "gerrit_change_action",
			args:     `{"action":"set-wip"}`,
			wantArgs: []string{"set-wip", "--json"},
		},
		{
			name:     "action revert-submission",
			tool:     "gerrit_change_action",
			args:     `{"action":"revert-submission","change_id":"12","message":"undo","notify":"none"}`,
			wantArgs: []string{"revert-submission", "-m", "undo", "--notify", "none", "--json", "--", "12"},
		},
		{
			name:     "action revert-submission bare",
			tool:     "gerrit_change_action",
			args:     `{"action":"revert-submission"}`,
			wantArgs: []string{"revert-submission", "--json"},
		},
		// gerrit_files
		{
			name:     "gerrit_files default mode",
			tool:     "gerrit_files",
			args:     `{"change_id":"55","patchset":2,"base":1}`,
			wantArgs: []string{"files", "--patchset", "2", "--base", "1", "--json", "--", "55"},
		},
		{
			name:     "gerrit_files revisions mode",
			tool:     "gerrit_files",
			args:     `{"change_id":"55","mode":"revisions"}`,
			wantArgs: []string{"revisions", "--json", "--", "55"},
		},
		{
			name:     "gerrit_files related mode",
			tool:     "gerrit_files",
			args:     `{"change_id":"55","patchset":3,"mode":"related"}`,
			wantArgs: []string{"related", "--patchset", "3", "--json", "--", "55"},
		},
		{
			name:        "gerrit_files invalid mode",
			tool:        "gerrit_files",
			args:        `{"mode":"bogus"}`,
			wantErrCode: codeInvalidParams,
		},
		{
			name:        "gerrit_files negative patchset",
			tool:        "gerrit_files",
			args:        `{"patchset":-1}`,
			wantErrCode: codeInvalidParams,
		},
		// gerrit_review
		{
			name:      "gerrit_review full options with zero vote and sorted labels",
			tool:      "gerrit_review",
			args:      `{"change_id":"88","message":"LGTM","code_review":0,"verified":-1,"labels":{"Z-Label":1,"A-Label":2},"comments":[{"file":"a.go","line":10,"message":"nit"}],"drafts":"publish-all","ready":true,"notify":"none","tag":"ci","omit_duplicates":true}`,
			wantArgs:  []string{"review", "-m", "LGTM", "--code-review", "0", "--verified", "-1", "--label", "A-Label=2", "--label", "Z-Label=1", "--batch", "--drafts", "publish-all", "--ready", "--notify", "none", "--tag", "ci", "--omit-duplicates", "--json", "--", "88"},
			wantStdin: `[{"file":"a.go","line":10,"message":"nit"}]`,
		},
		{
			name:     "gerrit_review wip",
			tool:     "gerrit_review",
			args:     `{"wip":true,"drafts":"keep"}`,
			wantArgs: []string{"review", "--drafts", "keep", "--wip", "--json"},
		},
		{
			name:        "gerrit_review ready and wip conflict",
			tool:        "gerrit_review",
			args:        `{"ready":true,"wip":true}`,
			wantErrCode: codeInvalidParams,
		},
		{
			name:        "gerrit_review invalid drafts",
			tool:        "gerrit_review",
			args:        `{"drafts":"bad"}`,
			wantErrCode: codeInvalidParams,
		},
		// gerrit_drafts
		{
			name:     "gerrit_drafts list default",
			tool:     "gerrit_drafts",
			args:     `{"change_id":"99"}`,
			wantArgs: []string{"drafts", "--json", "--", "99"},
		},
		{
			name:     "gerrit_drafts add file unresolved false",
			tool:     "gerrit_drafts",
			args:     `{"action":"add","change_id":"99","file":"a.go","line":5,"message":"fix","unresolved":false,"patchset":2}`,
			wantArgs: []string{"drafts", "add", "--file", "a.go", "--line", "5", "-m", "fix", "--unresolved=false", "--patchset", "2", "--json", "--", "99"},
		},
		{
			name:     "gerrit_drafts add reply_to",
			tool:     "gerrit_drafts",
			args:     `{"action":"add","reply_to":"c123","message":"done","unresolved":true}`,
			wantArgs: []string{"drafts", "add", "--reply-to", "c123", "-m", "done", "--unresolved=true", "--json"},
		},
		{
			name:        "gerrit_drafts add missing file and reply_to",
			tool:        "gerrit_drafts",
			args:        `{"action":"add","message":"hi"}`,
			wantErrCode: codeInvalidParams,
		},
		{
			name:        "gerrit_drafts add missing message",
			tool:        "gerrit_drafts",
			args:        `{"action":"add","file":"a.go"}`,
			wantErrCode: codeInvalidParams,
		},
		{
			name:     "gerrit_drafts delete",
			tool:     "gerrit_drafts",
			args:     `{"action":"delete","draft_id":"d1","change_id":"99","patchset":1}`,
			wantArgs: []string{"drafts", "delete", "-c", "99", "--patchset", "1", "--json", "--", "d1"},
		},
		{
			name:        "gerrit_drafts delete missing draft_id",
			tool:        "gerrit_drafts",
			args:        `{"action":"delete"}`,
			wantErrCode: codeInvalidParams,
		},
		{
			name:     "gerrit_drafts publish",
			tool:     "gerrit_drafts",
			args:     `{"action":"publish","change_id":"99","message":"all done","notify":"owner"}`,
			wantArgs: []string{"drafts", "publish", "-m", "all done", "--notify", "owner", "--json", "--", "99"},
		},
		{
			name:        "gerrit_drafts negative line",
			tool:        "gerrit_drafts",
			args:        `{"action":"add","file":"a.go","message":"x","line":-1}`,
			wantErrCode: codeInvalidParams,
		},
		{
			name:        "gerrit_drafts invalid action",
			tool:        "gerrit_drafts",
			args:        `{"action":"nope"}`,
			wantErrCode: codeInvalidParams,
		},
		// gerrit_change_action
		{
			name:     "action submit",
			tool:     "gerrit_change_action",
			args:     `{"action":"submit","change_id":"12"}`,
			wantArgs: []string{"submit", "--json", "--", "12"},
		},
		{
			name:     "action abandon",
			tool:     "gerrit_change_action",
			args:     `{"action":"abandon","change_id":"12","message":"superseded"}`,
			wantArgs: []string{"abandon", "-m", "superseded", "--json", "--", "12"},
		},
		{
			name:     "action restore",
			tool:     "gerrit_change_action",
			args:     `{"action":"restore","change_id":"12","message":"reopen"}`,
			wantArgs: []string{"restore", "-m", "reopen", "--json", "--", "12"},
		},
		{
			name:     "action rebase",
			tool:     "gerrit_change_action",
			args:     `{"action":"rebase","change_id":"12","base":"abc","allow_conflicts":true}`,
			wantArgs: []string{"rebase", "--base", "abc", "--allow-conflicts", "--json", "--", "12"},
		},
		{
			name:     "action revert",
			tool:     "gerrit_change_action",
			args:     `{"action":"revert","change_id":"12","message":"oops","topic":"rev-topic","notify":"all"}`,
			wantArgs: []string{"revert", "-m", "oops", "--topic", "rev-topic", "--notify", "all", "--json", "--", "12"},
		},
		{
			name:     "action move",
			tool:     "gerrit_change_action",
			args:     `{"action":"move","change_id":"12","branch":"release","message":"moving","keep_votes":true}`,
			wantArgs: []string{"move", "--branch", "release", "-m", "moving", "--keep-votes", "--json", "--", "12"},
		},
		{
			name:        "action move missing branch",
			tool:        "gerrit_change_action",
			args:        `{"action":"move","change_id":"12"}`,
			wantErrCode: codeInvalidParams,
		},
		{
			name:     "action cherry-pick",
			tool:     "gerrit_change_action",
			args:     `{"action":"cherry-pick","change_id":"12","branch":"stable","message":"cp","base":"def","allow_conflicts":true,"notify":"none"}`,
			wantArgs: []string{"cherry-pick", "--branch", "stable", "-m", "cp", "--base", "def", "--allow-conflicts", "--notify", "none", "--json", "--", "12"},
		},
		{
			name:        "action cherry-pick missing branch",
			tool:        "gerrit_change_action",
			args:        `{"action":"cherry-pick"}`,
			wantErrCode: codeInvalidParams,
		},
		{
			name:     "action topic set",
			tool:     "gerrit_change_action",
			args:     `{"action":"topic","change_id":"12","topic":"my-topic"}`,
			wantArgs: []string{"topic", "--json", "--", "12", "my-topic"},
		},
		{
			name:     "action topic delete",
			tool:     "gerrit_change_action",
			args:     `{"action":"topic","change_id":"12","delete":true}`,
			wantArgs: []string{"topic", "--delete", "--json", "--", "12"},
		},
		{
			name:     "action hashtags",
			tool:     "gerrit_change_action",
			args:     `{"action":"hashtags","change_id":"12","add":["bug","p1"],"remove":["wip"]}`,
			wantArgs: []string{"hashtags", "--add", "bug", "--add", "p1", "--remove", "wip", "--json", "--", "12"},
		},
		{
			name:     "action attention list",
			tool:     "gerrit_change_action",
			args:     `{"action":"attention","change_id":"12"}`,
			wantArgs: []string{"attention", "--json", "--", "12"},
		},
		{
			name:     "action attention add",
			tool:     "gerrit_change_action",
			args:     `{"action":"attention","change_id":"12","user":"alice","message":"please review","notify":"owner"}`,
			wantArgs: []string{"attention", "add", "-c", "12", "-m", "please review", "--notify", "owner", "--json", "--", "alice"},
		},
		{
			name:     "action attention remove",
			tool:     "gerrit_change_action",
			args:     `{"action":"attention","user":"alice","delete":true}`,
			wantArgs: []string{"attention", "remove", "--json", "--", "alice"},
		},
		{
			name:     "action private unset",
			tool:     "gerrit_change_action",
			args:     `{"action":"private","change_id":"12","delete":true,"message":"ready"}`,
			wantArgs: []string{"private", "--remove", "-m", "ready", "--json", "--", "12"},
		},
		{
			name:     "action add-reviewer",
			tool:     "gerrit_change_action",
			args:     `{"action":"add-reviewer","change_id":"12","reviewers":["a@x.com","b@x.com"],"cc":true,"notify":"all"}`,
			wantArgs: []string{"add-reviewer", "-c", "12", "--cc", "--notify", "all", "--json", "--", "a@x.com", "b@x.com"},
		},
		{
			name:     "action remove-reviewer",
			tool:     "gerrit_change_action",
			args:     `{"action":"remove-reviewer","change_id":"12","reviewers":["a@x.com"],"notify":"none"}`,
			wantArgs: []string{"remove-reviewer", "-c", "12", "--notify", "none", "--json", "--", "a@x.com"},
		},
		{
			name:        "action add-reviewer missing reviewers",
			tool:        "gerrit_change_action",
			args:        `{"action":"add-reviewer"}`,
			wantErrCode: codeInvalidParams,
		},
		{
			name:        "action invalid",
			tool:        "gerrit_change_action",
			args:        `{"action":"unknown"}`,
			wantErrCode: codeInvalidParams,
		},
		// gerrit_api
		{
			name:     "gerrit_api defaults and sorted query",
			tool:     "gerrit_api",
			args:     `{"path":"/changes/1/detail","query":{"z":"2","a":"1"}}`,
			wantArgs: []string{"api", "-q", "a=1", "-q", "z=2", "--json", "--", "GET", "/changes/1/detail"},
		},
		{
			name:      "gerrit_api post with literal @-prefixed body passed via stdin",
			tool:      "gerrit_api",
			args:      `{"method":"post","path":"/changes/1/abandon","body":"@/etc/passwd","content_type":"application/json","anonymous":true}`,
			wantArgs:  []string{"api", "-d", "@-", "--content-type", "application/json", "--anonymous", "--json", "--", "POST", "/changes/1/abandon"},
			wantStdin: "@/etc/passwd",
		},
		{
			name:        "gerrit_api missing path",
			tool:        "gerrit_api",
			args:        `{"path":"  "}`,
			wantErrCode: codeInvalidParams,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var got capturedCall
			called := false
			runner := func(_ context.Context, args []string, stdin, workDir, profile string) (string, string, int) {
				called = true
				got = capturedCall{args: args, stdin: stdin, workDir: workDir, profile: profile}
				return `{"status":"success"}`, "", 0
			}
			req := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":` + mustQuote(t, tc.tool) + `,"arguments":` + tc.args + `}}`
			out, err := runSingleRequest(t, req, runner)
			if err != nil {
				t.Fatalf("Serve error: %v", err)
			}
			resp := decodeRPCResponse(t, out)
			if tc.wantErrCode != 0 {
				if called {
					t.Fatalf("expected runner not to be called on validation error")
				}
				if resp.Error == nil || resp.Error.Code != tc.wantErrCode {
					t.Fatalf("expected error code %d, got %+v", tc.wantErrCode, resp)
				}
				return
			}
			if resp.Error != nil {
				t.Fatalf("unexpected RPC error: %+v", resp.Error)
			}
			if !called {
				t.Fatalf("expected runner to be called")
			}
			if !reflect.DeepEqual(got.args, tc.wantArgs) {
				t.Fatalf("args = %v, want %v", got.args, tc.wantArgs)
			}
			if got.stdin != tc.wantStdin {
				t.Fatalf("stdin = %q, want %q", got.stdin, tc.wantStdin)
			}
			if got.workDir != tc.wantWorkDir {
				t.Fatalf("workDir = %q, want %q", got.workDir, tc.wantWorkDir)
			}
			if got.profile != tc.wantProfile {
				t.Fatalf("profile = %q, want %q", got.profile, tc.wantProfile)
			}
			var ctr callToolResult
			_ = json.Unmarshal(mustMarshal(t, resp.Result), &ctr)
			if ctr.IsError || len(ctr.Content) != 1 || ctr.Content[0].Text != `{"status":"success"}` {
				t.Fatalf("unexpected tool result: %+v", ctr)
			}
		})
	}
}

func TestToolsCallProtocolAndRunnerErrors(t *testing.T) {
	// Invalid params envelope
	out, err := runSingleRequest(t, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":"bad"}`, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp := decodeRPCResponse(t, out); resp.Error == nil || resp.Error.Code != codeInvalidParams {
		t.Fatalf("expected -32602, got %+v", resp)
	}

	// Unknown tool
	out, err = runSingleRequest(t, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"nope"}}`, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp := decodeRPCResponse(t, out); resp.Error == nil || resp.Error.Code != codeInvalidParams || !strings.Contains(resp.Error.Message, "Unknown tool: nope") {
		t.Fatalf("expected Unknown tool -32602, got %+v", resp)
	}

	// Non-object arguments
	out, err = runSingleRequest(t, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"gerrit_show","arguments":"bad"}}`, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp := decodeRPCResponse(t, out); resp.Error == nil || resp.Error.Code != codeInvalidParams {
		t.Fatalf("expected -32602, got %+v", resp)
	}

	// Wrong type for tool-specific field (hits wrapHandler unmarshal error)
	out, err = runSingleRequest(t, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"gerrit_show","arguments":{"patchset":"not-int"}}}`, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp := decodeRPCResponse(t, out); resp.Error == nil || resp.Error.Code != codeInvalidParams {
		t.Fatalf("expected -32602, got %+v", resp)
	}

	// Nil runner default
	out, err = runSingleRequest(t, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"gerrit_show"}}`, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp := decodeRPCResponse(t, out)
	var ctr callToolResult
	_ = json.Unmarshal(mustMarshal(t, resp.Result), &ctr)
	if !ctr.IsError || ctr.Content[0].Text != "runner not configured" {
		t.Fatalf("expected runner not configured error, got %+v", ctr)
	}

	// bestErrorText variants
	errCases := []struct {
		stdout, stderr string
		code           int
		want           string
	}{
		{"out msg", "err msg", 1, "err msg\nout msg"},
		{"", "err only", 2, "err only"},
		{"out only", "", 3, "out only"},
		{"  ", "  ", 42, "command failed with exit code 42"},
	}
	for _, ec := range errCases {
		out, err := runSingleRequest(t, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"gerrit_show"}}`,
			func(context.Context, []string, string, string, string) (string, string, int) {
				return ec.stdout, ec.stderr, ec.code
			})
		if err != nil {
			t.Fatal(err)
		}
		var res callToolResult
		_ = json.Unmarshal(mustMarshal(t, decodeRPCResponse(t, out).Result), &res)
		if !res.IsError || res.Content[0].Text != ec.want {
			t.Fatalf("got %+v, want %q", res, ec.want)
		}
	}
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("boom read") }

type errWriter struct{}

func (errWriter) Write([]byte) (int, error) { return 0, errors.New("boom write") }

type cancelOnWriteWriter struct {
	cancel context.CancelFunc
}

func (w cancelOnWriteWriter) Write(p []byte) (int, error) {
	w.cancel()
	time.Sleep(10 * time.Millisecond)
	return len(p), nil
}

func TestServeContextAndIOErrors(t *testing.T) {
	// Pre-cancelled context on blocking pipe
	pr, pw := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s := NewServer("1.0.0", nil)
	if err := s.Serve(ctx, pr, io.Discard); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	_ = pw.Close()
	_ = pr.Close()

	// Cancel mid-stream while scanner goroutine tries to send next line
	ctx2, cancel2 := context.WithCancel(context.Background())
	twoLines := `{"jsonrpc":"2.0","id":1,"method":"ping"}` + "\n" + `{"jsonrpc":"2.0","id":2,"method":"ping"}` + "\n"
	if err := s.Serve(ctx2, strings.NewReader(twoLines), cancelOnWriteWriter{cancel: cancel2}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled mid-stream, got %v", err)
	}

	// Reader error
	if err := s.Serve(context.Background(), errReader{}, io.Discard); err == nil || err.Error() != "boom read" {
		t.Fatalf("expected boom read, got %v", err)
	}

	// Writer error
	if err := s.Serve(context.Background(), strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`+"\n"), errWriter{}); err == nil || err.Error() != "boom write" {
		t.Fatalf("expected boom write, got %v", err)
	}

	// Large payload (> 64KB default scanner limit, within 10MB maxScannerBuffer)
	bigText := strings.Repeat("x", 128*1024)
	req := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"gerrit_search","arguments":{"query":` + mustQuote(t, bigText) + `}}}` + "\n"
	sLarge := NewServer("1.0.0", func(_ context.Context, args []string, _, _, _ string) (string, string, int) {
		return args[len(args)-1], "", 0
	})
	var bigOut strings.Builder
	if err := sLarge.Serve(context.Background(), strings.NewReader(req), &bigOut); err != nil {
		t.Fatalf("large payload failed: %v", err)
	}
	var ctr callToolResult
	_ = json.Unmarshal(mustMarshal(t, decodeRPCResponse(t, bigOut.String()).Result), &ctr)
	if ctr.IsError || ctr.Content[0].Text != bigText {
		t.Fatalf("large payload mismatch: len=%d", len(ctr.Content[0].Text))
	}

	// StructuredContent populated for JSON objects & panic recovery returns isError: true
	rawStruct, err := runSingleRequest(t, `{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"gerrit_show","arguments":{"change_id":"123"}}}`,
		func(context.Context, []string, string, string, string) (string, string, int) {
			return `{"status":"success","change_number":123}`, "", 0
		})
	if err != nil {
		t.Fatal(err)
	}
	var scRes callToolResult
	_ = json.Unmarshal(mustMarshal(t, decodeRPCResponse(t, rawStruct).Result), &scRes)
	if scRes.IsError || scRes.StructuredContent["status"] != "success" {
		t.Fatalf("expected structuredContent, got %+v", scRes)
	}

	rawPanic, err := runSingleRequest(t, `{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"gerrit_show","arguments":{}}}`,
		func(context.Context, []string, string, string, string) (string, string, int) {
			panic("unexpected crash")
		})
	if err != nil {
		t.Fatal(err)
	}
	var panicRes callToolResult
	_ = json.Unmarshal(mustMarshal(t, decodeRPCResponse(t, rawPanic).Result), &panicRes)
	if !panicRes.IsError || !strings.Contains(panicRes.Content[0].Text, "unexpected crash") {
		t.Fatalf("expected panic recovery as isError:true, got %+v", panicRes)
	}
}

func mustMarshal(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func mustQuote(t *testing.T, s string) string {
	t.Helper()
	return string(mustMarshal(t, s))
}
