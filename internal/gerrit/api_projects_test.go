package gerrit

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	neturl "net/url"
	"strings"
	"testing"
)

func writeGerritJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(")]}'\n"))
	_ = json.NewEncoder(w).Encode(v)
}

func newProjectsAPITestServer(t *testing.T) (*httptest.Server, *Client) {
	t.Helper()
	const project = "demo-repo"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/a/projects/") {
			http.NotFound(w, r)
			return
		}
		rest := strings.TrimPrefix(r.URL.EscapedPath(), "/a/projects/")
		proj, rest, _ := strings.Cut(rest, "/")
		name, _ := neturl.PathUnescape(proj)

		switch {
		case rest == "" && r.Method == http.MethodGet:
			writeGerritJSON(w, ProjectInfo{ID: "demo-id", Name: name, State: "ACTIVE"})
			return
		case rest == "" && r.Method == http.MethodPut:
			writeGerritJSON(w, ProjectInfo{ID: "new-id", Name: name})
			return
		case rest == "description" && r.Method == http.MethodGet:
			writeGerritJSON(w, "A demo project")
			return
		case rest == "description" && r.Method == http.MethodPut:
			writeGerritJSON(w, "updated desc")
			return
		case rest == "parent" && r.Method == http.MethodGet:
			writeGerritJSON(w, "All-Projects")
			return
		case rest == "parent" && r.Method == http.MethodPut:
			writeGerritJSON(w, "All-Projects")
			return
		case rest == "HEAD" && r.Method == http.MethodGet:
			writeGerritJSON(w, "refs/heads/main")
			return
		case rest == "HEAD" && r.Method == http.MethodPut:
			writeGerritJSON(w, "refs/heads/main")
			return
		case rest == "config" && r.Method == http.MethodGet:
			writeGerritJSON(w, map[string]any{"description": "cfg"})
			return
		case rest == "config" && r.Method == http.MethodPut:
			writeGerritJSON(w, map[string]any{"description": "new"})
			return
		case strings.HasPrefix(rest, "children/") && r.Method == http.MethodGet:
			writeGerritJSON(w, []ProjectInfo{
				{ID: "c2", Name: "child-b"},
				{ID: "c1", Name: "child-a"},
			})
			return
		case rest == "access" && r.Method == http.MethodGet:
			writeGerritJSON(w, map[string]any{"local": map[string]any{}})
			return
		case rest == "access" && r.Method == http.MethodPost:
			writeGerritJSON(w, map[string]any{"ok": true})
			return
		case strings.HasPrefix(rest, "check.access") && r.Method == http.MethodGet:
			writeGerritJSON(w, map[string]any{"status": "ok"})
			return
		case rest == "gc" && r.Method == http.MethodPost:
			writeGerritJSON(w, map[string]any{"packed": 1})
			return
		case strings.HasPrefix(rest, "index") && !strings.Contains(rest, "changes") && r.Method == http.MethodPost:
			rawBody, err := io.ReadAll(r.Body)
			if err != nil {
				t.Errorf("read IndexProject body: %v", err)
			}
			if !strings.Contains(string(rawBody), `"async":true`) {
				t.Errorf("IndexProject POST body = %q, want containing %q", rawBody, `"async":true`)
			}
			w.WriteHeader(http.StatusNoContent)
			return
		case rest == "index.changes" && r.Method == http.MethodPost:
			w.WriteHeader(http.StatusNoContent)
			return
		case rest == "ban" && r.Method == http.MethodPut:
			writeGerritJSON(w, map[string]any{"banned": 2})
			return
		case rest == "statistics.git" && r.Method == http.MethodGet:
			writeGerritJSON(w, map[string]any{"pack_file_count": 3})
			return
		case strings.HasPrefix(rest, "branches/") && r.Method == http.MethodGet:
			handleBranchRoutes(w, r, rest)
			return
		case strings.HasPrefix(rest, "branches/") && (r.Method == http.MethodPut || r.Method == http.MethodDelete):
			if r.Method == http.MethodDelete {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			writeGerritJSON(w, BranchInfo{Ref: "refs/heads/feature", Revision: "abc"})
			return
		case strings.HasPrefix(rest, "tags/") && r.Method == http.MethodGet:
			if rest == "tags/" {
				writeGerritJSON(w, []TagInfo{{Ref: "refs/tags/v1", Revision: "abc"}})
				return
			}
			writeGerritJSON(w, TagInfo{Ref: "refs/tags/v1", Revision: "abc"})
			return
		case strings.HasPrefix(rest, "tags/") && (r.Method == http.MethodPut || r.Method == http.MethodDelete):
			if r.Method == http.MethodDelete {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			writeGerritJSON(w, TagInfo{Ref: "refs/tags/v1", Revision: "abc"})
			return
		case strings.HasPrefix(rest, "commits/") && r.Method == http.MethodGet:
			handleCommitRoutes(w, r, rest)
			return
		case strings.Contains(rest, "cherrypick") && r.Method == http.MethodPost:
			writeGerritJSON(w, ChangeInfo{Number: 42, Project: name})
			return
		case strings.HasPrefix(rest, "dashboards/") && r.Method == http.MethodGet:
			if rest == "dashboards/" {
				writeGerritJSON(w, []map[string]any{{"id": "dash1", "title": "Open"}})
				return
			}
			writeGerritJSON(w, map[string]any{"id": "dash1", "title": "Open"})
			return
		case rest == "dashboards/default" && r.Method == http.MethodPut:
			writeGerritJSON(w, map[string]any{"id": "dash1"})
			return
		case strings.HasPrefix(rest, "dashboards/") && r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
			return
		case strings.HasPrefix(rest, "labels/") && r.Method == http.MethodGet:
			if rest == "labels/" {
				writeGerritJSON(w, []map[string]any{{"name": "Code-Review"}})
				return
			}
			writeGerritJSON(w, map[string]any{"name": "Code-Review"})
			return
		case strings.HasPrefix(rest, "labels/") && r.Method == http.MethodPut:
			writeGerritJSON(w, map[string]any{"name": "Code-Review"})
			return
		case strings.HasPrefix(rest, "labels/") && r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
			return
		case strings.HasPrefix(rest, "submit_requirements/") && r.Method == http.MethodGet:
			if rest == "submit_requirements/" {
				writeGerritJSON(w, []map[string]any{{"name": "sr1"}})
				return
			}
			writeGerritJSON(w, map[string]any{"name": "sr1"})
			return
		case strings.HasPrefix(rest, "submit_requirements/") && r.Method == http.MethodPut:
			writeGerritJSON(w, map[string]any{"name": "sr1"})
			return
		case strings.HasPrefix(rest, "submit_requirements/") && r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
			return
		default:
			http.NotFound(w, r)
		}
		_ = project
	}))
	t.Cleanup(srv.Close)
	return srv, NewClientWith(srv.URL, "Basic x", nil)
}

