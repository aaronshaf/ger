package gerrit

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net"
	"net/http"
	neturl "net/url"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/aaronshaf/ger/internal/apperr"
	"github.com/aaronshaf/ger/internal/config"
)

const (
	dialTimeout    = 10 * time.Second
	headerTimeout  = 30 * time.Second
	idleTimeout    = 60 * time.Second
	maxJSONBytes   = 64 << 20
	maxTextBytes   = 64 << 20
	maxRetries     = 2
	retryBaseDelay = 400 * time.Millisecond
	maxRetryDelay  = 30 * time.Second
)

var gerritXSSI = []byte(")]}'")

// Client communicates with a Gerrit server's authenticated REST API (/a/...).
type Client struct {
	baseURL    string
	authHeader string
	userAgent  string
	idle       time.Duration
	retries    int
	retryBase  time.Duration
	sleep      func(context.Context, time.Duration) error
	maxJSON    int64
	maxText    int64
	http       *http.Client
	noRedirect *http.Client
}

// NewClient builds a Client from configuration.
func NewClient(cfg *config.Config, userAgent string) (*Client, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	c := NewClientWith(cfg.NormalizedHost(), cfg.AuthHeader(), nil)
	if userAgent != "" {
		c.userAgent = userAgent
	}
	return c, nil
}

func defaultTransport() http.RoundTripper {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.DialContext = (&net.Dialer{Timeout: dialTimeout, KeepAlive: 30 * time.Second}).DialContext
	t.ResponseHeaderTimeout = headerTimeout
	return t
}

// NewClientWith builds a Client from explicit values. A nil transport uses the
// hardened default transport.
func NewClientWith(baseURL, authHeader string, transport http.RoundTripper) *Client {
	if transport == nil {
		transport = defaultTransport()
	}
	return &Client{
		baseURL:    strings.TrimRight(baseURL, "/"),
		authHeader: authHeader,
		userAgent:  "ger",
		idle:       idleTimeout,
		retries:    maxRetries,
		retryBase:  retryBaseDelay,
		sleep:      sleepContext,
		maxJSON:    maxJSONBytes,
		maxText:    maxTextBytes,
		http:       &http.Client{Transport: transport, CheckRedirect: guardRedirect},
		noRedirect: &http.Client{
			Transport: transport,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

// BaseURL returns the configured Gerrit base URL without trailing slash.
func (c *Client) BaseURL() string { return c.baseURL }

func effectivePort(u *neturl.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return "443"
	case "http":
		return "80"
	default:
		return ""
	}
}

// guardRedirect prevents leaking credentials to another host, subdomain, or
// port, and refuses HTTPS-to-HTTP downgrades.
func guardRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	first := via[0].URL
	if strings.EqualFold(first.Scheme, "https") && strings.EqualFold(req.URL.Scheme, "http") {
		return fmt.Errorf("refusing to follow a redirect from https to http (%s)", req.URL.Redacted())
	}
	upgrade := strings.EqualFold(first.Scheme, "http") && strings.EqualFold(req.URL.Scheme, "https")
	sameHost := strings.EqualFold(first.Hostname(), req.URL.Hostname())
	samePort := effectivePort(first) == effectivePort(req.URL)
	if !sameHost || (!upgrade && !samePort) {
		req.Header.Del("Authorization")
	}
	return nil
}

type idleBody struct {
	rc     io.ReadCloser
	timer  *time.Timer
	d      time.Duration
	cancel context.CancelFunc
	fired  atomic.Bool
}

func newIdleBody(rc io.ReadCloser, d time.Duration, cancel context.CancelFunc) *idleBody {
	b := &idleBody{rc: rc, d: d, cancel: cancel}
	b.timer = time.AfterFunc(d, func() {
		b.fired.Store(true)
		cancel()
	})
	return b
}

func (b *idleBody) Read(p []byte) (int, error) {
	n, err := b.rc.Read(p)
	if n > 0 {
		b.timer.Reset(b.d)
	}
	return n, err
}

func (b *idleBody) Close() error {
	b.timer.Stop()
	err := b.rc.Close()
	b.cancel()
	return err
}

func retryableStatus(code int) bool {
	switch code {
	case http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	}
	return false
}

func retryableError(err error) bool {
	var cert x509.CertificateInvalidError
	var unknown x509.UnknownAuthorityError
	var host x509.HostnameError
	var dns *net.DNSError
	switch {
	case errors.As(err, &cert), errors.As(err, &unknown), errors.As(err, &host):
		return false
	case errors.As(err, &dns):
		return dns.IsTemporary || dns.IsTimeout
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, syscall.ECONNRESET), errors.Is(err, syscall.ECONNREFUSED):
		return true
	}
	var ue *neturl.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	var op *net.OpError
	if errors.As(err, &op) {
		return true
	}
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

func (c *Client) retryDelay(attempt int, resp *http.Response) time.Duration {
	if resp != nil {
		if v := resp.Header.Get("Retry-After"); v != "" {
			if secs, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && secs >= 0 {
				return min(time.Duration(secs)*time.Second, maxRetryDelay)
			}
			if t, err := http.ParseTime(v); err == nil {
				return min(max(time.Until(t), 0), maxRetryDelay)
			}
		}
	}
	d := c.retryBase << attempt
	return d + time.Duration(rand.Int63n(int64(d/4)+1)) //nolint:gosec // jitter, not security
}

func sleepContext(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// StripXSSI removes Gerrit's anti-XSSI ")]}'\n" prefix.
func StripXSSI(data []byte) []byte {
	if bytes.HasPrefix(data, gerritXSSI) {
		data = data[len(gerritXSSI):]
		if len(data) > 0 && data[0] == '\r' {
			data = data[1:]
		}
		if len(data) > 0 && data[0] == '\n' {
			data = data[1:]
		}
	}
	return data
}

func (c *Client) doRaw(ctx context.Context, method, path string, bodyBytes []byte, authenticated bool, limit int64) ([]byte, error) {
	ct := ""
	if bodyBytes != nil {
		ct = "application/json"
	}
	return c.doRawWithContentType(ctx, method, path, ct, bodyBytes, authenticated, limit)
}

func (c *Client) doRawWithContentType(ctx context.Context, method, path, contentType string, bodyBytes []byte, authenticated bool, limit int64) ([]byte, error) {
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	fullURL := c.baseURL + path
	retries := 0
	if method == http.MethodGet {
		retries = c.retries
	}

	var resp *http.Response
	for attempt := 0; ; attempt++ {
		var bodyReader io.Reader
		if bodyBytes != nil {
			bodyReader = bytes.NewReader(bodyBytes)
		}
		reqCtx, cancel := context.WithCancel(ctx)
		req, err := http.NewRequestWithContext(reqCtx, method, fullURL, bodyReader)
		if err != nil {
			cancel()
			return nil, apperr.Wrap(apperr.KindInternal, err, "Failed to build request: %v", err)
		}
		if authenticated && c.authHeader != "" {
			req.Header.Set("Authorization", c.authHeader)
		}
		req.Header.Set("User-Agent", c.userAgent)
		if bodyBytes != nil && contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		httpClient := c.http
		if method != http.MethodGet {
			httpClient = c.noRedirect
		}
		resp, err = httpClient.Do(req)
		if err == nil {
			resp.Body = newIdleBody(resp.Body, c.idle, cancel)
		} else {
			if resp != nil && resp.Body != nil {
				_ = resp.Body.Close()
			}
			cancel()
		}

		last := attempt >= retries
		switch {
		case err != nil && (last || ctx.Err() != nil || !retryableError(err)):
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			e := apperr.Wrap(apperr.KindNetwork, err, "Request to Gerrit failed: %v", err)
			e.URL = fullURL
			return nil, e
		case err == nil && (last || !retryableStatus(resp.StatusCode)):
			goto done
		}
		delay := c.retryDelay(attempt, resp)
		if resp != nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
			_ = resp.Body.Close()
		}
		if sleepErr := c.sleep(ctx, delay); sleepErr != nil {
			return nil, sleepErr
		}
	}

done:
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		msg := fmt.Sprintf("Failed to read response: %v", err)
		if ib, ok := resp.Body.(*idleBody); ok && ib.fired.Load() {
			msg = fmt.Sprintf("Gerrit stopped sending data for %s", c.idle)
		}
		return nil, &apperr.Error{Kind: apperr.KindNetwork, Message: msg, URL: fullURL, Err: err}
	}
	if int64(len(data)) > limit {
		return nil, &apperr.Error{
			Kind:    apperr.KindNetwork,
			Message: fmt.Sprintf("Response from Gerrit exceeds %d MB limit", limit>>20),
			URL:     fullURL,
		}
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, httpStatusError(resp.StatusCode, data, fullURL)
	}
	return data, nil
}

