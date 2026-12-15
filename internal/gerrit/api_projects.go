package gerrit

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	neturl "net/url"
	"sort"
	"strings"

	"github.com/aaronshaf/ger/internal/apperr"
)

// ProjectInput is the payload for PUT /a/projects/{name}.
type ProjectInput struct {
	Description       string `json:"description,omitempty"`
	Parent            string `json:"parent,omitempty"`
	CreateEmptyCommit bool   `json:"create_empty_commit,omitempty"`
	PermissionsOnly   bool   `json:"permissions_only,omitempty"`
}

// BranchInfo describes a project branch from the Gerrit REST API.
type BranchInfo struct {
	Ref       string `json:"ref"`
	Revision  string `json:"revision,omitempty"`
	CanDelete bool   `json:"can_delete,omitempty"`
}

// TagInfo describes a project tag from the Gerrit REST API.
type TagInfo struct {
	Ref      string       `json:"ref"`
	Revision string       `json:"revision,omitempty"`
	Message  string       `json:"message,omitempty"`
	Tagger   *AccountInfo `json:"tagger,omitempty"`
	Created  string       `json:"created,omitempty"`
}

// CommitFilesInfo maps file paths to file metadata for a commit.
type CommitFilesInfo map[string]FileInfo

func projectAPIPath(name string) string {
	return fmt.Sprintf("/a/projects/%s", neturl.PathEscape(name))
}

func listQuery(limit, start int, substr, regex string) string {
	var params []string
	if limit > 0 {
		params = append(params, fmt.Sprintf("n=%d", limit))
	}
	if start > 0 {
		params = append(params, fmt.Sprintf("S=%d", start))
	}
	if substr != "" {
		params = append(params, "m="+neturl.QueryEscape(substr))
	}
	if regex != "" {
		params = append(params, "r="+neturl.QueryEscape(regex))
	}
	if len(params) == 0 {
		return ""
	}
	return "?" + strings.Join(params, "&")
}

func decodeBase64Content(raw []byte) ([]byte, error) {
	cleaned := strings.TrimSpace(string(StripXSSI(raw)))
	if cleaned == "" {
		return []byte{}, nil
	}
	decoded, err := base64.StdEncoding.DecodeString(cleaned)
	if err != nil {
		return nil, apperr.Wrap(apperr.KindNetwork, err, "Failed to decode base64 file content: %v", err)
	}
	return decoded, nil
}

// GetProject retrieves a project via GET /a/projects/{name}.
func (c *Client) GetProject(ctx context.Context, name string) (*ProjectInfo, error) {
	var info ProjectInfo
	if err := c.doJSON(ctx, http.MethodGet, projectAPIPath(name), nil, &info); err != nil {
		return nil, err
	}
	return &info, nil
}

// CreateProject creates or updates a project via PUT /a/projects/{name}.
func (c *Client) CreateProject(ctx context.Context, name string, input ProjectInput) (*ProjectInfo, error) {
	var info ProjectInfo
	if err := c.doJSON(ctx, http.MethodPut, projectAPIPath(name), input, &info); err != nil {
		return nil, err
	}
	return &info, nil
}

// GetProjectDescription returns a project's description.
func (c *Client) GetProjectDescription(ctx context.Context, name string) (string, error) {
	var desc string
	path := projectAPIPath(name) + "/description"
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &desc); err != nil {
		return "", err
	}
	return desc, nil
}

// SetProjectDescription updates a project's description.
func (c *Client) SetProjectDescription(ctx context.Context, name, desc, commitMsg string) (string, error) {
	body := map[string]string{"description": desc}
	if commitMsg != "" {
		body["commit_message"] = commitMsg
	}
	var out string
	path := projectAPIPath(name) + "/description"
	if err := c.doJSON(ctx, http.MethodPut, path, body, &out); err != nil {
		return "", err
	}
	return out, nil
}

// GetProjectParent returns a project's parent name.
func (c *Client) GetProjectParent(ctx context.Context, name string) (string, error) {
	var parent string
	path := projectAPIPath(name) + "/parent"
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &parent); err != nil {
		return "", err
	}
	return parent, nil
}

// SetProjectParent updates a project's parent.
func (c *Client) SetProjectParent(ctx context.Context, name, parent, commitMsg string) (string, error) {
	body := map[string]string{"parent": parent}
	if commitMsg != "" {
		body["commit_message"] = commitMsg
	}
	var out string
	path := projectAPIPath(name) + "/parent"
	if err := c.doJSON(ctx, http.MethodPut, path, body, &out); err != nil {
		return "", err
	}
	return out, nil
}

