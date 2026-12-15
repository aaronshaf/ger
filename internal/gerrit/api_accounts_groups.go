package gerrit

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"

	"github.com/aaronshaf/ger/internal/apperr"
)

// AccountInput is the body for PUT /a/accounts/{username}.
type AccountInput struct {
	Name         string   `json:"name,omitempty"`
	Email        string   `json:"email,omitempty"`
	HTTPPassword string   `json:"http_password,omitempty"`
	Groups       []string `json:"groups,omitempty"`
}

// AccountEmailInfo is one email address on an account.
type AccountEmailInfo struct {
	Email               string `json:"email"`
	Preferred           bool   `json:"preferred,omitempty"`
	PendingConfirmation bool   `json:"pending_confirmation,omitempty"`
}

// SSHKeyInfo is one SSH public key on an account.
type SSHKeyInfo struct {
	Seq          int    `json:"seq"`
	SSHPublicKey string `json:"ssh_public_key"`
	EncodedKey   string `json:"encoded_key"`
	Algorithm    string `json:"algorithm"`
	Comment      string `json:"comment,omitempty"`
	Valid        bool   `json:"valid"`
	Stored       string `json:"stored,omitempty"`
}

// ProjectWatchInfo describes a watched project and its notification filters.
type ProjectWatchInfo struct {
	Project                string `json:"project,omitempty"`
	NotifyNewChanges       bool   `json:"notify_new_changes,omitempty"`
	NotifyNewPatchSets     bool   `json:"notify_new_patch_sets,omitempty"`
	NotifyAllComments      bool   `json:"notify_all_comments,omitempty"`
	NotifySubmittedChanges bool   `json:"notify_submitted_changes,omitempty"`
	NotifyAbandonedChanges bool   `json:"notify_abandoned_changes,omitempty"`
}

// GroupInput is the body for PUT /a/groups/{name}.
type GroupInput struct {
	Description  string `json:"description,omitempty"`
	OwnerID      string `json:"owner_id,omitempty"`
	VisibleToAll bool   `json:"visible_to_all,omitempty"`
}

func accountPath(id, suffix string) string { return "/a/accounts/" + url.PathEscape(id) + suffix }
func groupPath(id, suffix string) string   { return "/a/groups/" + url.PathEscape(id) + suffix }

func callJSON[T any](ctx context.Context, c *Client, method, path string, payload any) (T, error) {
	var out T
	err := c.doJSON(ctx, method, path, payload, &out)
	return out, err
}

func listJSON[T any](ctx context.Context, c *Client, method, path string, payload any) ([]T, error) {
	out, err := callJSON[[]T](ctx, c, method, path, payload)
	if out == nil {
		out = []T{}
	}
	return out, err
}

// QueryAccounts searches accounts. Zero limit and start are omitted.
func (c *Client) QueryAccounts(ctx context.Context, q string, limit, start int, details bool) ([]AccountInfo, error) {
	v := url.Values{"q": {q}}
	if limit > 0 {
		v.Set("n", strconv.Itoa(limit))
	}
	if start > 0 {
		v.Set("S", strconv.Itoa(start))
	}
	if details {
		v.Set("o", "DETAILS")
	}
	return listJSON[AccountInfo](ctx, c, http.MethodGet, withQuery("/a/accounts/", v), nil)
}

// GetAccount returns one account.
func (c *Client) GetAccount(ctx context.Context, id string) (*AccountInfo, error) {
	return callJSONPtr[AccountInfo](ctx, c, http.MethodGet, accountPath(id, ""), nil)
}

// GetAccountDetail returns the detailed account view.
func (c *Client) GetAccountDetail(ctx context.Context, id string) (map[string]any, error) {
	return callJSON[map[string]any](ctx, c, http.MethodGet, accountPath(id, "/detail"), nil)
}

// CreateAccount creates an account under username.
func (c *Client) CreateAccount(ctx context.Context, username string, in AccountInput) (*AccountInfo, error) {
	return callJSONPtr[AccountInfo](ctx, c, http.MethodPut, accountPath(username, ""), in)
}

// GetAccountName returns the full name of an account.
func (c *Client) GetAccountName(ctx context.Context, id string) (string, error) {
	return callJSON[string](ctx, c, http.MethodGet, accountPath(id, "/name"), nil)
}

// SetAccountName sets the full name and returns the stored value.
func (c *Client) SetAccountName(ctx context.Context, id, name string) (string, error) {
	return callJSON[string](ctx, c, http.MethodPut, accountPath(id, "/name"), map[string]string{"name": name})
}

// GetAccountStatus returns the status text of an account.
func (c *Client) GetAccountStatus(ctx context.Context, id string) (string, error) {
	return callJSON[string](ctx, c, http.MethodGet, accountPath(id, "/status"), nil)
}

