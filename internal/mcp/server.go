// Package mcp implements a zero-dependency Model Context Protocol (MCP)
// JSON-RPC 2.0 stdio server for ger.
package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	jsonrpcVersion         = "2.0"
	defaultProtocolVersion = "2025-06-18"
	maxScannerBuffer       = 10 * 1024 * 1024
	defaultPollInterval    = 30 * time.Second
	maxPollBackoff         = 5 * time.Minute
	maxSubscriptions       = 16
	maxConcurrentStreams   = 4

	serverInstructions   = "Gerrit Code Review MCP server backed by ger. Omit change_id to auto-detect from HEAD's Change-Id footer in work_dir. Pass profile to target a named ~/.ger/config.json profile, or omit to auto-match by git remote. Use gerrit_api for any Gerrit REST endpoint not covered by a dedicated tool. For Code Mode, read the TypeScript declarations at gerrit://schema/types.d.ts and catalog at gerrit://schema/tools.json. Read or subscribe to gerrit:// resources for changes, diffs, comments, and profiles. Use MCP Events (events/list, events/poll, events/stream) for cursor-resilient change/comment/incoming updates. Workflow prompts: review-change, address-comments, summarize-change, triage-incoming."
	readOnlyInstructions = " Read-only mode is on: only read tools are listed, and write tools are rejected."

	codeParseError      = -32700
	codeInvalidRequest  = -32600
	codeMethodNotFound  = -32601
	codeInvalidParams   = -32602
	codeResourceFailure = -32002
)

var (
	supportedProtocolVersions = []string{"2024-11-05", "2025-03-26", "2025-06-18", "2025-11-25", "2026-07-28"}
	nullID                    = json.RawMessage("null")
	logLevelRank              = map[string]int{
		"debug": 0, "info": 1, "notice": 2, "warning": 3,
		"error": 4, "critical": 5, "alert": 6, "emergency": 7,
	}
)

// Runner executes a ger CLI invocation with optional stdin, working directory,
// and config profile, returning captured stdout, stderr, and exit code.
type Runner func(ctx context.Context, args []string, stdin, workDir, profile string) (stdout, stderr string, exitCode int)

// Option configures a Server.
type Option func(*Server)

// WithReadOnly exposes only read-only tools when readOnly is true.
func WithReadOnly(readOnly bool) Option {
	return func(s *Server) { s.readOnly = readOnly }
}

// WithPollInterval sets how often subscribed resources are checked. Values <= 0 are ignored.
func WithPollInterval(d time.Duration) Option {
	return func(s *Server) {
		if d > 0 {
			s.pollInterval = d
		}
	}
}

// WithNow sets the clock used for log timestamps. A nil fn is ignored.
func WithNow(fn func() time.Time) Option {
	return func(s *Server) {
		if fn != nil {
			s.now = fn
		}
	}
}

// Server serves MCP JSON-RPC 2.0 requests over newline-delimited stdio.
type Server struct {
	version      string
	run          Runner
	tools        []toolDef
	byName       map[string]toolDef
	readOnly     bool
	pollInterval time.Duration
	now          func() time.Time
	events       *eventEngine
	opts         []Option

	writeMu sync.Mutex
	writer  io.Writer

	mu            sync.Mutex
	sess          *session
	inFlight      map[string]*inFlightReq
	subs          map[string]string
	activeStreams int
	logLevel      string
}

type session struct {
	ctx       context.Context
	cancel    context.CancelFunc
	watchDone chan struct{}
	err       error
}

type inFlightReq struct {
	cancel    context.CancelFunc
	cancelled bool
}

// NewServer creates a new MCP Server with the given server version and CLI runner.
func NewServer(version string, run Runner, opts ...Option) *Server {
	if run == nil {
		run = func(context.Context, []string, string, string, string) (string, string, int) {
			return "", "runner not configured", 70
		}
	}
	defs := registeredTools()
	byName := make(map[string]toolDef, len(defs))
	for _, d := range defs {
		byName[d.spec.Name] = d
	}
	s := &Server{
		version:      version,
		run:          run,
		tools:        defs,
		byName:       byName,
		pollInterval: defaultPollInterval,
		now:          time.Now,
		inFlight:     map[string]*inFlightReq{},
		subs:         map[string]string{},
		opts:         opts,
	}
	for _, opt := range opts {
		opt(s)
	}
	s.events = newEventEngine(s.safeRun, s.pollInterval, s.now)
	return s
}

// ReadOnly reports whether the server only exposes read-only tools.
func (s *Server) ReadOnly() bool {
	return s.readOnly
}

// Serve reads newline-delimited JSON-RPC 2.0 messages from in and writes
// compact single-line JSON-RPC 2.0 messages to out until EOF or ctx cancellation.
// On EOF it waits for in-flight requests to finish before returning.
func (s *Server) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	serveCtx, cancel := context.WithCancel(ctx)
	sess := &session{ctx: serveCtx, cancel: cancel}
	s.mu.Lock()
	s.sess = sess
	s.mu.Unlock()
	s.setWriter(out)
	var wg sync.WaitGroup
	defer func() {
		cancel()
		wg.Wait()
		s.setWriter(nil)
		s.mu.Lock()
		s.sess = nil
		done := sess.watchDone
		s.mu.Unlock()
		if done != nil {
			<-done
		}
	}()

	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 0, 64*1024), maxScannerBuffer)
	lines := make(chan string)
	scanErr := make(chan error, 1)
	go func() {
		defer close(lines)
		for scanner.Scan() {
			select {
			case lines <- scanner.Text():
			case <-serveCtx.Done():
				scanErr <- serveCtx.Err()
				return
			}
		}
		scanErr <- scanner.Err()
	}()

	for {
		select {
		case <-serveCtx.Done():
			return s.exitErr(sess)
		case raw, ok := <-lines:
			if !ok {
				wg.Wait()
				if err := <-scanErr; err != nil {
					return err
				}
				return s.exitErr(sess)
			}
			if line := strings.TrimSpace(raw); line != "" {
				s.handleLine(serveCtx, line, &wg)
			}
		}
	}
}

func (s *Server) exitErr(sess *session) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sess.err != nil {
		return sess.err
	}
	return sess.ctx.Err()
}

func (s *Server) setWriter(w io.Writer) {
	s.writeMu.Lock()
	s.writer = w
	s.writeMu.Unlock()
}

// writeMsg marshals v as one compact line. It is a no-op when no Serve call has a writer.
func (s *Server) writeMsg(v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if s.writer == nil {
		return nil
	}
	_, err = s.writer.Write(append(data, '\n'))
	return err
}

func (s *Server) reply(resp *rpcResponse) {
	if resp == nil {
		return
	}
	if err := s.writeMsg(resp); err != nil {
		s.fail(err)
	}
}

// fail records a write error and stops the active Serve call.
func (s *Server) fail(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sess == nil {
		return
	}
	s.sess.err = err
	s.sess.cancel()
}

func (s *Server) notify(method string, params any) {
	if err := s.writeMsg(map[string]any{"jsonrpc": jsonrpcVersion, "method": method, "params": params}); err != nil {
		s.fail(err)
	}
}

func (s *Server) notifyProgress(token json.RawMessage, progress int, message string) {
	s.notify("notifications/progress", map[string]any{
		"progressToken": token,
		"progress":      progress,
		"total":         1,
		"message":       message,
	})
}

