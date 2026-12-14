package git

import (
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
		Topic:     "my-topic",
		WIP:       true,
		Reviewers: []string{"alice@example.com"},
		CCs:       []string{"bob@example.com"},
		Hashtags:  []string{"bugfix"},
	})
	want := "refs/for/main%topic=my-topic,wip,r=alice@example.com,cc=bob@example.com,hashtag=bugfix"
	if got != want {
		t.Errorf("got %q, want %q", got, want)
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