// SetAccountStatus sets the status text and returns the stored value.
func (c *Client) SetAccountStatus(ctx context.Context, id, status string) (string, error) {
	return callJSON[string](ctx, c, http.MethodPut, accountPath(id, "/status"), map[string]string{"status": status})
}

// ListAccountEmails lists the email addresses on an account.
func (c *Client) ListAccountEmails(ctx context.Context, id string) ([]AccountEmailInfo, error) {
	return listJSON[AccountEmailInfo](ctx, c, http.MethodGet, accountPath(id, "/emails/"), nil)
}

// AddAccountEmail adds an email address. noConfirm skips the confirmation mail.
func (c *Client) AddAccountEmail(ctx context.Context, id, email string, noConfirm bool) error {
	body := map[string]any{"email": email, "no_confirmation": noConfirm}
	return c.doJSON(ctx, http.MethodPut, accountPath(id, "/emails/"+url.PathEscape(email)), body, nil)
}

// DeleteAccountEmail removes an email address.
func (c *Client) DeleteAccountEmail(ctx context.Context, id, email string) error {
	return c.doJSON(ctx, http.MethodDelete, accountPath(id, "/emails/"+url.PathEscape(email)), nil, nil)
}

// SetPreferredEmail marks an email address as the preferred one.
func (c *Client) SetPreferredEmail(ctx context.Context, id, email string) error {
	return c.doJSON(ctx, http.MethodPut, accountPath(id, "/emails/"+url.PathEscape(email)+"/preferred"), nil, nil)
}

// ListSSHKeys lists the SSH keys on an account.
func (c *Client) ListSSHKeys(ctx context.Context, id string) ([]SSHKeyInfo, error) {
	return listJSON[SSHKeyInfo](ctx, c, http.MethodGet, accountPath(id, "/sshkeys"), nil)
}

// GetSSHKey returns one SSH key by sequence number.
func (c *Client) GetSSHKey(ctx context.Context, id string, seq int) (*SSHKeyInfo, error) {
	return callJSONPtr[SSHKeyInfo](ctx, c, http.MethodGet, accountPath(id, fmt.Sprintf("/sshkeys/%d", seq)), nil)
}

