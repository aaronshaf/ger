package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"syscall"
	"testing"

	"github.com/spf13/cobra"

	"github.com/aaronshaf/ger/internal/fakegerrit"
	"github.com/aaronshaf/ger/internal/gerrit"
)

func draftsBuild(env *Env) *cobra.Command { return newDraftsCmd(env) }
func catBuild(env *Env) *cobra.Command    { return newCatCmd(env) }
func commentsBuild(env *Env) *cobra.Command {
	return newCommentsCmd(env)
}
func reviewBuild(env *Env) *cobra.Command { return newReviewCmd(env) }

func hasRequest(srv *fakegerrit.Server, method, path string) bool {
	for _, r := range srv.GetRequests() {
		if r.Method == method && r.Path == path {
			return true
		}
	}
	return false
}

func hasRequestContaining(srv *fakegerrit.Server, method, sub string) bool {
	for _, r := range srv.GetRequests() {
		if r.Method == method && strings.Contains(r.Path+"?"+r.Query, sub) {
			return true
		}
	}
	return false
}

func countDraftLookups(srv *fakegerrit.Server, method, sub string) int {
	n := 0
	for _, r := range srv.GetRequests() {
		if r.Method == method && strings.Contains(r.Path, sub) {
			n++
		}
	}
	return n
}

func lastReview(t *testing.T, srv *fakegerrit.Server) gerrit.ReviewInput {
	t.Helper()
	posted := srv.GetPostedReviews()
	if len(posted) == 0 {
		t.Fatal("no review was posted")
	}
	return posted[len(posted)-1].Body
}

func TestDraftsListFormats(t *testing.T) {
	srv, _ := setupTestServer(t)
	srv.Drafts["12345"] = map[string][]gerrit.CommentInfo{
		"main.go":     {{ID: "draft_2_1", PatchSet: 2, Line: 5, Message: "rename this helper"}},
		"/COMMIT_MSG": {{ID: "draft_1_1", PatchSet: 1, Message: "subject is too long"}},
	}

	t.Run("pretty", func(t *testing.T) {
		r := runSingleCmd(t, draftsBuild, "", "", "12345")
		r.wantCode(t, 0)
		r.wantOut(t, "rename this helper", "subject is too long", "id:draft_2_1")
	})

	t.Run("json", func(t *testing.T) {
		r := runSingleCmd(t, draftsBuild, "", "", "12345", "--json")
		r.wantCode(t, 0)
		var got struct {
			Status     string           `json:"status"`
			ChangeID   string           `json:"change_id"`
			DraftCount int              `json:"draft_count"`
			Drafts     []map[string]any `json:"drafts"`
		}
		if err := json.Unmarshal([]byte(r.stdout), &got); err != nil {
			t.Fatalf("invalid JSON: %v\n%s", err, r.stdout)
		}
		if got.Status != "success" || got.ChangeID != "12345" || got.DraftCount != 2 || len(got.Drafts) != 2 {
			t.Fatalf("unexpected payload: %+v", got)
		}
	})

	t.Run("xml", func(t *testing.T) {
		r := runSingleCmd(t, draftsBuild, "", "", "12345", "--xml")
		r.wantCode(t, 0)
		r.wantOut(t, "<drafts_result>", "<status>success</status>", "<draft_count>2</draft_count>", "<drafts>", "rename this helper")
	})
}

func TestDraftsListEmpty(t *testing.T) {
	srv, _ := setupTestServer(t)
	srv.Drafts["12345"] = map[string][]gerrit.CommentInfo{}

	t.Run("json empty list is an array", func(t *testing.T) {
		r := runSingleCmd(t, draftsBuild, "", "", "12345", "--json")
		r.wantCode(t, 0)
		r.wantOut(t, `"draft_count": 0`, `"drafts": []`)
	})

	t.Run("pretty empty", func(t *testing.T) {
		r := runSingleCmd(t, draftsBuild, "", "", "12345")
		r.wantCode(t, 0)
		r.wantOut(t, "No draft comments found on this change")
	})
}