// GetProjectHEAD returns the project's HEAD ref.
func (c *Client) GetProjectHEAD(ctx context.Context, name string) (string, error) {
	var ref string
	path := projectAPIPath(name) + "/HEAD"
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &ref); err != nil {
		return "", err
	}
	return ref, nil
}

// SetProjectHEAD updates the project's HEAD ref.
func (c *Client) SetProjectHEAD(ctx context.Context, name, ref string) (string, error) {
	body := map[string]string{"ref": ref}
	var out string
	path := projectAPIPath(name) + "/HEAD"
	if err := c.doJSON(ctx, http.MethodPut, path, body, &out); err != nil {
		return "", err
	}
	return out, nil
}

// GetProjectConfig returns project configuration.
func (c *Client) GetProjectConfig(ctx context.Context, name string) (map[string]any, error) {
	var cfg map[string]any
	path := projectAPIPath(name) + "/config"
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &cfg); err != nil {
		return nil, err
	}
	return cfg, nil
}

// SetProjectConfig updates project configuration.
func (c *Client) SetProjectConfig(ctx context.Context, name string, cfg map[string]any) (map[string]any, error) {
	var out map[string]any
	path := projectAPIPath(name) + "/config"
	if err := c.doJSON(ctx, http.MethodPut, path, cfg, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// ListChildProjects lists direct or recursive child projects.
func (c *Client) ListChildProjects(ctx context.Context, name string, recursive bool) ([]ProjectInfo, error) {
	path := projectAPIPath(name) + "/children/"
	if recursive {
		path += "?recursive"
	}
	var projects []ProjectInfo
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &projects); err != nil {
		return nil, err
	}
	if projects == nil {
		return []ProjectInfo{}, nil
	}
	sort.Slice(projects, func(i, j int) bool { return projects[i].Name < projects[j].Name })
	return projects, nil
}

// GetProjectAccess returns project access rules.
func (c *Client) GetProjectAccess(ctx context.Context, name string) (map[string]any, error) {
	var access map[string]any
	path := projectAPIPath(name) + "/access"
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &access); err != nil {
		return nil, err
	}
	return access, nil
}

