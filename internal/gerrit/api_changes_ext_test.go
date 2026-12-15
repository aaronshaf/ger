package gerrit

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/aaronshaf/ger/internal/apperr"
)

func TestChangesExtLifecycleAndMetadata(t *testing.T) {
	ctx := context.Background()

	t.Run("CreateChange and DeleteChange", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodPost && r.URL.Path == "/a/changes/":
				var in ChangeCreateInput
				if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
					t.Fatal(err)
				}
				if in.Project != "my/proj" || in.Branch != "main" || in.Subject != "init" || !in.WorkInProgress {
					t.Fatalf("unexpected create input: %+v", in)
				}
				_, _ = w.Write([]byte(")]}'\n" + `{"id":"my%2Fproj~main~I0123","project":"my/proj","branch":"main","change_id":"I0123","subject":"init","_number":777,"work_in_progress":true}`))
			case r.Method == http.MethodDelete && r.URL.Path == "/a/changes/777":
				w.WriteHeader(http.StatusNoContent)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		c := NewClientWith(srv.URL, "Basic x", nil)
		ch, err := c.CreateChange(ctx, ChangeCreateInput{
			Project:        "my/proj",
			Branch:         "main",
			Subject:        "init",
			Topic:          "t1",
			WorkInProgress: true,
			Notify:         "NONE",
		})
		if err != nil {
			t.Fatalf("CreateChange: %v", err)
		}
		if ch.Number != 777 || !ch.WorkInProgress {
			t.Fatalf("unexpected created change: %+v", ch)
		}
		if err := c.DeleteChange(ctx, "777"); err != nil {
			t.Fatalf("DeleteChange: %v", err)
		}
	})

	t.Run("GetCommitMessage SetCommitMessage Check Fix Index IncludedIn PureRevert Actions Description", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/a/changes/12345/message":
				_, _ = w.Write([]byte(")]}'\n" + `{"subject":"feat: add api","full_message":"feat: add api\n\nChange-Id: I0123","footers":{"Change-Id":"I0123"}}`))
			case r.Method == http.MethodPut && r.URL.Path == "/a/changes/12345/message":
				var body map[string]string
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Fatal(err)
				}
				if body["message"] != "new msg" || body["notify"] != "OWNER" {
					t.Fatalf("unexpected set message body: %v", body)
				}
				w.WriteHeader(http.StatusOK)
			case r.Method == http.MethodGet && r.URL.Path == "/a/changes/12345/check":
				_, _ = w.Write([]byte(")]}'\n" + `{"_number":12345,"subject":"s","problems":[{"message":"missing commit","status":"ERROR"}]}`))
			case r.Method == http.MethodPost && r.URL.Path == "/a/changes/12345/check":
				var in FixInput
				if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
					t.Fatal(err)
				}
				if !in.DeletePatchSetIfCommitMissing || in.ExpectMergedAs != "abc" {
					t.Fatalf("unexpected fix input: %+v", in)
				}
				_, _ = w.Write([]byte(")]}'\n" + `{"_number":12345,"problems":[{"message":"fixed","status":"FIXED","outcome":"FIX_SUCCEEDED"}]}`))
			case r.Method == http.MethodPost && r.URL.Path == "/a/changes/12345/index":
				w.WriteHeader(http.StatusNoContent)
			case r.Method == http.MethodGet && r.URL.Path == "/a/changes/12345/in":
				_, _ = w.Write([]byte(")]}'\n" + `{"branches":["main","release"],"tags":["v1.0.0"]}`))
			case r.Method == http.MethodGet && r.URL.Path == "/a/changes/12345/pure_revert":
				if r.URL.Query().Get("o") != "deadbeef" {
					t.Fatalf("unexpected pure_revert query: %s", r.URL.RawQuery)
				}
				_, _ = w.Write([]byte(")]}'\n" + `{"is_pure_revert":true}`))
			case r.Method == http.MethodGet && r.URL.Path == "/a/changes/12345/actions":
				_, _ = w.Write([]byte(")]}'\n" + `{"abandon":{"method":"POST","label":"Abandon","enabled":true}}`))
			case r.Method == http.MethodGet && r.URL.Path == "/a/changes/12345/revisions/current/actions":
				_, _ = w.Write([]byte(")]}'\n" + `{"submit":{"method":"POST","label":"Submit","enabled":false}}`))
			case r.Method == http.MethodGet && r.URL.Path == "/a/changes/12345/revisions/2/description":
				_, _ = w.Write([]byte(")]}'\n" + `"addressed review"`))
			case r.Method == http.MethodPut && r.URL.Path == "/a/changes/12345/revisions/current/description":
				var body map[string]string
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Fatal(err)
				}
				_, _ = w.Write([]byte(")]}'\n" + `"` + body["description"] + `"`))
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		c := NewClientWith(srv.URL, "Basic x", nil)

		msgInfo, err := c.GetCommitMessage(ctx, "12345")
		if err != nil || msgInfo.Subject != "feat: add api" || msgInfo.Footers["Change-Id"] != "I0123" {
			t.Fatalf("GetCommitMessage = %+v, %v", msgInfo, err)
		}
		if err := c.SetCommitMessage(ctx, "12345", "new msg", "OWNER"); err != nil {
			t.Fatalf("SetCommitMessage: %v", err)
		}
		chk, err := c.CheckChange(ctx, "12345")
		if err != nil || len(chk.Problems) != 1 || chk.Problems[0].Status != "ERROR" {
			t.Fatalf("CheckChange = %+v, %v", chk, err)
		}
		fixed, err := c.FixChange(ctx, "12345", FixInput{DeletePatchSetIfCommitMissing: true, ExpectMergedAs: "abc"})
		if err != nil || len(fixed.Problems) != 1 || fixed.Problems[0].Outcome != "FIX_SUCCEEDED" {
			t.Fatalf("FixChange = %+v, %v", fixed, err)
		}
		if err := c.IndexChange(ctx, "12345"); err != nil {
			t.Fatalf("IndexChange: %v", err)
		}
		inc, err := c.GetChangeIncludedIn(ctx, "12345")
		if err != nil || len(inc.Branches) != 2 || len(inc.Tags) != 1 {
			t.Fatalf("GetChangeIncludedIn = %+v, %v", inc, err)
		}
		pr, err := c.GetPureRevert(ctx, "12345", "deadbeef")
		if err != nil || !pr.IsPureRevert {
			t.Fatalf("GetPureRevert = %+v, %v", pr, err)
		}
		ca, err := c.GetChangeActions(ctx, "12345")
		if err != nil || !ca["abandon"].Enabled {
			t.Fatalf("GetChangeActions = %+v, %v", ca, err)
		}
		ra, err := c.GetRevisionActions(ctx, "12345", "")
		if err != nil || ra["submit"].Label != "Submit" {
			t.Fatalf("GetRevisionActions = %+v, %v", ra, err)
		}
		desc, err := c.GetRevisionDescription(ctx, "12345", "2")
		if err != nil || desc != "addressed review" {
			t.Fatalf("GetRevisionDescription = %q, %v", desc, err)
		}
		setDesc, err := c.SetRevisionDescription(ctx, "12345", "", "updated ps")
		if err != nil || setDesc != "updated ps" {
			t.Fatalf("SetRevisionDescription = %q, %v", setDesc, err)
		}
	})

	t.Run("RevertSubmission RebaseChain Ignore Reviewed Assignee", func(t *testing.T) {
		var assigneeState string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodPost && r.URL.Path == "/a/changes/12345/revert_submission":
				_, _ = w.Write([]byte(")]}'\n" + `{"revert_changes":[{"_number":2001,"change_id":"Iaaa","subject":"Revert A"}]}`))
			case r.Method == http.MethodPost && r.URL.Path == "/a/changes/12345/rebase:chain":
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Fatal(err)
				}
				if body["base"] != "main" || body["allow_conflicts"] != true {
					t.Fatalf("unexpected rebase:chain body: %v", body)
				}
				_, _ = w.Write([]byte(")]}'\n" + `{"rebased_changes":[{"_number":12345}],"contains_conflicts":true}`))
			case r.Method == http.MethodPut && r.URL.Path == "/a/changes/12345/ignore":
				w.WriteHeader(http.StatusOK)
			case r.Method == http.MethodPut && r.URL.Path == "/a/changes/12345/unignore":
				w.WriteHeader(http.StatusOK)
			case r.Method == http.MethodPut && r.URL.Path == "/a/changes/12345/reviewed":
				w.WriteHeader(http.StatusOK)
			case r.Method == http.MethodPut && r.URL.Path == "/a/changes/12345/unreviewed":
				w.WriteHeader(http.StatusOK)
			case r.Method == http.MethodGet && r.URL.Path == "/a/changes/12345/assignee":
				if assigneeState == "" {
					w.WriteHeader(http.StatusNoContent)
					return
				}
				_, _ = w.Write([]byte(")]}'\n" + `{"_account_id":1001,"name":"Alice"}`))
			case r.Method == http.MethodPut && r.URL.Path == "/a/changes/12345/assignee":
				assigneeState = "alice"
				_, _ = w.Write([]byte(")]}'\n" + `{"_account_id":1001,"name":"Alice"}`))
			case r.Method == http.MethodDelete && r.URL.Path == "/a/changes/12345/assignee":
				assigneeState = ""
				w.WriteHeader(http.StatusNoContent)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		c := NewClientWith(srv.URL, "Basic x", nil)

		rs, err := c.RevertSubmission(ctx, "12345", "revert all", "ALL")
		if err != nil || len(rs.RevertChanges) != 1 || rs.RevertChanges[0].Number != 2001 {
			t.Fatalf("RevertSubmission = %+v, %v", rs, err)
		}
		rc, err := c.RebaseChain(ctx, "12345", RebaseOptions{Base: "main", AllowConflicts: true})
		if err != nil || !rc.ContainsConflicts || len(rc.RebasedChanges) != 1 {
			t.Fatalf("RebaseChain = %+v, %v", rc, err)
		}
		for _, fn := range []func() error{
			func() error { return c.IgnoreChange(ctx, "12345") },
			func() error { return c.UnignoreChange(ctx, "12345") },
			func() error { return c.MarkChangeReviewed(ctx, "12345") },
			func() error { return c.MarkChangeUnreviewed(ctx, "12345") },
		} {
			if err := fn(); err != nil {
				t.Fatalf("state action failed: %v", err)
			}
		}
		acct, err := c.GetAssignee(ctx, "12345")
		if err != nil || acct != nil {
			t.Fatalf("expected nil assignee on 204, got %+v, %v", acct, err)
		}
		acct, err = c.SetAssignee(ctx, "12345", "alice")
		if err != nil || acct == nil || acct.Name != "Alice" {
			t.Fatalf("SetAssignee = %+v, %v", acct, err)
		}
		acct, err = c.GetAssignee(ctx, "12345")
		if err != nil || acct == nil || acct.AccountID != 1001 {
			t.Fatalf("GetAssignee = %+v, %v", acct, err)
		}
		if err := c.DeleteAssignee(ctx, "12345"); err != nil {
			t.Fatalf("DeleteAssignee: %v", err)
		}
	})
}

