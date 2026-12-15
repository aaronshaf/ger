package gerrit

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	neturl "net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aaronshaf/ger/internal/apperr"
	"github.com/aaronshaf/ger/internal/config"
)

func TestClientInvalidChangeIDAllMethodsCov90(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	c := NewClientWith(srv.URL, "Basic x", nil)
	ctx := context.Background()
	const badID = "not-valid"

	cases := []struct {
		name string
		call func() error
	}{
		{"GetChange", func() error { _, err := c.GetChange(ctx, badID); return err }},
		{"GetChangeDetail", func() error { _, err := c.GetChangeDetail(ctx, badID); return err }},
		{"PostReviewToRevision", func() error { return c.PostReviewToRevision(ctx, badID, "current", ReviewInput{}) }},
		{"AbandonChange", func() error { return c.AbandonChange(ctx, badID, "msg") }},
		{"RestoreChange", func() error { _, err := c.RestoreChange(ctx, badID, "msg"); return err }},
		{"SetReady", func() error { return c.SetReady(ctx, badID, "msg") }},
		{"SetWIP", func() error { return c.SetWIP(ctx, badID, "msg") }},
		{"RebaseChange", func() error { _, err := c.RebaseChange(ctx, badID, RebaseOptions{}); return err }},
		{"SubmitChange", func() error { _, err := c.SubmitChange(ctx, badID); return err }},
		{"GetRevision", func() error { _, err := c.GetRevision(ctx, badID, "current"); return err }},
		{"GetFilesWithBase", func() error { _, err := c.GetFilesWithBase(ctx, badID, "current", ""); return err }},
		{"GetFileDiff", func() error { _, err := c.GetFileDiff(ctx, badID, "a.go", "current", ""); return err }},
		{"GetPatch", func() error { _, err := c.GetPatch(ctx, badID, "current"); return err }},
		{"GetAllComments", func() error { _, err := c.GetAllComments(ctx, badID); return err }},
		{"GetRevisionComments", func() error { _, err := c.GetRevisionComments(ctx, badID, "current"); return err }},
		{"GetRobotComments", func() error { _, err := c.GetRobotComments(ctx, badID); return err }},
		{"GetPortedComments", func() error { _, err := c.GetPortedComments(ctx, badID, "current"); return err }},
		{"GetDrafts", func() error { _, err := c.GetDrafts(ctx, badID); return err }},
		{"CreateDraft", func() error {
			_, err := c.CreateDraft(ctx, badID, "current", DraftInput{Path: "a.go", Message: "hi"})
			return err
		}},
		{"DeleteDraft", func() error { return c.DeleteDraft(ctx, badID, "current", "draft1") }},
		{"GetFileContent", func() error { _, err := c.GetFileContent(ctx, badID, "current", "a.go", 0); return err }},
		{"GetMergeable", func() error { _, err := c.GetMergeable(ctx, badID, "current"); return err }},
		{"RevertChange", func() error { _, err := c.RevertChange(ctx, badID, RevertInput{}); return err }},
		{"MoveChange", func() error {
			_, err := c.MoveChange(ctx, badID, MoveInput{DestinationBranch: "main"})
			return err
		}},
		{"CherryPickRevision", func() error {
			_, err := c.CherryPickRevision(ctx, badID, "current", CherryPickInput{Destination: "main"})
			return err
		}},
		{"SetPrivate", func() error { return c.SetPrivate(ctx, badID, "msg") }},
		{"UnsetPrivate", func() error { return c.UnsetPrivate(ctx, badID, "msg") }},
		{"GetAttentionSet", func() error { _, err := c.GetAttentionSet(ctx, badID); return err }},
		{"AddToAttentionSet", func() error {
			_, err := c.AddToAttentionSet(ctx, badID, AttentionInput{User: "101", Reason: "review"})
			return err
		}},
		{"RemoveFromAttentionSet", func() error {
			return c.RemoveFromAttentionSet(ctx, badID, "101", AttentionRemoveInput{Reason: "done"})
		}},
		{"GetRelatedChanges", func() error { _, err := c.GetRelatedChanges(ctx, badID, "current"); return err }},
		{"GetSubmittedTogether", func() error { _, err := c.GetSubmittedTogether(ctx, badID); return err }},
		{"GetHashtags", func() error { _, err := c.GetHashtags(ctx, badID); return err }},
		{"SetHashtags", func() error { _, err := c.SetHashtags(ctx, badID, HashtagsInput{Add: []string{"t"}}); return err }},
		{"GetMessages", func() error { _, err := c.GetMessages(ctx, badID); return err }},
		{"GetReviewers", func() error { _, err := c.GetReviewers(ctx, badID); return err }},
		{"AddReviewer", func() error { _, err := c.AddReviewer(ctx, badID, ReviewerInput{Reviewer: "alice"}); return err }},
		{"RemoveReviewer", func() error { return c.RemoveReviewer(ctx, badID, "101", "NONE") }},
		{"GetTopic", func() error { _, err := c.GetTopic(ctx, badID); return err }},
		{"SetTopic", func() error { _, err := c.SetTopic(ctx, badID, "topic"); return err }},
		{"DeleteTopic", func() error { return c.DeleteTopic(ctx, badID) }},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.call()
			assertErrKind(t, err, apperr.KindValidation)
		})
	}
	if hits.Load() != 0 {
		t.Errorf("expected 0 HTTP calls for invalid changeID, got %d", hits.Load())
	}
}

