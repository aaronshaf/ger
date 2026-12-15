package git

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func FuzzBuildPushRefspec(f *testing.F) {
	f.Add("main", "topic", "tag,one")
	f.Add("feature/x", "", "")
	f.Fuzz(func(t *testing.T, branch, topic, hashtag string) {
		if !utf8.ValidString(branch) || !utf8.ValidString(topic) || !utf8.ValidString(hashtag) {
			t.Skip()
		}
		spec := BuildPushRefspec(branch, PushSpecOptions{
			Topic:    topic,
			Hashtags: []string{hashtag},
			WIP:      true,
		})
		prefix := "refs/for/" + branch + "%"
		if !strings.HasPrefix(spec, prefix) {
			t.Fatalf("unexpected refspec prefix: %q", spec)
		}
		opts := strings.Split(strings.TrimPrefix(spec, prefix), ",")
		wantCount := 2 // wip + hashtag
		if topic != "" {
			wantCount = 3
		}
		if len(opts) != wantCount {
			t.Fatalf("unescaped comma split push options: got %d options %q (want %d) for topic=%q hashtag=%q", len(opts), opts, wantCount, topic, hashtag)
		}
		if topic != "" && strings.Contains(topic, ",") && !strings.Contains(opts[0], "%2C") {
			t.Errorf("expected comma in topic to be %%2C-escaped: %q", opts[0])
		}
		if strings.Contains(hashtag, ",") && !strings.Contains(opts[len(opts)-1], "%2C") {
			t.Errorf("expected comma in hashtag to be %%2C-escaped: %q", opts[len(opts)-1])
		}
	})
}

func FuzzExtractRemoteHostname(f *testing.F) {
	f.Add("https://gerrit.example.com/a/b")
	f.Add("git@gerrit.example.com:org/repo.git")
	f.Add("ssh://user@host:29418/r")
	f.Add("")
	f.Fuzz(func(t *testing.T, raw string) {
		_ = ExtractRemoteHostname(raw)
	})
}

func FuzzParseWorktreeList(f *testing.F) {
	f.Add("worktree /tmp/r\nHEAD abcdef1\nbranch refs/heads/main\n")
	f.Add("garbage\n\n")
	f.Fuzz(func(t *testing.T, raw string) {
		_ = ParseWorktreeList(raw)
	})
}
