package gerrit

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	neturl "net/url"
	"strings"

	"github.com/aaronshaf/ger/internal/apperr"
)

// ChangeCreateInput is the payload for POST /a/changes/.
type ChangeCreateInput struct {
	Project        string `json:"project"`
	Branch         string `json:"branch"`
	Subject        string `json:"subject"`
	Topic          string `json:"topic,omitempty"`
	Status         string `json:"status,omitempty"`
	BaseChange     string `json:"base_change,omitempty"`
	BaseCommit     string `json:"base_commit,omitempty"`
	NewBranch      bool   `json:"new_branch,omitempty"`
	WorkInProgress bool   `json:"work_in_progress,omitempty"`
	IsPrivate      bool   `json:"is_private,omitempty"`
	Notify         string `json:"notify,omitempty"`
}

// CommitMessageInfo is the response from GET /a/changes/{id}/message.
type CommitMessageInfo struct {
	Subject     string            `json:"subject,omitempty"`
	FullMessage string            `json:"full_message,omitempty"`
	Footers     map[string]string `json:"footers,omitempty"`
}

// FixInput is the payload for POST /a/changes/{id}/check.
type FixInput struct {
	DeletePatchSetIfCommitMissing bool   `json:"delete_patch_set_if_commit_missing,omitempty"`
	ExpectMergedAs                string `json:"expect_merged_as,omitempty"`
}

// ProblemInfo describes a consistency problem returned by Gerrit's check endpoint.
type ProblemInfo struct {
	Message string `json:"message"`
	Status  string `json:"status,omitempty"`
	Outcome string `json:"outcome,omitempty"`
}

// ChangeCheckResult represents a ChangeInfo with consistency check problems.
type ChangeCheckResult struct {
	ChangeInfo
	Problems []ProblemInfo `json:"problems,omitempty"`
}

// IncludedInInfo is the response from GET /a/changes/{id}/in.
type IncludedInInfo struct {
	Branches []string            `json:"branches"`
	Tags     []string            `json:"tags"`
	External map[string][]string `json:"external,omitempty"`
}

// PureRevertInfo is the response from GET /a/changes/{id}/pure_revert.
type PureRevertInfo struct {
	IsPureRevert bool `json:"is_pure_revert"`
}

// ActionInfo describes an available REST action on a change or revision.
type ActionInfo struct {
	Method  string `json:"method,omitempty"`
	Label   string `json:"label,omitempty"`
	Title   string `json:"title,omitempty"`
	Enabled bool   `json:"enabled,omitempty"`
}

// RevertSubmissionInfo is the response from POST /a/changes/{id}/revert_submission.
type RevertSubmissionInfo struct {
	RevertChanges []ChangeInfo `json:"revert_changes"`
}

// RebaseChainInfo is the response from POST /a/changes/{id}/rebase:chain.
type RebaseChainInfo struct {
	RebasedChanges    []ChangeInfo `json:"rebased_changes"`
	ContainsConflicts bool         `json:"contains_conflicts,omitempty"`
}

// BlameRangeInfo describes a 1-based line range in a blame entry.
type BlameRangeInfo struct {
	Start int `json:"start"`
	End   int `json:"end"`
}

// BlameInfo describes git blame metadata for a file region.
type BlameInfo struct {
	Author string           `json:"author"`
	ID     string           `json:"id"`
	Time   int64            `json:"time"`
	Commit string           `json:"commit"`
	Ranges []BlameRangeInfo `json:"ranges"`
}

// SubmitRecordLabel describes a label evaluation in a submit record.
type SubmitRecordLabel struct {
	Label     string       `json:"label"`
	Status    string       `json:"status"`
	AppliedBy *AccountInfo `json:"applied_by,omitempty"`
}

// SubmitRecordInfo describes a legacy submit record from test.submit_rule.
type SubmitRecordInfo struct {
	Status       string              `json:"status"`
	Labels       []SubmitRecordLabel `json:"labels,omitempty"`
	Requirements []map[string]any    `json:"requirements,omitempty"`
	ErrorMessage string              `json:"error_message,omitempty"`
}

