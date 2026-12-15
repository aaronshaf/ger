package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/aaronshaf/ger/internal/gerrit"
)

func setupProjectsAdminTest(t *testing.T) (func(args ...string) cliResult, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(")]}'\n"))
		switch {
		case strings.Contains(r.URL.Path, "/description"):
			_ = json.NewEncoder(w).Encode("desc")
		case strings.Contains(r.URL.Path, "/branches/") && strings.Contains(r.URL.Path, "/content"):
			_, _ = w.Write([]byte("Ym9keQ=="))
		case strings.Contains(r.URL.Path, "/branches/"):
			_ = json.NewEncoder(w).Encode([]map[string]any{{"ref": "refs/heads/main", "revision": "abc"}})
		case strings.Contains(r.URL.Path, "/commits/"):
			_ = json.NewEncoder(w).Encode(map[string]any{"commit": "abc", "subject": "subj"})
		case strings.Contains(r.URL.Path, "/projects/") && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "id1", "name": "demo-repo"})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		}
	}))
	t.Cleanup(srv.Close)

	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GER_CONFIG_DIR", "")
	cfgDir := filepath.Join(home, ".ger")
	_ = os.MkdirAll(cfgDir, 0o700)
	cfg := map[string]string{
		"host":     srv.URL,
		"username": "user",
		"password": "pass",
	}
	b, _ := json.Marshal(cfg)
	_ = os.WriteFile(filepath.Join(cfgDir, "config.json"), b, 0o600)

	run := func(args ...string) cliResult {
		var out, errb bytes.Buffer
		env := &Env{
			Stdout: &out,
			Stderr: &errb,
			Sleep:  func(context.Context, time.Duration) error { return nil },
		}
		root := &cobra.Command{Use: "ger", SilenceUsage: true, SilenceErrors: true}
		projects := newProjectsCmd(env)
		attachProjectsAdminCmds(projects, env)
		root.AddCommand(projects)
		root.SetOut(&out)
		root.SetErr(&errb)
		root.SetArgs(append([]string{"projects"}, args...))
		err := root.Execute()
		code := 0
		if err != nil {
			code = 1
		}
		return cliResult{stdout: out.String(), stderr: errb.String(), code: code}
	}
	return run, srv
}

func TestProjectsAdminCLIPrimaryPaths(t *testing.T) {
	run, _ := setupProjectsAdminTest(t)

	r := run("get", "demo-repo", "--json")
	if r.code != 0 {
		t.Fatalf("get json: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	r.wantOut(t, `"status": "success"`, `"project"`)

	r = run("description", "demo-repo", "--xml")
	r.wantCode(t, 0)
	r.wantOut(t, "<project_description_result>", "desc")

	r = run("branches", "list", "demo-repo", "--json")
	r.wantCode(t, 0)
	r.wantOut(t, `"branches":`, "refs/heads/main")

	r = run("commits", "get", "demo-repo", "deadbeef", "--json")
	r.wantCode(t, 0)
	r.wantOut(t, `"commit_info"`)

	r = run("branches", "cat", "demo-repo", "main", "README.md")
	r.wantCode(t, 0)
	r.wantOut(t, "body")
}

func TestProjectsAdminFormatFlags(t *testing.T) {
	run, _ := setupProjectsAdminTest(t)
	r := run("get", "demo-repo", "--json", "--xml")
	if r.code == 0 {
		t.Fatal("expected format flag error")
	}
}

func TestProjectsAdminUsageValidation(t *testing.T) {
	run, _ := setupProjectsAdminTest(t)
	r := run("branches", "create", "demo-repo", "feature")
	if r.code == 0 {
		t.Fatal("expected missing --revision error")
	}
	r = run("labels", "create", "demo-repo", "L1")
	if r.code == 0 {
		t.Fatal("expected missing --input error")
	}
}

func TestProjectsAdminEmptyListsJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(")]}'\n[]"))
	}))
	t.Cleanup(srv.Close)
	home := t.TempDir()
	cfgDir := filepath.Join(home, ".ger")
	_ = os.MkdirAll(cfgDir, 0o700)
	cfg, _ := json.Marshal(map[string]string{"host": srv.URL, "username": "u", "password": "p"})
	_ = os.WriteFile(filepath.Join(cfgDir, "config.json"), cfg, 0o600)
	t.Setenv("HOME", home)
	t.Setenv("GER_CONFIG_DIR", "")

	var out bytes.Buffer
	env := &Env{Stdout: &out, Stderr: &bytes.Buffer{}}
	root := &cobra.Command{Use: "ger", SilenceUsage: true, SilenceErrors: true}
	projects := newProjectsCmd(env)
	attachProjectsAdminCmds(projects, env)
	root.AddCommand(projects)
	root.SetOut(&out)
	root.SetArgs([]string{"projects", "labels", "list", "demo", "--json"})
	_ = root.Execute()
	if !strings.Contains(out.String(), `"labels": []`) {
		t.Fatalf("expected empty array: %s", out.String())
	}
}