func TestDraftsAddInlineAndReply(t *testing.T) {
	srv, _ := setupTestServer(t)
	srv.Comments["12345"] = map[string][]gerrit.CommentInfo{
		"main.go":     {{ID: "parent_ps2", PatchSet: 2, Line: 10, Side: "REVISION", Message: "why not a const?", Unresolved: gerrit.BoolPtr(true)}},
		"/COMMIT_MSG": {{ID: "parent_commit", PatchSet: 1, Message: "subject line"}},
	}

	type draftOut struct {
		Draft struct {
			ID         string `json:"id"`
			Path       string `json:"path"`
			PatchSet   int    `json:"patch_set"`
			Line       int    `json:"line"`
			Side       string `json:"side"`
			InReplyTo  string `json:"in_reply_to"`
			Unresolved *bool  `json:"unresolved"`
			Message    string `json:"message"`
		} `json:"draft"`
	}
	decode := func(t *testing.T, stdout string) draftOut {
		t.Helper()
		var got draftOut
		if err := json.Unmarshal([]byte(stdout), &got); err != nil {
			t.Fatalf("invalid JSON: %v\n%s", err, stdout)
		}
		return got
	}

	t.Run("inline draft", func(t *testing.T) {
		r := runSingleCmd(t, draftsBuild, "", "", "add", "12345", "--file", "main.go", "--line", "7", "--side", "REVISION", "-m", "Consider renaming", "--json")
		r.wantCode(t, 0)
		got := decode(t, r.stdout)
		if got.Draft.Path != "main.go" || got.Draft.Line != 7 || got.Draft.Message != "Consider renaming" || got.Draft.Side != "REVISION" {
			t.Fatalf("unexpected draft: %+v", got.Draft)
		}
		if !strings.HasPrefix(got.Draft.ID, "draft_") {
			t.Fatalf("draft ID = %q, want draft_ prefix", got.Draft.ID)
		}
		list := runSingleCmd(t, draftsBuild, "", "", "12345", "--json")
		list.wantCode(t, 0)
		list.wantOut(t, "Consider renaming")
	})

	t.Run("inline draft pretty and xml", func(t *testing.T) {
		r := runSingleCmd(t, draftsBuild, "", "", "add", "12345", "--file", "main.go", "-m", "Pretty path")
		r.wantCode(t, 0)
		r.wantOut(t, "Draft created on change 12345", "Path: main.go", "Message: Pretty path")

		x := runSingleCmd(t, draftsBuild, "", "", "add", "12345", "--file", "main.go", "-m", "XML path", "--xml")
		x.wantCode(t, 0)
		x.wantOut(t, "<draft_result>", "<path><![CDATA[main.go]]></path>", "XML path")
	})

	t.Run("reply inherits parent location and patchset", func(t *testing.T) {
		r := runSingleCmd(t, draftsBuild, "", "", "add", "12345", "--reply-to", "parent_ps2", "-m", "Done", "--json")
		r.wantCode(t, 0)
		got := decode(t, r.stdout)
		if got.Draft.Path != "main.go" || got.Draft.InReplyTo != "parent_ps2" || got.Draft.Line != 10 || got.Draft.Side != "REVISION" {
			t.Fatalf("reply did not inherit parent: %+v", got.Draft)
		}
		if got.Draft.PatchSet != 2 {
			t.Fatalf("patch_set = %d, want parent's 2", got.Draft.PatchSet)
		}
		if got.Draft.Unresolved == nil || *got.Draft.Unresolved {
			t.Fatalf("unresolved = %v, want explicit false", got.Draft.Unresolved)
		}
	})

	t.Run("reply with patchset override and unresolved", func(t *testing.T) {
		r := runSingleCmd(t, draftsBuild, "", "", "add", "12345", "--reply-to", "parent_ps2", "--patchset", "3", "--unresolved", "-m", "Still open", "--json")
		r.wantCode(t, 0)
		got := decode(t, r.stdout)
		if got.Draft.PatchSet != 3 {
			t.Fatalf("patch_set = %d, want override 3", got.Draft.PatchSet)
		}
		if got.Draft.Unresolved == nil || !*got.Draft.Unresolved {
			t.Fatalf("unresolved = %v, want true", got.Draft.Unresolved)
		}
	})

	t.Run("reply keeps raw commit message path", func(t *testing.T) {
		r := runSingleCmd(t, draftsBuild, "", "", "add", "12345", "--reply-to", "parent_commit", "-m", "Shorter subject", "--json")
		r.wantCode(t, 0)
		got := decode(t, r.stdout)
		if got.Draft.Path != "/COMMIT_MSG" || got.Draft.PatchSet != 1 {
			t.Fatalf("draft = %+v, want path /COMMIT_MSG on patchset 1", got.Draft)
		}
	})

	t.Run("message from stdin", func(t *testing.T) {
		r := runSingleCmd(t, draftsBuild, "", "piped note\n", "add", "12345", "--file", "main.go", "--json")
		r.wantCode(t, 0)
		if got := decode(t, r.stdout); got.Draft.Message != "piped note" {
			t.Fatalf("message = %q, want piped note", got.Draft.Message)
		}
	})

	t.Run("validation", func(t *testing.T) {
		cases := []struct {
			name string
			args []string
			want string
		}{
			{"file required", []string{"add", "12345", "-m", "x"}, "--file is required"},
			{"line must be positive", []string{"add", "12345", "--file", "main.go", "--line", "0", "-m", "x"}, "--line must be a positive integer"},
			{"patchset must be positive", []string{"add", "12345", "--file", "main.go", "--patchset", "0", "-m", "x"}, "--patchset must be a positive integer"},
			{"side must be known", []string{"add", "12345", "--file", "main.go", "--side", "LEFT", "-m", "x"}, "invalid --side"},
			{"message required", []string{"add", "12345", "--file", "main.go"}, "Message is required"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				r := runSingleCmd(t, draftsBuild, "", "", tc.args...)
				if r.code == 0 {
					t.Fatalf("exit code 0, want failure\nstdout:\n%s", r.stdout)
				}
				r.wantErr(t, tc.want)
			})
		}
	})
}

