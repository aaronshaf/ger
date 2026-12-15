package gerrit

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	neturl "net/url"
	"sort"
	"strconv"

	"github.com/aaronshaf/ger/internal/apperr"
)

// ProjectAccessInfo is the access summary Gerrit returns per project from GET /access/.
type ProjectAccessInfo struct {
	Revision      string                       `json:"revision,omitempty"`
	InheritsFrom  *ProjectInfo                 `json:"inherits_from,omitempty"`
	IsOwner       bool                         `json:"is_owner,omitempty"`
	CanUpload     bool                         `json:"can_upload,omitempty"`
	CanAdd        bool                         `json:"can_add,omitempty"`
	ConfigVisible bool                         `json:"config_visible,omitempty"`
	Local         map[string]AccessSectionInfo `json:"local,omitempty"`
	Groups        map[string]GroupInfo         `json:"groups,omitempty"`
}

// AccessSectionInfo holds the permissions set on one ref pattern.
type AccessSectionInfo struct {
	Permissions map[string]PermissionInfo `json:"permissions,omitempty"`
}

// PermissionInfo holds the rules for one permission name, keyed by group ID.
type PermissionInfo struct {
	Label     string                        `json:"label,omitempty"`
	Exclusive bool                          `json:"exclusive,omitempty"`
	Rules     map[string]PermissionRuleInfo `json:"rules,omitempty"`
}

// PermissionRuleInfo is one allow, deny, or block rule.
type PermissionRuleInfo struct {
	Action string `json:"action"`
	Force  bool   `json:"force,omitempty"`
	Min    int    `json:"min,omitempty"`
	Max    int    `json:"max,omitempty"`
}

// TaskInfo describes a background task on the server.
type TaskInfo struct {
	ID          string `json:"id"`
	StartTime   string `json:"start_time,omitempty"`
	Delay       int64  `json:"delay,omitempty"`
	RemoteName  string `json:"remote_name,omitempty"`
	Command     string `json:"command,omitempty"`
	ProjectName string `json:"project_name,omitempty"`
}

// CacheInfo describes one server cache.
type CacheInfo struct {
	Name    string         `json:"name"`
	Type    string         `json:"type,omitempty"`
	Entries map[string]any `json:"entries,omitempty"`
}

// ConsistencyCheckInput selects which consistency checks POST /config/server/check.consistency runs.
type ConsistencyCheckInput struct {
	CheckAccounts           bool
	CheckAccountExternalIDs bool
	CheckChanges            bool
	Fix                     bool
}

// ConsistencyProblemInfo is one problem found by a consistency check.
type ConsistencyProblemInfo struct {
	Status  string `json:"status"`
	Message string `json:"message"`
}

// ConsistencyCheckInfo is the response from a consistency check.
type ConsistencyCheckInfo struct {
	Problems []ConsistencyProblemInfo `json:"problems"`
	Raw      map[string]any           `json:"raw,omitempty"`
}

// TopMenuEntryInfo is one top menu section shown in the Gerrit UI.
type TopMenuEntryInfo struct {
	Name  string            `json:"name"`
	Items []TopMenuItemInfo `json:"items,omitempty"`
}

// TopMenuItemInfo is one link inside a top menu section.
type TopMenuItemInfo struct {
	ID     string `json:"id,omitempty"`
	Name   string `json:"name"`
	URL    string `json:"url"`
	Target string `json:"target,omitempty"`
}

// PluginInfo describes an installed plugin.
type PluginInfo struct {
	ID         string `json:"id"`
	Name       string `json:"name,omitempty"`
	Version    string `json:"version,omitempty"`
	APIVersion string `json:"api_version,omitempty"`
	Status     string `json:"status,omitempty"`
	Filename   string `json:"filename,omitempty"`
	IndexURL   string `json:"index_url,omitempty"`
}

type cacheOperationInput struct {
	Operation string `json:"operation"`
}

type indexChangesInput struct {
	Changes []string `json:"changes"`
}

// withQuery appends q to path when q has any values.
func withQuery(path string, q neturl.Values) string {
	if enc := q.Encode(); enc != "" {
		return path + "?" + enc
	}
	return path
}

// ListAccessRights returns access rights for each project via GET /a/access/?project=...
func (c *Client) ListAccessRights(ctx context.Context, projects []string) (map[string]ProjectAccessInfo, error) {
	q := neturl.Values{}
	for _, p := range projects {
		q.Add("project", p)
	}
	var out map[string]ProjectAccessInfo
	if err := c.doJSON(ctx, http.MethodGet, withQuery("/a/access/", q), nil, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = map[string]ProjectAccessInfo{}
	}
	return out, nil
}

// GetServerInfo returns GET /a/config/server/info as a generic JSON object.
func (c *Client) GetServerInfo(ctx context.Context) (map[string]any, error) {
	var info map[string]any
	if err := c.doJSON(ctx, http.MethodGet, "/a/config/server/info", nil, &info); err != nil {
		return nil, err
	}
	if info == nil {
		info = map[string]any{}
	}
	return info, nil
}

