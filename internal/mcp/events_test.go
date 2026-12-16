package mcp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func fixedNow() time.Time {
	return time.Date(2026, 12, 16, 14, 0, 0, 0, time.UTC)
}

func TestEventEngineDefaultsAndList(t *testing.T) {
	eng := newEventEngine(nil, 0, nil)
	if eng.pollInterval != defaultEventPollInterval {
		t.Fatalf("expected default pollInterval %v, got %v", defaultEventPollInterval, eng.pollInterval)
	}
	if eng.now == nil {
		t.Fatal("expected non-nil default now func")
	}

	// Nil runner fallback returns exit code 70 -> -32002.
	_, rpcErr := eng.Poll(context.Background(), json.RawMessage(`{"name":"gerrit.change.updated"}`))
	if rpcErr == nil || rpcErr.Code != codeEventResourceError || !strings.Contains(rpcErr.Message, "runner not configured") {
		t.Fatalf("expected -32002 runner not configured, got %+v", rpcErr)
	}

	list := eng.List()
	if list.ResultType != "complete" {
		t.Fatalf("expected resultType complete, got %q", list.ResultType)
	}
	if len(list.EventTypes) != 3 {
		t.Fatalf("expected 3 event types, got %d", len(list.EventTypes))
	}
	wantNames := []string{eventChangeUpdated, eventCommentCreated, eventIncomingUpdated}
	for i, spec := range list.EventTypes {
		if spec.Name != wantNames[i] {
			t.Fatalf("event[%d].Name = %q, want %q", i, spec.Name, wantNames[i])
		}
		if spec.Title == "" || spec.Description == "" {
			t.Fatalf("event %q missing title or description", spec.Name)
		}
		if !reflect.DeepEqual(spec.Delivery, []string{"poll", "push"}) {
			t.Fatalf("event %q delivery = %v", spec.Name, spec.Delivery)
		}
		if spec.InputSchema.Type != "object" || spec.PayloadSchema.Type != "object" {
			t.Fatalf("event %q schemas must be object", spec.Name)
		}
		if _, ok := spec.InputSchema.Properties["profile"]; !ok {
			t.Fatalf("event %q inputSchema missing profile", spec.Name)
		}
		if _, ok := spec.InputSchema.Properties["work_dir"]; !ok {
			t.Fatalf("event %q inputSchema missing work_dir", spec.Name)
		}
	}
}

func TestEventEnginePollValidationErrors(t *testing.T) {
	eng := newEventEngine(func(context.Context, []string, string, string, string) (string, string, int) {
		return "{}", "", 0
	}, time.Second, fixedNow)

	badCursorBadJSON := base64.RawURLEncoding.EncodeToString([]byte("{not-json"))
	badCursorWrongEvent := encodeCursor(eventCursor{Event: eventCommentCreated})
	badCursorWrongVersion := base64.RawURLEncoding.EncodeToString([]byte(`{"v":99,"event":"gerrit.change.updated"}`))

	tests := []struct {
		name string
		raw  string
		want string
	}{
		{name: "invalid params json", raw: `{bad`, want: "Invalid params:"},
		{name: "null params missing name", raw: `null`, want: "name is required"},
		{name: "empty params missing name", raw: ``, want: "name is required"},
		{name: "negative limit", raw: `{"name":"gerrit.change.updated","limit":-1}`, want: "limit must be non-negative"},
		{name: "unknown event", raw: `{"name":"gerrit.unknown"}`, want: "Unknown event type"},
		{name: "bad cursor base64", raw: `{"name":"gerrit.change.updated","cursor":"!!!"}`, want: "Invalid cursor:"},
		{name: "bad cursor json", raw: fmt.Sprintf(`{"name":"gerrit.change.updated","cursor":%q}`, badCursorBadJSON), want: "Invalid cursor:"},
		{name: "mismatched cursor event", raw: fmt.Sprintf(`{"name":"gerrit.change.updated","cursor":%q}`, badCursorWrongEvent), want: "mismatched event type"},
		{name: "mismatched cursor version", raw: fmt.Sprintf(`{"name":"gerrit.change.updated","cursor":%q}`, badCursorWrongVersion), want: "mismatched event type"},
		{name: "bad change arguments", raw: `{"name":"gerrit.change.updated","arguments":"bad"}`, want: "Invalid arguments:"},
		{name: "bad comment cursor", raw: `{"name":"gerrit.comment.created","cursor":"!!!"}`, want: "Invalid cursor:"},
		{name: "bad comment arguments", raw: `{"name":"gerrit.comment.created","arguments":"bad"}`, want: "Invalid arguments:"},
		{name: "bad incoming cursor", raw: `{"name":"gerrit.incoming.updated","cursor":"!!!"}`, want: "Invalid cursor:"},
		{name: "bad incoming arguments", raw: `{"name":"gerrit.incoming.updated","arguments":"bad"}`, want: "Invalid arguments:"},
		{name: "negative incoming arguments limit", raw: `{"name":"gerrit.incoming.updated","arguments":{"limit":-5}}`, want: "limit must be non-negative"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := eng.Poll(context.Background(), json.RawMessage(tc.raw))
			if err == nil || err.Code != codeInvalidParams {
				t.Fatalf("expected -32602, got %+v", err)
			}
			if !strings.Contains(err.Message, tc.want) {
				t.Fatalf("message %q does not contain %q", err.Message, tc.want)
			}
		})
	}
}