func TestProjectsAdminInvalidConfig(t *testing.T) {
	home := t.TempDir()
	cfgDir := filepath.Join(home, ".ger")
	_ = os.MkdirAll(cfgDir, 0o700)
	_ = os.WriteFile(filepath.Join(cfgDir, "config.json"), []byte(`invalid`), 0o600)
	t.Setenv("HOME", home)
	t.Setenv("GER_CONFIG_DIR", "")
	t.Setenv("GERRIT_HOST", "")
	t.Setenv("GERRIT_USERNAME", "")
	t.Setenv("GERRIT_PASSWORD", "")

	try := func(args ...string) {
		t.Helper()
		var out, errb bytes.Buffer
		env := &Env{Stdout: &out, Stderr: &errb}
		root := &cobra.Command{Use: "ger", SilenceUsage: true, SilenceErrors: true}
		projects := newProjectsCmd(env)
		attachProjectsAdminCmds(projects, env)
		root.AddCommand(projects)
		root.SetOut(&out)
		root.SetErr(&errb)
		root.SetArgs(append([]string{"projects"}, args...))
		if err := root.Execute(); err == nil {
			t.Fatalf("expected config error for %v", args)
		}
	}
	all := [][]string{
		{"get", "p"}, {"create", "p"}, {"description", "p"}, {"parent", "p"}, {"head", "p"},
		{"config", "p"}, {"children", "p"}, {"access", "p"}, {"gc", "p"}, {"index", "p"},
		{"ban", "p", "c"}, {"stats", "p"},
		{"branches", "list", "p"}, {"branches", "get", "p", "b"}, {"branches", "create", "p", "b", "--revision", "H"},
		{"branches", "delete", "p", "b"}, {"branches", "reflog", "p", "b"}, {"branches", "cat", "p", "b", "f"},
		{"branches", "mergeable", "p", "b", "--source", "s"},
		{"tags", "list", "p"}, {"tags", "get", "p", "t"}, {"tags", "create", "p", "t", "--revision", "H"},
		{"tags", "delete", "p", "t"}, {"commits", "get", "p", "c"}, {"commits", "cherry-pick", "p", "c", "--branch", "b"},
		{"dashboards", "list", "p"}, {"dashboards", "get", "p", "d"}, {"dashboards", "set-default", "p", "d"}, {"dashboards", "delete", "p", "d"},
		{"labels", "list", "p"}, {"labels", "get", "p", "l"}, {"labels", "create", "p", "l", "--input", `{"x":1}`},
		{"labels", "set", "p", "l", "--input", `{"x":1}`}, {"labels", "delete", "p", "l"},
		{"submit-requirements", "list", "p"}, {"submit-requirements", "get", "p", "s"},
		{"submit-requirements", "create", "p", "s", "--input", `{"n":"s"}`}, {"submit-requirements", "set", "p", "s", "--input", `{"n":"s"}`},
		{"submit-requirements", "delete", "p", "s"},
		{"commits", "in", "p", "c"}, {"commits", "files", "p", "c"}, {"commits", "cat", "p", "c", "f"},
		{"index", "p", "--async"}, {"access", "p", "--set-json", `{"add":{}}`},
	}
	for _, args := range all {
		try(args...)
	}
}