func handleBranchRoutes(w http.ResponseWriter, r *http.Request, rest string) {
	sub := strings.TrimPrefix(rest, "branches/")
	switch {
	case sub == "" || sub == "?n=5":
		writeGerritJSON(w, []BranchInfo{{Ref: "refs/heads/main", Revision: "deadbeef"}})
	case strings.HasSuffix(sub, "/reflog"):
		writeGerritJSON(w, []map[string]any{{"old_id": "a", "new_id": "b"}})
	case strings.Contains(sub, "/files/") && strings.HasSuffix(sub, "/content"):
		_, _ = w.Write([]byte(base64.StdEncoding.EncodeToString([]byte("file-body"))))
	case strings.HasSuffix(sub, "/mergeable"):
		writeGerritJSON(w, MergeableInfo{Mergeable: true})
	case strings.Count(sub, "/") == 0 || !strings.Contains(sub, "/"):
		writeGerritJSON(w, BranchInfo{Ref: "refs/heads/" + sub, Revision: "abc"})
	default:
		writeGerritJSON(w, BranchInfo{Ref: "refs/heads/main", Revision: "abc"})
	}
}

func handleCommitRoutes(w http.ResponseWriter, r *http.Request, rest string) {
	sub := strings.TrimPrefix(rest, "commits/")
	switch {
	case strings.HasSuffix(sub, "/in"):
		writeGerritJSON(w, map[string]any{"branches": []string{"refs/heads/main"}})
	case strings.Contains(sub, "/files/") && !strings.Contains(sub, "/content"):
		writeGerritJSON(w, CommitFilesInfo{"README.md": {Status: "M"}})
	case strings.Contains(sub, "/files/") && strings.HasSuffix(sub, "/content"):
		_, _ = w.Write([]byte(base64.StdEncoding.EncodeToString([]byte("commit-file"))))
	default:
		writeGerritJSON(w, CommitInfo{Commit: "deadbeef", Subject: "subject"})
	}
}

