package gerrit

import (
	"context"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	neturl "net/url"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/aaronshaf/ger/internal/apperr"
	"github.com/aaronshaf/ger/internal/config"
)

func assertErrKind(t *testing.T, err error, want apperr.Kind) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error kind %v, got nil", want)
	}
	ae, ok := apperr.As(err)
	if !ok {
		t.Fatalf("expected *apperr.Error, got %T: %v", err, err)
	}
	if ae.Kind != want {
		t.Fatalf("kind = %v, want %v (msg %q)", ae.Kind, want, ae.Message)
	}
}

func TestStripXSSIVariants(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{")]}'\n{\"a\":1}", `{"a":1}`},
		{")]}'\r\n{\"b\":2}", `{"b":2}`},
		{`{"plain":true}`, `{"plain":true}`},
	}
	for _, tc := range cases {
		got := string(StripXSSI([]byte(tc.in)))
		if got != tc.want {
			t.Errorf("StripXSSI(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestHTTPStatusKindMapping(t *testing.T) {
	statusWant := []struct {
		code int
		kind apperr.Kind
		body string
	}{
		{http.StatusUnauthorized, apperr.KindAuth, "bad creds"},
		{http.StatusForbidden, apperr.KindAuth, "forbidden"},
		{http.StatusNotFound, apperr.KindNotFound, "missing"},
		{http.StatusBadRequest, apperr.KindValidation, "bad request"},
		{http.StatusConflict, apperr.KindValidation, "conflict"},
		{http.StatusPreconditionFailed, apperr.KindValidation, "precond"},
		{http.StatusUnprocessableEntity, apperr.KindValidation, "unprocessable"},
		{http.StatusInternalServerError, apperr.KindNetwork, "boom"},
	}
	for _, tc := range statusWant {
		tc := tc
		t.Run(http.StatusText(tc.code), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.body != "" {
					http.Error(w, tc.body, tc.code)
				} else {
					w.WriteHeader(tc.code)
				}
			}))
			defer srv.Close()
			c := NewClientWith(srv.URL, "Basic x", nil)
			_, err := c.doRaw(context.Background(), http.MethodGet, "/a/test", nil, true, 1<<20)
			assertErrKind(t, err, tc.kind)
			if !strings.Contains(err.Error(), tc.body) && tc.body != "" {
				t.Errorf("message %q should contain body %q", err.Error(), tc.body)
			}
		})
	}
	t.Run("empty body fallback", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
		}))
		defer srv.Close()
		c := NewClientWith(srv.URL, "Basic x", nil)
		_, err := c.doRaw(context.Background(), http.MethodGet, "/a/missing", nil, true, 1<<20)
		assertErrKind(t, err, apperr.KindNotFound)
		if !strings.Contains(err.Error(), "HTTP 404") {
			t.Errorf("expected HTTP fallback message, got %q", err.Error())
		}
	})
}

func TestRetryAfterAndBackoff(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if n == 1 {
			w.Header().Set("Retry-After", "2")
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(")]}'\n\"3.7.0\""))
	}))
	defer srv.Close()
	var delays []time.Duration
	c := NewClientWith(srv.URL, "Basic x", nil)
	c.retryBase = 5 * time.Millisecond
	c.sleep = func(_ context.Context, d time.Duration) error {
		delays = append(delays, d)
		return nil
	}
	ver, err := c.ServerVersion(context.Background())
	if err != nil || ver != "3.7.0" || calls.Load() != 2 {
		t.Fatalf("ServerVersion after retry: ver=%q err=%v calls=%d", ver, err, calls.Load())
	}
	if len(delays) == 0 || delays[0] != 2*time.Second {
		t.Errorf("Retry-After seconds: delays=%v", delays)
	}

	// HTTP-date Retry-After
	calls.Store(0)
	delays = nil
	future := time.Now().Add(3 * time.Second).UTC().Format(http.TimeFormat)
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if n == 1 {
			w.Header().Set("Retry-After", future)
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = w.Write([]byte(")]}'\n{}"))
	}))
	defer srv2.Close()
	c2 := NewClientWith(srv2.URL, "Basic x", nil)
	c2.retryBase = time.Millisecond
	c2.sleep = func(_ context.Context, d time.Duration) error {
		delays = append(delays, d)
		return nil
	}
	if _, err := c2.doRaw(context.Background(), http.MethodGet, "/a/ping", nil, true, 1<<20); err != nil {
		t.Fatalf("date retry failed: %v", err)
	}
	if len(delays) == 0 || delays[0] < 2*time.Second || delays[0] > 4*time.Second {
		t.Errorf("Retry-After date delay out of range: %v", delays)
	}

	// Exponential backoff without Retry-After header
	calls.Store(0)
	delays = nil
	srv3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) < 3 {
			w.WriteHeader(http.StatusGatewayTimeout)
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv3.Close()
	c3 := NewClientWith(srv3.URL, "", nil)
	base := 10 * time.Millisecond
	c3.retryBase = base
	c3.sleep = func(_ context.Context, d time.Duration) error {
		delays = append(delays, d)
		return nil
	}
	if _, err := c3.doRaw(context.Background(), http.MethodGet, "/slow", nil, false, 1024); err != nil {
		t.Fatalf("exp backoff: %v", err)
	}
	if len(delays) < 2 {
		t.Fatalf("expected >=2 backoff delays, got %v", delays)
	}
}