func TestProjectsAdminFormatFlagConflicts(t *testing.T) {
	run := newProjectsAdminRunner(t)
	bases := [][]string{
		{"get", "demo"}, {"create", "demo"}, {"description", "demo"}, {"parent", "demo"}, {"head", "demo"},
		{"config", "demo"}, {"children", "demo"}, {"access", "demo"}, {"gc", "demo"}, {"index", "demo"},
		{"ban", "demo", "abc"}, {"stats", "demo"},
		{"branches", "list", "demo"}, {"branches", "get", "demo", "main"}, {"branches", "delete", "demo", "gone"},
		{"branches", "reflog", "demo", "main"}, {"branches", "cat", "demo", "main", "f"}, {"branches", "mergeable", "demo", "main", "--source", "x"},
		{"tags", "list", "demo"}, {"tags", "get", "demo", "v1"}, {"tags", "delete", "demo", "gone"},
		{"commits", "get", "demo", "dead"}, {"commits", "files", "demo", "dead"}, {"commits", "cat", "demo", "dead", "f"},
		{"commits", "cherry-pick", "demo", "dead", "--branch", "refs/heads/main"},
		{"dashboards", "list", "demo"}, {"dashboards", "get", "demo", "d1"}, {"dashboards", "delete", "demo", "d1"},
		{"labels", "list", "demo"}, {"labels", "get", "demo", "CR"}, {"labels", "delete", "demo", "CR"},
		{"submit-requirements", "list", "demo"}, {"submit-requirements", "get", "demo", "sr"}, {"submit-requirements", "delete", "demo", "sr"},
	}
	for _, args := range bases {
		full := append(append([]string{}, args...), "--json", "--xml")
		if r := run(full...); r.code == 0 {
			t.Fatalf("expected format error for %v", full)
		}
	}
}

func TestAttachProjectsAdminCmdsRegistersCommands(t *testing.T) {
	env := &Env{Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}
	projects := newProjectsCmd(env)
	attachProjectsAdminCmds(projects, env)
	names := map[string]bool{}
	for _, c := range projects.Commands() {
		names[c.Name()] = true
	}
	for _, want := range []string{"get", "create", "branches", "tags", "commits", "dashboards", "labels", "submit-requirements"} {
		if !names[want] {
			t.Fatalf("missing subcommand %q, have %v", want, names)
		}
	}
}

func TestReadJSONFlagErrors(t *testing.T) {
	if _, err := readJSONFlag(""); err == nil {
		t.Fatal("expected empty error")
	}
	if _, err := readJSONFlag("not-json"); err == nil {
		t.Fatal("expected parse error")
	}
}

func TestProjectsCLIHelpers(t *testing.T) {
	env := &Env{Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}
	var buf bytes.Buffer
	env.Stdout = &buf
	projectsSuccessJSON(env, map[string]any{"items": []any{}})
	if !strings.Contains(buf.String(), `"items": []`) {
		t.Fatalf("json: %s", buf.String())
	}
	buf.Reset()
	projectsSuccessXML(env, "tag", func() {
		env.println("  <x/>")
	})
	if !strings.Contains(buf.String(), "<tag>") {
		t.Fatalf("xml: %s", buf.String())
	}
	writeJSONArrayXML(env, "  ", "list", []map[string]any{})
	writeJSONArrayXML(env, "  ", "list", []map[string]any{{"k": "v", "n": float64(1), "b": true, "arr": []any{map[string]any{"x": "y"}}}})
	writeMapXML(env, "    ", map[string]any{"name": "demo", "refs/heads/*": map[string]any{"+1": "ok", " 0": "none", "a&b": "amp"}})
	if buf.Len() == 0 {
		t.Fatal("expected xml helper output")
	}
	_ = projectInfoMaps([]gerrit.ProjectInfo{{ID: "1", Name: "n", Parent: "p", State: "ACTIVE", Description: "d"}})
	_ = branchMaps([]gerrit.BranchInfo{{Ref: "r", Revision: "v", CanDelete: true}})
	_ = tagMaps([]gerrit.TagInfo{{Ref: "r", Revision: "v", Message: "m"}})
}

