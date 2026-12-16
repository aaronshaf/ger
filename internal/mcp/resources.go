package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"
)

const (
	mimeJSON = "application/json"
	mimeText = "text/plain"
	mimeTS   = "text/typescript"
)

type resourceSpec struct {
	URI         string `json:"uri"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	MimeType    string `json:"mimeType,omitempty"`
}

type resourceTemplateSpec struct {
	URITemplate string `json:"uriTemplate"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	MimeType    string `json:"mimeType,omitempty"`
}

type resourceListResult struct {
	Resources []resourceSpec `json:"resources"`
}

type resourceTemplateListResult struct {
	ResourceTemplates []resourceTemplateSpec `json:"resourceTemplates"`
}

type resourceURIParams struct {
	URI string `json:"uri"`
}

type resourceReadResult struct {
	Contents []resourceContents `json:"contents"`
}

type resourceContents struct {
	URI      string `json:"uri"`
	MimeType string `json:"mimeType"`
	Text     string `json:"text"`
}

type resourceContent struct {
	mime string
	text string
}

type resourceRef struct {
	kind     string
	changeID string
	file     string
	profile  string
}

var staticResources = []resourceSpec{
	{URI: "gerrit://mine", Name: "mine", Description: "Open changes owned by the current user", MimeType: mimeJSON},
	{URI: "gerrit://incoming", Name: "incoming", Description: "Open changes awaiting your review", MimeType: mimeJSON},
	{URI: "gerrit://profiles", Name: "profiles", Description: "Configured Gerrit host profiles", MimeType: mimeJSON},
	{URI: "gerrit://schema/types.d.ts", Name: "types", Description: "TypeScript declarations for Code Mode tool calling", MimeType: mimeTS},
	{URI: "gerrit://schema/tools.json", Name: "tools", Description: "Machine-readable MCP tool schema catalog", MimeType: mimeJSON},
}

var resourceTemplates = []resourceTemplateSpec{
	{URITemplate: "gerrit://changes/{change_id}", Name: "change", Description: "Change metadata", MimeType: mimeJSON},
	{URITemplate: "gerrit://changes/{change_id}/diff", Name: "change-diff", Description: "Change diff", MimeType: mimeJSON},
	{URITemplate: "gerrit://changes/{change_id}/comments", Name: "change-comments", Description: "Change comments", MimeType: mimeJSON},
	{URITemplate: "gerrit://changes/{change_id}/files", Name: "change-files", Description: "Changed files", MimeType: mimeJSON},
	{URITemplate: "gerrit://changes/{change_id}/revisions", Name: "change-revisions", Description: "Patchset revisions", MimeType: mimeJSON},
	{URITemplate: "gerrit://changes/{change_id}/file/{path}", Name: "change-file", Description: "File content at the change patchset", MimeType: mimeText},
}

var changeSubresources = []string{"diff", "comments", "files", "revisions"}

// parseResourceURI validates a gerrit:// URI and identifies the resource it names.
func parseResourceURI(raw string) (resourceRef, *rpcError) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "gerrit" || u.User != nil || u.Fragment != "" || u.Opaque != "" {
		return resourceRef{}, &rpcError{Code: codeInvalidParams, Message: "Unknown resource: " + raw}
	}
	var segs []string
	if p := strings.TrimPrefix(u.Path, "/"); p != "" {
		segs = strings.Split(p, "/")
	}
	for _, seg := range segs {
		if strings.TrimSpace(seg) == "" || seg == "." || seg == ".." {
			return resourceRef{}, &rpcError{Code: codeInvalidParams, Message: "Invalid resource path: " + raw}
		}
	}
	ref := resourceRef{profile: u.Query().Get("profile")}
	switch {
	case u.Host == "schema" && len(segs) == 1 && segs[0] == "types.d.ts":
		ref.kind = "types"
	case u.Host == "schema" && len(segs) == 1 && segs[0] == "tools.json":
		ref.kind = "tools"
	case u.Host == "changes" && len(segs) > 0:
		kind, file, ok := changeResourceKind(segs[1:])
		if !ok {
			return resourceRef{}, &rpcError{Code: codeInvalidParams, Message: "Unknown resource: " + raw}
		}
		ref.kind, ref.changeID, ref.file = kind, segs[0], file
	case len(segs) == 0 && (u.Host == "mine" || u.Host == "incoming" || u.Host == "profiles"):
		ref.kind = u.Host
	default:
		return resourceRef{}, &rpcError{Code: codeInvalidParams, Message: "Unknown resource: " + raw}
	}
	return ref, nil
}