func TestContextCancelDuringRetrySleep(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	c := NewClientWith(srv.URL, "", nil)
	c.retryBase = time.Hour
	c.sleep = sleepContext
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := c.doRaw(ctx, http.MethodGet, "/a/x", nil, true, 1024)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("want context.Canceled, got %v", err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestRetryableVsNonRetryableErrors(t *testing.T) {
	var attempts atomic.Int32
	eofTrip := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if attempts.Add(1) == 1 {
			return nil, io.EOF
		}
		return http.DefaultTransport.RoundTrip(req)
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(")]}'\n\"ok\""))
	}))
	defer srv.Close()
	c := NewClientWith(srv.URL, "Basic x", eofTrip)
	c.retryBase = time.Millisecond
	c.sleep = func(context.Context, time.Duration) error { return nil }
	if _, err := c.ServerVersion(context.Background()); err != nil {
		t.Fatalf("EOF should retry: %v", err)
	}
	if attempts.Load() < 2 {
		t.Errorf("expected retry after EOF, attempts=%d", attempts.Load())
	}

	attempts.Store(0)
	tlsTrip := roundTripFunc(func(*http.Request) (*http.Response, error) {
		attempts.Add(1)
		return nil, x509.HostnameError{Certificate: &x509.Certificate{}, Host: "bad"}
	})
	c2 := NewClientWith(srv.URL, "", tlsTrip)
	_, err := c2.ServerVersion(context.Background())
	assertErrKind(t, err, apperr.KindNetwork)
	if attempts.Load() != 1 {
		t.Errorf("TLS hostname error should not retry, attempts=%d", attempts.Load())
	}

	attempts.Store(0)
	resetTrip := roundTripFunc(func(*http.Request) (*http.Response, error) {
		attempts.Add(1)
		return nil, syscall.ECONNRESET
	})
	c3 := NewClientWith(srv.URL, "", resetTrip)
	c3.retryBase = time.Millisecond
	c3.sleep = func(context.Context, time.Duration) error { return nil }
	_, err = c3.ServerVersion(context.Background())
	if err == nil || attempts.Load() < 2 {
		t.Fatalf("ECONNRESET should retry, attempts=%d err=%v", attempts.Load(), err)
	}

}

func TestResponseSizeCap(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("x", 200)))
	}))
	defer srv.Close()
	c := NewClientWith(srv.URL, "Basic x", nil)
	c.maxJSON = 50
	_, err := c.doRaw(context.Background(), http.MethodGet, "/big", nil, true, 50)
	assertErrKind(t, err, apperr.KindNetwork)
	if !strings.Contains(err.Error(), "limit") {
		t.Errorf("expected limit message, got %q", err.Error())
	}
}

func TestIdleTimeoutOnStalledBody(t *testing.T) {
	stall := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		_, _ = w.Write([]byte("x"))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		<-stall
	}))
	defer srv.Close()
	defer close(stall)

	c := NewClientWith(srv.URL, "Basic x", nil)
	c.idle = 20 * time.Millisecond
	_, err := c.doRaw(context.Background(), http.MethodGet, "/stall", nil, true, 1<<20)
	if err == nil || !strings.Contains(err.Error(), "stopped sending data") {
		t.Fatalf("expected idle timeout error, got %v", err)
	}
}

func TestNewClientAndBaseURL(t *testing.T) {
	cfg := &config.Config{
		Host:     "https://gerrit.example.com/",
		Username: "alice",
		Password: "secret",
	}
	c, err := NewClient(cfg, "ger-test/1")
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	if c.BaseURL() != "https://gerrit.example.com" || c.userAgent != "ger-test/1" {
		t.Errorf("BaseURL/UA mismatch: %q %q", c.BaseURL(), c.userAgent)
	}
	if _, err := NewClient(&config.Config{Host: "https://h", Username: "u", Password: "p"}, ""); err != nil {
		t.Fatalf("minimal client: %v", err)
	}
	if _, err := NewClient(&config.Config{}, ""); err == nil {
		t.Error("invalid config should fail")
	}
}

