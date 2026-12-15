package git

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/aaronshaf/ger/internal/apperr"
)

func assertGitErrKind(t *testing.T, err error, want apperr.Kind) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error with kind %v, got nil", want)
	}
	ae, ok := apperr.As(err)
	if !ok {
		t.Fatalf("expected *apperr.Error, got %T: %v", err, err)
	}
	if ae.Kind != want {
		t.Fatalf("error kind = %v, want %v (msg: %q)", ae.Kind, want, ae.Message)
	}
}

func TestRunCombinedCov(t *testing.T) {
	ctx := context.Background()
	repo := initRepo(t)

	out, err := RunCombined(ctx, repo, "rev-parse", "--short", "HEAD")
	if err != nil {
		t.Fatalf("RunCombined success failed: %v (out=%q)", err, out)
	}
	if strings.TrimSpace(out) == "" {
		t.Errorf("RunCombined returned empty output")
	}

	out, err = RunCombined(ctx, repo, "rev-parse", "--verify", "refs/heads/does-not-exist")
	if err == nil {
		t.Fatalf("RunCombined expected failure, got nil (out=%q)", out)
	}
	if strings.TrimSpace(out) == "" {
		t.Errorf("RunCombined failure expected diagnostic output, got empty")
	}
}

func TestDetectTargetBranchAllBranches(t *testing.T) {
	ctx := context.Background()

	t.Run("tracking branch", func(t *testing.T) {
		repo := initRepo(t)
		bare := filepath.Join(t.TempDir(), "remote.git")
		runGit(t, filepath.Dir(bare), "init", "--bare", bare)
		runGit(t, repo, "remote", "add", "origin", bare)
		runGit(t, repo, "checkout", "-b", "topic-x")
		runGit(t, repo, "push", "-u", "origin", "topic-x")

		if got := DetectTargetBranch(ctx, repo, "origin"); got != "topic-x" {
			t.Errorf("DetectTargetBranch = %q, want %q", got, "topic-x")
		}
	})

	t.Run("origin/main exists without upstream", func(t *testing.T) {
		repo := initRepo(t)
		bare := filepath.Join(t.TempDir(), "remote.git")
		runGit(t, filepath.Dir(bare), "init", "--bare", bare)
		runGit(t, repo, "remote", "add", "origin", bare)
		runGit(t, repo, "push", "origin", "main")
		runGit(t, repo, "fetch", "origin")
		runGit(t, repo, "checkout", "-b", "local-only")

		if got := DetectTargetBranch(ctx, repo, "origin"); got != "main" {
			t.Errorf("DetectTargetBranch = %q, want %q", got, "main")
		}
	})

	t.Run("origin/master exists without upstream or origin/main", func(t *testing.T) {
		repo := initRepo(t)
		bare := filepath.Join(t.TempDir(), "remote.git")
		runGit(t, filepath.Dir(bare), "init", "--bare", bare)
		runGit(t, repo, "remote", "add", "origin", bare)
		runGit(t, repo, "push", "origin", "main:master")
		runGit(t, repo, "fetch", "origin")
		runGit(t, repo, "checkout", "-b", "local-only")

		if got := DetectTargetBranch(ctx, repo, "origin"); got != "master" {
			t.Errorf("DetectTargetBranch = %q, want %q", got, "master")
		}
	})

	t.Run("fallback master when neither exists", func(t *testing.T) {
		repo := initRepo(t)
		if got := DetectTargetBranch(ctx, repo, "origin"); got != "master" {
			t.Errorf("DetectTargetBranch = %q, want %q", got, "master")
		}
	})
}

