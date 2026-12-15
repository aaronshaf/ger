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
		if strings.Contains(spec, "topic=") && strings.Contains(topic, ",") {
			afterTopic := strings.Split(spec, "topic=")[1]
			if comma := strings.Index(afterTopic, ","); comma > 0 {
				val := afterTopic[:comma]
				if strings.Contains(val, ",") {
					t.Errorf("unescaped comma in topic value: %q", spec)
				}
			}
		}
		if strings.Contains(spec, "hashtag=") && strings.Contains(hashtag, ",") {
			idx := strings.Index(spec, "hashtag=")
			rest := spec[idx+len("hashtag="):]
			if end := strings.Index(rest, ","); end > 0 {
				val := rest[:end]
				if strings.Contains(val, ",") {
					t.Errorf("unescaped comma in hashtag: %q", spec)
				}
			}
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