// EditInfo describes an active change edit from GET /a/changes/{id}/edit.
type EditInfo struct {
	Commit             *CommitInfo         `json:"commit,omitempty"`
	BasePatchSetNumber int                 `json:"base_patch_set_number,omitempty"`
	BaseRevision       string              `json:"base_revision,omitempty"`
	Ref                string              `json:"ref,omitempty"`
	Fetch              map[string]any      `json:"fetch,omitempty"`
	Files              map[string]FileInfo `json:"files,omitempty"`
}

func normalizeChangeAndRev(changeID, rev string) (string, string, error) {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return "", "", err
	}
	rev = strings.TrimSpace(rev)
	if rev == "" {
		rev = "current"
	}
	return norm, rev, nil
}

func (c *Client) putEmptyChangeAction(ctx context.Context, changeID, action string) error {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return err
	}
	path := fmt.Sprintf("/a/changes/%s/%s", neturl.PathEscape(norm), action)
	return c.doJSON(ctx, http.MethodPut, path, nil, nil)
}

func decodeBase64Body(raw []byte, label string) ([]byte, error) {
	cleaned := strings.TrimSpace(string(raw))
	if cleaned == "" {
		return []byte{}, nil
	}
	decoded, err := base64.StdEncoding.DecodeString(cleaned)
	if err != nil {
		return nil, apperr.Wrap(apperr.KindNetwork, err, "Failed to decode base64 %s: %v", label, err)
	}
	return decoded, nil
}

// CreateChange creates a new Gerrit change via POST /a/changes/.
func (c *Client) CreateChange(ctx context.Context, input ChangeCreateInput) (*ChangeInfo, error) {
	var ch ChangeInfo
	if err := c.doJSON(ctx, http.MethodPost, "/a/changes/", input, &ch); err != nil {
		return nil, err
	}
	return &ch, nil
}

// DeleteChange deletes a change via DELETE /a/changes/{id}.
func (c *Client) DeleteChange(ctx context.Context, changeID string) error {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return err
	}
	path := fmt.Sprintf("/a/changes/%s", neturl.PathEscape(norm))
	return c.doJSON(ctx, http.MethodDelete, path, nil, nil)
}

// GetCommitMessage retrieves the commit message of a change via GET /a/changes/{id}/message,
// falling back to GET /a/changes/{id}/revisions/current/commit on Gerrit servers prior to 3.7
// where /message only supports PUT.
func (c *Client) GetCommitMessage(ctx context.Context, changeID string) (*CommitMessageInfo, error) {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return nil, err
	}
	escaped := neturl.PathEscape(norm)
	path := fmt.Sprintf("/a/changes/%s/message", escaped)
	var info CommitMessageInfo
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &info); err != nil {
		if ae, ok := apperr.As(err); ok && ae.StatusCode == http.StatusNotFound {
			commitPath := fmt.Sprintf("/a/changes/%s/revisions/current/commit", escaped)
			var ci CommitInfo
			if cErr := c.doJSON(ctx, http.MethodGet, commitPath, nil, &ci); cErr == nil {
				return &CommitMessageInfo{
					Subject:     ci.Subject,
					FullMessage: ci.Message,
				}, nil
			}
		}
		return nil, err
	}
	return &info, nil
}

// SetCommitMessage updates the commit message of a change via PUT /a/changes/{id}/message.
func (c *Client) SetCommitMessage(ctx context.Context, changeID, message, notify string) error {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return err
	}
	body := map[string]string{"message": message}
	if notify != "" {
		body["notify"] = notify
	}
	path := fmt.Sprintf("/a/changes/%s/message", neturl.PathEscape(norm))
	return c.doJSON(ctx, http.MethodPut, path, body, nil)
}