// AddSSHKey uploads a public key as plain text and returns the stored key.
func (c *Client) AddSSHKey(ctx context.Context, id, key string) (*SSHKeyInfo, error) {
	raw, err := c.doRawWithContentType(ctx, http.MethodPost, accountPath(id, "/sshkeys"), "text/plain", []byte(key), true, c.maxJSON)
	if err != nil {
		return nil, err
	}
	var out SSHKeyInfo
	if err := decodeBody(raw, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteSSHKey removes an SSH key by sequence number.
func (c *Client) DeleteSSHKey(ctx context.Context, id string, seq int) error {
	return c.doJSON(ctx, http.MethodDelete, accountPath(id, fmt.Sprintf("/sshkeys/%d", seq)), nil, nil)
}

// ListGPGKeys returns the GPG keys on an account, keyed by key ID.
func (c *Client) ListGPGKeys(ctx context.Context, id string) (map[string]map[string]any, error) {
	out, err := callJSON[map[string]map[string]any](ctx, c, http.MethodGet, accountPath(id, "/gpgkeys"), nil)
	if out == nil {
		out = map[string]map[string]any{}
	}
	return out, err
}

// GetAccountPreferences returns the general preferences.
func (c *Client) GetAccountPreferences(ctx context.Context, id string) (map[string]any, error) {
	return callJSON[map[string]any](ctx, c, http.MethodGet, accountPath(id, "/preferences"), nil)
}

// SetAccountPreferences replaces the general preferences and returns the stored value.
func (c *Client) SetAccountPreferences(ctx context.Context, id string, prefs map[string]any) (map[string]any, error) {
	return callJSON[map[string]any](ctx, c, http.MethodPut, accountPath(id, "/preferences"), prefs)
}

// GetDiffPreferences returns the diff preferences.
func (c *Client) GetDiffPreferences(ctx context.Context, id string) (map[string]any, error) {
	return callJSON[map[string]any](ctx, c, http.MethodGet, accountPath(id, "/preferences.diff"), nil)
}

// SetDiffPreferences replaces the diff preferences and returns the stored value.
func (c *Client) SetDiffPreferences(ctx context.Context, id string, prefs map[string]any) (map[string]any, error) {
	return callJSON[map[string]any](ctx, c, http.MethodPut, accountPath(id, "/preferences.diff"), prefs)
}

// GetEditPreferences returns the edit preferences.
func (c *Client) GetEditPreferences(ctx context.Context, id string) (map[string]any, error) {
	return callJSON[map[string]any](ctx, c, http.MethodGet, accountPath(id, "/preferences.edit"), nil)
}

// SetEditPreferences replaces the edit preferences and returns the stored value.
func (c *Client) SetEditPreferences(ctx context.Context, id string, prefs map[string]any) (map[string]any, error) {
	return callJSON[map[string]any](ctx, c, http.MethodPut, accountPath(id, "/preferences.edit"), prefs)
}

// GetWatchedProjects lists the projects an account watches.
func (c *Client) GetWatchedProjects(ctx context.Context, id string) ([]ProjectWatchInfo, error) {
	return listJSON[ProjectWatchInfo](ctx, c, http.MethodGet, accountPath(id, "/watched.projects"), nil)
}

// SetWatchedProjects adds or updates watched projects and returns the stored list.
func (c *Client) SetWatchedProjects(ctx context.Context, id string, items []ProjectWatchInfo) ([]ProjectWatchInfo, error) {
	return listJSON[ProjectWatchInfo](ctx, c, http.MethodPost, accountPath(id, "/watched.projects"), items)
}

// DeleteWatchedProjects stops watching the given projects.
func (c *Client) DeleteWatchedProjects(ctx context.Context, id string, items []ProjectWatchInfo) error {
	return c.doJSON(ctx, http.MethodPost, accountPath(id, "/watched.projects:delete"), items, nil)
}

// ListStarredChanges lists the changes an account starred.
func (c *Client) ListStarredChanges(ctx context.Context, id string) ([]ChangeInfo, error) {
	return listJSON[ChangeInfo](ctx, c, http.MethodGet, accountPath(id, "/starred.changes"), nil)
}

// StarChange stars a change for an account.
func (c *Client) StarChange(ctx context.Context, id, changeID string) error {
	return c.doJSON(ctx, http.MethodPut, accountPath(id, "/starred.changes/"+url.PathEscape(changeID)), nil, nil)
}

// UnstarChange removes a star from a change for an account.
func (c *Client) UnstarChange(ctx context.Context, id, changeID string) error {
	return c.doJSON(ctx, http.MethodDelete, accountPath(id, "/starred.changes/"+url.PathEscape(changeID)), nil, nil)
}

// GetAccountCapabilities returns the capabilities the account holds.
func (c *Client) GetAccountCapabilities(ctx context.Context, id string) (map[string]any, error) {
	return callJSON[map[string]any](ctx, c, http.MethodGet, accountPath(id, "/capabilities"), nil)
}

// GetAccountGroups lists the groups an account belongs to.
func (c *Client) GetAccountGroups(ctx context.Context, id string) ([]GroupInfo, error) {
	return listJSON[GroupInfo](ctx, c, http.MethodGet, accountPath(id, "/groups"), nil)
}

// GetAccountActive reports whether an account is active. Gerrit answers 200 when
// active and 204 with no body when inactive.
func (c *Client) GetAccountActive(ctx context.Context, id string) (bool, error) {
	raw, err := c.doRaw(ctx, http.MethodGet, accountPath(id, "/active"), nil, true, c.maxJSON)
	if err != nil {
		return false, err
	}
	return len(bytes.TrimSpace(StripXSSI(raw))) > 0, nil
}

// SetAccountActive activates an account.
func (c *Client) SetAccountActive(ctx context.Context, id string) error {
	return c.doJSON(ctx, http.MethodPut, accountPath(id, "/active"), nil, nil)
}

// DeleteAccountActive deactivates an account.
func (c *Client) DeleteAccountActive(ctx context.Context, id string) error {
	return c.doJSON(ctx, http.MethodDelete, accountPath(id, "/active"), nil, nil)
}

// GetExternalIDs lists the external identities linked to an account.
func (c *Client) GetExternalIDs(ctx context.Context, id string) ([]map[string]any, error) {
	return listJSON[map[string]any](ctx, c, http.MethodGet, accountPath(id, "/external.ids"), nil)
}

// GenerateHTTPPassword generates a new HTTP password and returns it.
func (c *Client) GenerateHTTPPassword(ctx context.Context, id string) (string, error) {
	return callJSON[string](ctx, c, http.MethodPut, accountPath(id, "/password.http"), map[string]bool{"generate": true})
}

// DeleteHTTPPassword removes the HTTP password.
func (c *Client) DeleteHTTPPassword(ctx context.Context, id string) error {
	return c.doJSON(ctx, http.MethodDelete, accountPath(id, "/password.http"), nil, nil)
}

// IndexAccount reindexes an account.
func (c *Client) IndexAccount(ctx context.Context, id string) error {
	return c.doJSON(ctx, http.MethodPost, accountPath(id, "/index"), nil, nil)
}

// CreateGroup creates a group.
func (c *Client) CreateGroup(ctx context.Context, name string, in GroupInput) (*GroupInfo, error) {
	return callJSONPtr[GroupInfo](ctx, c, http.MethodPut, groupPath(name, ""), in)
}

// RenameGroup renames a group and returns the new name.
func (c *Client) RenameGroup(ctx context.Context, id, newName string) (string, error) {
	return callJSON[string](ctx, c, http.MethodPut, groupPath(id, "/name"), map[string]string{"name": newName})
}

// GetGroupDescription returns the group description.
func (c *Client) GetGroupDescription(ctx context.Context, id string) (string, error) {
	return callJSON[string](ctx, c, http.MethodGet, groupPath(id, "/description"), nil)
}

// SetGroupDescription sets the description and returns the stored value. An empty
// description deletes it.
func (c *Client) SetGroupDescription(ctx context.Context, id, desc string) (string, error) {
	if desc == "" {
		return "", c.doJSON(ctx, http.MethodDelete, groupPath(id, "/description"), nil, nil)
	}
	return callJSON[string](ctx, c, http.MethodPut, groupPath(id, "/description"), map[string]string{"description": desc})
}

// GetGroupOwner returns the group that owns a group.
func (c *Client) GetGroupOwner(ctx context.Context, id string) (*GroupInfo, error) {
	return callJSONPtr[GroupInfo](ctx, c, http.MethodGet, groupPath(id, "/owner"), nil)
}

// SetGroupOwner sets the owning group and returns it.
func (c *Client) SetGroupOwner(ctx context.Context, id, owner string) (*GroupInfo, error) {
	return callJSONPtr[GroupInfo](ctx, c, http.MethodPut, groupPath(id, "/owner"), map[string]string{"owner": owner})
}

// GetGroupOptions returns the group options.
func (c *Client) GetGroupOptions(ctx context.Context, id string) (GroupOptions, error) {
	return callJSON[GroupOptions](ctx, c, http.MethodGet, groupPath(id, "/options"), nil)
}

// SetGroupOptions sets whether the group is visible to all registered users.
func (c *Client) SetGroupOptions(ctx context.Context, id string, visibleToAll bool) (GroupOptions, error) {
	return callJSON[GroupOptions](ctx, c, http.MethodPut, groupPath(id, "/options"), map[string]bool{"visible_to_all": visibleToAll})
}

// AddGroupMembers adds accounts to a group and returns the added accounts.
func (c *Client) AddGroupMembers(ctx context.Context, id string, members []string) ([]AccountInfo, error) {
	return listJSON[AccountInfo](ctx, c, http.MethodPost, groupPath(id, "/members"), map[string][]string{"members": members})
}

// RemoveGroupMembers removes accounts from a group.
func (c *Client) RemoveGroupMembers(ctx context.Context, id string, members []string) error {
	return c.doJSON(ctx, http.MethodPost, groupPath(id, "/members.delete"), map[string][]string{"members": members}, nil)
}

// ListIncludedGroups lists the subgroups of a group.
func (c *Client) ListIncludedGroups(ctx context.Context, id string) ([]GroupInfo, error) {
	return listJSON[GroupInfo](ctx, c, http.MethodGet, groupPath(id, "/groups/"), nil)
}

// AddIncludedGroups adds subgroups and returns the added groups.
func (c *Client) AddIncludedGroups(ctx context.Context, id string, groups []string) ([]GroupInfo, error) {
	return listJSON[GroupInfo](ctx, c, http.MethodPost, groupPath(id, "/groups"), map[string][]string{"groups": groups})
}

// RemoveIncludedGroups removes subgroups from a group.
func (c *Client) RemoveIncludedGroups(ctx context.Context, id string, groups []string) error {
	return c.doJSON(ctx, http.MethodPost, groupPath(id, "/groups.delete"), map[string][]string{"groups": groups}, nil)
}

// GetGroupAuditLog returns the audit log entries for a group.
func (c *Client) GetGroupAuditLog(ctx context.Context, id string) ([]map[string]any, error) {
	return listJSON[map[string]any](ctx, c, http.MethodGet, groupPath(id, "/log.audit"), nil)
}

// IndexGroup reindexes a group.
func (c *Client) IndexGroup(ctx context.Context, id string) error {
	return c.doJSON(ctx, http.MethodPost, groupPath(id, "/index"), nil, nil)
}

func callJSONPtr[T any](ctx context.Context, c *Client, method, path string, in any) (*T, error) {
	var out T
	if err := c.doJSON(ctx, method, path, in, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func decodeBody(raw []byte, out any) error {
	clean := bytes.TrimSpace(StripXSSI(raw))
	if len(clean) == 0 {
		return nil
	}
	if err := json.Unmarshal(clean, out); err != nil {
		return apperr.Wrap(apperr.KindNetwork, err, "Failed to parse Gerrit response: %v", err)
	}
	return nil
}