func TestDraftsDelete(t *testing.T) {
	srv, _ := setupTestServer(t)
	srv.Drafts["12345"] = map[string][]gerrit.CommentInfo{
		"main.go": {
			{ID: "draft_2_1", PatchSet: 2, Message: "on patchset two"},
			{ID: "draft_3_1", PatchSet: 3, Message: "on patchset three"},
		},
	}

	t.Run("auto-resolves patchset from the draft", func(t *testing.T) {
		r := runSingleCmd(t, draftsBuild, "", "", "delete", "draft_2_1", "-c", "12345", "--json")
		r.wantCode(t, 0)
		r.wantOut(t, `"draft_id": "draft_2_1"`, `"revision": "2"`)
		if !hasRequestContaining(srv, "DELETE", "/revisions/2/drafts/draft_2_1") {
			t.Fatalf("expected DELETE on patchset 2, got %+v", srv.GetRequests())
		}
	})

}

func TestDraftsDeleteNotFoundAndExplicitPatchset(t *testing.T) {
	srv, _ := setupTestServer(t)
	srv.Drafts["12345"] = map[string][]gerrit.CommentInfo{
		"main.go": {{ID: "draft_3_1", PatchSet: 3, Message: "on patchset three"}},
	}

	missing := runSingleCmd(t, draftsBuild, "", "", "delete", "draft_9_9", "-c", "12345")
	if missing.code == 0 {
		t.Fatalf("exit code 0 for missing draft, want failure")
	}
	missing.wantErr(t, `draft "draft_9_9" not found`)

	lookupsBefore := countDraftLookups(srv, "GET", "/drafts")
	explicit := runSingleCmd(t, draftsBuild, "", "", "delete", "draft_3_1", "-c", "12345", "--patchset", "3")
	explicit.wantCode(t, 0)
	if !hasRequestContaining(srv, "DELETE", "/revisions/3/drafts/draft_3_1") {
		t.Fatalf("expected DELETE on patchset 3")
	}
	if countDraftLookups(srv, "GET", "/drafts") != lookupsBefore {
		t.Fatalf("--patchset should skip the drafts lookup")
	}
}

func TestDraftsPublishAll(t *testing.T) {
	srv, _ := setupTestServer(t)

	t.Run("pretty", func(t *testing.T) {
		r := runSingleCmd(t, draftsBuild, "", "", "publish", "12345", "-m", "Ready for another pass")
		r.wantCode(t, 0)
		r.wantOut(t, "Published all drafts on change 12345")
	})

	t.Run("json sends PUBLISH_ALL_REVISIONS and notify", func(t *testing.T) {
		r := runSingleCmd(t, draftsBuild, "", "", "publish", "12345", "-m", "Ship it", "--notify", "owner", "--json")
		r.wantCode(t, 0)
		review := lastReview(t, srv)
		if review.Drafts != "PUBLISH_ALL_REVISIONS" || review.Message != "Ship it" || review.Notify != "OWNER" {
			t.Fatalf("review body = %+v", review)
		}
	})

	t.Run("xml", func(t *testing.T) {
		r := runSingleCmd(t, draftsBuild, "", "", "publish", "12345", "--xml")
		r.wantCode(t, 0)
		r.wantOut(t, "<drafts_publish_result>", "<status>success</status>")
	})
}