// CheckChange checks change consistency via GET /a/changes/{id}/check.
func (c *Client) CheckChange(ctx context.Context, changeID string) (*ChangeCheckResult, error) {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return nil, err
	}
	path := fmt.Sprintf("/a/changes/%s/check", neturl.PathEscape(norm))
	var res ChangeCheckResult
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// FixChange runs consistency fixes on a change via POST /a/changes/{id}/check.
func (c *Client) FixChange(ctx context.Context, changeID string, input FixInput) (*ChangeCheckResult, error) {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return nil, err
	}
	path := fmt.Sprintf("/a/changes/%s/check", neturl.PathEscape(norm))
	var res ChangeCheckResult
	if err := c.doJSON(ctx, http.MethodPost, path, input, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// IndexChange forces re-indexing of a change via POST /a/changes/{id}/index.
func (c *Client) IndexChange(ctx context.Context, changeID string) error {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return err
	}
	path := fmt.Sprintf("/a/changes/%s/index", neturl.PathEscape(norm))
	return c.doJSON(ctx, http.MethodPost, path, nil, nil)
}

// GetChangeIncludedIn lists branches and tags containing a merged change via GET /a/changes/{id}/in.
func (c *Client) GetChangeIncludedIn(ctx context.Context, changeID string) (*IncludedInInfo, error) {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return nil, err
	}
	path := fmt.Sprintf("/a/changes/%s/in", neturl.PathEscape(norm))
	var info IncludedInInfo
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &info); err != nil {
		return nil, err
	}
	if info.Branches == nil {
		info.Branches = []string{}
	}
	if info.Tags == nil {
		info.Tags = []string{}
	}
	return &info, nil
}

// GetPureRevert checks whether a change is a pure revert via GET /a/changes/{id}/pure_revert.
func (c *Client) GetPureRevert(ctx context.Context, changeID, claimedOriginal string) (*PureRevertInfo, error) {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return nil, err
	}
	path := fmt.Sprintf("/a/changes/%s/pure_revert", neturl.PathEscape(norm))
	if claimedOriginal != "" {
		path += "?o=" + neturl.QueryEscape(claimedOriginal)
	}
	var info PureRevertInfo
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &info); err != nil {
		return nil, err
	}
	return &info, nil
}

// GetChangeActions retrieves available change-level UI actions via GET /a/changes/{id}/actions.
func (c *Client) GetChangeActions(ctx context.Context, changeID string) (map[string]ActionInfo, error) {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return nil, err
	}
	path := fmt.Sprintf("/a/changes/%s/actions", neturl.PathEscape(norm))
	var actions map[string]ActionInfo
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &actions); err != nil {
		return nil, err
	}
	if actions == nil {
		actions = map[string]ActionInfo{}
	}
	return actions, nil
}

// GetRevisionActions retrieves available revision-level UI actions via GET /a/changes/{id}/revisions/{rev}/actions.
func (c *Client) GetRevisionActions(ctx context.Context, changeID, rev string) (map[string]ActionInfo, error) {
	norm, rev, err := normalizeChangeAndRev(changeID, rev)
	if err != nil {
		return nil, err
	}
	path := fmt.Sprintf("/a/changes/%s/revisions/%s/actions", neturl.PathEscape(norm), neturl.PathEscape(rev))
	var actions map[string]ActionInfo
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &actions); err != nil {
		return nil, err
	}
	if actions == nil {
		actions = map[string]ActionInfo{}
	}
	return actions, nil
}

// GetRevisionDescription retrieves the patchset description via GET /a/changes/{id}/revisions/{rev}/description.
func (c *Client) GetRevisionDescription(ctx context.Context, changeID, rev string) (string, error) {
	norm, rev, err := normalizeChangeAndRev(changeID, rev)
	if err != nil {
		return "", err
	}
	path := fmt.Sprintf("/a/changes/%s/revisions/%s/description", neturl.PathEscape(norm), neturl.PathEscape(rev))
	var desc string
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &desc); err != nil {
		return "", err
	}
	return desc, nil
}