func TestClientHTTP500AllMethodsCov90(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "internal server error", http.StatusInternalServerError)
	}))
	defer srv.Close()

	c := NewClientWith(srv.URL, "Basic x", nil)
	c.retryBase = time.Millisecond
	c.sleep = func(context.Context, time.Duration) error { return nil }
	ctx := context.Background()
	const id = "12345"

	cases := []struct {
		name string
		call func() error
	}{
		{"TestConnection", func() error { _, err := c.TestConnection(ctx); return err }},
		{"ServerVersion", func() error { _, err := c.ServerVersion(ctx); return err }},
		{"DownloadCommitMsgHook", func() error { _, err := c.DownloadCommitMsgHook(ctx); return err }},
		{"ListProjects", func() error { _, err := c.ListProjects(ctx, "demo"); return err }},
		{"ListChangesWithLimit", func() error { _, err := c.ListChangesWithLimit(ctx, "is:open", 10); return err }},
		{"ListGroups", func() error { _, err := c.ListGroups(ctx, ListGroupsOptions{Owned: true}); return err }},
		{"GetGroupDetail", func() error { _, err := c.GetGroupDetail(ctx, "grp1"); return err }},
		{"GetGroupMembers", func() error { _, err := c.GetGroupMembers(ctx, "grp1"); return err }},
		{"FetchMergedChanges", func() error {
			_, _, err := c.FetchMergedChanges(ctx, MergedChangesOptions{After: "2026-01-01"})
			return err
		}},
		{"GetChange", func() error { _, err := c.GetChange(ctx, id); return err }},
		{"GetChangeDetail", func() error { _, err := c.GetChangeDetail(ctx, id); return err }},
		{"PostReviewToRevision", func() error { return c.PostReviewToRevision(ctx, id, "current", ReviewInput{}) }},
		{"AbandonChange", func() error { return c.AbandonChange(ctx, id, "msg") }},
		{"RestoreChange", func() error { _, err := c.RestoreChange(ctx, id, "msg"); return err }},
		{"SetReady", func() error { return c.SetReady(ctx, id, "msg") }},
		{"SetWIP", func() error { return c.SetWIP(ctx, id, "msg") }},
		{"RebaseChange", func() error { _, err := c.RebaseChange(ctx, id, RebaseOptions{}); return err }},
		{"SubmitChange", func() error { _, err := c.SubmitChange(ctx, id); return err }},
		{"GetRevision", func() error { _, err := c.GetRevision(ctx, id, "current"); return err }},
		{"GetFilesWithBase", func() error { _, err := c.GetFilesWithBase(ctx, id, "current", ""); return err }},
		{"GetFileDiff", func() error { _, err := c.GetFileDiff(ctx, id, "a.go", "current", ""); return err }},
		{"GetPatch", func() error { _, err := c.GetPatch(ctx, id, "current"); return err }},
		{"GetAllComments", func() error { _, err := c.GetAllComments(ctx, id); return err }},
		{"GetRevisionComments", func() error { _, err := c.GetRevisionComments(ctx, id, "current"); return err }},
		{"GetRobotComments", func() error { _, err := c.GetRobotComments(ctx, id); return err }},
		{"GetPortedComments", func() error { _, err := c.GetPortedComments(ctx, id, "current"); return err }},
		{"GetDrafts", func() error { _, err := c.GetDrafts(ctx, id); return err }},
		{"CreateDraft", func() error {
			_, err := c.CreateDraft(ctx, id, "current", DraftInput{Path: "a.go", Message: "hi"})
			return err
		}},
		{"DeleteDraft", func() error { return c.DeleteDraft(ctx, id, "current", "draft1") }},
		{"GetFileContent", func() error { _, err := c.GetFileContent(ctx, id, "current", "a.go", 0); return err }},
		{"GetMergeable", func() error { _, err := c.GetMergeable(ctx, id, "current"); return err }},
		{"RevertChange", func() error { _, err := c.RevertChange(ctx, id, RevertInput{}); return err }},
		{"MoveChange", func() error { _, err := c.MoveChange(ctx, id, MoveInput{DestinationBranch: "main"}); return err }},
		{"CherryPickRevision", func() error {
			_, err := c.CherryPickRevision(ctx, id, "current", CherryPickInput{Destination: "main"})
			return err
		}},
		{"SetPrivate", func() error { return c.SetPrivate(ctx, id, "msg") }},
		{"UnsetPrivate", func() error { return c.UnsetPrivate(ctx, id, "msg") }},
		{"GetAttentionSet", func() error { _, err := c.GetAttentionSet(ctx, id); return err }},
		{"AddToAttentionSet", func() error {
			_, err := c.AddToAttentionSet(ctx, id, AttentionInput{User: "101", Reason: "review"})
			return err
		}},
		{"RemoveFromAttentionSet", func() error {
			return c.RemoveFromAttentionSet(ctx, id, "101", AttentionRemoveInput{Reason: "done"})
		}},
		{"GetRelatedChanges", func() error { _, err := c.GetRelatedChanges(ctx, id, "current"); return err }},
		{"GetSubmittedTogether", func() error { _, err := c.GetSubmittedTogether(ctx, id); return err }},
		{"GetHashtags", func() error { _, err := c.GetHashtags(ctx, id); return err }},
		{"SetHashtags", func() error { _, err := c.SetHashtags(ctx, id, HashtagsInput{Add: []string{"t"}}); return err }},
		{"GetMessages", func() error { _, err := c.GetMessages(ctx, id); return err }},
		{"GetReviewers", func() error { _, err := c.GetReviewers(ctx, id); return err }},
		{"AddReviewer", func() error { _, err := c.AddReviewer(ctx, id, ReviewerInput{Reviewer: "alice"}); return err }},
		{"RemoveReviewer", func() error { return c.RemoveReviewer(ctx, id, "101", "NONE") }},
		{"GetTopic", func() error { _, err := c.GetTopic(ctx, id); return err }},
		{"SetTopic", func() error { _, err := c.SetTopic(ctx, id, "topic"); return err }},
		{"DeleteTopic", func() error { return c.DeleteTopic(ctx, id) }},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.call()
			assertErrKind(t, err, apperr.KindNetwork)
			ae, _ := apperr.As(err)
			if ae.StatusCode != http.StatusInternalServerError {
				t.Errorf("StatusCode = %d, want 500", ae.StatusCode)
			}
		})
	}
}

