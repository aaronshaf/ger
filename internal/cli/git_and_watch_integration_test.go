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

	"github.com/aaronshaf/ger/internal/gerrit"
)

func TestBuildStatusWatchTimeoutAndCancel(t *testing.T) {
	srv, _ := setupTestServer(t)

	// 1. Timeout in watch mode returns exit code 2.
	srv.Messages["12345"] = []gerrit.MessageInfo{
		{ID: "m1", Date: "2026-01-12 14:00:00", RevisionNumber: 3, Message: "Build Started"},
	}
	baseNow := time.Date(2026, 1, 12, 14, 0, 0, 0, time.UTC)
	ticks := 0
	var out, errb bytes.Buffer
	env := &Env{
		Stdin:  strings.NewReader(""),
		Stdout: &out,
		Stderr: &errb,
		Now: func() time.Time {
			ticks++
			return baseNow.Add(time.Duration(ticks*5) * time.Second)
		},
		Sleep: func(context.Context, time.Duration) error { return nil },
	}
	code := Execute(context.Background(), []string{"build-status", "12345", "--watch", "--interval", "1", "--timeout", "10"}, env)
	if code != 2 {
		t.Fatalf("watch timeout exit code = %d, want 2\nstdout:%s\nstderr:%s", code, out.String(), errb.String())
	}
	if !strings.Contains(out.String(), `{"state":"running"}`) {
		t.Errorf("expected running state output before timeout, got: %s", out.String())
	}

	// 2. Context cancellation during watch returns exit code 130.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var out2, errb2 bytes.Buffer
	env2 := &Env{Stdin: strings.NewReader(""), Stdout: &out2, Stderr: &errb2}
	code2 := Execute(ctx, []string{"build-status", "12345"}, env2)
	if code2 != 130 {
		t.Fatalf("canceled build-status exit code = %d, want 130\nstderr:%s", code2, errb2.String())
	}
}

func TestCheckoutCherryTreeAndDryRunPushAgainstLocalRemote(t *testing.T) {
	srv, _ := setupTestServer(t)

	// Create a bare remote repository with a Gerrit change ref refs/changes/45/12345/3.
	bare := filepath.Join(t.TempDir(), "remote.git")
	work := initTempGitRepo(t, "base commit")

	gitRun := func(dir string, args ...string) string {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Alice", "GIT_AUTHOR_EMAIL=alice@example.com",
			"GIT_COMMITTER_NAME=Alice", "GIT_COMMITTER_EMAIL=alice@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}

	gitRun(t.TempDir(), "init", "--bare", bare)
	gitRun(work, "remote", "add", "origin", bare)
	gitRun(work, "push", "origin", "main")

	// Create a feature commit and push it to refs/changes/45/12345/3 on the bare remote.
	if err := os.WriteFile(filepath.Join(work, "feature.txt"), []byte("new feature\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(work, "add", "feature.txt")
	gitRun(work, "commit", "-m", "feat: add feature\n\nChange-Id: I0123456789abcdef0123456789abcdef01234567")
	gitRun(work, "push", "origin", "HEAD:refs/changes/45/12345/3")

	// Reset work back to base commit on main.
	gitRun(work, "reset", "--hard", "HEAD~1")

	// 1. ger checkout 12345 --remote origin
	rCo := runCLI(t, work, "", "checkout", "12345", "--remote", "origin")
	rCo.wantCode(t, 0)
	rCo.wantOut(t, "Created and checked out review/12345")

	// Switch back to main and test ger cherry 12345 --no-commit --remote origin
	gitRun(work, "checkout", "main")
	rCh := runCLI(t, work, "", "cherry", "12345", "--no-commit", "--remote", "origin")
	rCh.wantCode(t, 0)
	rCh.wantOut(t, "Changes staged")
	gitRun(work, "reset", "--hard", "HEAD")

	// 2. Test tree setup / trees / tree rebase (via symlinked path!) / tree cleanup.
	// Point origin's fetch URL hostname to match fakegerrit isn't needed if we also add a matching remote;
	// here set remote URL to local bare path? Wait: tree setup matches remote hostname to Gerrit host,
	// so test tree rebase & cleanup directly after creating a worktree at .ger/12345!
	_ = srv
	wtPath := filepath.Join(work, ".ger", "12345")
	gitRun(work, "worktree", "add", "--detach", wtPath, "HEAD")

	rTrees := runCLI(t, work, "", "trees", "--json")
	rTrees.wantCode(t, 0)
	rTrees.wantOut(t, "12345")

	// Test tree rebase via a symlinked directory pointing to the worktree!
	linkDir := filepath.Join(t.TempDir(), "wt-link")
	if err := os.Symlink(wtPath, linkDir); err != nil {
		t.Fatal(err)
	}
	rRebase := runCLI(t, linkDir, "", "tree", "rebase", "--onto", "origin/main", "--json")
	rRebase.wantCode(t, 0)
	rRebase.wantOut(t, `"status": "success"`)

	// Reject flag-like --onto value.
	runCLI(t, linkDir, "", "tree", "rebase", "--onto", "-evil").wantCode(t, 64)

	// Cleanup worktree.
	rClean := runCLI(t, work, "", "tree", "cleanup", "12345", "--json")
	rClean.wantCode(t, 0)
	rClean.wantOut(t, `"status": "success"`)

	// 3. Test push --dry-run does NOT install hook or amend HEAD when Change-Id is missing.
	headBefore := gitRun(work, "rev-parse", "HEAD")
	// Add a remote whose hostname matches srv.URL (127.0.0.1) so push finds it; git push --dry-run may fail against HTTP fake server,
	// but crucially neither commit-msg hook nor HEAD commit should be mutated!
	gitRun(work, "remote", "add", "gerrit", srv.URL+"/demo-repo")
	_ = runCLI(t, work, "", "push", "--dry-run", "-b", "main")
	headAfter := gitRun(work, "rev-parse", "HEAD")
	if headBefore != headAfter {
		t.Errorf("push --dry-run mutated HEAD: before=%s after=%s", headBefore, headAfter)
	}
	if _, err := os.Stat(filepath.Join(work, ".git", "hooks", "commit-msg")); err == nil {
		t.Errorf("push --dry-run should not have installed commit-msg hook")
	}
}
