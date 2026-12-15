package gerrit

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// AccountInput is the writable subset of an account.
type AccountInput struct {
	Name         string `json:"name,omitempty"`
	Email        string `json:"email,omitempty"`
	Username     string `json:"username,omitempty"`
	HTTPPassword string `json:"http_password,omitempty"`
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

// GroupInput is the writable subset of a group.
type GroupInput struct {
	Description  string `json:"description,omitempty"`
	OwnerID      string `json:"owner_id,omitempty"`
	VisibleToAll bool   `json:"visible_to_all,omitempty"`
}

func apiID(s string) string { return url.PathEscape(s) }
func (c *Client) QueryAccounts(ctx context.Context, q string, limit, start int, details bool) ([]AccountInfo, error) {
	p := "/a/accounts/?q=" + url.QueryEscape(q)
	v := []string{}
	if limit > 0 {
		v = append(v, "n="+strconv.Itoa(limit))
	}
	if start > 0 {
		v = append(v, "S="+strconv.Itoa(start))
	}
	if details {
		v = append(v, "o=DETAILS")
	}
	if len(v) > 0 {
		p += "&" + strings.Join(v, "&")
	}
	var a []AccountInfo
	e := c.doJSON(ctx, http.MethodGet, p, nil, &a)
	if a == nil {
		a = []AccountInfo{}
	}
	return a, e
}
func (c *Client) GetAccount(ctx context.Context, id string) (*AccountInfo, error) {
	var x AccountInfo
	e := c.doJSON(ctx, "GET", "/a/accounts/"+apiID(id), nil, &x)
	return &x, e
}
func (c *Client) GetAccountDetail(ctx context.Context, id string) (map[string]any, error) {
	var x map[string]any
	e := c.doJSON(ctx, "GET", "/a/accounts/"+apiID(id)+"/detail", nil, &x)
	return x, e
}
func (c *Client) CreateAccount(ctx context.Context, id string, in AccountInput) (*AccountInfo, error) {
	var x AccountInfo
	e := c.doJSON(ctx, "PUT", "/a/accounts/"+apiID(id), in, &x)
	return &x, e
}
func (c *Client) accountText(ctx context.Context, id, field string) (string, error) {
	var x string
	e := c.doJSON(ctx, "GET", "/a/accounts/"+apiID(id)+"/"+field, nil, &x)
	return x, e
}
func (c *Client) setAccountText(ctx context.Context, id, field, val string) error {
	return c.doJSON(ctx, "PUT", "/a/accounts/"+apiID(id)+"/"+field, val, nil)
}
func (c *Client) GetAccountName(x context.Context, id string) (string, error) {
	return c.accountText(x, id, "name")
}
func (c *Client) SetAccountName(x context.Context, id, n string) error {
	return c.setAccountText(x, id, "name", n)
}
func (c *Client) GetAccountStatus(x context.Context, id string) (string, error) {
	return c.accountText(x, id, "status")
}
func (c *Client) SetAccountStatus(x context.Context, id, n string) error {
	return c.setAccountText(x, id, "status", n)
}
func (c *Client) ListAccountEmails(x context.Context, id string) ([]map[string]any, error) {
	var a []map[string]any
	e := c.doJSON(x, "GET", "/a/accounts/"+apiID(id)+"/emails/", nil, &a)
	if a == nil {
		a = []map[string]any{}
	}
	return a, e
}
func (c *Client) AddAccountEmail(x context.Context, id, email string, noConfirm bool) error {
	p := "/a/accounts/" + apiID(id) + "/emails"
	if noConfirm {
		p += "?no_confirmation"
	}
	return c.doJSON(x, "PUT", p, email, nil)
}
func (c *Client) DeleteAccountEmail(x context.Context, id, email string) error {
	return c.doJSON(x, "DELETE", "/a/accounts/"+apiID(id)+"/emails/"+apiID(email), nil, nil)
}
func (c *Client) SetPreferredEmail(x context.Context, id, email string) error {
	return c.doJSON(x, "PUT", "/a/accounts/"+apiID(id)+"/emails/"+apiID(email)+"/preferred", nil, nil)
}
func (c *Client) ListSSHKeys(x context.Context, id string) ([]map[string]any, error) {
	var a []map[string]any
	e := c.doJSON(x, "GET", "/a/accounts/"+apiID(id)+"/sshkeys", nil, &a)
	if a == nil {
		a = []map[string]any{}
	}
	return a, e
}
func (c *Client) GetSSHKey(x context.Context, id string, n int) (string, error) {
	var s string
	e := c.doJSON(x, "GET", fmt.Sprintf("/a/accounts/%s/sshkeys/%d", apiID(id), n), nil, &s)
	return s, e
}
func (c *Client) AddSSHKey(x context.Context, id, key string) (map[string]any, error) {
	b, e := c.doRawWithContentType(x, "POST", "/a/accounts/"+apiID(id)+"/sshkeys", "text/plain", []byte(key), true, c.maxJSON)
	if e != nil {
		return nil, e
	}
	var o map[string]any
	e = decodeAPI(b, &o)
	return o, e
}
func (c *Client) DeleteSSHKey(x context.Context, id string, n int) error {
	return c.doJSON(x, "DELETE", fmt.Sprintf("/a/accounts/%s/sshkeys/%d", apiID(id), n), nil, nil)
}
func (c *Client) ListGPGKeys(x context.Context, id string) ([]map[string]any, error) {
	var a []map[string]any
	e := c.doJSON(x, "GET", "/a/accounts/"+apiID(id)+"/gpgkeys", nil, &a)
	if a == nil {
		a = []map[string]any{}
	}
	return a, e
}
func (c *Client) GetAccountPreferences(x context.Context, id string) (map[string]any, error) {
	return c.getMap(x, "/a/accounts/"+apiID(id)+"/preferences")
}
func (c *Client) SetAccountPreferences(x context.Context, id string, p map[string]any) error {
	return c.doJSON(x, "PUT", "/a/accounts/"+apiID(id)+"/preferences", p, nil)
}
func (c *Client) GetDiffPreferences(x context.Context, id string) (map[string]any, error) {
	return c.getMap(x, "/a/accounts/"+apiID(id)+"/preferences.diff")
}
func (c *Client) SetDiffPreferences(x context.Context, id string, p map[string]any) error {
	return c.doJSON(x, "PUT", "/a/accounts/"+apiID(id)+"/preferences.diff", p, nil)
}
func (c *Client) GetEditPreferences(x context.Context, id string) (map[string]any, error) {
	return c.getMap(x, "/a/accounts/"+apiID(id)+"/preferences.edit")
}
func (c *Client) SetEditPreferences(x context.Context, id string, p map[string]any) error {
	return c.doJSON(x, "PUT", "/a/accounts/"+apiID(id)+"/preferences.edit", p, nil)
}
func (c *Client) getMap(x context.Context, p string) (map[string]any, error) {
	var a map[string]any
	e := c.doJSON(x, "GET", p, nil, &a)
	return a, e
}
func (c *Client) GetWatchedProjects(x context.Context, id string) ([]ProjectWatchInfo, error) {
	var a []ProjectWatchInfo
	e := c.doJSON(x, "GET", "/a/accounts/"+apiID(id)+"/watched.projects", nil, &a)
	if a == nil {
		a = []ProjectWatchInfo{}
	}
	return a, e
}
func (c *Client) SetWatchedProjects(x context.Context, id string, a []ProjectWatchInfo) error {
	return c.doJSON(x, "POST", "/a/accounts/"+apiID(id)+"/watched.projects", a, nil)
}
func (c *Client) DeleteWatchedProjects(x context.Context, id string, a []ProjectWatchInfo) error {
	return c.doJSON(x, "POST", "/a/accounts/"+apiID(id)+"/watched.projects.delete", a, nil)
}
func (c *Client) ListStarredChanges(x context.Context, id string) ([]ChangeInfo, error) {
	var a []ChangeInfo
	e := c.doJSON(x, "GET", "/a/accounts/"+apiID(id)+"/starred.changes", nil, &a)
	if a == nil {
		a = []ChangeInfo{}
	}
	return a, e
}
func (c *Client) StarChange(x context.Context, id, ch string) error {
	return c.doJSON(x, "PUT", "/a/accounts/"+apiID(id)+"/starred.changes/"+apiID(ch), nil, nil)
}
func (c *Client) UnstarChange(x context.Context, id, ch string) error {
	return c.doJSON(x, "DELETE", "/a/accounts/"+apiID(id)+"/starred.changes/"+apiID(ch), nil, nil)
}
func (c *Client) GetAccountCapabilities(x context.Context, id string) (map[string]any, error) {
	return c.getMap(x, "/a/accounts/"+apiID(id)+"/capabilities")
}
func (c *Client) GetAccountGroups(x context.Context, id string) ([]GroupInfo, error) {
	var a []GroupInfo
	e := c.doJSON(x, "GET", "/a/accounts/"+apiID(id)+"/groups", nil, &a)
	if a == nil {
		a = []GroupInfo{}
	}
	return a, e
}
func (c *Client) GetAccountActive(x context.Context, id string) (bool, error) {
	var a bool
	e := c.doJSON(x, "GET", "/a/accounts/"+apiID(id)+"/active", nil, &a)
	return a, e
}
func (c *Client) SetAccountActive(x context.Context, id string) error {
	return c.doJSON(x, "PUT", "/a/accounts/"+apiID(id)+"/active", nil, nil)
}
func (c *Client) DeleteAccountActive(x context.Context, id string) error {
	return c.doJSON(x, "DELETE", "/a/accounts/"+apiID(id)+"/active", nil, nil)
}
func (c *Client) GetExternalIDs(x context.Context, id string) ([]map[string]any, error) {
	var a []map[string]any
	e := c.doJSON(x, "GET", "/a/accounts/"+apiID(id)+"/external.ids", nil, &a)
	if a == nil {
		a = []map[string]any{}
	}
	return a, e
}
func (c *Client) GenerateHTTPPassword(x context.Context, id string) (map[string]any, error) {
	var a map[string]any
	e := c.doJSON(x, "PUT", "/a/accounts/"+apiID(id)+"/ ಆತ_http_password", nil, &a)
	return a, e
}
func (c *Client) DeleteHTTPPassword(x context.Context, id string) error {
	return c.doJSON(x, "DELETE", "/a/accounts/"+apiID(id)+"/http_password", nil, nil)
}
func (c *Client) IndexAccount(x context.Context, id string) error {
	return c.doJSON(x, "POST", "/a/accounts/"+apiID(id)+"/index", nil, nil)
}
func (c *Client) CreateGroup(x context.Context, name string, in GroupInput) (*GroupInfo, error) {
	var a GroupInfo
	e := c.doJSON(x, "PUT", "/a/groups/"+apiID(name), in, &a)
	return &a, e
}
func (c *Client) RenameGroup(x context.Context, id, n string) error {
	return c.doJSON(x, "PUT", "/a/groups/"+apiID(id)+"/name", n, nil)
}
func (c *Client) GetGroupDescription(x context.Context, id string) (string, error) {
	return c.groupText(x, id, "description")
}
func (c *Client) SetGroupDescription(x context.Context, id, s string) error {
	return c.setGroupText(x, id, "description", s)
}
func (c *Client) GetGroupOwner(x context.Context, id string) (string, error) {
	return c.groupText(x, id, "owner")
}
func (c *Client) SetGroupOwner(x context.Context, id, s string) error {
	return c.setGroupText(x, id, "owner", s)
}
func (c *Client) groupText(x context.Context, id, f string) (string, error) {
	var a string
	e := c.doJSON(x, "GET", "/a/groups/"+apiID(id)+"/"+f, nil, &a)
	return a, e
}
func (c *Client) setGroupText(x context.Context, id, f, s string) error {
	return c.doJSON(x, "PUT", "/a/groups/"+apiID(id)+"/"+f, s, nil)
}
func (c *Client) GetGroupOptions(x context.Context, id string) (GroupOptions, error) {
	var a GroupOptions
	e := c.doJSON(x, "GET", "/a/groups/"+apiID(id)+"/options", nil, &a)
	return a, e
}
func (c *Client) SetGroupOptions(x context.Context, id string, v bool) error {
	return c.doJSON(x, "PUT", "/a/groups/"+apiID(id)+"/options", GroupOptions{VisibleToAll: &v}, nil)
}
func (c *Client) AddGroupMembers(x context.Context, id string, a []string) error {
	return c.doJSON(x, "POST", "/a/groups/"+apiID(id)+"/members", a, nil)
}
func (c *Client) RemoveGroupMembers(x context.Context, id string, a []string) error {
	return c.doJSON(x, "POST", "/a/groups/"+apiID(id)+"/members.delete", a, nil)
}
func (c *Client) ListIncludedGroups(x context.Context, id string) ([]GroupInfo, error) {
	var a []GroupInfo
	e := c.doJSON(x, "GET", "/a/groups/"+apiID(id)+"/groups/", nil, &a)
	if a == nil {
		a = []GroupInfo{}
	}
	return a, e
}
func (c *Client) AddIncludedGroups(x context.Context, id string, a []string) error {
	return c.doJSON(x, "POST", "/a/groups/"+apiID(id)+"/groups", a, nil)
}
func (c *Client) RemoveIncludedGroups(x context.Context, id string, a []string) error {
	return c.doJSON(x, "POST", "/a/groups/"+apiID(id)+"/groups.delete", a, nil)
}
func (c *Client) GetGroupAuditLog(x context.Context, id string) ([]map[string]any, error) {
	var a []map[string]any
	e := c.doJSON(x, "GET", "/a/groups/"+apiID(id)+"/log.audit", nil, &a)
	if a == nil {
		a = []map[string]any{}
	}
	return a, e
}
func (c *Client) IndexGroup(x context.Context, id string) error {
	return c.doJSON(x, "POST", "/a/groups/"+apiID(id)+"/index", nil, nil)
}
func decodeAPI(b []byte, o any) error { return json.Unmarshal(StripXSSI(b), o) }