// emitLog sends notifications/message when level is at or above the level set by logging/setLevel.
func (s *Server) emitLog(level, logger string, data any) {
	rank, ok := logLevelRank[level]
	s.mu.Lock()
	minLevel := s.logLevel
	s.mu.Unlock()
	if !ok || minLevel == "" || rank < logLevelRank[minLevel] {
		return
	}
	s.notify("notifications/message", map[string]any{"level": level, "logger": logger, "data": data})
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type initializeResult struct {
	ProtocolVersion string       `json:"protocolVersion"`
	Capabilities    capabilities `json:"capabilities"`
	ServerInfo      serverInfo   `json:"serverInfo"`
	Instructions    string       `json:"instructions,omitempty"`
}

type capabilities struct {
	Tools      struct{}                       `json:"tools"`
	Resources  resourcesCapability            `json:"resources"`
	Prompts    struct{}                       `json:"prompts"`
	Logging    struct{}                       `json:"logging"`
	Extensions map[string]extensionCapability `json:"extensions"`
}

type resourcesCapability struct {
	Subscribe bool `json:"subscribe"`
}

type extensionCapability struct {
	ListChanged bool `json:"listChanged"`
}

type serverInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type toolsListResult struct {
	Tools []toolSpec `json:"tools"`
}

type callToolParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

type textContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type callToolResult struct {
	Content           []textContent  `json:"content"`
	StructuredContent map[string]any `json:"structuredContent,omitempty"`
	IsError           bool           `json:"isError"`
}

type commonArgs struct {
	Profile string `json:"profile"`
	WorkDir string `json:"work_dir"`
}

type toolAnnotations struct {
	Title           string `json:"title,omitempty"`
	ReadOnlyHint    bool   `json:"readOnlyHint"`
	DestructiveHint bool   `json:"destructiveHint"`
	IdempotentHint  bool   `json:"idempotentHint"`
	OpenWorldHint   bool   `json:"openWorldHint"`
}

type jsonSchema struct {
	Type       string                `json:"type"`
	Properties map[string]schemaProp `json:"properties"`
	Required   []string              `json:"required,omitempty"`
}

type schemaProp struct {
	Type                 string                `json:"type,omitempty"`
	Description          string                `json:"description,omitempty"`
	Enum                 []string              `json:"enum,omitempty"`
	Default              any                   `json:"default,omitempty"`
	Items                *schemaProp           `json:"items,omitempty"`
	AdditionalProperties *schemaProp           `json:"additionalProperties,omitempty"`
	Properties           map[string]schemaProp `json:"properties,omitempty"`
	Required             []string              `json:"required,omitempty"`
}

type toolSpec struct {
	Name         string          `json:"name"`
	Description  string          `json:"description"`
	InputSchema  jsonSchema      `json:"inputSchema"`
	OutputSchema *jsonSchema     `json:"outputSchema,omitempty"`
	Annotations  toolAnnotations `json:"annotations"`
}

type toolHandler func(raw json.RawMessage) (args []string, stdin string, err error)

type toolDef struct {
	spec  toolSpec
	build toolHandler
}

func backoffInterval(base time.Duration, failures int) time.Duration {
	if failures <= 0 || base >= maxPollBackoff {
		return base
	}
	d := base
	for i := 0; i < failures; i++ {
		if d >= maxPollBackoff/2 {
			return maxPollBackoff
		}
		d *= 2
	}
	return d
}

func resultResponse(id json.RawMessage, result any) *rpcResponse {
	return &rpcResponse{
		JSONRPC: jsonrpcVersion,
		ID:      id,
		Result:  result,
	}
}

func errorResponse(id json.RawMessage, code int, msg string) *rpcResponse {
	return &rpcResponse{
		JSONRPC: jsonrpcVersion,
		ID:      id,
		Error:   &rpcError{Code: code, Message: msg},
	}
}

// handleLine validates one message and either answers it, runs it asynchronously, or applies a notification.
func (s *Server) handleLine(ctx context.Context, line string, wg *sync.WaitGroup) {
	var req rpcRequest
	if err := json.Unmarshal([]byte(line), &req); err != nil {
		var typeErr *json.UnmarshalTypeError
		if errors.As(err, &typeErr) {
			s.reply(errorResponse(nullID, codeInvalidRequest, "Invalid Request: "+err.Error()))
			return
		}
		s.reply(errorResponse(nullID, codeParseError, "Parse error: "+err.Error()))
		return
	}
	if req.JSONRPC != jsonrpcVersion || strings.TrimSpace(req.Method) == "" {
		id := req.ID
		if len(id) == 0 {
			id = nullID
		}
		s.reply(errorResponse(id, codeInvalidRequest, "Invalid Request"))
		return
	}
	if len(req.ID) == 0 {
		s.handleNotification(req)
		return
	}
	if !isValidRPCID(req.ID) {
		s.reply(errorResponse(nullID, codeInvalidRequest, "Invalid Request: request id must be a string or number"))
		return
	}
	switch req.Method {
	case "tools/call", "resources/read", "resources/subscribe", "events/poll", "events/stream":
		s.startAsync(ctx, req, wg)
	default:
		s.reply(s.handleRequest(ctx, req))
	}
}

func isValidRPCID(id json.RawMessage) bool {
	s := strings.TrimSpace(string(id))
	return len(s) > 0 && (s[0] == '"' || s[0] == '-' || (s[0] >= '0' && s[0] <= '9'))
}

type cancelledParams struct {
	RequestID json.RawMessage `json:"requestId"`
	Reason    string          `json:"reason"`
}

func (s *Server) handleNotification(req rpcRequest) {
	if req.Method != "notifications/cancelled" {
		return
	}
	var p cancelledParams
	if err := json.Unmarshal(req.Params, &p); err != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if e, ok := s.inFlight[canonicalID(p.RequestID)]; ok {
		e.cancelled = true
		e.cancel()
	}
}

// canonicalID keys in-flight requests by their compact JSON form, so 1 and 1.0 match.
func canonicalID(id json.RawMessage) string {
	var v any
	_ = json.Unmarshal(id, &v)
	b, _ := json.Marshal(v)
	return string(b)
}

func (s *Server) startAsync(ctx context.Context, req rpcRequest, wg *sync.WaitGroup) {
	key := canonicalID(req.ID)
	reqCtx, cancel := context.WithCancel(ctx)
	entry := &inFlightReq{cancel: cancel}
	s.mu.Lock()
	_, dup := s.inFlight[key]
	if !dup {
		s.inFlight[key] = entry
	}
	s.mu.Unlock()
	if dup {
		cancel()
		s.reply(errorResponse(req.ID, codeInvalidRequest, "Invalid Request: request id is already in use"))
		return
	}
	token := progressToken(req.Params)
	isStream := req.Method == "events/stream"
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer cancel()
		if token != nil && !isStream {
			s.notifyProgress(token, 0, "started")
		}
		resp := s.dispatchAsync(reqCtx, req, token)
		s.mu.Lock()
		delete(s.inFlight, key)
		cancelled := entry.cancelled
		s.mu.Unlock()
		if cancelled {
			return
		}
		if token != nil && !isStream {
			s.notifyProgress(token, 1, "completed")
		}
		s.reply(resp)
	}()
}

func (s *Server) dispatchAsync(ctx context.Context, req rpcRequest, token json.RawMessage) *rpcResponse {
	switch req.Method {
	case "resources/read":
		return s.handleResourcesRead(ctx, req.ID, req.Params)
	case "resources/subscribe":
		return s.handleSubscribe(ctx, req.ID, req.Params)
	case "events/poll":
		return s.handleEventsPoll(ctx, req.ID, req.Params)
	case "events/stream":
		return s.handleEventsStream(ctx, req.ID, req.Params, token)
	default:
		return s.handleToolsCall(ctx, req.ID, req.Params)
	}
}

func (s *Server) handleEventsPoll(ctx context.Context, id, rawParams json.RawMessage) *rpcResponse {
	res, rerr := s.events.Poll(ctx, rawParams)
	if rerr != nil {
		return errorResponse(id, rerr.Code, rerr.Message)
	}
	s.emitLog("info", "ger", map[string]any{"event": "events/poll", "count": len(res.Events), "time": s.now().UTC().Format(time.RFC3339)})
	return resultResponse(id, res)
}

func (s *Server) handleEventsStream(ctx context.Context, id, rawParams, token json.RawMessage) *rpcResponse {
	s.mu.Lock()
	if s.activeStreams >= maxConcurrentStreams {
		s.mu.Unlock()
		return errorResponse(id, codeInvalidParams, fmt.Sprintf("concurrent event stream limit reached (max %d)", maxConcurrentStreams))
	}
	s.activeStreams++
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.activeStreams--
		s.mu.Unlock()
	}()

	emit := func(ev eventOccurrence) error {
		if err := s.writeMsg(map[string]any{
			"jsonrpc": jsonrpcVersion,
			"method":  "notifications/events/event",
			"params":  ev,
		}); err != nil {
			s.fail(err)
			return err
		}
		return nil
	}
	var progressFn func(int, string)
	if token != nil {
		progressFn = func(count int, msg string) {
			s.notify("notifications/progress", map[string]any{
				"progressToken": token,
				"progress":      count,
				"message":       msg,
			})
		}
	}
	res, rerr := s.events.Stream(ctx, rawParams, emit, progressFn)
	if rerr != nil {
		return errorResponse(id, rerr.Code, rerr.Message)
	}
	s.emitLog("info", "ger", map[string]any{"event": "events/stream", "count": res.EventCount, "time": s.now().UTC().Format(time.RFC3339)})
	return resultResponse(id, res)
}