// SetRevisionDescription sets the patchset description via PUT /a/changes/{id}/revisions/{rev}/description.
func (c *Client) SetRevisionDescription(ctx context.Context, changeID, rev, desc string) (string, error) {
	norm, rev, err := normalizeChangeAndRev(changeID, rev)
	if err != nil {
		return "", err
	}
	path := fmt.Sprintf("/a/changes/%s/revisions/%s/description", neturl.PathEscape(norm), neturl.PathEscape(rev))
	var out string
	if err := c.doJSON(ctx, http.MethodPut, path, map[string]string{"description": desc}, &out); err != nil {
		return "", err
	}
	return out, nil
}

// RevertSubmission reverts all changes in a submission via POST /a/changes/{id}/revert_submission.
func (c *Client) RevertSubmission(ctx context.Context, changeID, message, notify string) (*RevertSubmissionInfo, error) {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return nil, err
	}
	path := fmt.Sprintf("/a/changes/%s/revert_submission", neturl.PathEscape(norm))
	var info RevertSubmissionInfo
	if err := c.doJSON(ctx, http.MethodPost, path, RevertInput{Message: message, Notify: notify}, &info); err != nil {
		return nil, err
	}
	if info.RevertChanges == nil {
		info.RevertChanges = []ChangeInfo{}
	}
	return &info, nil
}

// RebaseChain rebases a chain of changes via POST /a/changes/{id}/rebase:chain.
func (c *Client) RebaseChain(ctx context.Context, changeID string, opts RebaseOptions) (*RebaseChainInfo, error) {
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
	path := fmt.Sprintf("/a/changes/%s/rebase:chain", neturl.PathEscape(norm))
	var info RebaseChainInfo
	if err := c.doJSON(ctx, http.MethodPost, path, body, &info); err != nil {
		return nil, err
	}
	if info.RebasedChanges == nil {
		info.RebasedChanges = []ChangeInfo{}
	}
	return &info, nil
}

// IgnoreChange marks a change as ignored via PUT /a/changes/{id}/ignore.
func (c *Client) IgnoreChange(ctx context.Context, changeID string) error {
	return c.putEmptyChangeAction(ctx, changeID, "ignore")
}

// UnignoreChange unmarks an ignored change via PUT /a/changes/{id}/unignore.
func (c *Client) UnignoreChange(ctx context.Context, changeID string) error {
	return c.putEmptyChangeAction(ctx, changeID, "unignore")
}

// MarkChangeReviewed marks a change as reviewed via PUT /a/changes/{id}/reviewed.
func (c *Client) MarkChangeReviewed(ctx context.Context, changeID string) error {
	return c.putEmptyChangeAction(ctx, changeID, "reviewed")
}

// MarkChangeUnreviewed marks a change as unreviewed via PUT /a/changes/{id}/unreviewed.
func (c *Client) MarkChangeUnreviewed(ctx context.Context, changeID string) error {
	return c.putEmptyChangeAction(ctx, changeID, "unreviewed")
}

// GetAssignee retrieves the assignee of a change via GET /a/changes/{id}/assignee.
// Returns (nil, nil) when the change has no assignee.
func (c *Client) GetAssignee(ctx context.Context, changeID string) (*AccountInfo, error) {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return nil, err
	}
	path := fmt.Sprintf("/a/changes/%s/assignee", neturl.PathEscape(norm))
	raw, err := c.doRaw(ctx, http.MethodGet, path, nil, true, c.maxJSON)
	if err != nil {
		return nil, err
	}
	clean := bytes.TrimSpace(StripXSSI(raw))
	if len(clean) == 0 || bytes.Equal(clean, []byte("null")) {
		return nil, nil
	}
	var acct AccountInfo
	if err := json.Unmarshal(clean, &acct); err != nil {
		return nil, apperr.Wrap(apperr.KindNetwork, err, "Failed to parse Gerrit response: %v", err)
	}
	return &acct, nil
}

// SetAssignee sets the assignee of a change via PUT /a/changes/{id}/assignee.
func (c *Client) SetAssignee(ctx context.Context, changeID, assignee string) (*AccountInfo, error) {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(assignee) == "" {
		return nil, apperr.New(apperr.KindValidation, "assignee cannot be empty")
	}
	path := fmt.Sprintf("/a/changes/%s/assignee", neturl.PathEscape(norm))
	var acct AccountInfo
	if err := c.doJSON(ctx, http.MethodPut, path, map[string]string{"assignee": assignee}, &acct); err != nil {
		return nil, err
	}
	return &acct, nil
}