func TestPollChangeUpdatedLifecycleAndErrors(t *testing.T) {
	var calls []capturedCall
	var respStdout string
	var respStderr string
	var respCode int

	runner := func(_ context.Context, args []string, stdin, workDir, profile string) (string, string, int) {
		calls = append(calls, capturedCall{args: args, stdin: stdin, workDir: workDir, profile: profile})
		return respStdout, respStderr, respCode
	}
	eng := newEventEngine(runner, time.Second, fixedNow)

	// 1. CLI failure -> -32002
	respCode = 2
	respStderr = "change not found"
	_, rpcErr := eng.Poll(context.Background(), json.RawMessage(`{"name":"gerrit.change.updated","arguments":{"change_id":"123"}}`))
	if rpcErr == nil || rpcErr.Code != codeEventResourceError || rpcErr.Message != "change not found" {
		t.Fatalf("expected -32002 change not found, got %+v", rpcErr)
	}

	// 2. Malformed JSON -> -32002
	respCode = 0
	respStderr = ""
	respStdout = "{bad"
	_, rpcErr = eng.Poll(context.Background(), json.RawMessage(`{"name":"gerrit.change.updated"}`))
	if rpcErr == nil || rpcErr.Code != codeEventResourceError || !strings.Contains(rpcErr.Message, "invalid show JSON") {
		t.Fatalf("expected invalid show JSON error, got %+v", rpcErr)
	}

	// 3. Missing change object -> -32002
	respStdout = `{"status":"success"}`
	_, rpcErr = eng.Poll(context.Background(), json.RawMessage(`{"name":"gerrit.change.updated"}`))
	if rpcErr == nil || rpcErr.Code != codeEventResourceError || !strings.Contains(rpcErr.Message, "missing change object") {
		t.Fatalf("expected missing change object error, got %+v", rpcErr)
	}

	// 4. Initial poll without include_initial seeds baseline and emits 0 events (empty [] JSON).
	respStdout = `{
		"status": "success",
		"change": {
			"number": 12345,
			"id": "Iabc123",
			"subject": "Add feature",
			"status": "NEW",
			"updated": "2026-12-16 10:00:00.000000000",
			"patchset": 1,
			"unresolved_comment_count": 2,
			"submittable": false,
			"labels": {"Code-Review": {"recommended": {"name": "Alice"}}, "Verified": {"approved": {"name": "CI"}}}
		}
	}`
	res, rpcErr := eng.Poll(context.Background(), json.RawMessage(`{
		"name": "gerrit.change.updated",
		"arguments": {"change_id": "12345", "profile": "work", "work_dir": "/repo"}
	}`))
	if rpcErr != nil {
		t.Fatalf("unexpected error: %+v", rpcErr)
	}
	if len(res.Events) != 0 || res.Events == nil || res.Cursor == "" || res.Truncated {
		t.Fatalf("unexpected baseline poll result: %+v", res)
	}
	rawJSON, _ := json.Marshal(res)
	if !strings.Contains(string(rawJSON), `"events":[]`) {
		t.Fatalf("expected non-null empty events array, got %s", string(rawJSON))
	}
	lastCall := calls[len(calls)-1]
	if !reflect.DeepEqual(lastCall.args, []string{"show", "--meta-only", "--json", "--", "12345"}) ||
		lastCall.workDir != "/repo" || lastCall.profile != "work" {
		t.Fatalf("unexpected CLI call: %+v", lastCall)
	}

	// 5. Re-poll with equivalent labels in different key order -> unchanged -> 0 events & identical cursor.
	respStdout = `{
		"status": "success",
		"change": {
			"number": 12345,
			"change_id": "Iabc123",
			"subject": "Add feature",
			"status": "NEW",
			"updated": "2026-12-16 10:00:00.000000000",
			"current_patchset": 1,
			"unresolved_comment_count": 2,
			"submittable": false,
			"labels": {"Verified": {"approved": {"name": "CI"}}, "Code-Review": {"recommended": {"name": "Alice"}}}
		}
	}`
	unchangedRes, rpcErr := eng.Poll(context.Background(), json.RawMessage(fmt.Sprintf(`{
		"name": "gerrit.change.updated",
		"cursor": %q
	}`, res.Cursor)))
	if rpcErr != nil {
		t.Fatalf("unexpected error: %+v", rpcErr)
	}
	if len(unchangedRes.Events) != 0 || unchangedRes.Cursor != res.Cursor {
		t.Fatalf("expected unchanged cursor and 0 events, got %+v", unchangedRes)
	}

	// 6. Change updates (patchset, submittable, status) -> emits 1 event with previous_updated.
	respStdout = `{
		"status": "success",
		"change": {
			"number": 12345,
			"change_id": "Iabc123",
			"subject": "Add feature",
			"status": "MERGED",
			"updated": "2026-12-16 11:00:00.000000000",
			"current_patchset": 2,
			"unresolved_comment_count": 0,
			"submittable": true
		}
	}`
	updatedRes, rpcErr := eng.Poll(context.Background(), json.RawMessage(fmt.Sprintf(`{
		"name": "gerrit.change.updated",
		"cursor": %q
	}`, res.Cursor)))
	if rpcErr != nil {
		t.Fatalf("unexpected error: %+v", rpcErr)
	}
	if len(updatedRes.Events) != 1 {
		t.Fatalf("expected 1 event, got %d", len(updatedRes.Events))
	}
	ev := updatedRes.Events[0]
	if !strings.HasPrefix(ev.EventID, "evt_") || len(ev.EventID) != 20 {
		t.Fatalf("unexpected EventID %q", ev.EventID)
	}
	if ev.Timestamp != "2026-12-16T14:00:00Z" || ev.Cursor != updatedRes.Cursor {
		t.Fatalf("unexpected event metadata: %+v", ev)
	}
	if ev.Data["change_number"] != 12345 ||
		ev.Data["change_id"] != "Iabc123" ||
		ev.Data["status"] != "MERGED" ||
		ev.Data["current_patchset"] != 2 ||
		ev.Data["submittable"] != true ||
		ev.Data["previous_updated"] != "2026-12-16 10:00:00.000000000" {
		t.Fatalf("unexpected event data: %+v", ev.Data)
	}

	// 7. Initial poll with include_initial=true emits immediately with empty previous_updated.
	initRes, rpcErr := eng.Poll(context.Background(), json.RawMessage(`{
		"name": "gerrit.change.updated",
		"include_initial": true
	}`))
	if rpcErr != nil {
		t.Fatalf("unexpected error: %+v", rpcErr)
	}
	if len(initRes.Events) != 1 || initRes.Events[0].Data["previous_updated"] != "" {
		t.Fatalf("expected 1 initial event with empty previous_updated, got %+v", initRes)
	}
	if initRes.Events[0].EventID != ev.EventID {
		t.Fatalf("expected deterministic EventID %q == %q", initRes.Events[0].EventID, ev.EventID)
	}

	// 8. Minimal change payload (empty change_id/id and zero patchset) exercises zero-value fallbacks cleanly.
	respStdout = `{"change":{"number":1,"subject":"Minimal","status":"NEW","updated":"2026-12-16 12:00:00"}}`
	minRes, rpcErr := eng.Poll(context.Background(), json.RawMessage(`{
		"name": "gerrit.change.updated",
		"include_initial": true
	}`))
	if rpcErr != nil || len(minRes.Events) != 1 {
		t.Fatalf("unexpected minimal result: %+v, err=%+v", minRes, rpcErr)
	}
	if minRes.Events[0].Data["change_id"] != "" || minRes.Events[0].Data["current_patchset"] != 0 {
		t.Fatalf("unexpected minimal event data: %+v", minRes.Events[0].Data)
	}
}