// progressToken returns _meta.progressToken when it is a string or number, else nil.
func progressToken(params json.RawMessage) json.RawMessage {
	var p struct {
		Meta struct {
			Token json.RawMessage `json:"progressToken"`
		} `json:"_meta"`
	}
	_ = json.Unmarshal(params, &p)
	tok := p.Meta.Token
	if len(tok) > 0 && (tok[0] == '"' || tok[0] == '-' || (tok[0] >= '0' && tok[0] <= '9')) {
		return tok
	}
	return nil
}

func (s *Server) handleRequest(ctx context.Context, req rpcRequest) *rpcResponse {
	switch req.Method {
	case "initialize":
		return s.handleInitialize(req.ID, req.Params)
	case "ping":
		return resultResponse(req.ID, struct{}{})
	case "tools/list":
		return resultResponse(req.ID, toolsListResult{Tools: s.activeSpecs()})
	case "tools/call", "resources/read", "events/poll", "events/stream":
		return s.dispatchAsync(ctx, req, progressToken(req.Params))
	case "events/list":
		return resultResponse(req.ID, s.events.List())
	case "resources/list":
		return resultResponse(req.ID, resourceListResult{Resources: staticResources})
	case "resources/templates/list":
		return resultResponse(req.ID, resourceTemplateListResult{ResourceTemplates: resourceTemplates})
	case "resources/subscribe":
		return s.handleSubscribe(ctx, req.ID, req.Params)
	case "resources/unsubscribe":
		return s.handleUnsubscribe(req.ID, req.Params)
	case "prompts/list":
		return resultResponse(req.ID, promptsListResult{Prompts: promptSpecs()})
	case "prompts/get":
		return s.handlePromptsGet(req.ID, req.Params)
	case "logging/setLevel":
		return s.handleSetLevel(req.ID, req.Params)
	default:
		return errorResponse(req.ID, codeMethodNotFound, "Method not found: "+req.Method)
	}
}

func (s *Server) handleInitialize(id, rawParams json.RawMessage) *rpcResponse {
	var params struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	if len(rawParams) > 0 && string(rawParams) != "null" {
		if err := json.Unmarshal(rawParams, &params); err != nil {
			return errorResponse(id, codeInvalidParams, "Invalid params: "+err.Error())
		}
	}
	pv := defaultProtocolVersion
	if slices.Contains(supportedProtocolVersions, params.ProtocolVersion) {
		pv = params.ProtocolVersion
	}
	instructions := serverInstructions
	if s.readOnly {
		instructions += readOnlyInstructions
	}
	return resultResponse(id, initializeResult{
		ProtocolVersion: pv,
		Capabilities: capabilities{
			Tools:      struct{}{},
			Resources:  resourcesCapability{Subscribe: true},
			Prompts:    struct{}{},
			Logging:    struct{}{},
			Extensions: map[string]extensionCapability{"io.modelcontextprotocol/events": {ListChanged: false}},
		},
		ServerInfo:   serverInfo{Name: "ger", Version: s.version},
		Instructions: instructions,
	})
}

// activeSpecs returns the tools visible to clients: every tool, or only read-only tools in read-only mode.
func (s *Server) activeSpecs() []toolSpec {
	specs := make([]toolSpec, 0, len(s.tools))
	for _, t := range s.tools {
		if s.readOnly && !t.spec.Annotations.ReadOnlyHint {
			continue
		}
		specs = append(specs, t.spec)
	}
	return specs
}

func (s *Server) handleToolsCall(ctx context.Context, id, rawParams json.RawMessage) *rpcResponse {
	var params callToolParams
	if err := json.Unmarshal(rawParams, &params); err != nil {
		return errorResponse(id, codeInvalidParams, "Invalid params: "+err.Error())
	}
	def, ok := s.byName[params.Name]
	if !ok {
		return errorResponse(id, codeInvalidParams, "Unknown tool: "+params.Name)
	}
	if s.readOnly && !def.spec.Annotations.ReadOnlyHint {
		return errorResponse(id, codeInvalidParams, "Tool disabled in read-only mode: "+params.Name)
	}
	rawArgs := params.Arguments
	if len(rawArgs) == 0 || string(rawArgs) == "null" {
		rawArgs = json.RawMessage("{}")
	}
	var common commonArgs
	if err := json.Unmarshal(rawArgs, &common); err != nil {
		return errorResponse(id, codeInvalidParams, "Invalid params: "+err.Error())
	}
	cliArgs, stdin, err := def.build(rawArgs)
	if err != nil {
		return errorResponse(id, codeInvalidParams, "Invalid params: "+err.Error())
	}
	s.emitLog("info", "ger", map[string]any{"event": "tools/call", "tool": params.Name, "time": s.now().UTC().Format(time.RFC3339)})
	stdout, stderr, exitCode := s.safeRun(ctx, cliArgs, stdin, common.WorkDir, common.Profile)
	if exitCode != 0 {
		return resultResponse(id, callToolResult{
			Content: []textContent{{Type: "text", Text: bestErrorText(stdout, stderr, exitCode)}},
			IsError: true,
		})
	}
	res := callToolResult{
		Content: []textContent{{Type: "text", Text: stdout}},
		IsError: false,
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(stdout), &obj); err == nil && obj != nil {
		res.StructuredContent = obj
	}
	return resultResponse(id, res)
}

func (s *Server) handleSetLevel(id, rawParams json.RawMessage) *rpcResponse {
	var p struct {
		Level string `json:"level"`
	}
	if err := json.Unmarshal(rawParams, &p); err != nil {
		return errorResponse(id, codeInvalidParams, "Invalid params: "+err.Error())
	}
	if _, ok := logLevelRank[p.Level]; !ok {
		return errorResponse(id, codeInvalidParams, "Invalid log level: "+p.Level)
	}
	s.mu.Lock()
	s.logLevel = p.Level
	s.mu.Unlock()
	return resultResponse(id, struct{}{})
}

func (s *Server) safeRun(ctx context.Context, args []string, stdin, workDir, profile string) (stdout, stderr string, exitCode int) {
	defer func() {
		if r := recover(); r != nil {
			stdout = ""
			stderr = fmt.Sprintf("internal error: %v", r)
			exitCode = 70
		}
	}()
	return s.run(ctx, args, stdin, workDir, profile)
}

func bestErrorText(stdout, stderr string, exitCode int) string {
	outTrim := strings.TrimSpace(stdout)
	errTrim := strings.TrimSpace(stderr)
	switch {
	case errTrim != "" && outTrim != "":
		return errTrim + "\n" + outTrim
	case errTrim != "":
		return errTrim
	case outTrim != "":
		return outTrim
	default:
		return fmt.Sprintf("command failed with exit code %d", exitCode)
	}
}

