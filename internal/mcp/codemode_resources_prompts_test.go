package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type syncBuf struct {
	mu sync.Mutex
	b  strings.Builder
}

func (w *syncBuf) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.Write(p)
}

func (w *syncBuf) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.String()
}

type liveSession struct {
	pw   *io.PipeWriter
	out  *syncBuf
	done chan error
}

func startLive(s *Server) *liveSession {
	pr, pw := io.Pipe()
	out := &syncBuf{}
	done := make(chan error, 1)
	go func() { done <- s.Serve(context.Background(), pr, out) }()
	return &liveSession{pw: pw, out: out, done: done}
}

func (ls *liveSession) send(t *testing.T, line string) {
	t.Helper()
	if _, err := io.WriteString(ls.pw, line+"\n"); err != nil {
		t.Fatal(err)
	}
}

func (ls *liveSession) waitFor(t *testing.T, want string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(ls.out.String(), want) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %q; output:\n%s", want, ls.out.String())
		}
		time.Sleep(time.Millisecond)
	}
}

func (ls *liveSession) finish(t *testing.T) {
	t.Helper()
	_ = ls.pw.Close()
	select {
	case err := <-ls.done:
		if err != nil {
			t.Fatalf("Serve returned %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not return after stdin closed")
	}
}

func fixedRunner(stdout, stderr string, code int) Runner {
	return func(context.Context, []string, string, string, string) (string, string, int) {
		return stdout, stderr, code
	}
}

func serveLines(t *testing.T, s *Server, lines ...string) []string {
	t.Helper()
	var out strings.Builder
	if err := s.Serve(context.Background(), strings.NewReader(strings.Join(lines, "\n")+"\n"), &out); err != nil {
		t.Fatalf("Serve: %v", err)
	}
	return strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
}

func rpcResult(t *testing.T, raw string, into any) {
	t.Helper()
	resp := decodeRPCResponse(t, raw)
	if resp.Error != nil {
		t.Fatalf("unexpected error: %+v", resp.Error)
	}
	if err := json.Unmarshal(mustMarshal(t, resp.Result), into); err != nil {
		t.Fatal(err)
	}
}

func TestOptionsAndReadOnlyAccessor(t *testing.T) {
	var calls atomic.Int64
	fixed := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	s := NewServer("1", nil, WithReadOnly(true), WithPollInterval(0), WithNow(nil))
	if !s.ReadOnly() {
		t.Fatal("expected read-only server")
	}
	if s.pollInterval != defaultPollInterval {
		t.Fatalf("poll interval 0 should be ignored, got %v", s.pollInterval)
	}
	if s.now == nil {
		t.Fatal("nil clock should be ignored")
	}
	s2 := NewServer("1", nil, WithPollInterval(time.Second), WithNow(func() time.Time {
		calls.Add(1)
		return fixed
	}), WithReadOnly(false))
	if s2.ReadOnly() || s2.pollInterval != time.Second {
		t.Fatalf("unexpected options: readOnly=%v poll=%v", s2.ReadOnly(), s2.pollInterval)
	}
	if got := s2.now(); !got.Equal(fixed) || calls.Load() != 1 {
		t.Fatalf("clock not applied: %v", got)
	}
	if NewServer("1", nil).ReadOnly() {
		t.Fatal("default server must not be read-only")
	}
}

func TestInitializeProtocolVersionsAndCapabilities(t *testing.T) {
	for _, tc := range []struct{ requested, want string }{
		{"2025-11-25", "2025-11-25"},
		{"2026-07-28", "2026-07-28"},
		{"", "2025-06-18"},
		{"1999-01-01", "2025-06-18"},
	} {
		s := NewServer("1", nil)
		line := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"` + tc.requested + `"}}`
		out := serveLines(t, s, line)
		var res initializeResult
		rpcResult(t, out[0], &res)
		if res.ProtocolVersion != tc.want {
			t.Fatalf("requested %q: got %q want %q", tc.requested, res.ProtocolVersion, tc.want)
		}
	}

	out := serveLines(t, NewServer("1", nil), `{"jsonrpc":"2.0","id":1,"method":"initialize"}`)
	var caps map[string]any
	var res struct {
		Capabilities map[string]any `json:"capabilities"`
		Instructions string         `json:"instructions"`
	}
	rpcResult(t, out[0], &res)
	caps = res.Capabilities
	if caps["resources"].(map[string]any)["subscribe"] != true {
		t.Fatalf("resources.subscribe missing: %v", caps)
	}
	for _, key := range []string{"tools", "prompts", "logging"} {
		if _, ok := caps[key]; !ok {
			t.Fatalf("capability %q missing: %v", key, caps)
		}
	}
	ext := caps["extensions"].(map[string]any)["io.modelcontextprotocol/events"].(map[string]any)
	if ext["listChanged"] != false {
		t.Fatalf("unexpected events extension: %v", ext)
	}
	if !strings.Contains(res.Instructions, "gerrit://schema/types.d.ts") || strings.Contains(res.Instructions, "Read-only mode") {
		t.Fatalf("unexpected instructions: %q", res.Instructions)
	}

	out = serveLines(t, NewServer("1", nil, WithReadOnly(true)), `{"jsonrpc":"2.0","id":1,"method":"initialize"}`)
	rpcResult(t, out[0], &res)
	if !strings.Contains(res.Instructions, "Read-only mode") {
		t.Fatalf("read-only note missing: %q", res.Instructions)
	}

	out = serveLines(t, NewServer("1", nil), `{"jsonrpc":"2.0","id":1,"method":"initialize","params":"bad"}`)
	if resp := decodeRPCResponse(t, out[0]); resp.Error == nil || resp.Error.Code != codeInvalidParams {
		t.Fatalf("expected -32602, got %+v", resp)
	}
}

func TestReadOnlyModeFiltersToolsAndCalls(t *testing.T) {
	var got []string
	s := NewServer("1", func(_ context.Context, args []string, _, _, _ string) (string, string, int) {
		got = args
		return `{"status":"success"}`, "", 0
	}, WithReadOnly(true))

	out := serveLines(t, s, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	var list toolsListResult
	rpcResult(t, out[0], &list)
	if len(list.Tools) != 9 {
		t.Fatalf("expected 9 read-only tools, got %d", len(list.Tools))
	}
	for _, tool := range list.Tools {
		if !tool.Annotations.ReadOnlyHint {
			t.Fatalf("write tool %q listed in read-only mode", tool.Name)
		}
	}

	out = serveLines(t, s, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"gerrit_review","arguments":{"change_id":"1"}}}`)
	resp := decodeRPCResponse(t, out[0])
	if resp.Error == nil || resp.Error.Code != codeInvalidParams || resp.Error.Message != "Tool disabled in read-only mode: gerrit_review" {
		t.Fatalf("expected read-only rejection, got %+v", resp)
	}

	out = serveLines(t, s, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"gerrit_profiles"}}`)
	var ctr callToolResult
	rpcResult(t, out[0], &ctr)
	if ctr.IsError || strings.Join(got, " ") != "profiles --json" {
		t.Fatalf("gerrit_profiles should run in read-only mode, args=%v result=%+v", got, ctr)
	}
}

func TestGerritProfilesTool(t *testing.T) {
	var got []string
	var gotProfile string
	s := NewServer("1", func(_ context.Context, args []string, _, _, profile string) (string, string, int) {
		got, gotProfile = args, profile
		return `{"status":"success","default_profile":"work","profiles":[]}`, "", 0
	})
	out := serveLines(t, s, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"gerrit_profiles","arguments":{"profile":"work"}}}`)
	var ctr callToolResult
	rpcResult(t, out[0], &ctr)
	if strings.Join(got, " ") != "profiles --json" || gotProfile != "work" || ctr.StructuredContent["default_profile"] != "work" {
		t.Fatalf("unexpected profiles call: args=%v profile=%q result=%+v", got, gotProfile, ctr)
	}
	if args, _, _ := buildProfiles(profilesArgs{}); strings.Join(args, " ") != "profiles --json" {
		t.Fatalf("buildProfiles args = %v", args)
	}
}

