package cli

import (
	"strings"
	"testing"

	"github.com/aaronshaf/ger/internal/gerrit"
	"github.com/spf13/cobra"
)

// These cases exercise the less common input and API branches while asserting
// the CLI's user-visible validation and structured output contracts.
func TestCov95CommandEdgeValidation(t *testing.T) {
	setupTestServer(t)
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"drafts format conflict", []string{"drafts", "12345", "--json", "--xml"}, "mutually exclusive"},
		{"cat negative parent", []string{"cat", "12345", "x", "--parent", "-1"}, "positive"},
		{"drafts add empty message", []string{"drafts", "add", "12345", "--file", "x", "-m", "   "}, "Message is required"},
		{"drafts delete empty id", []string{"drafts", "delete", " ", "--change", "12345"}, "draft ID cannot be empty"},
		{"drafts publish bad notify", []string{"drafts", "publish", "12345", "--notify", "sometimes"}, "notify"},
		{"cat invalid patchset", []string{"cat", "12345", "--patchset", "0"}, "positive"},
		{"cat format conflict", []string{"cat", "12345", "--json", "--xml"}, "mutually exclusive"},
		{"review ready wip conflict", []string{"review", "12345", "--ready", "--wip"}, "mutually exclusive"},
		{"review bad label", []string{"review", "12345", "--label", "Code-Review"}, "expected"},
		{"review empty attention entry", []string{"review", "12345", "--add-attention", ""}, "cannot be empty"},
		{"comments conflicting sources", []string{"comments", "12345", "--robot", "--ported"}, "cannot be combined"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := runCLI(t, "", "", tc.args...)
			if r.code == 0 || !strings.Contains(strings.ToLower(r.stderr+r.stdout), strings.ToLower(tc.want)) {
				t.Fatalf("expected failure containing %q, got code=%d stdout=%q stderr=%q", tc.want, r.code, r.stdout, r.stderr)
			}
		})
	}
}

func TestCov95PureEdgeHelpers(t *testing.T) {
	if got := optionalArg(nil); got != "" {
		t.Fatalf("optionalArg(nil) = %q", got)
	}
	if got := optionalArg([]string{"first", "second"}); got != "first" {
		t.Fatalf("optionalArg = %q", got)
	}
	for _, users := range [][]string{{"alice:because"}, {"alice"}} {
		got, err := attentionInputs(users, "review")
		if err != nil || len(got) != 1 || got[0].User != users[0] || got[0].Reason != "review" {
			t.Fatalf("attentionInputs(%v) = %#v, %v", users, got, err)
		}
	}
	if _, err := attentionInputs([]string{"alice", " "}, "why"); err == nil {
		t.Fatal("empty attention input accepted")
	}
	for _, raw := range []string{"NoEquals", "=1", "Code-Review=bad"} {
		if _, err := parseReviewLabels(&cobra.Command{}, 0, 0, []string{raw}); err == nil {
			t.Errorf("parseReviewLabels accepted %q", raw)
		}
	}
	for _, acc := range []gerrit.AccountInfo{{Name: "N"}, {Username: "u"}, {Email: "e"}, {}} {
		_ = attentionSortLabel(attentionRow{key: "fallback", account: acc})
	}
	_ = sortAttentionEntries(map[string]gerrit.AttentionSetEntry{"k": {Reason: "r"}})
}

func TestCov95APIErrorFormats(t *testing.T) {
	for _, mode := range []string{"", "--json", "--xml"} {
		t.Run("drafts "+mode, func(t *testing.T) {
			srv, _ := setupTestServer(t)
			srv.StatusHooks["/drafts"] = 500
			args := []string{"drafts", "12345"}
			if mode != "" {
				args = append(args, mode)
			}
			r := runCLI(t, "", "", args...)
			if r.code == 0 {
				t.Fatalf("expected API failure, got %q", r.stdout)
			}
		})
		t.Run("attention "+mode, func(t *testing.T) {
			srv, _ := setupTestServer(t)
			srv.StatusHooks["/attention"] = 500
			args := []string{"attention", "12345"}
			if mode != "" {
				args = append(args, mode)
			}
			r := runCLI(t, "", "", args...)
			if r.code == 0 {
				t.Fatalf("expected API failure, got %q", r.stdout)
			}
		})
	}
}

func TestCov95CommentsEmptyFormats(t *testing.T) {
	srv, _ := setupTestServer(t)
	srv.Comments["12345"] = map[string][]gerrit.CommentInfo{}
	for _, tc := range []struct{ flag, want string }{{"", "No comments"}, {"--json", `"comments": []`}, {"--xml", "<comment_count>0</comment_count>"}} {
		args := []string{"comments", "12345"}
		if tc.flag != "" {
			args = append(args, tc.flag)
		}
		r := runCLI(t, "", "", args...)
		r.wantCode(t, 0)
		if !strings.Contains(r.stdout, tc.want) {
			t.Errorf("%s output missing %q: %s", tc.flag, tc.want, r.stdout)
		}
	}
}
