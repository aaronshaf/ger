package mcp

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func newTestTransport(t *testing.T, cfg HTTPConfig, loopback bool, opts ...Option) *httpTransport {
	t.Helper()
	runner := func(_ context.Context, args []string, _, _, _ string) (string, string, int) {
		return `{"status":"success"}`, "", 0
	}
	return &httpTransport{s: NewServer("9.9.9", runner, opts...), cfg: cfg, loopback: loopback, sem: make(chan struct{}, 2)}
}

func doPost(tr *httpTransport, body string, mods ...func(*http.Request)) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	req.Host = "127.0.0.1:8787"
	for _, m := range mods {
		m(req)
	}
	rec := httptest.NewRecorder()
	tr.ServeHTTP(rec, req)
	return rec
}

func TestHTTPInitializeAndToolCall(t *testing.T) {
	tr := newTestTransport(t, HTTPConfig{}, true)
	rec := doPost(tr, "{\n \"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"initialize\",\"params\":{}\n}")
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "application/json" || !strings.Contains(rec.Body.String(), `"name":"ger"`) {
		t.Fatalf("initialize = %d %q", rec.Code, rec.Body.String())
	}

	call := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"gerrit_profiles","arguments":{}}}`
	rec = doPost(tr, call)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"isError":false`) {
		t.Fatalf("call = %d %q", rec.Code, rec.Body.String())
	}

	progress := `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"gerrit_profiles","arguments":{},"_meta":{"progressToken":"p1"}}}`
	rec = doPost(tr, progress)
	body := rec.Body.String()
	if rec.Header().Get("Content-Type") != "text/event-stream" || strings.Count(body, "event: message") < 3 || !strings.Contains(body, "notifications/progress") {
		t.Fatalf("progress = %q %q", rec.Header().Get("Content-Type"), body)
	}

	rec = doPost(tr, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	if rec.Code != http.StatusAccepted || rec.Body.Len() != 0 {
		t.Fatalf("notification = %d %q", rec.Code, rec.Body.String())
	}
}

func TestHTTPEventStream(t *testing.T) {
	tr := newTestTransport(t, HTTPConfig{}, true)
	rec := doPost(tr, `{"jsonrpc":"2.0","id":4,"method":"events/stream","params":{"name":"unknown.event"}}`)
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "text/event-stream" || !strings.Contains(rec.Body.String(), "data: {") {
		t.Fatalf("stream = %d %q", rec.Code, rec.Body.String())
	}
	if tr.streams.Load() != 0 {
		t.Fatalf("stream counter leaked: %d", tr.streams.Load())
	}
	tr.streams.Store(maxConcurrentStreams)
	rec = doPost(tr, `{"jsonrpc":"2.0","id":4,"method":"events/stream","params":{"name":"unknown.event"}}`)
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") == "" || tr.streams.Load() != maxConcurrentStreams {
		t.Fatalf("stream limit = %d counter %d", rec.Code, tr.streams.Load())
	}
}

func TestHTTPRejections(t *testing.T) {
	tr := newTestTransport(t, HTTPConfig{Token: "s3cret", AllowedOrigins: []string{"https://ide.example"}}, true)
	auth := func(r *http.Request) { r.Header.Set("Authorization", "Bearer s3cret") }
	ping := `{"jsonrpc":"2.0","id":1,"method":"ping"}`

	if rec := doPost(tr, ping, auth); rec.Code != 200 {
		t.Fatalf("authorized ping = %d", rec.Code)
	}
	if rec := doPost(tr, ping); rec.Code != 401 || rec.Header().Get("WWW-Authenticate") != "Bearer" {
		t.Fatalf("missing token = %d", rec.Code)
	}
	if rec := doPost(tr, ping, func(r *http.Request) { r.Header.Set("Authorization", "Bearer nope") }); rec.Code != 401 {
		t.Fatalf("wrong token = %d", rec.Code)
	}
	if rec := doPost(tr, ping, auth, func(r *http.Request) { r.Host = "evil.example" }); rec.Code != 403 {
		t.Fatalf("bad host = %d", rec.Code)
	}
	if rec := doPost(tr, ping, auth, func(r *http.Request) { r.Host = "localhost" }); rec.Code != 200 {
		t.Fatalf("host without port = %d", rec.Code)
	}
	for origin, want := range map[string]int{
		"https://evil.example":  403,
		"https://ide.example":   200,
		"http://localhost:5173": 200,
		"http://[::1]:3000":     200,
		"%zz":                   403,
	} {
		if rec := doPost(tr, ping, auth, func(r *http.Request) { r.Header.Set("Origin", origin) }); rec.Code != want {
			t.Fatalf("origin %q = %d, want %d", origin, rec.Code, want)
		}
	}

	open := newTestTransport(t, HTTPConfig{Token: "x"}, false)
	if rec := doPost(open, ping, func(r *http.Request) {
		r.Host = "ger.example.com"
		r.Header.Set("Authorization", "Bearer x")
	}); rec.Code != 200 {
		t.Fatalf("non-loopback host = %d", rec.Code)
	}

	for _, c := range []struct {
		name, method, path string
		want               int
	}{
		{"get", http.MethodGet, "/mcp", 405},
		{"wrong path", http.MethodPost, "/other", 404},
	} {
		req := httptest.NewRequest(c.method, c.path, nil)
		req.Host = "127.0.0.1"
		rec := httptest.NewRecorder()
		tr.ServeHTTP(rec, req)
		if rec.Code != c.want {
			t.Fatalf("%s = %d", c.name, rec.Code)
		}
	}
}