func TestCatCommand(t *testing.T) {
	srv, _ := setupTestServer(t)
	const mainContent = "package main\n\nfunc main() {}\n"
	srv.FileContents["main.go"] = mainContent
	srv.FileContents["parent1:main.go"] = "package main\n"
	srv.FileContents["raw.txt"] = "no trailing newline"

	t.Run("one arg with -c writes raw content", func(t *testing.T) {
		r := runSingleCmd(t, catBuild, "", "", "main.go", "-c", "12345")
		r.wantCode(t, 0)
		if r.stdout != mainContent {
			t.Fatalf("stdout = %q, want %q", r.stdout, mainContent)
		}
	})

	t.Run("one arg uses HEAD change-id", func(t *testing.T) {
		workDir := initTempGitRepo(t, "feat: add main\n\nChange-Id: I0123456789abcdef0123456789abcdef01234567")
		r := runSingleCmd(t, catBuild, workDir, "", "main.go")
		r.wantCode(t, 0)
		if r.stdout != mainContent {
			t.Fatalf("stdout = %q, want %q", r.stdout, mainContent)
		}
	})

	t.Run("two args: change-id then file", func(t *testing.T) {
		r := runSingleCmd(t, catBuild, "", "", "12345", "main.go")
		r.wantCode(t, 0)
		if r.stdout != mainContent {
			t.Fatalf("stdout = %q, want %q", r.stdout, mainContent)
		}
	})

	t.Run("two args with -c is a usage error", func(t *testing.T) {
		r := runSingleCmd(t, catBuild, "", "", "12345", "main.go", "-c", "12345")
		if r.code == 0 {
			t.Fatalf("exit code 0, want usage error")
		}
		r.wantErr(t, "not both")
	})

	t.Run("patchset selects revision", func(t *testing.T) {
		r := runSingleCmd(t, catBuild, "", "", "main.go", "-c", "12345", "--patchset", "2")
		r.wantCode(t, 0)
		if !hasRequestContaining(srv, "GET", "/revisions/2/files/main.go/content") {
			t.Fatalf("expected content request on patchset 2")
		}
	})

	t.Run("parent 1 reads the parent commit", func(t *testing.T) {
		r := runSingleCmd(t, catBuild, "", "", "main.go", "-c", "12345", "--parent", "1")
		r.wantCode(t, 0)
		if r.stdout != "package main\n" {
			t.Fatalf("stdout = %q, want parent content", r.stdout)
		}
		if !hasRequestContaining(srv, "GET", "parent=1") {
			t.Fatalf("expected parent=1 query")
		}
	})

	t.Run("raw output keeps missing trailing newline", func(t *testing.T) {
		r := runSingleCmd(t, catBuild, "", "", "raw.txt", "-c", "12345")
		r.wantCode(t, 0)
		if r.stdout != "no trailing newline" {
			t.Fatalf("stdout = %q, want exact bytes", r.stdout)
		}
	})

	t.Run("json", func(t *testing.T) {
		r := runSingleCmd(t, catBuild, "", "", "main.go", "-c", "12345", "--json")
		r.wantCode(t, 0)
		var got struct {
			Status   string `json:"status"`
			ChangeID string `json:"change_id"`
			File     string `json:"file"`
			Content  string `json:"content"`
		}
		if err := json.Unmarshal([]byte(r.stdout), &got); err != nil {
			t.Fatalf("invalid JSON: %v\n%s", err, r.stdout)
		}
		if got.Status != "success" || got.ChangeID != "12345" || got.File != "main.go" || got.Content != mainContent {
			t.Fatalf("unexpected payload: %+v", got)
		}
	})

	t.Run("xml", func(t *testing.T) {
		r := runSingleCmd(t, catBuild, "", "", "main.go", "-c", "12345", "--xml")
		r.wantCode(t, 0)
		r.wantOut(t, "<cat_result>", "<content><![CDATA[package main", "</cat_result>")
	})
}