// SetProjectAccess updates project access rules.
func (c *Client) SetProjectAccess(ctx context.Context, name string, input map[string]any) (map[string]any, error) {
	var out map[string]any
	path := projectAPIPath(name) + "/access"
	if err := c.doJSON(ctx, http.MethodPost, path, input, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// CheckProjectAccess checks whether an account has a permission on a ref.
func (c *Client) CheckProjectAccess(ctx context.Context, name, account, ref, permission string) (map[string]any, error) {
	params := make([]string, 0, 3)
	if account != "" {
		params = append(params, "account="+neturl.QueryEscape(account))
	}
	if ref != "" {
		params = append(params, "ref="+neturl.QueryEscape(ref))
	}
	if permission != "" {
		params = append(params, "perm="+neturl.QueryEscape(permission))
	}
	path := projectAPIPath(name) + "/check.access"
	if len(params) > 0 {
		path += "?" + strings.Join(params, "&")
	}
	var out map[string]any
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// RunProjectGC runs git GC on a project repository.
// Gerrit returns plain-text progress output on POST /a/projects/{name}/gc.
func (c *Client) RunProjectGC(ctx context.Context, name string, aggressive, showProgress bool) (map[string]any, error) {
	body := map[string]any{}
	if aggressive {
		body["aggressive"] = true
	}
	if showProgress {
		body["show_progress"] = true
	}
	bodyBytes, err := json.Marshal(body)
	if err != nil {
		return nil, apperr.Wrap(apperr.KindInternal, err, "Failed to encode GC request: %v", err)
	}
	path := projectAPIPath(name) + "/gc"
	raw, err := c.doRaw(ctx, http.MethodPost, path, bodyBytes, true, c.maxText)
	if err != nil {
		return nil, err
	}
	clean := bytes.TrimSpace(StripXSSI(raw))
	var out map[string]any
	if len(clean) > 0 && json.Unmarshal(clean, &out) == nil && out != nil {
		return out, nil
	}
	return map[string]any{"output": string(clean)}, nil
}

// IndexProject indexes a project.
func (c *Client) IndexProject(ctx context.Context, name string, async bool) error {
	path := projectAPIPath(name) + "/index"
	var body any
	if async {
		body = map[string]bool{"async": true}
	}
	return c.doJSON(ctx, http.MethodPost, path, body, nil)
}

// IndexProjectChanges reindexes all changes for a project.
func (c *Client) IndexProjectChanges(ctx context.Context, name string) error {
	path := projectAPIPath(name) + "/index.changes"
	return c.doJSON(ctx, http.MethodPost, path, nil, nil)
}

// BanCommits bans commit SHAs from a project.
func (c *Client) BanCommits(ctx context.Context, name string, commits []string, reason string) (map[string]any, error) {
	body := map[string]any{"commits": commits}
	if reason != "" {
		body["reason"] = reason
	}
	var out map[string]any
	path := projectAPIPath(name) + "/ban"
	if err := c.doJSON(ctx, http.MethodPut, path, body, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// GetProjectStatistics returns git object statistics for a project.
func (c *Client) GetProjectStatistics(ctx context.Context, name string) (map[string]any, error) {
	var stats map[string]any
	path := projectAPIPath(name) + "/statistics.git"
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &stats); err != nil {
		return nil, err
	}
	return stats, nil
}

// ListBranches lists branches for a project.
func (c *Client) ListBranches(ctx context.Context, project string, limit, start int, substr, regex string) ([]BranchInfo, error) {
	path := projectAPIPath(project) + "/branches/" + listQuery(limit, start, substr, regex)
	var branches []BranchInfo
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &branches); err != nil {
		return nil, err
	}
	if branches == nil {
		return []BranchInfo{}, nil
	}
	return branches, nil
}

// GetBranch retrieves one branch.
func (c *Client) GetBranch(ctx context.Context, project, branch string) (*BranchInfo, error) {
	path := fmt.Sprintf("%s/branches/%s", projectAPIPath(project), neturl.PathEscape(branch))
	var info BranchInfo
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &info); err != nil {
		return nil, err
	}
	return &info, nil
}

// CreateBranch creates a branch at a revision.
func (c *Client) CreateBranch(ctx context.Context, project, branch, revision string) (*BranchInfo, error) {
	body := map[string]string{"revision": revision}
	path := fmt.Sprintf("%s/branches/%s", projectAPIPath(project), neturl.PathEscape(branch))
	var info BranchInfo
	if err := c.doJSON(ctx, http.MethodPut, path, body, &info); err != nil {
		return nil, err
	}
	return &info, nil
}

// DeleteBranch deletes a branch.
func (c *Client) DeleteBranch(ctx context.Context, project, branch string) error {
	path := fmt.Sprintf("%s/branches/%s", projectAPIPath(project), neturl.PathEscape(branch))
	return c.doJSON(ctx, http.MethodDelete, path, nil, nil)
}

// GetBranchReflog returns the reflog for a branch.
func (c *Client) GetBranchReflog(ctx context.Context, project, branch string) ([]map[string]any, error) {
	path := fmt.Sprintf("%s/branches/%s/reflog", projectAPIPath(project), neturl.PathEscape(branch))
	var entries []map[string]any
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &entries); err != nil {
		return nil, err
	}
	if entries == nil {
		return []map[string]any{}, nil
	}
	return entries, nil
}

// GetBranchFileContent returns decoded raw bytes for a file at a branch tip.
func (c *Client) GetBranchFileContent(ctx context.Context, project, branch, filePath string) ([]byte, error) {
	path := fmt.Sprintf("%s/branches/%s/files/%s/content",
		projectAPIPath(project), neturl.PathEscape(branch), neturl.PathEscape(filePath))
	raw, err := c.doRaw(ctx, http.MethodGet, path, nil, true, c.maxText)
	if err != nil {
		return nil, err
	}
	return decodeBase64Content(raw)
}

// GetBranchMergeable checks mergeability of a branch into another ref.
func (c *Client) GetBranchMergeable(ctx context.Context, project, branch, source, strategy string) (*MergeableInfo, error) {
	params := []string{}
	if source != "" {
		params = append(params, "source="+neturl.QueryEscape(source))
	}
	if strategy != "" {
		params = append(params, "strategy="+neturl.QueryEscape(strategy))
	}
	path := fmt.Sprintf("%s/branches/%s/mergeable", projectAPIPath(project), neturl.PathEscape(branch))
	if len(params) > 0 {
		path += "?" + strings.Join(params, "&")
	}
	var info MergeableInfo
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &info); err != nil {
		return nil, err
	}
	return &info, nil
}

// ListTags lists tags for a project.
func (c *Client) ListTags(ctx context.Context, project string, limit, start int, substr, regex string) ([]TagInfo, error) {
	path := projectAPIPath(project) + "/tags/" + listQuery(limit, start, substr, regex)
	var tags []TagInfo
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &tags); err != nil {
		return nil, err
	}
	if tags == nil {
		return []TagInfo{}, nil
	}
	return tags, nil
}

