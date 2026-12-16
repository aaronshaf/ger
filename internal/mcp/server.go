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
	"sort"
	"strconv"
	"strings"
)

const (
	jsonrpcVersion        = "2.0"
	latestProtocolVersion = "2025-06-18"
	marchProtocolVersion  = "2025-03-26"
	compatProtocolVersion = "2024-11-05"
	maxScannerBuffer      = 10 * 1024 * 1024

	serverInstructions = "Gerrit Code Review MCP server backed by ger. Omit change_id to auto-detect from HEAD's Change-Id footer in work_dir. Pass profile to target a named ~/.ger/config.json profile, or omit to auto-match by git remote. Use gerrit_api for any Gerrit REST endpoint not covered by a dedicated tool."

	codeParseError     = -32700
	codeInvalidRequest = -32600
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
)

// Runner executes a ger CLI invocation with optional stdin, working directory,
// and config profile, returning captured stdout, stderr, and exit code.
type Runner func(ctx context.Context, args []string, stdin, workDir, profile string) (stdout, stderr string, exitCode int)

// Server serves MCP JSON-RPC 2.0 requests over newline-delimited stdio.
type Server struct {
	version string
	run     Runner
	tools   []toolDef
	byName  map[string]toolDef
}

// NewServer creates a new MCP Server with the given server version and CLI runner.
func NewServer(version string, run Runner) *Server {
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
	return &Server{
		version: version,
		run:     run,
		tools:   defs,
		byName:  byName,
	}
}

// Serve reads newline-delimited JSON-RPC 2.0 messages from in and writes
// compact single-line JSON-RPC 2.0 responses to out until EOF or ctx cancellation.
func (s *Server) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 0, 64*1024), maxScannerBuffer)

	scanCtx, cancelScan := context.WithCancel(ctx)
	defer cancelScan()

	lines := make(chan string)
	scanErr := make(chan error, 1)
	go func() {
		defer close(lines)
		for scanner.Scan() {
			select {
			case lines <- scanner.Text():
			case <-scanCtx.Done():
				scanErr <- scanCtx.Err()
				return
			}
		}
		scanErr <- scanner.Err()
	}()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case raw, ok := <-lines:
			if !ok {
				return <-scanErr
			}
			line := strings.TrimSpace(raw)
			if line == "" {
				continue
			}
			if resp := s.handleLine(ctx, line); resp != nil {
				data, _ := json.Marshal(resp)
				if _, err := out.Write(append(data, '\n')); err != nil {
					return err
				}
			}
		}
	}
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
	Tools struct{} `json:"tools"`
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
	Type                 string      `json:"type"`
	Description          string      `json:"description,omitempty"`
	Enum                 []string    `json:"enum,omitempty"`
	Default              any         `json:"default,omitempty"`
	Items                *schemaProp `json:"items,omitempty"`
	AdditionalProperties *schemaProp `json:"additionalProperties,omitempty"`
}

type toolSpec struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema jsonSchema      `json:"inputSchema"`
	Annotations toolAnnotations `json:"annotations"`
}

type toolHandler func(raw json.RawMessage) (args []string, stdin string, err error)