func TestProjectsAPIClientCoverage(t *testing.T) {
	ctx := context.Background()
	srv, c := newProjectsAPITestServer(t)
	_ = srv

	t.Run("management", func(t *testing.T) {
		p, err := c.GetProject(ctx, "demo-repo")
		if err != nil || p.Name != "demo-repo" {
			t.Fatalf("GetProject: %v %+v", err, p)
		}
		created, err := c.CreateProject(ctx, "new-proj", ProjectInput{CreateEmptyCommit: true})
		if err != nil || created.Name != "new-proj" {
			t.Fatalf("CreateProject: %v", err)
		}
		desc, err := c.GetProjectDescription(ctx, "demo-repo")
		if err != nil || desc != "A demo project" {
			t.Fatalf("GetProjectDescription: %v %q", err, desc)
		}
		desc, err = c.SetProjectDescription(ctx, "demo-repo", "x", "msg")
		if err != nil || desc == "" {
			t.Fatalf("SetProjectDescription: %v", err)
		}
		parent, err := c.GetProjectParent(ctx, "demo-repo")
		if err != nil || parent != "All-Projects" {
			t.Fatalf("GetProjectParent: %v", err)
		}
		parent, err = c.SetProjectParent(ctx, "demo-repo", "All-Projects", "msg")
		if err != nil {
			t.Fatalf("SetProjectParent: %v", err)
		}
		_ = parent
		head, err := c.GetProjectHEAD(ctx, "demo-repo")
		if err != nil || head == "" {
			t.Fatalf("GetProjectHEAD: %v", err)
		}
		head, err = c.SetProjectHEAD(ctx, "demo-repo", "refs/heads/main")
		if err != nil {
			t.Fatalf("SetProjectHEAD: %v", err)
		}
		_ = head
		cfg, err := c.GetProjectConfig(ctx, "demo-repo")
		if err != nil || cfg == nil {
			t.Fatalf("GetProjectConfig: %v", err)
		}
		cfg, err = c.SetProjectConfig(ctx, "demo-repo", map[string]any{"x": 1})
		if err != nil {
			t.Fatalf("SetProjectConfig: %v", err)
		}
		_ = cfg
		children, err := c.ListChildProjects(ctx, "demo-repo", true)
		if err != nil || len(children) != 2 || children[0].Name != "child-a" {
			t.Fatalf("ListChildProjects: %v %+v", err, children)
		}
		access, err := c.GetProjectAccess(ctx, "demo-repo")
		if err != nil || access == nil {
			t.Fatalf("GetProjectAccess: %v", err)
		}
		access, err = c.SetProjectAccess(ctx, "demo-repo", map[string]any{"remove": map[string]any{}})
		if err != nil {
			t.Fatalf("SetProjectAccess: %v", err)
		}
		_ = access
		check, err := c.CheckProjectAccess(ctx, "demo-repo", "1001", "refs/heads/main", "read")
		if err != nil || check == nil {
			t.Fatalf("CheckProjectAccess: %v", err)
		}
		gc, err := c.RunProjectGC(ctx, "demo-repo", true, true)
		if err != nil || gc == nil {
			t.Fatalf("RunProjectGC: %v", err)
		}
		if err := c.IndexProject(ctx, "demo-repo", true); err != nil {
			t.Fatalf("IndexProject: %v", err)
		}
		if err := c.IndexProjectChanges(ctx, "demo-repo"); err != nil {
			t.Fatalf("IndexProjectChanges: %v", err)
		}
		ban, err := c.BanCommits(ctx, "demo-repo", []string{"abc", "def"}, "bad")
		if err != nil || ban == nil {
			t.Fatalf("BanCommits: %v", err)
		}
		stats, err := c.GetProjectStatistics(ctx, "demo-repo")
		if err != nil || stats == nil {
			t.Fatalf("GetProjectStatistics: %v", err)
		}
	})

	t.Run("branches tags commits", func(t *testing.T) {
		branches, err := c.ListBranches(ctx, "demo-repo", 5, 0, "main", "")
		if err != nil || len(branches) == 0 {
			t.Fatalf("ListBranches: %v", err)
		}
		br, err := c.GetBranch(ctx, "demo-repo", "main")
		if err != nil || br.Ref == "" {
			t.Fatalf("GetBranch: %v", err)
		}
		br, err = c.CreateBranch(ctx, "demo-repo", "feature", "HEAD")
		if err != nil {
			t.Fatalf("CreateBranch: %v", err)
		}
		_ = br
		if err := c.DeleteBranch(ctx, "demo-repo", "feature"); err != nil {
			t.Fatalf("DeleteBranch: %v", err)
		}
		reflog, err := c.GetBranchReflog(ctx, "demo-repo", "main")
		if err != nil || len(reflog) == 0 {
			t.Fatalf("GetBranchReflog: %v", err)
		}
		content, err := c.GetBranchFileContent(ctx, "demo-repo", "main", "README.md")
		if err != nil || string(content) != "file-body" {
			t.Fatalf("GetBranchFileContent: %v %q", err, content)
		}
		merge, err := c.GetBranchMergeable(ctx, "demo-repo", "main", "refs/heads/other", "recursive")
		if err != nil || !merge.Mergeable {
			t.Fatalf("GetBranchMergeable: %v %+v", err, merge)
		}
		tags, err := c.ListTags(ctx, "demo-repo", 0, 0, "", "")
		if err != nil || len(tags) == 0 {
			t.Fatalf("ListTags: %v", err)
		}
		tag, err := c.GetTag(ctx, "demo-repo", "v1")
		if err != nil || tag.Ref == "" {
			t.Fatalf("GetTag: %v", err)
		}
		tag, err = c.CreateTag(ctx, "demo-repo", "v2", "HEAD", "release")
		if err != nil {
			t.Fatalf("CreateTag: %v", err)
		}
		_ = tag
		if err := c.DeleteTag(ctx, "demo-repo", "v2"); err != nil {
			t.Fatalf("DeleteTag: %v", err)
		}
		commit, err := c.GetCommit(ctx, "demo-repo", "deadbeef")
		if err != nil || commit.Subject == "" {
			t.Fatalf("GetCommit: %v", err)
		}
		in, err := c.GetCommitIncludedIn(ctx, "demo-repo", "deadbeef")
		if err != nil || in == nil {
			t.Fatalf("GetCommitIncludedIn: %v", err)
		}
		files, err := c.GetCommitFiles(ctx, "demo-repo", "deadbeef", 0)
		if err != nil || len(files) == 0 {
			t.Fatalf("GetCommitFiles: %v", err)
		}
		fcontent, err := c.GetCommitFileContent(ctx, "demo-repo", "deadbeef", "README.md")
		if err != nil || string(fcontent) != "commit-file" {
			t.Fatalf("GetCommitFileContent: %v", err)
		}
		ch, err := c.CherryPickCommit(ctx, "demo-repo", "deadbeef", CherryPickInput{Destination: "refs/heads/main"})
		if err != nil || ch.Number != 42 {
			t.Fatalf("CherryPickCommit: %v", err)
		}
	})

	t.Run("dashboards labels submit", func(t *testing.T) {
		dashes, err := c.ListDashboards(ctx, "demo-repo")
		if err != nil || len(dashes) == 0 {
			t.Fatalf("ListDashboards: %v", err)
		}
		dash, err := c.GetDashboard(ctx, "demo-repo", "dash1")
		if err != nil || dash == nil {
			t.Fatalf("GetDashboard: %v", err)
		}
		_, err = c.SetDefaultDashboard(ctx, "demo-repo", "dash1", true)
		if err != nil {
			t.Fatalf("SetDefaultDashboard: %v", err)
		}
		if err := c.DeleteDashboard(ctx, "demo-repo", "dash1"); err != nil {
			t.Fatalf("DeleteDashboard: %v", err)
		}
		labels, err := c.ListProjectLabels(ctx, "demo-repo", true)
		if err != nil || len(labels) == 0 {
			t.Fatalf("ListProjectLabels: %v", err)
		}
		lbl, err := c.GetProjectLabel(ctx, "demo-repo", "Code-Review")
		if err != nil || lbl == nil {
			t.Fatalf("GetProjectLabel: %v", err)
		}
		lbl, err = c.CreateProjectLabel(ctx, "demo-repo", "Foo", map[string]any{"values": map[string]string{"0": "No"}})
		if err != nil {
			t.Fatalf("CreateProjectLabel: %v", err)
		}
		_ = lbl
		lbl, err = c.SetProjectLabel(ctx, "demo-repo", "Foo", map[string]any{"x": 1})
		if err != nil {
			t.Fatalf("SetProjectLabel: %v", err)
		}
		_ = lbl
		if err := c.DeleteProjectLabel(ctx, "demo-repo", "Foo"); err != nil {
			t.Fatalf("DeleteProjectLabel: %v", err)
		}
		srs, err := c.ListProjectSubmitRequirements(ctx, "demo-repo", true)
		if err != nil || len(srs) == 0 {
			t.Fatalf("ListProjectSubmitRequirements: %v", err)
		}
		sr, err := c.GetProjectSubmitRequirement(ctx, "demo-repo", "sr1")
		if err != nil || sr == nil {
			t.Fatalf("GetProjectSubmitRequirement: %v", err)
		}
		sr, err = c.CreateProjectSubmitRequirement(ctx, "demo-repo", "sr2", map[string]any{"name": "sr2"})
		if err != nil {
			t.Fatalf("CreateProjectSubmitRequirement: %v", err)
		}
		_ = sr
		sr, err = c.UpdateProjectSubmitRequirement(ctx, "demo-repo", "sr2", map[string]any{"name": "sr2"})
		if err != nil {
			t.Fatalf("UpdateProjectSubmitRequirement: %v", err)
		}
		_ = sr
		if err := c.DeleteProjectSubmitRequirement(ctx, "demo-repo", "sr2"); err != nil {
			t.Fatalf("DeleteProjectSubmitRequirement: %v", err)
		}
	})
}