// GetTag retrieves one tag.
func (c *Client) GetTag(ctx context.Context, project, tag string) (*TagInfo, error) {
	path := fmt.Sprintf("%s/tags/%s", projectAPIPath(project), neturl.PathEscape(tag))
	var info TagInfo
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &info); err != nil {
		return nil, err
	}
	return &info, nil
}

// CreateTag creates a tag at a revision.
func (c *Client) CreateTag(ctx context.Context, project, tag, revision, message string) (*TagInfo, error) {
	body := map[string]string{"revision": revision}
	if message != "" {
		body["message"] = message
	}
	path := fmt.Sprintf("%s/tags/%s", projectAPIPath(project), neturl.PathEscape(tag))
	var info TagInfo
	if err := c.doJSON(ctx, http.MethodPut, path, body, &info); err != nil {
		return nil, err
	}
	return &info, nil
}

// DeleteTag deletes a tag.
func (c *Client) DeleteTag(ctx context.Context, project, tag string) error {
	path := fmt.Sprintf("%s/tags/%s", projectAPIPath(project), neturl.PathEscape(tag))
	return c.doJSON(ctx, http.MethodDelete, path, nil, nil)
}

// GetCommit retrieves commit metadata for a SHA in a project.
func (c *Client) GetCommit(ctx context.Context, project, commitID string) (*CommitInfo, error) {
	path := fmt.Sprintf("%s/commits/%s", projectAPIPath(project), neturl.PathEscape(commitID))
	var info CommitInfo
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &info); err != nil {
		return nil, err
	}
	return &info, nil
}

// GetCommitIncludedIn lists refs that contain a commit.
func (c *Client) GetCommitIncludedIn(ctx context.Context, project, commitID string) (map[string]any, error) {
	path := fmt.Sprintf("%s/commits/%s/in", projectAPIPath(project), neturl.PathEscape(commitID))
	var out map[string]any
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// GetCommitFiles lists files changed in a commit.
func (c *Client) GetCommitFiles(ctx context.Context, project, commitID string, parent int) (CommitFilesInfo, error) {
	path := fmt.Sprintf("%s/commits/%s/files/", projectAPIPath(project), neturl.PathEscape(commitID))
	if parent > 0 {
		path += fmt.Sprintf("?parent=%d", parent)
	}
	var files CommitFilesInfo
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &files); err != nil {
		return nil, err
	}
	return files, nil
}

// GetCommitFileContent returns decoded raw bytes for a file in a commit.
func (c *Client) GetCommitFileContent(ctx context.Context, project, commitID, filePath string) ([]byte, error) {
	path := fmt.Sprintf("%s/commits/%s/files/%s/content",
		projectAPIPath(project), neturl.PathEscape(commitID), neturl.PathEscape(filePath))
	raw, err := c.doRaw(ctx, http.MethodGet, path, nil, true, c.maxText)
	if err != nil {
		return nil, err
	}
	return decodeBase64Content(raw)
}

// CherryPickCommit cherry-picks a commit onto a destination branch in the project.
func (c *Client) CherryPickCommit(ctx context.Context, project, commitID string, input CherryPickInput) (*ChangeInfo, error) {
	path := fmt.Sprintf("%s/commits/%s/cherrypick", projectAPIPath(project), neturl.PathEscape(commitID))
	var ch ChangeInfo
	if err := c.doJSON(ctx, http.MethodPost, path, input, &ch); err != nil {
		return nil, err
	}
	return &ch, nil
}

// ListDashboards lists custom dashboards for a project.
func (c *Client) ListDashboards(ctx context.Context, project string) ([]map[string]any, error) {
	path := projectAPIPath(project) + "/dashboards/"
	var list []map[string]any
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &list); err != nil {
		return nil, err
	}
	if list == nil {
		return []map[string]any{}, nil
	}
	return list, nil
}

// GetDashboard retrieves one dashboard definition.
func (c *Client) GetDashboard(ctx context.Context, project, id string) (map[string]any, error) {
	path := fmt.Sprintf("%s/dashboards/%s", projectAPIPath(project), neturl.PathEscape(id))
	var dash map[string]any
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &dash); err != nil {
		return nil, err
	}
	return dash, nil
}