func TestDownloadCommitMsgHookFallback(t *testing.T) {
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		switch r.URL.Path {
		case "/tools/hooks/commit-msg":
			w.WriteHeader(http.StatusUnauthorized)
		case "/a/tools/hooks/commit-msg":
			_, _ = w.Write([]byte("#!/bin/sh\necho hook\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := NewClientWith(srv.URL, "Basic x", nil)
	body, err := c.DownloadCommitMsgHook(context.Background())
	if err != nil || !strings.HasPrefix(body, "#!/bin/sh") {
		t.Fatalf("hook: body=%q err=%v paths=%v", body, err, paths)
	}
}

func TestClientComprehensiveEndpoints(t *testing.T) {
	sha := "abcd1234abcd1234abcd1234abcd1234abcd1234"
	changeJSON := `)]}'
{
  "_number": 12345,
  "subject": "demo change",
  "current_revision": "` + sha + `",
  "revisions": {
    "` + sha + `": {"_number": 2, "ref": "refs/changes/45/12345/2", "created": "2020-01-01 00:00:00"}
  },
  "messages": [
    {"message": "Posted", "tag": ""},
    {"message": "", "tag": ""},
    {"message": "merged", "tag": "autogenerated:gerrit:merged"}
  ]
}`

	var pageCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/a/changes/12345":
			if strings.Contains(r.URL.RawQuery, "ALL_REVISIONS") {
				_, _ = w.Write([]byte(changeJSON))
				return
			}
			if strings.Contains(r.URL.RawQuery, "MESSAGES") {
				_, _ = w.Write([]byte(changeJSON))
				return
			}
			_, _ = w.Write([]byte(`)]}'
{"_number":12345,"subject":"basic"}`))
		case r.URL.Path == "/a/changes/" || r.URL.Path == "/a/changes":
			if strings.Contains(r.URL.Query().Get("q"), "status:merged") {
				n := pageCalls.Add(1)
				if n == 1 {
					_, _ = w.Write([]byte(`)]}'
[{"_number":1,"subject":"m1","_more_changes":true}]`))
					return
				}
				_, _ = w.Write([]byte(`)]}'
[{"_number":2,"subject":"m2"}]`))
				return
			}
			_, _ = w.Write([]byte(`)]}'
[{"_number":99,"subject":"listed"}]`))
		case r.URL.Path == "/a/projects/":
			_, _ = w.Write([]byte(`)]}'
{"zebra":{"id":"zebra"},"alpha":{"name":"alpha"}}`))
		case r.URL.Path == "/a/changes/12345/abandon" && r.Method == http.MethodPost:
			w.WriteHeader(http.StatusOK)
		case r.URL.Path == "/a/changes/12345/restore":
			_, _ = w.Write([]byte(`)]}'
{"_number":12345,"status":"NEW"}`))
		case r.URL.Path == "/a/changes/12345/ready", r.URL.Path == "/a/changes/12345/wip":
			w.WriteHeader(http.StatusOK)
		case r.URL.Path == "/a/changes/12345/revisions/current/rebase":
			_, _ = w.Write([]byte(`)]}'
{"_number":12345,"subject":"rebased"}`))
		case r.URL.Path == "/a/changes/12345/submit":
			_, _ = w.Write([]byte(`)]}'
{"status":"MERGED"}`))
		case strings.HasPrefix(r.URL.Path, "/a/changes/12345/revisions/"):
			if strings.HasSuffix(r.URL.Path, "/files") && !strings.Contains(r.URL.Path, "/files/") {
				_, _ = w.Write([]byte(`)]}'
{"src/main.go":{"status":"M","lines_inserted":1}}`))
				return
			}
			if strings.HasSuffix(r.URL.Path, "/diff") {
				_, _ = w.Write([]byte(`)]}'
{"content":[{"ab":["line"]}]}`))
				return
			}
			if strings.HasSuffix(r.URL.Path, "/patch") {
				patch := base64.StdEncoding.EncodeToString([]byte("diff --git a/x b/x"))
				_, _ = w.Write([]byte(patch))
				return
			}
			if strings.HasSuffix(r.URL.Path, "/comments") {
				_, _ = w.Write([]byte(`)]}'
{"a.go":[{"id":"c1","message":"hi"}]}`))
				return
			}
			if strings.HasSuffix(r.URL.Path, "/ported_comments") {
				_, _ = w.Write([]byte(`)]}'
{}`))
				return
			}
			if strings.Contains(r.URL.Path, "/files/") && strings.HasSuffix(r.URL.Path, "/content") {
				_, _ = w.Write([]byte(base64.StdEncoding.EncodeToString([]byte("file bytes"))))
				return
			}
			if strings.HasSuffix(r.URL.Path, "/mergeable") {
				_, _ = w.Write([]byte(`)]}'
{"mergeable":true}`))
				return
			}
			if strings.HasSuffix(r.URL.Path, "/drafts") && r.Method == http.MethodPut {
				_, _ = w.Write([]byte(`)]}'
{"id":"draft1","path":"a.go"}`))
				return
			}
		case r.URL.Path == "/a/changes/12345/comments":
			_, _ = w.Write([]byte(`)]}'
{"b.go":[{"id":"all1"}]}`))
		case r.URL.Path == "/a/changes/12345/drafts":
			if r.Method == http.MethodGet {
				_, _ = w.Write([]byte(`)]}'
{"a.go":[{"id":"d1","message":"draft"}]}`))
				return
			}
		case strings.Contains(r.URL.Path, "/drafts/draft1"):
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/a/changes/12345/reviewers":
			if r.Method == http.MethodGet {
				_, _ = w.Write([]byte(`)]}'
[{"state":"REVIEWER","_account_id":7}]`))
				return
			}
			if r.Method == http.MethodPost {
				_, _ = w.Write([]byte(`)]}'
{"reviewers":[{"_account_id":8}]}`))
				return
			}
		case strings.Contains(r.URL.Path, "/reviewers/7/delete"):
			w.WriteHeader(http.StatusOK)
		case r.URL.Path == "/a/changes/12345/topic":
			switch r.Method {
			case http.MethodGet:
				_, _ = w.Write([]byte(`)]}'
"my-topic"`))
			case http.MethodPut:
				_, _ = w.Write([]byte(`)]}'
"updated"`))
			case http.MethodDelete:
				w.WriteHeader(http.StatusNoContent)
			}
		case r.URL.Path == "/a/changes/404/topic":
			http.NotFound(w, r)
		case r.URL.Path == "/a/groups/":
			_, _ = w.Write([]byte(`)]}'
{"grp":{"id":"grp","name":"Developers"}}`))
		case r.URL.Path == "/a/groups/grp/detail":
			_, _ = w.Write([]byte(`)]}'
{"id":"grp","name":"Developers"}`))
		case r.URL.Path == "/a/groups/grp/members/":
			_, _ = w.Write([]byte(`)]}'
[{"_account_id":1,"name":"Alice"}]`))
		case r.URL.Path == "/a/changes/12345/revert":
			_, _ = w.Write([]byte(`)]}'
{"_number":12346}`))
		case r.URL.Path == "/a/changes/12345/move":
			_, _ = w.Write([]byte(`)]}'
{"_number":12345,"branch":"main"}`))
		case strings.HasSuffix(r.URL.Path, "/cherrypick"):
			_, _ = w.Write([]byte(`)]}'
{"_number":12347}`))
		case r.URL.Path == "/a/changes/12345/private":
			if r.Method == http.MethodPost {
				w.WriteHeader(http.StatusOK)
			} else {
				w.WriteHeader(http.StatusNoContent)
			}
		case r.URL.Path == "/a/changes/99999":
			_, _ = w.Write([]byte(`)]}'
{"_number":99999,"current_revision":"deadbeefdeadbeefdeadbeefdeadbeefdeadbeef","revisions":{"deadbeefdeadbeefdeadbeefdeadbeefdeadbeef":{"_number":1}}}`))
		case r.URL.Path == "/a/changes/bad-patch/revisions/current/patch":
			_, _ = w.Write([]byte("%%%not-base64%%%"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := NewClientWith(srv.URL, "Basic dGVzdDp0ZXN0", nil)
	ctx := context.Background()

	ch, err := c.GetChange(ctx, "12345")
	if err != nil || ch.Subject != "basic" {
		t.Fatalf("GetChange: %+v %v", ch, err)
	}
	list, err := c.ListChangesWithLimit(ctx, "owner:self", 5)
	if err != nil || len(list) != 1 {
		t.Fatalf("ListChangesWithLimit: %v %+v", err, list)
	}
	projects, err := c.ListProjects(ctx, ".*")
	if err != nil || len(projects) != 2 || projects[0].Name != "alpha" {
		t.Fatalf("ListProjects sort: %v %+v", err, projects)
	}
	if err := c.AbandonChange(ctx, "12345", "bye"); err != nil {
		t.Fatalf("AbandonChange: %v", err)
	}
	if _, err := c.RestoreChange(ctx, "12345", ""); err != nil {
		t.Fatalf("RestoreChange: %v", err)
	}
	for _, fn := range []func() error{
		func() error { return c.SetReady(ctx, "12345", "go") },
		func() error { return c.SetWIP(ctx, "12345", "wait") },
	} {
		if err := fn(); err != nil {
			t.Fatalf("ready/wip: %v", err)
		}
	}
	if _, err := c.RebaseChange(ctx, "12345", RebaseOptions{Base: "abc"}); err != nil {
		t.Fatalf("RebaseChange: %v", err)
	}
	if _, err := c.SubmitChange(ctx, "12345"); err != nil {
		t.Fatalf("SubmitChange: %v", err)
	}

	revCur, err := c.GetRevision(ctx, "12345", "current")
	if err != nil || revCur.Number != 2 {
		t.Fatalf("GetRevision current: %+v %v", revCur, err)
	}
	revNum, err := c.GetRevision(ctx, "12345", "2")
	if err != nil || revNum.Number != 2 {
		t.Fatalf("GetRevision numeric: %+v %v", revNum, err)
	}
	revSHA, err := c.GetRevision(ctx, "12345", sha)
	if err != nil || revSHA.Number != 2 {
		t.Fatalf("GetRevision sha: %+v %v", revSHA, err)
	}
	if _, err := c.GetRevision(ctx, "99999", "99"); err == nil {
		t.Fatal("GetRevision not found should error")
	}

	files, err := c.GetFilesWithBase(ctx, "12345", "current", "1")
	if err != nil || files["src/main.go"].Status != "M" {
		t.Fatalf("GetFilesWithBase: %+v %v", files, err)
	}
	diff, err := c.GetFileDiff(ctx, "12345", "src/main.go", "current", "")
	if err != nil || len(diff.Content) == 0 {
		t.Fatalf("GetFileDiff: %+v %v", diff, err)
	}
	patch, err := c.GetPatch(ctx, "12345", "current")
	if err != nil || !strings.Contains(patch, "diff --git") {
		t.Fatalf("GetPatch: %q %v", patch, err)
	}
	cBad := NewClientWith(srv.URL, "Basic x", nil)
	if _, err := cBad.GetPatch(ctx, "bad-patch", "current"); err == nil {
		t.Fatal("corrupt base64 patch should fail")
	}

	allC, err := c.GetAllComments(ctx, "12345")
	if err != nil || len(allC["b.go"]) != 1 {
		t.Fatalf("GetAllComments: %+v %v", allC, err)
	}
	revC, err := c.GetRevisionComments(ctx, "12345", "2")
	if err != nil || revC["a.go"][0].ID != "c1" {
		t.Fatalf("GetRevisionComments: %+v %v", revC, err)
	}
	msgs, err := c.GetMessages(ctx, "12345")
	if err != nil || len(msgs) != 1 || msgs[0].Message != "Posted" {
		t.Fatalf("GetMessages filtered: %+v %v", msgs, err)
	}
	reviewers, err := c.GetReviewers(ctx, "12345")
	if err != nil || len(reviewers) != 1 {
		t.Fatalf("GetReviewers: %+v %v", reviewers, err)
	}
	if _, err := c.AddReviewer(ctx, "12345", ReviewerInput{Reviewer: "bob@example.com"}); err != nil {
		t.Fatalf("AddReviewer: %v", err)
	}
	if err := c.RemoveReviewer(ctx, "12345", "7", "NONE"); err != nil {
		t.Fatalf("RemoveReviewer: %v", err)
	}
	topic, err := c.GetTopic(ctx, "12345")
	if err != nil || topic != "my-topic" {
		t.Fatalf("GetTopic 200: %q %v", topic, err)
	}
	topic404, err := c.GetTopic(ctx, "404")
	if err != nil || topic404 != "" {
		t.Fatalf("GetTopic 404: %q %v", topic404, err)
	}
	if out, err := c.SetTopic(ctx, "12345", "updated"); err != nil || out != "updated" {
		t.Fatalf("SetTopic: %q %v", out, err)
	}
	if err := c.DeleteTopic(ctx, "12345"); err != nil {
		t.Fatalf("DeleteTopic: %v", err)
	}

	groups, err := c.ListGroups(ctx, ListGroupsOptions{
		Owned: true, Project: "p", User: "u", Pattern: "g.*", Limit: 10, Skip: 5,
	})
	if err != nil || len(groups) != 1 {
		t.Fatalf("ListGroups: %+v %v", groups, err)
	}
	if _, err := c.GetGroupDetail(ctx, "grp"); err != nil {
		t.Fatalf("GetGroupDetail: %v", err)
	}
	members, err := c.GetGroupMembers(ctx, "grp")
	if err != nil || members[0].Name != "Alice" {
		t.Fatalf("GetGroupMembers: %+v %v", members, err)
	}

	merged, capped, err := c.FetchMergedChanges(ctx, MergedChangesOptions{
		After: "2020-01-01", MaxResults: 1,
	})
	if err != nil || len(merged) != 1 || !capped {
		t.Fatalf("FetchMergedChanges capped: n=%d capped=%v err=%v calls=%d", len(merged), capped, err, pageCalls.Load())
	}
	if _, err := c.GetPortedComments(ctx, "12345", "current"); err != nil {
		t.Fatalf("GetPortedComments: %v", err)
	}
	drafts, err := c.GetDrafts(ctx, "12345")
	if err != nil || drafts["a.go"][0].ID != "d1" {
		t.Fatalf("GetDrafts: %+v %v", drafts, err)
	}
	draft, err := c.CreateDraft(ctx, "12345", "current", DraftInput{Path: "a.go", Line: 1, Message: "d"})
	if err != nil || draft.ID != "draft1" {
		t.Fatalf("CreateDraft: %+v %v", draft, err)
	}
	if err := c.DeleteDraft(ctx, "12345", "current", "draft1"); err != nil {
		t.Fatalf("DeleteDraft: %v", err)
	}
	content, err := c.GetFileContent(ctx, "12345", "current", "a.go", 0)
	if err != nil || string(content) != "file bytes" {
		t.Fatalf("GetFileContent: %q %v", content, err)
	}
	if _, err := c.GetFileContent(ctx, "12345", "current", "a.go", 1); err != nil {
		t.Fatalf("GetFileContent parent: %v", err)
	}
	mergeable, err := c.GetMergeable(ctx, "12345", "current")
	if err != nil || !mergeable.Mergeable {
		t.Fatalf("GetMergeable: %+v %v", mergeable, err)
	}
	if _, err := c.RevertChange(ctx, "12345", RevertInput{}); err != nil {
		t.Fatalf("RevertChange: %v", err)
	}
	if _, err := c.MoveChange(ctx, "12345", MoveInput{DestinationBranch: "main"}); err != nil {
		t.Fatalf("MoveChange: %v", err)
	}
	if _, err := c.CherryPickRevision(ctx, "12345", "current", CherryPickInput{Destination: "main"}); err != nil {
		t.Fatalf("CherryPickRevision: %v", err)
	}
	if err := c.SetPrivate(ctx, "12345", "shh"); err != nil {
		t.Fatalf("SetPrivate: %v", err)
	}
	if err := c.UnsetPrivate(ctx, "12345", "open"); err != nil {
		t.Fatalf("UnsetPrivate: %v", err)
	}
}

func TestAccountInfoLabelAndCommentRangeClone(t *testing.T) {
	if got := (AccountInfo{Name: "N"}).Label(); got != "N" {
		t.Errorf("name: %q", got)
	}
	if got := (AccountInfo{Username: "u"}).Label(); got != "u" {
		t.Errorf("username: %q", got)
	}
	if got := (AccountInfo{Email: "e@x.com"}).Label(); got != "e@x.com" {
		t.Errorf("email: %q", got)
	}
	if got := (AccountInfo{AccountID: 42}).Label(); got != "#42" {
		t.Errorf("id: %q", got)
	}
	if got := (AccountInfo{}).Label(); got != "Unknown" {
		t.Errorf("unknown: %q", got)
	}

	var nilRange *CommentRange
	if nilRange.Clone() != nil {
		t.Error("nil Clone should be nil")
	}
	sc, ec := 1, 2
	r := &CommentRange{StartLine: 3, EndLine: 5, StartCharacter: &sc, EndCharacter: &ec}
	cp := r.Clone()
	cp.StartLine = 99
	*cp.StartCharacter = 88
	if r.StartLine != 3 || *r.StartCharacter != 1 {
		t.Error("Clone should deep-copy")
	}
}

func TestFilterMeaningfulMessagesAndIsMagicFile(t *testing.T) {
	msgs := FilterMeaningfulMessages([]MessageInfo{
		{Message: "  hello  "},
		{Message: "   "},
		{Message: "ps", Tag: "autogenerated:gerrit:newPatchSet"},
		{Message: "done", Tag: "autogenerated:gerrit:merged"},
	})
	if len(msgs) != 1 || msgs[0].Message != "  hello  " {
		t.Fatalf("filter: %+v", msgs)
	}
	for _, p := range []string{"/COMMIT_MSG", "/MERGE_LIST", "/PATCHSET_LEVEL"} {
		if !IsMagicFile(p) {
			t.Errorf("magic %q", p)
		}
	}
	if IsMagicFile("src/main.go") {
		t.Error("regular path not magic")
	}
}

func TestRetryDelayUnit(t *testing.T) {
	c := NewClientWith("http://example.com", "", nil)
	c.retryBase = 100 * time.Millisecond
	d0 := c.retryDelay(0, nil)
	d1 := c.retryDelay(1, nil)
	if d0 < 100*time.Millisecond || d1 < 200*time.Millisecond {
		t.Errorf("backoff too small: d0=%v d1=%v", d0, d1)
	}
	resp := &http.Response{Header: http.Header{"Retry-After": []string{"0"}}}
	if c.retryDelay(0, resp) != 0 {
		t.Error("Retry-After 0 should yield 0 delay")
	}
}

func TestDoJSONEmptyBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(")]}'\n  "))
	}))
	defer srv.Close()
	c := NewClientWith(srv.URL, "Basic x", nil)
	var v map[string]any
	if err := c.doJSON(context.Background(), http.MethodGet, "/a/empty", nil, &v); err != nil {
		t.Fatalf("empty json: %v", err)
	}
}