func TestSyncMethodRouting(t *testing.T) {
	s := NewServer("1", fixedRunner(`{"status":"success"}`, "", 0))
	cases := []struct {
		line string
		want string
	}{
		{`{"jsonrpc":"2.0","id":1,"method":"resources/list"}`, `"uri":"gerrit://mine"`},
		{`{"jsonrpc":"2.0","id":1,"method":"resources/templates/list"}`, `"uriTemplate":"gerrit://changes/{change_id}/file/{path}"`},
		{`{"jsonrpc":"2.0","id":1,"method":"resources/read","params":{"uri":"gerrit://mine"}}`, `"mimeType":"application/json"`},
		{`{"jsonrpc":"2.0","id":1,"method":"resources/unsubscribe","params":{"uri":"gerrit://mine"}}`, `"result":{}`},
		{`{"jsonrpc":"2.0","id":1,"method":"resources/subscribe","params":{"uri":"bogus"}}`, `"code":-32602`},
		{`{"jsonrpc":"2.0","id":1,"method":"prompts/list"}`, `"name":"triage-incoming"`},
		{`{"jsonrpc":"2.0","id":1,"method":"prompts/get","params":{"name":"summarize-change"}}`, `"messages"`},
		{`{"jsonrpc":"2.0","id":1,"method":"logging/setLevel","params":{"level":"error"}}`, `"result":{}`},
		{`{"jsonrpc":"2.0","id":1,"method":"logging/setLevel","params":{"level":"loud"}}`, `"code":-32602`},
		{`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"gerrit_profiles"}}`, `"isError":false`},
	}
	for _, tc := range cases {
		out := serveLines(t, s, tc.line)
		if !strings.Contains(out[len(out)-1], tc.want) {
			t.Fatalf("%s: response %q does not contain %q", tc.line, out[len(out)-1], tc.want)
		}
	}

	ctx := context.Background()
	for _, method := range []string{"tools/call", "resources/read"} {
		resp := s.handleRequest(ctx, rpcRequest{ID: json.RawMessage("1"), Method: method, Params: json.RawMessage(`{"name":"gerrit_show","uri":"gerrit://mine"}`)})
		if resp == nil || resp.Error != nil {
			t.Fatalf("handleRequest(%s) = %+v", method, resp)
		}
	}
	if resp := s.handleRequest(ctx, rpcRequest{ID: json.RawMessage("1"), Method: "nope"}); resp.Error == nil || resp.Error.Code != codeMethodNotFound {
		t.Fatalf("expected -32601, got %+v", resp)
	}
}

