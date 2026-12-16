package gerrit

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aaronshaf/ger/internal/apperr"
)

func hasErrKind(err error, kind apperr.Kind) bool {
	ae, ok := apperr.As(err)
	return ok && ae.Kind == kind
}

func TestCov100NoRedirectForNonGET(t *testing.T) {
	otherHit := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/other" {
			otherHit = true
			w.WriteHeader(http.StatusOK)
			return
		}
		w.Header().Set("Location", "/other")
		w.WriteHeader(http.StatusFound)
	}))
	t.Cleanup(srv.Close)

	c := NewClientWith(srv.URL, "Basic x", nil)
	_, err := c.DoRawAPI(context.Background(), http.MethodPost, "/changes/1/submit", "", []byte("{}"), true)
	if err == nil {
		t.Fatal("expected 302 error, got nil")
	}
	if otherHit {
		t.Fatal("non-GET client followed redirect to /other")
	}
	ae, ok := apperr.As(err)
	if !ok || ae.StatusCode != http.StatusFound {
		t.Fatalf("err = %v, want StatusCode 302", err)
	}
}

type cov100RoundTripFunc func(*http.Request) (*http.Response, error)

func (f cov100RoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type cancelOnReadBody struct {
	cancel context.CancelFunc
}

func (b *cancelOnReadBody) Read([]byte) (int, error) {
	b.cancel()
	return 0, errors.New("aborted during body read")
}

func (b *cancelOnReadBody) Close() error { return nil }

func TestCov100InvalidHTTPMethodAndReadCtxCancel(t *testing.T) {
	c := NewClientWith("http://127.0.0.1:1", "Basic x", nil)
	_, err := c.DoRawAPI(context.Background(), "BAD\nMETHOD", "/config/server/version", "", nil, true)
	if err == nil || !hasErrKind(err, apperr.KindInternal) || !strings.Contains(err.Error(), "Failed to build request") {
		t.Fatalf("err = %v, want KindInternal Failed to build request", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sc := NewClientWith("http://example.invalid", "Basic x", cov100RoundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       &cancelOnReadBody{cancel: cancel},
			Header:     make(http.Header),
			Request:    r,
		}, nil
	}))
	_, err = sc.DoRawAPI(ctx, http.MethodGet, "/stall", "", nil, true)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func TestCov100DoRawAPIAndDoJSON(t *testing.T) {
	var seen []struct {
		method string
		path   string
		query  string
		auth   string
		ct     string
		body   string
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		seen = append(seen, struct {
			method string
			path   string
			query  string
			auth   string
			ct     string
			body   string
		}{
			method: r.Method,
			path:   r.URL.Path,
			query:  r.URL.RawQuery,
			auth:   r.Header.Get("Authorization"),
			ct:     r.Header.Get("Content-Type"),
			body:   string(b),
		})
		writeGerritJSON(w, map[string]string{"status": "ok", "method": r.Method})
	}))
	t.Cleanup(srv.Close)

	c := NewClientWith(srv.URL, "Basic secret", nil)
	ctx := context.Background()

	// Empty method defaults to GET, no leading slash, ?query and #frag, authenticated=true adds /a/.
	raw, err := c.DoRawAPI(ctx, "", "config/server/version?a=1#frag", "", nil, true)
	if err != nil {
		t.Fatalf("DoRawAPI GET: %v", err)
	}
	if !strings.Contains(string(raw), `"status":"ok"`) {
		t.Fatalf("unexpected raw body: %q", raw)
	}

	// authenticated=false omits Authorization, body!=nil with empty contentType defaults to application/json.
	_, err = c.DoRawAPI(ctx, "post", "/a/projects/demo", "", []byte(`{"x":1}`), false)
	if err != nil {
		t.Fatalf("DoRawAPI POST: %v", err)
	}

	// Traversal segment rejected even before query/fragment.
	if _, err := c.DoRawAPI(ctx, "GET", "changes/../secret?x=1", "", nil, true); err == nil || !hasErrKind(err, apperr.KindUsage) {
		t.Fatalf("expected KindUsage for .. traversal, got %v", err)
	}

	// DoJSON normalizes lowercase method, adds leading slash and /a/ prefix, and decodes JSON.
	var out map[string]string
	if err := c.DoJSON(ctx, "get", "projects/demo", nil, &out); err != nil {
		t.Fatalf("DoJSON: %v", err)
	}
	if out["status"] != "ok" || out["method"] != http.MethodGet {
		t.Fatalf("DoJSON out = %+v", out)
	}

	if len(seen) != 3 {
		t.Fatalf("seen %d requests, want 3", len(seen))
	}
	if seen[0].method != http.MethodGet || seen[0].path != "/a/config/server/version" || seen[0].query != "a=1" || seen[0].auth != "Basic secret" {
		t.Fatalf("req 0 = %+v", seen[0])
	}
	if seen[1].method != http.MethodPost || seen[1].path != "/a/projects/demo" || seen[1].auth != "" || seen[1].ct != "application/json" || seen[1].body != `{"x":1}` {
		t.Fatalf("req 1 = %+v", seen[1])
	}
	if seen[2].method != http.MethodGet || seen[2].path != "/a/projects/demo" || seen[2].auth != "Basic secret" {
		t.Fatalf("req 2 = %+v", seen[2])
	}
}

