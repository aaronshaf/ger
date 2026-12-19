package mcp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const goodExtensions = `{"tools":[
 {"name":"gerrit_owner_status","description":"Owner status","path":"/changes/{change_id}/code_owners.status",
  "params":[{"name":"change_id","in":"path","required":true},{"name":"limit","type":"integer"},{"name":"all","type":"boolean"},
            {"name":"mode","enum":["a","b"],"description":"mode"}]},
 {"name":"gerrit_owner_path","description":"Owners for path","method":"get","path":"/projects/{project}/branches/{branch}/code_owners/{path*}",
  "params":[{"name":"project","in":"path","required":true},{"name":"branch","in":"path","required":true},{"name":"path","in":"path","required":true}]},
 {"name":"gerrit_plugin_post","description":"Post","method":"POST","path":"/plugins/x/run","body":true},
 {"name":"gerrit_plugin_delete","description":"Delete","method":"DELETE","path":"/plugins/x/{id}","params":[{"name":"id","in":"path","required":true}]}
]}`

func TestParseExtensionsAndBuild(t *testing.T) {
	exts, err := ParseExtensions([]byte(goodExtensions))
	if err != nil {
		t.Fatal(err)
	}
	if len(exts) != 4 || exts[1].Method != "GET" || exts[0].Params[1].Type != "integer" || exts[0].Params[0].In != "path" {
		t.Fatalf("exts = %+v", exts)
	}
	cases := []struct {
		tool string
		in   string
		want []string
		body string
	}{
		{"gerrit_owner_status", `{"change_id":"1~2","limit":5,"all":true,"mode":"a"}`,
			[]string{"api", "-q", "all=true", "-q", "limit=5", "-q", "mode=a", "--json", "--", "GET", "/changes/1~2/code_owners.status"}, ""},
		{"gerrit_owner_status", `{"change_id":"a/b","mode":null}`,
			[]string{"api", "--json", "--", "GET", "/changes/a%2Fb/code_owners.status"}, ""},
		{"gerrit_owner_path", `{"project":"p/q","branch":"refs/heads/main","path":"dir/my file.go"}`,
			[]string{"api", "--json", "--", "GET", "/projects/p%2Fq/branches/refs%2Fheads%2Fmain/code_owners/dir/my%20file.go"}, ""},
		{"gerrit_plugin_post", `{"body":"{\"a\":1}"}`,
			[]string{"api", "-d", "@-", "--json", "--", "POST", "/plugins/x/run"}, `{"a":1}`},
		{"gerrit_plugin_post", `{"body":7}`,
			[]string{"api", "--json", "--", "POST", "/plugins/x/run"}, ""},
		{"gerrit_plugin_delete", `{"id":"9"}`,
			[]string{"api", "--json", "--", "DELETE", "/plugins/x/9"}, ""},
	}
	for _, c := range cases {
		var def toolDef
		for _, e := range exts {
			if e.Name == c.tool {
				def = e.toolDef()
			}
		}
		args, stdin, err := def.build(json.RawMessage(c.in))
		if err != nil || !reflect.DeepEqual(args, c.want) || stdin != c.body {
			t.Fatalf("%s %s => %v %q %v, want %v %q", c.tool, c.in, args, stdin, err, c.want, c.body)
		}
	}

	bad := []struct{ tool, in, want string }{
		{"gerrit_owner_status", `{}`, "change_id is required"},
		{"gerrit_owner_status", `{"change_id":"1","limit":"x"}`, "limit must be an integer"},
		{"gerrit_owner_status", `{"change_id":"1","limit":1.5}`, "limit must be an integer"},
		{"gerrit_owner_status", `{"change_id":"1","all":"yes"}`, "all must be a boolean"},
		{"gerrit_owner_status", `{"change_id":5}`, "change_id must be a string"},
		{"gerrit_owner_status", `{"change_id":"1","mode":"z"}`, "mode must be one of a, b"},
		{"gerrit_owner_status", `[1]`, "cannot unmarshal"},
		{"gerrit_owner_path", `{"project":"p","branch":"b","path":"a/../b"}`, "'..' segments"},
	}
	for _, c := range bad {
		var def toolDef
		for _, e := range exts {
			if e.Name == c.tool {
				def = e.toolDef()
			}
		}
		if _, _, err := def.build(json.RawMessage(c.in)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%s %s err = %v, want %q", c.tool, c.in, err, c.want)
		}
	}

	if !exts[0].toolDef().spec.Annotations.ReadOnlyHint ||
		exts[2].toolDef().spec.Annotations.ReadOnlyHint || exts[2].toolDef().spec.Annotations.DestructiveHint ||
		!exts[3].toolDef().spec.Annotations.DestructiveHint {
		t.Fatal("annotations do not follow the HTTP method")
	}
	if got := exts[0].toolDef().spec.InputSchema.Required; !reflect.DeepEqual(got, []string{"change_id"}) {
		t.Fatalf("required = %v", got)
	}
	if _, ok := exts[2].toolDef().spec.InputSchema.Properties["body"]; !ok {
		t.Fatal("body property missing")
	}
}