func TestLoggingLevelsAndDispatchLogs(t *testing.T) {
	fixed := time.Date(2026, 5, 6, 7, 8, 9, 0, time.UTC)
	s := NewServer("1", fixedRunner(`{"status":"success"}`, "", 0), WithNow(func() time.Time { return fixed }))

	s.emitLog("bogus", "x", nil)
	s.emitLog("info", "x", nil)

	out := serveLines(t, s,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"gerrit_profiles"}}`,
	)
	if len(out) != 1 {
		t.Fatalf("logs must stay off until logging/setLevel, got %v", out)
	}

	lines := serveLines(t, s,
		`{"jsonrpc":"2.0","id":1,"method":"logging/setLevel","params":{"level":"info"}}`,
		`{"jsonrpc":"2.0","id":2,"method":"resources/read","params":{"uri":"gerrit://profiles?profile=work"}}`,
	)
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, `"method":"notifications/message"`) || !strings.Contains(joined, `"event":"resources/read"`) || !strings.Contains(joined, `"time":"2026-05-06T07:08:09Z"`) {
		t.Fatalf("expected resource dispatch log, got:\n%s", joined)
	}
	for _, l := range lines {
		if strings.Contains(l, "notifications/message") && strings.Contains(l, "profile=work") {
			t.Fatalf("log leaked the query string: %s", l)
		}
	}

	lines = serveLines(t, s,
		`{"jsonrpc":"2.0","id":1,"method":"logging/setLevel","params":{"level":"error"}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"gerrit_profiles"}}`,
	)
	if strings.Contains(strings.Join(lines, "\n"), "notifications/message") {
		t.Fatalf("info log should be suppressed at error level: %v", lines)
	}

	lines = serveLines(t, s, `{"jsonrpc":"2.0","id":1,"method":"logging/setLevel","params":"bad"}`)
	if resp := decodeRPCResponse(t, lines[0]); resp.Error == nil || resp.Error.Code != codeInvalidParams {
		t.Fatalf("expected -32602 for bad setLevel params, got %+v", resp)
	}
}

func TestProgressNotificationsOnCompletion(t *testing.T) {
	s := NewServer("1", fixedRunner(`{"status":"success"}`, "", 0))
	lines := serveLines(t, s, `{"jsonrpc":"2.0","id":1,"method":"resources/read","params":{"uri":"gerrit://mine","_meta":{"progressToken":7}}}`)
	if len(lines) != 3 {
		t.Fatalf("expected started, completed, and response; got %d lines:\n%s", len(lines), strings.Join(lines, "\n"))
	}
	for i, want := range []string{`"progress":0`, `"progress":1`} {
		if !strings.Contains(lines[i], `"method":"notifications/progress"`) || !strings.Contains(lines[i], `"progressToken":7`) || !strings.Contains(lines[i], want) {
			t.Fatalf("progress line %d = %s", i, lines[i])
		}
	}
	if !strings.Contains(lines[1], `"message":"completed"`) || !strings.Contains(lines[2], `"id":1,`) {
		t.Fatalf("unexpected progress or response lines:\n%s", strings.Join(lines, "\n"))
	}
}

func TestProgressTokenParsing(t *testing.T) {
	cases := []struct {
		params string
		want   string
	}{
		{`{"_meta":{"progressToken":"abc"}}`, `"abc"`},
		{`{"_meta":{"progressToken":-3}}`, `-3`},
		{`{"_meta":{"progressToken":true}}`, ``},
		{`{"_meta":{"progressToken":null}}`, ``},
		{`{"_meta":"nope"}`, ``},
		{`{}`, ``},
		{`"bad"`, ``},
		{``, ``},
	}
	for _, tc := range cases {
		got := progressToken(json.RawMessage(tc.params))
		if string(got) != tc.want {
			t.Fatalf("progressToken(%s) = %q, want %q", tc.params, got, tc.want)
		}
	}
}

func TestCanonicalIDMatchesEquivalentNumbers(t *testing.T) {
	if canonicalID(json.RawMessage("1")) != canonicalID(json.RawMessage("1.0")) {
		t.Fatal("1 and 1.0 should share a key")
	}
	if canonicalID(json.RawMessage(`"1"`)) == canonicalID(json.RawMessage("1")) {
		t.Fatal("string and number ids must differ")
	}
}

func TestCancelledRequestSuppressesResponse(t *testing.T) {
	entered := make(chan struct{})
	s := NewServer("1", func(ctx context.Context, _ []string, _, _, _ string) (string, string, int) {
		close(entered)
		<-ctx.Done()
		return `{"status":"late"}`, "", 0
	})
	ls := startLive(s)
	ls.send(t, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"gerrit_show","_meta":{"progressToken":"p1"}}}`)
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("runner was never entered")
	}
	ls.waitFor(t, `"message":"started"`)
	ls.send(t, `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1,"reason":"user"}}`)
	ls.send(t, `{"jsonrpc":"2.0","id":2,"method":"ping"}`)
	ls.waitFor(t, `"id":2,`)
	ls.finish(t)

	out := ls.out.String()
	if strings.Contains(out, `"id":1,`) {
		t.Fatalf("cancelled request must not get a response:\n%s", out)
	}
	if strings.Contains(out, `"message":"completed"`) {
		t.Fatalf("cancelled request must not report completion:\n%s", out)
	}
}

func TestCancelUnknownRequestAndBadCancelParams(t *testing.T) {
	s := NewServer("1", fixedRunner("{}", "", 0))
	lines := serveLines(t, s,
		`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":99}}`,
		`{"jsonrpc":"2.0","method":"notifications/cancelled","params":"bad"}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":5,"method":"ping"}`,
	)
	if len(lines) != 1 || !strings.Contains(lines[0], `"id":5,`) {
		t.Fatalf("notifications must not produce output, got %v", lines)
	}
}

func TestDuplicateRequestIDRejectedWhileInFlight(t *testing.T) {
	entered := make(chan struct{})
	s := NewServer("1", func(ctx context.Context, _ []string, _, _, _ string) (string, string, int) {
		close(entered)
		<-ctx.Done()
		return "", "", 1
	})
	ls := startLive(s)
	ls.send(t, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"gerrit_show"}}`)
	<-entered
	ls.send(t, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"gerrit_show"}}`)
	ls.waitFor(t, "already in use")
	ls.send(t, `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`)
	ls.finish(t)
	if strings.Count(ls.out.String(), `"id":1,`) != 1 {
		t.Fatalf("expected only the duplicate-id error, got:\n%s", ls.out.String())
	}
}

func TestNonBlockingDispatchAnswersWhileToolRuns(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	s := NewServer("1", func(context.Context, []string, string, string, string) (string, string, int) {
		close(entered)
		<-release
		return "{}", "", 0
	})
	ls := startLive(s)
	ls.send(t, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"gerrit_show"}}`)
	<-entered
	ls.send(t, `{"jsonrpc":"2.0","id":2,"method":"ping"}`)
	ls.waitFor(t, `"id":2,`)
	if strings.Contains(ls.out.String(), `"id":1,`) {
		t.Fatal("slow tool answered before it was released")
	}
	close(release)
	ls.waitFor(t, `"id":1,`)
	ls.finish(t)
}

func TestNotifyWriteErrorStopsServe(t *testing.T) {
	s := NewServer("1", fixedRunner("{}", "", 0))
	var out strings.Builder
	err := s.Serve(context.Background(), strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"gerrit_show","_meta":{"progressToken":1}}}`+"\n"), errWriter{})
	if err == nil || err.Error() != "boom write" {
		t.Fatalf("expected boom write from async progress, got %v (out=%q)", err, out.String())
	}
}