func TestCommentsPorted(t *testing.T) {
	srv, _ := setupTestServer(t)
	srv.PortedComments["12345"] = map[string][]gerrit.CommentInfo{
		"main.go": {{ID: "ported_1", PatchSet: 3, Line: 28, Message: "ported to current"}},
	}
	srv.Comments["12345"] = map[string][]gerrit.CommentInfo{
		"main.go": {{ID: "orig_1", PatchSet: 1, Line: 10, Message: "original only"}},
	}

	t.Run("current revision uses ported_comments", func(t *testing.T) {
		r := runSingleCmd(t, commentsBuild, "", "", "12345", "--ported")
		r.wantCode(t, 0)
		r.wantOut(t, "ported to current", "Line 28")
		r.noOut(t, "original only")
		if !hasRequest(srv, "GET", "/a/changes/12345/revisions/current/ported_comments") {
			t.Fatalf("expected ported_comments request for current revision")
		}
		if hasRequest(srv, "GET", "/a/changes/12345/comments") {
			t.Fatalf("--ported must not fetch all comments")
		}
	})

	t.Run("patchset selects ported revision", func(t *testing.T) {
		r := runSingleCmd(t, commentsBuild, "", "", "12345", "--ported", "--patchset", "3", "--json")
		r.wantCode(t, 0)
		r.wantOut(t, `"line": 28`)
		if !hasRequest(srv, "GET", "/a/changes/12345/revisions/3/ported_comments") {
			t.Fatalf("expected ported_comments request for patchset 3")
		}
	})

	t.Run("rejects --robot", func(t *testing.T) {
		r := runSingleCmd(t, commentsBuild, "", "", "12345", "--ported", "--robot")
		if r.code == 0 {
			t.Fatalf("exit code 0, want usage error")
		}
		r.wantErr(t, "--ported and --robot cannot be combined")
	})
}

func TestReviewDraftsAndAttention(t *testing.T) {
	srv, _ := setupTestServer(t)

	t.Run("publish-all sets Drafts", func(t *testing.T) {
		r := runSingleCmd(t, reviewBuild, "", "", "12345", "-m", "Ready", "--drafts", "publish-all")
		r.wantCode(t, 0)
		review := lastReview(t, srv)
		if review.Drafts != "PUBLISH_ALL_REVISIONS" || review.Message != "Ready" {
			t.Fatalf("review body = %+v", review)
		}
	})

	t.Run("publish alone is a valid action", func(t *testing.T) {
		r := runSingleCmd(t, reviewBuild, "", "", "12345", "--drafts", "publish")
		r.wantCode(t, 0)
		if review := lastReview(t, srv); review.Drafts != "PUBLISH" {
			t.Fatalf("Drafts = %q, want PUBLISH", review.Drafts)
		}
	})

	t.Run("keep alone is not an action", func(t *testing.T) {
		before := len(srv.GetPostedReviews())
		r := runSingleCmd(t, reviewBuild, "", "", "12345", "--drafts", "keep")
		if r.code == 0 {
			t.Fatalf("exit code 0, want usage error")
		}
		if after := len(srv.GetPostedReviews()); after != before {
			t.Fatalf("posted %d reviews, want none", after-before)
		}
	})

	t.Run("invalid drafts value", func(t *testing.T) {
		before := len(srv.GetPostedReviews())
		r := runSingleCmd(t, reviewBuild, "", "", "12345", "-m", "x", "--drafts", "sometimes")
		if r.code == 0 {
			t.Fatalf("exit code 0, want usage error")
		}
		r.wantErr(t, `invalid --drafts "sometimes"`)
		if after := len(srv.GetPostedReviews()); after != before {
			t.Fatalf("invalid --drafts posted a review")
		}
	})

	t.Run("omit-duplicates", func(t *testing.T) {
		r := runSingleCmd(t, reviewBuild, "", "", "12345", "-m", "x", "--omit-duplicates")
		r.wantCode(t, 0)
		if !lastReview(t, srv).OmitDuplicateComments {
			t.Fatalf("OmitDuplicateComments not set")
		}
	})

	t.Run("attention add, remove, and ignore rules", func(t *testing.T) {
		r := runSingleCmd(t, reviewBuild, "", "", "12345", "-m", "x",
			"--add-attention", "dana", "--remove-attention", "eve", "--ignore-attention-rules")
		r.wantCode(t, 0)
		review := lastReview(t, srv)
		if len(review.AddToAttentionSet) != 1 || review.AddToAttentionSet[0].User != "dana" || review.AddToAttentionSet[0].Reason != "Added via ger review" {
			t.Fatalf("AddToAttentionSet = %+v", review.AddToAttentionSet)
		}
		if len(review.RemoveFromAttentionSet) != 1 || review.RemoveFromAttentionSet[0].User != "eve" || review.RemoveFromAttentionSet[0].Reason != "Removed via ger review" {
			t.Fatalf("RemoveFromAttentionSet = %+v", review.RemoveFromAttentionSet)
		}
		if !review.IgnoreAutomaticAttentionSetRules {
			t.Fatalf("IgnoreAutomaticAttentionSetRules not set")
		}
	})

	t.Run("attention alone is a valid action", func(t *testing.T) {
		r := runSingleCmd(t, reviewBuild, "", "", "12345", "--add-attention", "dana")
		r.wantCode(t, 0)
	})

	t.Run("batch attaches drafts to the current review and omit-duplicates to all", func(t *testing.T) {
		batch := `[{"file": "main.go", "line": 3, "message": "nit"}]`
		r := runSingleCmd(t, reviewBuild, "", batch, "12345", "--batch", "--drafts", "publish-all", "--omit-duplicates")
		r.wantCode(t, 0)
		review := lastReview(t, srv)
		if review.Drafts != "PUBLISH_ALL_REVISIONS" || !review.OmitDuplicateComments {
			t.Fatalf("batch review body = %+v", review)
		}
		if len(review.Comments["main.go"]) != 1 {
			t.Fatalf("batch comments = %+v", review.Comments)
		}
	})

	t.Run("batch older patchset applies ignore-attention-rules and drafts keep", func(t *testing.T) {
		batch := `[{"in_reply_to": "c_commit_ps1", "message": "Done on PS1"}]`
		before := len(srv.GetPostedReviews())
		r := runCLI(t, "", batch, "review", "12345", "--batch", "--ignore-attention-rules", "--drafts", "keep", "--json")
		r.wantCode(t, 0)
		posted := srv.GetPostedReviews()[before:]
		if len(posted) != 1 {
			t.Fatalf("expected 1 review POST, got %d: %+v", len(posted), posted)
		}
		if posted[0].Revision != "1" || !posted[0].Body.IgnoreAutomaticAttentionSetRules || posted[0].Body.Drafts != "KEEP" {
			t.Fatalf("older patchset batch dropped ignore-attention-rules/drafts keep: %+v", posted[0])
		}
	})
}