func httpStatusError(status int, body []byte, fullURL string) error {
	text := strings.TrimSpace(string(StripXSSI(body)))
	if text == "" {
		text = fmt.Sprintf("HTTP %d: %s", status, http.StatusText(status))
	}
	kind := apperr.KindNetwork
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		kind = apperr.KindAuth
	case http.StatusNotFound:
		kind = apperr.KindNotFound
	case http.StatusBadRequest, http.StatusConflict, http.StatusPreconditionFailed, http.StatusUnprocessableEntity:
		kind = apperr.KindValidation
	}
	return &apperr.Error{
		Kind:       kind,
		Message:    text,
		URL:        fullURL,
		StatusCode: status,
	}
}

// DoRawAPI sends an arbitrary HTTP request to Gerrit and returns the raw
// response body (including any XSSI prefix; callers may strip it with StripXSSI).
// Authenticated requests automatically prefix path with /a/ if not already present.
func (c *Client) DoRawAPI(ctx context.Context, method, path, contentType string, body []byte, authenticated bool) ([]byte, error) {
	method = strings.ToUpper(strings.TrimSpace(method))
	if method == "" {
		method = http.MethodGet
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	pathOnly := path
	if idx := strings.IndexAny(pathOnly, "?#"); idx >= 0 {
		pathOnly = pathOnly[:idx]
	}
	for _, seg := range strings.Split(pathOnly, "/") {
		if seg == ".." {
			return nil, apperr.New(apperr.KindUsage, "API path must not contain '..' traversal segments: %q", path)
		}
	}
	if authenticated && !strings.HasPrefix(path, "/a/") && path != "/a" {
		path = "/a" + path
	}
	if body != nil && contentType == "" {
		contentType = "application/json"
	}
	return c.doRawWithContentType(ctx, method, path, contentType, body, authenticated, c.maxText)
}

// DoJSON sends an authenticated JSON request to a Gerrit REST path and decodes
// the XSSI-stripped JSON response into out (when non-nil).
func (c *Client) DoJSON(ctx context.Context, method, path string, payload any, out any) error {
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	if !strings.HasPrefix(path, "/a/") && path != "/a" {
		path = "/a" + path
	}
	return c.doJSON(ctx, strings.ToUpper(strings.TrimSpace(method)), path, payload, out)
}

func (c *Client) doJSON(ctx context.Context, method, path string, payload any, out any) error {
	var bodyBytes []byte
	if payload != nil {
		var err error
		bodyBytes, err = json.Marshal(payload)
		if err != nil {
			return apperr.Wrap(apperr.KindInternal, err, "Failed to encode request payload: %v", err)
		}
	}
	raw, err := c.doRaw(ctx, method, path, bodyBytes, true, c.maxJSON)
	if err != nil {
		return err
	}
	if out == nil {
		return nil
	}
	clean := bytes.TrimSpace(StripXSSI(raw))
	if len(clean) == 0 {
		return nil
	}
	if err := json.Unmarshal(clean, out); err != nil {
		return apperr.Wrap(apperr.KindNetwork, err, "Failed to parse Gerrit response: %v", err)
	}
	return nil
}

// TestConnection checks credentials by querying /a/accounts/self.
func (c *Client) TestConnection(ctx context.Context) (*AccountInfo, error) {
	var acct AccountInfo
	if err := c.doJSON(ctx, http.MethodGet, "/a/accounts/self", nil, &acct); err != nil {
		return nil, err
	}
	return &acct, nil
}

// ServerVersion verifies credentials against /a/config/server/version.
func (c *Client) ServerVersion(ctx context.Context) (string, error) {
	var ver string
	if err := c.doJSON(ctx, http.MethodGet, "/a/config/server/version", nil, &ver); err != nil {
		return "", err
	}
	return ver, nil
}

// DownloadCommitMsgHook fetches /tools/hooks/commit-msg from the Gerrit server.
func (c *Client) DownloadCommitMsgHook(ctx context.Context) (string, error) {
	raw, err := c.doRaw(ctx, http.MethodGet, "/tools/hooks/commit-msg", nil, false, 1<<20)
	if err != nil {
		// Retry authenticated in case the Gerrit server requires auth for /tools/hooks/
		raw, err = c.doRaw(ctx, http.MethodGet, "/a/tools/hooks/commit-msg", nil, true, 1<<20)
		if err != nil {
			return "", err
		}
	}
	return string(raw), nil
}

// GetChange retrieves detailed change information.
func (c *Client) GetChange(ctx context.Context, changeID string) (*ChangeInfo, error) {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return nil, err
	}
	path := fmt.Sprintf("/a/changes/%s?o=CURRENT_REVISION&o=CURRENT_COMMIT&o=DETAILED_LABELS&o=DETAILED_ACCOUNTS&o=SUBMITTABLE", neturl.PathEscape(norm))
	var ch ChangeInfo
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &ch); err != nil {
		return nil, err
	}
	return &ch, nil
}