// GetServerSummary returns the server SummaryInfo JSON object. jvm and gc add JVM and GC detail.
func (c *Client) GetServerSummary(ctx context.Context, jvm, gc bool) (map[string]any, error) {
	q := neturl.Values{}
	if jvm {
		q.Set("jvm", "true")
	}
	if gc {
		q.Set("gc", "true")
	}
	var summary map[string]any
	if err := c.doJSON(ctx, http.MethodGet, withQuery("/a/config/server/summary", q), nil, &summary); err != nil {
		return nil, err
	}
	if summary == nil {
		summary = map[string]any{}
	}
	return summary, nil
}

// ListCaches returns all server caches sorted by name.
func (c *Client) ListCaches(ctx context.Context) ([]CacheInfo, error) {
	var rec map[string]CacheInfo
	if err := c.doJSON(ctx, http.MethodGet, "/a/config/server/caches/", nil, &rec); err != nil {
		return nil, err
	}
	caches := make([]CacheInfo, 0, len(rec))
	for name, ci := range rec {
		if ci.Name == "" {
			ci.Name = name
		}
		caches = append(caches, ci)
	}
	sort.Slice(caches, func(i, j int) bool { return caches[i].Name < caches[j].Name })
	return caches, nil
}

// GetCache returns one server cache by name.
func (c *Client) GetCache(ctx context.Context, name string) (*CacheInfo, error) {
	var ci CacheInfo
	if err := c.doJSON(ctx, http.MethodGet, "/a/config/server/caches/"+neturl.PathEscape(name), nil, &ci); err != nil {
		return nil, err
	}
	return &ci, nil
}

// FlushCache flushes one server cache by name.
func (c *Client) FlushCache(ctx context.Context, name string) error {
	path := fmt.Sprintf("/a/config/server/caches/%s/flush", neturl.PathEscape(name))
	return c.doJSON(ctx, http.MethodPost, path, nil, nil)
}

// FlushAllCaches flushes every server cache.
func (c *Client) FlushAllCaches(ctx context.Context) error {
	return c.doJSON(ctx, http.MethodPost, "/a/config/server/caches/", cacheOperationInput{Operation: "FLUSH_ALL"}, nil)
}

// ListTasks returns the background tasks currently running on the server.
func (c *Client) ListTasks(ctx context.Context) ([]TaskInfo, error) {
	var tasks []TaskInfo
	if err := c.doJSON(ctx, http.MethodGet, "/a/config/server/tasks/", nil, &tasks); err != nil {
		return nil, err
	}
	if tasks == nil {
		tasks = []TaskInfo{}
	}
	return tasks, nil
}

// GetTask returns one background task by ID.
func (c *Client) GetTask(ctx context.Context, id string) (*TaskInfo, error) {
	var t TaskInfo
	if err := c.doJSON(ctx, http.MethodGet, "/a/config/server/tasks/"+neturl.PathEscape(id), nil, &t); err != nil {
		return nil, err
	}
	return &t, nil
}

// DeleteTask kills a background task by ID.
func (c *Client) DeleteTask(ctx context.Context, id string) error {
	return c.doJSON(ctx, http.MethodDelete, "/a/config/server/tasks/"+neturl.PathEscape(id), nil, nil)
}

// GetTopMenus returns the top menu entries shown in the Gerrit UI.
func (c *Client) GetTopMenus(ctx context.Context) ([]TopMenuEntryInfo, error) {
	var menus []TopMenuEntryInfo
	if err := c.doJSON(ctx, http.MethodGet, "/a/config/server/top-menus", nil, &menus); err != nil {
		return nil, err
	}
	if menus == nil {
		menus = []TopMenuEntryInfo{}
	}
	return menus, nil
}

// ListCapabilities returns the global capabilities as the JSON value Gerrit sends.
func (c *Client) ListCapabilities(ctx context.Context) (any, error) {
	var caps any
	if err := c.doJSON(ctx, http.MethodGet, "/a/config/server/capabilities", nil, &caps); err != nil {
		return nil, err
	}
	return caps, nil
}