// DeleteAssignee removes the assignee of a change via DELETE /a/changes/{id}/assignee.
func (c *Client) DeleteAssignee(ctx context.Context, changeID string) error {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return err
	}
	path := fmt.Sprintf("/a/changes/%s/assignee", neturl.PathEscape(norm))
	return c.doJSON(ctx, http.MethodDelete, path, nil, nil)
}

// ListReviewerVotes retrieves votes for a reviewer via GET /a/changes/{id}/reviewers/{rev}/votes/.
func (c *Client) ListReviewerVotes(ctx context.Context, changeID, reviewer string) (map[string]int, error) {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(reviewer) == "" {
		return nil, apperr.New(apperr.KindValidation, "reviewer identifier cannot be empty")
	}
	path := fmt.Sprintf("/a/changes/%s/reviewers/%s/votes/", neturl.PathEscape(norm), neturl.PathEscape(reviewer))
	var votes map[string]int
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &votes); err != nil {
		return nil, err
	}
	if votes == nil {
		votes = map[string]int{}
	}
	return votes, nil
}

// DeleteVote deletes a reviewer's vote on a label.
// When notify is set, uses POST .../votes/{label}/delete with DeleteVoteInput
// so the JSON payload is never sent on an HTTP DELETE request.
func (c *Client) DeleteVote(ctx context.Context, changeID, reviewer, label, notify string) error {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return err
	}
	if strings.TrimSpace(reviewer) == "" {
		return apperr.New(apperr.KindValidation, "reviewer identifier cannot be empty")
	}
	if strings.TrimSpace(label) == "" {
		return apperr.New(apperr.KindValidation, "label cannot be empty")
	}
	path := fmt.Sprintf("/a/changes/%s/reviewers/%s/votes/%s",
		neturl.PathEscape(norm), neturl.PathEscape(reviewer), neturl.PathEscape(label))
	if notify != "" {
		return c.doJSON(ctx, http.MethodPost, path+"/delete", map[string]string{"notify": notify}, nil)
	}
	return c.doJSON(ctx, http.MethodDelete, path, nil, nil)
}

// ListChangeMessages lists all change messages via GET /a/changes/{id}/messages.
func (c *Client) ListChangeMessages(ctx context.Context, changeID string) ([]MessageInfo, error) {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return nil, err
	}
	path := fmt.Sprintf("/a/changes/%s/messages", neturl.PathEscape(norm))
	var msgs []MessageInfo
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &msgs); err != nil {
		return nil, err
	}
	if msgs == nil {
		msgs = []MessageInfo{}
	}
	return msgs, nil
}

// GetChangeMessage retrieves a single change message via GET /a/changes/{id}/messages/{msg-id}.
func (c *Client) GetChangeMessage(ctx context.Context, changeID, msgID string) (*MessageInfo, error) {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(msgID) == "" {
		return nil, apperr.New(apperr.KindValidation, "message ID cannot be empty")
	}
	path := fmt.Sprintf("/a/changes/%s/messages/%s", neturl.PathEscape(norm), neturl.PathEscape(msgID))
	var msg MessageInfo
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &msg); err != nil {
		return nil, err
	}
	return &msg, nil
}

// DeleteChangeMessage deletes a change message via POST /a/changes/{id}/messages/{msg-id}/delete.
func (c *Client) DeleteChangeMessage(ctx context.Context, changeID, msgID, reason string) (*MessageInfo, error) {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(msgID) == "" {
		return nil, apperr.New(apperr.KindValidation, "message ID cannot be empty")
	}
	body := map[string]string{}
	if reason != "" {
		body["reason"] = reason
	}
	path := fmt.Sprintf("/a/changes/%s/messages/%s/delete", neturl.PathEscape(norm), neturl.PathEscape(msgID))
	var msg MessageInfo
	if err := c.doJSON(ctx, http.MethodPost, path, body, &msg); err != nil {
		return nil, err
	}
	return &msg, nil
}