func wrapHandler[T any](fn func(T) ([]string, string, error)) toolHandler {
	return func(raw json.RawMessage) ([]string, string, error) {
		var args T
		if err := json.Unmarshal(raw, &args); err != nil {
			return nil, "", err
		}
		return fn(args)
	}
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func appendOptionalChangeID(args []string, changeID string) []string {
	if cid := strings.TrimSpace(changeID); cid != "" {
		return append(args, "--", cid)
	}
	return args
}

func appendPositional(args []string, pos ...string) []string {
	return append(append(args, "--"), pos...)
}

func withCommonProps(props map[string]schemaProp) map[string]schemaProp {
	props["profile"] = schemaProp{Type: "string", Description: "Optional ger config profile name"}
	props["work_dir"] = schemaProp{Type: "string", Description: "Optional git working directory for Change-Id auto-detection"}
	return props
}

func readOnlyAnnotations(title string) toolAnnotations {
	return toolAnnotations{Title: title, ReadOnlyHint: true, DestructiveHint: false, IdempotentHint: true, OpenWorldHint: true}
}

func writeNonDestructiveAnnotations(title string) toolAnnotations {
	return toolAnnotations{Title: title, ReadOnlyHint: false, DestructiveHint: false, IdempotentHint: false, OpenWorldHint: true}
}

func destructiveAnnotations(title string) toolAnnotations {
	return toolAnnotations{Title: title, ReadOnlyHint: false, DestructiveHint: true, IdempotentHint: false, OpenWorldHint: true}
}

type showArgs struct {
	ChangeID string `json:"change_id"`
	NoDiff   bool   `json:"no_diff"`
	Patchset int    `json:"patchset"`
}

func buildShow(a showArgs) ([]string, string, error) {
	if a.Patchset < 0 {
		return nil, "", errors.New("patchset must be positive")
	}
	args := []string{"show"}
	if a.NoDiff {
		args = append(args, "--no-diff")
	}
	if a.Patchset > 0 {
		args = append(args, "--patchset", strconv.Itoa(a.Patchset))
	}
	args = append(args, "--json")
	return appendOptionalChangeID(args, a.ChangeID), "", nil
}

type diffArgs struct {
	ChangeID  string `json:"change_id"`
	File      string `json:"file"`
	Base      int    `json:"base"`
	Patchset  int    `json:"patchset"`
	FilesOnly bool   `json:"files_only"`
}

func buildDiff(a diffArgs) ([]string, string, error) {
	if a.Base < 0 || a.Patchset < 0 {
		return nil, "", errors.New("base and patchset must be positive")
	}
	args := []string{"diff"}
	if f := strings.TrimSpace(a.File); f != "" {
		args = append(args, "--file", f)
	}
	if a.Base > 0 {
		args = append(args, "--base", strconv.Itoa(a.Base))
	}
	if a.Patchset > 0 {
		args = append(args, "--patchset", strconv.Itoa(a.Patchset))
	}
	if a.FilesOnly {
		args = append(args, "--files-only")
	}
	args = append(args, "--json")
	return appendOptionalChangeID(args, a.ChangeID), "", nil
}

type catArgs struct {
	File     string `json:"file"`
	ChangeID string `json:"change_id"`
	Patchset int    `json:"patchset"`
	Parent   int    `json:"parent"`
}

func buildCat(a catArgs) ([]string, string, error) {
	f := strings.TrimSpace(a.File)
	if f == "" {
		return nil, "", errors.New("file is required")
	}
	if a.Patchset < 0 || a.Parent < 0 {
		return nil, "", errors.New("patchset and parent must be positive")
	}
	args := []string{"cat"}
	if a.Patchset > 0 {
		args = append(args, "--patchset", strconv.Itoa(a.Patchset))
	}
	if a.Parent > 0 {
		args = append(args, "--parent", strconv.Itoa(a.Parent))
	}
	args = append(args, "--json")
	if cid := strings.TrimSpace(a.ChangeID); cid != "" {
		return appendPositional(args, cid, f), "", nil
	}
	return appendPositional(args, f), "", nil
}

type commentsArgs struct {
	ChangeID   string `json:"change_id"`
	Unresolved bool   `json:"unresolved"`
	Ported     bool   `json:"ported"`
	Robot      bool   `json:"robot"`
	Current    bool   `json:"current"`
	Patchset   int    `json:"patchset"`
}

func buildComments(a commentsArgs) ([]string, string, error) {
	if a.Patchset < 0 {
		return nil, "", errors.New("patchset must be positive")
	}
	args := []string{"comments"}
	if a.Unresolved {
		args = append(args, "--unresolved")
	}
	if a.Ported {
		args = append(args, "--ported")
	}
	if a.Robot {
		args = append(args, "--robot")
	}
	if a.Current {
		args = append(args, "--current")
	}
	if a.Patchset > 0 {
		args = append(args, "--patchset", strconv.Itoa(a.Patchset))
	}
	args = append(args, "--json")
	return appendOptionalChangeID(args, a.ChangeID), "", nil
}

type searchArgs struct {
	Query    string `json:"query"`
	Limit    int    `json:"limit"`
	Owner    string `json:"owner"`
	Reviewer string `json:"reviewer"`
	Status   string `json:"status"`
	Project  string `json:"project"`
	Branch   string `json:"branch"`
	Topic    string `json:"topic"`
	Hashtag  string `json:"hashtag"`
	After    string `json:"after"`
	Before   string `json:"before"`
}

// searchOperators lists the structured search fields in a fixed order so the generated query is stable.
func (a searchArgs) searchOperators() [][2]string {
	return [][2]string{
		{"owner", a.Owner}, {"reviewer", a.Reviewer}, {"status", a.Status}, {"project", a.Project},
		{"branch", a.Branch}, {"topic", a.Topic}, {"hashtag", a.Hashtag}, {"after", a.After}, {"before", a.Before},
	}
}

func buildSearch(a searchArgs) ([]string, string, error) {
	terms := []string{}
	if q := strings.TrimSpace(a.Query); q != "" {
		terms = append(terms, q)
	}
	for _, op := range a.searchOperators() {
		v := strings.TrimSpace(op[1])
		if v == "" {
			continue
		}
		if strings.ContainsAny(v, "\"\n\r") {
			return nil, "", fmt.Errorf("%s must not contain quotes or newlines", op[0])
		}
		if strings.ContainsAny(v, " \t") {
			v = `"` + v + `"`
		}
		terms = append(terms, op[0]+":"+v)
	}
	if len(terms) == 0 {
		return nil, "", errors.New("query or at least one filter is required")
	}
	if a.Limit < 0 {
		return nil, "", errors.New("limit must be positive")
	}
	args := []string{"search"}
	if a.Limit > 0 {
		args = append(args, "--limit", strconv.Itoa(a.Limit))
	}
	args = append(args, "--json")
	return appendPositional(args, strings.Join(terms, " ")), "", nil
}

type reviewersArgs struct {
	ChangeID string `json:"change_id"`
	Suggest  string `json:"suggest"`
	Limit    int    `json:"limit"`
}

func buildReviewers(a reviewersArgs) ([]string, string, error) {
	if a.Limit < 0 {
		return nil, "", errors.New("limit must be positive")
	}
	if q := strings.TrimSpace(a.Suggest); q != "" {
		args := []string{"suggest-reviewers", "--query", q}
		if a.Limit > 0 {
			args = append(args, "--limit", strconv.Itoa(a.Limit))
		}
		return appendOptionalChangeID(append(args, "--json"), a.ChangeID), "", nil
	}
	return appendOptionalChangeID([]string{"reviewers", "--json"}, a.ChangeID), "", nil
}

type bugsArgs struct {
	ChangeID string   `json:"change_id"`
	Patterns []string `json:"patterns"`
}

func buildBugs(a bugsArgs) ([]string, string, error) {
	args := []string{"bugs"}
	for _, p := range a.Patterns {
		args = append(args, "--pattern", p)
	}
	return appendOptionalChangeID(append(args, "--json"), a.ChangeID), "", nil
}

type filesArgs struct {
	ChangeID string `json:"change_id"`
	Patchset int    `json:"patchset"`
	Base     int    `json:"base"`
	Mode     string `json:"mode"`
}

func buildFiles(a filesArgs) ([]string, string, error) {
	if a.Patchset < 0 || a.Base < 0 {
		return nil, "", errors.New("patchset and base must be positive")
	}
	mode := strings.TrimSpace(a.Mode)
	if mode == "" {
		mode = "files"
	}
	switch mode {
	case "files":
		args := []string{"files"}
		if a.Patchset > 0 {
			args = append(args, "--patchset", strconv.Itoa(a.Patchset))
		}
		if a.Base > 0 {
			args = append(args, "--base", strconv.Itoa(a.Base))
		}
		args = append(args, "--json")
		return appendOptionalChangeID(args, a.ChangeID), "", nil
	case "revisions":
		args := []string{"revisions", "--json"}
		return appendOptionalChangeID(args, a.ChangeID), "", nil
	case "related":
		args := []string{"related"}
		if a.Patchset > 0 {
			args = append(args, "--patchset", strconv.Itoa(a.Patchset))
		}
		args = append(args, "--json")
		return appendOptionalChangeID(args, a.ChangeID), "", nil
	default:
		return nil, "", fmt.Errorf("invalid mode %q: must be files, revisions, or related", a.Mode)
	}
}

type reviewArgs struct {
	ChangeID       string            `json:"change_id"`
	Message        string            `json:"message"`
	CodeReview     *int              `json:"code_review"`
	Verified       *int              `json:"verified"`
	Labels         map[string]int    `json:"labels"`
	Comments       []json.RawMessage `json:"comments"`
	Drafts         string            `json:"drafts"`
	Ready          bool              `json:"ready"`
	WIP            bool              `json:"wip"`
	Notify         string            `json:"notify"`
	Tag            string            `json:"tag"`
	OmitDuplicates bool              `json:"omit_duplicates"`
}

func buildReview(a reviewArgs) ([]string, string, error) {
	if a.Ready && a.WIP {
		return nil, "", errors.New("ready and wip are mutually exclusive")
	}
	if a.Drafts != "" {
		switch a.Drafts {
		case "keep", "publish", "publish-all", "delete":
		default:
			return nil, "", fmt.Errorf("invalid drafts mode %q: must be keep, publish, publish-all, or delete", a.Drafts)
		}
	}
	args := []string{"review"}
	if a.Message != "" {
		args = append(args, "-m", a.Message)
	}
	if a.CodeReview != nil {
		args = append(args, "--code-review", strconv.Itoa(*a.CodeReview))
	}
	if a.Verified != nil {
		args = append(args, "--verified", strconv.Itoa(*a.Verified))
	}
	for _, k := range sortedKeys(a.Labels) {
		args = append(args, "--label", fmt.Sprintf("%s=%d", k, a.Labels[k]))
	}
	stdin := ""
	if len(a.Comments) > 0 {
		b, _ := json.Marshal(a.Comments)
		stdin = string(b)
		args = append(args, "--batch")
	}
	if a.Drafts != "" {
		args = append(args, "--drafts", a.Drafts)
	}
	if a.Ready {
		args = append(args, "--ready")
	}
	if a.WIP {
		args = append(args, "--wip")
	}
	if a.Notify != "" {
		args = append(args, "--notify", a.Notify)
	}
	if a.Tag != "" {
		args = append(args, "--tag", a.Tag)
	}
	if a.OmitDuplicates {
		args = append(args, "--omit-duplicates")
	}
	args = append(args, "--json")
	return appendOptionalChangeID(args, a.ChangeID), stdin, nil
}

type draftsArgs struct {
	Action     string `json:"action"`
	ChangeID   string `json:"change_id"`
	File       string `json:"file"`
	Line       int    `json:"line"`
	ReplyTo    string `json:"reply_to"`
	DraftID    string `json:"draft_id"`
	Message    string `json:"message"`
	Unresolved *bool  `json:"unresolved"`
	Patchset   int    `json:"patchset"`
	Notify     string `json:"notify"`
}

func buildDrafts(a draftsArgs) ([]string, string, error) {
	if a.Line < 0 || a.Patchset < 0 {
		return nil, "", errors.New("line and patchset must be positive")
	}
	action := strings.TrimSpace(a.Action)
	if action == "" {
		action = "list"
	}
	switch action {
	case "list":
		return appendOptionalChangeID([]string{"drafts", "--json"}, a.ChangeID), "", nil
	case "add":
		if strings.TrimSpace(a.ReplyTo) == "" && strings.TrimSpace(a.File) == "" {
			return nil, "", errors.New("file is required unless reply_to is set")
		}
		if strings.TrimSpace(a.Message) == "" {
			return nil, "", errors.New("message is required for drafts add")
		}
		args := []string{"drafts", "add"}
		if f := strings.TrimSpace(a.File); f != "" {
			args = append(args, "--file", f)
		}
		if a.Line > 0 {
			args = append(args, "--line", strconv.Itoa(a.Line))
		}
		if r := strings.TrimSpace(a.ReplyTo); r != "" {
			args = append(args, "--reply-to", r)
		}
		args = append(args, "-m", a.Message)
		if a.Unresolved != nil {
			args = append(args, fmt.Sprintf("--unresolved=%t", *a.Unresolved))
		}
		if a.Patchset > 0 {
			args = append(args, "--patchset", strconv.Itoa(a.Patchset))
		}
		args = append(args, "--json")
		return appendOptionalChangeID(args, a.ChangeID), "", nil
	case "delete":
		did := strings.TrimSpace(a.DraftID)
		if did == "" {
			return nil, "", errors.New("draft_id is required for drafts delete")
		}
		args := []string{"drafts", "delete"}
		if cid := strings.TrimSpace(a.ChangeID); cid != "" {
			args = append(args, "-c", cid)
		}
		if a.Patchset > 0 {
			args = append(args, "--patchset", strconv.Itoa(a.Patchset))
		}
		args = append(args, "--json")
		return appendPositional(args, did), "", nil
	case "publish":
		args := []string{"drafts", "publish"}
		if a.Message != "" {
			args = append(args, "-m", a.Message)
		}
		if a.Notify != "" {
			args = append(args, "--notify", a.Notify)
		}
		args = append(args, "--json")
		return appendOptionalChangeID(args, a.ChangeID), "", nil
	default:
		return nil, "", fmt.Errorf("invalid action %q: must be list, add, delete, or publish", a.Action)
	}
}

type changeActionArgs struct {
	Action         string   `json:"action"`
	ChangeID       string   `json:"change_id"`
	Message        string   `json:"message"`
	Branch         string   `json:"branch"`
	Base           string   `json:"base"`
	Topic          string   `json:"topic"`
	Delete         bool     `json:"delete"`
	Add            []string `json:"add"`
	Remove         []string `json:"remove"`
	User           string   `json:"user"`
	Reviewers      []string `json:"reviewers"`
	CC             bool     `json:"cc"`
	Notify         string   `json:"notify"`
	KeepVotes      bool     `json:"keep_votes"`
	AllowConflicts bool     `json:"allow_conflicts"`
}

func buildChangeAction(a changeActionArgs) ([]string, string, error) {
	action := strings.TrimSpace(a.Action)
	cid := strings.TrimSpace(a.ChangeID)
	var args []string

	switch action {
	case "submit":
		return appendOptionalChangeID([]string{"submit", "--json"}, cid), "", nil
	case "abandon", "restore", "set-ready", "set-wip":
		args = []string{action}
		if a.Message != "" {
			args = append(args, "-m", a.Message)
		}
		return appendOptionalChangeID(append(args, "--json"), cid), "", nil
	case "rebase":
		args = []string{"rebase"}
		if a.Base != "" {
			args = append(args, "--base", a.Base)
		}
		if a.AllowConflicts {
			args = append(args, "--allow-conflicts")
		}
		return appendOptionalChangeID(append(args, "--json"), cid), "", nil
	case "revert":
		args = []string{"revert"}
		if a.Message != "" {
			args = append(args, "-m", a.Message)
		}
		if a.Topic != "" {
			args = append(args, "--topic", a.Topic)
		}
		if a.Notify != "" {
			args = append(args, "--notify", a.Notify)
		}
		return appendOptionalChangeID(append(args, "--json"), cid), "", nil
	case "revert-submission":
		args = []string{"revert-submission"}
		if a.Message != "" {
			args = append(args, "-m", a.Message)
		}
		if a.Notify != "" {
			args = append(args, "--notify", a.Notify)
		}
		return appendOptionalChangeID(append(args, "--json"), cid), "", nil
	case "move":
		if strings.TrimSpace(a.Branch) == "" {
			return nil, "", errors.New("branch is required for move")
		}
		args = []string{"move", "--branch", a.Branch}
		if a.Message != "" {
			args = append(args, "-m", a.Message)
		}
		if a.KeepVotes {
			args = append(args, "--keep-votes")
		}
		return appendOptionalChangeID(append(args, "--json"), cid), "", nil
	case "cherry-pick":
		if strings.TrimSpace(a.Branch) == "" {
			return nil, "", errors.New("branch is required for cherry-pick")
		}
		args = []string{"cherry-pick", "--branch", a.Branch}
		if a.Message != "" {
			args = append(args, "-m", a.Message)
		}
		if a.Base != "" {
			args = append(args, "--base", a.Base)
		}
		if a.AllowConflicts {
			args = append(args, "--allow-conflicts")
		}
		if a.Notify != "" {
			args = append(args, "--notify", a.Notify)
		}
		return appendOptionalChangeID(append(args, "--json"), cid), "", nil
	case "topic":
		args = []string{"topic"}
		if a.Topic != "" {
			return appendPositional(append(args, "--json"), cid, a.Topic), "", nil
		}
		if a.Delete {
			args = append(args, "--delete")
		}
		return appendOptionalChangeID(append(args, "--json"), cid), "", nil
	case "hashtags":
		args = []string{"hashtags"}
		for _, h := range a.Add {
			args = append(args, "--add", h)
		}
		for _, h := range a.Remove {
			args = append(args, "--remove", h)
		}
		return appendOptionalChangeID(append(args, "--json"), cid), "", nil
	case "attention":
		if u := strings.TrimSpace(a.User); u != "" {
			sub := "add"
			if a.Delete {
				sub = "remove"
			}
			args = []string{"attention", sub}
			if cid != "" {
				args = append(args, "-c", cid)
			}
			if a.Message != "" {
				args = append(args, "-m", a.Message)
			}
			if a.Notify != "" {
				args = append(args, "--notify", a.Notify)
			}
			return appendPositional(append(args, "--json"), u), "", nil
		}
		return appendOptionalChangeID([]string{"attention", "--json"}, cid), "", nil
	case "private":
		args = []string{"private"}
		if a.Delete {
			args = append(args, "--remove")
		}
		if a.Message != "" {
			args = append(args, "-m", a.Message)
		}
		return appendOptionalChangeID(append(args, "--json"), cid), "", nil
	case "add-reviewer", "remove-reviewer":
		if len(a.Reviewers) == 0 {
			return nil, "", errors.New("reviewers is required")
		}
		args = []string{action}
		if cid != "" {
			args = append(args, "-c", cid)
		}
		if action == "add-reviewer" && a.CC {
			args = append(args, "--cc")
		}
		if a.Notify != "" {
			args = append(args, "--notify", a.Notify)
		}
		return appendPositional(append(args, "--json"), a.Reviewers...), "", nil
	default:
		return nil, "", fmt.Errorf("invalid action %q", a.Action)
	}
}

type apiArgs struct {
	Method      string            `json:"method"`
	Path        string            `json:"path"`
	Query       map[string]string `json:"query"`
	Body        string            `json:"body"`
	ContentType string            `json:"content_type"`
	Anonymous   bool              `json:"anonymous"`
}

func buildAPI(a apiArgs) ([]string, string, error) {
	path := strings.TrimSpace(a.Path)
	if path == "" {
		return nil, "", errors.New("path is required")
	}
	method := strings.ToUpper(strings.TrimSpace(a.Method))
	if method == "" {
		method = "GET"
	}
	args := []string{"api"}
	for _, k := range sortedKeys(a.Query) {
		args = append(args, "-q", k+"="+a.Query[k])
	}
	var stdin string
	if a.Body != "" {
		// Pass body via stdin (`@-`) so a body starting with `@` can never read local files.
		args = append(args, "-d", "@-")
		stdin = a.Body
	}
	if a.ContentType != "" {
		args = append(args, "--content-type", a.ContentType)
	}
	if a.Anonymous {
		args = append(args, "--anonymous")
	}
	args = append(args, "--json")
	return appendPositional(args, method, path), stdin, nil
}

func registeredTools() []toolDef {
	return []toolDef{
		{
			spec: toolSpec{
				Name:        "gerrit_show",
				Description: "Show comprehensive details for a Gerrit change (auto-detects from HEAD if change_id omitted)",
				InputSchema: jsonSchema{
					Type: "object",
					Properties: withCommonProps(map[string]schemaProp{
						"change_id": {Type: "string", Description: "Change number, Change-Id, or URL"},
						"no_diff":   {Type: "boolean", Description: "Skip fetching and returning the diff"},
						"patchset":  {Type: "integer", Description: "Specific patchset number"},
					}),
				},
				OutputSchema: &jsonSchema{Type: "object", Properties: map[string]schemaProp{
					"status":   {Type: "string", Description: "Result status"},
					"change":   {Type: "object", Description: "Change metadata"},
					"diff":     {Type: "string", Description: "Unified diff (empty string when no_diff is set)"},
					"comments": {Type: "array", Description: "Comment threads on the change", Items: &schemaProp{Type: "object"}},
					"messages": {Type: "array", Description: "Change messages", Items: &schemaProp{Type: "object"}},
				}},
				Annotations: readOnlyAnnotations("Show Gerrit Change"),
			},
			build: wrapHandler(buildShow),
		},
		{
			spec: toolSpec{
				Name:        "gerrit_diff",
				Description: "Get diff or changed file list for a Gerrit change",
				InputSchema: jsonSchema{
					Type: "object",
					Properties: withCommonProps(map[string]schemaProp{
						"change_id":  {Type: "string", Description: "Change number, Change-Id, or URL"},
						"file":       {Type: "string", Description: "Specific file path to diff"},
						"base":       {Type: "integer", Description: "Base patchset number for inter-patchset diff"},
						"patchset":   {Type: "integer", Description: "Target patchset number"},
						"files_only": {Type: "boolean", Description: "List changed files only"},
					}),
				},
				OutputSchema: &jsonSchema{Type: "object", Properties: map[string]schemaProp{
					"status":    {Type: "string", Description: "Result status"},
					"change_id": {Type: "string", Description: "Change-Id of the change"},
					"files":     {Type: "array", Description: "Changed file paths when files_only is set", Items: &schemaProp{Type: "string"}},
					"content":   {Description: "Unified diff text, or a map of file path to diff when several files are returned"},
				}},
				Annotations: readOnlyAnnotations("Diff Gerrit Change"),
			},
			build: wrapHandler(buildDiff),
		},
		{
			spec: toolSpec{
				Name:        "gerrit_cat",
				Description: "Fetch raw file content from a Gerrit change patchset or parent commit",
				InputSchema: jsonSchema{
					Type: "object",
					Properties: withCommonProps(map[string]schemaProp{
						"file":      {Type: "string", Description: "File path within the change"},
						"change_id": {Type: "string", Description: "Change number, Change-Id, or URL"},
						"patchset":  {Type: "integer", Description: "Patchset number (default: current)"},
						"parent":    {Type: "integer", Description: "1-based parent commit index"},
					}),
					Required: []string{"file"},
				},
				OutputSchema: &jsonSchema{Type: "object", Properties: map[string]schemaProp{
					"status":    {Type: "string", Description: "Result status"},
					"change_id": {Type: "string", Description: "Change-Id of the change"},
					"file":      {Type: "string", Description: "File path"},
					"revision":  {Type: "string", Description: "Revision identifier (e.g. 'current' or patchset number string)"},
					"content":   {Type: "string", Description: "Raw file content"},
					"parent":    {Type: "integer", Description: "1-based parent commit index, when requested"},
				}},
				Annotations: readOnlyAnnotations("Read File Content"),
			},
			build: wrapHandler(buildCat),
		},
		{
			spec: toolSpec{
				Name:        "gerrit_comments",
				Description: "List inline and robot comments on a Gerrit change with diff context",
				InputSchema: jsonSchema{
					Type: "object",
					Properties: withCommonProps(map[string]schemaProp{
						"change_id":  {Type: "string", Description: "Change number, Change-Id, or URL"},
						"unresolved": {Type: "boolean", Description: "Only unresolved comment threads"},
						"ported":     {Type: "boolean", Description: "Fetch comments ported to the target patchset"},
						"robot":      {Type: "boolean", Description: "Include robot/CI comments"},
						"current":    {Type: "boolean", Description: "Only comments on the current patchset"},
						"patchset":   {Type: "integer", Description: "Filter to a specific patchset number"},
					}),
				},
				OutputSchema: &jsonSchema{Type: "object", Properties: map[string]schemaProp{
					"status":        {Type: "string", Description: "Result status"},
					"change_id":     {Type: "string", Description: "Change-Id of the change"},
					"comment_count": {Type: "integer", Description: "Number of comments returned"},
					"comments":      {Type: "array", Description: "Comments with diff context", Items: &schemaProp{Type: "object"}},
				}},
				Annotations: readOnlyAnnotations("List Change Comments"),
			},
			build: wrapHandler(buildComments),
		},
		{
			spec: toolSpec{
				Name:        "gerrit_search",
				Description: "Search Gerrit changes using Gerrit query syntax",
				InputSchema: jsonSchema{
					Type: "object",
					Properties: withCommonProps(map[string]schemaProp{
						"query":    {Type: "string", Description: "Gerrit search query (e.g. 'is:open owner:self'). Optional when a structured filter is given; filters are ANDed with it"},
						"limit":    {Type: "integer", Description: "Maximum number of changes to return"},
						"owner":    {Type: "string", Description: "Filter by change owner (e.g. 'self' or an email)"},
						"reviewer": {Type: "string", Description: "Filter by reviewer"},
						"status":   {Type: "string", Description: "Filter by status", Enum: []string{"open", "merged", "abandoned", "closed", "pending"}},
						"project":  {Type: "string", Description: "Filter by project"},
						"branch":   {Type: "string", Description: "Filter by branch"},
						"topic":    {Type: "string", Description: "Filter by topic"},
						"hashtag":  {Type: "string", Description: "Filter by hashtag"},
						"after":    {Type: "string", Description: "Only changes updated after this date (e.g. 2026-01-31)"},
						"before":   {Type: "string", Description: "Only changes updated before this date (e.g. 2026-01-31)"},
					}),
				},
				OutputSchema: &jsonSchema{Type: "object", Properties: map[string]schemaProp{
					"status":  {Type: "string", Description: "Result status"},
					"query":   {Type: "string", Description: "Query that was run"},
					"count":   {Type: "integer", Description: "Number of changes returned"},
					"changes": {Type: "array", Description: "Matching changes", Items: &schemaProp{Type: "object"}},
				}},
				Annotations: readOnlyAnnotations("Search Gerrit Changes"),
			},
			build: wrapHandler(buildSearch),
		},
		{
			spec: toolSpec{
				Name:        "gerrit_files",
				Description: "List changed files, patchset revisions, or related changes for a Gerrit change",
				InputSchema: jsonSchema{
					Type: "object",
					Properties: withCommonProps(map[string]schemaProp{
						"change_id": {Type: "string", Description: "Change number, Change-Id, or URL"},
						"patchset":  {Type: "integer", Description: "Patchset number"},
						"base":      {Type: "integer", Description: "Base patchset number (for mode=files)"},
						"mode":      {Type: "string", Description: "Listing mode", Enum: []string{"files", "revisions", "related"}, Default: "files"},
					}),
				},
				OutputSchema: &jsonSchema{Type: "object", Properties: map[string]schemaProp{
					"status":              {Type: "string", Description: "Result status"},
					"change_id":           {Type: "string", Description: "Change-Id of the change"},
					"change_number":       {Type: "integer", Description: "Change number"},
					"current_patchset":    {Type: "integer", Description: "Current patchset number, in revisions mode"},
					"files":               {Type: "array", Description: "Changed files, in files mode", Items: &schemaProp{Type: "object"}},
					"revisions":           {Type: "array", Description: "Patchset revisions, in revisions mode", Items: &schemaProp{Type: "object"}},
					"related":             {Type: "array", Description: "Related changes, in related mode", Items: &schemaProp{Type: "object"}},
					"submitted_together":  {Type: "array", Description: "Changes submitted with this one, in related mode", Items: &schemaProp{Type: "object"}},
					"non_visible_changes": {Type: "integer", Description: "Count of non-visible submitted-together changes, in related mode"},
					"count":               {Type: "integer", Description: "Number of entries returned"},
				}},
				Annotations: readOnlyAnnotations("List Files, Revisions, or Relations"),
			},
			build: wrapHandler(buildFiles),
		},
		{
			spec: toolSpec{
				Name:        "gerrit_review",
				Description: "Submit an atomic Gerrit review with votes, message, state, and batch comments",
				InputSchema: jsonSchema{
					Type: "object",
					Properties: withCommonProps(map[string]schemaProp{
						"change_id":   {Type: "string", Description: "Change number, Change-Id, or URL"},
						"message":     {Type: "string", Description: "Overall review message"},
						"code_review": {Type: "integer", Description: "Code-Review vote (-2 to +2)"},
						"verified":    {Type: "integer", Description: "Verified vote (-1 to +1)"},
						"labels":      {Type: "object", Description: "Custom label votes", AdditionalProperties: &schemaProp{Type: "integer"}},
						"comments": {Type: "array", Description: "Batch inline comments and replies", Items: &schemaProp{
							Type:        "object",
							Description: "One inline comment or reply",
							Properties: map[string]schemaProp{
								"file": {Type: "string", Description: "File path the comment is on"},
								"path": {Type: "string", Description: "Alias for file path"},
								"line": {Type: "integer", Description: "Line number; omit for a file-level comment"},
								"range": {
									Type:        "object",
									Description: "Optional multi-line/column comment range",
									Properties: map[string]schemaProp{
										"start_line":      {Type: "integer", Description: "1-based start line"},
										"start_character": {Type: "integer", Description: "0-based start column"},
										"end_line":        {Type: "integer", Description: "1-based end line"},
										"end_character":   {Type: "integer", Description: "0-based end column"},
									},
								},
								"message":     {Type: "string", Description: "Comment text"},
								"in_reply_to": {Type: "string", Description: "Parent comment ID to reply to"},
								"unresolved":  {Type: "boolean", Description: "Whether the thread stays unresolved"},
								"side":        {Type: "string", Description: "Diff side", Enum: []string{"PARENT", "REVISION"}},
								"patch_set":   {Type: "integer", Description: "Patchset number the comment is on"},
							},
							Required: []string{"message"},
						}},
						"drafts":          {Type: "string", Description: "Draft handling mode", Enum: []string{"keep", "publish", "publish-all", "delete"}},
						"ready":           {Type: "boolean", Description: "Mark WIP change as ready for review"},
						"wip":             {Type: "boolean", Description: "Mark change as work-in-progress"},
						"notify":          {Type: "string", Description: "Notification level", Enum: []string{"none", "owner", "owner_reviewers", "all"}},
						"tag":             {Type: "string", Description: "Review tag"},
						"omit_duplicates": {Type: "boolean", Description: "Omit comments identical to existing ones"},
					}),
				},
				OutputSchema: &jsonSchema{Type: "object", Properties: map[string]schemaProp{
					"status":        {Type: "string", Description: "Result status"},
					"change_id":     {Type: "string", Description: "Change-Id of the change"},
					"change_number": {Type: "integer", Description: "Change number"},
					"subject":       {Type: "string", Description: "Change subject"},
					"comment_count": {Type: "integer", Description: "Number of inline comments posted"},
					"message":       {Type: "string", Description: "Review message posted"},
					"labels":        {Type: "object", Description: "Votes applied, keyed by label name", AdditionalProperties: &schemaProp{Type: "integer"}},
					"ready":         {Type: "boolean", Description: "True if marked ready for review"},
					"wip":           {Type: "boolean", Description: "True if marked work-in-progress"},
					"notify":        {Type: "string", Description: "Notification level applied"},
					"tag":           {Type: "string", Description: "Review tag applied"},
				}},
				Annotations: writeNonDestructiveAnnotations("Submit Gerrit Review"),
			},
			build: wrapHandler(buildReview),
		},
		{
			spec: toolSpec{
				Name:        "gerrit_drafts",
				Description: "List, add, delete, or publish draft comments on a Gerrit change",
				InputSchema: jsonSchema{
					Type: "object",
					Properties: withCommonProps(map[string]schemaProp{
						"action":     {Type: "string", Description: "Draft operation", Enum: []string{"list", "add", "delete", "publish"}, Default: "list"},
						"change_id":  {Type: "string", Description: "Change number, Change-Id, or URL"},
						"file":       {Type: "string", Description: "File path (for add)"},
						"line":       {Type: "integer", Description: "Line number (for add)"},
						"reply_to":   {Type: "string", Description: "Parent comment ID to reply to (for add)"},
						"draft_id":   {Type: "string", Description: "Draft ID (required for delete)"},
						"message":    {Type: "string", Description: "Draft or publish message"},
						"unresolved": {Type: "boolean", Description: "Whether the draft thread is unresolved"},
						"patchset":   {Type: "integer", Description: "Patchset number"},
						"notify":     {Type: "string", Description: "Notification level (for publish)", Enum: []string{"none", "owner", "owner_reviewers", "all"}},
					}),
				},
				OutputSchema: &jsonSchema{Type: "object", Properties: map[string]schemaProp{
					"status":      {Type: "string", Description: "Result status"},
					"change_id":   {Type: "string", Description: "Change-Id of the change"},
					"draft_count": {Type: "integer", Description: "Number of drafts returned, for list"},
					"drafts":      {Type: "array", Description: "Draft comments, for list", Items: &schemaProp{Type: "object"}},
					"draft":       {Type: "object", Description: "Single draft comment, for add"},
					"draft_id":    {Type: "string", Description: "Deleted draft ID, for delete"},
					"revision":    {Type: "string", Description: "Revision identifier, for delete"},
					"message":     {Type: "string", Description: "Publish review message, for publish"},
					"notify":      {Type: "string", Description: "Notification level applied, for publish"},
				}},
				Annotations: destructiveAnnotations("Manage Draft Comments"),
			},
			build: wrapHandler(buildDrafts),
		},
		{
			spec: toolSpec{
				Name:        "gerrit_change_action",
				Description: "Perform a lifecycle or metadata action on a Gerrit change",
				InputSchema: jsonSchema{
					Type: "object",
					Properties: withCommonProps(map[string]schemaProp{
						"action": {
							Type:        "string",
							Description: "Change action to perform",
							Enum:        []string{"submit", "abandon", "restore", "set-ready", "set-wip", "rebase", "revert", "revert-submission", "move", "cherry-pick", "topic", "hashtags", "attention", "private", "add-reviewer", "remove-reviewer"},
						},
						"change_id":       {Type: "string", Description: "Change number, Change-Id, or URL"},
						"message":         {Type: "string", Description: "Action message or reason"},
						"branch":          {Type: "string", Description: "Destination branch (for move/cherry-pick)"},
						"base":            {Type: "string", Description: "Base revision (for rebase/cherry-pick)"},
						"topic":           {Type: "string", Description: "Topic name (for topic/revert)"},
						"delete":          {Type: "boolean", Description: "Remove/unset flag (for topic, private, attention)"},
						"add":             {Type: "array", Description: "Hashtags to add", Items: &schemaProp{Type: "string"}},
						"remove":          {Type: "array", Description: "Hashtags to remove", Items: &schemaProp{Type: "string"}},
						"user":            {Type: "string", Description: "Target user (for attention)"},
						"reviewers":       {Type: "array", Description: "Reviewer accounts (for add-reviewer/remove-reviewer)", Items: &schemaProp{Type: "string"}},
						"cc":              {Type: "boolean", Description: "Add reviewers as CC (for add-reviewer)"},
						"notify":          {Type: "string", Description: "Notification level", Enum: []string{"none", "owner", "owner_reviewers", "all"}},
						"keep_votes":      {Type: "boolean", Description: "Keep all votes when moving"},
						"allow_conflicts": {Type: "boolean", Description: "Allow conflicts during rebase/cherry-pick"},
					}),
					Required: []string{"action"},
				},
				OutputSchema: &jsonSchema{Type: "object", Properties: map[string]schemaProp{
					"status":    {Type: "string", Description: "Result status"},
					"action":    {Type: "string", Description: "Change action performed"},
					"change_id": {Type: "string", Description: "Change-Id of the change"},
				}},
				Annotations: destructiveAnnotations("Change Lifecycle Action"),
			},
			build: wrapHandler(buildChangeAction),
		},
		{
			spec: toolSpec{
				Name:        "gerrit_reviewers",
				Description: "List reviewers on a Gerrit change, or suggest reviewers and groups matching a query",
				InputSchema: jsonSchema{
					Type: "object",
					Properties: withCommonProps(map[string]schemaProp{
						"change_id": {Type: "string", Description: "Change number, Change-Id, or URL"},
						"suggest":   {Type: "string", Description: "Search text; when set, returns reviewer suggestions instead of the current reviewers"},
						"limit":     {Type: "integer", Description: "Maximum suggestions to return (with suggest)"},
					}),
				},
				OutputSchema: &jsonSchema{Type: "object", Properties: map[string]schemaProp{
					"status":      {Type: "string", Description: "Result status"},
					"change_id":   {Type: "string", Description: "Change-Id of the change"},
					"reviewers":   {Type: "array", Description: "Current reviewers, without suggest", Items: &schemaProp{Type: "object"}},
					"suggestions": {Type: "array", Description: "Suggested accounts and groups, with suggest", Items: &schemaProp{Type: "object"}},
				}},
				Annotations: readOnlyAnnotations("List or Suggest Reviewers"),
			},
			build: wrapHandler(buildReviewers),
		},
		{
			spec: toolSpec{
				Name:        "gerrit_bugs",
				Description: "Extract bug and issue references from a Gerrit change's commit message",
				InputSchema: jsonSchema{
					Type: "object",
					Properties: withCommonProps(map[string]schemaProp{
						"change_id": {Type: "string", Description: "Change number, Change-Id, or URL"},
						"patterns":  {Type: "array", Description: "Regular expressions for bug IDs (capture group 1 is the ID). Replaces the default Bug/Fixes/Closes footer and Jira-key matching", Items: &schemaProp{Type: "string"}},
					}),
				},
				OutputSchema: &jsonSchema{Type: "object", Properties: map[string]schemaProp{
					"status":    {Type: "string", Description: "Result status"},
					"change_id": {Type: "string", Description: "Change-Id of the change"},
					"bugs":      {Type: "array", Description: "Bug references with id and source", Items: &schemaProp{Type: "object"}},
				}},
				Annotations: readOnlyAnnotations("Extract Bug References"),
			},
			build: wrapHandler(buildBugs),
		},
		{
			spec: toolSpec{
				Name:        "gerrit_api",
				Description: "Send a raw request to any Gerrit REST API endpoint",
				InputSchema: jsonSchema{
					Type: "object",
					Properties: withCommonProps(map[string]schemaProp{
						"method":       {Type: "string", Description: "HTTP method", Default: "GET"},
						"path":         {Type: "string", Description: "REST API path (e.g. '/changes/12345/detail')"},
						"query":        {Type: "object", Description: "Query parameters", AdditionalProperties: &schemaProp{Type: "string"}},
						"body":         {Type: "string", Description: "Request body"},
						"content_type": {Type: "string", Description: "Content-Type header for request body"},
						"anonymous":    {Type: "boolean", Description: "Skip authentication and /a/ prefix"},
					}),
					Required: []string{"path"},
				},
				OutputSchema: &jsonSchema{Type: "object", Properties: map[string]schemaProp{
					"status":   {Type: "string", Description: "Result status"},
					"method":   {Type: "string", Description: "HTTP method sent"},
					"path":     {Type: "string", Description: "REST API path requested"},
					"response": {Description: "Parsed JSON response body, or response text"},
				}},
				Annotations: destructiveAnnotations("Raw Gerrit REST API"),
			},
			build: wrapHandler(buildAPI),
		},
		{
			spec: toolSpec{
				Name:        "gerrit_profiles",
				Description: "List configured Gerrit host profiles and the default profile",
				InputSchema: jsonSchema{
					Type:       "object",
					Properties: withCommonProps(map[string]schemaProp{}),
				},
				OutputSchema: &jsonSchema{Type: "object", Properties: map[string]schemaProp{
					"status":          {Type: "string", Description: "Result status"},
					"default_profile": {Type: "string", Description: "Name of the default profile, if one is set"},
					"profiles": {Type: "array", Description: "Configured profiles", Items: &schemaProp{Type: "object", Properties: map[string]schemaProp{
						"name":              {Type: "string", Description: "Profile name"},
						"host":              {Type: "string", Description: "Gerrit host"},
						"username":          {Type: "string", Description: "Account username"},
						"default":           {Type: "boolean", Description: "Whether this is the default profile"},
						"retrigger_comment": {Type: "string", Description: "Comment used to retrigger CI"},
					}}},
				}},
				Annotations: readOnlyAnnotations("List Gerrit Profiles"),
			},
			build: wrapHandler(buildProfiles),
		},
	}
}

type profilesArgs struct{}

func buildProfiles(_ profilesArgs) ([]string, string, error) {
	return []string{"profiles", "--json"}, "", nil
}