func TestCov100ClientChangeAndCommentEdgeCases(t *testing.T) {
	var paths []string
	var rebaseBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		switch r.URL.Path {
		case "/a/changes/123/revisions/current/rebase":
			b, _ := io.ReadAll(r.Body)
			rebaseBody = string(b)
			writeGerritJSON(w, ChangeInfo{Number: 123})
		case "/a/changes/123/revisions/current/files":
			writeGerritJSON(w, map[string]FileInfo{"a.go": {Status: "M"}})
		case "/a/changes/123/revisions/current/files/a.go/diff":
			writeGerritJSON(w, FileDiffContent{ChangeType: "MODIFIED"})
		case "/a/changes/123/comments", "/a/changes/123/revisions/current/ported_comments":
			_, _ = w.Write([]byte(")]}'\nnull"))
		case "/a/changes/123/revisions/current/drafts/d1":
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	c := NewClientWith(srv.URL, "Basic x", nil)
	ctx := context.Background()

	ch, err := c.RebaseChange(ctx, "123", RebaseOptions{AllowConflicts: true})
	if err != nil || ch.Number != 123 {
		t.Fatalf("RebaseChange: %v %+v", err, ch)
	}
	if !strings.Contains(rebaseBody, `"allow_conflicts":true`) {
		t.Fatalf("rebase body = %q, want allow_conflicts:true", rebaseBody)
	}

	files, err := c.GetFilesWithBase(ctx, "123", "", "")
	if err != nil || files["a.go"].Status != "M" {
		t.Fatalf("GetFilesWithBase: %v %+v", err, files)
	}

	diff, err := c.GetFileDiff(ctx, "123", "a.go", "", "")
	if err != nil || diff.ChangeType != "MODIFIED" {
		t.Fatalf("GetFileDiff: %v %+v", err, diff)
	}

	allComments, err := c.GetAllComments(ctx, "123")
	if err != nil || allComments == nil || len(allComments) != 0 {
		t.Fatalf("GetAllComments null = %#v, err = %v", allComments, err)
	}

	ported, err := c.GetPortedComments(ctx, "123", "")
	if err != nil || ported == nil || len(ported) != 0 {
		t.Fatalf("GetPortedComments null = %#v, err = %v", ported, err)
	}

	if err := c.DeleteDraft(ctx, "123", "", "d1"); err != nil {
		t.Fatalf("DeleteDraft: %v", err)
	}

	wantPaths := []string{
		"POST /a/changes/123/revisions/current/rebase",
		"GET /a/changes/123/revisions/current/files",
		"GET /a/changes/123/revisions/current/files/a.go/diff",
		"GET /a/changes/123/comments",
		"GET /a/changes/123/revisions/current/ported_comments",
		"DELETE /a/changes/123/revisions/current/drafts/d1",
	}
	if len(paths) != len(wantPaths) {
		t.Fatalf("paths = %v, want %v", paths, wantPaths)
	}
	for i := range wantPaths {
		if paths[i] != wantPaths[i] {
			t.Fatalf("path[%d] = %q, want %q", i, paths[i], wantPaths[i])
		}
	}
}

func TestCov100AttentionAndSubmittedTogetherInvalidShapes(t *testing.T) {
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(")]}'\n" + body))
	}))
	t.Cleanup(srv.Close)

	c := NewClientWith(srv.URL, "Basic x", nil)
	ctx := context.Background()

	body = `[123]`
	if _, err := c.GetAttentionSet(ctx, "123"); err == nil || !hasErrKind(err, apperr.KindNetwork) {
		t.Fatalf("GetAttentionSet array element mismatch: err = %v, want KindNetwork", err)
	}

	body = `{"u":123}`
	if _, err := c.GetAttentionSet(ctx, "123"); err == nil || !hasErrKind(err, apperr.KindNetwork) {
		t.Fatalf("GetAttentionSet object value mismatch: err = %v, want KindNetwork", err)
	}

	body = `[123]`
	if _, err := c.GetSubmittedTogether(ctx, "123"); err == nil || !hasErrKind(err, apperr.KindNetwork) {
		t.Fatalf("GetSubmittedTogether array element mismatch: err = %v, want KindNetwork", err)
	}
}

func TestCov100ListGroupsEmptyNameFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeGerritJSON(w, map[string]GroupInfo{
			"":      {ID: "id-0"},
			"alpha": {ID: "id-1"},
			"beta":  {ID: "id-2"},
			"gamma": {ID: "id-3"},
		})
	}))
	t.Cleanup(srv.Close)

	c := NewClientWith(srv.URL, "Basic x", nil)
	// Run several times so random map iteration places "" at non-zero and zero indices.
	for i := 0; i < 10; i++ {
		groups, err := c.ListGroups(context.Background(), ListGroupsOptions{})
		if err != nil {
			t.Fatalf("ListGroups: %v", err)
		}
		if len(groups) != 4 || groups[0].Name != "alpha" || groups[3].ID != "id-0" {
			t.Fatalf("sorted groups = %+v, want alpha..gamma then id-0", groups)
		}
	}
}

func TestCov100ConvertToUnifiedDiffBridgedAndSplitHunks(t *testing.T) {
	bridged := ConvertToUnifiedDiff(&FileDiffContent{
		Content: []DiffContentSection{
			{AB: []string{"h1"}},
			{A: []string{"old1"}, B: []string{"new1"}},
			{AB: []string{"b1", "b2", "b3"}},
			{A: []string{"old2"}, B: []string{"new2"}},
			{AB: []string{"t1"}},
		},
	}, "f.go")
	if got := strings.Count(bridged, "@@ "); got != 1 {
		t.Fatalf("expected 1 bridged hunk, got %d:\n%s", got, bridged)
	}
	if !strings.Contains(bridged, " b1\n b2\n b3\n-old2\n+new2") {
		t.Fatalf("bridged diff missing middle context:\n%s", bridged)
	}

	split := ConvertToUnifiedDiff(&FileDiffContent{
		Content: []DiffContentSection{
			{A: []string{"old1"}, B: []string{"new1"}},
			{AB: []string{"c1", "c2", "c3", "c4", "c5", "c6", "c7", "c8"}},
			{A: []string{"old2"}, B: []string{"new2"}},
		},
	}, "f.go")
	if got := strings.Count(split, "@@ "); got != 2 {
		t.Fatalf("expected 2 split hunks, got %d:\n%s", got, split)
	}
	if !strings.Contains(split, "@@ -1,4 +1,4 @@\n-old1\n+new1\n c1\n c2\n c3") {
		t.Fatalf("split diff missing first hunk:\n%s", split)
	}
	if !strings.Contains(split, "@@ -7,4 +7,4 @@\n c6\n c7\n c8\n-old2\n+new2") {
		t.Fatalf("split diff missing second hunk:\n%s", split)
	}
}

func TestCov100ProjectsNullSlices(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(")]}'\nnull"))
	}))
	t.Cleanup(srv.Close)

	c := NewClientWith(srv.URL, "Basic x", nil)
	ctx := context.Background()

	if branches, err := c.ListBranches(ctx, "demo", 0, 0, "", ""); err != nil || branches == nil || len(branches) != 0 {
		t.Fatalf("ListBranches = %#v, err = %v", branches, err)
	}
	if reflog, err := c.GetBranchReflog(ctx, "demo", "main"); err != nil || reflog == nil || len(reflog) != 0 {
		t.Fatalf("GetBranchReflog = %#v, err = %v", reflog, err)
	}
	if tags, err := c.ListTags(ctx, "demo", 0, 0, "", ""); err != nil || tags == nil || len(tags) != 0 {
		t.Fatalf("ListTags = %#v, err = %v", tags, err)
	}
	if dashes, err := c.ListDashboards(ctx, "demo"); err != nil || dashes == nil || len(dashes) != 0 {
		t.Fatalf("ListDashboards = %#v, err = %v", dashes, err)
	}
	if labels, err := c.ListProjectLabels(ctx, "demo", false); err != nil || labels == nil || len(labels) != 0 {
		t.Fatalf("ListProjectLabels = %#v, err = %v", labels, err)
	}
	if srs, err := c.ListProjectSubmitRequirements(ctx, "demo", false); err != nil || srs == nil || len(srs) != 0 {
		t.Fatalf("ListProjectSubmitRequirements = %#v, err = %v", srs, err)
	}
}