func TestProjectsAdminBroadCoverage(t *testing.T) {
	run := newProjectsAdminRunner(t)

	cases := []struct {
		args []string
		want []string
	}{
		{[]string{"get", "demo", "--json"}, []string{`"status": "success"`}},
		{[]string{"get", "demo", "--xml"}, []string{"<project_get_result>", "demo"}},
		{[]string{"get", "demo"}, []string{"demo"}},
		{[]string{"create", "new", "--empty-commit", "--json"}, []string{`"project"`}},
		{[]string{"description", "demo"}, []string{"desc"}},
		{[]string{"description", "demo", "newdesc", "--xml"}, []string{"<project_description_result>"}},
		{[]string{"parent", "demo", "--json"}, []string{`"parent"`}},
		{[]string{"parent", "demo", "All-Projects"}, []string{"All-Projects"}},
		{[]string{"head", "demo"}, []string{"refs/"}},
		{[]string{"head", "demo", "refs/heads/main", "--json"}, []string{`"head"`}},
		{[]string{"config", "demo", "--json"}, []string{`"config"`}},
		{[]string{"config", "demo", "--set-json", `{"x":1}`, "--xml"}, []string{"<project_config_result>"}},
		{[]string{"children", "demo", "--recursive", "--json"}, []string{`"projects"`}},
		{[]string{"access", "demo", "--json"}, []string{`"access"`}},
		{[]string{"access", "demo", "--set-json", `{"add":{}}`, "--json"}, []string{`"access"`}},
		{[]string{"access", "demo", "--check-account", "1", "--ref", "refs/heads/main", "--permission", "read", "--xml"}, []string{"<check>"}},
		{[]string{"gc", "demo", "--aggressive"}, []string{"packed"}},
		{[]string{"index", "demo", "--json"}, []string{`"indexed": true`}},
		{[]string{"index", "demo", "--async"}, []string{"Indexing"}},
		{[]string{"index", "demo", "--changes"}, []string{"Indexing"}},
		{[]string{"ban", "demo", "abc", "def", "--reason", "bad", "--json"}, []string{`"result"`}},
		{[]string{"stats", "demo", "--xml"}, []string{"<project_stats_result>"}},
		{[]string{"branches", "list", "demo", "--limit", "1", "--json"}, []string{`"branches"`}},
		{[]string{"branches", "get", "demo", "main", "--xml"}, []string{"<project_branch_result>"}},
		{[]string{"branches", "create", "demo", "b", "--revision", "HEAD", "--json"}, []string{`"branch"`}},
		{[]string{"branches", "delete", "demo", "b", "--json"}, []string{`"deleted": true`}},
		{[]string{"branches", "reflog", "demo", "main", "--xml"}, []string{"<entries>"}},
		{[]string{"branches", "cat", "demo", "main", "f", "--json"}, []string{`"content"`}},
		{[]string{"branches", "mergeable", "demo", "main", "--source", "refs/heads/other", "--json"}, []string{`"mergeable"`}},
		{[]string{"tags", "list", "demo", "--json"}, []string{`"tags"`}},
		{[]string{"tags", "get", "demo", "v1", "--xml"}, []string{"<project_tag_result>"}},
		{[]string{"tags", "create", "demo", "v2", "--revision", "HEAD", "-m", "msg"}, []string{"Created"}},
		{[]string{"tags", "delete", "demo", "v2", "--json"}, []string{`"deleted": true`}},
		{[]string{"commits", "get", "demo", "dead", "--xml"}, []string{"<project_commit_result>"}},
		{[]string{"commits", "in", "demo", "dead", "--json"}, []string{`"included_in"`}},
		{[]string{"commits", "files", "demo", "dead", "--xml"}, []string{"<files>"}},
		{[]string{"commits", "cat", "demo", "dead", "README.md"}, []string{"body"}},
		{[]string{"commits", "cherry-pick", "demo", "dead", "--branch", "refs/heads/main", "-m", "m", "--json"}, []string{`"change"`}},
		{[]string{"dashboards", "list", "demo", "--json"}, []string{`"dashboards"`}},
		{[]string{"dashboards", "get", "demo", "d1", "--xml"}, []string{"<dashboard>"}},
		{[]string{"dashboards", "set-default", "demo", "d1", "--json"}, []string{`"dashboard"`}},
		{[]string{"dashboards", "delete", "demo", "d1"}, []string{"Deleted"}},
		{[]string{"labels", "list", "demo", "--inherited", "--json"}, []string{`"labels"`}},
		{[]string{"labels", "get", "demo", "CR", "--xml"}, []string{"<label>"}},
		{[]string{"labels", "create", "demo", "Foo", "--input", `{"x":1}`, "--json"}, []string{`"label"`}},
		{[]string{"labels", "set", "demo", "Foo", "--input", `{"x":2}`}, []string{`"ok"`}},
		{[]string{"labels", "delete", "demo", "Foo", "--json"}, []string{`"deleted": true`}},
		{[]string{"submit-requirements", "list", "demo", "--json"}, []string{`"submit_requirements"`}},
		{[]string{"submit-requirements", "get", "demo", "sr", "--xml"}, []string{"<submit_requirement>"}},
		{[]string{"submit-requirements", "create", "demo", "sr", "--input", `{"name":"sr"}`, "--json"}, []string{`"submit_requirement"`}},
		{[]string{"submit-requirements", "set", "demo", "sr", "--input", `{"name":"sr"}`}, []string{`"ok"`}},
		{[]string{"submit-requirements", "delete", "demo", "sr", "--json"}, []string{`"deleted": true`}},
	}
	for _, tc := range cases {
		r := run(tc.args...)
		if r.code != 0 {
			t.Fatalf("projects %v: code %d\nstdout:%s\nstderr:%s", tc.args, r.code, r.stdout, r.stderr)
		}
		for _, w := range tc.want {
			if !strings.Contains(r.stdout, w) {
				t.Errorf("projects %v: missing %q in\n%s", tc.args, w, r.stdout)
			}
		}
	}
}