// GetChangeDetail retrieves comprehensive change details via /detail including
// reviewers, messages, all revisions, submit requirements, attention set, and
// detailed labels in a single HTTP request.
func (c *Client) GetChangeDetail(ctx context.Context, changeID string) (*ChangeInfo, error) {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return nil, err
	}
	path := fmt.Sprintf(
		"/a/changes/%s/detail?o=CURRENT_REVISION&o=CURRENT_COMMIT&o=CURRENT_FILES&o=ALL_REVISIONS&o=DETAILED_LABELS&o=DETAILED_ACCOUNTS&o=SUBMITTABLE&o=SUBMIT_REQUIREMENTS&o=MESSAGES",
		neturl.PathEscape(norm),
	)
	var ch ChangeInfo
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &ch); err != nil {
		// Graceful fallback for older Gerrit instances (<3.5) that reject SUBMIT_REQUIREMENTS.
		if ae, ok := apperr.As(err); ok && ae.StatusCode == http.StatusBadRequest {
			fallback := fmt.Sprintf(
				"/a/changes/%s/detail?o=CURRENT_REVISION&o=CURRENT_COMMIT&o=CURRENT_FILES&o=ALL_REVISIONS&o=DETAILED_LABELS&o=DETAILED_ACCOUNTS&o=SUBMITTABLE&o=MESSAGES",
				neturl.PathEscape(norm),
			)
			if err2 := c.doJSON(ctx, http.MethodGet, fallback, nil, &ch); err2 == nil {
				return &ch, nil
			}
		}
		return nil, err
	}
	return &ch, nil
}

// ListChanges queries Gerrit changes using Gerrit search syntax.
func (c *Client) ListChanges(ctx context.Context, query string) ([]ChangeInfo, error) {
	return c.ListChangesWithLimit(ctx, query, 0)
}

// ListChangesWithLimit queries Gerrit changes with an optional server-side limit (n).
func (c *Client) ListChangesWithLimit(ctx context.Context, query string, limit int) ([]ChangeInfo, error) {
	if query == "" {
		query = "is:open"
	}
	path := "/a/changes/?q=" + neturl.QueryEscape(query) + "&o=LABELS&o=DETAILED_LABELS&o=DETAILED_ACCOUNTS&o=SUBMITTABLE&o=CURRENT_REVISION"
	if limit > 0 {
		path += fmt.Sprintf("&n=%d", limit)
	}
	var changes []ChangeInfo
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &changes); err != nil {
		return nil, err
	}
	return changes, nil
}

// ListProjects lists Gerrit projects, optionally filtered by regex pattern.
func (c *Client) ListProjects(ctx context.Context, pattern string) ([]ProjectInfo, error) {
	path := "/a/projects/"
	if pattern != "" {
		path += "?r=" + neturl.QueryEscape(pattern)
	}
	var rec map[string]ProjectInfo
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &rec); err != nil {
		return nil, err
	}
	projects := make([]ProjectInfo, 0, len(rec))
	for name, info := range rec {
		if info.Name == "" {
			info.Name = name
		}
		projects = append(projects, info)
	}
	sort.Slice(projects, func(i, j int) bool {
		return projects[i].Name < projects[j].Name
	})
	return projects, nil
}