func TestPollCommentCreatedLifecycleAndCap(t *testing.T) {
	var calls []capturedCall
	var respStdout string
	var respStderr string
	var respCode int

	runner := func(_ context.Context, args []string, stdin, workDir, profile string) (string, string, int) {
		calls = append(calls, capturedCall{args: args, stdin: stdin, workDir: workDir, profile: profile})
		return respStdout, respStderr, respCode
	}
	eng := newEventEngine(runner, time.Second, fixedNow)

	// 1. CLI error -> -32002
	respCode = 1
	respStderr = "auth failed"
	_, rpcErr := eng.Poll(context.Background(), json.RawMessage(`{"name":"gerrit.comment.created"}`))
	if rpcErr == nil || rpcErr.Code != codeEventResourceError || rpcErr.Message != "auth failed" {
		t.Fatalf("expected -32002 auth failed, got %+v", rpcErr)
	}

	// 2. Malformed JSON -> -32002
	respCode = 0
	respStderr = ""
	respStdout = "not-json"
	_, rpcErr = eng.Poll(context.Background(), json.RawMessage(`{"name":"gerrit.comment.created"}`))
	if rpcErr == nil || rpcErr.Code != codeEventResourceError || !strings.Contains(rpcErr.Message, "invalid comments JSON") {
		t.Fatalf("expected invalid comments JSON error, got %+v", rpcErr)
	}

	// 3. Initial baseline without include_initial seeds seen IDs and builds exact CLI args.
	respStdout = `{
		"change_id": "900",
		"comments": [
			{"id": "c1", "path": "a.go", "line": 10, "patch_set": 1, "author": {"name": "Alice"}, "message": "old", "updated": "2026-12-16 09:00:00", "unresolved": true},
			{"id": "c1", "path": "a.go", "line": 10, "patch_set": 1, "author": {"name": "Alice"}, "message": "dup", "updated": "2026-12-16 09:00:00"}
		]
	}`
	baseRes, rpcErr := eng.Poll(context.Background(), json.RawMessage(`{
		"name": "gerrit.comment.created",
		"arguments": {"change_id": "900", "unresolved": true, "robot": true, "profile": "p", "work_dir": "/w"}
	}`))
	if rpcErr != nil {
		t.Fatalf("unexpected error: %+v", rpcErr)
	}
	if len(baseRes.Events) != 0 || baseRes.Truncated || baseRes.Cursor == "" {
		t.Fatalf("unexpected baseline result: %+v", baseRes)
	}
	lastCall := calls[len(calls)-1]
	if !reflect.DeepEqual(lastCall.args, []string{"comments", "--unresolved", "--robot", "--no-context", "--json", "--", "900"}) ||
		lastCall.profile != "p" || lastCall.workDir != "/w" {
		t.Fatalf("unexpected args: %+v", lastCall)
	}

	// 4. Poll with no new comments returns same cursor and empty events.
	noNewRes, rpcErr := eng.Poll(context.Background(), json.RawMessage(fmt.Sprintf(`{
		"name": "gerrit.comment.created",
		"cursor": %q
	}`, baseRes.Cursor)))
	if rpcErr != nil {
		t.Fatalf("unexpected error: %+v", rpcErr)
	}
	if len(noNewRes.Events) != 0 || noNewRes.Cursor != baseRes.Cursor {
		t.Fatalf("expected 0 events and identical cursor, got %+v", noNewRes)
	}

	// 5. Three new comments with limit=2 -> returns first 2 in chronological order, truncated=true.
	respStdout = `{
		"comments": [
			{"id": "c1", "path": "a.go", "line": 10, "patch_set": 1, "author": {"name": "Alice"}, "message": "old", "updated": "2026-12-16 09:00:00"},
			{"id": "c3", "path": "b.go", "line": 20, "patch_set": 2, "author": "Bob", "message": "third", "updated": "2026-12-16 11:00:00", "unresolved": false, "in_reply_to": "c2"},
			{"id": "c2", "path": "b.go", "line": 15, "patch_set": 2, "author": {"email": "ci@example.com"}, "message": "second", "updated": "2026-12-16 10:00:00", "unresolved": true},
			{"path": "c.go", "line": 30, "patch_set": 2, "message": "no id comment", "updated": "2026-12-16 12:00:00"}
		]
	}`
	page1, rpcErr := eng.Poll(context.Background(), json.RawMessage(fmt.Sprintf(`{
		"name": "gerrit.comment.created",
		"arguments": {"change_id": "900"},
		"cursor": %q,
		"limit": 2
	}`, baseRes.Cursor)))
	if rpcErr != nil {
		t.Fatalf("unexpected error: %+v", rpcErr)
	}
	if !page1.Truncated || len(page1.Events) != 2 {
		t.Fatalf("expected truncated=true and 2 events, got %+v", page1)
	}
	if page1.Events[0].Data["comment_id"] != "c2" || page1.Events[0].Data["author"] != "ci@example.com" || page1.Events[0].Data["change_id"] != "900" {
		t.Fatalf("unexpected first comment event: %+v", page1.Events[0].Data)
	}
	if page1.Events[1].Data["comment_id"] != "c3" || page1.Events[1].Data["author"] != "Bob" || page1.Events[1].Data["in_reply_to"] != "c2" {
		t.Fatalf("unexpected second comment event: %+v", page1.Events[1].Data)
	}

	// Next poll with page1.Cursor gets the remaining comment (with generated fallback ID & empty author).
	page2, rpcErr := eng.Poll(context.Background(), json.RawMessage(fmt.Sprintf(`{
		"name": "gerrit.comment.created",
		"arguments": {"change_id": "900"},
		"cursor": %q,
		"limit": 2
	}`, page1.Cursor)))
	if rpcErr != nil {
		t.Fatalf("unexpected error: %+v", rpcErr)
	}
	if page2.Truncated || len(page2.Events) != 1 {
		t.Fatalf("expected 1 remaining untruncated event, got %+v", page2)
	}
	if page2.Events[0].Data["author"] != "" || !strings.HasPrefix(page2.Events[0].Data["comment_id"].(string), "evt_") {
		t.Fatalf("unexpected fallback comment event: %+v", page2.Events[0].Data)
	}

	// 6. include_initial=true with empty comments list returns empty events and valid cursor.
	respStdout = `{"change_id": "900", "comments": []}`
	emptyInit, rpcErr := eng.Poll(context.Background(), json.RawMessage(`{
		"name": "gerrit.comment.created",
		"include_initial": true
	}`))
	if rpcErr != nil || len(emptyInit.Events) != 0 || emptyInit.Cursor == "" {
		t.Fatalf("unexpected empty include_initial result: %+v, err=%+v", emptyInit, rpcErr)
	}

	// 7. Seen IDs cap at 500 IDs.
	var manyComments []map[string]any
	for i := 0; i < 520; i++ {
		manyComments = append(manyComments, map[string]any{
			"id":      fmt.Sprintf("id-%03d", i),
			"message": "m",
			"updated": fmt.Sprintf("2026-12-16 00:%02d:%02d", i/60, i%60),
		})
	}
	b, _ := json.Marshal(map[string]any{"change_id": "900", "comments": manyComments})
	respStdout = string(b)
	capRes, rpcErr := eng.Poll(context.Background(), json.RawMessage(`{"name":"gerrit.comment.created"}`))
	if rpcErr != nil {
		t.Fatalf("unexpected error: %+v", rpcErr)
	}
	cur, _, decErr := decodeCursor(capRes.Cursor, eventCommentCreated)
	if decErr != nil {
		t.Fatalf("decodeCursor failed: %+v", decErr)
	}
	if len(cur.SeenIDs) != maxSeenCommentIDs || cur.SeenIDs[0] != "id-020" || cur.SeenIDs[499] != "id-519" {
		t.Fatalf("expected last 500 IDs (id-020..id-519), got len=%d first=%s last=%s", len(cur.SeenIDs), cur.SeenIDs[0], cur.SeenIDs[len(cur.SeenIDs)-1])
	}
}