// GetFileBlame retrieves git blame data for a file via GET /a/changes/{id}/revisions/{rev}/files/{path}/blame.
func (c *Client) GetFileBlame(ctx context.Context, changeID, rev, filePath string, base bool) ([]BlameInfo, error) {
	norm, rev, err := normalizeChangeAndRev(changeID, rev)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(filePath) == "" {
		return nil, apperr.New(apperr.KindValidation, "file path cannot be empty")
	}
	path := fmt.Sprintf("/a/changes/%s/revisions/%s/files/%s/blame",
		neturl.PathEscape(norm), neturl.PathEscape(rev), neturl.PathEscape(filePath))
	if base {
		path += "?base=t"
	}
	var blame []BlameInfo
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &blame); err != nil {
		return nil, err
	}
	if blame == nil {
		blame = []BlameInfo{}
	}
	return blame, nil
}

// GetMergeList retrieves commits merged by a merge commit via GET /a/changes/{id}/revisions/{rev}/mergelist.
func (c *Client) GetMergeList(ctx context.Context, changeID, rev string, parent int, links bool) ([]CommitInfo, error) {
	norm, rev, err := normalizeChangeAndRev(changeID, rev)
	if err != nil {
		return nil, err
	}
	path := fmt.Sprintf("/a/changes/%s/revisions/%s/mergelist", neturl.PathEscape(norm), neturl.PathEscape(rev))
	q := neturl.Values{}
	if parent > 0 {
		q.Set("parent", fmt.Sprintf("%d", parent))
	}
	if links {
		q.Set("links", "true")
	}
	if encoded := q.Encode(); encoded != "" {
		path += "?" + encoded
	}
	var commits []CommitInfo
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &commits); err != nil {
		return nil, err
	}
	if commits == nil {
		commits = []CommitInfo{}
	}
	return commits, nil
}

// GetPortedDrafts retrieves draft comments ported onto revision rev via GET /a/changes/{id}/revisions/{rev}/ported_drafts.
func (c *Client) GetPortedDrafts(ctx context.Context, changeID, rev string) (map[string][]CommentInfo, error) {
	norm, rev, err := normalizeChangeAndRev(changeID, rev)
	if err != nil {
		return nil, err
	}
	path := fmt.Sprintf("/a/changes/%s/revisions/%s/ported_drafts", neturl.PathEscape(norm), neturl.PathEscape(rev))
	var drafts map[string][]CommentInfo
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &drafts); err != nil {
		return nil, err
	}
	if drafts == nil {
		drafts = map[string][]CommentInfo{}
	}
	return drafts, nil
}

// GetRevisionArchive downloads a revision archive via GET /a/changes/{id}/revisions/{rev}/archive.
func (c *Client) GetRevisionArchive(ctx context.Context, changeID, rev, format string) ([]byte, error) {
	norm, rev, err := normalizeChangeAndRev(changeID, rev)
	if err != nil {
		return nil, err
	}
	path := fmt.Sprintf("/a/changes/%s/revisions/%s/archive", neturl.PathEscape(norm), neturl.PathEscape(rev))
	if format != "" {
		path += "?format=" + neturl.QueryEscape(format)
	}
	return c.doRaw(ctx, http.MethodGet, path, nil, true, c.maxText)
}

// TestSubmitRule tests a Prolog submit rule against a revision via POST /a/changes/{id}/revisions/{rev}/test.submit_rule.
func (c *Client) TestSubmitRule(ctx context.Context, changeID, rev string, input map[string]any) ([]SubmitRecordInfo, error) {
	norm, rev, err := normalizeChangeAndRev(changeID, rev)
	if err != nil {
		return nil, err
	}
	if input == nil {
		input = map[string]any{}
	}
	path := fmt.Sprintf("/a/changes/%s/revisions/%s/test.submit_rule", neturl.PathEscape(norm), neturl.PathEscape(rev))
	var records []SubmitRecordInfo
	if err := c.doJSON(ctx, http.MethodPost, path, input, &records); err != nil {
		return nil, err
	}
	if records == nil {
		records = []SubmitRecordInfo{}
	}
	return records, nil
}

