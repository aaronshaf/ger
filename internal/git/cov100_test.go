package git

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aaronshaf/ger/internal/apperr"
)

func setupCov100Repo(t *testing.T) string {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := t.TempDir()
	if out, err := exec.Command("git", "-C", dir, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	return dir
}

func replaceCov100HooksDirWithFile(t *testing.T, repo string) {
	t.Helper()
	hooksDir := filepath.Join(repo, ".git", "hooks")
	if err := os.RemoveAll(hooksDir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hooksDir, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func setCov100GOOS(t *testing.T, goos string) {
	t.Helper()
	orig := currentGOOS
	t.Cleanup(func() { currentGOOS = orig })
	currentGOOS = goos
}

func TestHasCommitMsgHookCov100StatErrorReturnsGitError(t *testing.T) {
	repo := setupCov100Repo(t)
	replaceCov100HooksDirWithFile(t, repo)

	ok, err := HasCommitMsgHook(context.Background(), repo)

	if ok {
		t.Fatal("HasCommitMsgHook() = true, want false on stat error")
	}
	ae, isAppErr := apperr.As(err)
	if !isAppErr || ae.Kind != apperr.KindGit {
		t.Fatalf("HasCommitMsgHook() error = %v, want KindGit apperr", err)
	}
	if !strings.Contains(err.Error(), "Failed to inspect commit-msg hook") {
		t.Fatalf("error = %q, want inspect message", err.Error())
	}
}

func TestHasCommitMsgHookCov100WindowsIgnoresExecBit(t *testing.T) {
	repo := setupCov100Repo(t)
	hookPath := filepath.Join(repo, ".git", "hooks", "commit-msg")
	if err := os.WriteFile(hookPath, []byte("#!/bin/sh\nexit 0\n"), 0o644); err != nil { //nolint:gosec // test fixture
		t.Fatal(err)
	}

	setCov100GOOS(t, "linux")
	ok, err := HasCommitMsgHook(context.Background(), repo)
	if err != nil || ok {
		t.Fatalf("linux: HasCommitMsgHook() = (%v, %v), want (false, nil) for non-executable hook", ok, err)
	}

	currentGOOS = "windows"
	ok, err = HasCommitMsgHook(context.Background(), repo)
	if err != nil {
		t.Fatalf("windows: HasCommitMsgHook() error = %v", err)
	}
	if !ok {
		t.Fatal("windows: HasCommitMsgHook() = false, want true for existing hook")
	}
}

func TestWriteCommitMsgHookCov100MkdirErrorReturnsGitError(t *testing.T) {
	repo := setupCov100Repo(t)
	replaceCov100HooksDirWithFile(t, repo)

	path, err := WriteCommitMsgHook(context.Background(), repo, "#!/bin/sh\nexit 0\n")

	if path != "" {
		t.Fatalf("WriteCommitMsgHook() path = %q, want empty on error", path)
	}
	ae, isAppErr := apperr.As(err)
	if !isAppErr || ae.Kind != apperr.KindGit {
		t.Fatalf("WriteCommitMsgHook() error = %v, want KindGit apperr", err)
	}
	if !strings.Contains(err.Error(), "Failed to create hooks directory") {
		t.Fatalf("error = %q, want hooks directory message", err.Error())
	}
}

func TestParseWorktreeListCov100SkipsBlankBlocks(t *testing.T) {
	in := "worktree /a\nHEAD 123\n\n\n\nworktree /b\nHEAD 456\n\n"

	got := ParseWorktreeList(in)

	if len(got) != 2 {
		t.Fatalf("ParseWorktreeList() returned %d entries, want 2: %+v", len(got), got)
	}
	if got[0].Path != "/a" || got[0].Head != "123" {
		t.Fatalf("entry 0 = %+v, want path /a head 123", got[0])
	}
	if got[1].Path != "/b" || got[1].Head != "456" {
		t.Fatalf("entry 1 = %+v, want path /b head 456", got[1])
	}
}

func TestOpenURLCommandCov100PerPlatform(t *testing.T) {
	const target = "https://example.com/review/1"
	tests := []struct {
		goos     string
		wantCmd  string
		wantArgs []string
	}{
		{goos: "darwin", wantCmd: "open", wantArgs: []string{target}},
		{goos: "windows", wantCmd: "rundll32", wantArgs: []string{"url.dll,FileProtocolHandler", target}},
		{goos: "linux", wantCmd: "xdg-open", wantArgs: []string{target}},
	}
	for _, tt := range tests {
		t.Run(tt.goos, func(t *testing.T) {
			setCov100GOOS(t, tt.goos)

			cmd, args, err := OpenURLCommand(target)

			if err != nil {
				t.Fatalf("OpenURLCommand() error = %v", err)
			}
			if cmd != tt.wantCmd {
				t.Fatalf("command = %q, want %q", cmd, tt.wantCmd)
			}
			if strings.Join(args, "|") != strings.Join(tt.wantArgs, "|") {
				t.Fatalf("args = %q, want %q", args, tt.wantArgs)
			}
		})
	}
}