func TestGetAttentionSetEdgeCasesCov90(t *testing.T) {
	ctx := context.Background()

	t.Run("empty body", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()
		c := NewClientWith(srv.URL, "Basic x", nil)
		got, err := c.GetAttentionSet(ctx, "123")
		if err != nil || len(got) != 0 {
			t.Fatalf("got=%v err=%v", got, err)
		}
	})

	t.Run("null body", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(")]}'\nnull"))
		}))
		defer srv.Close()
		c := NewClientWith(srv.URL, "Basic x", nil)
		got, err := c.GetAttentionSet(ctx, "123")
		if err != nil || len(got) != 0 {
			t.Fatalf("got=%v err=%v", got, err)
		}
	})

	t.Run("json object map", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`)]}'` + "\n" + `{"101":{"account":{"_account_id":101,"name":"Alice"},"reason":"review"}}`))
		}))
		defer srv.Close()
		c := NewClientWith(srv.URL, "Basic x", nil)
		got, err := c.GetAttentionSet(ctx, "123")
		if err != nil || len(got) != 1 || got["101"].Reason != "review" {
			t.Fatalf("got=%+v err=%v", got, err)
		}
	})

	t.Run("array key fallbacks", func(t *testing.T) {
		payload := `)]}'` + "\n" + `[
			{"account":{"_account_id":42},"reason":"id"},
			{"account":{"username":"jdoe"},"reason":"user"},
			{"account":{"email":"e@example.com"},"reason":"email"},
			{"account":{"name":"NoID"},"reason":"index"}
		]`
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(payload))
		}))
		defer srv.Close()
		c := NewClientWith(srv.URL, "Basic x", nil)
		got, err := c.GetAttentionSet(ctx, "123")
		if err != nil {
			t.Fatalf("err=%v", err)
		}
		if got["42"].Reason != "id" || got["jdoe"].Reason != "user" || got["e@example.com"].Reason != "email" || got["3"].Reason != "index" {
			t.Fatalf("unexpected keys/entries: %+v", got)
		}
	})

	t.Run("malformed array and object json", func(t *testing.T) {
		for _, body := range []string{")]}'\n[bad", ")]}'\n{\"101\":bad}"} {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(body))
			}))
			c := NewClientWith(srv.URL, "Basic x", nil)
			_, err := c.GetAttentionSet(ctx, "123")
			srv.Close()
			assertErrKind(t, err, apperr.KindNetwork)
		}
	})
}

func TestGetSubmittedTogetherEdgeCasesCov90(t *testing.T) {
	ctx := context.Background()

	t.Run("HTTP 500 does not fallback", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			http.Error(w, "boom", http.StatusInternalServerError)
		}))
		defer srv.Close()
		c := NewClientWith(srv.URL, "Basic x", nil)
		_, err := c.GetSubmittedTogether(ctx, "123")
		assertErrKind(t, err, apperr.KindNetwork)
		if calls.Load() != 1 {
			t.Errorf("expected 1 call without fallback, got %d", calls.Load())
		}
	})

	t.Run("HTTP 400 falls back to array", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if calls.Add(1) == 1 {
				http.Error(w, "unknown option", http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(`)]}'` + "\n" + `[{"_number":10,"subject":"first"}]`))
		}))
		defer srv.Close()
		c := NewClientWith(srv.URL, "Basic x", nil)
		got, err := c.GetSubmittedTogether(ctx, "123")
		if err != nil {
			t.Fatalf("err=%v", err)
		}
		if calls.Load() != 2 || len(got.Changes) != 1 || got.Changes[0].Number != 10 {
			t.Fatalf("calls=%d got=%+v", calls.Load(), got)
		}
	})

	t.Run("HTTP 400 fallback failure", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if calls.Add(1) == 1 {
				http.Error(w, "unknown option", http.StatusBadRequest)
				return
			}
			http.Error(w, "still failing", http.StatusBadGateway)
		}))
		defer srv.Close()
		c := NewClientWith(srv.URL, "Basic x", nil)
		c.retries = 0
		_, err := c.GetSubmittedTogether(ctx, "123")
		assertErrKind(t, err, apperr.KindNetwork)
		if calls.Load() != 2 {
			t.Errorf("expected 2 calls, got %d", calls.Load())
		}
	})

	t.Run("null and empty response", func(t *testing.T) {
		for _, body := range []string{")]}'\nnull", ""} {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(body))
			}))
			c := NewClientWith(srv.URL, "Basic x", nil)
			got, err := c.GetSubmittedTogether(ctx, "123")
			srv.Close()
			if err != nil || len(got.Changes) != 0 {
				t.Fatalf("body=%q got=%+v err=%v", body, got, err)
			}
		}
	})

	t.Run("malformed json variants", func(t *testing.T) {
		for _, body := range []string{")]}'\n[bad", ")]}'\n{\"changes\":\"wrong\"}", ")]}'\n{bad"} {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(body))
			}))
			c := NewClientWith(srv.URL, "Basic x", nil)
			_, err := c.GetSubmittedTogether(ctx, "123")
			srv.Close()
			assertErrKind(t, err, apperr.KindNetwork)
		}
	})
}