func TestProjectsAdminHumanAndErrorPaths(t *testing.T) {
	run := newProjectsAdminRunner(t)
	r := run("children", "demo")
	r.wantCode(t, 0)
	r.wantOut(t, "child")
	r = run("branches", "list", "demo")
	r.wantOut(t, "refs/heads/main")
	r = run("tags", "list", "demo")
	r.wantOut(t, "refs/tags/v1")
	r = run("dashboards", "list", "demo")
	r.wantOut(t, "d1")
	r = run("commits", "files", "demo", "dead")
	r.wantOut(t, "README.md")
	r = run("stats", "demo")
	r.wantOut(t, "count")
	r = run("access", "demo")
	r.wantOut(t, "local")
	r = run("config", "demo")
	r.wantOut(t, "description")
	r = run("gc", "demo", "--json")
	r.wantOut(t, `"packed"`)
	r = run("index", "demo", "--xml")
	r.wantOut(t, "<indexed>true</indexed>")
	r = run("create", "x", "--description", "d", "--parent", "All-Projects")
	r.wantOut(t, "Created")
	r = run("commits", "cherry-pick", "demo", "dead", "--branch", "refs/heads/main")
	r.wantOut(t, "Change 7")
	r = run("labels", "list", "demo")
	r.wantOut(t, "CR")
	r = run("submit-requirements", "list", "demo")
	r.wantOut(t, "sr")
	r = run("branches", "mergeable", "demo", "main", "--source", "refs/heads/x", "--strategy", "ours", "--xml")
	r.wantOut(t, "<mergeable>")

	errRun := newProjectsAdminRunnerWithHandler(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	})
	r = errRun("get", "demo", "--json")
	if r.code == 0 {
		t.Fatal("expected server error exit")
	}
	r = errRun("branches", "mergeable", "demo", "main", "--source", "refs/heads/x")
	if r.code == 0 {
		t.Fatal("expected mergeable error")
	}
}

func newProjectsAdminRunnerWithHandler(t *testing.T, h http.HandlerFunc) func(args ...string) cliResult {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	home := t.TempDir()
	cfgDir := filepath.Join(home, ".ger")
	_ = os.MkdirAll(cfgDir, 0o700)
	cfg, _ := json.Marshal(map[string]string{"host": srv.URL, "username": "u", "password": "p"})
	_ = os.WriteFile(filepath.Join(cfgDir, "config.json"), cfg, 0o600)
	t.Setenv("HOME", home)
	t.Setenv("GER_CONFIG_DIR", "")
	return func(args ...string) cliResult {
		var out, errb bytes.Buffer
		env := &Env{Stdout: &out, Stderr: &errb}
		root := &cobra.Command{Use: "ger", SilenceUsage: true, SilenceErrors: true}
		projects := newProjectsCmd(env)
		attachProjectsAdminCmds(projects, env)
		root.AddCommand(projects)
		root.SetOut(&out)
		root.SetErr(&errb)
		root.SetArgs(append([]string{"projects"}, args...))
		err := root.Execute()
		code := 0
		if err != nil {
			code = 1
		}
		return cliResult{stdout: out.String(), stderr: errb.String(), code: code}
	}
}