// PostReview posts a review against the current revision.
func (c *Client) PostReview(ctx context.Context, changeID string, review ReviewInput) error {
	return c.PostReviewToRevision(ctx, changeID, "current", review)
}

// PostReviewToRevision posts a review against a specific revision (e.g. "current" or "3").
func (c *Client) PostReviewToRevision(ctx context.Context, changeID, revisionID string, review ReviewInput) error {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return err
	}
	if revisionID == "" {
		revisionID = "current"
	}
	path := fmt.Sprintf("/a/changes/%s/revisions/%s/review", neturl.PathEscape(norm), neturl.PathEscape(revisionID))
	return c.doJSON(ctx, http.MethodPost, path, review, nil)
}

// AbandonChange abandons a change with an optional message.
func (c *Client) AbandonChange(ctx context.Context, changeID, message string) error {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return err
	}
	body := map[string]string{}
	if message != "" {
		body["message"] = message
	}
	path := fmt.Sprintf("/a/changes/%s/abandon", neturl.PathEscape(norm))
	return c.doJSON(ctx, http.MethodPost, path, body, nil)
}

// RestoreChange restores an abandoned change with an optional message.
func (c *Client) RestoreChange(ctx context.Context, changeID, message string) (*ChangeInfo, error) {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return nil, err
	}
	body := map[string]string{}
	if message != "" {
		body["message"] = message
	}
	path := fmt.Sprintf("/a/changes/%s/restore", neturl.PathEscape(norm))
	var ch ChangeInfo
	if err := c.doJSON(ctx, http.MethodPost, path, body, &ch); err != nil {
		return nil, err
	}
	return &ch, nil
}

// SetReady marks a WIP change as ready for review.
func (c *Client) SetReady(ctx context.Context, changeID, message string) error {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return err
	}
	body := map[string]string{}
	if message != "" {
		body["message"] = message
	}
	path := fmt.Sprintf("/a/changes/%s/ready", neturl.PathEscape(norm))
	return c.doJSON(ctx, http.MethodPost, path, body, nil)
}

// SetWIP marks a change as work-in-progress.
func (c *Client) SetWIP(ctx context.Context, changeID, message string) error {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return err
	}
	body := map[string]string{}
	if message != "" {
		body["message"] = message
	}
	path := fmt.Sprintf("/a/changes/%s/wip", neturl.PathEscape(norm))
	return c.doJSON(ctx, http.MethodPost, path, body, nil)
}

// RebaseChange rebases a change onto target branch HEAD or opts.Base.
func (c *Client) RebaseChange(ctx context.Context, changeID string, opts RebaseOptions) (*ChangeInfo, error) {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return nil, err
	}
	body := map[string]any{}
	if opts.Base != "" {
		body["base"] = opts.Base
	}
	if opts.AllowConflicts {
		body["allow_conflicts"] = true
	}
	path := fmt.Sprintf("/a/changes/%s/revisions/current/rebase", neturl.PathEscape(norm))
	var ch ChangeInfo
	if err := c.doJSON(ctx, http.MethodPost, path, body, &ch); err != nil {
		return nil, err
	}
	return &ch, nil
}

// SubmitChange submits a change for merging.
func (c *Client) SubmitChange(ctx context.Context, changeID string) (*SubmitInfo, error) {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return nil, err
	}
	path := fmt.Sprintf("/a/changes/%s/submit", neturl.PathEscape(norm))
	var info SubmitInfo
	if err := c.doJSON(ctx, http.MethodPost, path, map[string]any{}, &info); err != nil {
		return nil, err
	}
	return &info, nil
}

// GetRevision retrieves a specific revision (e.g. "current" or "3").
func (c *Client) GetRevision(ctx context.Context, changeID, revisionID string) (*RevisionInfo, error) {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return nil, err
	}
	if revisionID == "" {
		revisionID = "current"
	}
	// Gerrit doesn't have a standalone GET /revisions/{rev} returning RevisionInfo on all versions;
	// use /revisions/{rev}/commit or query ?o=ALL_REVISIONS. Try direct endpoint first, fallback to ALL_REVISIONS.
	path := fmt.Sprintf("/a/changes/%s?o=ALL_REVISIONS&o=CURRENT_REVISION", neturl.PathEscape(norm))
	var ch ChangeInfo
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &ch); err != nil {
		return nil, err
	}
	if revisionID == "current" {
		if ch.CurrentRevision != "" {
			if rev, ok := ch.Revisions[ch.CurrentRevision]; ok && rev != nil {
				return rev, nil
			}
		}
		return nil, apperr.New(apperr.KindNotFound, "Current revision not found for change %s", changeID)
	}
	if targetNum, err := strconv.Atoi(revisionID); err == nil {
		for _, rev := range ch.Revisions {
			if rev != nil && rev.Number == targetNum {
				return rev, nil
			}
		}
	}
	if rev, ok := ch.Revisions[revisionID]; ok && rev != nil {
		return rev, nil
	}
	return nil, apperr.New(apperr.KindNotFound, "Patchset %s not found on change %s", revisionID, changeID)
}

// GetFiles retrieves changed files in a revision.
func (c *Client) GetFiles(ctx context.Context, changeID, revisionID string) (map[string]FileInfo, error) {
	return c.GetFilesWithBase(ctx, changeID, revisionID, "")
}

// GetFilesWithBase retrieves changed files in a revision, optionally diffed
// against a base patchset number/revision.
func (c *Client) GetFilesWithBase(ctx context.Context, changeID, revisionID, base string) (map[string]FileInfo, error) {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return nil, err
	}
	if revisionID == "" {
		revisionID = "current"
	}
	path := fmt.Sprintf("/a/changes/%s/revisions/%s/files", neturl.PathEscape(norm), neturl.PathEscape(revisionID))
	if base != "" {
		path += "?base=" + neturl.QueryEscape(base)
	}
	var files map[string]FileInfo
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &files); err != nil {
		return nil, err
	}
	return files, nil
}