func TestGetChangeDetailFallbackAndErrorsCov90(t *testing.T) {
	ctx := context.Background()

	t.Run("HTTP 500 does not fallback", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			http.Error(w, "err", http.StatusInternalServerError)
		}))
		defer srv.Close()
		c := NewClientWith(srv.URL, "Basic x", nil)
		_, err := c.GetChangeDetail(ctx, "123")
		assertErrKind(t, err, apperr.KindNetwork)
		if calls.Load() != 1 {
			t.Errorf("calls = %d, want 1", calls.Load())
		}
	})

	t.Run("HTTP 400 fallback succeeds", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := calls.Add(1)
			if n == 1 {
				if !strings.Contains(r.URL.RawQuery, "SUBMIT_REQUIREMENTS") {
					t.Errorf("first request missing SUBMIT_REQUIREMENTS: %s", r.URL.RawQuery)
				}
				http.Error(w, "unsupported option", http.StatusBadRequest)
				return
			}
			if strings.Contains(r.URL.RawQuery, "SUBMIT_REQUIREMENTS") {
				t.Errorf("fallback request still has SUBMIT_REQUIREMENTS: %s", r.URL.RawQuery)
			}
			_, _ = w.Write([]byte(`)]}'` + "\n" + `{"_number":123,"subject":"ok"}`))
		}))
		defer srv.Close()
		c := NewClientWith(srv.URL, "Basic x", nil)
		ch, err := c.GetChangeDetail(ctx, "123")
		if err != nil || ch.Number != 123 {
			t.Fatalf("ch=%+v err=%v", ch, err)
		}
		if calls.Load() != 2 {
			t.Errorf("calls = %d, want 2", calls.Load())
		}
	})

	t.Run("HTTP 400 fallback fails", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			http.Error(w, "bad request", http.StatusBadRequest)
		}))
		defer srv.Close()
		c := NewClientWith(srv.URL, "Basic x", nil)
		_, err := c.GetChangeDetail(ctx, "123")
		assertErrKind(t, err, apperr.KindValidation)
		if calls.Load() != 2 {
			t.Errorf("calls = %d, want 2", calls.Load())
		}
	})
}

func TestGetFileContentAndGetPatchEdgeCasesCov90(t *testing.T) {
	ctx := context.Background()

	t.Run("empty content returns empty slice", func(t *testing.T) {
		var gotQuery string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotQuery = r.URL.RawQuery
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()
		c := NewClientWith(srv.URL, "Basic x", nil)
		b, err := c.GetFileContent(ctx, "123", "", "a.go", 1)
		if err != nil || len(b) != 0 {
			t.Fatalf("b=%q err=%v", b, err)
		}
		if gotQuery != "parent=1" {
			t.Errorf("query = %q, want parent=1", gotQuery)
		}
	})

	t.Run("corrupt base64 file content", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("!!!not-valid-base64!!!"))
		}))
		defer srv.Close()
		c := NewClientWith(srv.URL, "Basic x", nil)
		_, err := c.GetFileContent(ctx, "123", "current", "a.go", 0)
		assertErrKind(t, err, apperr.KindNetwork)
	})

	t.Run("valid base64 file content", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(base64.StdEncoding.EncodeToString([]byte("hello world"))))
		}))
		defer srv.Close()
		c := NewClientWith(srv.URL, "Basic x", nil)
		b, err := c.GetFileContent(ctx, "123", "2", "a.go", 0)
		if err != nil || string(b) != "hello world" {
			t.Fatalf("b=%q err=%v", b, err)
		}
	})

	t.Run("corrupt base64 patch", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("%%%bad-base64%%%"))
		}))
		defer srv.Close()
		c := NewClientWith(srv.URL, "Basic x", nil)
		_, err := c.GetPatch(ctx, "123", "")
		assertErrKind(t, err, apperr.KindNetwork)
	})
}