func TestProjectsAdminCoverageGaps(t *testing.T) {
	run := newProjectsAdminRunner(t)
	more := [][]string{
		{"branches", "get", "demo", "main"},
		{"branches", "create", "demo", "b2", "--revision", "HEAD"},
		{"branches", "delete", "demo", "b2", "--xml"},
		{"branches", "cat", "demo", "main", "f", "--xml"},
		{"tags", "get", "demo", "v1"},
		{"tags", "create", "demo", "v3", "--revision", "HEAD"},
		{"tags", "delete", "demo", "v3", "--xml"},
		{"commits", "get", "demo", "dead", "--json"},
		{"commits", "cat", "demo", "dead", "f", "--json"},
		{"branches", "reflog", "demo", "main", "--json"},
		{"branches", "cat", "demo", "main", "f"},
		{"branches", "delete", "demo", "gone"},
		{"tags", "delete", "demo", "gone"},
		{"commits", "in", "demo", "dead", "--xml"},
		{"dashboards", "delete", "demo", "d1", "--json"},
		{"labels", "delete", "demo", "Foo", "--xml"},
		{"submit-requirements", "delete", "demo", "sr", "--xml"},
		{"ban", "demo", "abc", "--json"},
		{"stats", "demo", "--json"},
		{"gc", "demo", "--xml"},
		{"parent", "demo", "--xml"},
		{"head", "demo", "--json"},
		{"description", "demo", "--json"},
		{"create", "x2", "--permissions-only", "--xml"},
		{"branches", "create", "demo", "bx", "--revision", "HEAD", "--xml"},
		{"tags", "create", "demo", "vx", "--revision", "HEAD", "-m", "m", "--xml"},
		{"commits", "cherry-pick", "demo", "dead", "--branch", "refs/heads/main", "--xml"},
		{"commits", "get", "demo", "dead"},
		{"branches", "get", "demo", "main", "--json"},
		{"tags", "get", "demo", "v1", "--json"},
		{"dashboards", "set-default", "demo", "d1", "--xml"},
		{"labels", "create", "demo", "Z", "--input", `{"x":1}`, "--xml"},
		{"submit-requirements", "create", "demo", "Z", "--input", `{"n":"Z"}`, "--xml"},
	}
	for _, args := range more {
		r := run(args...)
		if r.code != 0 {
			t.Fatalf("%v: %s%s", args, r.stdout, r.stderr)
		}
	}

	var outBuf bytes.Buffer
	env := &Env{Stdout: &outBuf, Stderr: &bytes.Buffer{}}
	projectsSuccessJSON(env, nil)
	outBuf.Reset()
	writeMapXML(env, "  ", map[string]any{"nil": nil, "complex": map[string]any{"a": "b"}, "refs/heads/*": "star", "+1": "ok", " 0": "none", "a&b": "amp"})
	if dec := xml.NewDecoder(strings.NewReader("<root>\n" + outBuf.String() + "</root>")); dec != nil {
		for {
			if _, err := dec.Token(); err == io.EOF {
				break
			} else if err != nil {
				t.Fatalf("writeMapXML emitted invalid XML: %v\n%s", err, outBuf.String())
			}
		}
	}
	if _, err := readJSONFlag("null"); err == nil {
		t.Fatal("expected readJSONFlag to reject null")
	}
	if r := run("config", "demo", "--set-json", ""); r.code == 0 {
		t.Fatal("expected empty --set-json error")
	}
	if r := run("access", "demo", "--set-json", `{}`, "--check-account", "admin"); r.code == 0 {
		t.Fatal("expected --set-json + --check-account conflict")
	}
	emitMapResult(env, false, true, "t", "data", nil)
	emitMapResult(env, false, false, "t", "data", map[string]any{"k": "v"})
	emitListResult(env, false, false, "t", "items", []map[string]any{{"ref": "r"}, {"old_id": "1111111111", "new_id": "2222222222", "comment": "push"}, {"other": "val"}})

	home := t.TempDir()
	cfgDir := filepath.Join(home, ".ger")
	_ = os.MkdirAll(cfgDir, 0o700)
	_ = os.WriteFile(filepath.Join(cfgDir, "config.json"), []byte(`{}`), 0o600)
	t.Setenv("HOME", home)
	t.Setenv("GER_CONFIG_DIR", "")
	var out bytes.Buffer
	badEnv := &Env{Stdout: &out, Stderr: &bytes.Buffer{}}
	root := &cobra.Command{Use: "ger", SilenceUsage: true, SilenceErrors: true}
	projects := newProjectsCmd(badEnv)
	attachProjectsAdminCmds(projects, badEnv)
	root.AddCommand(projects)
	root.SetOut(&out)
	root.SetArgs([]string{"projects", "get", "demo"})
	_ = root.Execute()

	errRun := newProjectsAdminRunnerWithHandler(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "x", http.StatusNotFound)
	})
	errArgs := [][]string{
		{"get", "demo"}, {"create", "p"}, {"description", "p"}, {"parent", "p"}, {"head", "p"},
		{"config", "p"}, {"children", "p"}, {"access", "p"}, {"gc", "p"}, {"index", "p"},
		{"ban", "p", "c"}, {"stats", "p"},
		{"branches", "list", "p"}, {"branches", "get", "p", "b"}, {"branches", "create", "p", "b", "--revision", "H"},
		{"branches", "delete", "p", "b"}, {"branches", "reflog", "p", "b"}, {"branches", "cat", "p", "b", "f"},
		{"branches", "mergeable", "p", "b", "--source", "s"},
		{"tags", "list", "p"}, {"tags", "get", "p", "t"}, {"tags", "create", "p", "t", "--revision", "H"},
		{"tags", "delete", "p", "t"},
		{"commits", "get", "p", "c"}, {"commits", "in", "p", "c"}, {"commits", "files", "p", "c"},
		{"commits", "cat", "p", "c", "f"}, {"commits", "cherry-pick", "p", "c", "--branch", "b"},
		{"dashboards", "list", "p"}, {"dashboards", "get", "p", "d"}, {"dashboards", "set-default", "p", "d"},
		{"dashboards", "delete", "p", "d"},
		{"labels", "list", "p"}, {"labels", "get", "p", "l"}, {"labels", "create", "p", "l", "--input", `{}`},
		{"labels", "set", "p", "l", "--input", `{}`}, {"labels", "delete", "p", "l"},
		{"submit-requirements", "list", "p"}, {"submit-requirements", "get", "p", "s"},
		{"submit-requirements", "create", "p", "s", "--input", `{}`}, {"submit-requirements", "set", "p", "s", "--input", `{}`},
		{"submit-requirements", "delete", "p", "s"},
	}
	for _, args := range errArgs {
		if r := errRun(args...); r.code == 0 {
			t.Fatalf("expected error for %v", args)
		}
	}
	if r2 := run("branches", "list", "demo", "--json", "--xml"); r2.code == 0 {
		t.Fatal("expected format flag conflict")
	}
}

