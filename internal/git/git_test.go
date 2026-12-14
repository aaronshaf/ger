package git

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestExtractChangeIDFromMessage(t *testing.T) {
	id := "If5a3ae8cb5a107e187447802358417f311d0c4b1"
	msg := "feat: something\n\nDetailed body.\n\nChange-Id: " + id + "\n"
	if got := ExtractChangeIDFromMessage(msg); got != id {
		t.Errorf("got %q, want %q", got, id)
	}
	if got := ExtractChangeIDFromMessage("no footer here"); got != "" {
		t.Errorf("got %q, want empty", got)
	}
}

func TestBuildPushRefspec(t *testing.T) {
	got := BuildPushRefspec("main", PushSpecOptions{
		Topic:     "my,topic",
		WIP:       true,
		Reviewers: []string{"alice@example.com"},
		CCs:       []string{"bob@example.com"},
		Hashtags:  []string{"bug,fix"},
	})
	want := "refs/for/main%topic=my%2Ctopic,wip,r=alice@example.com,cc=bob@example.com,hashtag=bug%2Cfix"
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestHooksDirInWorktree(t *testing.T) {
	ctx := context.Background()
	repo := t.TempDir()
	run := func(dir string, args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Alice", "GIT_AUTHOR_EMAIL=alice@example.com",
			"GIT_COMMITTER_NAME=Alice", "GIT_COMMITTER_EMAIL=alice@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	run(repo, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run(repo, "add", "a.txt")
	run(repo, "commit", "-m", "init")

	wt := filepath.Join(repo, ".ger", "12345")
	run(repo, "worktree", "add", "--detach", wt, "HEAD")

	mainHooks, err := HooksDir(ctx, repo)
	if err != nil {
		t.Fatalf("HooksDir main: %v", err)
	}
	wtHooks, err := HooksDir(ctx, wt)
	if err != nil {
		t.Fatalf("HooksDir worktree: %v", err)
	}
	realMain, _ := filepath.EvalSymlinks(mainHooks)
	realWT, _ := filepath.EvalSymlinks(wtHooks)
	if realMain != realWT {
		t.Errorf("worktree HooksDir = %q, want common hooks dir %q", realWT, realMain)
	}

	// HooksDir must fail outside a git repository.
	if _, err := HooksDir(ctx, t.TempDir()); err == nil {
		t.Error("expected HooksDir outside git repo to fail")
	}
}

func TestExtractRemoteHostname(t *testing.T) {
	cases := []struct {
		url  string
		want string
	}{
		{"https://gerrit.example.com/a/repo", "gerrit.example.com"},
		{"ssh://alice@gerrit.example.com:29418/repo", "gerrit.example.com"},
		{"git@gerrit.example.com:org/repo.git", "gerrit.example.com"},
	}
	for _, tc := range cases {
		if got := ExtractRemoteHostname(tc.url); got != tc.want {
			t.Errorf("ExtractRemoteHostname(%q) = %q, want %q", tc.url, got, tc.want)
		}
	}
}

func TestValidateGitSafeAndRef(t *testing.T) {
	if err := ValidateGitSafe("review/12345", "branch"); err != nil {
		t.Errorf("valid branch rejected: %v", err)
	}
	for _, bad := range []string{"", "-evil", "a..b", "a;rm -rf /", "a b"} {
		if err := ValidateGitSafe(bad, "branch"); err == nil {
			t.Errorf("bad git identifier %q accepted", bad)
		}
	}
	if err := ValidateGerritRef("refs/changes/45/12345/3"); err != nil {
		t.Errorf("valid ref rejected: %v", err)
	}
	if err := ValidateGerritRef("refs/heads/main"); err == nil {
		t.Error("non-gerrit ref accepted")
	}
}

func TestParseWorktreeList(t *testing.T) {
	raw := `worktree /repo
HEAD 1234567890abcdef
branch refs/heads/main

worktree /repo/.ger/12345
HEAD fedcba0987654321
detached
`
	entries := ParseWorktreeList(raw)
	if len(entries) != 2 {
		t.Fatalf("got %d entries, want 2", len(entries))
	}
	if entries[0].IsGerManaged || entries[0].Branch != "main" || entries[0].Head != "1234567" {
		t.Errorf("unexpected main entry: %+v", entries[0])
	}
	if !entries[1].IsGerManaged || !entries[1].IsDetached || entries[1].Head != "fedcba0" {
		t.Errorf("unexpected ger worktree entry: %+v", entries[1])
	}
}

func TestValidateEmails(t *testing.T) {
	if err := ValidateEmails([]string{"alice@example.com"}, "reviewer"); err != nil {
		t.Errorf("valid email rejected: %v", err)
	}
	if err := ValidateEmails([]string{"not-an-email"}, "reviewer"); err == nil {
		t.Error("invalid email accepted")
	}
	if err := ValidateEmails([]string{"a@b.com,ready"}, "reviewer"); err == nil {
		t.Error("comma-injected email accepted")
	}
}

func TestOpenURLCommand(t *testing.T) {
	bin, args, err := OpenURLCommand("https://gerrit.example.com/c/demo/+/12345")
	if err != nil || bin == "" || len(args) == 0 {
		t.Fatalf("OpenURLCommand failed: bin=%q args=%v err=%v", bin, args, err)
	}
	if _, _, err := OpenURLCommand("http://gerrit.example.com/c/demo/+/12345"); err == nil {
		t.Error("expected http URL to be rejected")
	}
	if _, _, err := OpenURLCommand("https://gerrit.example.com/c/demo;whoami"); err == nil || !strings.Contains(err.Error(), "dangerous") {
		t.Errorf("expected shell metacharacter rejection, got: %v", err)
	}
}