func TestPollIncomingUpdatedLifecycleAndErrors(t *testing.T) {
	var calls []capturedCall
	var respStdout string
	var respStderr string
	var respCode int

	runner := func(_ context.Context, args []string, stdin, workDir, profile string) (string, string, int) {
		calls = append(calls, capturedCall{args: args, stdin: stdin, workDir: workDir, profile: profile})
		return respStdout, respStderr, respCode
	}
	eng := newEventEngine(runner, time.Second, fixedNow)

	// 1. CLI error -> -32002
	respCode = 1
	respStderr = "network error"
	_, rpcErr := eng.Poll(context.Background(), json.RawMessage(`{"name":"gerrit.incoming.updated"}`))
	if rpcErr == nil || rpcErr.Code != codeEventResourceError || rpcErr.Message != "network error" {
		t.Fatalf("expected -32002 network error, got %+v", rpcErr)
	}

	// 2. Malformed JSON -> -32002
	respCode = 0
	respStderr = ""
	respStdout = "{"
	_, rpcErr = eng.Poll(context.Background(), json.RawMessage(`{"name":"gerrit.incoming.updated"}`))
	if rpcErr == nil || rpcErr.Code != codeEventResourceError || !strings.Contains(rpcErr.Message, "invalid incoming JSON") {
		t.Fatalf("expected invalid incoming JSON error, got %+v", rpcErr)
	}

	// 3. Initial baseline without query runs `incoming --json`.
	respStdout = `{
		"changes": [
			{"number": 10, "change_id": "I10", "project": "p1", "branch": "main", "subject": "One", "status": "NEW", "owner": "Alice", "updated": "2026-12-16 09:00:00"}
		]
	}`
	baseRes, rpcErr := eng.Poll(context.Background(), json.RawMessage(`{"name":"gerrit.incoming.updated"}`))
	if rpcErr != nil {
		t.Fatalf("unexpected error: %+v", rpcErr)
	}
	if len(baseRes.Events) != 0 || baseRes.Cursor == "" {
		t.Fatalf("unexpected baseline result: %+v", baseRes)
	}
	if !reflect.DeepEqual(calls[len(calls)-1].args, []string{"incoming", "--json"}) {
		t.Fatalf("expected incoming --json, got %v", calls[len(calls)-1].args)
	}

	// 4. Unchanged poll returns same cursor and 0 events.
	sameRes, rpcErr := eng.Poll(context.Background(), json.RawMessage(fmt.Sprintf(`{
		"name": "gerrit.incoming.updated",
		"cursor": %q
	}`, baseRes.Cursor)))
	if rpcErr != nil || len(sameRes.Events) != 0 || sameRes.Cursor != baseRes.Cursor {
		t.Fatalf("expected unchanged empty result, got %+v err=%+v", sameRes, rpcErr)
	}

	// 5. Query mode with limit runs `search --limit N --json -- <query>` and detects both updated and new changes with truncation.
	respStdout = `{
		"changes": [
			{"number": 10, "change_id": "I10", "project": "p1", "branch": "main", "subject": "One", "status": "NEW", "owner": {"name": "Alice"}, "updated": "2026-12-16 10:00:00"},
			{"number": 11, "id": "I11", "project": "p2", "branch": "dev", "subject": "Two", "status": "NEW", "owner": "Bob", "updated": "2026-12-16 11:00:00"}
		]
	}`
	updRes, rpcErr := eng.Poll(context.Background(), json.RawMessage(fmt.Sprintf(`{
		"name": "gerrit.incoming.updated",
		"arguments": {"query": "is:open", "limit": 10, "profile": "prof", "work_dir": "/dir"},
		"cursor": %q,
		"limit": 1
	}`, baseRes.Cursor)))
	if rpcErr != nil {
		t.Fatalf("unexpected error: %+v", rpcErr)
	}
	lastCall := calls[len(calls)-1]
	if !reflect.DeepEqual(lastCall.args, []string{"search", "--limit", "10", "--json", "--", "is:open"}) ||
		lastCall.profile != "prof" || lastCall.workDir != "/dir" {
		t.Fatalf("unexpected search call: %+v", lastCall)
	}
	if !updRes.Truncated || len(updRes.Events) != 1 {
		t.Fatalf("expected 1 truncated event, got %+v", updRes)
	}
	if updRes.Events[0].Data["number"] != 10 || updRes.Events[0].Data["owner"] != "Alice" {
		t.Fatalf("unexpected event data: %+v", updRes.Events[0].Data)
	}

	// Poll again with updRes.Cursor gets change 11.
	nextRes, rpcErr := eng.Poll(context.Background(), json.RawMessage(fmt.Sprintf(`{
		"name": "gerrit.incoming.updated",
		"arguments": {"query": "is:open"},
		"cursor": %q
	}`, updRes.Cursor)))
	if rpcErr != nil || nextRes.Truncated || len(nextRes.Events) != 1 {
		t.Fatalf("expected 1 remaining event, got %+v err=%+v", nextRes, rpcErr)
	}
	if nextRes.Events[0].Data["change_id"] != "I11" || nextRes.Events[0].Data["number"] != 11 {
		t.Fatalf("unexpected next event data: %+v", nextRes.Events[0].Data)
	}

	// 6. include_initial=true with empty changes returns empty events and valid cursor.
	respStdout = `{"changes": []}`
	emptyInit, rpcErr := eng.Poll(context.Background(), json.RawMessage(`{
		"name": "gerrit.incoming.updated",
		"include_initial": true
	}`))
	if rpcErr != nil || len(emptyInit.Events) != 0 || emptyInit.Cursor == "" {
		t.Fatalf("unexpected empty include_initial result: %+v err=%+v", emptyInit, rpcErr)
	}
}