type httpErrReader struct{}

func (httpErrReader) Read([]byte) (int, error) { return 0, errors.New("boom") }

func TestHTTPBodyErrors(t *testing.T) {
	tr := newTestTransport(t, HTTPConfig{}, true)
	big := `{"jsonrpc":"2.0","id":1,"method":"ping","params":"` + strings.Repeat("a", httpMaxBody) + `"}`
	if rec := doPost(tr, big); rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("big = %d", rec.Code)
	}
	req := httptest.NewRequest(http.MethodPost, "/mcp", httpErrReader{})
	req.Host = "127.0.0.1"
	rec := httptest.NewRecorder()
	tr.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "cannot read") {
		t.Fatalf("read error = %d %q", rec.Code, rec.Body.String())
	}
	for body, want := range map[string]string{
		`{`:   "Parse error",
		`[]`:  "Invalid Request",
		`"x"`: "Invalid Request",
	} {
		rec := doPost(tr, body)
		if rec.Code != 400 || !strings.Contains(rec.Body.String(), want) {
			t.Fatalf("%q = %d %q", body, rec.Code, rec.Body.String())
		}
	}
}

func TestHTTPConcurrencyLimit(t *testing.T) {
	tr := newTestTransport(t, HTTPConfig{}, true)
	tr.sem <- struct{}{}
	tr.sem <- struct{}{}
	rec := doPost(tr, `{"jsonrpc":"2.0","id":1,"method":"ping"}`)
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") != "1" {
		t.Fatalf("limit = %d", rec.Code)
	}
}

type failingRW struct{ header http.Header }

func (f failingRW) Header() http.Header       { return f.header }
func (f failingRW) Write([]byte) (int, error) { return 0, errors.New("closed") }
func (f failingRW) WriteHeader(int)           {}

func TestSSEWriterWriteError(t *testing.T) {
	sw := &sseWriter{w: failingRW{header: http.Header{}}}
	if _, err := sw.Write([]byte("{}\n")); err == nil {
		t.Fatal("expected write error")
	}
}

func TestServeHTTPLifecycle(t *testing.T) {
	runner := func(context.Context, []string, string, string, string) (string, string, int) { return "{}", "", 0 }
	s := NewServer("1.0.0", runner)

	if err := s.ServeHTTP(context.Background(), HTTPConfig{Addr: "nope"}, nil); err == nil {
		t.Fatal("bad address should fail")
	}
	if err := s.ServeHTTP(context.Background(), HTTPConfig{Addr: "0.0.0.0:0"}, nil); err == nil || !strings.Contains(err.Error(), "bearer token") {
		t.Fatalf("non-loopback without token = %v", err)
	}
	occupied, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer occupied.Close()
	if err := s.ServeHTTP(context.Background(), HTTPConfig{Addr: occupied.Addr().String()}, nil); err == nil {
		t.Fatal("occupied port should fail")
	}

	ctx, cancel := context.WithCancel(context.Background())
	addrCh := make(chan net.Addr, 1)
	done := make(chan error, 1)
	go func() {
		done <- s.ServeHTTP(ctx, HTTPConfig{Addr: "127.0.0.1:0", MaxConcurrent: 1}, func(a net.Addr) { addrCh <- a })
	}()
	addr := <-addrCh
	resp, err := http.Post("http://"+addr.String()+"/mcp", "application/json", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(data), `"result"`) {
		t.Fatalf("live ping = %d %q", resp.StatusCode, data)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("shutdown err = %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("server did not stop")
	}
}

type badListener struct{ net.Listener }

func (badListener) Accept() (net.Conn, error) { return nil, errors.New("accept failed") }

func TestServeHTTPListenerAcceptError(t *testing.T) {
	inner, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer inner.Close()
	s := NewServer("1", nil)
	if err := s.ServeHTTPListener(context.Background(), badListener{inner}, HTTPConfig{}); err == nil || !strings.Contains(err.Error(), "accept failed") {
		t.Fatalf("err = %v", err)
	}
}
