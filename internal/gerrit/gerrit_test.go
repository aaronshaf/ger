package gerrit

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestChangeIdentifierParsing(t *testing.T) {
	validID := "I0123456789abcdef0123456789abcdef01234567"

	cases := []struct {
		in   string
		want string
	}{
		{"12345", "12345"},
		{"  12345  ", "12345"},
		{validID, validID},
		{"https://gerrit.example.com/c/my-proj/+/12345", "12345"},
		{"https://gerrit.example.com/c/org/sub/proj/+/12345/3", "12345"},
		{"https://gerrit.example.com/#/c/my-proj/+/12345/", "12345"},
		{"https://gerrit.example.com/c/+/12345", "12345"},
	}
	for _, tc := range cases {
		got, err := NormalizeChangeIdentifier(tc.in)
		if err != nil {
			t.Errorf("NormalizeChangeIdentifier(%q) err = %v", tc.in, err)
		}
		if got != tc.want {
			t.Errorf("NormalizeChangeIdentifier(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	for _, bad := range []string{"", "0", "-5", "not-a-change", "I123"} {
		if _, err := NormalizeChangeIdentifier(bad); err == nil {
			t.Errorf("NormalizeChangeIdentifier(%q) = nil, want error", bad)
		}
	}
}

func TestParseChangeInput(t *testing.T) {
	validID := "I0123456789abcdef0123456789abcdef01234567"
	cases := []struct {
		in     string
		wantID string
		wantPS int
	}{
		{"12345", "12345", 0},
		{"12345/3", "12345", 3},
		{"12345:4", "12345", 4},
		{"https://gerrit.example.com/c/proj/+/12345/2", "12345", 2},
		{"https://gerrit.example.com/c/proj/+/12345", "12345", 0},
		// Triplet containing slash in project must NOT be split.
		{"org/repo~main~" + validID, "org/repo~main~" + validID, 0},
		// Invalid non-numeric patchset suffix must NOT be silently truncated.
		{"12345/abc", "12345/abc", 0},
	}
	for _, tc := range cases {
		p := ParseChangeInput(tc.in)
		if p.ChangeID != tc.wantID || p.PatchSet != tc.wantPS {
			t.Errorf("ParseChangeInput(%q) = %+v, want {%q, %d}", tc.in, p, tc.wantID, tc.wantPS)
		}
	}
}

func TestBuildCommentThreadsCrossPatchsetResolution(t *testing.T) {
	tr := true
	fa := false
	comments := []CommentInfo{
		// Thread 1: opened PS1 unresolved=true, resolved PS3 unresolved=false -> RESOLVED
		{ID: "t1_a", Path: "a.go", PatchSet: 1, Line: 10, Updated: "2026-01-01 10:00:00", Unresolved: &tr, Message: "fix"},
		{ID: "t1_b", Path: "a.go", PatchSet: 3, Line: 10, InReplyTo: "t1_a", Updated: "2026-01-02 10:00:00", Unresolved: &fa, Message: "done"},
		// Thread 2: opened PS1 unresolved=false, reopened PS2 unresolved=true -> UNRESOLVED
		{ID: "t2_a", Path: "b.go", PatchSet: 1, Line: 5, Updated: "2026-01-01 10:00:00", Unresolved: &fa, Message: "nit"},
		{ID: "t2_b", Path: "b.go", PatchSet: 2, Line: 5, InReplyTo: "t2_a", Updated: "2026-01-02 10:00:00", Unresolved: &tr, Message: "actually please fix"},
		// Thread 3: standalone PS1 unresolved=true -> UNRESOLVED
		{ID: "t3_a", Path: "/COMMIT_MSG", PatchSet: 1, Line: 2, Updated: "2026-01-01 09:00:00", Unresolved: &tr, Message: "typo"},
		// Thread 4: 3-hop chain resolved then reopened then resolved -> RESOLVED
		{ID: "t4_a", Path: "c.go", PatchSet: 1, Line: 1, Updated: "2026-01-01 08:00:00", Unresolved: &tr, Message: "one"},
		{ID: "t4_b", Path: "c.go", PatchSet: 2, Line: 1, InReplyTo: "t4_a", Updated: "2026-01-02 08:00:00", Unresolved: &fa, Message: "two"},
		{ID: "t4_c", Path: "c.go", PatchSet: 2, Line: 1, InReplyTo: "t4_b", Updated: "2026-01-03 08:00:00", Unresolved: &tr, Message: "three"},
		{ID: "t4_d", Path: "c.go", PatchSet: 3, Line: 1, InReplyTo: "t4_c", Updated: "2026-01-04 08:00:00", Unresolved: &fa, Message: "four"},
	}

	unresolved := FilterUnresolvedThreads(comments)
	gotIDs := map[string]bool{}
	for _, c := range unresolved {
		gotIDs[c.ID] = true
	}

	for _, want := range []string{"t2_a", "t2_b", "t3_a"} {
		if !gotIDs[want] {
			t.Errorf("expected %s in unresolved output, got %v", want, gotIDs)
		}
	}
	for _, unwanted := range []string{"t1_a", "t1_b", "t4_a", "t4_b", "t4_c", "t4_d"} {
		if gotIDs[unwanted] {
			t.Errorf("did not expect resolved comment %s in unresolved output", unwanted)
		}
	}
}

func TestResolveReplyPreservesRawPathsAndCoordinates(t *testing.T) {
	sc, ec := 2, 14
	byPath := map[string][]CommentInfo{
		"/COMMIT_MSG": {
			{ID: "cm1", PatchSet: 2, Line: 4, Message: "reword"},
		},
		"/PATCHSET_LEVEL": {
			{ID: "psl1", PatchSet: 3, Message: "general note"},
		},
		"src/app.go": {
			{
				ID:       "r1",
				PatchSet: 1,
				Line:     20,
				Side:     "PARENT",
				Range:    &CommentRange{StartLine: 18, EndLine: 20, StartCharacter: &sc, EndCharacter: &ec},
				Message:  "check range",
			},
		},
	}
	idx := IndexCommentsByID(byPath)

	// 1. /COMMIT_MSG preserved, targets PS2, unresolved defaults to false.
	r1, err := ResolveReply(idx, "cm1", "Updated", "", 0, nil, "", nil)
	if err != nil {
		t.Fatalf("ResolveReply cm1: %v", err)
	}
	if r1.Path != "/COMMIT_MSG" || r1.Revision != "2" || r1.Input.Line != 4 {
		t.Errorf("unexpected cm1 reply: %+v", r1)
	}
	if r1.Input.Unresolved == nil || *r1.Input.Unresolved != false {
		t.Errorf("expected default unresolved=false, got %v", r1.Input.Unresolved)
	}

	// 2. /PATCHSET_LEVEL preserved, targets PS3, explicit unresolved=true.
	tr := true
	r2, err := ResolveReply(idx, "psl1", "Follow-up", "", 0, nil, "", &tr)
	if err != nil {
		t.Fatalf("ResolveReply psl1: %v", err)
	}
	if r2.Path != "/PATCHSET_LEVEL" || r2.Revision != "3" || r2.Input.Line != 0 {
		t.Errorf("unexpected psl1 reply: %+v", r2)
	}
	if r2.Input.Unresolved == nil || !*r2.Input.Unresolved {
		t.Errorf("expected explicit unresolved=true")
	}

	// 3. Range and Side inherited from parent on PS1.
	r3, err := ResolveReply(idx, "r1", "Fixed", "", 0, nil, "", nil)
	if err != nil {
		t.Fatalf("ResolveReply r1: %v", err)
	}
	if r3.Revision != "1" || r3.Input.Side != "PARENT" || r3.Input.Range == nil || r3.Input.Range.StartLine != 18 || *r3.Input.Range.StartCharacter != 2 {
		t.Errorf("expected inherited range/side/PS1, got %+v", r3)
	}

	// 4. Unknown ID fails.
	if _, err := ResolveReply(idx, "nonexistent", "hi", "", 0, nil, "", nil); err == nil {
		t.Error("expected error for missing comment ID")
	}
}

func TestResolveBatchEntriesPreflightAndGrouping(t *testing.T) {
	byPath := map[string][]CommentInfo{
		"/COMMIT_MSG": {{ID: "id_ps1", PatchSet: 1, Line: 2, Message: "m1"}},
		"a.go":        {{ID: "id_ps2", PatchSet: 2, Line: 15, Side: "REVISION", Message: "m2"}},
	}
	idx := IndexCommentsByID(byPath)

	// Pre-flight failure if ANY reply ID is missing (must not partially succeed).
	_, err := ResolveBatchEntries([]BatchEntry{
		{InReplyTo: "id_ps1", Message: "ok"},
		{InReplyTo: "bad_id_1", Message: "nope"},
		{InReplyTo: "bad_id_2", Message: "nope2"},
	}, idx, "", 0)
	if err == nil || !strings.Contains(err.Error(), "bad_id_1") || !strings.Contains(err.Error(), "bad_id_2") {
		t.Fatalf("expected preflight error listing both bad IDs, got: %v", err)
	}

	// Negative line or patch_set rejected pre-flight.
	if _, err := ResolveBatchEntries([]BatchEntry{{File: "a.go", Line: -3, Message: "bad"}}, idx, "", 0); err == nil {
		t.Error("expected negative line error")
	}
	if _, err := ResolveBatchEntries([]BatchEntry{{File: "a.go", Line: 1, PatchSet: -1, Message: "bad"}}, idx, "", 0); err == nil {
		t.Error("expected negative patch_set error")
	}

	// Grouping by target patch_set: when currentPatchSet=2, fresh comment coalesces with PS2 reply!
	tr := true
	batches, err := ResolveBatchEntries([]BatchEntry{
		{File: "new.go", Line: 5, Message: "fresh comment", Unresolved: &tr},
		{InReplyTo: "id_ps2", Message: "done on ps2"},
		{InReplyTo: "id_ps1", Message: "done on ps1"},
	}, idx, "Summary", 2)
	if err != nil {
		t.Fatalf("ResolveBatchEntries failed: %v", err)
	}
	if len(batches) != 2 {
		t.Fatalf("expected 2 revision batches (1 and coalesced 2), got %d", len(batches))
	}
	if batches[0].Revision != "1" || batches[1].Revision != "2" {
		t.Errorf("unexpected revision order: %s, %s", batches[0].Revision, batches[1].Revision)
	}
	if batches[0].Review.Comments["/COMMIT_MSG"][0].Unresolved == nil || *batches[0].Review.Comments["/COMMIT_MSG"][0].Unresolved != false {
		t.Errorf("expected reply default unresolved=false")
	}
	if len(batches[1].Review.Comments["a.go"]) != 1 || len(batches[1].Review.Comments["new.go"]) != 1 {
		t.Errorf("expected PS2 batch to coalesce reply and fresh comment: %+v", batches[1].Review.Comments)
	}
	if batches[1].Review.Message != "Summary" {
		t.Errorf("expected top-level message attached to current batch, got %q", batches[1].Review.Message)
	}
}

func TestExtractDiffContextAndConvertUnified(t *testing.T) {
	diff := &FileDiffContent{
		Content: []DiffContentSection{
			{AB: []string{"line1", "line2"}},
			{A: []string{"old3"}, B: []string{"new3", "new4"}},
			{AB: []string{"line5", "line6"}},
		},
	}
	ctx := ExtractDiffContext(diff, 4, "REVISION", 1)
	if ctx == nil || ctx.Line != "new4" || len(ctx.Before) != 1 || ctx.Before[0] != "new3" || len(ctx.After) != 1 || ctx.After[0] != "line5" {
		t.Fatalf("unexpected REVISION diff context: %+v", ctx)
	}
	parentCtx := ExtractDiffContext(diff, 3, "PARENT", 1)
	if parentCtx == nil || parentCtx.Line != "old3" || len(parentCtx.Before) != 1 || parentCtx.Before[0] != "line2" || len(parentCtx.After) != 1 || parentCtx.After[0] != "line5" {
		t.Fatalf("unexpected PARENT diff context: %+v", parentCtx)
	}
	unified := ConvertToUnifiedDiff(diff, "foo.go")
	if !strings.Contains(unified, "-old3") || !strings.Contains(unified, "+new4") {
		t.Errorf("unexpected unified diff:\n%s", unified)
	}
}

func TestGuardRedirectSecurity(t *testing.T) {
	mkReq := func(raw string) *http.Request {
		r, err := http.NewRequest(http.MethodGet, raw, nil)
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Authorization", "Basic secret")
		return r
	}

	// HTTPS -> HTTP downgrade refused.
	if err := guardRedirect(mkReq("http://gerrit.example.com/a"), []*http.Request{mkReq("https://gerrit.example.com/a")}); err == nil {
		t.Error("expected https->http downgrade to be refused")
	}

	// Subdomain redirect strips Authorization.
	subReq := mkReq("https://sub.gerrit.example.com/a")
	if err := guardRedirect(subReq, []*http.Request{mkReq("https://gerrit.example.com/a")}); err != nil {
		t.Fatalf("subdomain redirect err: %v", err)
	}
	if subReq.Header.Get("Authorization") != "" {
		t.Error("expected Authorization stripped on subdomain redirect")
	}

	// Different port strips Authorization.
	portReq := mkReq("https://gerrit.example.com:8443/a")
	if err := guardRedirect(portReq, []*http.Request{mkReq("https://gerrit.example.com/a")}); err != nil {
		t.Fatalf("port redirect err: %v", err)
	}
	if portReq.Header.Get("Authorization") != "" {
		t.Error("expected Authorization stripped on port change")
	}

	// Equivalent default port (443 vs implicit) keeps Authorization.
	sameReq := mkReq("https://GERRIT.EXAMPLE.COM:443/b")
	if err := guardRedirect(sameReq, []*http.Request{mkReq("https://gerrit.example.com/a")}); err != nil {
		t.Fatalf("same origin err: %v", err)
	}
	if sameReq.Header.Get("Authorization") == "" {
		t.Error("expected Authorization preserved for same host and effective port 443")
	}
}

func TestClientRetriesGETNotPOST(t *testing.T) {
	var getCalls, postCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			if getCalls.Add(1) < 2 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			_, _ = w.Write([]byte(")]}'\n{\"_account_id\":1,\"name\":\"Alice\"}"))
			return
		}
		postCalls.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	c := NewClientWith(srv.URL, "Basic dGVzdDp0ZXN0", nil)
	c.retryBase = time.Millisecond
	c.sleep = func(context.Context, time.Duration) error { return nil }

	acct, err := c.TestConnection(context.Background())
	if err != nil {
		t.Fatalf("GET should have retried and succeeded: %v", err)
	}
	if acct.Name != "Alice" || getCalls.Load() != 2 {
		t.Errorf("unexpected GET retry behavior: acct=%+v calls=%d", acct, getCalls.Load())
	}

	if err := c.PostReview(context.Background(), "12345", ReviewInput{Message: "hi"}); err == nil {
		t.Fatal("expected POST 503 to fail")
	}
	if postCalls.Load() != 1 {
		t.Errorf("POST should NOT retry, got %d calls", postCalls.Load())
	}
}

func TestConvertToUnifiedDiffHunksAndSkip(t *testing.T) {
	diff := &FileDiffContent{
		Content: []DiffContentSection{
			{AB: []string{"l1", "l2", "l3", "l4", "l5"}},
			{A: []string{"old6"}, B: []string{"new6a", "new6b"}},
			{AB: []string{"l7", "l8", "l9", "l10", "l11", "l12", "l13", "l14"}},
			{Skip: 20},
			{AB: []string{"l35", "l36", "l37"}},
			{A: []string{"old38"}},
			{AB: []string{"l39"}},
		},
	}
	out := ConvertToUnifiedDiff(diff, "pkg/foo.go")
	for _, want := range []string{
		"diff --git a/pkg/foo.go b/pkg/foo.go",
		"--- a/pkg/foo.go",
		"+++ b/pkg/foo.go",
		"@@ -3,7 +3,8 @@",
		"-old6",
		"+new6a",
		"+new6b",
		"@@ -35,5 +36,4 @@",
		"-old38",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("expected %q in unified diff:\n%s", want, out)
		}
	}

	// Binary diff
	bin := ConvertToUnifiedDiff(&FileDiffContent{Binary: true}, "img.png")
	if !strings.Contains(bin, "Binary files") {
		t.Errorf("expected binary notice, got:\n%s", bin)
	}

	// Binary diff with existing header should not duplicate binary notice
	binWithHdr := ConvertToUnifiedDiff(&FileDiffContent{
		Binary:     true,
		DiffHeader: []string{"diff --git a/img.png b/img.png", "Binary files a/img.png and b/img.png differ"},
	}, "img.png")
	if strings.Count(binWithHdr, "Binary files") != 1 {
		t.Errorf("expected single Binary files line, got:\n%s", binWithHdr)
	}

	// Consecutive AB sections must coalesce instead of emitting empty hunks
	consec := ConvertToUnifiedDiff(&FileDiffContent{
		Content: []DiffContentSection{
			{AB: []string{"a1", "a2", "a3", "a4"}},
			{AB: []string{"a5", "a6", "a7", "a8", "a9", "a10", "a11", "a12"}},
			{A: []string{"old13"}, B: []string{"new13"}},
			{AB: []string{"a14"}},
		},
	}, "consec.go")
	if strings.Count(consec, "@@ ") != 1 {
		t.Errorf("consecutive AB sections emitted unexpected extra hunks:\n%s", consec)
	}
	if !strings.Contains(consec, "@@ -10,5 +10,5 @@") {
		t.Errorf("expected single hunk starting at line 10, got:\n%s", consec)
	}

	// ADDED and DELETED files emit 0,0 on the empty side
	added := ConvertToUnifiedDiff(&FileDiffContent{
		ChangeType: "ADDED",
		Content:    []DiffContentSection{{B: []string{"line1", "line2"}}},
	}, "new.go")
	if !strings.Contains(added, "@@ -0,0 +1,2 @@") {
		t.Errorf("expected @@ -0,0 +1,2 @@ for ADDED file, got:\n%s", added)
	}
	deleted := ConvertToUnifiedDiff(&FileDiffContent{
		ChangeType: "DELETED",
		Content:    []DiffContentSection{{A: []string{"line1", "line2", "line3"}}},
	}, "old.go")
	if !strings.Contains(deleted, "@@ -1,3 +0,0 @@") {
		t.Errorf("expected @@ -1,3 +0,0 @@ for DELETED file, got:\n%s", deleted)
	}

	// Context-only diff with Skip preserves line offsets across hunks
	ctxOnly := ConvertToUnifiedDiff(&FileDiffContent{
		Content: []DiffContentSection{
			{AB: []string{"top1", "top2"}},
			{Skip: 10},
			{AB: []string{"mid13", "mid14"}},
		},
	}, "ctx.go")
	if !strings.Contains(ctxOnly, "@@ -1,2 +1,2 @@") || !strings.Contains(ctxOnly, "@@ -13,2 +13,2 @@") {
		t.Errorf("expected accurate Skip hunk headers in context-only diff:\n%s", ctxOnly)
	}
}