func TestCov100CommentsCoverage(t *testing.T) {
	if threads := BuildCommentThreads(nil); threads != nil {
		t.Fatalf("BuildCommentThreads(nil) = %#v, want nil", threads)
	}

	threads := BuildCommentThreads([]CommentInfo{
		{ID: "c2", Path: "a.go", PatchSet: 3, Updated: "2026-01-01 00:00:00", Message: "ps3"},
		{ID: "c1", Path: "a.go", PatchSet: 1, Updated: "2026-01-01 00:00:00", Message: "ps1"},
	})
	if len(threads) != 2 || threads[0].Root.ID != "c1" || threads[1].Root.ID != "c2" {
		t.Fatalf("PatchSet tie-break order = %+v", threads)
	}

	sc, ec := 1, 5
	overrideRange := &CommentRange{StartLine: 2, StartCharacter: &sc, EndLine: 4, EndCharacter: &ec}
	index := map[string]CommentInfo{
		"p1": {ID: "p1", Path: "a.go", Line: 10, PatchSet: 2},
	}
	reply, err := ResolveReply(index, "p1", "done", "", 0, overrideRange, "", nil)
	if err != nil {
		t.Fatalf("ResolveReply: %v", err)
	}
	overrideRange.StartLine = 99
	if reply.Input.Range == nil || reply.Input.Range.StartLine != 2 || reply.Input.Range.EndLine != 4 {
		t.Fatalf("ResolveReply range = %+v, want cloned original", reply.Input.Range)
	}

	batchRange := &CommentRange{StartLine: 5, EndLine: 6}
	batches, err := ResolveBatchEntries([]BatchEntry{
		{InReplyTo: "p1", Message: "reply on ps2"},
		{File: "a.go", Range: batchRange, Message: "current comment"},
	}, index, "", 0)
	if err != nil {
		t.Fatalf("ResolveBatchEntries: %v", err)
	}
	batchRange.StartLine = 88
	if len(batches) != 2 || batches[0].Revision != "2" || batches[1].Revision != "current" {
		t.Fatalf("batches order = %+v, want [2, current]", batches)
	}
	gotRange := batches[1].Review.Comments["a.go"][0].Range
	if gotRange == nil || gotRange.StartLine != 5 || gotRange.EndLine != 6 {
		t.Fatalf("batch range = %+v, want cloned original", gotRange)
	}
}

func TestCov100AdminAccountsAndEditMessageEdgeCases(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/a/config/server/summary":
			_, _ = w.Write([]byte(")]}'\nnull"))
		case "/a/config/server/check.consistency":
			_, _ = w.Write([]byte(")]}'\n{bad-json"))
		case "/a/accounts/self/sshkeys":
			_, _ = w.Write([]byte(")]}'\n   "))
		case "/a/changes/123/edit:message":
			_, _ = w.Write([]byte("not-base64!!!"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	c := NewClientWith(srv.URL, "Basic x", nil)
	ctx := context.Background()

	summary, err := c.GetServerSummary(ctx, false, false)
	if err != nil || summary == nil || len(summary) != 0 {
		t.Fatalf("GetServerSummary null = %#v, err = %v", summary, err)
	}

	if _, err := c.CheckServerConsistency(ctx, ConsistencyCheckInput{CheckAccounts: true}); err == nil || !hasErrKind(err, apperr.KindNetwork) {
		t.Fatalf("CheckServerConsistency invalid JSON: err = %v, want KindNetwork", err)
	}

	key, err := c.AddSSHKey(ctx, "self", "ssh-ed25519 AAAA test")
	if err != nil || key == nil {
		t.Fatalf("AddSSHKey empty body = %+v, err = %v", key, err)
	}

	if _, err := c.GetChangeEditMessage(ctx, "123"); err == nil || !hasErrKind(err, apperr.KindNetwork) || !strings.Contains(err.Error(), "Failed to decode change edit message") {
		t.Fatalf("GetChangeEditMessage invalid base64: err = %v", err)
	}
}