// GetFileDiff retrieves structured diff content for a single file.
func (c *Client) GetFileDiff(ctx context.Context, changeID, filePath, revisionID, base string) (*FileDiffContent, error) {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return nil, err
	}
	if revisionID == "" {
		revisionID = "current"
	}
	path := fmt.Sprintf("/a/changes/%s/revisions/%s/files/%s/diff",
		neturl.PathEscape(norm), neturl.PathEscape(revisionID), neturl.PathEscape(filePath))
	if base != "" {
		path += "?base=" + neturl.QueryEscape(base)
	}
	var diff FileDiffContent
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &diff); err != nil {
		return nil, err
	}
	return &diff, nil
}

// GetPatch retrieves the unified diff patch for a revision (decoded from base64).
func (c *Client) GetPatch(ctx context.Context, changeID, revisionID string) (string, error) {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return "", err
	}
	if revisionID == "" {
		revisionID = "current"
	}
	path := fmt.Sprintf("/a/changes/%s/revisions/%s/patch", neturl.PathEscape(norm), neturl.PathEscape(revisionID))
	raw, err := c.doRaw(ctx, http.MethodGet, path, nil, true, c.maxText)
	if err != nil {
		return "", err
	}
	cleaned := strings.TrimSpace(string(raw))
	decoded, err := base64.StdEncoding.DecodeString(cleaned)
	if err != nil {
		return "", apperr.Wrap(apperr.KindNetwork, err, "Failed to decode base64 patch data: %v", err)
	}
	return string(decoded), nil
}

// GetAllComments retrieves all inline comments across ALL patchsets via
// GET /a/changes/{id}/comments.
func (c *Client) GetAllComments(ctx context.Context, changeID string) (map[string][]CommentInfo, error) {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return nil, err
	}
	path := fmt.Sprintf("/a/changes/%s/comments", neturl.PathEscape(norm))
	var comments map[string][]CommentInfo
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &comments); err != nil {
		return nil, err
	}
	if comments == nil {
		comments = map[string][]CommentInfo{}
	}
	return comments, nil
}

// GetRevisionComments retrieves comments on a specific revision via
// GET /a/changes/{id}/revisions/{rev}/comments.
func (c *Client) GetRevisionComments(ctx context.Context, changeID, revisionID string) (map[string][]CommentInfo, error) {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return nil, err
	}
	if revisionID == "" {
		revisionID = "current"
	}
	path := fmt.Sprintf("/a/changes/%s/revisions/%s/comments", neturl.PathEscape(norm), neturl.PathEscape(revisionID))
	var comments map[string][]CommentInfo
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &comments); err != nil {
		return nil, err
	}
	if comments == nil {
		comments = map[string][]CommentInfo{}
	}
	return comments, nil
}

// GetRobotComments retrieves robot/CI comments across all patchsets via
// GET /a/changes/{id}/robotcomments.
func (c *Client) GetRobotComments(ctx context.Context, changeID string) (map[string][]RobotCommentInfo, error) {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return nil, err
	}
	path := fmt.Sprintf("/a/changes/%s/robotcomments", neturl.PathEscape(norm))
	var comments map[string][]RobotCommentInfo
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &comments); err != nil {
		return nil, err
	}
	if comments == nil {
		comments = map[string][]RobotCommentInfo{}
	}
	return comments, nil
}

// GetPortedComments retrieves inline comments ported onto revisionID via
// GET /a/changes/{id}/revisions/{rev}/ported_comments.
func (c *Client) GetPortedComments(ctx context.Context, changeID, revisionID string) (map[string][]CommentInfo, error) {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return nil, err
	}
	if revisionID == "" {
		revisionID = "current"
	}
	path := fmt.Sprintf("/a/changes/%s/revisions/%s/ported_comments", neturl.PathEscape(norm), neturl.PathEscape(revisionID))
	var comments map[string][]CommentInfo
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &comments); err != nil {
		return nil, err
	}
	if comments == nil {
		comments = map[string][]CommentInfo{}
	}
	return comments, nil
}

// GetDrafts retrieves all unpublished draft comments belonging to the caller
// across all patchsets via GET /a/changes/{id}/drafts.
func (c *Client) GetDrafts(ctx context.Context, changeID string) (map[string][]CommentInfo, error) {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return nil, err
	}
	path := fmt.Sprintf("/a/changes/%s/drafts", neturl.PathEscape(norm))
	var drafts map[string][]CommentInfo
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &drafts); err != nil {
		return nil, err
	}
	if drafts == nil {
		drafts = map[string][]CommentInfo{}
	}
	return drafts, nil
}

// CreateDraft creates a draft comment on a revision via
// PUT /a/changes/{id}/revisions/{rev}/drafts.
func (c *Client) CreateDraft(ctx context.Context, changeID, revisionID string, input DraftInput) (*CommentInfo, error) {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return nil, err
	}
	if revisionID == "" {
		revisionID = "current"
	}
	path := fmt.Sprintf("/a/changes/%s/revisions/%s/drafts", neturl.PathEscape(norm), neturl.PathEscape(revisionID))
	var created CommentInfo
	if err := c.doJSON(ctx, http.MethodPut, path, input, &created); err != nil {
		return nil, err
	}
	if created.Path == "" {
		created.Path = input.Path
	}
	return &created, nil
}