type toolDef struct {
	spec  toolSpec
	build toolHandler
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

func (s *Server) handleLine(ctx context.Context, line string) *rpcResponse {
	var req rpcRequest
	if err := json.Unmarshal([]byte(line), &req); err != nil {
		var typeErr *json.UnmarshalTypeError
		if errors.As(err, &typeErr) {
			return errorResponse(json.RawMessage("null"), codeInvalidRequest, "Invalid Request: "+err.Error())
		}
		return errorResponse(json.RawMessage("null"), codeParseError, "Parse error: "+err.Error())
	}
	if req.JSONRPC != jsonrpcVersion || strings.TrimSpace(req.Method) == "" {
		id := req.ID
		if len(id) == 0 {
			id = json.RawMessage("null")
		}
		return errorResponse(id, codeInvalidRequest, "Invalid Request")
	}
	if len(req.ID) == 0 {
		return nil
	}
	if strings.TrimSpace(string(req.ID)) == "null" {
		return errorResponse(json.RawMessage("null"), codeInvalidRequest, "Invalid Request: request id must not be null")
	}

	switch req.Method {
	case "initialize":
		return s.handleInitialize(req.ID, req.Params)
	case "ping":
		return resultResponse(req.ID, struct{}{})
	case "tools/list":
		return s.handleToolsList(req.ID)
	case "tools/call":
		return s.handleToolsCall(ctx, req.ID, req.Params)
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
	pv := latestProtocolVersion
	switch params.ProtocolVersion {
	case compatProtocolVersion, marchProtocolVersion, latestProtocolVersion:
		pv = params.ProtocolVersion
	}
	return resultResponse(id, initializeResult{
		ProtocolVersion: pv,
		Capabilities:    capabilities{Tools: struct{}{}},
		ServerInfo:      serverInfo{Name: "ger", Version: s.version},
		Instructions:    serverInstructions,
	})
}

func (s *Server) handleToolsList(id json.RawMessage) *rpcResponse {
	specs := make([]toolSpec, len(s.tools))
	for i, t := range s.tools {
		specs[i] = t.spec
	}
	return resultResponse(id, toolsListResult{Tools: specs})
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
	Query string `json:"query"`
	Limit int    `json:"limit"`
}

func buildSearch(a searchArgs) ([]string, string, error) {
	q := strings.TrimSpace(a.Query)
	if q == "" {
		return nil, "", errors.New("query is required")
	}
	if a.Limit < 0 {
		return nil, "", errors.New("limit must be positive")
	}
	args := []string{"search"}
	if a.Limit > 0 {
		args = append(args, "--limit", strconv.Itoa(a.Limit))
	}
	args = append(args, "--json")
	return appendPositional(args, q), "", nil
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
	case "abandon", "restore":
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
						"query": {Type: "string", Description: "Gerrit search query (e.g. 'is:open owner:self')"},
						"limit": {Type: "integer", Description: "Maximum number of changes to return"},
					}),
					Required: []string{"query"},
				},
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
						"change_id":       {Type: "string", Description: "Change number, Change-Id, or URL"},
						"message":         {Type: "string", Description: "Overall review message"},
						"code_review":     {Type: "integer", Description: "Code-Review vote (-2 to +2)"},
						"verified":        {Type: "integer", Description: "Verified vote (-1 to +1)"},
						"labels":          {Type: "object", Description: "Custom label votes", AdditionalProperties: &schemaProp{Type: "integer"}},
						"comments":        {Type: "array", Description: "Batch inline comments/replies", Items: &schemaProp{Type: "object"}},
						"drafts":          {Type: "string", Description: "Draft handling mode", Enum: []string{"keep", "publish", "publish-all", "delete"}},
						"ready":           {Type: "boolean", Description: "Mark WIP change as ready for review"},
						"wip":             {Type: "boolean", Description: "Mark change as work-in-progress"},
						"notify":          {Type: "string", Description: "Notification level", Enum: []string{"none", "owner", "owner_reviewers", "all"}},
						"tag":             {Type: "string", Description: "Review tag"},
						"omit_duplicates": {Type: "boolean", Description: "Omit comments identical to existing ones"},
					}),
				},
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
							Enum:        []string{"submit", "abandon", "restore", "rebase", "revert", "move", "cherry-pick", "topic", "hashtags", "attention", "private", "add-reviewer", "remove-reviewer"},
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
				Annotations: destructiveAnnotations("Change Lifecycle Action"),
			},
			build: wrapHandler(buildChangeAction),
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
				Annotations: destructiveAnnotations("Raw Gerrit REST API"),
			},
			build: wrapHandler(buildAPI),
		},
	}
}
