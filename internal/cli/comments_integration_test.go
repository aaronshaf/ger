package cli

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCommentsCrossPatchsetDefaultAndFilters(t *testing.T) {
	srv, _ := setupTestServer(t)

	// 1. Default queries GET /a/changes/{id}/comments across all patchsets and exposes patch_set in JSON.
	r := runCLI(t, "", "", "comments", "12345", "--json")
	r.wantCode(t, 0)

	var resp struct {
		Status       string `json:"status"`
		CommentCount int    `json:"comment_count"`
		Comments     []struct {
			ID         string `json:"id"`
			Path       string `json:"path"`
			PatchSet   int    `json:"patch_set"`
			InReplyTo  string `json:"in_reply_to"`
			Unresolved *bool  `json:"unresolved"`
		} `json:"comments"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &resp); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, r.stdout)
	}
	if resp.CommentCount != 6 {
		t.Fatalf("comment_count = %d, want 6 across PS1/PS2/PS3", resp.CommentCount)
	}
	seenPS := map[int]bool{}
	seenRawPaths := map[string]bool{}
	for _, c := range resp.Comments {
		seenPS[c.PatchSet] = true
		seenRawPaths[c.Path] = true
	}
	if !seenPS[1] || !seenPS[2] || !seenPS[3] {
		t.Errorf("expected patchsets 1, 2, and 3; got %v", seenPS)
	}
	if !seenRawPaths["/COMMIT_MSG"] || !seenRawPaths["/PATCHSET_LEVEL"] {
		t.Errorf("expected raw Gerrit paths /COMMIT_MSG and /PATCHSET_LEVEL, got %v", seenRawPaths)
	}

	// Verify /a/changes/12345/comments (not /revisions/current/comments) was queried.
	queriedAll := false
	for _, req := range srv.GetRequests() {
		if req.Path == "/a/changes/12345/comments" {
			queriedAll = true
		}
	}
	if !queriedAll {
		t.Errorf("expected GET /a/changes/12345/comments to be called")
	}

	// 2. Pretty & XML also expose patch_set.
	rPretty := runCLI(t, "", "", "comments", "12345")
	rPretty.wantCode(t, 0)
	rPretty.wantOut(t, "PS1", "PS2", "PS3", "/COMMIT_MSG", "/PATCHSET_LEVEL")

	rXML := runCLI(t, "", "", "comments", "12345", "--xml")
	rXML.wantCode(t, 0)
	rXML.wantOut(t, "<patch_set>1</patch_set>", "<patch_set>2</patch_set>", "<patch_set>3</patch_set>", "<![CDATA[/COMMIT_MSG]]>", "<![CDATA[/PATCHSET_LEVEL]]>")

	// 3. --patchset 2 filters only PS2 comments.
	rPS2 := runCLI(t, "", "", "comments", "12345", "--patchset", "2", "--json")
	rPS2.wantCode(t, 0)
	if err := json.Unmarshal([]byte(rPS2.stdout), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.CommentCount != 3 {
		t.Fatalf("--patchset 2 count = %d, want 3", resp.CommentCount)
	}
	for _, c := range resp.Comments {
		if c.PatchSet != 2 {
			t.Errorf("got comment on PS%d, want PS2", c.PatchSet)
		}
	}

	// 4. --current filters only current patchset (PS3 in fixture).
	rCur := runCLI(t, "", "", "comments", "12345", "--current", "--json")
	rCur.wantCode(t, 0)
	if err := json.Unmarshal([]byte(rCur.stdout), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.CommentCount != 1 || resp.Comments[0].ID != "c_threadB_reply" {
		t.Fatalf("--current expected only PS3 comment c_threadB_reply, got %+v", resp.Comments)
	}

	// 5. --patchset and --current are mutually exclusive.
	rConflict := runCLI(t, "", "", "comments", "12345", "--patchset", "1", "--current")
	rConflict.wantCode(t, 64)
}

func TestCommentsUnresolvedThreadAwareAcrossPatchsets(t *testing.T) {
	setupTestServer(t)

	// Fixture has:
	// - c_commit_ps1 (PS1, unresolved: true) -> UNRESOLVED
	// - c_ps_level_ps2 (PS2, unresolved: true) -> UNRESOLVED
	// - Thread A: c_threadA_root (PS1, unresolved: true) -> c_threadA_reply (PS2, unresolved: false) -> RESOLVED (excluded!)
	// - Thread B: c_threadB_root (PS2, unresolved: true) -> c_threadB_reply (PS3, unresolved: true) -> UNRESOLVED (both included!)
	r := runCLI(t, "", "", "comments", "12345", "--unresolved", "--json")
	r.wantCode(t, 0)

	var resp struct {
		CommentCount int `json:"comment_count"`
		Comments     []struct {
			ID string `json:"id"`
		} `json:"comments"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &resp); err != nil {
		t.Fatal(err)
	}
	ids := map[string]bool{}
	for _, c := range resp.Comments {
		ids[c.ID] = true
	}
	if resp.CommentCount != 4 {
		t.Fatalf("expected 4 comments across unresolved threads, got %d (%v)", resp.CommentCount, ids)
	}
	for _, want := range []string{"c_commit_ps1", "c_ps_level_ps2", "c_threadB_root", "c_threadB_reply"} {
		if !ids[want] {
			t.Errorf("missing expected unresolved thread comment %s", want)
		}
	}
	if ids["c_threadA_root"] || ids["c_threadA_reply"] {
		t.Errorf("resolved cross-patchset thread A leaked into --unresolved: %v", ids)
	}
}