func TestGetRevisionEdgeCasesCov90(t *testing.T) {
	ctx := context.Background()

	makeClient := func(ch ChangeInfo) *Client {
		raw, _ := json.Marshal(ch)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(")]}'\n" + string(raw)))
		}))
		t.Cleanup(srv.Close)
		return NewClientWith(srv.URL, "Basic x", nil)
	}

	t.Run("missing current revision", func(t *testing.T) {
		c := makeClient(ChangeInfo{Number: 1, CurrentRevision: ""})
		_, err := c.GetRevision(ctx, "1", "")
		assertErrKind(t, err, apperr.KindNotFound)
	})

	t.Run("current revision key absent from map", func(t *testing.T) {
		c := makeClient(ChangeInfo{Number: 1, CurrentRevision: "deadbeef", Revisions: map[string]*RevisionInfo{}})
		_, err := c.GetRevision(ctx, "1", "current")
		assertErrKind(t, err, apperr.KindNotFound)
	})

	t.Run("SHA, numeric, current, and unknown lookup", func(t *testing.T) {
		c := makeClient(ChangeInfo{
			Number:          1,
			CurrentRevision: "sha222",
			Revisions: map[string]*RevisionInfo{
				"sha111": {Number: 1, Ref: "refs/changes/01/1/1"},
				"sha222": {Number: 2, Ref: "refs/changes/01/1/2"},
			},
		})
		rev, err := c.GetRevision(ctx, "1", "current")
		if err != nil || rev.Number != 2 {
			t.Fatalf("current: rev=%+v err=%v", rev, err)
		}
		rev, err = c.GetRevision(ctx, "1", "sha111")
		if err != nil || rev.Number != 1 {
			t.Fatalf("SHA lookup: rev=%+v err=%v", rev, err)
		}
		rev, err = c.GetRevision(ctx, "1", "2")
		if err != nil || rev.Ref != "refs/changes/01/1/2" {
			t.Fatalf("numeric lookup: rev=%+v err=%v", rev, err)
		}
		_, err = c.GetRevision(ctx, "1", "99")
		assertErrKind(t, err, apperr.KindNotFound)
		_, err = c.GetRevision(ctx, "1", "unknownsha")
		assertErrKind(t, err, apperr.KindNotFound)
	})
}

func TestFetchMergedChangesPaginationAndOptionsCov90(t *testing.T) {
	ctx := context.Background()

	t.Run("multi-page pagination capped true and query options", func(t *testing.T) {
		var queries []string
		var pageCalls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			queries = append(queries, r.URL.RawQuery)
			n := pageCalls.Add(1)
			var page []ChangeInfo
			if n == 1 {
				page = []ChangeInfo{
					{Number: 1, MoreChanges: false},
					{Number: 2, MoreChanges: true},
				}
			} else {
				page = []ChangeInfo{
					{Number: 3, MoreChanges: true},
				}
			}
			raw, _ := json.Marshal(page)
			_, _ = w.Write([]byte(")]}'\n" + string(raw)))
		}))
		defer srv.Close()

		c := NewClientWith(srv.URL, "Basic x", nil)
		got, capped, err := c.FetchMergedChanges(ctx, MergedChangesOptions{
			After:      "2026-01-01",
			Before:     "2026-02-01",
			Repo:       "org/repo",
			MaxResults: 3,
		})
		if err != nil {
			t.Fatalf("err=%v", err)
		}
		if !capped || len(got) != 3 {
			t.Fatalf("len=%d capped=%v, want 3, true", len(got), capped)
		}
		if pageCalls.Load() != 2 {
			t.Fatalf("calls=%d, want 2", pageCalls.Load())
		}
		q0, _ := neturl.QueryUnescape(queries[0])
		if !strings.Contains(q0, "after:2026-01-01") || !strings.Contains(q0, "before:2026-02-01") || !strings.Contains(q0, "project:org/repo") {
			t.Errorf("query 0 missing options: %q", q0)
		}
		if !strings.Contains(queries[1], "S=2") {
			t.Errorf("query 1 missing S=2 offset: %q", queries[1])
		}
	})

	t.Run("empty page after MoreChanges true", func(t *testing.T) {
		var pageCalls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if pageCalls.Add(1) == 1 {
				_, _ = w.Write([]byte(`)]}'` + "\n" + `[{"_number":1,"_more_changes":true}]`))
				return
			}
			_, _ = w.Write([]byte(")]}'\n[]"))
		}))
		defer srv.Close()

		c := NewClientWith(srv.URL, "Basic x", nil)
		got, capped, err := c.FetchMergedChanges(ctx, MergedChangesOptions{After: "2026-01-01", MaxResults: 0})
		if err != nil {
			t.Fatalf("err=%v", err)
		}
		if capped || len(got) != 1 || pageCalls.Load() != 2 {
			t.Fatalf("got=%d capped=%v calls=%d", len(got), capped, pageCalls.Load())
		}
	})

	t.Run("truncates when server exceeds limit", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`)]}'` + "\n" + `[{"_number":1},{"_number":2},{"_number":3,"_more_changes":true}]`))
		}))
		defer srv.Close()

		c := NewClientWith(srv.URL, "Basic x", nil)
		got, capped, err := c.FetchMergedChanges(ctx, MergedChangesOptions{After: "2026-01-01", MaxResults: 2})
		if err != nil {
			t.Fatalf("err=%v", err)
		}
		if !capped || len(got) != 2 {
			t.Fatalf("len=%d capped=%v, want 2, true", len(got), capped)
		}
	})
}