func TestWriteAndFailHelpers(t *testing.T) {
	s := NewServer("1", nil)
	if err := s.writeMsg(make(chan int)); err == nil {
		t.Fatal("expected marshal error")
	}
	if err := s.writeMsg(map[string]int{"a": 1}); err != nil {
		t.Fatalf("writeMsg without writer should be a no-op, got %v", err)
	}
	s.reply(nil)
	s.notify("notifications/test", map[string]int{"a": 1})
	s.fail(errors.New("ignored without serve"))
	if s.sess != nil {
		t.Fatal("fail must not create a session")
	}
	s.notifyProgress(json.RawMessage("1"), 0, "started")
}

func TestHandleLineBranches(t *testing.T) {
	out := serveLines(t, NewServer("1", nil),
		`{"jsonrpc":"2.0","id":1,"method":"ping","extra":{"bad":`,
		`{"jsonrpc":"2.0","id":1,"method":"ping","jsonrpc":5}`,
	)
	if len(out) != 2 {
		t.Fatalf("expected two error responses, got %v", out)
	}
	if resp := decodeRPCResponse(t, out[0]); resp.Error == nil || resp.Error.Code != codeParseError {
		t.Fatalf("expected parse error, got %+v", resp)
	}
	if resp := decodeRPCResponse(t, out[1]); resp.Error == nil || resp.Error.Code != codeInvalidRequest {
		t.Fatalf("expected invalid request for array id, got %+v", resp)
	}
}

func TestResourcesListAndTemplates(t *testing.T) {
	s := NewServer("1", nil)
	out := serveLines(t, s, `{"jsonrpc":"2.0","id":1,"method":"resources/list"}`)
	var list resourceListResult
	rpcResult(t, out[0], &list)
	if len(list.Resources) != 5 {
		t.Fatalf("expected 5 static resources, got %d", len(list.Resources))
	}
	out = serveLines(t, s, `{"jsonrpc":"2.0","id":1,"method":"resources/templates/list"}`)
	var templates resourceTemplateListResult
	rpcResult(t, out[0], &templates)
	if len(templates.ResourceTemplates) != 6 {
		t.Fatalf("expected 6 templates, got %d", len(templates.ResourceTemplates))
	}
}

func TestResourceReadBuildsExpectedCommands(t *testing.T) {
	cases := []struct {
		uri      string
		wantArgs string
		wantProf string
		stdout   string
		wantText string
		wantMime string
	}{
		{"gerrit://mine", "search --json -- is:open owner:self", "", `{"a":1}`, `{"a":1}`, mimeJSON},
		{"gerrit://incoming", "search --json -- is:open reviewer:self -owner:self", "", `{}`, `{}`, mimeJSON},
		{"gerrit://profiles?profile=work", "profiles --json", "work", `{}`, `{}`, mimeJSON},
		{"gerrit://changes/123", "show --no-diff --json -- 123", "", `{}`, `{}`, mimeJSON},
		{"gerrit://changes/123/diff", "diff --json -- 123", "", `{}`, `{}`, mimeJSON},
		{"gerrit://changes/123/comments", "comments --json -- 123", "", `{}`, `{}`, mimeJSON},
		{"gerrit://changes/123/files", "files --json -- 123", "", `{}`, `{}`, mimeJSON},
		{"gerrit://changes/123/revisions", "revisions --json -- 123", "", `{}`, `{}`, mimeJSON},
		{"gerrit://changes/123/file/src/a.go", "cat --json -- 123 src/a.go", "", `{"content":"package a"}`, "package a", mimeText},
	}
	for _, tc := range cases {
		var gotArgs []string
		var gotProfile string
		s := NewServer("1", func(_ context.Context, args []string, _, _, profile string) (string, string, int) {
			gotArgs, gotProfile = args, profile
			return tc.stdout, "", 0
		})
		out := serveLines(t, s, `{"jsonrpc":"2.0","id":1,"method":"resources/read","params":{"uri":"`+tc.uri+`"}}`)
		var res resourceReadResult
		rpcResult(t, out[0], &res)
		if strings.Join(gotArgs, " ") != tc.wantArgs || gotProfile != tc.wantProf {
			t.Fatalf("%s: args=%q profile=%q", tc.uri, strings.Join(gotArgs, " "), gotProfile)
		}
		if len(res.Contents) != 1 || res.Contents[0].Text != tc.wantText || res.Contents[0].MimeType != tc.wantMime || res.Contents[0].URI != tc.uri {
			t.Fatalf("%s: unexpected contents %+v", tc.uri, res.Contents)
		}
	}
}

func TestResourceReadSchemaResources(t *testing.T) {
	s := NewServer("1", nil, WithReadOnly(true))
	ts, err := s.readResource(context.Background(), "gerrit://schema/types.d.ts")
	if err != nil || ts.mime != mimeTS || !strings.Contains(ts.text, "declare namespace gerrit {") || strings.Contains(ts.text, "function gerrit_review(") {
		t.Fatalf("types.d.ts should cover read-only tools only: %+v %v", ts, err)
	}
	tools, rerr := s.readResource(context.Background(), "gerrit://schema/tools.json")
	if rerr != nil || tools.mime != mimeJSON || !strings.Contains(tools.text, `"gerrit_profiles"`) || strings.Contains(tools.text, `"gerrit_api"`) {
		t.Fatalf("tools.json should list read-only tools only: %+v %v", tools, rerr)
	}
}

func TestResourceURIValidation(t *testing.T) {
	invalid := []string{
		"",
		"http://changes/1",
		"gerrit://[bad",
		"gerrit://unknown",
		"gerrit://changes",
		"gerrit://changes/",
		"gerrit://changes/1/bogus",
		"gerrit://changes/1/file",
		"gerrit://changes/../diff",
		"gerrit://changes/1//diff",
		"gerrit://changes/1/./diff",
		"gerrit://changes/1/file/a/../b",
		"gerrit://mine/extra",
		"gerrit://schema/other",
	}
	for _, uri := range invalid {
		if _, bad := parseResourceURI(uri); bad == nil || bad.Code != codeInvalidParams {
			t.Fatalf("%q should be rejected with -32602, got %+v", uri, bad)
		}
	}
	if ref, bad := parseResourceURI("gerrit://changes/7/file/a/b.go?profile=p"); bad != nil || ref.kind != "file" || ref.file != "a/b.go" || ref.profile != "p" {
		t.Fatalf("file ref parse = %+v %+v", ref, bad)
	}
}