// DeleteDraft deletes a draft comment via
// DELETE /a/changes/{id}/revisions/{rev}/drafts/{draft-id}.
func (c *Client) DeleteDraft(ctx context.Context, changeID, revisionID, draftID string) error {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return err
	}
	if revisionID == "" {
		revisionID = "current"
	}
	path := fmt.Sprintf("/a/changes/%s/revisions/%s/drafts/%s",
		neturl.PathEscape(norm), neturl.PathEscape(revisionID), neturl.PathEscape(draftID))
	return c.doJSON(ctx, http.MethodDelete, path, nil, nil)
}

// GetFileContent fetches raw file content for a revision (base64-decoded) via
// GET /a/changes/{id}/revisions/{rev}/files/{file}/content. When parent > 0,
// fetches the file from the 1-based parent commit instead.
func (c *Client) GetFileContent(ctx context.Context, changeID, revisionID, filePath string, parent int) ([]byte, error) {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return nil, err
	}
	if revisionID == "" {
		revisionID = "current"
	}
	path := fmt.Sprintf("/a/changes/%s/revisions/%s/files/%s/content",
		neturl.PathEscape(norm), neturl.PathEscape(revisionID), neturl.PathEscape(filePath))
	if parent > 0 {
		path += fmt.Sprintf("?parent=%d", parent)
	}
	raw, err := c.doRaw(ctx, http.MethodGet, path, nil, true, c.maxText)
	if err != nil {
		return nil, err
	}
	cleaned := strings.TrimSpace(string(raw))
	if cleaned == "" {
		return []byte{}, nil
	}
	decoded, err := base64.StdEncoding.DecodeString(cleaned)
	if err != nil {
		return nil, apperr.Wrap(apperr.KindNetwork, err, "Failed to decode base64 file content: %v", err)
	}
	return decoded, nil
}

// GetMergeable retrieves mergeability information for a revision via
// GET /a/changes/{id}/revisions/{rev}/mergeable.
func (c *Client) GetMergeable(ctx context.Context, changeID, revisionID string) (*MergeableInfo, error) {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return nil, err
	}
	if revisionID == "" {
		revisionID = "current"
	}
	path := fmt.Sprintf("/a/changes/%s/revisions/%s/mergeable", neturl.PathEscape(norm), neturl.PathEscape(revisionID))
	var info MergeableInfo
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &info); err != nil {
		return nil, err
	}
	return &info, nil
}

// RevertChange creates a revert change for a merged change via POST /a/changes/{id}/revert.
func (c *Client) RevertChange(ctx context.Context, changeID string, input RevertInput) (*ChangeInfo, error) {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return nil, err
	}
	path := fmt.Sprintf("/a/changes/%s/revert", neturl.PathEscape(norm))
	var ch ChangeInfo
	if err := c.doJSON(ctx, http.MethodPost, path, input, &ch); err != nil {
		return nil, err
	}
	return &ch, nil
}

// MoveChange moves an open change to another destination branch via POST /a/changes/{id}/move.
func (c *Client) MoveChange(ctx context.Context, changeID string, input MoveInput) (*ChangeInfo, error) {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return nil, err
	}
	path := fmt.Sprintf("/a/changes/%s/move", neturl.PathEscape(norm))
	var ch ChangeInfo
	if err := c.doJSON(ctx, http.MethodPost, path, input, &ch); err != nil {
		return nil, err
	}
	return &ch, nil
}

// CherryPickRevision server-side cherry-picks a revision to another branch via
// POST /a/changes/{id}/revisions/{rev}/cherrypick.
func (c *Client) CherryPickRevision(ctx context.Context, changeID, revisionID string, input CherryPickInput) (*ChangeInfo, error) {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return nil, err
	}
	if revisionID == "" {
		revisionID = "current"
	}
	path := fmt.Sprintf("/a/changes/%s/revisions/%s/cherrypick", neturl.PathEscape(norm), neturl.PathEscape(revisionID))
	var ch ChangeInfo
	if err := c.doJSON(ctx, http.MethodPost, path, input, &ch); err != nil {
		return nil, err
	}
	return &ch, nil
}

// SetPrivate marks a change as private via POST /a/changes/{id}/private.
func (c *Client) SetPrivate(ctx context.Context, changeID, message string) error {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return err
	}
	path := fmt.Sprintf("/a/changes/%s/private", neturl.PathEscape(norm))
	return c.doJSON(ctx, http.MethodPost, path, PrivateInput{Message: message}, nil)
}

// UnsetPrivate unmarks a private change via DELETE /a/changes/{id}/private.
func (c *Client) UnsetPrivate(ctx context.Context, changeID, message string) error {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return err
	}
	path := fmt.Sprintf("/a/changes/%s/private", neturl.PathEscape(norm))
	var payload any
	if message != "" {
		payload = PrivateInput{Message: message}
	}
	return c.doJSON(ctx, http.MethodDelete, path, payload, nil)
}

// GetAttentionSet retrieves the current attention set of a change.
// Gerrit's GET /changes/{id}/attention returns a JSON array of AttentionSetEntry
// (unlike ChangeInfo.attention_set which is a map); this method handles both shapes.
func (c *Client) GetAttentionSet(ctx context.Context, changeID string) (map[string]AttentionSetEntry, error) {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return nil, err
	}
	path := fmt.Sprintf("/a/changes/%s/attention", neturl.PathEscape(norm))
	var raw json.RawMessage
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &raw); err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return map[string]AttentionSetEntry{}, nil
	}
	if trimmed[0] == '[' {
		var list []AttentionSetEntry
		if err := json.Unmarshal(trimmed, &list); err != nil {
			return nil, apperr.Wrap(apperr.KindNetwork, err, "Failed to parse Gerrit response: %v", err)
		}
		entries := make(map[string]AttentionSetEntry, len(list))
		for i, ent := range list {
			key := strconv.Itoa(ent.Account.AccountID)
			if ent.Account.AccountID == 0 {
				if ent.Account.Username != "" {
					key = ent.Account.Username
				} else if ent.Account.Email != "" {
					key = ent.Account.Email
				} else {
					key = strconv.Itoa(i)
				}
			}
			entries[key] = ent
		}
		return entries, nil
	}
	var entries map[string]AttentionSetEntry
	if err := json.Unmarshal(trimmed, &entries); err != nil {
		return nil, apperr.Wrap(apperr.KindNetwork, err, "Failed to parse Gerrit response: %v", err)
	}
	if entries == nil {
		entries = map[string]AttentionSetEntry{}
	}
	return entries, nil
}