// CheckServerConsistency runs the selected consistency checks and returns any problems found.
// Gerrit expects nested input objects (check_accounts, check_account_external_ids, check_changes)
// and returns nested *_result objects containing problems arrays.
func (c *Client) CheckServerConsistency(ctx context.Context, input ConsistencyCheckInput) (*ConsistencyCheckInfo, error) {
	payload := map[string]any{}
	if input.CheckAccounts {
		payload["check_accounts"] = map[string]any{}
	}
	if input.CheckAccountExternalIDs {
		payload["check_account_external_ids"] = map[string]any{}
	}
	if input.CheckChanges {
		changeIn := map[string]any{}
		if input.Fix {
			changeIn["fix"] = true
		}
		payload["check_changes"] = changeIn
	}
	var wire struct {
		Problems            []ConsistencyProblemInfo `json:"problems"`
		CheckAccountsResult *struct {
			Problems []ConsistencyProblemInfo `json:"problems"`
		} `json:"check_accounts_result"`
		CheckExternalIDsResult *struct {
			Problems []ConsistencyProblemInfo `json:"problems"`
		} `json:"check_account_external_ids_result"`
		CheckChangesResult *struct {
			Problems []ConsistencyProblemInfo `json:"problems"`
		} `json:"check_changes_result"`
	}
	var raw map[string]any
	rawBytes, err := c.doRaw(ctx, http.MethodPost, "/a/config/server/check.consistency", mustMarshalJSON(payload), true, c.maxJSON)
	if err != nil {
		return nil, err
	}
	clean := bytes.TrimSpace(StripXSSI(rawBytes))
	if len(clean) > 0 {
		if err := json.Unmarshal(clean, &wire); err != nil {
			return nil, apperr.Wrap(apperr.KindNetwork, err, "Failed to parse Gerrit response: %v", err)
		}
		_ = json.Unmarshal(clean, &raw)
	}
	problems := make([]ConsistencyProblemInfo, 0, len(wire.Problems))
	problems = append(problems, wire.Problems...)
	if wire.CheckAccountsResult != nil {
		problems = append(problems, wire.CheckAccountsResult.Problems...)
	}
	if wire.CheckExternalIDsResult != nil {
		problems = append(problems, wire.CheckExternalIDsResult.Problems...)
	}
	if wire.CheckChangesResult != nil {
		problems = append(problems, wire.CheckChangesResult.Problems...)
	}
	return &ConsistencyCheckInfo{Problems: problems, Raw: raw}, nil
}

func mustMarshalJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

// ReloadServerConfig reloads the server configuration.
func (c *Client) ReloadServerConfig(ctx context.Context) error {
	return c.doJSON(ctx, http.MethodPost, "/a/config/server/reload", nil, nil)
}

// IndexServerChanges reindexes the given changes.
func (c *Client) IndexServerChanges(ctx context.Context, changes []string) error {
	if changes == nil {
		changes = []string{}
	}
	return c.doJSON(ctx, http.MethodPost, "/a/config/server/index.changes", indexChangesInput{Changes: changes}, nil)
}

// ListPlugins lists installed plugins sorted by ID. Empty filters are omitted.
func (c *Client) ListPlugins(ctx context.Context, all bool, prefix, substr, regex string, limit, start int) ([]PluginInfo, error) {
	q := neturl.Values{}
	if all {
		q.Set("all", "true")
	}
	if prefix != "" {
		q.Set("p", prefix)
	}
	if substr != "" {
		q.Set("s", substr)
	}
	if regex != "" {
		q.Set("r", regex)
	}
	if limit > 0 {
		q.Set("n", strconv.Itoa(limit))
	}
	if start > 0 {
		q.Set("S", strconv.Itoa(start))
	}
	var rec map[string]PluginInfo
	if err := c.doJSON(ctx, http.MethodGet, withQuery("/a/plugins/", q), nil, &rec); err != nil {
		return nil, err
	}
	plugins := make([]PluginInfo, 0, len(rec))
	for id, p := range rec {
		if p.ID == "" {
			p.ID = id
		}
		plugins = append(plugins, p)
	}
	sort.Slice(plugins, func(i, j int) bool { return plugins[i].ID < plugins[j].ID })
	return plugins, nil
}

func pluginAction(id, action string) string {
	return fmt.Sprintf("/a/plugins/%s/gerrit~%s", neturl.PathEscape(id), action)
}

// GetPluginStatus returns the status of one plugin.
func (c *Client) GetPluginStatus(ctx context.Context, id string) (*PluginInfo, error) {
	var p PluginInfo
	if err := c.doJSON(ctx, http.MethodGet, pluginAction(id, "status"), nil, &p); err != nil {
		return nil, err
	}
	return &p, nil
}

// EnablePlugin enables a plugin.
func (c *Client) EnablePlugin(ctx context.Context, id string) (*PluginInfo, error) {
	return c.postPlugin(ctx, pluginAction(id, "enable"))
}

// DisablePlugin disables a plugin.
func (c *Client) DisablePlugin(ctx context.Context, id string) (*PluginInfo, error) {
	return c.postPlugin(ctx, pluginAction(id, "disable"))
}

// ReloadPlugin reloads a plugin.
func (c *Client) ReloadPlugin(ctx context.Context, id string) (*PluginInfo, error) {
	return c.postPlugin(ctx, pluginAction(id, "reload"))
}

func (c *Client) postPlugin(ctx context.Context, path string) (*PluginInfo, error) {
	var p PluginInfo
	if err := c.doJSON(ctx, http.MethodPost, path, nil, &p); err != nil {
		return nil, err
	}
	return &p, nil
}