func TestParseExtensionsValidation(t *testing.T) {
	tool := func(extra string) string {
		return `{"tools":[{"name":"gerrit_x","description":"d","path":"/x"` + extra + `}]}`
	}
	cases := map[string]string{
		"bad json":             `{`,
		"unknown field":        `{"tools":[],"extra":1}`,
		"bad name":             `{"tools":[{"name":"Bad","description":"d","path":"/x"}]}`,
		"builtin name":         `{"tools":[{"name":"gerrit_show","description":"d","path":"/x"}]}`,
		"duplicate name":       `{"tools":[{"name":"gerrit_x","description":"d","path":"/x"},{"name":"gerrit_x","description":"d","path":"/y"}]}`,
		"no description":       `{"tools":[{"name":"gerrit_x","path":"/x"}]}`,
		"bad method":           tool(`,"method":"PATCH"`),
		"relative path":        `{"tools":[{"name":"gerrit_x","description":"d","path":"x"}]}`,
		"query in path":        `{"tools":[{"name":"gerrit_x","description":"d","path":"/x?a=1"}]}`,
		"get body":             tool(`,"body":true`),
		"dotdot":               `{"tools":[{"name":"gerrit_x","description":"d","path":"/a/../b"}]}`,
		"bad param name":       tool(`,"params":[{"name":"1x"}]`),
		"reserved param":       tool(`,"params":[{"name":"profile"}]`),
		"bad param type":       tool(`,"params":[{"name":"a","type":"object"}]`),
		"bad param in":         tool(`,"params":[{"name":"a","in":"header"}]`),
		"dup param":            tool(`,"params":[{"name":"a"},{"name":"a"}]`),
		"placeholder missing":  `{"tools":[{"name":"gerrit_x","description":"d","path":"/x/{a}"}]}`,
		"placeholder query":    `{"tools":[{"name":"gerrit_x","description":"d","path":"/x/{a}","params":[{"name":"a","required":true}]}]}`,
		"placeholder optional": `{"tools":[{"name":"gerrit_x","description":"d","path":"/x/{a}","params":[{"name":"a","in":"path"}]}]}`,
		"unused path param":    tool(`,"params":[{"name":"a","in":"path","required":true}]`),
	}
	for name, doc := range cases {
		if _, err := ParseExtensions([]byte(doc)); err == nil {
			t.Fatalf("%s: expected error", name)
		}
	}
}

func TestLoadExtensionsAndServerWiring(t *testing.T) {
	if _, err := LoadExtensions(filepath.Join(t.TempDir(), "missing.json")); err == nil {
		t.Fatal("missing file should fail")
	}
	file := filepath.Join(t.TempDir(), "ext.json")
	if err := os.WriteFile(file, []byte(goodExtensions), 0o600); err != nil {
		t.Fatal(err)
	}
	exts, err := LoadExtensions(file)
	if err != nil {
		t.Fatal(err)
	}

	var gotArgs []string
	runner := func(_ context.Context, args []string, _, _, _ string) (string, string, int) {
		gotArgs = args
		return `{"status":"success"}`, "", 0
	}
	call := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"gerrit_owner_status","arguments":{"change_id":"7"}}}`
	s := NewServer("t", runner, WithExtensions(exts))
	out := serveLines(t, s, call)
	if !strings.Contains(out[0], `"isError":false`) || !strings.Contains(strings.Join(gotArgs, " "), "/changes/7/code_owners.status") {
		t.Fatalf("out = %v args = %v", out, gotArgs)
	}

	ro := NewServer("t", runner, WithExtensions(exts), WithReadOnly(true))
	var list toolsListResult
	rpcResult(t, serveLines(t, ro, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)[0], &list)
	names := map[string]bool{}
	for _, tl := range list.Tools {
		names[tl.Name] = true
	}
	if !names["gerrit_owner_status"] || !names["gerrit_owner_path"] || names["gerrit_plugin_post"] || names["gerrit_plugin_delete"] {
		t.Fatalf("read-only extension tools = %v", names)
	}
}