func TestResourceReadErrors(t *testing.T) {
	s := NewServer("1", fixedRunner("", "ger failed", 1))
	out := serveLines(t, s,
		`{"jsonrpc":"2.0","id":1,"method":"resources/read","params":{"uri":"gerrit://mine"}}`,
		`{"jsonrpc":"2.0","id":2,"method":"resources/read","params":{"uri":"gerrit://nope"}}`,
		`{"jsonrpc":"2.0","id":3,"method":"resources/read","params":"bad"}`,
	)
	byID := map[string]rpcResponse{}
	for _, line := range out {
		resp := decodeRPCResponse(t, line)
		byID[string(resp.ID)] = resp
	}
	if resp := byID["1"]; resp.Error == nil || resp.Error.Code != codeResourceFailure || resp.Error.Message != "ger failed" {
		t.Fatalf("expected -32002 with ger error text, got %+v", resp)
	}
	if resp := byID["2"]; resp.Error == nil || resp.Error.Code != codeInvalidParams {
		t.Fatalf("expected -32602 for unknown resource, got %+v", resp)
	}
	if resp := byID["3"]; resp.Error == nil || resp.Error.Code != codeInvalidParams {
		t.Fatalf("expected -32602 for bad params, got %+v", resp)
	}

	bad := NewServer("1", fixedRunner("not json", "", 0))
	out = serveLines(t, bad, `{"jsonrpc":"2.0","id":1,"method":"resources/read","params":{"uri":"gerrit://changes/1/file/a.go"}}`)
	if resp := decodeRPCResponse(t, out[0]); resp.Error == nil || resp.Error.Code != codeResourceFailure || !strings.Contains(resp.Error.Message, "Invalid cat output") {
		t.Fatalf("expected cat decode failure, got %+v", resp)
	}
}

func TestSubscribeUnsubscribeValidation(t *testing.T) {
	s := NewServer("1", fixedRunner("", "down", 1))
	ctx := context.Background()
	if resp := s.handleRequest(ctx, rpcRequest{ID: json.RawMessage("1"), Method: "resources/subscribe", Params: json.RawMessage(`"bad"`)}); resp.Error == nil || resp.Error.Code != codeInvalidParams {
		t.Fatalf("expected -32602 for bad subscribe params, got %+v", resp)
	}
	if resp := s.handleRequest(ctx, rpcRequest{ID: json.RawMessage("1"), Method: "resources/subscribe", Params: json.RawMessage(`{"uri":"gerrit://mine"}`)}); resp.Error == nil || resp.Error.Code != codeResourceFailure {
		t.Fatalf("expected -32002 when the initial read fails, got %+v", resp)
	}
	if resp := s.handleRequest(ctx, rpcRequest{ID: json.RawMessage("1"), Method: "resources/unsubscribe", Params: json.RawMessage(`"bad"`)}); resp.Error == nil || resp.Error.Code != codeInvalidParams {
		t.Fatalf("expected -32602 for bad unsubscribe params, got %+v", resp)
	}
	if resp := s.handleRequest(ctx, rpcRequest{ID: json.RawMessage("1"), Method: "resources/unsubscribe", Params: json.RawMessage(`{"uri":"https://x"}`)}); resp.Error == nil || resp.Error.Code != codeInvalidParams {
		t.Fatalf("expected -32602 for invalid unsubscribe uri, got %+v", resp)
	}
	if resp := s.handleRequest(ctx, rpcRequest{ID: json.RawMessage("1"), Method: "resources/unsubscribe", Params: json.RawMessage(`{"uri":"gerrit://mine"}`)}); resp.Error != nil {
		t.Fatalf("unsubscribe of an unknown uri should succeed, got %+v", resp)
	}
	if resp := s.handleRequest(ctx, rpcRequest{ID: json.RawMessage("1"), Method: "resources/subscribe", Params: json.RawMessage(`{"uri":"gerrit://schema/types.d.ts"}`)}); resp.Error != nil {
		t.Fatalf("generated resources should subscribe without ger, got %+v", resp)
	}
	if _, ok := s.subs["gerrit://schema/types.d.ts"]; !ok {
		t.Fatal("subscription was not recorded")
	}
	if s.sess != nil {
		t.Fatal("subscribing outside Serve must not start a watcher")
	}
}

func TestLiveWatcherNotifiesOnChange(t *testing.T) {
	var n atomic.Int64
	s := NewServer("1", func(context.Context, []string, string, string, string) (string, string, int) {
		return fmt.Sprintf(`{"rev":%d}`, n.Add(1)), "", 0
	}, WithPollInterval(time.Millisecond))
	ls := startLive(s)
	ls.send(t, `{"jsonrpc":"2.0","id":1,"method":"resources/subscribe","params":{"uri":"gerrit://changes/42"}}`)
	ls.waitFor(t, `"id":1,`)
	ls.send(t, `{"jsonrpc":"2.0","id":2,"method":"resources/subscribe","params":{"uri":"gerrit://changes/42"}}`)
	ls.waitFor(t, `"id":2,`)
	ls.waitFor(t, `"method":"notifications/resources/updated"`)
	ls.waitFor(t, `"uri":"gerrit://changes/42"`)
	ls.send(t, `{"jsonrpc":"2.0","id":3,"method":"resources/unsubscribe","params":{"uri":"gerrit://changes/42"}}`)
	ls.waitFor(t, `"id":3,`)
	ls.finish(t)
}