func newProjectsAdminRunner(t *testing.T) func(args ...string) cliResult {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(projectsAdminHandler))
	t.Cleanup(srv.Close)
	home := t.TempDir()
	cfgDir := filepath.Join(home, ".ger")
	_ = os.MkdirAll(cfgDir, 0o700)
	cfg, _ := json.Marshal(map[string]string{"host": srv.URL, "username": "u", "password": "p"})
	_ = os.WriteFile(filepath.Join(cfgDir, "config.json"), cfg, 0o600)
	t.Setenv("HOME", home)
	t.Setenv("GER_CONFIG_DIR", "")
	return func(args ...string) cliResult {
		var out, errb bytes.Buffer
		env := &Env{Stdout: &out, Stderr: &errb, Sleep: func(context.Context, time.Duration) error { return nil }}
		root := &cobra.Command{Use: "ger", SilenceUsage: true, SilenceErrors: true}
		projects := newProjectsCmd(env)
		attachProjectsAdminCmds(projects, env)
		root.AddCommand(projects)
		root.SetOut(&out)
		root.SetErr(&errb)
		root.SetArgs(append([]string{"projects"}, args...))
		err := root.Execute()
		code := 0
		if err != nil {
			code = 1
		}
		return cliResult{stdout: out.String(), stderr: errb.String(), code: code}
	}
}

func projectsAdminHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	p := r.URL.Path
	if strings.Contains(p, "/children/") {
		_, _ = w.Write([]byte(")]}'\n[{\"id\":\"c\",\"name\":\"child\"}]"))
		return
	}
	if strings.HasSuffix(p, "/gc") && r.Method == http.MethodPost {
		_, _ = w.Write([]byte(")]}'\n{\"packed\":1}"))
		return
	}
	if strings.HasSuffix(p, "/index") || strings.HasSuffix(p, "/index.changes") {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if strings.Contains(p, "/content") {
		_, _ = w.Write([]byte("Ym9keQ=="))
		return
	}
	if r.Method == http.MethodDelete && (strings.Contains(p, "/branches/") || strings.Contains(p, "/tags/") ||
		strings.Contains(p, "/dashboards/") || strings.Contains(p, "/labels/") ||
		strings.Contains(p, "/submit_requirements/")) {
		_, _ = w.Write([]byte(")]}'\n{}"))
		return
	}
	_, _ = w.Write([]byte(")]}'\n"))
	switch {
	case strings.HasSuffix(p, "/description"):
		if r.Method == http.MethodPut {
			_ = json.NewEncoder(w).Encode("newdesc")
		} else {
			_ = json.NewEncoder(w).Encode("desc")
		}
	case strings.HasSuffix(p, "/parent"):
		_ = json.NewEncoder(w).Encode("All-Projects")
	case strings.HasSuffix(p, "/HEAD"):
		_ = json.NewEncoder(w).Encode("refs/heads/main")
	case strings.HasSuffix(p, "/access"):
		_ = json.NewEncoder(w).Encode(map[string]any{"local": map[string]any{}})
	case strings.Contains(p, "/check.access"):
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok"})
	case strings.HasSuffix(p, "/ban"):
		_ = json.NewEncoder(w).Encode(map[string]any{"banned": 1})
	case strings.HasSuffix(p, "/statistics.git"):
		_ = json.NewEncoder(w).Encode(map[string]any{"count": 1})
	case strings.HasSuffix(p, "/branches/"):
		_ = json.NewEncoder(w).Encode([]map[string]any{{"ref": "refs/heads/main", "revision": "abc"}})
	case strings.Contains(p, "/branches/") && strings.Contains(p, "/reflog"):
		_ = json.NewEncoder(w).Encode([]map[string]any{{"old_id": "a"}})
	case strings.Contains(p, "/branches/") && strings.HasSuffix(p, "/mergeable"):
		_ = json.NewEncoder(w).Encode(map[string]any{"mergeable": true, "conflicts": []string{"a.go"}})
	case strings.Contains(p, "/branches/") && r.Method == http.MethodPut:
		_ = json.NewEncoder(w).Encode(map[string]any{"ref": "refs/heads/b", "revision": "abc"})
	case strings.Contains(p, "/branches/"):
		_ = json.NewEncoder(w).Encode(map[string]any{"ref": "refs/heads/main", "revision": "abc"})
	case strings.HasSuffix(p, "/tags/"):
		_ = json.NewEncoder(w).Encode([]map[string]any{{"ref": "refs/tags/v1", "revision": "abc"}})
	case strings.Contains(p, "/tags/") && r.Method == http.MethodPut:
		_ = json.NewEncoder(w).Encode(map[string]any{"ref": "refs/tags/v2", "revision": "abc"})
	case strings.Contains(p, "/tags/"):
		_ = json.NewEncoder(w).Encode(map[string]any{"ref": "refs/tags/v1", "revision": "abc"})
	case strings.Contains(p, "/files/") && !strings.Contains(p, "/content"):
		_ = json.NewEncoder(w).Encode(map[string]any{"README.md": map[string]any{"status": "M"}})
	case strings.HasSuffix(p, "/in"):
		_ = json.NewEncoder(w).Encode(map[string]any{"branches": []string{"refs/heads/main"}})
	case strings.Contains(p, "/cherrypick"):
		_ = json.NewEncoder(w).Encode(map[string]any{"_number": 7, "project": "demo"})
	case strings.Contains(p, "/commits/"):
		_ = json.NewEncoder(w).Encode(map[string]any{"commit": "dead", "subject": "subj", "message": "body"})
	case strings.HasSuffix(p, "/dashboards/"):
		_ = json.NewEncoder(w).Encode([]map[string]any{{"id": "d1", "title": "T"}})
	case strings.Contains(p, "/dashboards/"):
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "d1", "title": "T"})
	case strings.HasSuffix(p, "/labels/"):
		_ = json.NewEncoder(w).Encode([]map[string]any{{"name": "CR"}})
	case strings.Contains(p, "/labels/"):
		_ = json.NewEncoder(w).Encode(map[string]any{"name": "CR", "ok": true})
	case strings.HasSuffix(p, "/submit_requirements/"):
		_ = json.NewEncoder(w).Encode([]map[string]any{{"name": "sr"}})
	case strings.Contains(p, "/submit_requirements/"):
		_ = json.NewEncoder(w).Encode(map[string]any{"name": "sr", "ok": true})
	case strings.HasSuffix(p, "/config"):
		_ = json.NewEncoder(w).Encode(map[string]any{"description": "cfg"})
	case r.Method == http.MethodPut && strings.Count(p, "/") == 3:
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "id1", "name": "new"})
	default:
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "id1", "name": "demo"})
	}
}