func TestResolveBatchEntriesEdgeCasesCov90(t *testing.T) {
	parentIdx := map[string]CommentInfo{
		"c1": {ID: "c1", Path: "a.go", Line: 10, PatchSet: 1},
		"c0": {ID: "c0", Path: "a.go", Line: 5, PatchSet: 0},
		"np": {ID: "np", Path: "", Line: 5, PatchSet: 1},
	}

	errCases := []struct {
		name    string
		entries []BatchEntry
		want    apperr.Kind
	}{
		{"empty entries", nil, apperr.KindValidation},
		{"empty message", []BatchEntry{{File: "a.go", Message: "   "}}, apperr.KindValidation},
		{"invalid side", []BatchEntry{{File: "a.go", Message: "ok", Side: "BOTH"}}, apperr.KindValidation},
		{"negative line", []BatchEntry{{File: "a.go", Message: "ok", Line: -1}}, apperr.KindValidation},
		{"negative patch_set", []BatchEntry{{File: "a.go", Message: "ok", PatchSet: -2}}, apperr.KindValidation},
		{"missing file without in_reply_to", []BatchEntry{{Message: "ok"}}, apperr.KindValidation},
		{"missing in_reply_to IDs", []BatchEntry{
			{InReplyTo: "missing1", Message: "ok"},
			{InReplyTo: "missing2", Message: "ok2"},
		}, apperr.KindNotFound},
		{"in_reply_to parent missing path", []BatchEntry{{InReplyTo: "np", Message: "ok"}}, apperr.KindValidation},
	}
	for _, tc := range errCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ResolveBatchEntries(tc.entries, parentIdx, "", 2)
			assertErrKind(t, err, tc.want)
		})
	}

	t.Run("topMessage attaches to current revision batch when present", func(t *testing.T) {
		batches, err := ResolveBatchEntries([]BatchEntry{
			{Path: "b.go", Line: 3, Message: "on ps1", PatchSet: 1},
			{File: "a.go", Line: 7, Message: "on current"},
			{InReplyTo: "c0", Message: "reply with ps0 coalesced"},
		}, parentIdx, "  overall review  ", 3)
		if err != nil {
			t.Fatalf("err=%v", err)
		}
		if len(batches) != 2 {
			t.Fatalf("len(batches)=%d, want 2", len(batches))
		}
		if batches[0].Revision != "1" || batches[0].Review.Message != "" {
			t.Errorf("batch[0] unexpected: %+v", batches[0])
		}
		if batches[1].Revision != "3" || batches[1].Review.Message != "overall review" {
			t.Errorf("batch[1] unexpected: %+v", batches[1])
		}
		if len(batches[1].Entries) != 2 {
			t.Errorf("expected coalesced current entries = 2, got %d", len(batches[1].Entries))
		}
	})

	t.Run("topMessage attaches to last batch when current missing and sorting numeric + current", func(t *testing.T) {
		batches, err := ResolveBatchEntries([]BatchEntry{
			{File: "c.go", Message: "on current"},
			{File: "a.go", Message: "on ps10", PatchSet: 10},
			{File: "b.go", Message: "on ps2", PatchSet: 2},
			{InReplyTo: "c1", Message: "override ps5", PatchSet: 5},
		}, parentIdx, "final msg", 0)
		if err != nil {
			t.Fatalf("err=%v", err)
		}
		if len(batches) != 4 {
			t.Fatalf("len=%d, want 4", len(batches))
		}
		gotOrder := []string{batches[0].Revision, batches[1].Revision, batches[2].Revision, batches[3].Revision}
		wantOrder := []string{"2", "5", "10", "current"}
		for i := range wantOrder {
			if gotOrder[i] != wantOrder[i] {
				t.Fatalf("order = %v, want %v", gotOrder, wantOrder)
			}
		}
		if batches[3].Review.Message != "final msg" {
			t.Errorf("last batch message = %q, want %q", batches[3].Review.Message, "final msg")
		}

		// Also test when currentPatchSet > 0 is NOT present in batches -> falls back to last batch.
		batches2, err := ResolveBatchEntries([]BatchEntry{
			{File: "a.go", Message: "on ps1", PatchSet: 1},
			{File: "b.go", Message: "on ps2", PatchSet: 2},
		}, parentIdx, "fallback last", 5)
		if err != nil {
			t.Fatalf("err=%v", err)
		}
		if batches2[1].Review.Message != "fallback last" {
			t.Errorf("fallback message = %q, want %q", batches2[1].Review.Message, "fallback last")
		}
	})
}

func TestFinalizeThreadAndSortCommentsTieBreakersCov90(t *testing.T) {
	t.Run("finalizeThread tie-breakers", func(t *testing.T) {
		ts := "2026-01-01 00:00:00.000000000"
		items := []threadedComment{
			{comment: CommentInfo{ID: "id2", PatchSet: 1, Updated: ts}, depth: 1},
			{comment: CommentInfo{ID: "id1", PatchSet: 1, Updated: ts}, depth: 1},
			{comment: CommentInfo{ID: "id3", PatchSet: 2, Updated: ts, Unresolved: BoolPtr(true)}, depth: 1},
			{comment: CommentInfo{ID: "root", PatchSet: 3, Updated: ts}, depth: 0},
		}
		th := finalizeThread(items)
		wantIDs := []string{"root", "id1", "id2", "id3"}
		if len(th.Comments) != len(wantIDs) {
			t.Fatalf("len=%d, want %d", len(th.Comments), len(wantIDs))
		}
		for i, id := range wantIDs {
			if th.Comments[i].ID != id {
				t.Errorf("pos %d ID = %q, want %q", i, th.Comments[i].ID, id)
			}
		}
		if !th.Unresolved {
			t.Errorf("Unresolved = false, want true")
		}
	})

	t.Run("SortCommentsByLocation tie-breakers", func(t *testing.T) {
		comments := []CommentInfo{
			{ID: "b", Path: "b.go", Line: 1, PatchSet: 1, Updated: "2026-01-01"},
			{ID: "a-l20", Path: "a.go", Line: 20, PatchSet: 1, Updated: "2026-01-01"},
			{ID: "a-l10-p2", Path: "a.go", Line: 10, PatchSet: 2, Updated: "2026-01-01"},
			{ID: "a-l10-p1-t2", Path: "a.go", Line: 10, PatchSet: 1, Updated: "2026-01-02"},
			{ID: "a-l10-p1-t1-z", Path: "a.go", Line: 10, PatchSet: 1, Updated: "2026-01-01"},
			{ID: "a-l10-p1-t1-a", Path: "a.go", Line: 10, PatchSet: 1, Updated: "2026-01-01"},
		}
		SortCommentsByLocation(comments)
		want := []string{
			"a-l10-p1-t1-a",
			"a-l10-p1-t1-z",
			"a-l10-p1-t2",
			"a-l10-p2",
			"a-l20",
			"b",
		}
		for i, id := range want {
			if comments[i].ID != id {
				t.Errorf("idx %d = %q, want %q", i, comments[i].ID, id)
			}
		}
	})
}

