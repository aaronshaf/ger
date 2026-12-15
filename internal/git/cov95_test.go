package git

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/aaronshaf/ger/internal/apperr"
)

func TestCov95RunCancelAndWorkdir(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := Run(ctx, "", "status")
	if err == nil || !strings.Contains(err.Error(), "context canceled") {
		t.Fatalf("Run canceled ctx: %v", err)
	}
	badDir := filepath.Join(t.TempDir(), "missing", "nested")
	_, err = Run(context.Background(), badDir, "status")
	if err == nil {
		t.Fatal("expected Run in invalid workdir to fail")
	}
	assertGitErrKind(t, err, apperr.KindGit)
}

func TestCov95ChangeIDFromHead(t *testing.T) {
	ctx := context.Background()
	repo := initRepo(t)
	if _, err := ChangeIDFromHead(ctx, repo); err == nil {
		t.Fatal("expected missing Change-Id error")
	} else {
		assertGitErrKind(t, err, apperr.KindGit)
	}
	first := "I0123456789abcdef0123456789abcdef01234567"
	second := "I0123456789abcdef0123456789abcdef01234568"
	runGit(t, repo, "commit", "--amend", "-m", "msg\n\nChange-Id: "+first+"\nChange-Id: "+second+"\n")
	got, err := ChangeIDFromHead(ctx, repo)
	if err != nil || got != first {
		t.Fatalf("ChangeIDFromHead = %q err=%v (first match wins)", got, err)
	}
	if _, err := ChangeIDFromHead(ctx, t.TempDir()); err == nil {
		t.Fatal("non-git dir")
	}
}

func TestCov95BuildPushRefspecBranches(t *testing.T) {
	cases := []struct {
		name string
		opts PushSpecOptions
		want []string
	}{
		{"ready", PushSpecOptions{Ready: true}, []string{"ready"}},
		{"private", PushSpecOptions{Private: true}, []string{"private"}},
		{"draft", PushSpecOptions{Draft: true}, []string{"wip"}},
		{"wip", PushSpecOptions{WIP: true}, []string{"wip"}},
		{"reviewers cc", PushSpecOptions{Reviewers: []string{"a@x.com"}, CCs: []string{"b@y.com"}}, []string{"r=a@x.com", "cc=b@y.com"}},
		{"hashtag comma", PushSpecOptions{Hashtags: []string{"a,b"}}, []string{"hashtag=a%2Cb"}},
	}
	for _, tc := range cases {
		spec := BuildPushRefspec("main", tc.opts)
		if !strings.HasPrefix(spec, "refs/for/main") {
			t.Fatalf("%s: %q", tc.name, spec)
		}
		for _, w := range tc.want {
			if !strings.Contains(spec, w) {
				t.Errorf("%s: %q missing %q", tc.name, spec, w)
			}
		}
	}
	if plain := BuildPushRefspec("dev", PushSpecOptions{}); plain != "refs/for/dev" {
		t.Errorf("plain refspec: %q", plain)
	}
}

func TestCov95OpenURLCommandSuccess(t *testing.T) {
	url := "https://gerrit.example.com/c/demo/+/99"
	bin, args, err := OpenURLCommand(url)
	if err != nil || bin == "" || len(args) == 0 || args[len(args)-1] != url {
		t.Fatalf("OpenURLCommand ok: bin=%q args=%v err=%v", bin, args, err)
	}
	switch runtime.GOOS {
	case "darwin":
		if bin != "open" {
			t.Errorf("darwin bin=%q", bin)
		}
	case "windows":
		if bin != "rundll32" {
			t.Errorf("windows bin=%q", bin)
		}
	default:
		if bin != "xdg-open" {
			t.Errorf("unix bin=%q", bin)
		}
	}
	for _, bad := range []string{"`", "$", "{", "}", "[", "]", "\\", "'", "\"", "<", ">"} {
		if _, _, err := OpenURLCommand("https://gerrit.example.com/x" + bad); err == nil {
			t.Errorf("dangerous %q accepted", bad)
		}
	}
}

func TestCov95CommitMsgHookEdges(t *testing.T) {
	ctx := context.Background()
	repo := initRepo(t)
	hooksDir, err := HooksDir(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	hookPath := filepath.Join(hooksDir, "commit-msg")

	if err := os.Mkdir(hookPath, 0o755); err != nil {
		t.Fatal(err)
	}
	okDir, err := HasCommitMsgHook(ctx, repo)
	if runtime.GOOS == "windows" {
		if err != nil {
			t.Fatalf("windows hook dir: %v", err)
		}
	} else if !okDir {
		t.Fatalf("directory with execute bit reports as hook: ok=%v err=%v", okDir, err)
	}
	_ = os.Remove(hookPath)

	if _, err := WriteCommitMsgHook(ctx, repo, "#!/bin/sh\nexit 0\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteCommitMsgHook(ctx, repo, "#!/bin/sh\necho overwritten\n"); err != nil {
		t.Fatalf("overwrite hook: %v", err)
	}
	data, _ := os.ReadFile(hookPath)
	if !strings.Contains(string(data), "overwritten") {
		t.Error("hook not overwritten")
	}

	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		_ = os.Chmod(hookPath, 0o444)
		t.Cleanup(func() { _ = os.Chmod(hookPath, 0o755) })
		_, err = WriteCommitMsgHook(ctx, repo, "#!/bin/sh\necho nope\n")
		if err == nil {
			t.Error("expected write to read-only hook file to fail")
		} else {
			assertGitErrKind(t, err, apperr.KindGit)
		}
		_ = os.Chmod(hookPath, 0o755)
	}

	ok, err := HasCommitMsgHook(ctx, t.TempDir())
	if ok || err == nil {
		t.Fatalf("missing hook outside repo: ok=%v err=%v", ok, err)
	}
}

func TestCov95RunStreamingInvalidDir(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var outBuf, errBuf bytes.Buffer
	err := RunStreaming(ctx, filepath.Join(t.TempDir(), "nope"), nil, &outBuf, &errBuf, "status")
	if err == nil {
		t.Fatal("expected failure")
	}
}

func TestCov95RunEmptyStderrUsesError(t *testing.T) {
	repo := initRepo(t)
	_, err := Run(context.Background(), repo, "rev-parse", "--verify", "refs/heads/no-such-branch-cov95")
	if err == nil {
		t.Fatal("expected rev-parse failure")
	}
	assertGitErrKind(t, err, apperr.KindGit)
}