func TestSmartReplyToWithoutFileOrLine(t *testing.T) {
	srv, _ := setupTestServer(t)

	// 1. Reply to /COMMIT_MSG comment on PS1 without --file or --line.
	r1 := runCLI(t, "", "", "comment", "12345", "--reply-to", "c_commit_ps1", "-m", "Reworded", "--json")
	r1.wantCode(t, 0)
	r1.wantOut(t, `"/COMMIT_MSG"`, `"patch_set": 1`, `"unresolved": false`, `"in_reply_to": "c_commit_ps1"`)

	// 2. Reply to /PATCHSET_LEVEL comment on PS2 keeping thread unresolved.
	r2 := runCLI(t, "", "", "comment", "12345", "--reply-to", "c_ps_level_ps2", "--unresolved", "-m", "Can we revisit?")
	r2.wantCode(t, 0)
	r2.wantOut(t, "/PATCHSET_LEVEL", "PS2", "thread unresolved")

	// 3. Reply to range/PARENT comment on PS2 -> inherits line, range, side, posts to /revisions/2/review.
	r3 := runCLI(t, "", "", "comment", "12345", "--reply-to", "c_threadB_root", "-m", "Restored fallback")
	r3.wantCode(t, 0)

	posted := srv.GetPostedReviews()
	if len(posted) != 3 {
		t.Fatalf("expected 3 posted reviews, got %d", len(posted))
	}

	// Verify POST 1 -> revision "1", path "/COMMIT_MSG", line 3, unresolved=false
	p1 := posted[0]
	if p1.Revision != "1" {
		t.Errorf("p1 revision = %q, want 1", p1.Revision)
	}
	c1 := p1.Body.Comments["/COMMIT_MSG"]
	if len(c1) != 1 || c1[0].Line != 3 || c1[0].InReplyTo != "c_commit_ps1" || c1[0].Unresolved == nil || *c1[0].Unresolved != false {
		t.Errorf("unexpected p1 comment: %+v", c1)
	}

	// Verify POST 2 -> revision "2", path "/PATCHSET_LEVEL", unresolved=true
	p2 := posted[1]
	if p2.Revision != "2" {
		t.Errorf("p2 revision = %q, want 2", p2.Revision)
	}
	c2 := p2.Body.Comments["/PATCHSET_LEVEL"]
	if len(c2) != 1 || c2[0].InReplyTo != "c_ps_level_ps2" || c2[0].Unresolved == nil || !*c2[0].Unresolved {
		t.Errorf("unexpected p2 comment: %+v", c2)
	}

	// Verify POST 3 -> revision "2", path "src/cache.go", side "PARENT", range inherited, unresolved=false
	p3 := posted[2]
	if p3.Revision != "2" {
		t.Errorf("p3 revision = %q, want 2", p3.Revision)
	}
	c3 := p3.Body.Comments["src/cache.go"]
	if len(c3) != 1 || c3[0].Side != "PARENT" || c3[0].Range == nil || c3[0].Range.StartLine != 24 || c3[0].Line != 25 {
		t.Errorf("unexpected p3 inherited coordinates: %+v", c3)
	}
	if c3[0].Unresolved == nil || *c3[0].Unresolved != false {
		t.Errorf("p3 should default unresolved=false")
	}

	// 4. Unknown --reply-to ID fails with exit 5 (not found) and does not POST.
	r4 := runCLI(t, "", "", "comment", "12345", "--reply-to", "does_not_exist", "-m", "hi")
	r4.wantCode(t, 5)
	if len(srv.GetPostedReviews()) != 3 {
		t.Errorf("failed reply-to should not have posted a review")
	}
}