func TestLabelInfoScoreAllBranchesCov90(t *testing.T) {
	intPtr := func(v int) *int { return &v }
	acct := &AccountInfo{AccountID: 1}

	cases := []struct {
		name   string
		label  *LabelInfo
		want   int
		wantOK bool
	}{
		{"nil", nil, 0, false},
		{"rejected with All", &LabelInfo{Rejected: acct, All: []ApprovalInfo{{Value: -1}}}, -1, true},
		{"rejected with Value", &LabelInfo{Rejected: acct, Value: intPtr(-1)}, -1, true},
		{"rejected default", &LabelInfo{Rejected: acct}, -2, true},
		{"approved with All", &LabelInfo{Approved: acct, All: []ApprovalInfo{{Value: 1}}}, 1, true},
		{"approved with Value", &LabelInfo{Approved: acct, Value: intPtr(1)}, 1, true},
		{"approved default", &LabelInfo{Approved: acct}, 2, true},
		{"disliked with All", &LabelInfo{Disliked: acct, All: []ApprovalInfo{{Value: -2}}}, -2, true},
		{"disliked with Value", &LabelInfo{Disliked: acct, Value: intPtr(-1)}, -1, true},
		{"disliked default", &LabelInfo{Disliked: acct}, -1, true},
		{"recommended with All", &LabelInfo{Recommended: acct, All: []ApprovalInfo{{Value: 2}}}, 2, true},
		{"recommended with Value", &LabelInfo{Recommended: acct, Value: intPtr(1)}, 1, true},
		{"recommended default", &LabelInfo{Recommended: acct}, 1, true},
		{"all negative only", &LabelInfo{All: []ApprovalInfo{{Value: -1}}}, -1, true},
		{"all positive only", &LabelInfo{All: []ApprovalInfo{{Value: 1}}}, 1, true},
		{"value only nonzero", &LabelInfo{Value: intPtr(1)}, 1, true},
		{"value zero", &LabelInfo{Value: intPtr(0)}, 0, false},
		{"empty", &LabelInfo{}, 0, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := tc.label.Score()
			if got != tc.want || ok != tc.wantOK {
				t.Errorf("Score() = (%d, %v), want (%d, %v)", got, ok, tc.want, tc.wantOK)
			}
		})
	}
}