func TestDetectRebaseBaseAllBranches(t *testing.T) {
	ctx := context.Background()

	t.Run("upstream set", func(t *testing.T) {
		repo := initRepo(t)
		bare := filepath.Join(t.TempDir(), "remote.git")
		runGit(t, filepath.Dir(bare), "init", "--bare", bare)
		runGit(t, repo, "remote", "add", "origin", bare)
		runGit(t, repo, "checkout", "-b", "release")
		runGit(t, repo, "push", "-u", "origin", "release")

		if got := DetectRebaseBase(ctx, repo, "origin"); got != "origin/release" {
			t.Errorf("DetectRebaseBase = %q, want %q", got, "origin/release")
		}
	})

	t.Run("origin/main exists", func(t *testing.T) {
		repo := initRepo(t)
		bare := filepath.Join(t.TempDir(), "remote.git")
		runGit(t, filepath.Dir(bare), "init", "--bare", bare)
		runGit(t, repo, "remote", "add", "origin", bare)
		runGit(t, repo, "push", "origin", "main")
		runGit(t, repo, "fetch", "origin")
		runGit(t, repo, "checkout", "-b", "local-only")

		if got := DetectRebaseBase(ctx, repo, "origin"); got != "origin/main" {
			t.Errorf("DetectRebaseBase = %q, want %q", got, "origin/main")
		}
	})

	t.Run("origin/master exists", func(t *testing.T) {
		repo := initRepo(t)
		bare := filepath.Join(t.TempDir(), "remote.git")
		runGit(t, filepath.Dir(bare), "init", "--bare", bare)
		runGit(t, repo, "remote", "add", "origin", bare)
		runGit(t, repo, "push", "origin", "main:master")
		runGit(t, repo, "fetch", "origin")
		runGit(t, repo, "checkout", "-b", "local-only")

		if got := DetectRebaseBase(ctx, repo, "origin"); got != "origin/master" {
			t.Errorf("DetectRebaseBase = %q, want %q", got, "origin/master")
		}
	})

	t.Run("fallback origin/main", func(t *testing.T) {
		repo := initRepo(t)
		if got := DetectRebaseBase(ctx, repo, "origin"); got != "origin/main" {
			t.Errorf("DetectRebaseBase = %q, want %q", got, "origin/main")
		}
	})
}

func TestTrackingBranchCov(t *testing.T) {
	ctx := context.Background()
	repo := initRepo(t)

	// No upstream configured.
	if got := TrackingBranch(ctx, repo); got != "" {
		t.Errorf("TrackingBranch without upstream = %q, want empty", got)
	}

	bare := filepath.Join(t.TempDir(), "remote.git")
	runGit(t, filepath.Dir(bare), "init", "--bare", bare)
	runGit(t, repo, "remote", "add", "origin", bare)
	runGit(t, repo, "checkout", "-b", "feature")
	runGit(t, repo, "push", "-u", "origin", "feature")

	if got := TrackingBranch(ctx, repo); got != "feature" {
		t.Errorf("TrackingBranch with origin/feature = %q, want %q", got, "feature")
	}

	// Local branch upstream (no slash in @{upstream}).
	runGit(t, repo, "checkout", "-b", "child")
	runGit(t, repo, "branch", "--set-upstream-to=main")
	if got := TrackingBranch(ctx, repo); got != "main" {
		t.Errorf("TrackingBranch with local upstream main = %q, want %q", got, "main")
	}
}