// TestSubmitType tests a Prolog submit type rule against a revision via POST /a/changes/{id}/revisions/{rev}/test.submit_type.
func (c *Client) TestSubmitType(ctx context.Context, changeID, rev string, input map[string]any) (string, error) {
	norm, rev, err := normalizeChangeAndRev(changeID, rev)
	if err != nil {
		return "", err
	}
	if input == nil {
		input = map[string]any{}
	}
	path := fmt.Sprintf("/a/changes/%s/revisions/%s/test.submit_type", neturl.PathEscape(norm), neturl.PathEscape(rev))
	var submitType string
	if err := c.doJSON(ctx, http.MethodPost, path, input, &submitType); err != nil {
		return "", err
	}
	return submitType, nil
}

// CheckSubmitRequirement evaluates a submit requirement expression against a change via POST /a/changes/{id}/check.submit_requirement.
func (c *Client) CheckSubmitRequirement(ctx context.Context, changeID string, input map[string]any) (*SubmitRequirementResultInfo, error) {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return nil, err
	}
	if input == nil {
		input = map[string]any{}
	}
	path := fmt.Sprintf("/a/changes/%s/check.submit_requirement", neturl.PathEscape(norm))
	var res SubmitRequirementResultInfo
	if err := c.doJSON(ctx, http.MethodPost, path, input, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// GetChangeEdit retrieves the caller's active change edit via GET /a/changes/{id}/edit.
// Returns (nil, nil) when no change edit exists.
func (c *Client) GetChangeEdit(ctx context.Context, changeID string, list bool) (*EditInfo, error) {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return nil, err
	}
	path := fmt.Sprintf("/a/changes/%s/edit", neturl.PathEscape(norm))
	if list {
		path += "?list"
	}
	raw, err := c.doRaw(ctx, http.MethodGet, path, nil, true, c.maxJSON)
	if err != nil {
		return nil, err
	}
	clean := bytes.TrimSpace(StripXSSI(raw))
	if len(clean) == 0 || bytes.Equal(clean, []byte("null")) {
		return nil, nil
	}
	var edit EditInfo
	if err := json.Unmarshal(clean, &edit); err != nil {
		return nil, apperr.Wrap(apperr.KindNetwork, err, "Failed to parse Gerrit response: %v", err)
	}
	return &edit, nil
}

// PutChangeEditFile creates or updates a file in a change edit via PUT /a/changes/{id}/edit/{path}.
func (c *Client) PutChangeEditFile(ctx context.Context, changeID, filePath string, content []byte) error {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return err
	}
	if strings.TrimSpace(filePath) == "" {
		return apperr.New(apperr.KindValidation, "file path cannot be empty")
	}
	if content == nil {
		content = []byte{}
	}
	path := fmt.Sprintf("/a/changes/%s/edit/%s", neturl.PathEscape(norm), neturl.PathEscape(filePath))
	_, err = c.doRawWithContentType(ctx, http.MethodPut, path, "text/plain", content, true, c.maxJSON)
	return err
}

// GetChangeEditFileContent retrieves base64-decoded file content from a change edit via GET /a/changes/{id}/edit/{path}.
func (c *Client) GetChangeEditFileContent(ctx context.Context, changeID, filePath string) ([]byte, error) {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(filePath) == "" {
		return nil, apperr.New(apperr.KindValidation, "file path cannot be empty")
	}
	path := fmt.Sprintf("/a/changes/%s/edit/%s", neturl.PathEscape(norm), neturl.PathEscape(filePath))
	raw, err := c.doRaw(ctx, http.MethodGet, path, nil, true, c.maxText)
	if err != nil {
		return nil, err
	}
	return decodeBase64Body(raw, "edit file content")
}