type failingCatWriter struct{ err error }

func (w failingCatWriter) Write([]byte) (int, error) { return 0, w.err }

func TestCatStdoutEPIPEAndIOErrorHandling(t *testing.T) {
	setupTestServer(t)

	// Broken pipe (e.g. `ger cat ... | head -n 5`) must exit 0 cleanly.
	var errBuf bytes.Buffer
	code := Execute(context.Background(), []string{"cat", "12345", "src/cache.go"}, &Env{
		Stdin:  strings.NewReader(""),
		Stdout: failingCatWriter{err: syscall.EPIPE},
		Stderr: &errBuf,
	})
	if code != 0 || errBuf.Len() != 0 {
		t.Fatalf("expected EPIPE exit 0 with empty stderr, got code=%d stderr=%q", code, errBuf.String())
	}

	// Non-EPIPE write failure must exit 74 (ExitIO), not 64 (ExitUsage).
	errBuf.Reset()
	code = Execute(context.Background(), []string{"cat", "12345", "src/cache.go"}, &Env{
		Stdin:  strings.NewReader(""),
		Stdout: failingCatWriter{err: errors.New("disk full")},
		Stderr: &errBuf,
	})
	if code != 74 {
		t.Fatalf("expected ExitIO (74) on stdout write error, got %d (stderr=%q)", code, errBuf.String())
	}
}

func TestDraftsXMLIncludesContextAuthorAndRangeOffsets(t *testing.T) {
	srv, _ := setupTestServer(t)
	sc, ec := 2, 14
	srv.Drafts["12345"]["src/cache.go"][0].Range = &gerrit.CommentRange{
		StartLine:      11,
		EndLine:        11,
		StartCharacter: &sc,
		EndCharacter:   &ec,
	}
	srv.Drafts["12345"]["src/cache.go"][0].Tag = "review-note"

	r := runCLI(t, "", "", "drafts", "12345", "--xml")
	r.wantCode(t, 0)
	r.wantOut(t,
		"<author>",
		"<name><![CDATA[Alice Example]]></name>",
		"<updated>",
		"<tag>review-note</tag>",
		"<start_character>2</start_character>",
		"<end_character>14</end_character>",
		"<diff_context>",
		"<target_line>",
	)
}