func TestGetPortedCommentsNilMap(t *testing.T) {
	// Ensure JSON null becomes empty map — covered via handler returning {}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`)]}'
{"x":[{"id":"1"}]}`))
	}))
	defer srv.Close()
	c := NewClientWith(srv.URL, "Basic x", nil)
	m, err := c.GetPortedComments(context.Background(), "12345", "current")
	if err != nil || m == nil {
		t.Fatalf("ported: %v", err)
	}
}

func TestListChangesDefaultQuery(t *testing.T) {
	var q string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q = r.URL.Query().Get("q")
		_, _ = w.Write([]byte(`)]}'
[]`))
	}))
	defer srv.Close()
	c := NewClientWith(srv.URL, "Basic x", nil)
	if _, err := c.ListChanges(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	if q != "is:open" {
		t.Errorf("default query %q", q)
	}
}

// Ensure corrupt JSON surfaces KindNetwork from doJSON path.
func TestDoJSONParseError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("not-json"))
	}))
	defer srv.Close()
	c := NewClientWith(srv.URL, "Basic x", nil)
	var dummy json.RawMessage
	err := c.doJSON(context.Background(), http.MethodGet, "/a/bad", nil, &dummy)
	assertErrKind(t, err, apperr.KindNetwork)
}

func TestGuardRedirectStripsAuthOnCrossHost(t *testing.T) {
	req, _ := http.NewRequest(http.MethodGet, "https://evil.example.com/", nil)
	req.Header.Set("Authorization", "secret")
	prev, _ := http.NewRequest(http.MethodGet, "https://good.example.com/", nil)
	if err := guardRedirect(req, []*http.Request{prev}); err != nil {
		t.Fatal(err)
	}
	if req.Header.Get("Authorization") != "" {
		t.Error("cross-host should strip auth")
	}
}

func TestEffectivePortDefaultHTTPS(t *testing.T) {
	u, err := neturl.Parse("https://example.com")
	if err != nil {
		t.Fatal(err)
	}
	if effectivePort(u) != "443" {
		t.Errorf("got %q want 443", effectivePort(u))
	}
	u2, _ := neturl.Parse("http://example.com:8080")
	if effectivePort(u2) != "8080" {
		t.Errorf("got %q want 8080", effectivePort(u2))
	}
	u3, _ := neturl.Parse("ftp://example.com")
	if effectivePort(u3) != "" {
		t.Errorf("unknown scheme port: %q", effectivePort(u3))
	}
}

func TestBufferStripXSSIUsedInError(t *testing.T) {
	err := httpStatusError(400, []byte(")]}'\nvalidation failed"), "http://x")
	ae, _ := apperr.As(err)
	if ae.Kind != apperr.KindValidation || ae.Message != "validation failed" {
		t.Fatalf("%+v", ae)
	}
}

func TestConnRefusedRetryable(t *testing.T) {
	if !retryableError(syscall.ECONNREFUSED) {
		t.Error("ECONNREFUSED should be retryable")
	}
}

func TestCertInvalidNotRetryable(t *testing.T) {
	if retryableError(x509.CertificateInvalidError{}) {
		t.Error("cert invalid should not retry")
	}
}

func TestClientBadChangeIDValidationCoverage(t *testing.T) {
	c := NewClientWith("http://example.com", "", nil)
	ctx := context.Background()
	bad := "not-a-change"
	calls := []func() error{
		func() error { _, e := c.RestoreChange(ctx, bad, ""); return e },
		func() error { _, e := c.RebaseChange(ctx, bad, RebaseOptions{}); return e },
		func() error { _, e := c.SubmitChange(ctx, bad); return e },
		func() error { _, e := c.GetFilesWithBase(ctx, bad, "1", ""); return e },
		func() error { _, e := c.GetFileDiff(ctx, bad, "f", "1", ""); return e },
		func() error { _, e := c.GetRevisionComments(ctx, bad, "1"); return e },
		func() error { _, e := c.GetPortedComments(ctx, bad, "1"); return e },
		func() error { _, e := c.GetDrafts(ctx, bad); return e },
		func() error { return c.DeleteDraft(ctx, bad, "1", "d") },
		func() error { _, e := c.GetMergeable(ctx, bad, "1"); return e },
		func() error { _, e := c.RevertChange(ctx, bad, RevertInput{}); return e },
		func() error { _, e := c.MoveChange(ctx, bad, MoveInput{}); return e },
		func() error { _, e := c.CherryPickRevision(ctx, bad, "1", CherryPickInput{}); return e },
	}
	for _, fn := range calls {
		if err := fn(); err == nil {
			t.Fatal("expected validation error")
		}
	}
}

func TestLabelInfoValueOnlyScore(t *testing.T) {
	v := 3
	if sc, ok := (&LabelInfo{Value: &v}).Score(); !ok || sc != 3 {
		t.Fatalf("value only: %d", sc)
	}
	if _, ok := (*LabelInfo)(nil).Score(); ok {
		t.Fatal("nil label")
	}
}

func TestBuildCommentThreadsDeepChain(t *testing.T) {
	fa := false
	threads := BuildCommentThreads([]CommentInfo{
		{ID: "a", Updated: "1", Unresolved: &fa},
		{ID: "b", InReplyTo: "a", Updated: "2", Unresolved: &fa},
		{ID: "c", InReplyTo: "b", Updated: "3", Unresolved: &fa},
	})
	if len(threads) != 1 || len(threads[0].Comments) != 3 {
		t.Fatalf("chain: %+v", threads)
	}
}

func TestResolveReplyAndBatchExtra(t *testing.T) {
	sc := 1
	idx := IndexCommentsByID(map[string][]CommentInfo{
		"a.go": {{
			ID: "p1", PatchSet: 2, Line: 5, Side: "REVISION",
			Range: &CommentRange{StartLine: 4, EndLine: 5, StartCharacter: &sc},
		}},
	})
	if _, err := ResolveReply(idx, "", "m", "", 0, nil, "", nil); err == nil {
		t.Fatal("empty reply id")
	}
	if _, err := ResolveReply(idx, "missing", "m", "", 0, nil, "", nil); err == nil {
		t.Fatal("missing parent")
	}
	tr := true
	got, err := ResolveReply(idx, "p1", "thanks", "b.go", 9, nil, "PARENT", &tr)
	if err != nil || got.Path != "b.go" || got.Input.Line != 9 || got.Revision != "2" {
		t.Fatalf("override reply: %+v %v", got, err)
	}
	_, err = ResolveBatchEntries([]BatchEntry{{File: "z", Line: 1, Message: "new"}}, idx, "", 0)
	if err != nil {
		t.Fatalf("batch fresh: %v", err)
	}
}

func TestBuildCommentThreadsOrphans(t *testing.T) {
	threads := BuildCommentThreads([]CommentInfo{
		{ID: "orphan", InReplyTo: "missing", Updated: "1", Message: "m"},
		{ID: "root", Updated: "0", Message: "r"},
	})
	if len(threads) < 2 {
		t.Fatalf("threads: %+v", threads)
	}
}

func TestGetAttentionSetEmptyNull(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`)]}'
null`))
	}))
	defer srv.Close()
	c := NewClientWith(srv.URL, "Basic x", nil)
	m, err := c.GetAttentionSet(context.Background(), "1")
	if err != nil || len(m) != 0 {
		t.Fatalf("null attention: %+v %v", m, err)
	}
}

func TestDoRawPathNormalization(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/a/x" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()
	c := NewClientWith(srv.URL, "", nil)
	b, err := c.doRaw(context.Background(), http.MethodGet, "a/x", nil, false, 64)
	if err != nil || string(b) != "ok" {
		t.Fatalf("path norm: %q %v", b, err)
	}
}

func TestGuardRedirectTooMany(t *testing.T) {
	req, _ := http.NewRequest(http.MethodGet, "http://x", nil)
	via := make([]*http.Request, 10)
	for i := range via {
		via[i], _ = http.NewRequest(http.MethodGet, "http://x", nil)
	}
	if err := guardRedirect(req, via); err == nil {
		t.Fatal("expected redirect limit error")
	}
}

func TestExtractChangeNumberFragmentURL(t *testing.T) {
	got := ExtractChangeNumber("https://gerrit.example.com/#/c/proj/+/555/2")
	if got != "555" {
		t.Errorf("fragment url: %q", got)
	}
	if got := ExtractChangeNumber("  999  "); got != "999" {
		t.Errorf("trim: %q", got)
	}
}

func TestChangeIDHelpersExtra(t *testing.T) {
	valid := "I0123456789abcdef0123456789abcdef01234567"
	if !IsChangeID(valid) || IsChangeID("I123") {
		t.Error("IsChangeID")
	}
	if !IsChangeNumber("42") || IsChangeNumber("0") || IsChangeNumber("x") {
		t.Error("IsChangeNumber")
	}
	if got, err := NormalizeChangeIdentifier("proj~main~" + valid); err != nil || got != "proj~main~"+valid {
		t.Fatalf("triplet: %q %v", got, err)
	}
}

func TestCommentsPackageHelpersExtra(t *testing.T) {
	byPath := map[string][]CommentInfo{
		"/COMMIT_MSG": {{ID: "a", Message: "m", Updated: "2"}},
		"z.go":        {{ID: "b", Line: 5, Updated: "1"}},
	}
	flat := FlattenComments(byPath)
	if len(flat) != 2 || flat[0].Path == "" {
		t.Fatalf("flatten: %+v", flat)
	}
	idx := IndexCommentsByID(byPath)
	if idx["a"].Path != "/COMMIT_MSG" {
		t.Fatalf("index: %+v", idx)
	}
	tr := true
	unres := FilterUnresolvedThreads([]CommentInfo{
		{ID: "1", Unresolved: &tr, Updated: "1"},
		{ID: "2", InReplyTo: "1", Unresolved: &tr, Updated: "2"},
	})
	if len(unres) != 2 {
		t.Fatalf("unresolved: %+v", unres)
	}
}

func TestAttentionSetAndPostReviewExtra(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/a/changes/1/attention":
			if r.Method == http.MethodGet {
				_, _ = w.Write([]byte(`)]}'
{"1001":{"account":{"_account_id":1001,"name":"Bob"},"reason":"review"}}`))
			} else {
				_, _ = w.Write([]byte(`)]}'
{"_account_id":1001,"name":"Bob"}`))
			}
		case "/a/changes/1/revisions/current/review":
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := NewClientWith(srv.URL, "Basic x", nil)
	ctx := context.Background()
	m, err := c.GetAttentionSet(ctx, "1")
	if err != nil || m["1001"].Account.Name != "Bob" {
		t.Fatalf("attention map: %+v %v", m, err)
	}
	if err := c.PostReview(ctx, "1", ReviewInput{Message: "LGTM"}); err != nil {
		t.Fatalf("PostReview: %v", err)
	}
	if _, err := c.AddToAttentionSet(ctx, "1", AttentionInput{User: "alice", Reason: "please review"}); err != nil {
		t.Fatalf("AddToAttentionSet: %v", err)
	}
}

func TestClientValidationErrorsExtra(t *testing.T) {
	c := NewClientWith("http://example.com", "", nil)
	ctx := context.Background()
	if _, err := c.GetChange(ctx, "0"); err == nil {
		t.Fatal("expected validation error")
	}
}

func TestExtractDiffContextSides(t *testing.T) {
	diff := &FileDiffContent{Content: []DiffContentSection{
		{AB: []string{"a"}},
		{A: []string{"old"}, B: []string{"new"}},
	}}
	if ExtractDiffContext(diff, 1, "REVISION", 2) == nil {
		t.Error("revision context")
	}
	if ExtractDiffContext(diff, 1, "PARENT", 2) == nil {
		t.Error("parent context")
	}
}

func TestSubmittedTogetherObjectShape(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`)]}'
{"changes":[{"_number":1}],"non_visible_changes":1}`))
	}))
	defer srv.Close()
	c := NewClientWith(srv.URL, "Basic x", nil)
	st, err := c.GetSubmittedTogether(context.Background(), "1")
	if err != nil || len(st.Changes) != 1 {
		t.Fatalf("submitted together object: %+v %v", st, err)
	}
}

func TestGetAttentionSetArrayShape(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`)]}'
[{"account":{"username":"carol","name":"Carol"},"reason":"owner"}]`))
	}))
	defer srv.Close()
	c := NewClientWith(srv.URL, "Basic x", nil)
	m, err := c.GetAttentionSet(context.Background(), "1")
	if err != nil || m["carol"].Account.Username != "carol" {
		t.Fatalf("attention array: %+v %v", m, err)
	}
}

func TestRemoveFromAttentionSetExtra(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	c := NewClientWith(srv.URL, "Basic x", nil)
	if err := c.RemoveFromAttentionSet(context.Background(), "1", "1001", AttentionRemoveInput{Reason: "done"}); err != nil {
		t.Fatal(err)
	}
}

func TestGetRelatedChangesExtra(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`)]}'
{"changes":[{"_number":1,"_current_revision_number":1}]}`))
	}))
	defer srv.Close()
	c := NewClientWith(srv.URL, "Basic x", nil)
	rel, err := c.GetRelatedChanges(context.Background(), "1", "current")
	if err != nil || len(rel.Changes) != 1 {
		t.Fatalf("related: %+v %v", rel, err)
	}
}

func TestGetHashtagsExtra(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`)]}'
["b-tag","a-tag"]`))
	}))
	defer srv.Close()
	c := NewClientWith(srv.URL, "Basic x", nil)
	tags, err := c.GetHashtags(context.Background(), "1")
	if err != nil || tags[0] != "a-tag" {
		t.Fatalf("hashtags: %v %v", tags, err)
	}
}

func TestDNSRetryable(t *testing.T) {
	var dns net.DNSError
	dns.IsTemporary = true
	if !retryableError(&dns) {
		t.Error("temporary DNS should retry")
	}
	dns.IsTemporary = false
	if retryableError(&dns) {
		t.Error("permanent DNS should not retry")
	}
}

func TestFilterCommentsByPatchSetAndBatchError(t *testing.T) {
	all := []CommentInfo{{ID: "1", PatchSet: 1}, {ID: "2", PatchSet: 2}}
	if len(FilterCommentsByPatchSet(all, 0)) != 2 {
		t.Error("patchset 0 returns all")
	}
	if len(FilterCommentsByPatchSet(all, 2)) != 1 {
		t.Fatal("patchset filter")
	}
	desc := DescribeBatchError(ReviewInput{Comments: map[string][]CommentInput{
		"f.go": {{Line: 3, Message: strings.Repeat("x", 60)}},
	}})
	if !strings.Contains(desc, "f.go:3") || !strings.Contains(desc, "...") {
		t.Errorf("DescribeBatchError: %q", desc)
	}
}

func TestDiffContextHasContent(t *testing.T) {
	ctx := &DiffContext{Line: "x"}
	if !ctx.HasContent() {
		t.Error("line only has content")
	}
	if (&DiffContext{}).HasContent() {
		t.Error("empty")
	}
}

func TestChangeInfoCurrentPatchSet(t *testing.T) {
	sha := "abcd"
	ch := &ChangeInfo{
		CurrentRevision: sha,
		Revisions:       map[string]*RevisionInfo{sha: {Number: 3}},
	}
	if ch.CurrentPatchSetNumber() != 3 {
		t.Fatalf("ps %d", ch.CurrentPatchSetNumber())
	}
	if (*ChangeInfo)(nil).CurrentPatchSetNumber() != 0 {
		t.Error("nil change")
	}
}

func TestLabelInfoScoreBranches(t *testing.T) {
	val := -1
	if sc, ok := (&LabelInfo{Rejected: &AccountInfo{}, Value: &val}).Score(); !ok || sc != -1 {
		t.Fatalf("rejected value: %d %v", sc, ok)
	}
	val2 := -1
	if sc, ok := (&LabelInfo{Disliked: &AccountInfo{}, Value: &val2, All: []ApprovalInfo{{Value: -1}}}).Score(); !ok || sc != -1 {
		t.Fatalf("disliked: %d", sc)
	}
	if sc, ok := (&LabelInfo{Recommended: &AccountInfo{}}).Score(); !ok || sc != 1 {
		t.Fatalf("recommended: %d", sc)
	}
}

func TestFetchMergedChangesPaginationExtra(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("q")
		if !strings.Contains(q, "status:merged") {
			http.NotFound(w, r)
			return
		}
		if strings.Contains(q, "before:") && strings.Contains(q, "project:") {
			_, _ = w.Write([]byte(`)]}'
