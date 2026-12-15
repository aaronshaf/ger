package gerrit

import (
	"context"
	"crypto/x509"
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

func TestCov95NewClientWithDefaultTransport(t *testing.T) {
	c := NewClientWith("https://gerrit.example.com", "Basic x", nil)
	if c.http == nil || c.http.Transport == nil {
		t.Fatal("expected default transport")
	}
	cfg := &config.Config{Host: "https://gerrit.example.com", Username: "u", Password: "p"}
	client, err := NewClient(cfg, "ger-cov95")
	if err != nil || client.BaseURL() != "https://gerrit.example.com" {
		t.Fatalf("NewClient: %+v err=%v", client, err)
	}
}

func TestCov95RetryableErrorBranches(t *testing.T) {
	var ue neturl.Error
	ue.Err = timeoutErr{}
	if !retryableError(&ue) {
		t.Error("url.Error wrapping timeout should retry")
	}
	var op net.OpError
	ue.Err = &op
	if !retryableError(&ue) {
		t.Error("url.Error wrapping OpError should retry")
	}
	ue.Err = errors.New("plain")
	if retryableError(&ue) {
		t.Error("plain url.Error should not retry")
	}
	if retryableError(x509.UnknownAuthorityError{}) || retryableError(x509.HostnameError{}) {
		t.Error("x509 host/unknown should not retry")
	}
	if !retryableError(io.EOF) || !retryableError(io.ErrUnexpectedEOF) {
		t.Error("EOF retryable")
	}
	if !retryableError(&op) {
		t.Error("OpError retryable")
	}
}

func TestCov95DoRawRetryAndLimits(t *testing.T) {
	t.Run("GET 429 exhausts retries", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
		}))
		defer srv.Close()
		c := NewClientWith(srv.URL, "Basic x", nil)
		c.retries = 2
		c.retryBase = time.Millisecond
		c.sleep = func(context.Context, time.Duration) error { return nil }
		_, err := c.doRaw(context.Background(), http.MethodGet, "/a/x", nil, true, 1024)
		if err == nil || calls.Load() != 3 {
			t.Fatalf("calls=%d err=%v", calls.Load(), err)
		}
	})

	t.Run("POST 500 does not retry", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer srv.Close()
		c := NewClientWith(srv.URL, "Basic x", nil)
		_, err := c.doRaw(context.Background(), http.MethodPost, "/a/x", []byte("{}"), true, 1024)
		if err == nil || calls.Load() != 1 {
			t.Fatalf("POST calls=%d err=%v", calls.Load(), err)
		}
	})

	t.Run("canceled context on network error", func(t *testing.T) {
		c := NewClientWith("http://127.0.0.1:1", "Basic x", nil)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := c.doRaw(ctx, http.MethodGet, "/a/x", nil, true, 1024)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("want context.Canceled, got %v", err)
		}
	})

	t.Run("deadline exceeded while retrying", func(t *testing.T) {
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			w.WriteHeader(http.StatusServiceUnavailable)
		}))
		defer srv.Close()
		c := NewClientWith(srv.URL, "Basic x", nil)
		c.retries = 2
		c.retryBase = time.Hour
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		_, err := c.doRaw(ctx, http.MethodGet, "/a/x", nil, true, 1024)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("want context.DeadlineExceeded, got %v", err)
		}
		if hits.Load() != 1 {
			t.Fatalf("expected 1 server hit before retry sleep timed out, got %d", hits.Load())
		}
	})

	t.Run("idle timeout mid-body", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("partial"))
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			<-r.Context().Done()
		}))
		defer srv.Close()
		c := NewClientWith(srv.URL, "Basic x", nil)
		c.idle = 30 * time.Millisecond
		_, err := c.doRaw(context.Background(), http.MethodGet, "/a/x", nil, true, 1<<20)
		if err == nil {
			t.Fatal("expected idle read error")
		}
	})

	t.Run("body over limit", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(strings.Repeat("x", 100)))
		}))
		defer srv.Close()
		c := NewClientWith(srv.URL, "Basic x", nil)
		_, err := c.doRaw(context.Background(), http.MethodGet, "/a/x", nil, true, 50)
		if err == nil {
			t.Fatal("expected limit error")
		}
	})
}

