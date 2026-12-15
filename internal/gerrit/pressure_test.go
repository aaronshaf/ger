package gerrit

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aaronshaf/ger/internal/apperr"
)

func TestClientConcurrencyHammerPressure(t *testing.T) {
	const (
		wantAuth = "Basic cHJlc3N1cmU6c2VjcmV0"
		wantUA   = "ger/pressure-test"
	)

	var (
		mu          sync.Mutex
		headerErrs  []string
		postCount   atomic.Int64
		totalReqs   atomic.Int64
		patchBody   = base64.StdEncoding.EncodeToString([]byte("diff --git a/f.go b/f.go\n@@ -1 +1 @@\n-old\n+new\n"))
		contentBody = base64.StdEncoding.EncodeToString([]byte("package main\nfunc main() {}\n"))
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		totalReqs.Add(1)
		if gotAuth := r.Header.Get("Authorization"); gotAuth != wantAuth {
			mu.Lock()
			headerErrs = append(headerErrs, fmt.Sprintf("%s %s Authorization=%q", r.Method, r.URL.Path, gotAuth))
			mu.Unlock()
		}
		if gotUA := r.Header.Get("User-Agent"); gotUA != wantUA {
			mu.Lock()
			headerErrs = append(headerErrs, fmt.Sprintf("%s %s User-Agent=%q", r.Method, r.URL.Path, gotUA))
			mu.Unlock()
		}

		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		switch {
		case strings.HasSuffix(r.URL.Path, "/detail"):
			_, _ = w.Write([]byte(")]}'\n{\"_number\":12345,\"subject\":\"pressure\",\"current_revision\":\"rev1\",\"revisions\":{\"rev1\":{\"_number\":1}}}\n"))
		case strings.HasSuffix(r.URL.Path, "/comments"):
			_, _ = w.Write([]byte(")]}'\n{\"a.go\":[{\"id\":\"c1\",\"patch_set\":1,\"line\":3,\"message\":\"ok\"}]}\n"))
		case strings.HasSuffix(r.URL.Path, "/drafts"):
			_, _ = w.Write([]byte(")]}'\n{\"a.go\":[{\"id\":\"d1\",\"patch_set\":1,\"line\":4,\"message\":\"draft\"}]}\n"))
		case strings.HasSuffix(r.URL.Path, "/patch"):
			_, _ = w.Write([]byte(patchBody))
		case strings.HasSuffix(r.URL.Path, "/mergeable"):
			_, _ = w.Write([]byte(")]}'\n{\"submit_type\":\"MERGE_IF_NECESSARY\",\"mergeable\":true}\n"))
		case r.URL.Path == "/a/changes/":
			_, _ = w.Write([]byte(")]}'\n[{\"_number\":12345,\"subject\":\"pressure\"}]\n"))
		case strings.HasSuffix(r.URL.Path, "/review") && r.Method == http.MethodPost:
			_, _ = io.ReadAll(r.Body)
			postCount.Add(1)
			_, _ = w.Write([]byte(")]}'\n{}\n"))
		case strings.HasSuffix(r.URL.Path, "/content"):
			_, _ = w.Write([]byte(contentBody))
		default:
			http.Error(w, "unexpected path: "+r.URL.Path, http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client := NewClientWith(srv.URL, wantAuth, nil)
	client.userAgent = wantUA

	const workers = 48
	const itersPerWorker = 4
	ctx := context.Background()

	var (
		wg   sync.WaitGroup
		errM sync.Mutex
		errs []error
	)
	recordErr := func(err error) {
		if err != nil {
			errM.Lock()
			errs = append(errs, err)
			errM.Unlock()
		}
	}

	for g := range workers {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			for iter := range itersPerWorker {
				op := (workerID + iter) % 8
				switch op {
				case 0:
					ch, err := client.GetChangeDetail(ctx, "12345")
					if err != nil {
						recordErr(err)
					} else if ch.Number != 12345 {
						recordErr(fmt.Errorf("GetChangeDetail number = %d", ch.Number))
					}
				case 1:
					cm, err := client.GetAllComments(ctx, "12345")
					if err != nil {
						recordErr(err)
					} else if len(cm["a.go"]) != 1 {
						recordErr(fmt.Errorf("GetAllComments len = %d", len(cm["a.go"])))
					}
				case 2:
					dr, err := client.GetDrafts(ctx, "12345")
					if err != nil {
						recordErr(err)
					} else if len(dr["a.go"]) != 1 {
						recordErr(fmt.Errorf("GetDrafts len = %d", len(dr["a.go"])))
					}
				case 3:
					p, err := client.GetPatch(ctx, "12345", "current")
					if err != nil {
						recordErr(err)
					} else if !strings.Contains(p, "diff --git") {
						recordErr(fmt.Errorf("GetPatch unexpected = %q", p))
					}
				case 4:
					m, err := client.GetMergeable(ctx, "12345", "current")
					if err != nil {
						recordErr(err)
					} else if !m.Mergeable {
						recordErr(errors.New("GetMergeable = false"))
					}
				case 5:
					list, err := client.ListChanges(ctx, "is:open")
					if err != nil {
						recordErr(err)
					} else if len(list) != 1 {
						recordErr(fmt.Errorf("ListChanges len = %d", len(list)))
					}
				case 6:
					err := client.PostReview(ctx, "12345", ReviewInput{Message: fmt.Sprintf("w%d-%d", workerID, iter)})
					recordErr(err)
				case 7:
					b, err := client.GetFileContent(ctx, "12345", "current", "a.go", 0)
					if err != nil {
						recordErr(err)
					} else if !strings.Contains(string(b), "package main") {
						recordErr(fmt.Errorf("GetFileContent unexpected = %q", string(b)))
					}
				}
			}
		}(g)
	}
	wg.Wait()

	if len(errs) > 0 {
		t.Fatalf("concurrency hammer recorded %d errors; first: %v", len(errs), errs[0])
	}
	if len(headerErrs) > 0 {
		t.Fatalf("header corruption detected (%d): %v", len(headerErrs), headerErrs[:min(5, len(headerErrs))])
	}
	if got := totalReqs.Load(); got != workers*itersPerWorker {
		t.Fatalf("total requests = %d, want %d", got, workers*itersPerWorker)
	}
	if postCount.Load() == 0 {
		t.Fatal("expected PostReview calls to execute")
	}
}

func TestHostileHTTPResponsesPressure(t *testing.T) {
	ctx := context.Background()

	t.Run("slow-drip idle timeout", func(t *testing.T) {
		handlerDone := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer close(handlerDone)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(")]}'\n{\"_number\":"))
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			// Wait until client closes connection on idle timeout.
			<-r.Context().Done()
		}))
		defer srv.Close()

		c := NewClientWith(srv.URL, "Basic x", nil)
		c.idle = 50 * time.Millisecond
		c.retries = 0

		_, err := c.GetChange(ctx, "12345")
		ae, ok := apperr.As(err)
		if !ok || ae.Kind != apperr.KindNetwork {
			t.Fatalf("expected KindNetwork error, got %T: %v", err, err)
		}
		if !strings.Contains(ae.Message, "stopped sending data") {
			t.Fatalf("expected idle timeout message, got %q", ae.Message)
		}

		select {
		case <-handlerDone:
		case <-time.After(2 * time.Second):
			t.Fatal("server handler did not observe clean connection close after idle timeout")
		}
	})

	t.Run("oversized JSON and text responses rejected early", func(t *testing.T) {
		var jsonBytesRead, textBytesRead atomic.Int64
		// Use a custom RoundTripper backed by a counting reader over a 1MB
		// stream so early termination is deterministic regardless of OS TCP
		// socket buffer sizes.
		rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
			var body string
			var counter *atomic.Int64
			if strings.HasSuffix(req.URL.Path, "/patch") {
				body = strings.Repeat("A", 1<<20)
				counter = &textBytesRead
			} else {
				body = ")]}'\n{\"subject\":\"" + strings.Repeat("A", 1<<20) + "\"}"
				counter = &jsonBytesRead
			}
			r := strings.NewReader(body)
			rc := &countingReadCloser{
				read: func(p []byte) (int, error) {
					n, err := r.Read(p)
					counter.Add(int64(n))
					return n, err
				},
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       rc,
				Request:    req,
			}, nil
		})

		c := NewClientWith("https://gerrit.example.test", "Basic x", rt)
		c.maxJSON = 1024
		c.maxText = 1024
		c.retries = 0

		_, err := c.GetChange(ctx, "12345")
		ae, ok := apperr.As(err)
		if !ok || ae.Kind != apperr.KindNetwork || !strings.Contains(ae.Message, "exceeds") {
			t.Fatalf("oversized JSON: got err=%v", err)
		}
		if read := jsonBytesRead.Load(); read > 1025 {
			t.Errorf("oversized JSON read %d bytes, want <= 1025", read)
		}

		_, err = c.GetPatch(ctx, "12345", "current")
		ae, ok = apperr.As(err)
		if !ok || ae.Kind != apperr.KindNetwork || !strings.Contains(ae.Message, "exceeds") {
			t.Fatalf("oversized text: got err=%v", err)
		}
		if read := textBytesRead.Load(); read > 1025 {
			t.Errorf("oversized text read %d bytes, want <= 1025", read)
		}
	})

	t.Run("mid-body connection hijack close", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hj, ok := w.(http.Hijacker)
			if !ok {
				t.Error("ResponseWriter does not implement http.Hijacker")
				return
			}
			conn, bufw, err := hj.Hijack()
			if err != nil {
				t.Errorf("Hijack error: %v", err)
				return
			}
			_, _ = bufw.WriteString("HTTP/1.1 200 OK\r\nContent-Length: 1000\r\nContent-Type: application/json\r\n\r\n)]}'\n{\"_number\":12")
			_ = bufw.Flush()
			_ = conn.Close()
		}))
		defer srv.Close()

		c := NewClientWith(srv.URL, "Basic x", nil)
		c.retries = 0
		_, err := c.GetChange(ctx, "12345")
		ae, ok := apperr.As(err)
		if !ok || ae.Kind != apperr.KindNetwork {
			t.Fatalf("expected KindNetwork on truncated hijacked body, got %T: %v", err, err)
		}
	})

	t.Run("missing XSSI, corrupted JSON, HTML status errors, invalid base64", func(t *testing.T) {
		var mode atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch mode.Load() {
			case 1:
				// Valid JSON without XSSI prefix: parses cleanly.
				_, _ = w.Write([]byte(`{"_number":12345,"subject":"no-xssi"}`))
			case 2:
				// Corrupted JSON without XSSI prefix.
				_, _ = w.Write([]byte(`{"_number":12345,`))
			case 3:
				// Corrupted JSON with XSSI prefix.
				_, _ = w.Write([]byte(")]}'\n{not-json"))
			case 4:
				w.Header().Set("Content-Type", "text/html")
				w.WriteHeader(http.StatusBadGateway)
				_, _ = w.Write([]byte("<html><body>502 Bad Gateway</body></html>"))
			case 5:
				w.Header().Set("Content-Type", "text/html")
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte("<html><body>503 Service Unavailable</body></html>"))
			case 6:
				w.Header().Set("Content-Type", "text/html")
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte("<html><body>401 Unauthorized</body></html>"))
			case 7:
				w.Header().Set("Content-Type", "text/html")
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte("<html><body>403 Forbidden</body></html>"))
			case 8:
				w.Header().Set("Content-Type", "text/html")
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte("<html><body>409 Conflict</body></html>"))
			case 9:
				w.Header().Set("Content-Type", "text/html")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte("<html><body>429 Too Many Requests</body></html>"))
			case 10:
				_, _ = w.Write([]byte("not!valid!base64==="))
			}
		}))
		defer srv.Close()

		c := NewClientWith(srv.URL, "Basic x", nil)
		c.retries = 0

		mode.Store(1)
		ch, err := c.GetChange(ctx, "12345")
		if err != nil || ch.Subject != "no-xssi" {
			t.Fatalf("valid JSON without XSSI: ch=%+v err=%v", ch, err)
		}

		for _, m := range []int32{2, 3} {
			mode.Store(m)
			_, err := c.GetChange(ctx, "12345")
			if ae, ok := apperr.As(err); !ok || ae.Kind != apperr.KindNetwork {
				t.Fatalf("mode %d expected KindNetwork, got %v", m, err)
			}
		}

		statusCases := []struct {
			mode int32
			code int
			kind apperr.Kind
		}{
			{4, http.StatusBadGateway, apperr.KindNetwork},
			{5, http.StatusServiceUnavailable, apperr.KindNetwork},
			{6, http.StatusUnauthorized, apperr.KindAuth},
			{7, http.StatusForbidden, apperr.KindAuth},
			{8, http.StatusConflict, apperr.KindValidation},
			{9, http.StatusTooManyRequests, apperr.KindNetwork},
		}
		for _, tc := range statusCases {
			mode.Store(tc.mode)
			_, err := c.GetChange(ctx, "12345")
			ae, ok := apperr.As(err)
			if !ok || ae.Kind != tc.kind || ae.StatusCode != tc.code {
				t.Fatalf("status %d: got kind=%v code=%d err=%v", tc.code, ae.Kind, ae.StatusCode, err)
			}
			if !strings.Contains(ae.Message, "<html>") {
				t.Errorf("status %d: expected HTML body in message, got %q", tc.code, ae.Message)
			}
		}

		mode.Store(10)
		if _, err := c.GetFileContent(ctx, "12345", "current", "a.go", 0); err == nil {
			t.Fatal("expected error for invalid base64 in GetFileContent")
		} else if ae, ok := apperr.As(err); !ok || ae.Kind != apperr.KindNetwork {
			t.Fatalf("GetFileContent invalid base64 kind = %v, want KindNetwork", err)
		}
		if _, err := c.GetPatch(ctx, "12345", "current"); err == nil {
			t.Fatal("expected error for invalid base64 in GetPatch")
		} else if ae, ok := apperr.As(err); !ok || ae.Kind != apperr.KindNetwork {
			t.Fatalf("GetPatch invalid base64 kind = %v, want KindNetwork", err)
		}
	})

	t.Run("cross-host/port redirect strips Authorization header", func(t *testing.T) {
		var (
			targetSawAuth atomic.Bool
			targetHit     atomic.Bool
			targetAuthVal atomic.Value
		)
		target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			targetHit.Store(true)
			auth := r.Header.Get("Authorization")
			targetAuthVal.Store(auth)
			if auth != "" {
				targetSawAuth.Store(true)
			}
			_, _ = w.Write([]byte(")]}'\n{\"_account_id\":1001,\"name\":\"Redirected\"}\n"))
		}))
		defer target.Close()

		// Redirect from 127.0.0.1:<portA> to 127.0.0.1:<portB> (different port)
		// and also test a synthetic hostname redirect (127.0.0.1 -> localhost).
		origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, target.URL+"/a/accounts/self", http.StatusFound)
		}))
		defer origin.Close()

		c := NewClientWith(origin.URL, "Basic c2VjcmV0", nil)
		acct, err := c.TestConnection(ctx)
		if err != nil {
			t.Fatalf("TestConnection across redirect failed: %v", err)
		}
		if !targetHit.Load() || acct.Name != "Redirected" {
			t.Fatalf("expected target to serve redirected request, hit=%v acct=%+v", targetHit.Load(), acct)
		}
		if targetSawAuth.Load() {
			t.Fatalf("Authorization leaked across redirect: %q", targetAuthVal.Load())
		}

		// Also verify cross-hostname redirect through Client.http via roundTripFunc.
		var sawAuthOnOtherHost atomic.Bool
		rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if req.URL.Host == "evil.example.net" {
				if req.Header.Get("Authorization") != "" {
					sawAuthOnOtherHost.Store(true)
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(")]}'\n{\"_account_id\":1,\"name\":\"Other\"}")),
					Header:     make(http.Header),
					Request:    req,
				}, nil
			}
			h := make(http.Header)
			h.Set("Location", "https://evil.example.net/a/accounts/self")
			return &http.Response{
				StatusCode: http.StatusFound,
				Body:       io.NopCloser(strings.NewReader("")),
				Header:     h,
				Request:    req,
			}, nil
		})
		cHost := NewClientWith("https://gerrit.example.com", "Basic c2VjcmV0", rt)
		if _, err := cHost.TestConnection(ctx); err != nil {
			t.Fatalf("cross-host redirect transport test err: %v", err)
		}
		if sawAuthOnOtherHost.Load() {
			t.Fatal("Authorization header leaked on cross-host redirect")
		}
	})

	t.Run("HTTPS to HTTP downgrade redirect refused", func(t *testing.T) {
		firstReq, _ := http.NewRequest(http.MethodGet, "https://gerrit.example.com/a/accounts/self", nil)
		firstReq.Header.Set("Authorization", "Basic c2VjcmV0")
		downgradeReq, _ := http.NewRequest(http.MethodGet, "http://gerrit.example.com/a/accounts/self", nil)
		if err := guardRedirect(downgradeReq, []*http.Request{firstReq}); err == nil {
			t.Fatal("guardRedirect allowed https -> http downgrade")
		}

		rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
			h := make(http.Header)
			h.Set("Location", "http://gerrit.example.com/a/accounts/self")
			return &http.Response{
				StatusCode: http.StatusMovedPermanently,
				Body:       io.NopCloser(strings.NewReader("")),
				Header:     h,
				Request:    req,
			}, nil
		})
		c := NewClientWith("https://gerrit.example.com", "Basic c2VjcmV0", rt)
		c.retries = 0
		_, err := c.TestConnection(ctx)
		ae, ok := apperr.As(err)
		if !ok || ae.Kind != apperr.KindNetwork || !strings.Contains(err.Error(), "https to http") {
			t.Fatalf("expected https->http refusal error, got %v", err)
		}
	})

	t.Run("retry storm: GET retries 503 and 429, POST never retries 503", func(t *testing.T) {
		var getCalls, postCalls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet {
				switch getCalls.Add(1) {
				case 1:
					w.WriteHeader(http.StatusServiceUnavailable)
				case 2:
					w.WriteHeader(http.StatusTooManyRequests)
				default:
					_, _ = w.Write([]byte(")]}'\n{\"_account_id\":1,\"name\":\"Recovered\"}\n"))
				}
				return
			}
			postCalls.Add(1)
			w.WriteHeader(http.StatusServiceUnavailable)
		}))
		defer srv.Close()

		c := NewClientWith(srv.URL, "Basic x", nil)
		c.retries = 2
		c.retryBase = time.Millisecond
		c.sleep = func(context.Context, time.Duration) error { return nil }

		acct, err := c.TestConnection(ctx)
		if err != nil || acct.Name != "Recovered" || getCalls.Load() != 3 {
			t.Fatalf("GET retry storm: acct=%+v err=%v calls=%d", acct, err, getCalls.Load())
		}

		err = c.PostReview(ctx, "12345", ReviewInput{Message: "no-dup"})
		ae, ok := apperr.As(err)
		if !ok || ae.Kind != apperr.KindNetwork || ae.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("POST 503: got err=%v", err)
		}
		if postCalls.Load() != 1 {
			t.Fatalf("POST retried %d times, want exactly 1 attempt", postCalls.Load())
		}
	})
}

