package git

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func gitEnv() []string {
	return append(os.Environ(),
		"GIT_AUTHOR_NAME=Test User",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test User",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = gitEnv()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func initRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	runGit(t, repo, "init", "-b", "main")
	runGit(t, repo, "config", "user.name", "Test User")
	runGit(t, repo, "config", "user.email", "test@example.com")
	if err := os.WriteFile(filepath.Join(repo, "README"), []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "add", "README")
	runGit(t, repo, "commit", "-m", "init")
	return repo
}

func TestIsRepoAndRoots(t *testing.T) {
	ctx := context.Background()
	repo := initRepo(t)
	if !IsRepo(ctx, repo) {
		t.Fatal("expected repo")
	}
	if IsRepo(ctx, t.TempDir()) {
		t.Fatal("non-repo should be false")
	}
	gitDir, err := GitDir(ctx, repo)
	if err != nil || !strings.HasSuffix(filepath.Base(gitDir), ".git") {
		t.Fatalf("GitDir: %q %v", gitDir, err)
	}
	root, err := RepoRoot(ctx, repo)
	if err != nil {
		t.Fatalf("RepoRoot: %v", err)
	}
	rootReal, _ := filepath.EvalSymlinks(root)
	repoReal, _ := filepath.EvalSymlinks(repo)
	if rootReal != repoReal {
		t.Fatalf("RepoRoot: %q want %q", rootReal, repoReal)
	}
	mainRoot, err := MainRepoRoot(ctx, repo)
	if err != nil || mainRoot != repo {
		t.Fatalf("MainRepoRoot main: %q %v", mainRoot, err)
	}

	wt := filepath.Join(repo, ".ger", "wt")
	runGit(t, repo, "worktree", "add", "--detach", wt, "HEAD")
	wtRoot, err := MainRepoRoot(ctx, wt)
	if err != nil {
		t.Fatalf("MainRepoRoot worktree: %v", err)
	}
	wtRootReal, _ := filepath.EvalSymlinks(wtRoot)
	if wtRootReal != repoReal {
		t.Fatalf("MainRepoRoot worktree: %q want %q", wtRootReal, repoReal)
	}
	if _, err := GitDir(ctx, t.TempDir()); err == nil {
		t.Error("GitDir outside repo should fail")
	}
}

func TestBranchAndChangeID(t *testing.T) {
	ctx := context.Background()
	repo := initRepo(t)
	if got := CurrentBranch(ctx, repo); got != "main" {
		t.Fatalf("branch %q", got)
	}
	runGit(t, repo, "checkout", "--detach", "HEAD")
	if got := CurrentBranch(ctx, repo); got != "" {
		t.Fatalf("detached should be empty, got %q", got)
	}
	runGit(t, repo, "checkout", "main")

	msg, err := HeadCommitMessage(ctx, repo)
	if err != nil || !strings.Contains(msg, "init") {
		t.Fatalf("HeadCommitMessage: %q %v", msg, err)
	}
	if _, err := ChangeIDFromHead(ctx, repo); err == nil {
		t.Fatal("missing Change-Id should error")
	}
	if CommitHasChangeID(ctx, repo, "HEAD") {
		t.Fatal("CommitHasChangeID should be false before hook")
	}
}

func TestCommitMsgHookAndAmend(t *testing.T) {
	ctx := context.Background()
	repo := initRepo(t)
	ok, err := HasCommitMsgHook(ctx, repo)
	if err != nil || ok {
		t.Fatalf("no hook yet: ok=%v err=%v", ok, err)
	}
	hook := "#!/bin/sh\nf=\"$1\"\nif ! grep -q '^Change-Id:' \"$f\"; then\n  echo '' >> \"$f\"\n  echo 'Change-Id: I0123456789abcdef0123456789abcdef01234567' >> \"$f\"\nfi\n"
	path, err := WriteCommitMsgHook(ctx, repo, hook)
	if err != nil || path == "" {
		t.Fatalf("WriteCommitMsgHook: %q %v", path, err)
	}
	ok, err = HasCommitMsgHook(ctx, repo)
	if err != nil || !ok {
		t.Fatalf("hook should exist: %v", err)
	}
	if _, err := WriteCommitMsgHook(ctx, repo, "not a script"); err == nil {
		t.Fatal("invalid hook should be rejected")
	}
	if err := AmendWithChangeID(ctx, repo); err != nil {
		t.Fatalf("AmendWithChangeID: %v", err)
	}
	id, err := ChangeIDFromHead(ctx, repo)
	if err != nil || id == "" {
		t.Fatalf("Change-Id after amend: %q %v", id, err)
	}
}

func TestRemotesAndFindMatchingRemote(t *testing.T) {
	ctx := context.Background()
	repo := initRepo(t)
	runGit(t, repo, "remote", "add", "origin", "https://gerrit.example.com/a/demo.git")
	runGit(t, repo, "remote", "add", "backup", "https://gerrit.example.com/b/backup.git")
	remotes := Remotes(ctx, repo, "fetch")
	if len(remotes) < 2 {
		t.Fatalf("remotes: %v", remotes)
	}
	if got := FindMatchingRemote(ctx, repo, "https://GERRIT.EXAMPLE.COM", "fetch"); got != "origin" {
		t.Errorf("prefer origin, got %q", got)
	}
	runGit(t, repo, "remote", "remove", "origin")
	if got := FindMatchingRemote(ctx, repo, "ssh://gerrit.example.com", "fetch"); got != "backup" {
		t.Errorf("case insensitive match: %q", got)
	}
	runGit(t, repo, "remote", "add", "scp", "git@gerrit.example.com:org/proj.git")
	runGit(t, repo, "remote", "add", "sshfmt", "ssh://git@gerrit.example.com:29418/org/proj.git")
	fetch := Remotes(ctx, repo, "fetch")
	if ExtractRemoteHostname(fetch["scp"]) != "gerrit.example.com" {
		t.Errorf("scp host: %q", fetch["scp"])
	}
	if ExtractRemoteHostname(fetch["sshfmt"]) != "gerrit.example.com" {
		t.Errorf("ssh url host: %q", fetch["sshfmt"])
	}
}

func TestBranchExistsAndDetect(t *testing.T) {
	ctx := context.Background()
	repo := initRepo(t)
	runGit(t, repo, "branch", "feature/test")
	if !LocalBranchExists(ctx, repo, "feature/test") {
		t.Fatal("local branch should exist")
	}
	if LocalBranchExists(ctx, repo, "nope") {
		t.Fatal("missing branch")
	}
	parent := t.TempDir()
	bare := filepath.Join(parent, "remote.git")
	runGit(t, parent, "init", "--bare", bare)
	runGit(t, repo, "remote", "add", "origin", bare)
	runGit(t, repo, "push", "-u", "origin", "main")
	if !RemoteBranchExists(ctx, repo, "origin", "main") {
		t.Fatal("remote main should exist")
	}
	tb := DetectTargetBranch(ctx, repo, "origin")
	if tb != "main" {
		t.Errorf("DetectTargetBranch %q", tb)
	}
	rb := DetectRebaseBase(ctx, repo, "origin")
	if !strings.Contains(rb, "origin") {
		t.Errorf("DetectRebaseBase %q", rb)
	}
}

func TestRunStreamingAndFormatCommand(t *testing.T) {
	ctx := context.Background()
	repo := initRepo(t)
	var out, errOut bytes.Buffer
	err := RunStreaming(ctx, repo, nil, &out, &errOut, "rev-parse", "--short", "HEAD")
	if err != nil || out.Len() == 0 {
		t.Fatalf("RunStreaming: out=%q err=%v stderr=%s", out.String(), err, errOut.String())
	}
	cmd := FormatCommand([]string{"status", "--short"})
	if cmd != "git status --short" {
		t.Errorf("FormatCommand: %q", cmd)
	}
}

func TestExtractPushChangeURLExtra(t *testing.T) {
	out := "remote: https://gerrit.example.com/c/demo/+/12345\nremote: Processing changes: refs: 1, done\n"
	if got := ExtractPushChangeURL(out); got == "" {
		t.Fatal("expected URL")
	}
	if ExtractPushChangeURL("no url here") != "" {
		t.Error("expected empty")
	}
}