func TestCov95APIEndpointsSuccess(t *testing.T) {
	ctx := context.Background()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		switch {
		case strings.Contains(path, "/files/") && strings.HasSuffix(path, "/diff"):
			_, _ = w.Write([]byte(`)]}'
{"meta_a":{"name":"f.go"},"change_type":"MODIFIED"}`))
		case strings.Contains(path, "/revisions/") && strings.HasSuffix(path, "/comments"):
			_, _ = w.Write([]byte(`)]}'
null`))
		case strings.Contains(path, "/ported_comments"):
			_, _ = w.Write([]byte(`)]}'
{"f.go":[{"id":"p1","line":1}]}`))
		case strings.HasSuffix(path, "/comments") && r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`)]}'
{"f.go":[{"id":"c1"}]}`))
		case strings.Contains(path, "/drafts"):
			if r.Method == http.MethodDelete {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			if r.Method == http.MethodPut {
				_, _ = w.Write([]byte(`)]}'
{"id":"d1","message":"m"}`))
				return
			}
			_, _ = w.Write([]byte(`)]}'
null`))
		case strings.HasSuffix(path, "/mergeable"):
			_, _ = w.Write([]byte(`)]}'
{"mergeable":true}`))
		case strings.Contains(path, "/cherrypick"):
			_, _ = w.Write([]byte(`)]}'
{"_number":2}`))
		case strings.Contains(path, "/related"):
			_, _ = w.Write([]byte(`)]}'
{"changes":[]}`))
		case strings.Contains(path, "/rebase"):
			_, _ = w.Write([]byte(`)]}'
{"_number":1}`))
		case strings.Contains(path, "/review"):
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`)]}'
{}`))
		case strings.Contains(path, "/files") && strings.Contains(r.URL.RawQuery, "base="):
			_, _ = w.Write([]byte(`)]}'
{"f.go":{"status":"M"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := NewClientWith(srv.URL, "Basic x", nil)

	if _, err := c.GetFileDiff(ctx, "1", "f.go", "current", "1"); err != nil {
		t.Fatalf("GetFileDiff: %v", err)
	}
	if m, err := c.GetRevisionComments(ctx, "1", ""); err != nil || m == nil {
		t.Fatalf("GetRevisionComments: %+v %v", m, err)
	}
	if m, err := c.GetPortedComments(ctx, "1", ""); err != nil || len(m["f.go"]) != 1 {
		t.Fatalf("GetPortedComments: %+v %v", m, err)
	}
	if m, err := c.GetAllComments(ctx, "1"); err != nil || m["f.go"][0].ID != "c1" {
		t.Fatalf("GetAllComments: %+v %v", m, err)
	}
	if m, err := c.GetDrafts(ctx, "1"); err != nil || m == nil {
		t.Fatalf("GetDrafts: %+v %v", m, err)
	}
	if d, err := c.CreateDraft(ctx, "1", "", DraftInput{Path: "f.go", Line: 1, Message: "d"}); err != nil || d.ID != "d1" {
		t.Fatalf("CreateDraft: %+v %v", d, err)
	}
	if err := c.DeleteDraft(ctx, "1", "current", "d1"); err != nil {
		t.Fatalf("DeleteDraft: %v", err)
	}
	if mi, err := c.GetMergeable(ctx, "1", ""); err != nil || !mi.Mergeable {
		t.Fatalf("GetMergeable: %+v %v", mi, err)
	}
	if ch, err := c.CherryPickRevision(ctx, "1", "", CherryPickInput{Destination: "main"}); err != nil || ch.Number != 2 {
		t.Fatalf("CherryPick: %+v %v", ch, err)
	}
	if rel, err := c.GetRelatedChanges(ctx, "1", ""); err != nil || rel == nil {
		t.Fatalf("GetRelatedChanges: %+v %v", rel, err)
	}
	if _, err := c.RebaseChange(ctx, "1", RebaseOptions{Base: "main"}); err != nil {
		t.Fatalf("RebaseChange: %v", err)
	}
	if err := c.PostReviewToRevision(ctx, "1", "", ReviewInput{Message: "LGTM"}); err != nil {
		t.Fatalf("PostReviewToRevision: %v", err)
	}
	if files, err := c.GetFilesWithBase(ctx, "1", "current", "1"); err != nil || files["f.go"].Status != "M" {
		t.Fatalf("GetFilesWithBase: %+v %v", files, err)
	}
}

func TestCov95GetChangeDetailAndAttention(t *testing.T) {
	ctx := context.Background()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/detail") {
			_, _ = w.Write([]byte(`)]}'
{"_number":1,"subject":"ok"}`))
			return
		}
		if strings.Contains(r.URL.Path, "/attention") {
			_, _ = w.Write([]byte(`)]}'
{"101":{"account":{"_account_id":101},"reason":"please review"}}`))
		}
	}))
	defer srv.Close()
	c := NewClientWith(srv.URL, "Basic x", nil)
	ch, err := c.GetChangeDetail(ctx, "1")
	if err != nil || ch.Subject != "ok" {
		t.Fatalf("GetChangeDetail: %+v %v", ch, err)
	}
	attn, err := c.GetAttentionSet(ctx, "1")
	if err != nil || attn["101"].Reason != "please review" {
		t.Fatalf("GetAttentionSet: %+v %v", attn, err)
	}
}

func TestCov95ConvertToUnifiedDiffExtra(t *testing.T) {
	diff := &FileDiffContent{
		Content: []DiffContentSection{
			{AB: []string{"ctx"}},
			{A: []string{"old"}, B: []string{"new"}},
			{Skip: 5},
			{AB: []string{"tail"}},
		},
	}
	out := ConvertToUnifiedDiff(diff, "mix.go")
	if !strings.Contains(out, "@@") || strings.Contains(out, "\n\n\n") {
		t.Errorf("unified:\n%s", out)
	}
	if ConvertToUnifiedDiff(nil, "x") != "" {
		t.Error("nil diff")
	}
	hdr := &FileDiffContent{DiffHeader: []string{"custom header"}, Content: []DiffContentSection{{B: []string{"n"}}}}
	if !strings.Contains(ConvertToUnifiedDiff(hdr, "h.go"), "custom header") {
		t.Error("diff header path")
	}
	// doJSON response decode error branch via malformed JSON success status
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`)]}'
not-json`))
	}))
	defer srv.Close()
	c := NewClientWith(srv.URL, "Basic x", nil)
	var dest map[string]any
	err := c.doJSON(context.Background(), http.MethodGet, "/a/broken", nil, &dest)
	if err == nil {
		t.Fatal("expected JSON decode error")
	}
	assertErrKind(t, err, apperr.KindNetwork)
}

func TestCov95GetRobotCommentsNilMap(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`)]}'
null`))
	}))
	defer srv.Close()
	c := NewClientWith(srv.URL, "Basic x", nil)
	m, err := c.GetRobotComments(context.Background(), "1")
	if err != nil || m == nil || len(m) != 0 {
		t.Fatalf("robot comments nil map: %+v %v", m, err)
	}
}

func TestCov95RetryableGET503WithReset(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`)]}'
"ok"`))
	}))
	defer srv.Close()
	trip := &resetRoundTripper{base: srv.Client().Transport, reset: syscall.ECONNRESET}
	c := NewClientWith(srv.URL, "Basic x", trip)
	c.retryBase = time.Millisecond
	c.sleep = func(context.Context, time.Duration) error { return nil }
	ver, err := c.ServerVersion(context.Background())
	if err != nil || ver != "ok" {
		t.Fatalf("retry after 503: %q %v", ver, err)
	}
}

type resetRoundTripper struct {
	base  http.RoundTripper
	reset error
	calls atomic.Int32
}

func (t *resetRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.calls.Add(1) == 1 {
		return nil, t.reset
	}
	return t.base.RoundTrip(req)
}

func TestCov95RebaseChangeInvalidID(t *testing.T) {
	c := NewClientWith("http://example.com", "", nil)
	_, err := c.RebaseChange(context.Background(), "bad", RebaseOptions{})
	assertErrKind(t, err, apperr.KindValidation)
}

func TestCov95PostReviewPayload(t *testing.T) {
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	c := NewClientWith(srv.URL, "Basic x", nil)
	in := ReviewInput{Message: "ship", Labels: map[string]int{"Code-Review": 2}}
	if err := c.PostReviewToRevision(context.Background(), "1", "3", in); err != nil {
		t.Fatal(err)
	}
	var decoded ReviewInput
	if err := json.Unmarshal(body, &decoded); err != nil || decoded.Message != "ship" {
		t.Fatalf("posted body: %s err=%v", body, err)
	}
}