func changeResourceKind(rest []string) (kind, file string, ok bool) {
	switch {
	case len(rest) == 0:
		return "change", "", true
	case len(rest) == 1 && slices.Contains(changeSubresources, rest[0]):
		return rest[0], "", true
	case len(rest) >= 2 && rest[0] == "file":
		return "file", strings.Join(rest[1:], "/"), true
	}
	return "", "", false
}

// cliArgs returns the ger invocation for a resource kind other than types and tools.
func (r resourceRef) cliArgs() []string {
	var args []string
	switch r.kind {
	case "mine":
		args, _, _ = buildSearch(searchArgs{Query: "is:open owner:self"})
	case "incoming":
		args, _, _ = buildSearch(searchArgs{Query: "is:open reviewer:self -owner:self"})
	case "profiles":
		args = []string{"profiles", "--json"}
	case "change":
		args, _, _ = buildShow(showArgs{ChangeID: r.changeID, NoDiff: true})
	case "diff":
		args, _, _ = buildDiff(diffArgs{ChangeID: r.changeID})
	case "comments":
		args, _, _ = buildComments(commentsArgs{ChangeID: r.changeID})
	case "files":
		args, _, _ = buildFiles(filesArgs{ChangeID: r.changeID, Mode: "files"})
	case "revisions":
		args, _, _ = buildFiles(filesArgs{ChangeID: r.changeID, Mode: "revisions"})
	default:
		args, _, _ = buildCat(catArgs{ChangeID: r.changeID, File: r.file})
	}
	return args
}

// pollCLIArgs returns a lightweight 1-HTTP-request ger invocation for subscription polling.
func (r resourceRef) pollCLIArgs() []string {
	switch r.kind {
	case "change":
		return appendOptionalChangeID([]string{"show", "--meta-only", "--json"}, r.changeID)
	case "comments":
		return appendOptionalChangeID([]string{"comments", "--no-context", "--json"}, r.changeID)
	default:
		return r.cliArgs()
	}
}

// readResource returns a resource's content. A *rpcError with -32602 means the URI is invalid; -32002 means ger failed.
func (s *Server) readResource(ctx context.Context, uri string) (resourceContent, *rpcError) {
	return s.fetchResource(ctx, uri, false)
}

func (s *Server) pollResource(ctx context.Context, uri string) (resourceContent, *rpcError) {
	return s.fetchResource(ctx, uri, true)
}

func (s *Server) fetchResource(ctx context.Context, uri string, lightweight bool) (resourceContent, *rpcError) {
	ref, bad := parseResourceURI(uri)
	if bad != nil {
		return resourceContent{}, bad
	}
	switch ref.kind {
	case "types":
		return resourceContent{mime: mimeTS, text: GenerateTypeScriptDefs(s.activeSpecs())}, nil
	case "tools":
		return resourceContent{mime: mimeJSON, text: GenerateToolCatalogJSON(s.activeSpecs(), s.events.List().EventTypes...)}, nil
	}
	args := ref.cliArgs()
	if lightweight {
		args = ref.pollCLIArgs()
	}
	stdout, stderr, exitCode := s.safeRun(ctx, args, "", "", ref.profile)
	if exitCode != 0 {
		return resourceContent{}, &rpcError{Code: codeResourceFailure, Message: bestErrorText(stdout, stderr, exitCode)}
	}
	if ref.kind != "file" {
		return resourceContent{mime: mimeJSON, text: stdout}, nil
	}
	var f struct {
		Content string `json:"content"`
	}
	if err := json.Unmarshal([]byte(stdout), &f); err != nil {
		return resourceContent{}, &rpcError{Code: codeResourceFailure, Message: "Invalid cat output: " + err.Error()}
	}
	return resourceContent{mime: mimeText, text: f.Content}, nil
}

