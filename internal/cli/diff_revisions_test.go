package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func TestInterPatchsetDiff(t *testing.T) {
	_, home := setupTestServer(t)
	t.Setenv("HOME", home)
	dir := initTempGitRepo(t, "test")
	r := runCLI(t, dir, "", "diff", "12345", "--base", "2")
	r.wantCode(t, 0)
	r.wantOut(t, "@@", "-  mu sync.Mutex", "+  mu sync.RWMutex")
	r = runCLI(t, dir, "", "diff", "12345", "--files-only", "--base", "2")
	r.wantCode(t, 0)
	r.wantOut(t, "src/cache.go")
	r = runCLI(t, dir, "", "diff", "12345", "--format", "json", "--base", "2")
	r.wantCode(t, 0)
	r.wantOut(t, "src/cache.go")
	r = runCLI(t, dir, "", "diff", "12345", "--patchset", "0")
	r.wantCode(t, 64)
	r.wantErr(t, "--patchset must be a positive integer")
}

func executeScopedCommand(t *testing.T, env *Env, build func(*Env) *cobra.Command, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	env.Stdout = &out
	root := &cobra.Command{Use: "ger", SilenceUsage: true, SilenceErrors: true}
	child := build(env)
	name := strings.Fields(child.Use)[0]
	root.AddCommand(child)
	root.SetArgs(append([]string{name}, args...))
	err := root.ExecuteContext(context.Background())
	return out.String(), err
}

func TestRevisionsRelatedCommands(t *testing.T) {
	_, home := setupTestServer(t)
	t.Setenv("HOME", home)
	env := &Env{Stdin: strings.NewReader(""), Stderr: &bytes.Buffer{}, WorkDir: t.TempDir()}
	for _, tc := range []struct {
		command func(*Env) *cobra.Command
		args    []string
		want    []string
	}{
		{newRevisionsCmd, []string{"12345"}, []string{"Revisions for change 12345", "PS1", "TRIVIAL_REBASE"}},
		{newRevisionsCmd, []string{"12345", "--json"}, []string{`"current_patchset": 3`, `"revisions"`}},
		{newRevisionsCmd, []string{"12345", "--xml"}, []string{"<revisions_result>", "<revision>"}},
		{newRelatedCmd, []string{"12345"}, []string{"Relation chain", "#12345", "[OUTDATED]"}},
		{newRelatedCmd, []string{"12345", "--json"}, []string{`"related"`, `"submitted_together"`}},
		{newRelatedCmd, []string{"12345", "--xml"}, []string{"<related_result>", "<submitted_together>"}},
	} {
		got, err := executeScopedCommand(t, env, tc.command, tc.args...)
		if err != nil {
			t.Fatalf("command %v: %v", tc.args, err)
		}
		for _, want := range tc.want {
			if !strings.Contains(got, want) {
				t.Errorf("command %v output missing %q:\n%s", tc.args, want, got)
			}
		}
	}
}

func TestDiffBaseCanceledContextExitsCleanly(t *testing.T) {
	setupTestServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	env := &Env{Stdin: strings.NewReader(""), Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}
	code := Execute(ctx, []string{"diff", "12345", "--base", "2"}, env)
	if code != 130 {
		t.Fatalf("expected exit 130 on canceled context, got %d", code)
	}
}
