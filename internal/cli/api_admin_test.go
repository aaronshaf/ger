package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/iotest"

	"github.com/aaronshaf/ger/internal/apperr"
)

// adminAuthHeader is the Basic header for the username and password in writeAdminConfig.
const adminAuthHeader = "Basic dGVzdGVyOnNlY3JldA=="

type adminRoute struct {
	status int
	body   string
}

type adminReq struct {
	method, uri, body, contentType, auth string
}

type adminMock struct {
	routes  map[string]adminRoute
	failAll bool
	mu      sync.Mutex
	reqs    []adminReq
}

func (m *adminMock) serve(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	m.mu.Lock()
	m.reqs = append(m.reqs, adminReq{r.Method, r.URL.RequestURI(), string(b), r.Header.Get("Content-Type"), r.Header.Get("Authorization")})
	m.mu.Unlock()
	if m.failAll {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("boom"))
		return
	}
	rt, ok := m.routes[r.Method+" "+r.URL.Path]
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte("no route"))
		return
	}
	status := rt.status
	if status == 0 {
		status = http.StatusOK
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(rt.body))
}

func (m *adminMock) last(t *testing.T) adminReq {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.reqs) == 0 {
		t.Fatal("no request reached the mock server")
	}
	return m.reqs[len(m.reqs)-1]
}

func startAdminMock(t *testing.T, routes map[string]adminRoute, failAll bool) *adminMock {
	t.Helper()
	m := &adminMock{routes: routes, failAll: failAll}
	srv := httptest.NewServer(http.HandlerFunc(m.serve))
	t.Cleanup(srv.Close)
	writeAdminConfig(t, srv.URL)
	return m
}