func TestPollSubscriptionsBranches(t *testing.T) {
	var mode atomic.Int64
	s := NewServer("1", func(context.Context, []string, string, string, string) (string, string, int) {
		switch mode.Load() {
		case 0:
			return "same", "", 0
		case 1:
			return "", "down", 1
		default:
			return "changed", "", 0
		}
	})
	buf := &syncBuf{}
	s.setWriter(buf)
	ctx := context.Background()
	uri := "gerrit://changes/5"
	s.subs[uri] = hashText("same")

	s.pollSubscriptions(ctx)
	if buf.String() != "" {
		t.Fatalf("unchanged content must not notify: %q", buf.String())
	}

	mode.Store(1)
	s.pollSubscriptions(ctx)
	if buf.String() != "" || s.subs[uri] != hashText("same") {
		t.Fatal("failed read must leave the subscription untouched")
	}

	mode.Store(2)
	s.pollSubscriptions(ctx)
	if !strings.Contains(buf.String(), `"uri":"gerrit://changes/5"`) || s.subs[uri] != hashText("changed") {
		t.Fatalf("changed content must notify and update the hash: %q", buf.String())
	}

	delete(s.subs, uri)
	s.pollSubscriptions(ctx)
	if _, ok := s.subs[uri]; ok {
		t.Fatal("unsubscribed uri must not be re-added")
	}
}

func TestWatchStopsOnCancel(t *testing.T) {
	s := NewServer("1", nil)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	cancel()
	go s.watch(ctx, done)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("watcher did not stop")
	}
}

func TestStartWatcherOnlyDuringServe(t *testing.T) {
	s := NewServer("1", fixedRunner("{}", "", 0), WithPollInterval(time.Hour))
	s.mu.Lock()
	s.startWatcherLocked()
	s.mu.Unlock()
	if s.sess != nil {
		t.Fatal("no session expected outside Serve")
	}
}

func TestPromptsListAndGet(t *testing.T) {
	s := NewServer("1", nil)
	out := serveLines(t, s, `{"jsonrpc":"2.0","id":1,"method":"prompts/list"}`)
	var list promptsListResult
	rpcResult(t, out[0], &list)
	names := []string{}
	for _, p := range list.Prompts {
		names = append(names, p.Name)
	}
	if strings.Join(names, ",") != "review-change,address-comments,summarize-change,triage-incoming" {
		t.Fatalf("unexpected prompts: %v", names)
	}

	cases := []struct {
		name string
		args string
		want []string
	}{
		{"review-change", `{"change_id":"123","focus":"tests","profile":"work"}`, []string{"Review Gerrit change 123.", "Focus the review on: tests.", `Pass profile "work"`}},
		{"review-change", `{}`, []string{"the change for the current HEAD", "Do not post comments"}},
		{"review-change", `{"focus":"   ","profile":"   "}`, []string{"Report findings"}},
		{"address-comments", `{"change_id":"9"}`, []string{"Address the unresolved review comments on Gerrit change 9.", "Publish them with gerrit_drafts"}},
		{"summarize-change", `{"change_id":"9","profile":"p"}`, []string{"Summarize Gerrit change 9", "under 200 words", "?profile=p"}},
		{"triage-incoming", `{"profile":"p"}`, []string{"gerrit://incoming", "Rank the changes"}},
	}
	for _, tc := range cases {
		line := `{"jsonrpc":"2.0","id":1,"method":"prompts/get","params":{"name":"` + tc.name + `","arguments":` + tc.args + `}}`
		out := serveLines(t, s, line)
		var res promptResult
		rpcResult(t, out[0], &res)
		if len(res.Messages) != 1 || res.Messages[0].Role != "user" || res.Messages[0].Content.Type != "text" {
			t.Fatalf("%s: unexpected messages %+v", tc.name, res.Messages)
		}
		for _, want := range tc.want {
			if !strings.Contains(res.Messages[0].Content.Text, want) {
				t.Fatalf("%s %s: text missing %q:\n%s", tc.name, tc.args, want, res.Messages[0].Content.Text)
			}
		}
		if res.Description == "" {
			t.Fatalf("%s: empty description", tc.name)
		}
	}

	out = serveLines(t, s, `{"jsonrpc":"2.0","id":1,"method":"prompts/get","params":{"name":"nope"}}`)
	if resp := decodeRPCResponse(t, out[0]); resp.Error == nil || resp.Error.Code != codeInvalidParams {
		t.Fatalf("expected -32602 for unknown prompt, got %+v", resp)
	}
	out = serveLines(t, s, `{"jsonrpc":"2.0","id":1,"method":"prompts/get","params":{"name":"review-change","arguments":{"change_id":5}}}`)
	if resp := decodeRPCResponse(t, out[0]); resp.Error == nil || resp.Error.Code != codeInvalidParams {
		t.Fatalf("expected -32602 for non-string argument, got %+v", resp)
	}
	out = serveLines(t, s, `{"jsonrpc":"2.0","id":1,"method":"prompts/get","params":"bad"}`)
	if resp := decodeRPCResponse(t, out[0]); resp.Error == nil || resp.Error.Code != codeInvalidParams {
		t.Fatalf("expected -32602 for bad params, got %+v", resp)
	}
}

func TestGenerateTypeScriptDefsForRegisteredTools(t *testing.T) {
	specs := NewServer("1", nil).activeSpecs()
	first := GenerateTypeScriptDefs(specs)
	if first != GenerateTypeScriptDefs(specs) {
		t.Fatal("output must be deterministic")
	}
	mustContain := []string{
		"declare namespace gerrit {",
		"function gerrit_show(args?: GerritShowArgs): Promise<GerritShowResult>;",
		"function gerrit_cat(args: GerritCatArgs): Promise<GerritCatResult>;",
		"mode?: \"files\" | \"revisions\" | \"related\";",
		"change_id?: string;",
		"reply_to?: string;",
		"message: string;",
		"labels?: Record<string, number>;",
		"query?: string;",
		"/** List configured Gerrit host profiles and the default profile */",
		"retrigger_comment?: string;",
	}
	for _, want := range mustContain {
		if !strings.Contains(first, want) {
			t.Fatalf("typescript output missing %q", want)
		}
	}
	if strings.Index(first, "gerrit_api") > strings.Index(first, "gerrit_cat") {
		t.Fatal("tools must be sorted by name")
	}
}

