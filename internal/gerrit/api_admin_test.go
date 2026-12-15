package gerrit

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"testing"
)

type recordedReq struct {
	Method string
	URI    string
	Body   string
	Auth   string
}

type fixedServer struct {
	mu   sync.Mutex
	reqs []recordedReq
}

func (f *fixedServer) last(t *testing.T) recordedReq {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.reqs) == 0 {
		t.Fatal("no request recorded")
	}
	return f.reqs[len(f.reqs)-1]
}

func newAdminClient(t *testing.T, status int, body string) (*Client, *fixedServer) {
	t.Helper()
	fs := &fixedServer{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		fs.mu.Lock()
		fs.reqs = append(fs.reqs, recordedReq{Method: r.Method, URI: r.URL.RequestURI(), Body: string(b), Auth: r.Header.Get("Authorization")})
		fs.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return NewClientWith(srv.URL, "Basic dGVzdDp0ZXN0", nil), fs
}

type adminCase struct {
	name   string
	method string
	uri    string
	body   string // expected request body, empty to skip the check
	resp   string // response body for the happy path
	call   func(c *Client) error
}

func adminCases() []adminCase {
	ctx := context.Background()
	return []adminCase{
		{name: "ListAccessRights", method: "GET", uri: "/a/access/?project=p1&project=p2", resp: "{}",
			call: func(c *Client) error { _, err := c.ListAccessRights(ctx, []string{"p1", "p2"}); return err }},
		{name: "GetServerInfo", method: "GET", uri: "/a/config/server/info", resp: "{}",
			call: func(c *Client) error { _, err := c.GetServerInfo(ctx); return err }},
		{name: "GetServerSummary", method: "GET", uri: "/a/config/server/summary?gc=true&jvm=true", resp: `{"task_summary":{"total":1}}`,
			call: func(c *Client) error { _, err := c.GetServerSummary(ctx, true, true); return err }},
		{name: "ListCaches", method: "GET", uri: "/a/config/server/caches/", resp: "{}",
			call: func(c *Client) error { _, err := c.ListCaches(ctx); return err }},
		{name: "GetCache", method: "GET", uri: "/a/config/server/caches/accounts", resp: "{}",
			call: func(c *Client) error { _, err := c.GetCache(ctx, "accounts"); return err }},
		{name: "FlushCache", method: "POST", uri: "/a/config/server/caches/accounts/flush",
			call: func(c *Client) error { return c.FlushCache(ctx, "accounts") }},
		{name: "FlushAllCaches", method: "POST", uri: "/a/config/server/caches/", body: `{"operation":"FLUSH_ALL"}`,
			call: func(c *Client) error { return c.FlushAllCaches(ctx) }},
		{name: "ListTasks", method: "GET", uri: "/a/config/server/tasks/", resp: "[]",
			call: func(c *Client) error { _, err := c.ListTasks(ctx); return err }},
		{name: "GetTask", method: "GET", uri: "/a/config/server/tasks/t1", resp: "{}",
			call: func(c *Client) error { _, err := c.GetTask(ctx, "t1"); return err }},
		{name: "DeleteTask", method: "DELETE", uri: "/a/config/server/tasks/t1",
			call: func(c *Client) error { return c.DeleteTask(ctx, "t1") }},
		{name: "GetTopMenus", method: "GET", uri: "/a/config/server/top-menus", resp: "[]",
			call: func(c *Client) error { _, err := c.GetTopMenus(ctx); return err }},
		{name: "ListCapabilities", method: "GET", uri: "/a/config/server/capabilities", resp: "{}",
			call: func(c *Client) error { _, err := c.ListCapabilities(ctx); return err }},
		{name: "CheckServerConsistency", method: "POST", uri: "/a/config/server/check.consistency",
			body: `{"check_accounts":{},"check_changes":{"fix":true}}`, resp: "{}",
			call: func(c *Client) error {
				_, err := c.CheckServerConsistency(ctx, ConsistencyCheckInput{CheckAccounts: true, CheckChanges: true, Fix: true})
				return err
			}},
		{name: "ReloadServerConfig", method: "POST", uri: "/a/config/server/reload",
			call: func(c *Client) error { return c.ReloadServerConfig(ctx) }},
		{name: "IndexServerChanges", method: "POST", uri: "/a/config/server/index.changes", body: `{"changes":["1","2"]}`,
			call: func(c *Client) error { return c.IndexServerChanges(ctx, []string{"1", "2"}) }},
		{name: "ListPlugins", method: "GET", uri: "/a/plugins/?S=10&all=true&n=5&p=pre&r=re&s=sub", resp: "{}",
			call: func(c *Client) error {
				_, err := c.ListPlugins(ctx, true, "pre", "sub", "re", 5, 10)
				return err
			}},
		{name: "GetPluginStatus", method: "GET", uri: "/a/plugins/my-plugin/gerrit~status", resp: "{}",
			call: func(c *Client) error { _, err := c.GetPluginStatus(ctx, "my-plugin"); return err }},
		{name: "EnablePlugin", method: "POST", uri: "/a/plugins/my-plugin/gerrit~enable", resp: "{}",
			call: func(c *Client) error { _, err := c.EnablePlugin(ctx, "my-plugin"); return err }},
		{name: "DisablePlugin", method: "POST", uri: "/a/plugins/my-plugin/gerrit~disable", resp: "{}",
			call: func(c *Client) error { _, err := c.DisablePlugin(ctx, "my-plugin"); return err }},
		{name: "ReloadPlugin", method: "POST", uri: "/a/plugins/my-plugin/gerrit~reload", resp: "{}",
			call: func(c *Client) error { _, err := c.ReloadPlugin(ctx, "my-plugin"); return err }},
	}
}

func TestAdminClientMethodsSendExpectedRequests(t *testing.T) {
	for _, tc := range adminCases() {
		t.Run(tc.name, func(t *testing.T) {
			c, fs := newAdminClient(t, http.StatusOK, tc.resp)
			if err := tc.call(c); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			got := fs.last(t)
			if got.Method != tc.method || got.URI != tc.uri {
				t.Fatalf("request = %s %s, want %s %s", got.Method, got.URI, tc.method, tc.uri)
			}
			if got.Auth != "Basic dGVzdDp0ZXN0" {
				t.Errorf("Authorization = %q, want basic auth header", got.Auth)
			}
			if tc.body != "" && got.Body != tc.body {
				t.Errorf("body = %s, want %s", got.Body, tc.body)
			}
		})
	}
}

func TestAdminClientMethodsReturnErrorOnServerFailure(t *testing.T) {
	for _, tc := range adminCases() {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := newAdminClient(t, http.StatusInternalServerError, "boom")
			if err := tc.call(c); err == nil {
				t.Fatal("expected error for HTTP 500")
			}
		})
	}
}