func TestExtractDiffContextAndChangeIDHelpersCov90(t *testing.T) {
	if got := ExtractDiffContext(nil, 1, "REVISION", 2); got != nil {
		t.Errorf("nil diff: got %+v, want nil", got)
	}
	diff := &FileDiffContent{
		Content: []DiffContentSection{
			{AB: []string{"line1", "line2"}},
			{Skip: 5},
			{A: []string{"old8"}, B: []string{"new8"}},
			{AB: []string{"line9", "line10"}},
		},
	}
	if got := ExtractDiffContext(diff, 0, "REVISION", 2); got != nil {
		t.Errorf("targetLine<=0: got %+v, want nil", got)
	}
	if got := ExtractDiffContext(diff, 5, "REVISION", 2); got != nil {
		t.Errorf("Skip line: got %+v, want nil", got)
	}
	if got := ExtractDiffContext(diff, 999, "REVISION", 2); got != nil {
		t.Errorf("missing line: got %+v, want nil", got)
	}

	revCtx := ExtractDiffContext(diff, 8, "REVISION", 0)
	if revCtx == nil || revCtx.Line != "new8" || len(revCtx.Before) != 2 || len(revCtx.After) != 2 {
		t.Fatalf("REVISION ctx = %+v", revCtx)
	}
	parentCtx := ExtractDiffContext(diff, 8, "PARENT", 1)
	if parentCtx == nil || parentCtx.Line != "old8" || len(parentCtx.Before) != 1 || len(parentCtx.After) != 1 {
		t.Fatalf("PARENT ctx = %+v", parentCtx)
	}

	// ExtractChangeNumber edge cases.
	urlCases := []struct {
		in, want string
	}{
		{"https://[::1", "https://[::1"},
		{"https://example.com/foo/bar", "https://example.com/foo/bar"},
		{"https://gerrit.example.com/#/c/+/12345", "12345"},
		{"https://gerrit.example.com/c/+/67890", "67890"},
		{"https://gerrit.example.com/#/c/my/proj/+/42", "42"},
	}
	for _, tc := range urlCases {
		if got := ExtractChangeNumber(tc.in); got != tc.want {
			t.Errorf("ExtractChangeNumber(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	// effectivePort cases.
	portCases := []struct {
		rawURL string
		want   string
	}{
		{"http://gerrit.example.com/a", "80"},
		{"https://gerrit.example.com/a", "443"},
		{"ftp://gerrit.example.com/a", ""},
		{"https://gerrit.example.com:8443/a", "8443"},
		{"http://gerrit.example.com:8080/a", "8080"},
	}
	for _, tc := range portCases {
		u, err := neturl.Parse(tc.rawURL)
		if err != nil {
			t.Fatal(err)
		}
		if got := effectivePort(u); got != tc.want {
			t.Errorf("effectivePort(%q) = %q, want %q", tc.rawURL, got, tc.want)
		}
	}

	// sleepContext normal completion and cancellation.
	if err := sleepContext(context.Background(), time.Millisecond); err != nil {
		t.Errorf("sleepContext normal = %v, want nil", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := sleepContext(ctx, time.Second); err != context.Canceled {
		t.Errorf("sleepContext canceled = %v, want context.Canceled", err)
	}
}

func TestClientMiscCoverageGapsCov90(t *testing.T) {
	ctx := context.Background()

	// NewClient invalid config returns error.
	if _, err := NewClient(&config.Config{}, "ger/test"); err == nil {
		t.Error("expected NewClient with empty config to fail")
	}

	// GetTopic 404 returns empty string without error, while non-404 returns error.
	t.Run("GetTopic 404 vs 403", func(t *testing.T) {
		var code atomic.Int32
		code.Store(http.StatusNotFound)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(int(code.Load()))
		}))
		defer srv.Close()
		c := NewClientWith(srv.URL, "Basic x", nil)
		topic, err := c.GetTopic(ctx, "123")
		if err != nil || topic != "" {
			t.Fatalf("404: topic=%q err=%v", topic, err)
		}
		code.Store(http.StatusForbidden)
		_, err = c.GetTopic(ctx, "123")
		assertErrKind(t, err, apperr.KindAuth)
	})

	// ListGroups with all options and ID fallback sorting.
	t.Run("ListGroups options and ID sort", func(t *testing.T) {
		var gotQuery string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotQuery = r.URL.RawQuery
			_, _ = w.Write([]byte(`)]}'` + "\n" + `{"":{"id":"g2"},"Alpha":{"id":"g1","name":"Alpha"}}`))
		}))
		defer srv.Close()
		c := NewClientWith(srv.URL, "Basic x", nil)
		groups, err := c.ListGroups(ctx, ListGroupsOptions{
			Owned:   true,
			Project: "proj",
			User:    "alice",
			Pattern: "Al.*",
			Limit:   10,
			Skip:    5,
		})
		if err != nil || len(groups) != 2 {
			t.Fatalf("groups=%+v err=%v", groups, err)
		}
		for _, want := range []string{"owned", "p=proj", "user=alice", "r=Al.%2A", "n=10", "S=5"} {
			if !strings.Contains(gotQuery, want) {
				t.Errorf("query %q missing %q", gotQuery, want)
			}
		}
	})

	// GetGroupMembers and GetMessages success paths.
	t.Run("GetGroupMembers and GetMessages", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/members/") {
				_, _ = w.Write([]byte(`)]}'` + "\n" + `[{"_account_id":7,"name":"Bob"}]`))
				return
			}
			_, _ = w.Write([]byte(`)]}'` + "\n" + `{"messages":[{"id":"m1","message":"hi"},{"id":"m2","message":"noise","tag":"autogenerated:gerrit:merged"}]}`))
		}))
		defer srv.Close()
		c := NewClientWith(srv.URL, "Basic x", nil)
		members, err := c.GetGroupMembers(ctx, "g1")
		if err != nil || len(members) != 1 || members[0].Name != "Bob" {
			t.Fatalf("members=%+v err=%v", members, err)
		}
		msgs, err := c.GetMessages(ctx, "123")
		if err != nil || len(msgs) != 1 || msgs[0].ID != "m1" {
			t.Fatalf("msgs=%+v err=%v", msgs, err)
		}
	})

	// BuildCommentThreads cycle handling.
	t.Run("BuildCommentThreads cycle", func(t *testing.T) {
		threads := BuildCommentThreads([]CommentInfo{
			{ID: "a", InReplyTo: "b", Updated: "2026-01-01"},
			{ID: "b", InReplyTo: "a", Updated: "2026-01-02"},
		})
		if len(threads) != 1 || len(threads[0].Comments) != 2 {
			t.Fatalf("cycle threads = %+v", threads)
		}
	})

	// doJSON marshal error when payload contains unmarshalable value (e.g. func).
	t.Run("doJSON marshal error", func(t *testing.T) {
		c := NewClientWith("https://gerrit.example.com", "Basic x", nil)
		err := c.doJSON(ctx, http.MethodPost, "/a/test", func() {}, nil)
		assertErrKind(t, err, apperr.KindInternal)
	})

	// CurrentPatchSetNumber nil and missing key branches.
	var nilCh *ChangeInfo
	if nilCh.CurrentPatchSetNumber() != 0 {
		t.Error("expected 0 for nil ChangeInfo")
	}
	ch := &ChangeInfo{CurrentRevision: "missing", Revisions: map[string]*RevisionInfo{}}
	if ch.CurrentPatchSetNumber() != 0 {
		t.Error("expected 0 for missing revision")
	}
}