func TestEventEngineStream(t *testing.T) {
	eng := newEventEngine(func(context.Context, []string, string, string, string) (string, string, int) {
		return "{}", "", 0
	}, 2*time.Millisecond, fixedNow)

	// 1. Param validation errors
	if _, err := eng.Stream(context.Background(), json.RawMessage(`{bad`), nil, nil); err == nil || err.Code != codeInvalidParams {
		t.Fatalf("expected -32602 for bad JSON, got %+v", err)
	}
	if _, err := eng.Stream(context.Background(), json.RawMessage(`{"name":"gerrit.change.updated","max_events":-1}`), nil, nil); err == nil || err.Code != codeInvalidParams {
		t.Fatalf("expected -32602 for negative max_events, got %+v", err)
	}
	if _, err := eng.Stream(context.Background(), json.RawMessage(`{"name":"gerrit.change.updated","max_polls":-1}`), nil, nil); err == nil || err.Code != codeInvalidParams {
		t.Fatalf("expected -32602 for negative max_polls, got %+v", err)
	}
	if _, err := eng.Stream(context.Background(), json.RawMessage(`{"name":"unknown"}`), nil, nil); err == nil || err.Code != codeInvalidParams {
		t.Fatalf("expected -32602 for unknown event in Poll, got %+v", err)
	}

	// 2. Multi-poll streaming capped by max_polls, with emit and progress callbacks.
	var pollCount atomic.Int32
	multiEng := newEventEngine(func(context.Context, []string, string, string, string) (string, string, int) {
		n := pollCount.Add(1)
		switch n {
		case 1:
			return `{"change_id":"50","comments":[{"id":"c1","message":"one","updated":"2026-12-16 10:00:00"}]}`, "", 0
		default:
			return `{"change_id":"50","comments":[{"id":"c1","message":"one","updated":"2026-12-16 10:00:00"},{"id":"c2","message":"two","updated":"2026-12-16 10:01:00"}]}`, "", 0
		}
	}, 2*time.Millisecond, fixedNow)

	var emitted []eventOccurrence
	var progressMsgs []string
	streamRes, rpcErr := multiEng.Stream(
		context.Background(),
		json.RawMessage(`{"name":"gerrit.comment.created","include_initial":true,"max_polls":2}`),
		func(ev eventOccurrence) error {
			emitted = append(emitted, ev)
			return nil
		},
		func(count int, msg string) {
			progressMsgs = append(progressMsgs, fmt.Sprintf("%d:%s", count, msg))
		},
	)
	if rpcErr != nil {
		t.Fatalf("unexpected stream error: %+v", rpcErr)
	}
	if streamRes.EventCount != 2 || streamRes.Truncated || streamRes.Cursor == "" || len(emitted) != 2 || len(progressMsgs) != 2 {
		t.Fatalf("unexpected stream result: res=%+v emitted=%d progress=%v", streamRes, len(emitted), progressMsgs)
	}

	// 3. max_events truncates when single poll yields more events than max_events.
	truncEng := newEventEngine(func(context.Context, []string, string, string, string) (string, string, int) {
		return `{"change_id":"50","comments":[
			{"id":"c1","message":"one","updated":"2026-12-16 10:00:00"},
			{"id":"c2","message":"two","updated":"2026-12-16 10:01:00"},
			{"id":"c3","message":"three","updated":"2026-12-16 10:02:00"}
		]}`, "", 0
	}, 2*time.Millisecond, fixedNow)

	truncRes, rpcErr := truncEng.Stream(
		context.Background(),
		json.RawMessage(`{"name":"gerrit.comment.created","include_initial":true,"max_events":2}`),
		nil,
		nil,
	)
	if rpcErr != nil {
		t.Fatalf("unexpected error: %+v", rpcErr)
	}
	if truncRes.EventCount != 2 || !truncRes.Truncated || truncRes.Cursor == "" {
		t.Fatalf("expected EventCount=2 Truncated=true, got %+v", truncRes)
	}

	// 4. emit returning error stops stream with -32002.
	_, rpcErr = truncEng.Stream(
		context.Background(),
		json.RawMessage(`{"name":"gerrit.comment.created","include_initial":true}`),
		func(eventOccurrence) error {
			return errors.New("sink closed")
		},
		nil,
	)
	if rpcErr == nil || rpcErr.Code != codeEventResourceError || rpcErr.Message != "sink closed" {
		t.Fatalf("expected -32002 sink closed, got %+v", rpcErr)
	}

	// 5. Context cancellation stops cleanly during poll wait.
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(5 * time.Millisecond)
		cancel()
	}()
	slowEng := newEventEngine(func(context.Context, []string, string, string, string) (string, string, int) {
		return `{"change_id":"50","comments":[]}`, "", 0
	}, 5*time.Second, fixedNow)
	cancelRes, rpcErr := slowEng.Stream(ctx, json.RawMessage(`{"name":"gerrit.comment.created"}`), nil, nil)
	if rpcErr != nil {
		t.Fatalf("expected clean cancellation, got %+v", rpcErr)
	}
	if cancelRes.EventCount != 0 || cancelRes.Cursor == "" {
		t.Fatalf("unexpected cancel result: %+v", cancelRes)
	}
}