func (s *Server) handleResourcesRead(ctx context.Context, id, rawParams json.RawMessage) *rpcResponse {
	var p resourceURIParams
	if err := json.Unmarshal(rawParams, &p); err != nil {
		return errorResponse(id, codeInvalidParams, "Invalid params: "+err.Error())
	}
	content, rerr := s.readResource(ctx, p.URI)
	if rerr != nil {
		return errorResponse(id, rerr.Code, rerr.Message)
	}
	s.emitLog("info", "ger", map[string]any{"event": "resources/read", "uri": strings.SplitN(p.URI, "?", 2)[0], "time": s.now().UTC().Format(time.RFC3339)})
	return resultResponse(id, resourceReadResult{Contents: []resourceContents{{URI: p.URI, MimeType: content.mime, Text: content.text}}})
}

func (s *Server) handleSubscribe(ctx context.Context, id, rawParams json.RawMessage) *rpcResponse {
	var p resourceURIParams
	if err := json.Unmarshal(rawParams, &p); err != nil {
		return errorResponse(id, codeInvalidParams, "Invalid params: "+err.Error())
	}
	s.mu.Lock()
	_, exists := s.subs[p.URI]
	atLimit := !exists && len(s.subs) >= maxSubscriptions
	s.mu.Unlock()
	if atLimit {
		return errorResponse(id, codeInvalidParams, fmt.Sprintf("subscription limit reached (max %d)", maxSubscriptions))
	}
	content, rerr := s.pollResource(ctx, p.URI)
	if rerr != nil {
		return errorResponse(id, rerr.Code, rerr.Message)
	}
	if ctx.Err() != nil {
		return errorResponse(id, codeResourceFailure, ctx.Err().Error())
	}
	s.mu.Lock()
	if _, exists := s.subs[p.URI]; !exists && len(s.subs) >= maxSubscriptions {
		s.mu.Unlock()
		return errorResponse(id, codeInvalidParams, fmt.Sprintf("subscription limit reached (max %d)", maxSubscriptions))
	}
	s.subs[p.URI] = hashText(content.text)
	s.startWatcherLocked()
	s.mu.Unlock()
	return resultResponse(id, struct{}{})
}

func (s *Server) handleUnsubscribe(id, rawParams json.RawMessage) *rpcResponse {
	var p resourceURIParams
	if err := json.Unmarshal(rawParams, &p); err != nil {
		return errorResponse(id, codeInvalidParams, "Invalid params: "+err.Error())
	}
	if _, bad := parseResourceURI(p.URI); bad != nil {
		return errorResponse(id, bad.Code, bad.Message)
	}
	s.mu.Lock()
	delete(s.subs, p.URI)
	s.mu.Unlock()
	return resultResponse(id, struct{}{})
}

// startWatcherLocked starts the poll watcher for the active Serve call. The caller holds s.mu.
func (s *Server) startWatcherLocked() {
	if s.sess == nil || s.sess.watchDone != nil {
		return
	}
	done := make(chan struct{})
	s.sess.watchDone = done
	go s.watch(s.sess.ctx, done)
}

func (s *Server) watch(ctx context.Context, done chan<- struct{}) {
	defer close(done)
	failures := 0
	for {
		timer := time.NewTimer(backoffInterval(s.pollInterval, failures))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
			if s.pollSubscriptions(ctx) {
				failures++
			} else {
				failures = 0
			}
		}
	}
}

// pollSubscriptions checks all subscribed URIs using lightweight polling and
// reports true if any subscription poll failed (so local resources like
// gerrit://profiles cannot mask remote Gerrit 429/5xx backoff).
func (s *Server) pollSubscriptions(ctx context.Context) bool {
	s.mu.Lock()
	uris := sortedKeys(s.subs)
	s.mu.Unlock()
	hadFailure := false
	for _, uri := range uris {
		content, rerr := s.pollResource(ctx, uri)
		if rerr != nil {
			hadFailure = true
			continue
		}
		h := hashText(content.text)
		s.mu.Lock()
		prev, ok := s.subs[uri]
		changed := ok && prev != h
		if changed {
			s.subs[uri] = h
		}
		s.mu.Unlock()
		if changed {
			s.notify("notifications/resources/updated", map[string]string{"uri": uri})
		}
	}
	return hadFailure
}

func hashText(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}