func TestClientNewEndpointsAndFallbacks(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/a/changes/12345/detail" && strings.Contains(r.URL.RawQuery, "SUBMIT_REQUIREMENTS"):
			http.Error(w, "unknown option SUBMIT_REQUIREMENTS", http.StatusBadRequest)
		case r.URL.Path == "/a/changes/12345/detail":
			_, _ = w.Write([]byte(")]}'\n{\"_number\":12345,\"subject\":\"fallback detail\"}"))
		case r.URL.Path == "/a/changes/12345/submitted_together" && strings.Contains(r.URL.RawQuery, "NON_VISIBLE_CHANGES"):
			http.Error(w, "bad option", http.StatusBadRequest)
		case r.URL.Path == "/a/changes/12345/submitted_together":
			_, _ = w.Write([]byte(")]}'\n[{\"_number\":12345,\"subject\":\"demo\"}]"))
		case r.URL.Path == "/a/changes/12345/hashtags" && r.Method == http.MethodPost:
			_, _ = w.Write([]byte(")]}'\n[\"z-tag\",\"a-tag\"]"))
		case r.URL.Path == "/a/changes/12345/attention" && r.Method == http.MethodGet:
			_, _ = w.Write([]byte(")]}'\n[{\"account\":{\"_account_id\":1001,\"name\":\"Alice\"},\"reason\":\"review\"}]"))
		case r.URL.Path == "/a/changes/12345/robotcomments":
			_, _ = w.Write([]byte(")]}'\n{\"a.go\":[{\"id\":\"r1\",\"robot_id\":\"linter\",\"message\":\"fix\"}]}"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := NewClientWith(srv.URL, "Basic dGVzdDp0ZXN0", nil)
	ctx := context.Background()

	ch, err := c.GetChangeDetail(ctx, "12345")
	if err != nil || ch.Subject != "fallback detail" {
		t.Fatalf("GetChangeDetail fallback failed: ch=%+v err=%v", ch, err)
	}
	st, err := c.GetSubmittedTogether(ctx, "12345")
	if err != nil || len(st.Changes) != 1 || st.Changes[0].Number != 12345 {
		t.Fatalf("GetSubmittedTogether fallback failed: st=%+v err=%v", st, err)
	}
	tags, err := c.SetHashtags(ctx, "12345", HashtagsInput{Add: []string{"z-tag", "a-tag"}})
	if err != nil || len(tags) != 2 || tags[0] != "a-tag" {
		t.Fatalf("SetHashtags failed: tags=%v err=%v", tags, err)
	}
	att, err := c.GetAttentionSet(ctx, "12345")
	if err != nil || att["1001"].Account.Name != "Alice" {
		t.Fatalf("GetAttentionSet failed: att=%+v err=%v", att, err)
	}
	rc, err := c.GetRobotComments(ctx, "12345")
	if err != nil || len(rc["a.go"]) != 1 || rc["a.go"][0].RobotID != "linter" {
		t.Fatalf("GetRobotComments failed: rc=%+v err=%v", rc, err)
	}
}

func TestLabelInfoScoreUsesActualVoteRange(t *testing.T) {
	verified := &LabelInfo{
		Approved: &AccountInfo{Name: "CI"},
		All:      []ApprovalInfo{{Value: 1}},
	}
	if sc, ok := verified.Score(); !ok || sc != 1 {
		t.Fatalf("Verified approved with All=[+1] should score +1, got %d (%v)", sc, ok)
	}

	rejected := &LabelInfo{
		Rejected: &AccountInfo{Name: "CI"},
		All:      []ApprovalInfo{{Value: -1}},
	}
	if sc, ok := rejected.Score(); !ok || sc != -1 {
		t.Fatalf("Verified rejected with All=[-1] should score -1, got %d (%v)", sc, ok)
	}

	// Fallback when All is absent
	minimalCR := &LabelInfo{Approved: &AccountInfo{Name: "Bob"}}
	if sc, ok := minimalCR.Score(); !ok || sc != 2 {
		t.Fatalf("minimal approved label fallback should score +2, got %d (%v)", sc, ok)
	}
}