func TestRepoAndDirErrorsAndWorktreesCov(t *testing.T) {
	ctx := context.Background()
	nonRepo := t.TempDir()

	if _, err := RepoRoot(ctx, nonRepo); err == nil {
		t.Error("expected RepoRoot outside repo to fail")
	} else {
		assertGitErrKind(t, err, apperr.KindGit)
	}
	if _, err := MainRepoRoot(ctx, nonRepo); err == nil {
		t.Error("expected MainRepoRoot outside repo to fail")
	} else {
		assertGitErrKind(t, err, apperr.KindGit)
	}
	if _, err := GitDir(ctx, nonRepo); err == nil {
		t.Error("expected GitDir outside repo to fail")
	} else {
		assertGitErrKind(t, err, apperr.KindGit)
	}
	if _, err := HooksDir(ctx, nonRepo); err == nil {
		t.Error("expected HooksDir outside repo to fail")
	} else {
		assertGitErrKind(t, err, apperr.KindGit)
	}

	repo := initRepo(t)
	repoReal, _ := filepath.EvalSymlinks(repo)

	root, err := RepoRoot(ctx, repo)
	if err != nil {
		t.Fatalf("RepoRoot: %v", err)
	}
	rootReal, _ := filepath.EvalSymlinks(root)
	if rootReal != repoReal {
		t.Errorf("RepoRoot = %q, want %q", rootReal, repoReal)
	}

	wt := filepath.Join(repo, ".ger", "wt-cov")
	runGit(t, repo, "worktree", "add", "--detach", wt, "HEAD")

	wtRoot, err := RepoRoot(ctx, wt)
	if err != nil {
		t.Fatalf("RepoRoot worktree: %v", err)
	}
	wtReal, _ := filepath.EvalSymlinks(wt)
	wtRootReal, _ := filepath.EvalSymlinks(wtRoot)
	if wtRootReal != wtReal {
		t.Errorf("RepoRoot worktree = %q, want %q", wtRootReal, wtReal)
	}

	mainFromWT, err := MainRepoRoot(ctx, wt)
	if err != nil {
		t.Fatalf("MainRepoRoot worktree: %v", err)
	}
	mainFromWTReal, _ := filepath.EvalSymlinks(mainFromWT)
	if mainFromWTReal != repoReal {
		t.Errorf("MainRepoRoot worktree = %q, want %q", mainFromWTReal, repoReal)
	}

	wtGitDir, err := GitDir(ctx, wt)
	if err != nil || wtGitDir == "" {
		t.Fatalf("GitDir worktree = %q, err = %v", wtGitDir, err)
	}

	mainHooks, err := HooksDir(ctx, repo)
	if err != nil {
		t.Fatalf("HooksDir repo: %v", err)
	}
	wtHooks, err := HooksDir(ctx, wt)
	if err != nil {
		t.Fatalf("HooksDir worktree: %v", err)
	}
	mainHooksReal, _ := filepath.EvalSymlinks(mainHooks)
	wtHooksReal, _ := filepath.EvalSymlinks(wtHooks)
	if mainHooksReal != wtHooksReal {
		t.Errorf("HooksDir worktree = %q, want %q", wtHooksReal, mainHooksReal)
	}

	// Bare repo triggers the fallback in MainRepoRoot when Base(commonDir) != ".git".
	bare := filepath.Join(t.TempDir(), "bare.git")
	runGit(t, filepath.Dir(bare), "init", "--bare", bare)
	if _, err := MainRepoRoot(ctx, bare); err == nil {
		t.Error("expected MainRepoRoot on bare repo to fail RepoRoot")
	} else {
		assertGitErrKind(t, err, apperr.KindGit)
	}
}

func TestMainRepoRootAndHooksDirEmptyDirCov(t *testing.T) {
	ctx := context.Background()
	repo := initRepo(t)
	repoReal, _ := filepath.EvalSymlinks(repo)

	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(repo); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(origWD) }()

	mainRoot, err := MainRepoRoot(ctx, "")
	if err != nil {
		t.Fatalf("MainRepoRoot(\"\"): %v", err)
	}
	mainRootReal, _ := filepath.EvalSymlinks(mainRoot)
	if mainRootReal != repoReal {
		t.Errorf("MainRepoRoot(\"\") = %q, want %q", mainRootReal, repoReal)
	}

	hooks, err := HooksDir(ctx, "")
	if err != nil {
		t.Fatalf("HooksDir(\"\"): %v", err)
	}
	if !strings.HasSuffix(hooks, "hooks") {
		t.Errorf("HooksDir(\"\") = %q, want suffix hooks", hooks)
	}
}