func TestBatchInReplyToPreflightAndGrouping(t *testing.T) {
	srv, _ := setupTestServer(t)

	// 1. Pre-flight check rejects invalid ID BEFORE posting anything.
	badBatch := `[
		{"in_reply_to": "c_commit_ps1", "message": "Done"},
		{"in_reply_to": "missing_comment_id", "message": "Oops"}
	]`
	rBad := runCLI(t, "", badBatch, "comment", "12345", "--batch")
	rBad.wantCode(t, 5)
	rBad.wantErr(t, "missing_comment_id")
	if len(srv.GetPostedReviews()) != 0 {
		t.Fatalf("pre-flight failure must send ZERO POSTs, got %d", len(srv.GetPostedReviews()))
	}

	// 2. Valid mixed batch: replies targeting PS1, PS2, PS3 + new inline comment on current (PS3) -> coalesced into 3 POSTs (1, 2, 3)!
	goodBatch := `[
		{"in_reply_to": "c_commit_ps1", "message": "Fixed commit msg"},
		{"in_reply_to": "c_ps_level_ps2", "message": "Addressed retries"},
		{"in_reply_to": "c_threadB_root", "message": "Kept unresolved", "unresolved": true},
		{"in_reply_to": "c_threadB_reply", "message": "Benchmarks attached"},
		{"file": "src/cache.go", "line": 12, "message": "New note", "unresolved": true}
	]`
	rGood := runCLI(t, "", goodBatch, "comment", "12345", "--batch", "-m", "Batch summary", "--json")
	rGood.wantCode(t, 0)
	rGood.wantOut(t, `"/COMMIT_MSG"`, `"/PATCHSET_LEVEL"`, `"in_reply_to": "c_commit_ps1"`)

	posted := srv.GetPostedReviews()
	if len(posted) != 3 {
		t.Fatalf("expected 3 grouped revision POSTs (1, 2, 3 coalesced with current), got %d", len(posted))
	}
	revs := []string{posted[0].Revision, posted[1].Revision, posted[2].Revision}
	if strings.Join(revs, ",") != "1,2,3" {
		t.Fatalf("unexpected revision POST sequence: %v", revs)
	}
	// PS3 batch should coalesce c_threadB_reply + new inline comment AND attach -m summary.
	ps3 := posted[2]
	if len(ps3.Body.Comments["src/cache.go"]) != 2 || ps3.Body.Message != "Batch summary" {
		t.Errorf("expected PS3 batch to coalesce reply + fresh comment + summary, got %+v", ps3.Body)
	}
	// PS2 batch should contain BOTH /PATCHSET_LEVEL and src/cache.go replies in a single POST!
	ps2 := posted[1].Body.Comments
	if len(ps2["/PATCHSET_LEVEL"]) != 1 || len(ps2["src/cache.go"]) != 1 {
		t.Errorf("expected PS2 batch to group both PS2 replies into one POST, got %+v", ps2)
	}
	if ps2["/PATCHSET_LEVEL"][0].Unresolved == nil || *ps2["/PATCHSET_LEVEL"][0].Unresolved != false {
		t.Errorf("expected default unresolved=false for /PATCHSET_LEVEL reply")
	}
	if ps2["src/cache.go"][0].Unresolved == nil || !*ps2["src/cache.go"][0].Unresolved {
		t.Errorf("expected explicit unresolved=true override for src/cache.go reply")
	}
	if ps2["src/cache.go"][0].Side != "PARENT" || ps2["src/cache.go"][0].Range == nil {
		t.Errorf("expected inherited side & range in batch reply, got %+v", ps2["src/cache.go"][0])
	}

	// 3. Negative --line rejected with exit 64.
	runCLI(t, "", "", "comment", "12345", "--file", "src/cache.go", "--line", "-5", "-m", "bad").wantCode(t, 64)
}