// AddToAttentionSet adds a user to a change's attention set.
func (c *Client) AddToAttentionSet(ctx context.Context, changeID string, input AttentionInput) (*AccountInfo, error) {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return nil, err
	}
	path := fmt.Sprintf("/a/changes/%s/attention", neturl.PathEscape(norm))
	var acct AccountInfo
	if err := c.doJSON(ctx, http.MethodPost, path, input, &acct); err != nil {
		return nil, err
	}
	return &acct, nil
}

// RemoveFromAttentionSet removes a user from a change's attention set.
func (c *Client) RemoveFromAttentionSet(ctx context.Context, changeID, accountID string, input AttentionRemoveInput) error {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return err
	}
	path := fmt.Sprintf("/a/changes/%s/attention/%s", neturl.PathEscape(norm), neturl.PathEscape(accountID))
	return c.doJSON(ctx, http.MethodDelete, path, input, nil)
}

// GetRelatedChanges retrieves the relation chain for a revision.
func (c *Client) GetRelatedChanges(ctx context.Context, changeID, revisionID string) (*RelatedChangesInfo, error) {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return nil, err
	}
	if revisionID == "" {
		revisionID = "current"
	}
	path := fmt.Sprintf("/a/changes/%s/revisions/%s/related", neturl.PathEscape(norm), neturl.PathEscape(revisionID))
	var rel RelatedChangesInfo
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &rel); err != nil {
		return nil, err
	}
	return &rel, nil
}

// GetSubmittedTogether retrieves changes that would be submitted together with changeID.
func (c *Client) GetSubmittedTogether(ctx context.Context, changeID string) (*SubmittedTogetherInfo, error) {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return nil, err
	}
	path := fmt.Sprintf("/a/changes/%s/submitted_together?o=NON_VISIBLE_CHANGES", neturl.PathEscape(norm))
	var raw json.RawMessage
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &raw); err != nil {
		// Only retry without ?o=NON_VISIBLE_CHANGES on HTTP 400 (unsupported option on older Gerrit).
		if ae, ok := apperr.As(err); ok && ae.StatusCode == http.StatusBadRequest {
			fallbackPath := fmt.Sprintf("/a/changes/%s/submitted_together", neturl.PathEscape(norm))
			if err2 := c.doJSON(ctx, http.MethodGet, fallbackPath, nil, &raw); err2 != nil {
				return nil, err2
			}
		} else {
			return nil, err
		}
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return &SubmittedTogetherInfo{}, nil
	}
	if trimmed[0] == '[' {
		var list []ChangeInfo
		if err := json.Unmarshal(trimmed, &list); err != nil {
			return nil, apperr.Wrap(apperr.KindNetwork, err, "Failed to parse Gerrit response: %v", err)
		}
		return &SubmittedTogetherInfo{Changes: list}, nil
	}
	var info SubmittedTogetherInfo
	if err := json.Unmarshal(trimmed, &info); err != nil {
		return nil, apperr.Wrap(apperr.KindNetwork, err, "Failed to parse Gerrit response: %v", err)
	}
	return &info, nil
}

// GetHashtags retrieves the hashtags on a change.
func (c *Client) GetHashtags(ctx context.Context, changeID string) ([]string, error) {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return nil, err
	}
	path := fmt.Sprintf("/a/changes/%s/hashtags", neturl.PathEscape(norm))
	var tags []string
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &tags); err != nil {
		return nil, err
	}
	sort.Strings(tags)
	return tags, nil
}

// SetHashtags adds and/or removes hashtags on a change and returns the updated list.
func (c *Client) SetHashtags(ctx context.Context, changeID string, input HashtagsInput) ([]string, error) {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return nil, err
	}
	path := fmt.Sprintf("/a/changes/%s/hashtags", neturl.PathEscape(norm))
	var tags []string
	if err := c.doJSON(ctx, http.MethodPost, path, input, &tags); err != nil {
		return nil, err
	}
	sort.Strings(tags)
	return tags, nil
}

// GetMessages retrieves meaningful change messages via ?o=MESSAGES.
func (c *Client) GetMessages(ctx context.Context, changeID string) ([]MessageInfo, error) {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return nil, err
	}
	path := fmt.Sprintf("/a/changes/%s?o=MESSAGES&o=DETAILED_ACCOUNTS", neturl.PathEscape(norm))
	var resp struct {
		Messages []MessageInfo `json:"messages"`
	}
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &resp); err != nil {
		return nil, err
	}
	return FilterMeaningfulMessages(resp.Messages), nil
}

// GetReviewers lists reviewers on a change.
func (c *Client) GetReviewers(ctx context.Context, changeID string) ([]ReviewerListItem, error) {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return nil, err
	}
	path := fmt.Sprintf("/a/changes/%s/reviewers", neturl.PathEscape(norm))
	var reviewers []ReviewerListItem
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &reviewers); err != nil {
		return nil, err
	}
	return reviewers, nil
}

