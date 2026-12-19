package mcp

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"
)

const (
	httpEndpoint             = "/mcp"
	httpMaxBody              = 4 << 20
	defaultHTTPMaxConcurrent = 8
	httpShutdownGrace        = 5 * time.Second
)

// HTTPConfig configures the Streamable HTTP transport.
type HTTPConfig struct {
	// Addr is the listen address, for example 127.0.0.1:8787.
	Addr string
	// Token, when set, is required as a bearer token. It is mandatory for non-loopback addresses.
	Token string
	// AllowedOrigins lists extra Origin values accepted besides loopback origins.
	AllowedOrigins []string
	// MaxConcurrent caps simultaneous requests; zero uses the default.
	MaxConcurrent int
}

// ServeHTTP listens on cfg.Addr and serves MCP over POST /mcp until ctx ends.
// ready, when non-nil, receives the bound address.
func (s *Server) ServeHTTP(ctx context.Context, cfg HTTPConfig, ready func(net.Addr)) error {
	host, _, err := net.SplitHostPort(cfg.Addr)
	if err != nil {
		return fmt.Errorf("invalid --http address %q: %w", cfg.Addr, err)
	}
	if !isLoopbackHost(host) && cfg.Token == "" {
		return errors.New("a bearer token (GER_MCP_TOKEN) is required to listen on a non-loopback address")
	}
	ln, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		return err
	}
	if ready != nil {
		ready(ln.Addr())
	}
	return s.ServeHTTPListener(ctx, ln, cfg)
}

// ServeHTTPListener serves MCP over POST /mcp on ln until ctx ends.
func (s *Server) ServeHTTPListener(ctx context.Context, ln net.Listener, cfg HTTPConfig) error {
	limit := cfg.MaxConcurrent
	if limit <= 0 {
		limit = defaultHTTPMaxConcurrent
	}
	host, _, _ := net.SplitHostPort(ln.Addr().String())
	t := &httpTransport{
		s:        s,
		cfg:      cfg,
		loopback: isLoopbackHost(host),
		sem:      make(chan struct{}, limit),
	}
	srv := &http.Server{
		Handler:           t,
		ReadHeaderTimeout: 10 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), httpShutdownGrace)
			defer cancel()
			_ = srv.Shutdown(sctx)
		case <-done:
		}
	}()
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return ctx.Err()
}

type httpTransport struct {
	s        *Server
	cfg      HTTPConfig
	loopback bool
	sem      chan struct{}
	streams  atomic.Int32
}

func isLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

func (t *httpTransport) hostAllowed(r *http.Request) bool {
	if !t.loopback {
		return true
	}
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return isLoopbackHost(host)
}

func (t *httpTransport) originAllowed(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	for _, o := range t.cfg.AllowedOrigins {
		if o == origin {
			return true
		}
	}
	u, err := url.Parse(origin)
	return err == nil && isLoopbackHost(u.Hostname())
}

func (t *httpTransport) authorized(r *http.Request) bool {
	if t.cfg.Token == "" {
		return true
	}
	got := r.Header.Get("Authorization")
	return subtle.ConstantTimeCompare([]byte(got), []byte("Bearer "+t.cfg.Token)) == 1
}

func writeHTTPRPCError(w http.ResponseWriter, status, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	data, _ := json.Marshal(errorResponse(nullID, code, msg))
	_, _ = w.Write(data)
}

func (t *httpTransport) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != httpEndpoint {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !t.hostAllowed(r) {
		http.Error(w, "forbidden host", http.StatusForbidden)
		return
	}
	if !t.originAllowed(r) {
		http.Error(w, "forbidden origin", http.StatusForbidden)
		return
	}
	if !t.authorized(r) {
		w.Header().Set("WWW-Authenticate", "Bearer")
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, httpMaxBody))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeHTTPRPCError(w, http.StatusRequestEntityTooLarge, codeInvalidRequest, "request body too large")
			return
		}
		writeHTTPRPCError(w, http.StatusBadRequest, codeInvalidRequest, "cannot read request body")
		return
	}
	var msg bytes.Buffer
	if err := json.Compact(&msg, body); err != nil {
		writeHTTPRPCError(w, http.StatusBadRequest, codeParseError, "Parse error: "+err.Error())
		return
	}
	var req rpcRequest
	if err := json.Unmarshal(msg.Bytes(), &req); err != nil {
		writeHTTPRPCError(w, http.StatusBadRequest, codeInvalidRequest, "Invalid Request: expected one JSON-RPC object")
		return
	}
	select {
	case t.sem <- struct{}{}:
		defer func() { <-t.sem }()
	default:
		w.Header().Set("Retry-After", "1")
		http.Error(w, "too many concurrent requests", http.StatusServiceUnavailable)
		return
	}
	child := NewServer(t.s.version, t.s.run, t.s.opts...)
	in := bytes.NewReader(append(msg.Bytes(), '\n'))
	switch {
	case len(req.ID) == 0:
		_ = child.Serve(r.Context(), in, io.Discard)
		w.WriteHeader(http.StatusAccepted)
	case req.Method == "events/stream":
		t.stream(w, r, child, in)
	default:
		t.respond(w, r, child, in)
	}
}

func (t *httpTransport) stream(w http.ResponseWriter, r *http.Request, child *Server, in io.Reader) {
	if t.streams.Add(1) > maxConcurrentStreams {
		t.streams.Add(-1)
		w.Header().Set("Retry-After", "5")
		http.Error(w, "too many concurrent event streams", http.StatusServiceUnavailable)
		return
	}
	defer t.streams.Add(-1)
	startSSE(w)
	_ = child.Serve(r.Context(), in, &sseWriter{w: w})
}

func (t *httpTransport) respond(w http.ResponseWriter, r *http.Request, child *Server, in io.Reader) {
	var buf bytes.Buffer
	_ = child.Serve(r.Context(), in, &buf)
	msgs := bytes.Split(bytes.TrimSpace(buf.Bytes()), []byte("\n"))
	if len(msgs) == 1 {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(msgs[0])
		return
	}
	startSSE(w)
	sw := &sseWriter{w: w}
	for _, m := range msgs {
		_, _ = sw.Write(m)
	}
}

func startSSE(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
}

// sseWriter writes each JSON-RPC line as one server-sent event and flushes it.
type sseWriter struct {
	w http.ResponseWriter
}

func (s *sseWriter) Write(p []byte) (int, error) {
	line := bytes.TrimSpace(p)
	if _, err := fmt.Fprintf(s.w, "event: message\ndata: %s\n\n", line); err != nil {
		return 0, err
	}
	_ = http.NewResponseController(s.w).Flush()
	return len(p), nil
}