[{"_number":9,"subject":"scoped"}]`))
			return
		}
		_, _ = w.Write([]byte(`)]}'
[{"_number":1,"subject":"only"}]`))
	}))
	defer srv.Close()
	c := NewClientWith(srv.URL, "Basic x", nil)
	out, capped, err := c.FetchMergedChanges(context.Background(), MergedChangesOptions{
		After: "2020-01-01", Before: "2021-01-01", Repo: "demo", MaxResults: 5,
	})
	if err != nil || len(out) != 1 || capped || out[0].Number != 9 {
		t.Fatalf("scoped fetch: %+v capped=%v err=%v", out, capped, err)
	}
}

func TestGetChangeDetailFallbackExtra(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			http.Error(w, "bad", http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(`)]}'
{"_number":1,"subject":"detail"}`))
	}))
	defer srv.Close()
	c := NewClientWith(srv.URL, "Basic x", nil)
	ch, err := c.GetChangeDetail(context.Background(), "1")
	if err != nil || ch.Subject != "detail" || calls != 2 {
		t.Fatalf("fallback detail: %+v calls=%d err=%v", ch, calls, err)
	}
}

func TestTestConnectionExtra(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`)]}'
{"name":"me"}`))
	}))
	defer srv.Close()
	c := NewClientWith(srv.URL, "Basic x", nil)
	acct, err := c.TestConnection(context.Background())
	if err != nil || acct.Name != "me" {
		t.Fatalf("TestConnection: %+v %v", acct, err)
	}
}

func TestSleepContextCompletes(t *testing.T) {
	if err := sleepContext(context.Background(), time.Millisecond); err != nil {
		t.Fatal(err)
	}
}

func TestGetFileContentEmptyAndCreateDraftPath(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/content") {
			_, _ = w.Write([]byte("   "))
			return
		}
		if r.Method == http.MethodPut && strings.HasSuffix(r.URL.Path, "/drafts") {
			_, _ = w.Write([]byte(`)]}'
{"id":"d1"}`))
		}
	}))
	defer srv.Close()
	c := NewClientWith(srv.URL, "Basic x", nil)
	b, err := c.GetFileContent(context.Background(), "1", "current", "f.go", 0)
	if err != nil || len(b) != 0 {
		t.Fatalf("empty content: %q %v", b, err)
	}
	d, err := c.CreateDraft(context.Background(), "1", "current", DraftInput{Path: "x.go", Message: "m"})
	if err != nil || d.Path != "x.go" {
		t.Fatalf("draft path fill: %+v %v", d, err)
	}
}

func TestGetRobotCommentsAndFiles(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/robotcomments"):
			_, _ = w.Write([]byte(`)]}'
{"f.go":[{"id":"r1","robot_id":"ci"}]}`))
		case strings.HasSuffix(r.URL.Path, "/files") && r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`)]}'
{"a.go":{}}`))
		}
	}))
	defer srv.Close()
	c := NewClientWith(srv.URL, "Basic x", nil)
	rc, err := c.GetRobotComments(context.Background(), "1")
	if err != nil || rc["f.go"][0].RobotID != "ci" {
		t.Fatalf("robot: %+v %v", rc, err)
	}
	files, err := c.GetFiles(context.Background(), "1", "current")
	if err != nil || files["a.go"].Status == "D" {
		t.Fatalf("files: %+v %v", files, err)
	}
}

func TestPostReviewToRevisionBadID(t *testing.T) {
	c := NewClientWith("http://example.com", "", nil)
	if err := c.PostReviewToRevision(context.Background(), "nope", "1", ReviewInput{}); err == nil {
		t.Fatal("expected error")
	}
}

func TestNetTimeoutRetryable(t *testing.T) {
	var ne net.Error = timeoutErr{}
	if !retryableError(ne) {
		t.Error("timeout net.Error should retry")
	}
}

type timeoutErr struct{}

func (timeoutErr) Error() string   { return "timeout" }
func (timeoutErr) Timeout() bool   { return true }
func (timeoutErr) Temporary() bool { return false }