func TestChangesExtVotesMessagesBlameMergeListArchiveSubmit(t *testing.T) {
	ctx := context.Background()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/a/changes/12345/reviewers/alice/votes/":
			_, _ = w.Write([]byte(")]}'\n" + `{"Code-Review":2,"Verified":1}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/a/changes/12345/reviewers/alice/votes/Code-Review":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/a/changes/12345/reviewers/alice/votes/Code-Review/delete":
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if body["notify"] != "OWNER" {
				t.Fatalf("unexpected delete vote notify: %v", body)
			}
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == "/a/changes/12345/messages":
			_, _ = w.Write([]byte(")]}'\n" + `[{"id":"m1","message":"Uploaded PS1","date":"2026-01-01 00:00:00"}]`))
		case r.Method == http.MethodGet && r.URL.Path == "/a/changes/12345/messages/m1":
			_, _ = w.Write([]byte(")]}'\n" + `{"id":"m1","message":"Uploaded PS1","date":"2026-01-01 00:00:00"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/a/changes/12345/messages/m1/delete":
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			_, _ = w.Write([]byte(")]}'\n" + `{"id":"m1","message":"Deleted: ` + body["reason"] + `","date":"2026-01-01 00:00:00"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/a/changes/12345/revisions/2/files/src/main.go/blame":
			if r.URL.Query().Get("base") != "t" {
				t.Fatalf("expected base=t, got %s", r.URL.RawQuery)
			}
			_, _ = w.Write([]byte(")]}'\n" + `[{"author":"Alice","id":"abc1234","time":1700000000,"commit":"init","ranges":[{"start":1,"end":10}]}]`))
		case r.Method == http.MethodGet && r.URL.Path == "/a/changes/12345/revisions/current/mergelist":
			if r.URL.Query().Get("parent") != "2" || r.URL.Query().Get("links") != "true" {
				t.Fatalf("unexpected mergelist query: %s", r.URL.RawQuery)
			}
			_, _ = w.Write([]byte(")]}'\n" + `[{"commit":"deadbeef","subject":"merge target"}]`))
		case r.Method == http.MethodGet && r.URL.Path == "/a/changes/12345/revisions/current/ported_drafts":
			_, _ = w.Write([]byte(")]}'\n" + `{"src/main.go":[{"id":"pd1","message":"ported"}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/a/changes/12345/revisions/3/archive":
			if r.URL.Query().Get("format") != "tgz" {
				t.Fatalf("unexpected archive format: %s", r.URL.RawQuery)
			}
			_, _ = w.Write([]byte{0x1f, 0x8b, 0x08, 0x00})
		case r.Method == http.MethodPost && r.URL.Path == "/a/changes/12345/revisions/current/test.submit_rule":
			_, _ = w.Write([]byte(")]}'\n" + `[{"status":"OK","labels":[{"label":"Code-Review","status":"OK"}]}]`))
		case r.Method == http.MethodPost && r.URL.Path == "/a/changes/12345/revisions/current/test.submit_type":
			_, _ = w.Write([]byte(")]}'\n" + `"MERGE_IF_NECESSARY"`))
		case r.Method == http.MethodPost && r.URL.Path == "/a/changes/12345/check.submit_requirement":
			_, _ = w.Write([]byte(")]}'\n" + `{"name":"Code-Review","status":"SATISFIED"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := NewClientWith(srv.URL, "Basic x", nil)

	votes, err := c.ListReviewerVotes(ctx, "12345", "alice")
	if err != nil || votes["Code-Review"] != 2 {
		t.Fatalf("ListReviewerVotes = %v, %v", votes, err)
	}
	if err := c.DeleteVote(ctx, "12345", "alice", "Code-Review", ""); err != nil {
		t.Fatalf("DeleteVote (DELETE): %v", err)
	}
	if err := c.DeleteVote(ctx, "12345", "alice", "Code-Review", "OWNER"); err != nil {
		t.Fatalf("DeleteVote (POST /delete): %v", err)
	}
	msgs, err := c.ListChangeMessages(ctx, "12345")
	if err != nil || len(msgs) != 1 || msgs[0].ID != "m1" {
		t.Fatalf("ListChangeMessages = %+v, %v", msgs, err)
	}
	msg, err := c.GetChangeMessage(ctx, "12345", "m1")
	if err != nil || msg.Message != "Uploaded PS1" {
		t.Fatalf("GetChangeMessage = %+v, %v", msg, err)
	}
	delMsg, err := c.DeleteChangeMessage(ctx, "12345", "m1", "spam")
	if err != nil || !strings.Contains(delMsg.Message, "spam") {
		t.Fatalf("DeleteChangeMessage = %+v, %v", delMsg, err)
	}
	blame, err := c.GetFileBlame(ctx, "12345", "2", "src/main.go", true)
	if err != nil || len(blame) != 1 || blame[0].Author != "Alice" {
		t.Fatalf("GetFileBlame = %+v, %v", blame, err)
	}
	ml, err := c.GetMergeList(ctx, "12345", "", 2, true)
	if err != nil || len(ml) != 1 || ml[0].Commit != "deadbeef" {
		t.Fatalf("GetMergeList = %+v, %v", ml, err)
	}
	pd, err := c.GetPortedDrafts(ctx, "12345", "")
	if err != nil || len(pd["src/main.go"]) != 1 {
		t.Fatalf("GetPortedDrafts = %+v, %v", pd, err)
	}
	arc, err := c.GetRevisionArchive(ctx, "12345", "3", "tgz")
	if err != nil || len(arc) != 4 || arc[0] != 0x1f {
		t.Fatalf("GetRevisionArchive = %x, %v", arc, err)
	}
	sr, err := c.TestSubmitRule(ctx, "12345", "", nil)
	if err != nil || len(sr) != 1 || sr[0].Status != "OK" {
		t.Fatalf("TestSubmitRule = %+v, %v", sr, err)
	}
	st, err := c.TestSubmitType(ctx, "12345", "", nil)
	if err != nil || st != "MERGE_IF_NECESSARY" {
		t.Fatalf("TestSubmitType = %q, %v", st, err)
	}
	req, err := c.CheckSubmitRequirement(ctx, "12345", nil)
	if err != nil || req.Status != "SATISFIED" {
		t.Fatalf("CheckSubmitRequirement = %+v, %v", req, err)
	}
}

func TestChangesExtEditAPI(t *testing.T) {
	ctx := context.Background()
	var hasEdit bool
	var editMsg = "initial edit msg"
	var fileData = "hello edit"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/a/changes/12345/edit":
			if !hasEdit {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			if !r.URL.Query().Has("list") {
				t.Fatalf("expected ?list query parameter, got %q", r.URL.RawQuery)
			}
			_, _ = w.Write([]byte(")]}'\n" + `{"base_revision":"rev1","base_patch_set_number":1,"ref":"refs/users/01/edit-12345-1","files":{"a.go":{"status":"M"}}}`))
		case r.Method == http.MethodPut && r.URL.Path == "/a/changes/12345/edit/a.go":
			if ct := r.Header.Get("Content-Type"); ct != "text/plain" {
				t.Fatalf("PutChangeEditFile Content-Type = %q, want text/plain", ct)
			}
			b, err := io.ReadAll(r.Body)
			if err != nil {
				t.Fatal(err)
			}
			fileData = string(b)
			hasEdit = true
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == "/a/changes/12345/edit/a.go":
			_, _ = w.Write([]byte(base64.StdEncoding.EncodeToString([]byte(fileData))))
		case r.Method == http.MethodGet && r.URL.Path == "/a/changes/12345/edit/empty.go":
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodGet && r.URL.Path == "/a/changes/12345/edit/bad.go":
			_, _ = w.Write([]byte("!!!not-base64!!!"))
		case r.Method == http.MethodDelete && r.URL.Path == "/a/changes/12345/edit/a.go":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/a/changes/12345/edit":
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if body["old_path"] == "" && body["restore_path"] == "" {
				t.Fatalf("unexpected edit POST body: %v", body)
			}
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == "/a/changes/12345/edit:message":
			_, _ = w.Write([]byte(base64.StdEncoding.EncodeToString([]byte(editMsg))))
		case r.Method == http.MethodPut && r.URL.Path == "/a/changes/12345/edit:message":
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			editMsg = body["message"]
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/a/changes/12345/edit:publish":
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if body["notify"] != "ALL" {
				t.Fatalf("expected notify=ALL, got %v", body)
			}
			hasEdit = false
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/a/changes/12345/edit:rebase":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodDelete && r.URL.Path == "/a/changes/12345/edit":
			hasEdit = false
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := NewClientWith(srv.URL, "Basic x", nil)

	edit, err := c.GetChangeEdit(ctx, "12345", true)
	if err != nil || edit != nil {
		t.Fatalf("expected nil edit before creation, got %+v, %v", edit, err)
	}
	if err := c.PutChangeEditFile(ctx, "12345", "a.go", nil); err != nil {
		t.Fatalf("PutChangeEditFile nil: %v", err)
	}
	if err := c.PutChangeEditFile(ctx, "12345", "a.go", []byte("package main\n")); err != nil {
		t.Fatalf("PutChangeEditFile: %v", err)
	}
	edit, err = c.GetChangeEdit(ctx, "12345", true)
	if err != nil || edit == nil || edit.BaseRevision != "rev1" || edit.Files["a.go"].Status != "M" {
		t.Fatalf("GetChangeEdit = %+v, %v", edit, err)
	}
	content, err := c.GetChangeEditFileContent(ctx, "12345", "a.go")
	if err != nil || string(content) != "package main\n" {
		t.Fatalf("GetChangeEditFileContent = %q, %v", content, err)
	}
	emptyContent, err := c.GetChangeEditFileContent(ctx, "12345", "empty.go")
	if err != nil || len(emptyContent) != 0 {
		t.Fatalf("GetChangeEditFileContent empty = %q, %v", emptyContent, err)
	}
	if _, err := c.GetChangeEditFileContent(ctx, "12345", "bad.go"); err == nil {
		t.Fatal("expected base64 decode error")
	}
	if err := c.RenameChangeEditFile(ctx, "12345", "a.go", "b.go"); err != nil {
		t.Fatalf("RenameChangeEditFile: %v", err)
	}
	if err := c.RestoreChangeEditFile(ctx, "12345", "a.go"); err != nil {
		t.Fatalf("RestoreChangeEditFile: %v", err)
	}
	if err := c.DeleteChangeEditFile(ctx, "12345", "a.go"); err != nil {
		t.Fatalf("DeleteChangeEditFile: %v", err)
	}
	if err := c.SetChangeEditMessage(ctx, "12345", "updated edit msg"); err != nil {
		t.Fatalf("SetChangeEditMessage: %v", err)
	}
	gotMsg, err := c.GetChangeEditMessage(ctx, "12345")
	if err != nil || gotMsg != "updated edit msg" {
		t.Fatalf("GetChangeEditMessage = %q, %v", gotMsg, err)
	}
	if err := c.RebaseChangeEdit(ctx, "12345"); err != nil {
		t.Fatalf("RebaseChangeEdit: %v", err)
	}
	if err := c.PublishChangeEdit(ctx, "12345", "ALL"); err != nil {
		t.Fatalf("PublishChangeEdit: %v", err)
	}
	if err := c.DeleteChangeEdit(ctx, "12345"); err != nil {
		t.Fatalf("DeleteChangeEdit: %v", err)
	}
}

func TestChangesExtValidationAndNullCollectionsAndErrors(t *testing.T) {
	ctx := context.Background()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		switch r.URL.Path {
		case "/a/changes/12345/in":
			_, _ = w.Write([]byte(")]}'\n{}"))
		case "/a/changes/12345/actions",
			"/a/changes/12345/revisions/current/actions",
			"/a/changes/12345/reviewers/alice/votes/",
			"/a/changes/12345/revisions/current/ported_drafts":
			_, _ = w.Write([]byte(")]}'\nnull"))
		case "/a/changes/12345/messages",
			"/a/changes/12345/revisions/current/files/a.go/blame",
			"/a/changes/12345/revisions/current/mergelist",
			"/a/changes/12345/revisions/current/test.submit_rule":
			_, _ = w.Write([]byte(")]}'\nnull"))
		case "/a/changes/12345/revert_submission":
			_, _ = w.Write([]byte(")]}'\n{}"))
		case "/a/changes/12345/rebase:chain":
			_, _ = w.Write([]byte(")]}'\n{}"))
		case "/a/changes/12345/assignee", "/a/changes/12345/edit":
			_, _ = w.Write([]byte(")]}'\n{invalid"))
		default:
			http.Error(w, "boom", http.StatusInternalServerError)
		}
	}))
	defer srv.Close()

	c := NewClientWith(srv.URL, "Basic x", nil)
	c.retries = 0

	// Invalid change IDs must fail locally without hitting HTTP.
	invalidCalls := []struct {
		name string
		fn   func() error
	}{
		{"DeleteChange", func() error { return c.DeleteChange(ctx, "bad") }},
		{"GetCommitMessage", func() error { _, err := c.GetCommitMessage(ctx, "bad"); return err }},
		{"SetCommitMessage", func() error { return c.SetCommitMessage(ctx, "bad", "m", "") }},
		{"CheckChange", func() error { _, err := c.CheckChange(ctx, "bad"); return err }},
		{"FixChange", func() error { _, err := c.FixChange(ctx, "bad", FixInput{}); return err }},
		{"IndexChange", func() error { return c.IndexChange(ctx, "bad") }},
		{"GetChangeIncludedIn", func() error { _, err := c.GetChangeIncludedIn(ctx, "bad"); return err }},
		{"GetPureRevert", func() error { _, err := c.GetPureRevert(ctx, "bad", ""); return err }},
		{"GetChangeActions", func() error { _, err := c.GetChangeActions(ctx, "bad"); return err }},
		{"GetRevisionActions", func() error { _, err := c.GetRevisionActions(ctx, "bad", ""); return err }},
		{"GetRevisionDescription", func() error { _, err := c.GetRevisionDescription(ctx, "bad", ""); return err }},
		{"SetRevisionDescription", func() error { _, err := c.SetRevisionDescription(ctx, "bad", "", "d"); return err }},
		{"RevertSubmission", func() error { _, err := c.RevertSubmission(ctx, "bad", "", ""); return err }},
		{"RebaseChain", func() error { _, err := c.RebaseChain(ctx, "bad", RebaseOptions{}); return err }},
		{"IgnoreChange", func() error { return c.IgnoreChange(ctx, "bad") }},
		{"GetAssignee", func() error { _, err := c.GetAssignee(ctx, "bad"); return err }},
		{"SetAssignee", func() error { _, err := c.SetAssignee(ctx, "bad", "a"); return err }},
		{"DeleteAssignee", func() error { return c.DeleteAssignee(ctx, "bad") }},
		{"ListReviewerVotes", func() error { _, err := c.ListReviewerVotes(ctx, "bad", "a"); return err }},
		{"DeleteVote", func() error { return c.DeleteVote(ctx, "bad", "a", "Code-Review", "") }},
		{"ListChangeMessages", func() error { _, err := c.ListChangeMessages(ctx, "bad"); return err }},
		{"GetChangeMessage", func() error { _, err := c.GetChangeMessage(ctx, "bad", "m1"); return err }},
		{"DeleteChangeMessage", func() error { _, err := c.DeleteChangeMessage(ctx, "bad", "m1", ""); return err }},
		{"GetFileBlame", func() error { _, err := c.GetFileBlame(ctx, "bad", "", "a.go", false); return err }},
		{"GetMergeList", func() error { _, err := c.GetMergeList(ctx, "bad", "", 0, false); return err }},
		{"GetPortedDrafts", func() error { _, err := c.GetPortedDrafts(ctx, "bad", ""); return err }},
		{"GetRevisionArchive", func() error { _, err := c.GetRevisionArchive(ctx, "bad", "", ""); return err }},
		{"TestSubmitRule", func() error { _, err := c.TestSubmitRule(ctx, "bad", "", nil); return err }},
		{"TestSubmitType", func() error { _, err := c.TestSubmitType(ctx, "bad", "", nil); return err }},
		{"CheckSubmitRequirement", func() error { _, err := c.CheckSubmitRequirement(ctx, "bad", nil); return err }},
		{"GetChangeEdit", func() error { _, err := c.GetChangeEdit(ctx, "bad", false); return err }},
		{"PutChangeEditFile", func() error { return c.PutChangeEditFile(ctx, "bad", "a.go", []byte("x")) }},
		{"GetChangeEditFileContent", func() error { _, err := c.GetChangeEditFileContent(ctx, "bad", "a.go"); return err }},
		{"DeleteChangeEditFile", func() error { return c.DeleteChangeEditFile(ctx, "bad", "a.go") }},
		{"RenameChangeEditFile", func() error { return c.RenameChangeEditFile(ctx, "bad", "a", "b") }},
		{"RestoreChangeEditFile", func() error { return c.RestoreChangeEditFile(ctx, "bad", "a") }},
		{"GetChangeEditMessage", func() error { _, err := c.GetChangeEditMessage(ctx, "bad"); return err }},
		{"SetChangeEditMessage", func() error { return c.SetChangeEditMessage(ctx, "bad", "m") }},
		{"PublishChangeEdit", func() error { return c.PublishChangeEdit(ctx, "bad", "") }},
		{"RebaseChangeEdit", func() error { return c.RebaseChangeEdit(ctx, "bad") }},
		{"DeleteChangeEdit", func() error { return c.DeleteChangeEdit(ctx, "bad") }},
		// Empty secondary args:
		{"SetAssignee empty", func() error { _, err := c.SetAssignee(ctx, "12345", " "); return err }},
		{"ListReviewerVotes empty", func() error { _, err := c.ListReviewerVotes(ctx, "12345", ""); return err }},
		{"DeleteVote empty reviewer", func() error { return c.DeleteVote(ctx, "12345", "", "CR", "") }},
		{"DeleteVote empty label", func() error { return c.DeleteVote(ctx, "12345", "a", "", "") }},
		{"GetChangeMessage empty", func() error { _, err := c.GetChangeMessage(ctx, "12345", ""); return err }},
		{"DeleteChangeMessage empty", func() error { _, err := c.DeleteChangeMessage(ctx, "12345", "", ""); return err }},
		{"GetFileBlame empty", func() error { _, err := c.GetFileBlame(ctx, "12345", "", "", false); return err }},
		{"PutChangeEditFile empty", func() error { return c.PutChangeEditFile(ctx, "12345", "", nil) }},
		{"GetChangeEditFileContent empty", func() error { _, err := c.GetChangeEditFileContent(ctx, "12345", ""); return err }},
		{"DeleteChangeEditFile empty", func() error { return c.DeleteChangeEditFile(ctx, "12345", "") }},
		{"RenameChangeEditFile empty", func() error { return c.RenameChangeEditFile(ctx, "12345", "", "b") }},
		{"RestoreChangeEditFile empty", func() error { return c.RestoreChangeEditFile(ctx, "12345", "") }},
	}
	for _, tc := range invalidCalls {
		t.Run("validation/"+tc.name, func(t *testing.T) {
			assertErrKind(t, tc.fn(), apperr.KindValidation)
		})
	}
	if hits.Load() != 0 {
		t.Fatalf("validation checks made %d HTTP hits, want 0", hits.Load())
	}

	// Null collections are normalized to non-nil empty slices/maps.
	if inc, err := c.GetChangeIncludedIn(ctx, "12345"); err != nil || inc.Branches == nil || inc.Tags == nil {
		t.Fatalf("IncludedIn nil slices: %+v, %v", inc, err)
	}
	if act, err := c.GetChangeActions(ctx, "12345"); err != nil || act == nil {
		t.Fatalf("GetChangeActions nil map: %v, %v", act, err)
	}
	if act, err := c.GetRevisionActions(ctx, "12345", ""); err != nil || act == nil {
		t.Fatalf("GetRevisionActions nil map: %v, %v", act, err)
	}
	if votes, err := c.ListReviewerVotes(ctx, "12345", "alice"); err != nil || votes == nil {
		t.Fatalf("ListReviewerVotes nil map: %v, %v", votes, err)
	}
	if pd, err := c.GetPortedDrafts(ctx, "12345", ""); err != nil || pd == nil {
		t.Fatalf("GetPortedDrafts nil map: %v, %v", pd, err)
	}
	if msgs, err := c.ListChangeMessages(ctx, "12345"); err != nil || msgs == nil {
		t.Fatalf("ListChangeMessages nil slice: %v, %v", msgs, err)
	}
	if blame, err := c.GetFileBlame(ctx, "12345", "", "a.go", false); err != nil || blame == nil {
		t.Fatalf("GetFileBlame nil slice: %v, %v", blame, err)
	}
	if ml, err := c.GetMergeList(ctx, "12345", "", 0, false); err != nil || ml == nil {
		t.Fatalf("GetMergeList nil slice: %v, %v", ml, err)
	}
	if sr, err := c.TestSubmitRule(ctx, "12345", "", nil); err != nil || sr == nil {
		t.Fatalf("TestSubmitRule nil slice: %v, %v", sr, err)
	}
	if rs, err := c.RevertSubmission(ctx, "12345", "", ""); err != nil || rs.RevertChanges == nil {
		t.Fatalf("RevertSubmission nil slice: %v, %v", rs, err)
	}
	if rc, err := c.RebaseChain(ctx, "12345", RebaseOptions{}); err != nil || rc.RebasedChanges == nil {
		t.Fatalf("RebaseChain nil slice: %v, %v", rc, err)
	}

	// Invalid JSON on GetAssignee / GetChangeEdit returns KindNetwork.
	if _, err := c.GetAssignee(ctx, "12345"); err == nil {
		t.Fatal("expected parse error for GetAssignee")
	} else {
		assertErrKind(t, err, apperr.KindNetwork)
	}
	if _, err := c.GetChangeEdit(ctx, "12345", false); err == nil {
		t.Fatal("expected parse error for GetChangeEdit")
	} else {
		assertErrKind(t, err, apperr.KindNetwork)
	}

	// HTTP 500 error propagation across remaining endpoints.
	httpErrCalls := []func() error{
		func() error {
			_, err := c.CreateChange(ctx, ChangeCreateInput{Project: "p", Branch: "b", Subject: "s"})
			return err
		},
		func() error { _, err := c.GetCommitMessage(ctx, "999"); return err },
		func() error { _, err := c.CheckChange(ctx, "999"); return err },
		func() error { _, err := c.FixChange(ctx, "999", FixInput{}); return err },
		func() error { _, err := c.GetChangeIncludedIn(ctx, "999"); return err },
		func() error { _, err := c.GetPureRevert(ctx, "999", ""); return err },
		func() error { _, err := c.GetChangeActions(ctx, "999"); return err },
		func() error { _, err := c.GetRevisionActions(ctx, "999", ""); return err },
		func() error { _, err := c.GetRevisionDescription(ctx, "999", ""); return err },
		func() error { _, err := c.SetRevisionDescription(ctx, "999", "", "d"); return err },
		func() error { _, err := c.RevertSubmission(ctx, "999", "", ""); return err },
		func() error { _, err := c.RebaseChain(ctx, "999", RebaseOptions{}); return err },
		func() error { _, err := c.GetAssignee(ctx, "999"); return err },
		func() error { _, err := c.SetAssignee(ctx, "999", "a"); return err },
		func() error { _, err := c.ListReviewerVotes(ctx, "999", "a"); return err },
		func() error { _, err := c.ListChangeMessages(ctx, "999"); return err },
		func() error { _, err := c.GetChangeMessage(ctx, "999", "m"); return err },
		func() error { _, err := c.DeleteChangeMessage(ctx, "999", "m", ""); return err },
		func() error { _, err := c.GetFileBlame(ctx, "999", "", "a.go", false); return err },
		func() error { _, err := c.GetMergeList(ctx, "999", "", 0, false); return err },
		func() error { _, err := c.GetPortedDrafts(ctx, "999", ""); return err },
		func() error { _, err := c.TestSubmitRule(ctx, "999", "", nil); return err },
		func() error { _, err := c.TestSubmitType(ctx, "999", "", nil); return err },
		func() error { _, err := c.CheckSubmitRequirement(ctx, "999", nil); return err },
		func() error { _, err := c.GetChangeEdit(ctx, "999", false); return err },
		func() error { _, err := c.GetChangeEditFileContent(ctx, "999", "a.go"); return err },
		func() error { _, err := c.GetChangeEditMessage(ctx, "999"); return err },
	}
	for i, fn := range httpErrCalls {
		if err := fn(); err == nil {
			t.Fatalf("httpErrCalls[%d] returned nil, want error", i)
		}
	}

	// Verify GetCommitMessage falls back to /revisions/current/commit on 404 (Gerrit 3.6).
	srv36 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/a/changes/12345/message" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Path == "/a/changes/12345/revisions/current/commit" {
			_, _ = w.Write([]byte(")]}'\n" + `{"subject":"fallback subject","message":"fallback subject\n\nbody"}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv36.Close()
	c36 := NewClientWith(srv36.URL, "Basic x", nil)
	cm, err := c36.GetCommitMessage(ctx, "12345")
	if err != nil || cm.Subject != "fallback subject" || !strings.Contains(cm.FullMessage, "body") {
		t.Fatalf("GetCommitMessage fallback got %+v, err=%v", cm, err)
	}
}