// DeleteChangeEditFile deletes a file from a change edit via DELETE /a/changes/{id}/edit/{path}.
func (c *Client) DeleteChangeEditFile(ctx context.Context, changeID, filePath string) error {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return err
	}
	if strings.TrimSpace(filePath) == "" {
		return apperr.New(apperr.KindValidation, "file path cannot be empty")
	}
	path := fmt.Sprintf("/a/changes/%s/edit/%s", neturl.PathEscape(norm), neturl.PathEscape(filePath))
	return c.doJSON(ctx, http.MethodDelete, path, nil, nil)
}

// RenameChangeEditFile renames or moves a file in a change edit via POST /a/changes/{id}/edit.
func (c *Client) RenameChangeEditFile(ctx context.Context, changeID, oldPath, newPath string) error {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return err
	}
	if strings.TrimSpace(oldPath) == "" || strings.TrimSpace(newPath) == "" {
		return apperr.New(apperr.KindValidation, "old_path and new_path cannot be empty")
	}
	path := fmt.Sprintf("/a/changes/%s/edit", neturl.PathEscape(norm))
	return c.doJSON(ctx, http.MethodPost, path, map[string]string{"old_path": oldPath, "new_path": newPath}, nil)
}

// RestoreChangeEditFile restores a deleted file in a change edit via POST /a/changes/{id}/edit.
func (c *Client) RestoreChangeEditFile(ctx context.Context, changeID, restorePath string) error {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return err
	}
	if strings.TrimSpace(restorePath) == "" {
		return apperr.New(apperr.KindValidation, "restore_path cannot be empty")
	}
	path := fmt.Sprintf("/a/changes/%s/edit", neturl.PathEscape(norm))
	return c.doJSON(ctx, http.MethodPost, path, map[string]string{"restore_path": restorePath}, nil)
}

// GetChangeEditMessage retrieves the commit message of a change edit via GET /a/changes/{id}/edit:message.
// Gerrit returns the commit message base64-encoded as text/plain.
func (c *Client) GetChangeEditMessage(ctx context.Context, changeID string) (string, error) {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return "", err
	}
	path := fmt.Sprintf("/a/changes/%s/edit:message", neturl.PathEscape(norm))
	raw, err := c.doRaw(ctx, http.MethodGet, path, nil, true, c.maxText)
	if err != nil {
		return "", err
	}
	decoded, err := decodeBase64Content(raw)
	if err != nil {
		return "", apperr.Wrap(apperr.KindNetwork, err, "Failed to decode change edit message: %v", err)
	}
	return string(decoded), nil
}

// SetChangeEditMessage sets the commit message of a change edit via PUT /a/changes/{id}/edit:message.
func (c *Client) SetChangeEditMessage(ctx context.Context, changeID, message string) error {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return err
	}
	path := fmt.Sprintf("/a/changes/%s/edit:message", neturl.PathEscape(norm))
	return c.doJSON(ctx, http.MethodPut, path, map[string]string{"message": message}, nil)
}

// PublishChangeEdit publishes the active change edit as a new patchset via POST /a/changes/{id}/edit:publish.
func (c *Client) PublishChangeEdit(ctx context.Context, changeID, notify string) error {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return err
	}
	body := map[string]string{}
	if notify != "" {
		body["notify"] = notify
	}
	path := fmt.Sprintf("/a/changes/%s/edit:publish", neturl.PathEscape(norm))
	return c.doJSON(ctx, http.MethodPost, path, body, nil)
}

// RebaseChangeEdit rebases the active change edit onto the current patchset via POST /a/changes/{id}/edit:rebase.
func (c *Client) RebaseChangeEdit(ctx context.Context, changeID string) error {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return err
	}
	path := fmt.Sprintf("/a/changes/%s/edit:rebase", neturl.PathEscape(norm))
	return c.doJSON(ctx, http.MethodPost, path, nil, nil)
}

// DeleteChangeEdit deletes the active change edit via DELETE /a/changes/{id}/edit.
func (c *Client) DeleteChangeEdit(ctx context.Context, changeID string) error {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return err
	}
	path := fmt.Sprintf("/a/changes/%s/edit", neturl.PathEscape(norm))
	return c.doJSON(ctx, http.MethodDelete, path, nil, nil)
}