func TestServerEventsRPCAndStreaming(t *testing.T) {
	t.Parallel()
	fixedNow := func() time.Time { return time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC) }

	var calls atomic.Int32
	srv := NewServer("1.5.0", func(ctx context.Context, args []string, stdin, workDir, profile string) (string, string, int) {
		if calls.Add(1) == 1 {
			return `{"change_id":"42","comments":[{"id":"c1","message":"first","updated":"2026-12-16 11:00:00"}]}`, "", 0
		}
		return `{"change_id":"42","comments":[{"id":"c1","message":"first","updated":"2026-12-16 11:00:00"},{"id":"c2","message":"second","updated":"2026-12-16 11:05:00"}]}`, "", 0
	}, WithPollInterval(5*time.Millisecond), WithNow(fixedNow))

	// 1. events/list, events/poll (ok + error), events/stream (ok + progress + error), and tools.json catalog.
	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"events/list"}`,
		`{"jsonrpc":"2.0","id":2,"method":"events/poll","params":{"name":"gerrit.comment.created","include_initial":true}}`,
		`{"jsonrpc":"2.0","id":3,"method":"events/poll","params":{"name":"unknown.event"}}`,
		`{"jsonrpc":"2.0","id":4,"method":"events/stream","params":{"name":"gerrit.comment.created","include_initial":true,"max_events":1,"_meta":{"progressToken":"ev-tok"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"events/stream","params":{"name":"unknown.event"}}`,
		`{"jsonrpc":"2.0","id":6,"method":"resources/read","params":{"uri":"gerrit://schema/tools.json"}}`,
	}, "\n") + "\n"

	var out strings.Builder
	if err := srv.Serve(context.Background(), strings.NewReader(input), &out); err != nil {
		t.Fatalf("Serve failed: %v", err)
	}

	var gotList, gotPollOK, gotPollErr, gotStreamOK, gotStreamErr, gotCatalog bool
	var gotEventNotif, gotProgressNotif bool
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		var msg map[string]any
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			t.Fatalf("invalid json line %q: %v", line, err)
		}
		if method, ok := msg["method"].(string); ok {
			if method == "notifications/events/event" {
				gotEventNotif = true
			}
			if method == "notifications/progress" {
				gotProgressNotif = true
			}
			continue
		}
		id, _ := msg["id"].(float64)
		switch int(id) {
		case 1:
			res := msg["result"].(map[string]any)
			if res["resultType"] == "complete" && len(res["eventTypes"].([]any)) == 3 {
				gotList = true
			}
		case 2:
			res := msg["result"].(map[string]any)
			if len(res["events"].([]any)) >= 1 {
				gotPollOK = true
			}
		case 3:
			if msg["error"] != nil {
				gotPollErr = true
			}
		case 4:
			res := msg["result"].(map[string]any)
			if res["eventCount"].(float64) == 1 {
				gotStreamOK = true
			}
		case 5:
			if msg["error"] != nil {
				gotStreamErr = true
			}
		case 6:
			res := msg["result"].(map[string]any)
			contents := res["contents"].([]any)
			text := contents[0].(map[string]any)["text"].(string)
			if strings.Contains(text, `"eventTypes"`) && strings.Contains(text, `"gerrit.comment.created"`) {
				gotCatalog = true
			}
		}
	}
	if !gotList || !gotPollOK || !gotPollErr || !gotStreamOK || !gotStreamErr || !gotCatalog || !gotEventNotif || !gotProgressNotif {
		t.Fatalf("missing expected outputs: list=%v pollOK=%v pollErr=%v streamOK=%v streamErr=%v catalog=%v eventNotif=%v progress=%v\nraw:\n%s",
			gotList, gotPollOK, gotPollErr, gotStreamOK, gotStreamErr, gotCatalog, gotEventNotif, gotProgressNotif, out.String())
	}

	// 2. Direct handleRequest coverage for events/list without Serve.
	resp := srv.handleRequest(context.Background(), rpcRequest{
		JSONRPC: "2.0",
		ID:      json.RawMessage("9"),
		Method:  "events/list",
	})
	if resp == nil || resp.Error != nil {
		t.Fatalf("unexpected direct events/list response: %+v", resp)
	}

	// 3. Oversized cursor rejected with -32602.
	hugeCursor := strings.Repeat("A", maxCursorBytes+1)
	if _, _, rpcErr := decodeCursor(hugeCursor, eventChangeUpdated); rpcErr == nil || rpcErr.Code != codeInvalidParams {
		t.Fatalf("expected -32602 for oversized cursor, got %+v", rpcErr)
	}

	// 4. Comment watermark skips old comments evicted from FIFO SeenIDs.
	oldCursor := encodeCursor(eventCursor{
		Event:   eventCommentCreated,
		Updated: "2026-12-16 12:00:00",
		SeenIDs: []string{"c_latest"},
	})
	eng := newEventEngine(func(context.Context, []string, string, string, string) (string, string, int) {
		return `{"change_id":"42","comments":[
			{"id":"c_evicted_old","message":"ancient","updated":"2026-12-16 10:00:00"},
			{"id":"c_latest","message":"seen","updated":"2026-12-16 12:00:00"},
			{"id":"c_new","message":"fresh","updated":"2026-12-16 12:05:00"}
		]}`, "", 0
	}, time.Millisecond, fixedNow)
	pollRes, rpcErr := eng.Poll(context.Background(), json.RawMessage(`{"name":"gerrit.comment.created","cursor":`+mustQuote(t, oldCursor)+`}`))
	if rpcErr != nil {
		t.Fatalf("unexpected poll error: %+v", rpcErr)
	}
	if len(pollRes.Events) != 1 || pollRes.Events[0].Data["comment_id"] != "c_new" {
		t.Fatalf("expected only c_new (skipping evicted old comment), got %+v", pollRes.Events)
	}

	// 5. Incoming watermarks prune stale changes on quiet poll.
	staleCursor := encodeCursor(eventCursor{
		Event: eventIncomingUpdated,
		Watermarks: map[string]string{
			"Ikeep:1":  "2026-12-16 10:00:00|NEW",
			"Istale:2": "2026-12-16 09:00:00|NEW",
		},
	})
	incEng := newEventEngine(func(context.Context, []string, string, string, string) (string, string, int) {
		return `{"changes":[{"number":1,"change_id":"Ikeep","status":"NEW","updated":"2026-12-16 10:00:00"}]}`, "", 0
	}, time.Millisecond, fixedNow)
	incRes, rpcErr := incEng.Poll(context.Background(), json.RawMessage(`{"name":"gerrit.incoming.updated","cursor":`+mustQuote(t, staleCursor)+`}`))
	if rpcErr != nil {
		t.Fatalf("unexpected incoming poll error: %+v", rpcErr)
	}
	dec, _, rpcErr := decodeCursor(incRes.Cursor, eventIncomingUpdated)
	if rpcErr != nil || len(dec.Watermarks) != 1 || dec.Watermarks["Ikeep:1"] == "" {
		t.Fatalf("expected pruned watermarks with only Ikeep:1, got %+v (err=%+v)", dec.Watermarks, rpcErr)
	}

	// 6. Write error during events/stream emit fails the active Serve session.
	srvFail := NewServer("1.5.0", func(context.Context, []string, string, string, string) (string, string, int) {
		return `{"change_id":"42","comments":[{"id":"c1","message":"boom","updated":"2026-12-16 11:00:00"}]}`, "", 0
	}, WithPollInterval(time.Millisecond), WithNow(fixedNow))
	streamReq := `{"jsonrpc":"2.0","id":1,"method":"events/stream","params":{"name":"gerrit.comment.created","include_initial":true,"max_events":1}}` + "\n"
	if err := srvFail.Serve(context.Background(), strings.NewReader(streamReq), errWriter{}); err == nil || err.Error() != "boom write" {
		t.Fatalf("expected boom write from stream emit failure, got %v", err)
	}

	// 7. Stream backs off on transient background errors and recovers (or stops at max_polls).
	var step atomic.Int32
	flakyEng := newEventEngine(func(context.Context, []string, string, string, string) (string, string, int) {
		switch step.Add(1) {
		case 1:
			return `{"change_id":"42","comments":[{"id":"c1","message":"first","updated":"2026-12-16 11:00:00"}]}`, "", 0
		case 2:
			return "", "429 Too Many Requests", 1
		default:
			return `{"change_id":"42","comments":[{"id":"c1","message":"first","updated":"2026-12-16 11:00:00"},{"id":"c2","message":"second","updated":"2026-12-16 11:05:00"}]}`, "", 0
		}
	}, time.Millisecond, fixedNow)
	var recovered []eventOccurrence
	recRes, rpcErr := flakyEng.Stream(
		context.Background(),
		json.RawMessage(`{"name":"gerrit.comment.created","max_polls":3}`),
		func(ev eventOccurrence) error { recovered = append(recovered, ev); return nil },
		nil,
	)
	if rpcErr != nil || recRes.EventCount != 1 || len(recovered) != 1 || recovered[0].Data["comment_id"] != "c2" {
		t.Fatalf("expected recovery after transient 429: res=%+v err=%+v events=%+v", recRes, rpcErr, recovered)
	}

	// Transient error on final poll (max_polls reached while failing).
	var step2 atomic.Int32
	flakyEndEng := newEventEngine(func(context.Context, []string, string, string, string) (string, string, int) {
		if step2.Add(1) == 1 {
			return `{"change_id":"42","comments":[]}`, "", 0
		}
		return "", "503 Service Unavailable", 1
	}, time.Millisecond, fixedNow)
	endRes, rpcErr := flakyEndEng.Stream(context.Background(), json.RawMessage(`{"name":"gerrit.comment.created","max_polls":2}`), nil, nil)
	if rpcErr != nil || endRes.EventCount != 0 || endRes.Cursor == "" {
		t.Fatalf("expected graceful exit when max_polls reached during transient failure: res=%+v err=%+v", endRes, rpcErr)
	}

	// 8. backoffInterval caps at maxPollBackoff without shrinking base > maxPollBackoff.
	if got := backoffInterval(time.Second, 0); got != time.Second {
		t.Fatalf("backoff(0) = %v, want 1s", got)
	}
	if got := backoffInterval(time.Second, 2); got != 4*time.Second {
		t.Fatalf("backoff(2) = %v, want 4s", got)
	}
	if got := backoffInterval(time.Minute, 10); got != maxPollBackoff {
		t.Fatalf("backoff(10) = %v, want %v", got, maxPollBackoff)
	}
	if got := backoffInterval(10*time.Minute, 1); got != 10*time.Minute {
		t.Fatalf("backoff(10m, 1) = %v, want 10m (must not speed up)", got)
	}

	// 9. Concurrent event stream limit (max 4) rejects 5th stream with -32602 and releases slot on exit.
	srvCap := NewServer("1.5.0", func(ctx context.Context, _ []string, _, _, _ string) (string, string, int) {
		return `{"change_id":"42","comments":[]}`, "", 0
	}, WithPollInterval(time.Hour))
	srvCap.mu.Lock()
	srvCap.activeStreams = maxConcurrentStreams
	srvCap.mu.Unlock()
	capResp := srvCap.handleEventsStream(context.Background(), json.RawMessage("99"), json.RawMessage(`{"name":"gerrit.comment.created"}`), nil)
	if capResp.Error == nil || capResp.Error.Code != codeInvalidParams || !strings.Contains(capResp.Error.Message, "limit reached") {
		t.Fatalf("expected stream limit -32602, got %+v", capResp)
	}
	srvCap.mu.Lock()
	srvCap.activeStreams = 0
	srvCap.mu.Unlock()
	okResp := srvCap.handleEventsStream(context.Background(), json.RawMessage("100"), json.RawMessage(`{"name":"gerrit.comment.created","max_polls":1}`), nil)
	if okResp.Error != nil {
		t.Fatalf("expected stream below limit to succeed, got %+v", okResp)
	}
	srvCap.mu.Lock()
	rem := srvCap.activeStreams
	srvCap.mu.Unlock()
	if rem != 0 {
		t.Fatalf("activeStreams = %d after exit, want 0", rem)
	}
}
