package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/aaronshaf/ger/internal/gerrit"
	"github.com/spf13/cobra"
)

func runActionTest(t *testing.T, env *Env, build func(*Env) *cobra.Command, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	env.Stdout = &out
	root := &cobra.Command{Use: "ger", SilenceUsage: true, SilenceErrors: true}
	child := build(env)
	root.AddCommand(child)
	root.SetArgs(append([]string{strings.Fields(child.Use)[0]}, args...))
	err := root.Execute()
	return out.String(), err
}

func TestServerChangeActionsOutputsAndValidation(t *testing.T) {
	_, home := setupTestServer(t)
	t.Setenv("HOME", home)
	env := &Env{Stderr: &bytes.Buffer{}, WorkDir: t.TempDir()}
	commands := []struct {
		build             func(*Env) *cobra.Command
		args              []string
		pretty, json, xml string
	}{
		{newRevertCmd, []string{"12345"}, "Reverted change 12345", "revert_number", "<revert_result>"},
		{newMoveCmd, []string{"12345", "--branch", "release"}, "branch release", "change_number", "<move_result>"},
		{newCherryPickCmd, []string{"12345", "--branch", "release"}, "branch release", "change_id", "<cherry_pick_result>"},
		{newPrivateCmd, []string{"12345"}, "private", "\"private\": true", "<private_result>"},
	}
	for _, tc := range commands {
		for _, mode := range []struct{ flag, want string }{{"", tc.pretty}, {"--json", tc.json}, {"--xml", tc.xml}} {
			args := append([]string(nil), tc.args...)
			if mode.flag != "" {
				args = append(args, mode.flag)
			}
			out, err := runActionTest(t, env, tc.build, args...)
			if err != nil {
				t.Errorf("%s %v: %v", tc.build(env).Use, args, err)
			}
			if !strings.Contains(out, mode.want) {
				t.Errorf("%s %v output missing %q: %s", tc.build(env).Use, args, mode.want, out)
			}
		}
	}
	for _, tc := range []struct {
		build func(*Env) *cobra.Command
		args  []string
		want  string
	}{{newMoveCmd, []string{"12345"}, "--branch is required"}, {newCherryPickCmd, []string{"12345", "--branch", "x", "--patchset", "0"}, "positive integer"}, {newRevertCmd, []string{"12345", "--notify", "invalid"}, "Invalid notify level"}} {
		_, err := runActionTest(t, env, tc.build, tc.args...)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("validation %v error = %v", tc.args, err)
		}
	}
}

func TestShowMergeabilityAndSubmitConflict(t *testing.T) {
	srv, home := setupTestServer(t)
	t.Setenv("HOME", home)
	f := false
	srv.Changes["12345"].Mergeable = &f
	env := &Env{Stderr: &bytes.Buffer{}, WorkDir: t.TempDir()}
	ch := srv.Changes["12345"]
	d := showData{ch: ch}
	var out bytes.Buffer
	env.Stdout = &out
	renderShowPretty(env, d)
	if !strings.Contains(out.String(), "Mergeable: no (merge conflict)") {
		t.Fatal(out.String())
	}
	out.Reset()
	renderShowJSON(env, d)
	if !strings.Contains(out.String(), `"mergeable": false`) {
		t.Fatal(out.String())
	}
	out.Reset()
	renderShowXML(env, d)
	if !strings.Contains(out.String(), "<mergeable>false</mergeable>") {
		t.Fatal(out.String())
	}
	// Submit fetches mergeability when the change detail omits it.
	ch.Mergeable = nil
	submittable := false
	ch.Submittable = &submittable
	srv.Mergeable["12345"] = &gerrit.MergeableInfo{Mergeable: false, Conflicts: []string{"src/cache.go"}}
	submitOut, err := runActionTest(t, env, newSubmitCmd, "12345")
	if err == nil || !strings.Contains(err.Error(), "cannot be submitted") {
		t.Fatalf("submit error = %v", err)
	}
	if !strings.Contains(submitOut, "src/cache.go") && !strings.Contains(env.Stderr.(*bytes.Buffer).String(), "src/cache.go") {
		t.Fatalf("submit output missing conflict file: %s", submitOut)
	}

	// When ch.Mergeable is already false AND all submit requirements pass,
	// submit must still fetch conflict files and NOT emit the false fallback reason.
	ch.Mergeable = &f
	rSubmit := runCLI(t, "", "", "submit", "12345", "--json")
	rSubmit.wantCode(t, 1)
	rSubmit.wantOut(t, "Change has merge conflicts", "Conflict: src/cache.go")
	rSubmit.noOut(t, "Change does not meet submit requirements")
}