func TestListAccessRightsDecodesSections(t *testing.T) {
	body := ")]}'\n" + `{"p1":{"revision":"abc","is_owner":true,"can_add":true,
		"inherits_from":{"id":"All-Projects","name":"All-Projects"},
		"local":{"refs/heads/*":{"permissions":{"read":{"rules":{"g1":{"action":"ALLOW","force":true}}},
		"push":{"label":"Code-Review","exclusive":true,"rules":{"g2":{"action":"ALLOW","min":-2,"max":2}}}}}},
		"groups":{"g1":{"id":"g1","name":"Anonymous Users"}}}}`
	c, _ := newAdminClient(t, http.StatusOK, body)
	got, err := c.ListAccessRights(context.Background(), []string{"p1"})
	if err != nil {
		t.Fatal(err)
	}
	p1, ok := got["p1"]
	if !ok {
		t.Fatalf("missing project p1 in %v", got)
	}
	if p1.Revision != "abc" || !p1.IsOwner || !p1.CanAdd || p1.CanUpload || p1.ConfigVisible {
		t.Errorf("flags = %+v", p1)
	}
	if p1.InheritsFrom == nil || p1.InheritsFrom.Name != "All-Projects" {
		t.Errorf("inherits_from = %+v", p1.InheritsFrom)
	}
	read := p1.Local["refs/heads/*"].Permissions["read"]
	if read.Rules["g1"].Action != "ALLOW" || !read.Rules["g1"].Force {
		t.Errorf("read rule = %+v", read.Rules["g1"])
	}
	push := p1.Local["refs/heads/*"].Permissions["push"]
	if push.Label != "Code-Review" || !push.Exclusive || push.Rules["g2"].Min != -2 || push.Rules["g2"].Max != 2 {
		t.Errorf("push permission = %+v", push)
	}
	if p1.Groups["g1"].Name != "Anonymous Users" {
		t.Errorf("groups = %+v", p1.Groups)
	}
}