func TestDecodeBase64ContentEmpty(t *testing.T) {
	b, err := decodeBase64Content([]byte(")]}'\n"))
	if err != nil || len(b) != 0 {
		t.Fatalf("empty: %v %q", err, b)
	}
	_, err = decodeBase64Content([]byte("not-base64!!!"))
	if err == nil {
		t.Fatal("expected decode error")
	}
}

func TestListQueryAndCommitFilesParent(t *testing.T) {
	q := listQuery(10, 5, "foo", "bar.*")
	if !strings.Contains(q, "n=10") || !strings.Contains(q, "S=5") || !strings.Contains(q, "m=foo") {
		t.Fatalf("query: %q", q)
	}
	if listQuery(0, 0, "", "") != "" {
		t.Fatal("expected empty query")
	}
	ctx := context.Background()
	srv, c := newProjectsAPITestServer(t)
	_ = srv
	files, err := c.GetCommitFiles(ctx, "demo-repo", "deadbeef", 1)
	if err != nil || len(files) == 0 {
		t.Fatalf("GetCommitFiles parent: %v", err)
	}
}

func TestProjectsAPIErrors(t *testing.T) {
	ctx := context.Background()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "missing", http.StatusNotFound)
	}))
	t.Cleanup(srv.Close)
	c := NewClientWith(srv.URL, "Basic x", nil)

	calls := []func() error{
		func() error { _, err := c.GetProject(ctx, "p"); return err },
		func() error { _, err := c.CreateProject(ctx, "p", ProjectInput{}); return err },
		func() error { _, err := c.GetProjectDescription(ctx, "p"); return err },
		func() error { _, err := c.SetProjectDescription(ctx, "p", "d", ""); return err },
		func() error { _, err := c.GetProjectParent(ctx, "p"); return err },
		func() error { _, err := c.SetProjectParent(ctx, "p", "a", ""); return err },
		func() error { _, err := c.GetProjectHEAD(ctx, "p"); return err },
		func() error { _, err := c.SetProjectHEAD(ctx, "p", "r"); return err },
		func() error { _, err := c.GetProjectConfig(ctx, "p"); return err },
		func() error { _, err := c.SetProjectConfig(ctx, "p", nil); return err },
		func() error { _, err := c.ListChildProjects(ctx, "p", false); return err },
		func() error { _, err := c.GetProjectAccess(ctx, "p"); return err },
		func() error { _, err := c.SetProjectAccess(ctx, "p", nil); return err },
		func() error { _, err := c.CheckProjectAccess(ctx, "p", "1", "r", "read"); return err },
		func() error { _, err := c.RunProjectGC(ctx, "p", false, false); return err },
		func() error { return c.IndexProject(ctx, "p", false) },
		func() error { return c.IndexProjectChanges(ctx, "p") },
		func() error { _, err := c.BanCommits(ctx, "p", []string{"a"}, ""); return err },
		func() error { _, err := c.GetProjectStatistics(ctx, "p"); return err },
		func() error { _, err := c.ListBranches(ctx, "p", 0, 0, "", ""); return err },
		func() error { _, err := c.GetBranch(ctx, "p", "b"); return err },
		func() error { _, err := c.CreateBranch(ctx, "p", "b", "h"); return err },
		func() error { return c.DeleteBranch(ctx, "p", "b") },
		func() error { _, err := c.GetBranchReflog(ctx, "p", "b"); return err },
		func() error { _, err := c.GetBranchFileContent(ctx, "p", "b", "f"); return err },
		func() error { _, err := c.GetBranchMergeable(ctx, "p", "b", "s", ""); return err },
		func() error { _, err := c.ListTags(ctx, "p", 0, 0, "", ""); return err },
		func() error { _, err := c.GetTag(ctx, "p", "t"); return err },
		func() error { _, err := c.CreateTag(ctx, "p", "t", "h", ""); return err },
		func() error { return c.DeleteTag(ctx, "p", "t") },
		func() error { _, err := c.GetCommit(ctx, "p", "c"); return err },
		func() error { _, err := c.GetCommitIncludedIn(ctx, "p", "c"); return err },
		func() error { _, err := c.GetCommitFiles(ctx, "p", "c", 0); return err },
		func() error { _, err := c.GetCommitFileContent(ctx, "p", "c", "f"); return err },
		func() error { _, err := c.CherryPickCommit(ctx, "p", "c", CherryPickInput{}); return err },
		func() error { _, err := c.ListDashboards(ctx, "p"); return err },
		func() error { _, err := c.GetDashboard(ctx, "p", "d"); return err },
		func() error { _, err := c.SetDefaultDashboard(ctx, "p", "d", false); return err },
		func() error { return c.DeleteDashboard(ctx, "p", "d") },
		func() error { _, err := c.ListProjectLabels(ctx, "p", false); return err },
		func() error { _, err := c.GetProjectLabel(ctx, "p", "l"); return err },
		func() error { _, err := c.CreateProjectLabel(ctx, "p", "l", nil); return err },
		func() error { _, err := c.SetProjectLabel(ctx, "p", "l", nil); return err },
		func() error { return c.DeleteProjectLabel(ctx, "p", "l") },
		func() error { _, err := c.ListProjectSubmitRequirements(ctx, "p", false); return err },
		func() error { _, err := c.GetProjectSubmitRequirement(ctx, "p", "s"); return err },
		func() error { _, err := c.CreateProjectSubmitRequirement(ctx, "p", "s", nil); return err },
		func() error { _, err := c.UpdateProjectSubmitRequirement(ctx, "p", "s", nil); return err },
		func() error { return c.DeleteProjectSubmitRequirement(ctx, "p", "s") },
	}
	for i, fn := range calls {
		if err := fn(); err == nil {
			t.Fatalf("call %d: expected error", i)
		}
	}
}

func TestListChildProjectsNilSlice(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/gc") {
			_, _ = w.Write([]byte("collecting garbage for \"All-Projects\":\n  done\n"))
			return
		}
		_, _ = w.Write([]byte(")]}'\nnull"))
	}))
	t.Cleanup(srv.Close)
	c := NewClientWith(srv.URL, "Basic x", nil)
	got, err := c.ListChildProjects(context.Background(), "All-Projects", false)
	if err != nil || got == nil || len(got) != 0 {
		t.Fatalf("got = %#v, err = %v", got, err)
	}
	gcOut, err := c.RunProjectGC(context.Background(), "All-Projects", false, true)
	outStr, _ := gcOut["output"].(string)
	if err != nil || !strings.Contains(outStr, "collecting garbage") {
		t.Fatalf("RunProjectGC plain text = %+v, err = %v", gcOut, err)
	}
}