func TestGenerateTypeScriptDefsTypeMapping(t *testing.T) {
	spec := toolSpec{
		Name:        "x_probe_tool",
		Description: "probe",
		InputSchema: jsonSchema{Type: "object", Properties: map[string]schemaProp{
			"raw":    {Type: "weird"},
			"nums":   {Type: "array"},
			"ids":    {Type: "array", Items: &schemaProp{Type: "integer"}},
			"map":    {Type: "object", AdditionalProperties: &schemaProp{Type: "integer"}},
			"any":    {Type: "object"},
			"choice": {Type: "string", Enum: []string{"a", "b"}},
			"flag":   {Type: "boolean", Description: "toggle"},
			"nested": {Type: "object", Properties: map[string]schemaProp{"inner": {Type: "number"}}, Required: []string{"inner"}},
		}, Required: []string{"flag"}},
	}
	ts := GenerateTypeScriptDefs([]toolSpec{spec})
	for _, want := range []string{
		"function x_probe_tool(args: XProbeToolArgs): Promise<unknown>;",
		"raw?: unknown;",
		"nums?: unknown[];",
		"ids?: (number)[];",
		"map?: Record<string, number>;",
		"any?: Record<string, unknown>;",
		"choice?: \"a\" | \"b\";",
		"/** toggle */",
		"flag: boolean;",
		"nested?: {",
		"inner: number;",
		"interface XProbeToolArgs",
	} {
		if !strings.Contains(ts, want) {
			t.Fatalf("missing %q in:\n%s", want, ts)
		}
	}
	if strings.Contains(ts, "interface XProbeToolResult") {
		t.Fatal("tools without an output schema must not get a result interface")
	}
}

func TestPascalCaseSkipsEmptyParts(t *testing.T) {
	if got := pascalCase("gerrit__show_"); got != "GerritShow" {
		t.Fatalf("pascalCase = %q", got)
	}
}

func TestGenerateToolCatalogJSON(t *testing.T) {
	empty := GenerateToolCatalogJSON(nil)
	if !strings.Contains(empty, `"tools": []`) {
		t.Fatalf("empty catalog = %s", empty)
	}
	full := GenerateToolCatalogJSON(NewServer("1", nil).activeSpecs())
	var parsed struct {
		Tools []toolSpec `json:"tools"`
	}
	if err := json.Unmarshal([]byte(full), &parsed); err != nil {
		t.Fatal(err)
	}
	if len(parsed.Tools) != 13 || parsed.Tools[0].OutputSchema == nil {
		t.Fatalf("catalog should list every tool with output schemas, got %d", len(parsed.Tools))
	}
}

func TestOutputSchemasAreObjects(t *testing.T) {
	for _, tool := range NewServer("1", nil).activeSpecs() {
		if tool.OutputSchema == nil || tool.OutputSchema.Type != "object" || len(tool.OutputSchema.Properties) == 0 {
			t.Fatalf("tool %q needs an object output schema", tool.Name)
		}
		if _, ok := tool.OutputSchema.Properties["status"]; !ok {
			t.Fatalf("tool %q output schema lacks status", tool.Name)
		}
	}
}

func TestWorkflowPromptBuildersDirectly(t *testing.T) {
	if got := joinPrompt([]string{"a"}, map[string]string{"profile": "  "}); got != "a" {
		t.Fatalf("blank profile should add no line, got %q", got)
	}
	if got := changeRef("  "); !strings.Contains(got, "current HEAD") {
		t.Fatalf("blank change id should use HEAD, got %q", got)
	}
	if got := buildAddressComments(map[string]string{}); !strings.Contains(got, "current HEAD") {
		t.Fatalf("address-comments without change id: %q", got)
	}
	if got := buildTriageIncoming(map[string]string{"profile": "p"}); !strings.Contains(got, `Pass profile "p"`) {
		t.Fatalf("triage profile line missing: %q", got)
	}
}

func TestSetLevelAndNotificationBranches(t *testing.T) {
	s := NewServer("1", nil)
	if resp := s.handleSetLevel(json.RawMessage("1"), json.RawMessage(`"bad"`)); resp.Error == nil || resp.Error.Code != codeInvalidParams {
		t.Fatalf("expected -32602, got %+v", resp)
	}
	if resp := s.handleSetLevel(json.RawMessage("1"), json.RawMessage(`{"level":"emergency"}`)); resp.Error != nil {
		t.Fatalf("emergency is a valid level: %+v", resp)
	}
	s.handleNotification(rpcRequest{Method: "notifications/unknown"})
	s.handleNotification(rpcRequest{Method: "notifications/cancelled", Params: json.RawMessage(`"bad"`)})
	s.handleNotification(rpcRequest{Method: "notifications/cancelled"})
}

func TestInitializeRequestForUnknownFields(t *testing.T) {
	resp := NewServer("1", nil).handleInitialize(json.RawMessage("1"), json.RawMessage("null"))
	if resp.Error != nil {
		t.Fatalf("null params should be treated as absent: %+v", resp)
	}
}