func TestListAccessRightsEmptyBodyReturnsEmptyMap(t *testing.T) {
	c, _ := newAdminClient(t, http.StatusOK, "")
	got, err := c.ListAccessRights(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || len(got) != 0 {
		t.Errorf("got %v, want non-nil empty map", got)
	}
}

func TestGetServerInfoEmptyBodyReturnsEmptyMap(t *testing.T) {
	c, _ := newAdminClient(t, http.StatusOK, "")
	got, err := c.GetServerInfo(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || len(got) != 0 {
		t.Errorf("got %v, want non-nil empty map", got)
	}
}

func TestGetServerInfoReturnsObject(t *testing.T) {
	c, _ := newAdminClient(t, http.StatusOK, `{"gerrit":{"all_projects_name":"All-Projects"}}`)
	got, err := c.GetServerInfo(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	gerritInfo, ok := got["gerrit"].(map[string]any)
	if !ok || gerritInfo["all_projects_name"] != "All-Projects" {
		t.Errorf("got %v", got)
	}
}

func TestGetServerSummaryTrimsXSSIAndDecodesJSON(t *testing.T) {
	c, _ := newAdminClient(t, http.StatusOK, ")]}'\n{\"task_summary\":{\"total\":1}}\n")
	got, err := c.GetServerSummary(context.Background(), false, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := got["task_summary"]; !ok {
		t.Errorf("summary = %#v", got)
	}
}

func TestGetServerSummaryOmitsFlagsWhenFalse(t *testing.T) {
	c, fs := newAdminClient(t, http.StatusOK, `{}`)
	if _, err := c.GetServerSummary(context.Background(), false, false); err != nil {
		t.Fatal(err)
	}
	if got := fs.last(t).URI; got != "/a/config/server/summary" {
		t.Errorf("URI = %s", got)
	}
}

func TestDoRawAPIRejectsPathTraversal(t *testing.T) {
	c, _ := newAdminClient(t, http.StatusOK, `{}`)
	if _, err := c.DoRawAPI(context.Background(), http.MethodGet, "/../../other-service", "", nil, true); err == nil {
		t.Fatal("expected path traversal rejection")
	}
}

func TestListCachesSortsAndFillsNames(t *testing.T) {
	body := `{"projects":{"type":"MEM"},"accounts":{"name":"acct","type":"DISK"}}`
	c, _ := newAdminClient(t, http.StatusOK, body)
	got, err := c.ListCaches(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, ci := range got {
		names = append(names, ci.Name)
	}
	if want := []string{"acct", "projects"}; !reflect.DeepEqual(names, want) {
		t.Errorf("names = %v, want %v", names, want)
	}
}

func TestListTasksEmptyBodyReturnsEmptySlice(t *testing.T) {
	c, _ := newAdminClient(t, http.StatusOK, "")
	got, err := c.ListTasks(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || len(got) != 0 {
		t.Errorf("got %v, want non-nil empty slice", got)
	}
}

func TestGetTaskDecodesFields(t *testing.T) {
	c, _ := newAdminClient(t, http.StatusOK, `{"id":"t1","start_time":"2026-01-01","delay":5,"command":"Index","project_name":"p"}`)
	got, err := c.GetTask(context.Background(), "t1")
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != "t1" || got.Delay != 5 || got.Command != "Index" || got.ProjectName != "p" || got.StartTime != "2026-01-01" {
		t.Errorf("task = %+v", got)
	}
}

func TestGetTopMenusEmptyBodyReturnsEmptySlice(t *testing.T) {
	c, _ := newAdminClient(t, http.StatusOK, "")
	got, err := c.GetTopMenus(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || len(got) != 0 {
		t.Errorf("got %v, want non-nil empty slice", got)
	}
}

func TestGetTopMenusDecodesItems(t *testing.T) {
	c, _ := newAdminClient(t, http.StatusOK, `[{"name":"Docs","items":[{"name":"Guide","url":"https://x","target":"_blank"}]}]`)
	got, err := c.GetTopMenus(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || len(got[0].Items) != 1 || got[0].Items[0].Target != "_blank" {
		t.Errorf("menus = %+v", got)
	}
}

func TestListCapabilitiesReturnsDecodedValue(t *testing.T) {
	c, _ := newAdminClient(t, http.StatusOK, `{"createProject":{}}`)
	got, err := c.ListCapabilities(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	m, ok := got.(map[string]any)
	if !ok || m["createProject"] == nil {
		t.Errorf("capabilities = %#v", got)
	}
}

func TestCheckServerConsistencyDecodesNestedProblems(t *testing.T) {
	body := `{"check_accounts_result":{"problems":[{"status":"ERROR","message":"bad account"}]},"check_account_external_ids_result":{"problems":[{"status":"WARNING","message":"dup extid"}]},"check_changes_result":{"problems":[{"status":"FIXED","message":"repaired change"}]}}`
	c, fs := newAdminClient(t, http.StatusOK, body)
	got, err := c.CheckServerConsistency(context.Background(), ConsistencyCheckInput{
		CheckAccounts:           true,
		CheckAccountExternalIDs: true,
		CheckChanges:            true,
		Fix:                     true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Problems) != 3 || got.Problems[0].Message != "bad account" || got.Problems[1].Message != "dup extid" || got.Problems[2].Message != "repaired change" {
		t.Errorf("problems = %+v", got.Problems)
	}
	var sent map[string]any
	if err := json.Unmarshal([]byte(fs.last(t).Body), &sent); err != nil {
		t.Fatal(err)
	}
	if _, ok := sent["check_accounts"].(map[string]any); !ok {
		t.Errorf("check_accounts should be JSON object, got %#v", sent["check_accounts"])
	}
	if _, ok := sent["check_account_external_ids"].(map[string]any); !ok {
		t.Errorf("check_account_external_ids should be JSON object, got %#v", sent["check_account_external_ids"])
	}
	cc, ok := sent["check_changes"].(map[string]any)
	if !ok || cc["fix"] != true {
		t.Errorf("check_changes should be object with fix:true, got %#v", sent["check_changes"])
	}
}

func TestCheckServerConsistencyNoProblemsIsNonNil(t *testing.T) {
	c, _ := newAdminClient(t, http.StatusOK, `{}`)
	got, err := c.CheckServerConsistency(context.Background(), ConsistencyCheckInput{})
	if err != nil {
		t.Fatal(err)
	}
	if got.Problems == nil || len(got.Problems) != 0 {
		t.Errorf("problems = %#v, want non-nil empty slice", got.Problems)
	}
}

func TestIndexServerChangesNilSendsEmptyArray(t *testing.T) {
	c, fs := newAdminClient(t, http.StatusOK, "")
	if err := c.IndexServerChanges(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if got := fs.last(t).Body; got != `{"changes":[]}` {
		t.Errorf("body = %s", got)
	}
}

func TestListPluginsSortsAndFillsIDs(t *testing.T) {
	body := `{"zeta":{"version":"1.0"},"alpha":{"id":"alpha","status":"ENABLED"}}`
	c, _ := newAdminClient(t, http.StatusOK, body)
	got, err := c.ListPlugins(context.Background(), false, "", "", "", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != "alpha" || got[1].ID != "zeta" || got[1].Version != "1.0" {
		t.Errorf("plugins = %+v", got)
	}
}

func TestListPluginsOmitsEmptyFilters(t *testing.T) {
	c, fs := newAdminClient(t, http.StatusOK, "{}")
	if _, err := c.ListPlugins(context.Background(), false, "", "", "", 0, 0); err != nil {
		t.Fatal(err)
	}
	if got := fs.last(t).URI; got != "/a/plugins/" {
		t.Errorf("URI = %s", got)
	}
}

func TestPluginIDIsPathEscaped(t *testing.T) {
	c, fs := newAdminClient(t, http.StatusOK, "{}")
	if _, err := c.GetPluginStatus(context.Background(), "a b"); err != nil {
		t.Fatal(err)
	}
	if got := fs.last(t).URI; got != "/a/plugins/a%20b/gerrit~status" {
		t.Errorf("URI = %s", got)
	}
}

func TestCacheAndTaskIDsArePathEscaped(t *testing.T) {
	c, fs := newAdminClient(t, http.StatusOK, "{}")
	if _, err := c.GetCache(context.Background(), "a b"); err != nil {
		t.Fatal(err)
	}
	if got := fs.last(t).URI; got != "/a/config/server/caches/a%20b" {
		t.Errorf("cache URI = %s", got)
	}
	if err := c.DeleteTask(context.Background(), "x y"); err != nil {
		t.Fatal(err)
	}
	if got := fs.last(t).URI; got != "/a/config/server/tasks/x%20y" {
		t.Errorf("task URI = %s", got)
	}
}