func writeAdminConfig(t *testing.T, host string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GER_CONFIG_DIR", "")
	t.Setenv("NO_COLOR", "1")
	t.Setenv("GERRIT_HOST", "")
	t.Setenv("GERRIT_USERNAME", "")
	t.Setenv("GERRIT_PASSWORD", "")
	gerDir := filepath.Join(home, ".ger")
	if err := os.MkdirAll(gerDir, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := `{"host": "` + host + `", "username": "tester", "password": "secret"}`
	if err := os.WriteFile(filepath.Join(gerDir, "config.json"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
}

// runAdmin runs argv against a root that has the admin commands attached.
func runAdmin(t *testing.T, stdin io.Reader, workDir string, args ...string) cliResult {
	t.Helper()
	var out, errb bytes.Buffer
	env := &Env{Stdin: stdin, Stdout: &out, Stderr: &errb, WorkDir: workDir, Version: "test"}
	root := newRoot(env)
	root.SetArgs(args)
	root.SetOut(env.Stdout)
	root.SetErr(env.Stderr)
	cmd, err := root.ExecuteContextC(context.Background())
	code := apperr.ExitOK
	if err != nil {
		if _, ok := apperr.As(err); !ok {
			err = apperr.New(apperr.KindUsage, "%s", err.Error())
		}
		env.reportError(cmd, err)
		code = apperr.ExitCode(err)
	}
	return cliResult{stdout: out.String(), stderr: errb.String(), code: code}
}

func wellFormedXML(t *testing.T, doc string) {
	t.Helper()
	dec := xml.NewDecoder(strings.NewReader(doc))
	for {
		_, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return
		}
		if err != nil {
			t.Fatalf("invalid XML: %v\n%s", err, doc)
		}
	}
}

const accessBody = `)]}'
{"p1":{"revision":"abc","is_owner":true,"can_add":true,
"inherits_from":{"id":"All-Projects","name":"All-Projects"},
"local":{"refs/heads/*":{"permissions":{
  "read":{"rules":{"g1":{"action":"ALLOW","force":true}}},
  "push":{"label":"Code-Review","exclusive":true,"rules":{"g1":{"action":"ALLOW","min":-2,"max":2},"g2":{"action":"DENY"}}}}}},
"groups":{"g1":{"id":"g1","name":"Registered Users"}}}}`

type adminCase struct {
	cmd   string
	args  []string
	route string
	body  string
	human string
}

func adminCases() []adminCase {
	return []adminCase{
		{"access", []string{"--project", "p1"}, "GET /a/access/", accessBody, "Registered Users"},
		{"config info", nil, "GET /a/config/server/info", `{"gerrit":{"all_projects_name":"All-Projects"}}`, "All-Projects"},
		{"config version", nil, "GET /a/config/server/version", ")]}'\n\"3.10.0\"", "3.10.0"},
		{"config summary", []string{"--jvm", "--gc"}, "GET /a/config/server/summary", `{"task_summary":{"total":1}}`, "task_summary"},
		{"config caches", nil, "GET /a/config/server/caches/", `{"accounts":{"name":"accounts","type":"MEM"}}`, "accounts"},
		{"config caches get", []string{"accounts"}, "GET /a/config/server/caches/accounts", `{"name":"accounts","type":"MEM","entries":{"mem":{"hit":1}}}`, "accounts"},
		{"config caches flush", []string{"accounts"}, "POST /a/config/server/caches/accounts/flush", "", "Flushed cache accounts"},
		{"config caches flush", []string{"--all"}, "POST /a/config/server/caches/", "", "Flushed all caches"},
		{"config tasks", nil, "GET /a/config/server/tasks/", `[{"id":"t1","command":"Index","delay":5,"project_name":"p","start_time":"now"}]`, "t1"},
		{"config tasks get", []string{"t1"}, "GET /a/config/server/tasks/t1", `{"id":"t1","command":"Index"}`, "Index"},
		{"config tasks delete", []string{"t1"}, "DELETE /a/config/server/tasks/t1", "", "Deleted task t1"},
		{"config top-menus", nil, "GET /a/config/server/top-menus", `[{"name":"Docs","items":[{"name":"Guide","url":"https://example.com/g"}]}]`, "Guide"},
		{"config capabilities", nil, "GET /a/config/server/capabilities", `{"createProject":{}}`, "createProject"},
		{"config check-consistency", []string{"--accounts", "--fix"}, "POST /a/config/server/check.consistency", `{"problems":[{"status":"ERROR","message":"bad account"}]}`, "bad account"},
		{"config reload", nil, "POST /a/config/server/reload", "", "Reloaded server configuration"},
		{"config index-changes", []string{"1"}, "POST /a/config/server/index.changes", "", "Reindexed 1 change"},
		{"plugins", nil, "GET /a/plugins/", `{"p1":{"version":"1.0","status":"ENABLED"}}`, "p1"},
		{"plugins list", nil, "GET /a/plugins/", `{"p1":{"version":"1.0","status":"ENABLED"}}`, "p1"},
		{"plugins status", []string{"p1"}, "GET /a/plugins/p1/gerrit~status", `{"id":"p1","status":"ENABLED"}`, "ENABLED"},
		{"plugins enable", []string{"p1"}, "POST /a/plugins/p1/gerrit~enable", `{"id":"p1","status":"ENABLED"}`, "Enabled plugin p1"},
		{"plugins disable", []string{"p1"}, "POST /a/plugins/p1/gerrit~disable", `{"id":"p1","status":"DISABLED"}`, "Disabled plugin p1"},
		{"plugins reload", []string{"p1"}, "POST /a/plugins/p1/gerrit~reload", `{"id":"p1","status":"ENABLED"}`, "Reloaded plugin p1"},
	}
}

func adminRoutes() map[string]adminRoute {
	routes := map[string]adminRoute{}
	for _, c := range adminCases() {
		routes[c.route] = adminRoute{body: c.body}
	}
	return routes
}

func argv(c adminCase, extra ...string) []string {
	out := append(strings.Fields(c.cmd), c.args...)
	return append(out, extra...)
}

func TestAdminCommandsHumanJSONAndXML(t *testing.T) {
	for _, c := range adminCases() {
		t.Run(c.cmd+" "+strings.Join(c.args, " "), func(t *testing.T) {
			startAdminMock(t, adminRoutes(), false)

			human := runAdmin(t, nil, t.TempDir(), argv(c)...)
			human.wantCode(t, 0)
			human.wantOut(t, c.human)

			jsonRes := runAdmin(t, nil, t.TempDir(), argv(c, "--json")...)
			jsonRes.wantCode(t, 0)
			var payload map[string]any
			if err := json.Unmarshal([]byte(jsonRes.stdout), &payload); err != nil {
				t.Fatalf("invalid JSON: %v\n%s", err, jsonRes.stdout)
			}
			if payload["status"] != "success" {
				t.Errorf("status = %v", payload["status"])
			}

			xmlRes := runAdmin(t, nil, t.TempDir(), argv(c, "--xml")...)
			xmlRes.wantCode(t, 0)
			wellFormedXML(t, xmlRes.stdout)
			xmlRes.wantOut(t, "<?xml", "<status>success</status>")
		})
	}
}

func TestAdminCommandsReturnErrorOnServerFailure(t *testing.T) {
	for _, c := range adminCases() {
		t.Run(c.cmd+" "+strings.Join(c.args, " "), func(t *testing.T) {
			startAdminMock(t, nil, true)
			res := runAdmin(t, nil, t.TempDir(), argv(c)...)
			if res.code == 0 {
				t.Fatalf("exit code 0, want failure\nstdout:\n%s", res.stdout)
			}
			res.wantErr(t, "boom")
		})
	}
}

func TestAdminCommandsRejectJSONAndXMLTogether(t *testing.T) {
	for _, c := range adminCases() {
		t.Run(c.cmd+" "+strings.Join(c.args, " "), func(t *testing.T) {
			startAdminMock(t, adminRoutes(), false)
			res := runAdmin(t, nil, t.TempDir(), argv(c, "--json", "--xml")...)
			res.wantCode(t, apperr.ExitUsage)
			res.wantErr(t, "mutually exclusive")
		})
	}
}

func TestAdminCommandsFailWithoutConfig(t *testing.T) {
	for _, c := range adminCases() {
		t.Run(c.cmd+" "+strings.Join(c.args, " "), func(t *testing.T) {
			writeAdminConfig(t, "http://127.0.0.1:1")
			if err := os.Remove(filepath.Join(os.Getenv("HOME"), ".ger", "config.json")); err != nil {
				t.Fatal(err)
			}
			res := runAdmin(t, nil, t.TempDir(), argv(c)...)
			if res.code == 0 {
				t.Fatalf("exit code 0, want failure\nstdout:\n%s", res.stdout)
			}
		})
	}
}

func TestAccessRequiresProject(t *testing.T) {
	startAdminMock(t, adminRoutes(), false)
	res := runAdmin(t, nil, t.TempDir(), "access")
	res.wantCode(t, apperr.ExitUsage)
	res.wantErr(t, "--project")
}

func TestAccessHumanOutputShowsSectionsAndRules(t *testing.T) {
	startAdminMock(t, map[string]adminRoute{"GET /a/access/": {body: accessBody}}, false)
	res := runAdmin(t, nil, t.TempDir(), "access", "-p", "p1", "-p", "p2")
	res.wantCode(t, 0)
	res.wantOut(t,
		"p1\n",
		"owner: yes  upload: no  add: yes",
		"revision: abc",
		"inherits from: All-Projects",
		"refs/heads/*",
		"read ALLOW Registered Users",
		"push ALLOW Registered Users [-2..2]",
		"push DENY g2",
	)
}

func TestAccessRequestsEachProject(t *testing.T) {
	m := startAdminMock(t, map[string]adminRoute{"GET /a/access/": {body: "{}"}}, false)
	res := runAdmin(t, nil, t.TempDir(), "access", "--project", "p1", "--project", "p2")
	res.wantCode(t, 0)
	if got := m.last(t).uri; got != "/a/access/?project=p1&project=p2" {
		t.Errorf("URI = %s", got)
	}
}

func TestAccessEmptyResult(t *testing.T) {
	startAdminMock(t, map[string]adminRoute{"GET /a/access/": {body: "{}"}}, false)
	res := runAdmin(t, nil, t.TempDir(), "access", "--project", "p1")
	res.wantCode(t, 0)
	res.wantOut(t, "No access information found")

	js := runAdmin(t, nil, t.TempDir(), "access", "--project", "p1", "--json")
	js.wantCode(t, 0)
	js.wantOut(t, `"projects": []`)
}

func TestAccessXMLUsesEntryForRefNames(t *testing.T) {
	startAdminMock(t, map[string]adminRoute{"GET /a/access/": {body: accessBody}}, false)
	res := runAdmin(t, nil, t.TempDir(), "access", "--project", "p1", "--xml")
	res.wantCode(t, 0)
	wellFormedXML(t, res.stdout)
	res.wantOut(t, `<entry key="refs/heads/*">`, "<access_result>")
}

func TestConfigSummaryPassesFlags(t *testing.T) {
	m := startAdminMock(t, map[string]adminRoute{"GET /a/config/server/summary": {body: "{}"}}, false)
	res := runAdmin(t, nil, t.TempDir(), "config", "summary", "--jvm", "--gc")
	res.wantCode(t, 0)
	if got := m.last(t).uri; got != "/a/config/server/summary?gc=true&jvm=true" {
		t.Errorf("URI = %s", got)
	}
}

func TestConfigSummaryXMLUsesCDATAForMultiline(t *testing.T) {
	startAdminMock(t, map[string]adminRoute{"GET /a/config/server/summary": {body: `{"note":"line one\nline two"}`}}, false)
	res := runAdmin(t, nil, t.TempDir(), "config", "summary", "--xml")
	res.wantCode(t, 0)
	wellFormedXML(t, res.stdout)
	res.wantOut(t, "<note><![CDATA[line one\nline two]]></note>")
}

func TestConfigCachesListEmptyIsArray(t *testing.T) {
	startAdminMock(t, map[string]adminRoute{"GET /a/config/server/caches/": {body: "{}"}}, false)
	js := runAdmin(t, nil, t.TempDir(), "config", "caches", "--json")
	js.wantCode(t, 0)
	js.wantOut(t, `"caches": []`)

	xr := runAdmin(t, nil, t.TempDir(), "config", "caches", "--xml")
	xr.wantCode(t, 0)
	wellFormedXML(t, xr.stdout)
	xr.wantOut(t, "<caches />")
}

func TestConfigCacheFlushUsageErrors(t *testing.T) {
	startAdminMock(t, adminRoutes(), false)
	noArgs := runAdmin(t, nil, t.TempDir(), "config", "caches", "flush")
	noArgs.wantCode(t, apperr.ExitUsage)
	noArgs.wantErr(t, "Provide a cache name or --all")

	both := runAdmin(t, nil, t.TempDir(), "config", "caches", "flush", "accounts", "--all")
	both.wantCode(t, apperr.ExitUsage)
	both.wantErr(t, "not both")
}

func TestConfigCheckConsistencyRequiresCheck(t *testing.T) {
	startAdminMock(t, adminRoutes(), false)
	res := runAdmin(t, nil, t.TempDir(), "config", "check-consistency")
	res.wantCode(t, apperr.ExitUsage)
	res.wantErr(t, "Select at least one")
}

func TestConfigCheckConsistencyNoProblems(t *testing.T) {
	m := startAdminMock(t, map[string]adminRoute{"POST /a/config/server/check.consistency": {body: "{}"}}, false)
	res := runAdmin(t, nil, t.TempDir(), "config", "check-consistency", "--changes", "--external-ids")
	res.wantCode(t, 0)
	res.wantOut(t, "No consistency problems found")
	if !strings.Contains(m.last(t).body, `"check_changes":{}`) || !strings.Contains(m.last(t).body, `"check_account_external_ids":{}`) {
		t.Errorf("body = %s", m.last(t).body)
	}

	js := runAdmin(t, nil, t.TempDir(), "config", "check-consistency", "--changes", "--json")
	js.wantCode(t, 0)
	js.wantOut(t, `"problems": []`)
}

func TestConfigIndexChangesExtractsChangeNumbers(t *testing.T) {
	m := startAdminMock(t, map[string]adminRoute{"POST /a/config/server/index.changes": {body: ""}}, false)
	res := runAdmin(t, nil, t.TempDir(), "config", "index-changes", "https://gerrit.example/c/proj/+/12345", "67")
	res.wantCode(t, 0)
	if got := m.last(t).body; got != `{"changes":["12345","67"]}` {
		t.Errorf("body = %s", got)
	}
}

func TestConfigIndexChangesRequiresArgument(t *testing.T) {
	startAdminMock(t, adminRoutes(), false)
	res := runAdmin(t, nil, t.TempDir(), "config", "index-changes")
	if res.code == 0 {
		t.Fatal("expected failure without change arguments")
	}
}

func TestConfigTaskDeleteMethod(t *testing.T) {
	m := startAdminMock(t, map[string]adminRoute{"DELETE /a/config/server/tasks/t9": {}}, false)
	res := runAdmin(t, nil, t.TempDir(), "config", "tasks", "delete", "t9", "--json")
	res.wantCode(t, 0)
	if got := m.last(t).method; got != http.MethodDelete {
		t.Errorf("method = %s", got)
	}
}

func TestPluginsListPassesFilters(t *testing.T) {
	m := startAdminMock(t, map[string]adminRoute{"GET /a/plugins/": {body: "{}"}}, false)
	res := runAdmin(t, nil, t.TempDir(), "plugins", "--all", "-p", "pre", "-s", "sub", "-r", "re.*", "-n", "5", "-S", "10")
	res.wantCode(t, 0)
	if got := m.last(t).uri; got != "/a/plugins/?S=10&all=true&n=5&p=pre&r=re.%2A&s=sub" {
		t.Errorf("URI = %s", got)
	}
}

func TestPluginsListHumanOutput(t *testing.T) {
	startAdminMock(t, map[string]adminRoute{"GET /a/plugins/": {body: `{"zeta":{"version":"2"},"alpha":{"id":"alpha","version":"1","status":"ENABLED"}}`}}, false)
	res := runAdmin(t, nil, t.TempDir(), "plugins")
	res.wantCode(t, 0)
	res.wantOut(t, "alpha", "zeta")
	if strings.Index(res.stdout, "alpha") > strings.Index(res.stdout, "zeta") {
		t.Errorf("plugins not sorted by ID:\n%s", res.stdout)
	}
}

func TestPluginsWrongArgCount(t *testing.T) {
	startAdminMock(t, adminRoutes(), false)
	res := runAdmin(t, nil, t.TempDir(), "plugins", "enable")
	if res.code == 0 {
		t.Fatal("expected failure without plugin id")
	}
}

func TestConfigCapabilitiesNullRendersNull(t *testing.T) {
	startAdminMock(t, map[string]adminRoute{"GET /a/config/server/capabilities": {body: "null"}}, false)
	res := runAdmin(t, nil, t.TempDir(), "config", "capabilities", "--xml")
	res.wantCode(t, 0)
	wellFormedXML(t, res.stdout)
	res.wantOut(t, "<capabilities />")
}

func TestAPIDefaultGetPrettyPrintsAndStripsXSSI(t *testing.T) {
	m := startAdminMock(t, map[string]adminRoute{"GET /a/accounts/self": {body: ")]}'\n{\"name\":\"Tester\",\"_account_id\":1}"}}, false)
	res := runAdmin(t, nil, t.TempDir(), "api", "accounts/self")
	res.wantCode(t, 0)
	res.wantOut(t, `"name": "Tester"`)
	res.noOut(t, ")]}'")
	req := m.last(t)
	if req.uri != "/a/accounts/self" || req.auth != adminAuthHeader {
		t.Errorf("request = %+v", req)
	}
}

func TestAPIMethodArgumentAndInlineData(t *testing.T) {
	m := startAdminMock(t, map[string]adminRoute{"POST /a/changes/1/x": {}}, false)
	res := runAdmin(t, nil, t.TempDir(), "api", "post", "/a/changes/1/x", "-d", `{"a":1}`)
	res.wantCode(t, 0)
	req := m.last(t)
	if req.method != http.MethodPost || req.body != `{"a":1}` || req.contentType != "application/json" {
		t.Errorf("request = %+v", req)
	}
}

func TestAPIDashXMethodWithContentTypeOverride(t *testing.T) {
	m := startAdminMock(t, map[string]adminRoute{"PUT /a/x": {}}, false)
	res := runAdmin(t, nil, t.TempDir(), "api", "-X", "PUT", "/a/x", "-d", "hello", "--content-type", "text/plain")
	res.wantCode(t, 0)
	req := m.last(t)
	if req.method != http.MethodPut || req.body != "hello" || req.contentType != "text/plain" {
		t.Errorf("request = %+v", req)
	}
}

func TestAPISupportsEveryMethod(t *testing.T) {
	for _, method := range []string{"GET", "POST", "PUT", "DELETE", "HEAD", "PATCH"} {
		t.Run(method, func(t *testing.T) {
			m := startAdminMock(t, map[string]adminRoute{method + " /a/x": {}}, false)
			res := runAdmin(t, nil, t.TempDir(), "api", method, "/a/x")
			res.wantCode(t, 0)
			if got := m.last(t).method; got != method {
				t.Errorf("method = %s", got)
			}
		})
	}
}

func TestAPIDataFromFileRelativeAndAbsolute(t *testing.T) {
	m := startAdminMock(t, map[string]adminRoute{"PUT /a/x": {}}, false)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "body.json"), []byte(`{"rel":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	res := runAdmin(t, nil, dir, "api", "-X", "PUT", "/a/x", "-d", "@body.json")
	res.wantCode(t, 0)
	if got := m.last(t).body; got != `{"rel":true}` {
		t.Errorf("relative file body = %s", got)
	}

	abs := filepath.Join(t.TempDir(), "abs.json")
	if err := os.WriteFile(abs, []byte(`{"abs":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	res = runAdmin(t, nil, "", "api", "-X", "PUT", "/a/x", "-d", "@"+abs)
	res.wantCode(t, 0)
	if got := m.last(t).body; got != `{"abs":true}` {
		t.Errorf("absolute file body = %s", got)
	}
}

func TestAPIDataFromStdin(t *testing.T) {
	m := startAdminMock(t, map[string]adminRoute{"POST /a/x": {}}, false)
	res := runAdmin(t, strings.NewReader(`{"piped":1}`), t.TempDir(), "api", "POST", "/a/x", "-d", "@-")
	res.wantCode(t, 0)
	if got := m.last(t).body; got != `{"piped":1}` {
		t.Errorf("body = %s", got)
	}
}

func TestAPIDataFromStdinNeedsPipedInput(t *testing.T) {
	startAdminMock(t, adminRoutes(), false)
	res := runAdmin(t, nil, t.TempDir(), "api", "POST", "/a/x", "-d", "@-")
	res.wantCode(t, apperr.ExitUsage)
	res.wantErr(t, "piped on stdin")
}

func TestAPIDataFromStdinReadErrorFails(t *testing.T) {
	startAdminMock(t, adminRoutes(), false)
	res := runAdmin(t, iotest.ErrReader(errors.New("pipe broke")), t.TempDir(), "api", "POST", "/a/x", "-d", "@-")
	res.wantCode(t, apperr.ExitInternal)
	res.wantErr(t, "Failed to read stdin")
}

func TestAPIDataFromMissingFileFails(t *testing.T) {
	startAdminMock(t, adminRoutes(), false)
	res := runAdmin(t, nil, t.TempDir(), "api", "POST", "/a/x", "-d", "@does-not-exist.json")
	res.wantCode(t, apperr.ExitUsage)
	res.wantErr(t, "Failed to read --data file")
}

func TestAPIQueryFlagsAppendToPath(t *testing.T) {
	m := startAdminMock(t, map[string]adminRoute{"GET /a/changes/": {body: "[]"}}, false)
	res := runAdmin(t, nil, t.TempDir(), "api", "/a/changes/?q=status:open", "-q", "o=LABELS", "-q", "n=2")
	res.wantCode(t, 0)
	if got := m.last(t).uri; got != "/a/changes/?q=status:open&n=2&o=LABELS" {
		t.Errorf("URI = %s", got)
	}
}

func TestAPIQueryFlagWithoutPathSeparator(t *testing.T) {
	m := startAdminMock(t, map[string]adminRoute{"GET /a/changes/": {body: "[]"}}, false)
	res := runAdmin(t, nil, t.TempDir(), "api", "/a/changes/", "-q", "x=1", "-q", "x=2")
	res.wantCode(t, 0)
	if got := m.last(t).uri; got != "/a/changes/?x=1&x=2" {
		t.Errorf("URI = %s", got)
	}
}

func TestAPIRawKeepsXSSIAndSkipsPrettyPrint(t *testing.T) {
	startAdminMock(t, map[string]adminRoute{"GET /a/x": {body: ")]}'\n{\"a\":1}"}}, false)
	res := runAdmin(t, nil, t.TempDir(), "api", "/a/x", "--raw")
	res.wantCode(t, 0)
	if res.stdout != ")]}'\n{\"a\":1}" {
		t.Errorf("stdout = %q", res.stdout)
	}
}

func TestAPIHumanPrintsPlainText(t *testing.T) {
	startAdminMock(t, map[string]adminRoute{"GET /a/x": {body: "  plain text body \n"}}, false)
	res := runAdmin(t, nil, t.TempDir(), "api", "/a/x")
	res.wantCode(t, 0)
	if res.stdout != "plain text body\n" {
		t.Errorf("stdout = %q", res.stdout)
	}
}

func TestAPIHumanEmptyBodyPrintsNothing(t *testing.T) {
	startAdminMock(t, map[string]adminRoute{"DELETE /a/x": {}}, false)
	res := runAdmin(t, nil, t.TempDir(), "api", "DELETE", "/a/x")
	res.wantCode(t, 0)
	if res.stdout != "" {
		t.Errorf("stdout = %q, want empty", res.stdout)
	}
}

func TestAPIRawEmptyBodyPrintsNothing(t *testing.T) {
	startAdminMock(t, map[string]adminRoute{"DELETE /a/x": {}}, false)
	res := runAdmin(t, nil, t.TempDir(), "api", "DELETE", "/a/x", "--raw")
	res.wantCode(t, 0)
	if res.stdout != "" {
		t.Errorf("stdout = %q, want empty", res.stdout)
	}
}

func TestAPIJSONEnvelopeParsesJSONAndKeepsText(t *testing.T) {
	startAdminMock(t, map[string]adminRoute{
		"GET /a/json":  {body: ")]}'\n{\"count\":12345678901234567890}"},
		"GET /a/text":  {body: "plain"},
		"GET /a/empty": {body: ""},
		"GET /a/raw":   {body: ")]}'\n{}"},
	}, false)

	res := runAdmin(t, nil, t.TempDir(), "api", "/a/json", "--json")
	res.wantCode(t, 0)
	if !strings.Contains(res.stdout, `"count": 12345678901234567890`) {
		t.Errorf("JSON response lost number precision:\n%s", res.stdout)
	}

	res = runAdmin(t, nil, t.TempDir(), "api", "/a/text", "--json")
	res.wantCode(t, 0)
	res.wantOut(t, `"response": "plain"`)

	res = runAdmin(t, nil, t.TempDir(), "api", "/a/empty", "--json")
	res.wantCode(t, 0)
	res.wantOut(t, `"response": ""`)

	res = runAdmin(t, nil, t.TempDir(), "api", "/a/raw", "--json", "--raw")
	res.wantCode(t, 0)
	res.wantOut(t, `"response": ")]}'`)
}

func TestAPIXMLWrapsResponseInCDATA(t *testing.T) {
	startAdminMock(t, map[string]adminRoute{"GET /a/x": {body: ")]}'\n{\"a\":1}"}, "GET /a/empty": {}}, false)
	res := runAdmin(t, nil, t.TempDir(), "api", "/a/x", "--xml")
	res.wantCode(t, 0)
	wellFormedXML(t, res.stdout)
	res.wantOut(t, "<api_result>", "<method>GET</method>", "<path>/a/x</path>", "<![CDATA[{\n")

	empty := runAdmin(t, nil, t.TempDir(), "api", "/a/empty", "--xml")
	empty.wantCode(t, 0)
	wellFormedXML(t, empty.stdout)
	empty.wantOut(t, "<response></response>")
}

func TestAPIAnonymousSkipsPrefixAndAuth(t *testing.T) {
	m := startAdminMock(t, map[string]adminRoute{"GET /config/server/info": {body: "{}"}}, false)
	res := runAdmin(t, nil, t.TempDir(), "api", "--anonymous", "/config/server/info")
	res.wantCode(t, 0)
	req := m.last(t)
	if req.uri != "/config/server/info" || req.auth != "" {
		t.Errorf("request = %+v", req)
	}
}

func TestAPIUsageErrors(t *testing.T) {
	startAdminMock(t, adminRoutes(), false)
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"unsupported method", []string{"TRACE", "/a/x"}, "Unsupported HTTP method"},
		{"method flag and argument", []string{"-X", "PUT", "POST", "/a/x"}, "not both"},
		{"empty path", []string{" "}, "Path is required"},
		{"query without equals", []string{"/a/x", "-q", "novalue"}, "key=value"},
		{"query with empty key", []string{"/a/x", "-q", "=v"}, "key=value"},
		{"json and xml", []string{"/a/x", "--json", "--xml"}, "mutually exclusive"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := runAdmin(t, nil, t.TempDir(), append([]string{"api"}, tc.args...)...)
			if res.code != apperr.ExitUsage {
				t.Fatalf("exit code = %d, want %d\nstderr:\n%s", res.code, apperr.ExitUsage, res.stderr)
			}
			res.wantErr(t, tc.want)
		})
	}
}