func TestReviewHardeningRegressions(t *testing.T) {
	t.Parallel()

	// 1. Code Mode JSDoc escaping (*/ and newlines) and non-identifier/empty property key quoting.
	dts := GenerateTypeScriptDefs([]toolSpec{{
		Name:        "custom_tool",
		Description: "Matches glob a/*/b\nwith newline",
		InputSchema: jsonSchema{
			Type: "object",
			Properties: map[string]schemaProp{
				"kebab-key": {Type: "string", Description: "closes */ comment\r\nline2"},
				"":          {Type: "boolean"},
				"normal_1":  {Type: "integer"},
			},
		},
	}})
	if strings.Contains(dts, "a/*/b") || strings.Contains(dts, "closes */ comment") {
		t.Fatalf("unescaped */ in JSDoc:\n%s", dts)
	}
	if !strings.Contains(dts, `"kebab-key"?: string;`) || !strings.Contains(dts, `""?: boolean;`) || !strings.Contains(dts, `normal_1?: number;`) {
		t.Fatalf("expected quoted non-identifier keys and unquoted identifier:\n%s", dts)
	}

	// 2. Resource URI rejects whitespace segments, userinfo, fragment, and opaque URIs.
	for _, bad := range []string{
		"gerrit://changes/12345/file/%20",
		"gerrit://changes/%20",
		"gerrit://user:pass@mine",
		"gerrit://mine#frag",
		"gerrit:opaque",
	} {
		if _, err := parseResourceURI(bad); err == nil || err.Code != codeInvalidParams {
			t.Fatalf("expected -32602 for %q, got %+v", bad, err)
		}
	}

	// 3. Non-string/non-number JSON-RPC IDs rejected with -32600.
	s := NewServer("1", fixedRunner("{}", "", 0))
	for _, badID := range []string{`{}`, `[]`, `true`, `false`, `null`} {
		out := serveLines(t, s, `{"jsonrpc":"2.0","id":`+badID+`,"method":"ping"}`)
		if len(out) != 1 || !strings.Contains(out[0], `-32600`) {
			t.Fatalf("expected -32600 for id=%s, got %v", badID, out)
		}
	}

	// 4. handleSubscribe respects cancelled context after readResource completes.
	ctx, cancel := context.WithCancel(context.Background())
	sSub := NewServer("1", func(_ context.Context, _ []string, _, _, _ string) (string, string, int) {
		cancel()
		return `{"status":"success"}`, "", 0
	})
	resp := sSub.handleSubscribe(ctx, json.RawMessage("1"), json.RawMessage(`{"uri":"gerrit://mine"}`))
	if resp.Error == nil || resp.Error.Code != codeResourceFailure {
		t.Fatalf("expected -32002 on cancelled subscribe, got %+v", resp)
	}
	if len(sSub.subs) != 0 {
		t.Fatalf("cancelled subscribe must not register subscription: %+v", sSub.subs)
	}

	// 5. Verify aligned outputSchema fields for gerrit_cat, gerrit_review, gerrit_drafts, gerrit_files.
	byName := NewServer("1", nil).byName
	if got := byName["gerrit_cat"].spec.OutputSchema.Properties["revision"].Type; got != "string" {
		t.Fatalf("gerrit_cat.outputSchema.revision must be string, got %q", got)
	}
	if _, ok := byName["gerrit_review"].spec.OutputSchema.Properties["comment_count"]; !ok {
		t.Fatal("gerrit_review.outputSchema missing comment_count")
	}
	if _, ok := byName["gerrit_drafts"].spec.OutputSchema.Properties["draft_count"]; !ok {
		t.Fatal("gerrit_drafts.outputSchema missing draft_count")
	}
	if _, ok := byName["gerrit_files"].spec.OutputSchema.Properties["current_patchset"]; !ok {
		t.Fatal("gerrit_files.outputSchema missing current_patchset")
	}

	// 6. Lightweight subscription polling uses --meta-only for change and --no-context for comments.
	if got := (resourceRef{kind: "change", changeID: "42"}).pollCLIArgs(); !slices.Equal(got, []string{"show", "--meta-only", "--json", "--", "42"}) {
		t.Fatalf("change pollCLIArgs = %v", got)
	}
	if got := (resourceRef{kind: "comments", changeID: "42"}).pollCLIArgs(); !slices.Equal(got, []string{"comments", "--no-context", "--json", "--", "42"}) {
		t.Fatalf("comments pollCLIArgs = %v", got)
	}
	if got := (resourceRef{kind: "profiles"}).pollCLIArgs(); !slices.Equal(got, []string{"profiles", "--json"}) {
		t.Fatalf("profiles pollCLIArgs = %v", got)
	}

	// 7. Subscription cap (max 16): fast path and concurrent post-fetch race path.
	sCap := NewServer("1", fixedRunner(`{"status":"success"}`, "", 0))
	for i := 0; i < maxSubscriptions; i++ {
		sCap.subs[fmt.Sprintf("gerrit://changes/%d", i+1)] = "h"
	}
	if resp := sCap.handleSubscribe(context.Background(), json.RawMessage("1"), json.RawMessage(`{"uri":"gerrit://changes/999"}`)); resp.Error == nil || resp.Error.Code != codeInvalidParams {
		t.Fatalf("expected fast-path subscription limit error, got %+v", resp)
	}
	// Concurrent race: limit fills up while readResource is in flight.
	sRace := NewServer("1", func(context.Context, []string, string, string, string) (string, string, int) {
		return `{"status":"success"}`, "", 0
	})
	var filled bool
	sRace.run = func(context.Context, []string, string, string, string) (string, string, int) {
		if !filled {
			filled = true
			sRace.mu.Lock()
			for i := 0; i < maxSubscriptions; i++ {
				sRace.subs[fmt.Sprintf("gerrit://changes/%d", i+100)] = "h"
			}
			sRace.mu.Unlock()
		}
		return `{"status":"success"}`, "", 0
	}
	if resp := sRace.handleSubscribe(context.Background(), json.RawMessage("2"), json.RawMessage(`{"uri":"gerrit://changes/999"}`)); resp.Error == nil || resp.Error.Code != codeInvalidParams {
		t.Fatalf("expected post-fetch subscription limit error, got %+v", resp)
	}

	// 8. pollSubscriptions reports false when empty, true when ANY resource fails (even if a local resource succeeds), false on recovery.
	sEmpty := NewServer("1", fixedRunner("", "boom", 1))
	if sEmpty.pollSubscriptions(context.Background()) {
		t.Fatal("empty subs should not report failure")
	}
	sMixed := NewServer("1", fixedRunner("", "429 Too Many Requests", 1))
	sMixed.subs["gerrit://schema/types.d.ts"] = "old"
	sMixed.subs["gerrit://changes/42"] = "old"
	if !sMixed.pollSubscriptions(context.Background()) {
		t.Fatal("co-subscribed local resource must not mask remote Gerrit poll failure")
	}
	var watchStep atomic.Int32
	wCtx, wCancel := context.WithCancel(context.Background())
	defer wCancel()
	sWatch := NewServer("1", func(context.Context, []string, string, string, string) (string, string, int) {
		switch watchStep.Add(1) {
		case 1:
			return "", "429 Too Many Requests", 1
		default:
			wCancel()
			return `{"status":"success"}`, "", 0
		}
	}, WithPollInterval(time.Millisecond))
	sWatch.subs["gerrit://mine"] = "old"
	watchDone := make(chan struct{})
	go sWatch.watch(wCtx, watchDone)
	select {
	case <-watchDone:
	case <-time.After(5 * time.Second):
		t.Fatal("watcher did not exit after backoff + recovery")
	}
}