// AddReviewer adds a reviewer or CC to a change.
func (c *Client) AddReviewer(ctx context.Context, changeID string, input ReviewerInput) (*ReviewerResult, error) {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return nil, err
	}
	path := fmt.Sprintf("/a/changes/%s/reviewers", neturl.PathEscape(norm))
	var res ReviewerResult
	if err := c.doJSON(ctx, http.MethodPost, path, input, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// RemoveReviewer removes a reviewer from a change.
func (c *Client) RemoveReviewer(ctx context.Context, changeID, accountID, notify string) error {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return err
	}
	path := fmt.Sprintf("/a/changes/%s/reviewers/%s/delete", neturl.PathEscape(norm), neturl.PathEscape(accountID))
	body := map[string]string{}
	if notify != "" {
		body["notify"] = notify
	}
	return c.doJSON(ctx, http.MethodPost, path, body, nil)
}

// GetTopic retrieves the topic of a change (empty string if unset or 404).
func (c *Client) GetTopic(ctx context.Context, changeID string) (string, error) {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return "", err
	}
	path := fmt.Sprintf("/a/changes/%s/topic", neturl.PathEscape(norm))
	var topic string
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &topic); err != nil {
		if ae, ok := apperr.As(err); ok && ae.StatusCode == http.StatusNotFound {
			return "", nil
		}
		return "", err
	}
	return topic, nil
}

// SetTopic sets the topic on a change.
func (c *Client) SetTopic(ctx context.Context, changeID, topic string) (string, error) {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return "", err
	}
	path := fmt.Sprintf("/a/changes/%s/topic", neturl.PathEscape(norm))
	var out string
	if err := c.doJSON(ctx, http.MethodPut, path, map[string]string{"topic": topic}, &out); err != nil {
		return "", err
	}
	return out, nil
}

// DeleteTopic removes the topic from a change.
func (c *Client) DeleteTopic(ctx context.Context, changeID string) error {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return err
	}
	path := fmt.Sprintf("/a/changes/%s/topic", neturl.PathEscape(norm))
	return c.doJSON(ctx, http.MethodDelete, path, nil, nil)
}

// ListGroups queries Gerrit groups.
func (c *Client) ListGroups(ctx context.Context, opts ListGroupsOptions) ([]GroupInfo, error) {
	params := make([]string, 0, 6)
	if opts.Owned {
		params = append(params, "owned")
	}
	if opts.Project != "" {
		params = append(params, "p="+neturl.QueryEscape(opts.Project))
	}
	if opts.User != "" {
		params = append(params, "user="+neturl.QueryEscape(opts.User))
	}
	if opts.Pattern != "" {
		params = append(params, "r="+neturl.QueryEscape(opts.Pattern))
	}
	if opts.Limit > 0 {
		params = append(params, fmt.Sprintf("n=%d", opts.Limit))
	}
	if opts.Skip > 0 {
		params = append(params, fmt.Sprintf("S=%d", opts.Skip))
	}
	path := "/a/groups/"
	if len(params) > 0 {
		path += "?" + strings.Join(params, "&")
	}
	var rec map[string]GroupInfo
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &rec); err != nil {
		return nil, err
	}
	groups := make([]GroupInfo, 0, len(rec))
	for name, g := range rec {
		if g.Name == "" {
			g.Name = name
		}
		groups = append(groups, g)
	}
	sort.Slice(groups, func(i, j int) bool {
		a, b := groups[i].Name, groups[j].Name
		if a == "" {
			a = groups[i].ID
		}
		if b == "" {
			b = groups[j].ID
		}
		return a < b
	})
	return groups, nil
}

// GetGroupDetail retrieves detailed group info including members and subgroups.
func (c *Client) GetGroupDetail(ctx context.Context, groupID string) (*GroupDetailInfo, error) {
	path := fmt.Sprintf("/a/groups/%s/detail", neturl.PathEscape(groupID))
	var detail GroupDetailInfo
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &detail); err != nil {
		return nil, err
	}
	return &detail, nil
}

// GetGroupMembers lists all members of a Gerrit group.
func (c *Client) GetGroupMembers(ctx context.Context, groupID string) ([]AccountInfo, error) {
	path := fmt.Sprintf("/a/groups/%s/members/", neturl.PathEscape(groupID))
	var members []AccountInfo
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &members); err != nil {
		return nil, err
	}
	return members, nil
}

// FetchMergedChanges paginates merged changes for contribution analytics.
// Returns the changes and a boolean indicating whether the result cap was hit.
func (c *Client) FetchMergedChanges(ctx context.Context, opts MergedChangesOptions) ([]ChangeInfo, bool, error) {
	limit := opts.MaxResults
	if limit <= 0 {
		limit = 500
	}
	var all []ChangeInfo
	start := 0
	capped := false
	for {
		remaining := limit - len(all)
		if remaining <= 0 {
			break
		}
		pageSize := min(remaining, 500)
		q := "status:merged after:" + opts.After
		if opts.Before != "" {
			q += " before:" + opts.Before
		}
		if opts.Repo != "" {
			q += " project:" + opts.Repo
		}
		path := fmt.Sprintf("/a/changes/?q=%s&o=DETAILED_ACCOUNTS&n=%d&S=%d", neturl.QueryEscape(q), pageSize, start)
		var page []ChangeInfo
		if err := c.doJSON(ctx, http.MethodGet, path, nil, &page); err != nil {
			return nil, false, err
		}
		all = append(all, page...)
		hasMore := len(page) > 0 && page[len(page)-1].MoreChanges
		if len(all) >= limit {
			capped = hasMore
			break
		}
		if !hasMore && len(page) < pageSize {
			break
		}
		if len(page) == 0 {
			break
		}
		start += len(page)
	}
	if len(all) > limit {
		all = all[:limit]
	}
	return all, capped, nil
}