func TestAlgorithmicScalePressure(t *testing.T) {
	t.Run("1000 comments with 50-deep chain, cycle, orphans, duplicates", func(t *testing.T) {
		tr := true
		fa := false
		comments := make([]CommentInfo, 0, 1000)

		// 1. 50-deep reply chain: c_chain_0 <- c_chain_1 <- ... <- c_chain_49
		for i := range 50 {
			parent := ""
			if i > 0 {
				parent = fmt.Sprintf("c_chain_%d", i-1)
			}
			unres := tr
			if i == 49 {
				unres = fa
			}
			comments = append(comments, CommentInfo{
				ID:         fmt.Sprintf("c_chain_%d", i),
				Path:       "src/deep.go",
				PatchSet:   1 + (i % 5),
				Line:       10,
				InReplyTo:  parent,
				Updated:    fmt.Sprintf("2026-01-01 00:%02d:00", i),
				Unresolved: &unres,
				Message:    fmt.Sprintf("chain-%d", i),
			})
		}

		// 2. 3-node cycle: cyc_a -> cyc_b -> cyc_c -> cyc_a
		comments = append(comments,
			CommentInfo{ID: "cyc_a", Path: "src/cyc.go", PatchSet: 1, Line: 1, InReplyTo: "cyc_c", Updated: "2026-01-02 00:00:01", Unresolved: &tr},
			CommentInfo{ID: "cyc_b", Path: "src/cyc.go", PatchSet: 1, Line: 1, InReplyTo: "cyc_a", Updated: "2026-01-02 00:00:02", Unresolved: &tr},
			CommentInfo{ID: "cyc_c", Path: "src/cyc.go", PatchSet: 1, Line: 1, InReplyTo: "cyc_b", Updated: "2026-01-02 00:00:03", Unresolved: &fa},
		)

		// 3. Orphaned replies (parent does not exist)
		for i := range 20 {
			comments = append(comments, CommentInfo{
				ID:         fmt.Sprintf("orphan_%d", i),
				Path:       "src/orphan.go",
				PatchSet:   1,
				Line:       i + 1,
				InReplyTo:  fmt.Sprintf("missing_parent_%d", i),
				Updated:    fmt.Sprintf("2026-01-03 00:00:%02d", i),
				Unresolved: &tr,
			})
		}

		// 4. Duplicate IDs (5 duplicates)
		for i := range 5 {
			comments = append(comments, CommentInfo{
				ID:         fmt.Sprintf("dup_%d", i),
				Path:       "src/dup.go",
				PatchSet:   1,
				Line:       i + 1,
				Updated:    "2026-01-04 00:00:01",
				Unresolved: &tr,
				Message:    "first",
			})
			comments = append(comments, CommentInfo{
				ID:         fmt.Sprintf("dup_%d", i),
				Path:       "src/dup.go",
				PatchSet:   2,
				Line:       i + 1,
				Updated:    "2026-01-04 00:00:02",
				Unresolved: &fa,
				Message:    "second",
			})
		}

		// 5. Fill up to 1,000 comments with normal 2-message threads.
		for idx := len(comments); idx < 1000; idx++ {
			id := fmt.Sprintf("bulk_%d", idx)
			parent := ""
			if idx%2 == 1 && idx > 0 {
				parent = fmt.Sprintf("bulk_%d", idx-1)
			}
			comments = append(comments, CommentInfo{
				ID:         id,
				Path:       fmt.Sprintf("pkg/f%d.go", idx%25),
				PatchSet:   1 + (idx % 3),
				Line:       (idx % 200) + 1,
				InReplyTo:  parent,
				Updated:    fmt.Sprintf("2026-01-05 %02d:%02d:%02d", (idx/3600)%24, (idx/60)%60, idx%60),
				Unresolved: &tr,
			})
		}
		if len(comments) != 1000 {
			t.Fatalf("setup count = %d, want 1000", len(comments))
		}

		expectedUnique := make(map[string]bool, len(comments))
		for _, c := range comments {
			expectedUnique[c.ID] = true
		}

		start := time.Now()
		threads := BuildCommentThreads(comments)
		elapsed := time.Since(start)
		if elapsed > time.Second {
			t.Fatalf("BuildCommentThreads(1000) took %v, want <1s", elapsed)
		}

		seen := make(map[string]bool, len(expectedUnique))
		foundDeep50 := false
		foundCycle3 := false
		for _, th := range threads {
			if len(th.Comments) == 50 && th.Root.ID == "c_chain_0" {
				foundDeep50 = true
				if th.Unresolved {
					t.Error("50-deep chain should be resolved by c_chain_49")
				}
			}
			if len(th.Comments) == 3 && (th.Root.ID == "cyc_a" || th.Root.ID == "cyc_b" || th.Root.ID == "cyc_c") {
				foundCycle3 = true
			}
			for _, c := range th.Comments {
				seen[c.ID] = true
			}
		}
		if !foundDeep50 {
			t.Error("50-deep reply chain thread missing or broken")
		}
		if !foundCycle3 {
			t.Error("3-node cycle thread missing or broken")
		}
		if len(seen) != len(expectedUnique) {
			t.Fatalf("unique comments in threads = %d, want %d (dropped comments!)", len(seen), len(expectedUnique))
		}
	})

	t.Run("200-file multi-thousand-line DiffInfo conversion", func(t *testing.T) {
		const numFiles = 200
		diffs := make([]*FileDiffContent, numFiles)
		for f := range numFiles {
			diffs[f] = &FileDiffContent{
				Content: []DiffContentSection{
					{AB: []string{"package p", "import \"fmt\"", "func init() {}", "// ctx4"}},
					{A: []string{fmt.Sprintf("oldA_%d_1", f), fmt.Sprintf("oldA_%d_2", f)}, B: []string{fmt.Sprintf("newB_%d_1", f), fmt.Sprintf("newB_%d_2", f), fmt.Sprintf("newB_%d_3", f)}},
					{AB: []string{"// mid1", "// mid2", "// mid3", "// mid4", "// mid5", "// mid6", "// mid7", "// mid8"}},
					{Skip: 40},
					{AB: []string{"// tail1", "// tail2", "// tail3"}},
					{A: []string{fmt.Sprintf("oldC_%d", f)}, B: []string{fmt.Sprintf("newC_%d", f)}},
					{AB: []string{"// end1", "// end2"}},
				},
			}
		}

		start := time.Now()
		for f, d := range diffs {
			path := fmt.Sprintf("pkg/dir%d/file_%d.go", f%10, f)
			out := ConvertToUnifiedDiff(d, path)
			if !strings.Contains(out, "diff --git a/"+path+" b/"+path) {
				t.Fatalf("file %d missing diff header", f)
			}
			if strings.Count(out, "@@ ") != 2 {
				t.Fatalf("file %d hunk count = %d, want 2:\n%s", f, strings.Count(out, "@@ "), out)
			}
			if !strings.Contains(out, fmt.Sprintf("-oldA_%d_1", f)) ||
				!strings.Contains(out, fmt.Sprintf("+newB_%d_3", f)) ||
				!strings.Contains(out, fmt.Sprintf("-oldC_%d", f)) ||
				!strings.Contains(out, fmt.Sprintf("+newC_%d", f)) {
				t.Fatalf("file %d missing changed lines:\n%s", f, out)
			}
		}
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("ConvertToUnifiedDiff x200 took %v, want <1s", elapsed)
		}
	})

	t.Run("FetchMergedChanges pagination boundaries", func(t *testing.T) {
		ctx := context.Background()

		// Multi-page with _more_changes: true on pages 1 & 2, then empty final page.
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			startParam, _ := strconv.Atoi(r.URL.Query().Get("S"))
			switch startParam {
			case 0:
				_, _ = w.Write([]byte(")]}'\n[{\"_number\":1,\"project\":\"p\"},{\"_number\":2,\"project\":\"p\",\"_more_changes\":true}]\n"))
			case 2:
				_, _ = w.Write([]byte(")]}'\n[{\"_number\":3,\"project\":\"p\"},{\"_number\":4,\"project\":\"p\",\"_more_changes\":true}]\n"))
			case 4:
				_, _ = w.Write([]byte(")]}'\n[]\n"))
			default:
				t.Errorf("unexpected S=%d pagination request", startParam)
				_, _ = w.Write([]byte(")]}'\n[]\n"))
			}
		}))
		defer srv.Close()

		c := NewClientWith(srv.URL, "Basic x", nil)
		all, capped, err := c.FetchMergedChanges(ctx, MergedChangesOptions{After: "2026-01-01", MaxResults: 500})
		if err != nil {
			t.Fatalf("FetchMergedChanges multi-page err: %v", err)
		}
		if capped || len(all) != 4 || calls.Load() != 3 {
			t.Fatalf("multi-page result: len=%d capped=%v calls=%d", len(all), capped, calls.Load())
		}

		// Exact MaxResults cap with _more_changes: true -> capped == true, stops after 1 page.
		var capCalls atomic.Int32
		srvCap := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			capCalls.Add(1)
			list := []ChangeInfo{
				{Number: 10}, {Number: 11}, {Number: 12, MoreChanges: true},
			}
			b, _ := json.Marshal(list)
			_, _ = w.Write(append([]byte(")]}'\n"), b...))
		}))
		defer srvCap.Close()

		cCap := NewClientWith(srvCap.URL, "Basic x", nil)
		cappedList, isCapped, err := cCap.FetchMergedChanges(ctx, MergedChangesOptions{After: "2026-01-01", MaxResults: 3})
		if err != nil {
			t.Fatalf("FetchMergedChanges cap err: %v", err)
		}
		if !isCapped || len(cappedList) != 3 || capCalls.Load() != 1 {
			t.Fatalf("cap result: len=%d capped=%v calls=%d", len(cappedList), isCapped, capCalls.Load())
		}
	})
}

type countingReadCloser struct {
	read func([]byte) (int, error)
}

func (c *countingReadCloser) Read(p []byte) (int, error) { return c.read(p) }
func (c *countingReadCloser) Close() error               { return nil }