func TestCommitMsgHookVariantsCov(t *testing.T) {
	ctx := context.Background()
	nonRepo := t.TempDir()

	if _, err := HasCommitMsgHook(ctx, nonRepo); err == nil {
		t.Error("expected HasCommitMsgHook outside repo to fail")
	} else {
		assertGitErrKind(t, err, apperr.KindGit)
	}

	if _, err := WriteCommitMsgHook(ctx, nonRepo, "#!/bin/sh\n"); err == nil {
		t.Error("expected WriteCommitMsgHook outside repo to fail")
	} else {
		assertGitErrKind(t, err, apperr.KindGit)
	}

	repo := initRepo(t)
	if _, err := WriteCommitMsgHook(ctx, repo, "echo not a shebang"); err == nil {
		t.Error("expected WriteCommitMsgHook without shebang to fail")
	} else {
		assertGitErrKind(t, err, apperr.KindValidation)
	}

	// Missing hook -> false, nil.
	ok, err := HasCommitMsgHook(ctx, repo)
	if err != nil || ok {
		t.Fatalf("missing hook: ok=%v err=%v", ok, err)
	}

	// Non-executable 0644 hook -> false, nil on Unix.
	hooksDir, err := HooksDir(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	hookPath := filepath.Join(hooksDir, "commit-msg")
	if err := os.WriteFile(hookPath, []byte("#!/bin/sh\nexit 0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		ok, err = HasCommitMsgHook(ctx, repo)
		if err != nil || ok {
			t.Fatalf("non-executable hook: ok=%v err=%v", ok, err)
		}
	}

	// Remove non-executable file, then write executable 0755 hook via WriteCommitMsgHook -> true, nil.
	if err := os.Remove(hookPath); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteCommitMsgHook(ctx, repo, "#!/bin/sh\nexit 0\n"); err != nil {
		t.Fatalf("WriteCommitMsgHook: %v", err)
	}
	ok, err = HasCommitMsgHook(ctx, repo)
	if err != nil || !ok {
		t.Fatalf("executable hook: ok=%v err=%v", ok, err)
	}
}

func TestAmendWithChangeIDFailuresAndCommitHasChangeIDCov(t *testing.T) {
	ctx := context.Background()
	nonRepo := t.TempDir()

	if err := AmendWithChangeID(ctx, nonRepo); err == nil {
		t.Error("expected AmendWithChangeID outside repo to fail")
	} else {
		assertGitErrKind(t, err, apperr.KindGit)
	}

	if CommitHasChangeID(ctx, nonRepo, "") {
		t.Error("expected CommitHasChangeID outside repo to return false")
	}

	repo := initRepo(t)
	// Empty commit arg defaults to HEAD (initially has no Change-Id).
	if CommitHasChangeID(ctx, repo, "") {
		t.Error("expected CommitHasChangeID(HEAD) false before Change-Id")
	}

	// Write a hook that succeeds without adding Change-Id.
	if _, err := WriteCommitMsgHook(ctx, repo, "#!/bin/sh\nexit 0\n"); err != nil {
		t.Fatal(err)
	}
	err := AmendWithChangeID(ctx, repo)
	if err == nil || !strings.Contains(err.Error(), "Failed to add Change-Id") {
		t.Fatalf("expected 'Failed to add Change-Id' error, got %v", err)
	}
	assertGitErrKind(t, err, apperr.KindGit)

	// Commit with Change-Id -> CommitHasChangeID(ctx, repo, "") returns true.
	runGit(t, repo, "commit", "--amend", "-m", "init\n\nChange-Id: I0123456789abcdef0123456789abcdef01234567")
	if !CommitHasChangeID(ctx, repo, "") {
		t.Error("expected CommitHasChangeID(ctx, repo, \"\") to return true")
	}
}

func TestLocalBranchExistsInvalidAndFindMatchingRemoteEdgeCasesCov(t *testing.T) {
	ctx := context.Background()
	repo := initRepo(t)

	for _, bad := range []string{"--bad", "-dash", "a..b", "bad ref", ""} {
		if LocalBranchExists(ctx, repo, bad) {
			t.Errorf("LocalBranchExists(%q) = true, want false", bad)
		}
	}

	// Outside repo: Remotes returns nil, FindMatchingRemote returns "".
	if got := FindMatchingRemote(ctx, t.TempDir(), "https://gerrit.example.com", "fetch"); got != "" {
		t.Errorf("FindMatchingRemote outside repo = %q, want empty", got)
	}

	runGit(t, repo, "remote", "add", "upstream", "https://gerrit.example.com/a/proj.git")
	runGit(t, repo, "remote", "add", "other", "https://other.example.com/a/proj.git")

	// Invalid gerritHost URLs.
	for _, badHost := range []string{"://bad", "gerrit.example.com", "https:///nohost"} {
		if got := FindMatchingRemote(ctx, repo, badHost, "fetch"); got != "" {
			t.Errorf("FindMatchingRemote(%q) = %q, want empty", badHost, got)
		}
	}

	// Non-matching host.
	if got := FindMatchingRemote(ctx, repo, "https://unknown.example.com", "fetch"); got != "" {
		t.Errorf("FindMatchingRemote non-matching = %q, want empty", got)
	}

	// Non-origin match returns that remote.
	if got := FindMatchingRemote(ctx, repo, "https://gerrit.example.com", "fetch"); got != "upstream" {
		t.Errorf("FindMatchingRemote non-origin = %q, want %q", got, "upstream")
	}
}

func TestValidateMultiByteTruncationCov(t *testing.T) {
	// >30 multi-byte runes for ValidateGitSafe.
	longSafe := strings.Repeat("ü", 45)
	err := ValidateGitSafe(longSafe, "branch")
	assertGitErrKind(t, err, apperr.KindValidation)
	if !strings.HasSuffix(err.Error(), "...") {
		t.Errorf("expected truncated message ending with '...', got %q", err.Error())
	}
	if !utf8.ValidString(err.Error()) {
		t.Errorf("truncated error is not valid UTF-8: %q", err.Error())
	}

	// >40 multi-byte runes for ValidateGerritRef.
	longRef := "refs/changes/" + strings.Repeat("日", 45)
	err = ValidateGerritRef(longRef)
	assertGitErrKind(t, err, apperr.KindValidation)
	if !strings.HasSuffix(err.Error(), "...") {
		t.Errorf("expected truncated ref error ending with '...', got %q", err.Error())
	}
	if !utf8.ValidString(err.Error()) {
		t.Errorf("truncated ref error is not valid UTF-8: %q", err.Error())
	}
}

func TestOpenURLCommandAndHelpersEdgeCasesCov(t *testing.T) {
	badURLs := []struct {
		url     string
		wantMsg string
	}{
		{"://invalid-url", "Invalid URL format"},
		{"http://gerrit.example.com/c/1", "Invalid URL format"},
		{"https:///no-host", "Invalid URL format"},
		{"ftp://gerrit.example.com/file", "Invalid URL format"},
		{"https://gerrit.example.com/c/demo&id", "dangerous"},
		{"https://gerrit.example.com/c/demo|cat", "dangerous"},
		{"https://gerrit.example.com/c/$(whoami)", "dangerous"},
	}
	for _, tc := range badURLs {
		_, _, err := OpenURLCommand(tc.url)
		assertGitErrKind(t, err, apperr.KindValidation)
		if !strings.Contains(err.Error(), tc.wantMsg) {
			t.Errorf("OpenURLCommand(%q) error = %q, want substring %q", tc.url, err.Error(), tc.wantMsg)
		}
	}

	// ExtractRemoteHostname invalid / missing host cases.
	if got := ExtractRemoteHostname("http://[::1"); got != "" {
		t.Errorf("ExtractRemoteHostname invalid URL = %q, want empty", got)
	}
	if got := ExtractRemoteHostname("not-a-remote"); got != "" {
		t.Errorf("ExtractRemoteHostname plain string = %q, want empty", got)
	}

	// ValidateEmails extra edge cases.
	for _, bad := range []string{"@example.com", "alice@.com", "alice@com.", "alice@nodot"} {
		err := ValidateEmails([]string{bad}, "cc")
		assertGitErrKind(t, err, apperr.KindValidation)
	}

	// RunStreaming failure returns KindGit.
	var outBuf, errBuf bytes.Buffer
	err := RunStreaming(context.Background(), t.TempDir(), nil, &outBuf, &errBuf, "status")
	assertGitErrKind(t, err, apperr.KindGit)
}