func TestAPIReturnsServerErrors(t *testing.T) {
	startAdminMock(t, nil, true)
	res := runAdmin(t, nil, t.TempDir(), "api", "/a/x")
	if res.code == 0 {
		t.Fatal("expected failure")
	}
	res.wantErr(t, "boom")
}

func TestAPIFailsWithoutConfig(t *testing.T) {
	writeAdminConfig(t, "http://127.0.0.1:1")
	if err := os.Remove(filepath.Join(os.Getenv("HOME"), ".ger", "config.json")); err != nil {
		t.Fatal(err)
	}
	res := runAdmin(t, nil, t.TempDir(), "api", "/a/x")
	if res.code == 0 {
		t.Fatal("expected failure without config")
	}
}

func TestWriteXMLNodeShapes(t *testing.T) {
	var sb strings.Builder
	writeXMLNode(&sb, "root", map[string]any{
		"status":   "success",
		"nothing":  nil,
		"empty":    map[string]any{},
		"list":     []any{},
		"items":    []any{"a", true},
		"text":     "line\none",
		"num":      json.Number("12"),
		"bad key":  "x",
		"1digit":   "y",
		"ok-name":  "z",
		"a&b<tag>": "esc",
	}, "")
	out := sb.String()
	wellFormedXML(t, out)
	for _, want := range []string{
		`<status>success</status>`,
		`<nothing />`,
		`<empty />`,
		`<list />`,
		`<item>a</item>`,
		`<item>true</item>`,
		`<text><![CDATA[line` + "\n" + `one]]></text>`,
		`<num>12</num>`,
		`<entry key="bad key">x</entry>`,
		`<entry key="1digit">y</entry>`,
		`<ok-name>z</ok-name>`,
		`<entry key="a&amp;b&lt;tag&gt;">esc</entry>`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Index(out, "<status>") > strings.Index(out, "<nothing") {
		t.Errorf("status should come first:\n%s", out)
	}
}

func TestWriteXMLDocRejectsUnencodablePayload(t *testing.T) {
	var out, errb bytes.Buffer
	env := &Env{Stdout: &out, Stderr: &errb}
	err := writeXMLDoc(env, "x", map[string]any{"c": make(chan int)})
	if err == nil {
		t.Fatal("expected encode error")
	}
	if out.Len() != 0 {
		t.Errorf("wrote output on error: %q", out.String())
	}
}

func TestIsXMLName(t *testing.T) {
	cases := map[string]bool{"status": true, "_x": true, "a-b.c1": true, "": false, "1x": false, "a b": false, "-x": false}
	for in, want := range cases {
		if got := isXMLName(in); got != want {
			t.Errorf("isXMLName(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestAPIResponseHelpersRawMode(t *testing.T) {
	if got := apiText(" x ", true); got != " x " {
		t.Errorf("apiText raw = %q", got)
	}
	if got := apiText(`{"a": 1}`, false); got != "{\n  \"a\": 1\n}" {
		t.Errorf("apiText pretty = %q", got)
	}
	if got := apiResponseValue(" raw ", true); got != " raw " {
		t.Errorf("apiResponseValue raw = %v", got)
	}
	if got := apiResponseValue("[1,2]", false); got == nil {
		t.Errorf("apiResponseValue array = nil")
	}
}

func TestAPIPathWithQueryNoQueriesReturnsPath(t *testing.T) {
	got, err := apiPathWithQuery("/a/x", nil)
	if err != nil || got != "/a/x" {
		t.Errorf("got %q, %v", got, err)
	}
}

func TestReadAPIBodyUnsetReturnsNil(t *testing.T) {
	env := &Env{}
	got, err := readAPIBody(context.Background(), env, "", false)
	if err != nil || got != nil {
		t.Errorf("got %v, %v", got, err)
	}
}

func TestSortedKeysStatusFirst(t *testing.T) {
	got := sortedKeysStatusFirst(map[string]any{"zeta": 1, "status": "ok", "alpha": 2})
	if strings.Join(got, ",") != "status,alpha,zeta" {
		t.Errorf("keys = %v", got)
	}
}

func TestAdminHelpers(t *testing.T) {
	if pastTense("enable") != "Enabled" || pastTense("disable") != "Disabled" || pastTense("reload") != "Reloaded" {
		t.Error("pastTense mismatch")
	}
	if yesNo(true) != "yes" || yesNo(false) != "no" {
		t.Error("yesNo mismatch")
	}
}