// SetDefaultDashboard sets the default dashboard for a project.
func (c *Client) SetDefaultDashboard(ctx context.Context, project, id string, inherited bool) (map[string]any, error) {
	body := map[string]any{"id": id, "inherited": inherited}
	var out map[string]any
	path := projectAPIPath(project) + "/dashboards/default"
	if err := c.doJSON(ctx, http.MethodPut, path, body, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// DeleteDashboard removes a custom dashboard.
func (c *Client) DeleteDashboard(ctx context.Context, project, id string) error {
	path := fmt.Sprintf("%s/dashboards/%s", projectAPIPath(project), neturl.PathEscape(id))
	return c.doJSON(ctx, http.MethodDelete, path, nil, nil)
}

// ListProjectLabels lists label definitions configured on a project.
func (c *Client) ListProjectLabels(ctx context.Context, project string, inherited bool) ([]map[string]any, error) {
	path := projectAPIPath(project) + "/labels/"
	if inherited {
		path += "?inherited"
	}
	var list []map[string]any
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &list); err != nil {
		return nil, err
	}
	if list == nil {
		return []map[string]any{}, nil
	}
	return list, nil
}

// GetProjectLabel retrieves a single project label definition.
func (c *Client) GetProjectLabel(ctx context.Context, project, labelName string) (map[string]any, error) {
	path := fmt.Sprintf("%s/labels/%s", projectAPIPath(project), neturl.PathEscape(labelName))
	var label map[string]any
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &label); err != nil {
		return nil, err
	}
	return label, nil
}

// CreateProjectLabel creates a label on a project.
func (c *Client) CreateProjectLabel(ctx context.Context, project, labelName string, input map[string]any) (map[string]any, error) {
	path := fmt.Sprintf("%s/labels/%s", projectAPIPath(project), neturl.PathEscape(labelName))
	var out map[string]any
	if err := c.doJSON(ctx, http.MethodPut, path, input, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// SetProjectLabel updates a label on a project via PUT /a/projects/{project}/labels/{label}.
func (c *Client) SetProjectLabel(ctx context.Context, project, labelName string, input map[string]any) (map[string]any, error) {
	path := fmt.Sprintf("%s/labels/%s", projectAPIPath(project), neturl.PathEscape(labelName))
	var out map[string]any
	if err := c.doJSON(ctx, http.MethodPut, path, input, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// DeleteProjectLabel deletes a project label.
func (c *Client) DeleteProjectLabel(ctx context.Context, project, labelName string) error {
	path := fmt.Sprintf("%s/labels/%s", projectAPIPath(project), neturl.PathEscape(labelName))
	return c.doJSON(ctx, http.MethodDelete, path, nil, nil)
}

// ListProjectSubmitRequirements lists submit requirements on a project.
func (c *Client) ListProjectSubmitRequirements(ctx context.Context, project string, inherited bool) ([]map[string]any, error) {
	path := projectAPIPath(project) + "/submit_requirements/"
	if inherited {
		path += "?inherited"
	}
	var list []map[string]any
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &list); err != nil {
		return nil, err
	}
	if list == nil {
		return []map[string]any{}, nil
	}
	return list, nil
}

// GetProjectSubmitRequirement retrieves one submit requirement.
func (c *Client) GetProjectSubmitRequirement(ctx context.Context, project, reqName string) (map[string]any, error) {
	path := fmt.Sprintf("%s/submit_requirements/%s", projectAPIPath(project), neturl.PathEscape(reqName))
	var req map[string]any
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &req); err != nil {
		return nil, err
	}
	return req, nil
}

// CreateProjectSubmitRequirement creates a submit requirement.
func (c *Client) CreateProjectSubmitRequirement(ctx context.Context, project, reqName string, input map[string]any) (map[string]any, error) {
	path := fmt.Sprintf("%s/submit_requirements/%s", projectAPIPath(project), neturl.PathEscape(reqName))
	var out map[string]any
	if err := c.doJSON(ctx, http.MethodPut, path, input, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// UpdateProjectSubmitRequirement updates a submit requirement via PUT /a/projects/{project}/submit_requirements/{name}.
func (c *Client) UpdateProjectSubmitRequirement(ctx context.Context, project, reqName string, input map[string]any) (map[string]any, error) {
	path := fmt.Sprintf("%s/submit_requirements/%s", projectAPIPath(project), neturl.PathEscape(reqName))
	var out map[string]any
	if err := c.doJSON(ctx, http.MethodPut, path, input, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// DeleteProjectSubmitRequirement deletes a submit requirement.
func (c *Client) DeleteProjectSubmitRequirement(ctx context.Context, project, reqName string) error {
	path := fmt.Sprintf("%s/submit_requirements/%s", projectAPIPath(project), neturl.PathEscape(reqName))
	return c.doJSON(ctx, http.MethodDelete, path, nil, nil)
}
