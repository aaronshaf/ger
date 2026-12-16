package cli

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aaronshaf/ger/internal/fakegerrit"
)

type cliResult struct {
	stdout string
	stderr string
	code   int
}

func TestMain(m *testing.M) {
	// Guarantee no test in internal/cli can ever read or overwrite the real
	// developer's ~/.ger/config.json, even if a test forgets setupTestServer.
	tmp, err := os.MkdirTemp("", "ger-cli-test-home-*")
	if err != nil {
		panic(err)
	}
	_ = os.Setenv("HOME", tmp)
	_ = os.Setenv("USERPROFILE", tmp)
	_ = os.Setenv("GER_CONFIG_DIR", filepath.Join(tmp, ".ger"))
	_ = os.Setenv("GER_PROFILE", "")
	_ = os.Setenv("GERRIT_HOST", "")
	_ = os.Setenv("GERRIT_USERNAME", "")
	_ = os.Setenv("GERRIT_PASSWORD", "")
	_ = os.Setenv("GERRIT_RETRIGGER_COMMENT", "")
	code := m.Run()
	_ = os.RemoveAll(tmp)
	os.Exit(code)
}

func setupTestServer(t *testing.T) (*fakegerrit.Server, string) {
	t.Helper()
	srv := fakegerrit.New()
	t.Cleanup(srv.Close)

	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GER_CONFIG_DIR", "")
	t.Setenv("GER_PROFILE", "")
	t.Setenv("NO_COLOR", "1")
	t.Setenv("GERRIT_HOST", "")
	t.Setenv("GERRIT_USERNAME", "")
	t.Setenv("GERRIT_PASSWORD", "")
	t.Setenv("GERRIT_RETRIGGER_COMMENT", "")

	gerDir := filepath.Join(home, ".ger")
	if err := os.MkdirAll(gerDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gerDir, "config.json"), []byte(srv.ConfigJSON()), 0o600); err != nil {
		t.Fatal(err)
	}
	return srv, home
}

func runCLI(t *testing.T, workDir, stdin string, args ...string) cliResult {
	t.Helper()
	var out, errb bytes.Buffer
	env := &Env{
		Stdin:   strings.NewReader(stdin),
		Stdout:  &out,
		Stderr:  &errb,
		WorkDir: workDir,
		Sleep:   func(context.Context, time.Duration) error { return nil },
	}
	code := Execute(context.Background(), args, env)
	return cliResult{stdout: out.String(), stderr: errb.String(), code: code}
}

func (r cliResult) wantCode(t *testing.T, want int) {
	t.Helper()
	if r.code != want {
		t.Fatalf("exit code = %d, want %d\nstdout:\n%s\nstderr:\n%s", r.code, want, r.stdout, r.stderr)
	}
}

func (r cliResult) wantOut(t *testing.T, subs ...string) {
	t.Helper()
	for _, s := range subs {
		if !strings.Contains(r.stdout, s) {
			t.Errorf("stdout missing %q:\n%s", s, r.stdout)
		}
	}
}

func (r cliResult) noOut(t *testing.T, subs ...string) {
	t.Helper()
	for _, s := range subs {
		if strings.Contains(r.stdout, s) {
			t.Errorf("stdout unexpectedly contains %q:\n%s", s, r.stdout)
		}
	}
}

func (r cliResult) wantErr(t *testing.T, subs ...string) {
	t.Helper()
	for _, s := range subs {
		if !strings.Contains(r.stderr, s) {
			t.Errorf("stderr missing %q:\n%s", s, r.stderr)
		}
	}
}

func initTempGitRepo(t *testing.T, commitMsg string) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Alice",
			"GIT_AUTHOR_EMAIL=alice@example.com",
			"GIT_COMMITTER_NAME=Alice",
			"GIT_COMMITTER_EMAIL=alice@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	run("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "README.md")
	run("commit", "-m", commitMsg)
	return dir
}
