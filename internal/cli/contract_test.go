package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/aaronshaf/ger/internal/apperr"
	"github.com/aaronshaf/ger/internal/gerrit"
	"github.com/aaronshaf/ger/internal/output"
)

var validXMLTagRe = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

func collectCommands(root *cobra.Command) []*cobra.Command {
	var out []*cobra.Command
	var walk func(cmd *cobra.Command)
	walk = func(cmd *cobra.Command) {
		for _, sub := range cmd.Commands() {
			if sub.Name() == "help" || sub.Name() == "completion" {
				continue
			}
			out = append(out, sub)
			walk(sub)
		}
	}
	walk(root)
	return out
}

func commandTokens(cmd *cobra.Command) []string {
	parts := strings.Fields(cmd.CommandPath())
	if len(parts) > 0 {
		return parts[1:] // strip root "ger"
	}
	return parts
}

func TestAllCommandsHelpAndFlagHygiene(t *testing.T) {
	cmds := collectCommands(newRoot(&Env{}))
	if len(cmds) == 0 {
		t.Fatal("expected commands on root, got none")
	}

	for _, c := range cmds {
		tokens := commandTokens(c)
		name := strings.Join(tokens, " ")

		t.Run("help/"+name, func(t *testing.T) {
			args := append(append([]string(nil), tokens...), "--help")
			r := runCLI(t, "", "", args...)
			r.wantCode(t, apperr.ExitOK)
			if strings.TrimSpace(r.stdout) == "" {
				t.Fatalf("%s --help produced empty stdout", name)
			}
		})

		hasJSON := c.Flags().Lookup("json") != nil
		hasXML := c.Flags().Lookup("xml") != nil

		if hasJSON && hasXML {
			t.Run("mutually-exclusive/"+name, func(t *testing.T) {
				args := append([]string(nil), tokens...)
				var posArgs []string
				for i := 1; i <= 4 && c.Args != nil && c.Args(c, posArgs) != nil; i++ {
					posArgs = append(posArgs, "arg"+string(rune('0'+i)))
				}
				args = append(args, posArgs...)
				args = append(args, "--json", "--xml")
				r := runCLI(t, "", "", args...)
				r.wantCode(t, apperr.ExitUsage)
				if !strings.Contains(r.stderr, "mutually exclusive") {
					t.Errorf("%s --json --xml stderr = %q, want mutually exclusive message", name, r.stderr)
				}
			})
		}

		if hasXML {
			t.Run("xmlTag/"+name, func(t *testing.T) {
				tag := xmlResultTag(c)
				if !validXMLTagRe.MatchString(tag) {
					t.Errorf("%s xmlResultTag = %q, want match %s", name, tag, validXMLTagRe.String())
				}
				if c.Annotations == nil || c.Annotations["xmlTag"] == "" {
					t.Errorf("%s registers --xml without non-empty Annotations[\"xmlTag\"]", name)
				}
			})
		}
	}
}

func assertValidXML(t *testing.T, label, raw string) {
	t.Helper()
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		t.Fatalf("%s: empty XML output", label)
	}
	if !strings.HasPrefix(trimmed, "<?xml ") {
		t.Errorf("%s: missing XML declaration:\n%s", label, raw)
	}
	dec := xml.NewDecoder(strings.NewReader(trimmed))
	for {
		_, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("%s: invalid XML: %v\noutput:\n%s", label, err, raw)
		}
	}
}

func TestStrictXMLWellFormednessAcrossCommands(t *testing.T) {
	t.Run("all wired XML commands", func(t *testing.T) {
		srv, _ := setupTestServer(t)
		_ = srv
		nonGitDir := t.TempDir()
		repoDir := initTempGitRepo(t, "feat: test\n\nChange-Id: I0123456789abcdef0123456789abcdef01234567")

		cases := []struct {
			name    string
			workDir string
			stdin   string
			args    []string
		}{
			{"status", nonGitDir, "", []string{"status", "--xml"}},
			{"doctor", nonGitDir, "", []string{"doctor", "--xml"}},
			{"show", "", "", []string{"show", "12345", "--xml"}},
			{"show --no-diff", "", "", []string{"show", "12345", "--no-diff", "--xml"}},
			{"diff", "", "", []string{"diff", "12345", "--xml"}},
			{"diff --files-only", "", "", []string{"diff", "12345", "--files-only", "--xml"}},
			{"diff --base 2", "", "", []string{"diff", "12345", "--base", "2", "--xml"}},
			{"revisions", "", "", []string{"revisions", "12345", "--xml"}},
			{"related", "", "", []string{"related", "12345", "--xml"}},
			{"comments", "", "", []string{"comments", "12345", "--xml"}},
			{"comments --unresolved", "", "", []string{"comments", "12345", "--unresolved", "--xml"}},
			{"comments --robot", "", "", []string{"comments", "12345", "--robot", "--xml"}},
			{"comment -m", "", "", []string{"comment", "12345", "-m", "looks good", "--xml"}},
			{"comment --reply-to", "", "", []string{"comment", "12345", "--reply-to", "c_commit_ps1", "-m", "addressed", "--xml"}},
			{"comment --batch", "", `[{"file":"src/cache.go","line":5,"message":"batch"},{"in_reply_to":"c_commit_ps1","message":"done"}]`, []string{"comment", "12345", "--batch", "--xml"}},
			{"review", "", "", []string{"review", "12345", "--code-review", "1", "-m", "lgtm", "--xml"}},
			{"vote", "", "", []string{"vote", "12345", "--code-review", "1", "--xml"}},
			{"list", "", "", []string{"list", "--xml"}},
			{"mine", "", "", []string{"mine", "--xml"}},
			{"incoming", "", "", []string{"incoming", "--xml"}},
			{"search", "", "", []string{"search", "is:open", "--xml"}},
			{"abandon", "", "", []string{"abandon", "12345", "-m", "closing", "--xml"}},
			{"restore", "", "", []string{"restore", "12345", "-m", "reopening", "--xml"}},
			{"set-wip", "", "", []string{"set-wip", "12345", "-m", "wip", "--xml"}},
			{"set-ready", "", "", []string{"set-ready", "12345", "-m", "ready", "--xml"}},
			{"rebase", "", "", []string{"rebase", "12345", "--xml"}},
			{"submit", "", "", []string{"submit", "12345", "--xml"}},
			{"topic", "", "", []string{"topic", "12345", "--xml"}},
			{"hashtags", "", "", []string{"hashtags", "12345", "--xml"}},
			{"attention", "", "", []string{"attention", "12345", "--xml"}},
			{"files", "", "", []string{"files", "12345", "--xml"}},
			{"reviewers", "", "", []string{"reviewers", "12345", "--xml"}},
			{"add-reviewer", "", "", []string{"add-reviewer", "bob@example.com", "-c", "12345", "--xml"}},
			{"remove-reviewer", "", "", []string{"remove-reviewer", "bob@example.com", "-c", "12345", "--xml"}},
			{"projects", "", "", []string{"projects", "--xml"}},
			{"groups", "", "", []string{"groups", "--xml"}},
			{"groups-show", "", "", []string{"groups-show", "reviewers", "--xml"}},
			{"groups-members", "", "", []string{"groups-members", "reviewers", "--xml"}},
			{"retrigger", "", "", []string{"retrigger", "12345", "--xml"}},
			{"extract-url", "", "", []string{"extract-url", "jenkins", "12345", "--xml"}},
			{"failures", "", "", []string{"failures", "12345", "--xml"}},
			{"analyze", "", "", []string{"analyze", "--xml"}},
			{"trees", repoDir, "", []string{"trees", "--xml"}},
			{"drafts", "", "", []string{"drafts", "12345", "--xml"}},
			{"drafts add", "", "", []string{"drafts", "add", "12345", "--file", "src/cache.go", "--line", "5", "-m", "xml draft", "--xml"}},
			{"drafts delete", "", "", []string{"drafts", "delete", "d_ps3_1", "-c", "12345", "--xml"}},
			{"drafts publish", "", "", []string{"drafts", "publish", "12345", "-m", "publishing", "--xml"}},
			{"cat", "", "", []string{"cat", "12345", "src/cache.go", "--xml"}},
			{"comments ported", "", "", []string{"comments", "12345", "--ported", "--xml"}},
			{"private set", "", "", []string{"private", "12345", "-m", "hide", "--xml"}},
			{"private remove", "", "", []string{"private", "12345", "--remove", "-m", "show", "--xml"}},
			{"move", "", "", []string{"move", "12345", "--branch", "release", "--xml"}},
			{"cherry-pick", "", "", []string{"cherry-pick", "12345", "--branch", "release", "--xml"}},
			{"revert", "", "", []string{"revert", "12345", "-m", "reverting", "--xml"}},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				r := runCLI(t, tc.workDir, tc.stdin, tc.args...)
				r.wantCode(t, apperr.ExitOK)
				assertValidXML(t, tc.name, r.stdout)
			})
		}
	})

	t.Run("adversarial XML payloads", func(t *testing.T) {
		srv, _ := setupTestServer(t)
		evil := "evil ]]> <script>&\"'\x00\x0b\x0c 日本語 🚀"

		ch := srv.Changes["12345"]
		ch.Subject = evil
		ch.Topic = evil
		ch.Project = "proj-" + evil
		ch.Owner.Name = evil
		ch.Revisions["rev3sha"].Description = evil
		ch.Revisions["rev3sha"].Uploader.Name = evil

		srv.Comments["12345"]["src/"+evil+".go"] = []gerrit.CommentInfo{
			{
				ID:         "c_evil",
				PatchSet:   3,
				Line:       1,
				Side:       "REVISION",
				Message:    evil,
				Author:     &gerrit.AccountInfo{AccountID: 1002, Name: evil, Email: "bob+<tag>@example.com"},
				Updated:    "2026-01-12 15:30:00.000000000",
				Unresolved: gerrit.BoolPtr(true),
			},
		}
		srv.Messages["12345"] = append(srv.Messages["12345"], gerrit.MessageInfo{
			ID:             "m_evil",
			Author:         &gerrit.AccountInfo{AccountID: 1002, Name: evil},
			Date:           "2026-01-12 15:40:00.000000000",
			RevisionNumber: 3,
			Message:        evil,
		})
		srv.Patches["12345"] = "diff --git a/x b/x\n+" + evil + "\n"
		srv.Reviewers["12345"] = []gerrit.ReviewerListItem{
			{
				AccountID: 1002,
				Name:      evil,
				Email:     "bob+<tag>@example.com",
				Username:  evil,
				Approvals: map[string]string{"Code-Review": evil},
			},
		}
		srv.AttentionSet["12345"] = map[string]gerrit.AttentionSetEntry{
			"1001": {
				Account:    gerrit.AccountInfo{AccountID: 1001, Name: evil, Email: "alice+<tag>@example.com", Username: evil},
				LastUpdate: "2026-01-12 08:00:00.000000000",
				Reason:     evil,
			},
		}
		srv.RelatedChanges["12345"].Changes[0].Commit.Subject = evil

		cmds := [][]string{
			{"show", "12345", "--xml"},
			{"comments", "12345", "--xml"},
			{"list", "--xml"},
			{"search", "is:open", "--xml"},
			{"reviewers", "12345", "--xml"},
			{"attention", "12345", "--xml"},
			{"related", "12345", "--xml"},
			{"revisions", "12345", "--xml"},
		}
		for _, args := range cmds {
			label := strings.Join(args, " ")
			r := runCLI(t, "", "", args...)
			r.wantCode(t, apperr.ExitOK)
			assertValidXML(t, label, r.stdout)
			if strings.ContainsAny(r.stdout, "\x00\x0b\x0c") {
				t.Errorf("%s: XML output still contains illegal control bytes", label)
			}
			if !strings.Contains(r.stdout, "日本語 🚀") {
				t.Errorf("%s: XML output lost UTF-8 content", label)
			}
		}
	})

	t.Run("XML error envelopes", func(t *testing.T) {
		setupTestServer(t)

		errCases := []struct {
			args []string
			code int
		}{
			{[]string{"show", "99999", "--xml"}, apperr.ExitNotFound},
			{[]string{"comments", "99999", "--xml"}, apperr.ExitNotFound},
			{[]string{"review", "99999", "-m", "hi", "--xml"}, apperr.ExitNotFound},
			{[]string{"comment", "12345", "--reply-to", "bad]]><script>&\x00", "-m", "hi", "--xml"}, apperr.ExitNotFound},
		}
		for _, tc := range errCases {
			label := strings.Join(tc.args, " ")
			r := runCLI(t, "", "", tc.args...)
			r.wantCode(t, tc.code)
			assertValidXML(t, label, r.stdout)
			r.wantOut(t, "<status>error</status>", "<error>")
		}
	})
}

func parseJSONObject(t *testing.T, label, raw string) map[string]any {
	t.Helper()
	var obj map[string]any
	if err := json.Unmarshal([]byte(raw), &obj); err != nil {
		t.Fatalf("%s: invalid JSON object: %v\noutput:\n%s", label, err, raw)
	}
	if obj == nil {
		t.Fatalf("%s: JSON decoded to nil map\noutput:\n%s", label, raw)
	}
	return obj
}

func assertNonNullList(t *testing.T, label string, obj map[string]any, key string) []any {
	t.Helper()
	val, exists := obj[key]
	if !exists {
		t.Fatalf("%s: missing key %q in JSON: %v", label, key, obj)
	}
	if val == nil {
		t.Fatalf("%s: key %q is null, want []", label, key)
	}
	arr, ok := val.([]any)
	if !ok {
		t.Fatalf("%s: key %q has type %T, want []any", label, key, val)
	}
	return arr
}

func TestStrictJSONContractsAcrossCommands(t *testing.T) {
	t.Run("empty dataset non-null list fields", func(t *testing.T) {
		srv, _ := setupTestServer(t)
		repoDir := initTempGitRepo(t, "chore: empty\n\nChange-Id: I5555555555555555555555555555555555555555")

		srv.Changes["55555"] = &gerrit.ChangeInfo{
			ID:       "demo-repo~main~I5555555555555555555555555555555555555555",
			Project:  "demo-repo",
			Branch:   "main",
			ChangeID: "I5555555555555555555555555555555555555555",
			Subject:  "empty change",
			Status:   "NEW",
			Number:   55555,
			Owner:    &gerrit.AccountInfo{AccountID: 1001, Name: "Alice Example", Email: "alice@example.com", Username: "alice"},
		}
		srv.Hashtags["55555"] = nil
		srv.Files["55555"] = map[string]gerrit.FileInfo{}
		srv.Groups["empty-grp"] = gerrit.GroupDetailInfo{
			GroupInfo: gerrit.GroupInfo{ID: "uuid-empty", Name: "empty-grp"},
		}

		// show 55555
		r := runCLI(t, "", "", "show", "55555", "--no-diff", "--json")
		r.wantCode(t, apperr.ExitOK)
		obj := parseJSONObject(t, "show 55555", r.stdout)
		assertNonNullList(t, "show 55555", obj, "comments")
		assertNonNullList(t, "show 55555", obj, "messages")
		chObj := obj["change"].(map[string]any)
		assertNonNullList(t, "show 55555 change", chObj, "reviewers")
		assertNonNullList(t, "show 55555 change", chObj, "ccs")

		// comments 55555
		r = runCLI(t, "", "", "comments", "55555", "--json")
		r.wantCode(t, apperr.ExitOK)
		assertNonNullList(t, "comments 55555", parseJSONObject(t, "comments 55555", r.stdout), "comments")

		// diff 55555 --files-only & files 55555
		r = runCLI(t, "", "", "diff", "55555", "--files-only", "--json")
		r.wantCode(t, apperr.ExitOK)
		assertNonNullList(t, "diff --files-only 55555", parseJSONObject(t, "diff --files-only 55555", r.stdout), "files")

		r = runCLI(t, "", "", "files", "55555", "--json")
		r.wantCode(t, apperr.ExitOK)
		assertNonNullList(t, "files 55555", parseJSONObject(t, "files 55555", r.stdout), "files")

		// drafts 55555 & comments 55555 --ported
		r = runCLI(t, "", "", "drafts", "55555", "--json")
		r.wantCode(t, apperr.ExitOK)
		assertNonNullList(t, "drafts 55555", parseJSONObject(t, "drafts 55555", r.stdout), "drafts")

		r = runCLI(t, "", "", "comments", "55555", "--ported", "--json")
		r.wantCode(t, apperr.ExitOK)
		assertNonNullList(t, "comments --ported 55555", parseJSONObject(t, "comments --ported 55555", r.stdout), "comments")

		// reviewers 55555
		r = runCLI(t, "", "", "reviewers", "55555", "--json")
		r.wantCode(t, apperr.ExitOK)
		assertNonNullList(t, "reviewers 55555", parseJSONObject(t, "reviewers 55555", r.stdout), "reviewers")

		// revisions 55555
		r = runCLI(t, "", "", "revisions", "55555", "--json")
		r.wantCode(t, apperr.ExitOK)
		assertNonNullList(t, "revisions 55555", parseJSONObject(t, "revisions 55555", r.stdout), "revisions")

		// related 55555
		r = runCLI(t, "", "", "related", "55555", "--json")
		r.wantCode(t, apperr.ExitOK)
		relObj := parseJSONObject(t, "related 55555", r.stdout)
		assertNonNullList(t, "related 55555", relObj, "related")
		assertNonNullList(t, "related 55555", relObj, "submitted_together")

		// hashtags 55555
		r = runCLI(t, "", "", "hashtags", "55555", "--json")
		r.wantCode(t, apperr.ExitOK)
		assertNonNullList(t, "hashtags 55555", parseJSONObject(t, "hashtags 55555", r.stdout), "hashtags")

		// attention 55555
		r = runCLI(t, "", "", "attention", "55555", "--json")
		r.wantCode(t, apperr.ExitOK)
		assertNonNullList(t, "attention 55555", parseJSONObject(t, "attention 55555", r.stdout), "attention_set")

		// extract-url 55555
		r = runCLI(t, "", "", "extract-url", "nonexistent", "55555", "--json")
		r.wantCode(t, apperr.ExitOK)
		assertNonNullList(t, "extract-url 55555", parseJSONObject(t, "extract-url 55555", r.stdout), "urls")

		// trees (empty)
		r = runCLI(t, repoDir, "", "trees", "--json")
		r.wantCode(t, apperr.ExitOK)
		assertNonNullList(t, "trees", parseJSONObject(t, "trees", r.stdout), "worktrees")

		// doctor
		r = runCLI(t, repoDir, "", "doctor", "--json")
		r.wantCode(t, apperr.ExitOK)
		checks := assertNonNullList(t, "doctor", parseJSONObject(t, "doctor", r.stdout), "checks")
		if len(checks) == 0 {
			t.Error("doctor checks list unexpectedly empty")
		}

		// groups-show & groups-members empty
		r = runCLI(t, "", "", "groups-members", "empty-grp", "--json")
		r.wantCode(t, apperr.ExitOK)
		assertNonNullList(t, "groups-members empty", parseJSONObject(t, "groups-members empty", r.stdout), "members")

		r = runCLI(t, "", "", "groups-show", "empty-grp", "--json")
		r.wantCode(t, apperr.ExitOK)
		gObj := parseJSONObject(t, "groups-show empty", r.stdout)["group"].(map[string]any)
		assertNonNullList(t, "groups-show empty", gObj, "members")
		assertNonNullList(t, "groups-show empty", gObj, "subgroups")

		// Empty server collections for list/mine/incoming/team/search/projects/groups/analyze
		srv.Changes = map[string]*gerrit.ChangeInfo{}
		srv.Projects = map[string]gerrit.ProjectInfo{}
		srv.Groups = map[string]gerrit.GroupDetailInfo{}

		for _, args := range [][]string{
			{"list", "--json"},
			{"mine", "--json"},
			{"incoming", "--json"},
			{"team", "--json"},
			{"search", "is:open", "--json"},
		} {
			label := strings.Join(args, " ")
			r = runCLI(t, "", "", args...)
			r.wantCode(t, apperr.ExitOK)
			assertNonNullList(t, label, parseJSONObject(t, label, r.stdout), "changes")
		}

		r = runCLI(t, "", "", "projects", "--json")
		r.wantCode(t, apperr.ExitOK)
		assertNonNullList(t, "projects empty", parseJSONObject(t, "projects empty", r.stdout), "projects")

		r = runCLI(t, "", "", "groups", "--json")
		r.wantCode(t, apperr.ExitOK)
		assertNonNullList(t, "groups empty", parseJSONObject(t, "groups empty", r.stdout), "groups")

		r = runCLI(t, "", "", "analyze", "--json")
		r.wantCode(t, apperr.ExitOK)
		aObj := parseJSONObject(t, "analyze empty", r.stdout)
		assertNonNullList(t, "analyze empty", aObj, "byRepo")
		assertNonNullList(t, "analyze empty", aObj, "byAuthor")
		assertNonNullList(t, "analyze empty", aObj, "timeline")
	})

	t.Run("populated success JSON across all --json commands", func(t *testing.T) {
		setupTestServer(t)
		repoDir := initTempGitRepo(t, "feat: populated\n\nChange-Id: I0123456789abcdef0123456789abcdef01234567")

		cases := []struct {
			name    string
			workDir string
			stdin   string
			args    []string
		}{
			{"status", "", "", []string{"status", "--json"}},
			{"doctor", repoDir, "", []string{"doctor", "--json"}},
			{"show", "", "", []string{"show", "12345", "--json"}},
			{"diff", "", "", []string{"diff", "12345", "--json"}},
			{"diff --files-only", "", "", []string{"diff", "12345", "--files-only", "--json"}},
			{"revisions", "", "", []string{"revisions", "12345", "--json"}},
			{"related", "", "", []string{"related", "12345", "--json"}},
			{"comments", "", "", []string{"comments", "12345", "--json"}},
			{"comment", "", "", []string{"comment", "12345", "-m", "hello", "--json"}},
			{"review", "", "", []string{"review", "12345", "--code-review", "1", "-m", "ok", "--json"}},
			{"vote", "", "", []string{"vote", "12345", "--code-review", "1", "--json"}},
			{"list", "", "", []string{"list", "--json"}},
			{"mine", "", "", []string{"mine", "--json"}},
			{"incoming", "", "", []string{"incoming", "--json"}},
			{"team", "", "", []string{"team", "--json"}},
			{"search", "", "", []string{"search", "is:open", "--json"}},
			{"abandon", "", "", []string{"abandon", "12345", "--json"}},
			{"restore", "", "", []string{"restore", "12345", "--json"}},
			{"set-wip", "", "", []string{"set-wip", "12345", "--json"}},
			{"set-ready", "", "", []string{"set-ready", "12345", "--json"}},
			{"rebase", "", "", []string{"rebase", "12345", "--json"}},
			{"submit", "", "", []string{"submit", "12345", "--json"}},
			{"topic", "", "", []string{"topic", "12345", "--json"}},
			{"hashtags", "", "", []string{"hashtags", "12345", "--json"}},
			{"attention", "", "", []string{"attention", "12345", "--json"}},
			{"attention add", "", "", []string{"attention", "add", "bob", "-c", "12345", "--json"}},
			{"attention remove", "", "", []string{"attention", "remove", "bob", "-c", "12345", "--json"}},
			{"files", "", "", []string{"files", "12345", "--json"}},
			{"reviewers", "", "", []string{"reviewers", "12345", "--json"}},
			{"add-reviewer", "", "", []string{"add-reviewer", "bob@example.com", "-c", "12345", "--json"}},
			{"remove-reviewer", "", "", []string{"remove-reviewer", "bob@example.com", "-c", "12345", "--json"}},
			{"projects", "", "", []string{"projects", "--json"}},
			{"groups", "", "", []string{"groups", "--json"}},
			{"groups-show", "", "", []string{"groups-show", "reviewers", "--json"}},
			{"groups-members", "", "", []string{"groups-members", "reviewers", "--json"}},
			{"retrigger", "", "", []string{"retrigger", "12345", "--json"}},
			{"extract-url", "", "", []string{"extract-url", "jenkins", "12345", "--json"}},
			{"failures", "", "", []string{"failures", "12345", "--json"}},
			{"install-hook", repoDir, "", []string{"install-hook", "--json"}},
			{"tree cleanup", repoDir, "", []string{"tree", "cleanup", "--json"}},
			{"trees", repoDir, "", []string{"trees", "--json"}},
			{"analyze", "", "", []string{"analyze", "--json"}},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				r := runCLI(t, tc.workDir, tc.stdin, tc.args...)
				r.wantCode(t, apperr.ExitOK)
				obj := parseJSONObject(t, tc.name, r.stdout)
				if _, ok := obj["status"]; !ok && tc.name != "analyze" {
					t.Errorf("%s: missing status field in JSON: %v", tc.name, obj)
				}
			})
		}
	})

	t.Run("error JSON envelopes across --json commands", func(t *testing.T) {
		srv, _ := setupTestServer(t)

		notFoundCases := [][]string{
			{"show", "99999", "--json"},
			{"diff", "99999", "--json"},
			{"revisions", "99999", "--json"},
			{"related", "99999", "--json"},
			{"comments", "99999", "--json"},
			{"comment", "99999", "-m", "hi", "--json"},
			{"review", "99999", "-m", "hi", "--json"},
			{"vote", "99999", "--code-review", "1", "--json"},
			{"abandon", "99999", "--json"},
			{"restore", "99999", "--json"},
			{"set-ready", "99999", "--json"},
			{"set-wip", "99999", "--json"},
			{"rebase", "99999", "--json"},
			{"submit", "99999", "--json"},
			{"topic", "99999", "newtopic", "--json"},
			{"hashtags", "99999", "--json"},
			{"attention", "99999", "--json"},
			{"files", "99999", "--json"},
			{"reviewers", "99999", "--json"},
			{"groups-show", "nonexistent", "--json"},
			{"groups-members", "nonexistent", "--json"},
			{"extract-url", "foo", "99999", "--json"},
			{"failures", "99999", "--json"},
			{"retrigger", "99999", "--json"},
		}
		for _, args := range notFoundCases {
			label := strings.Join(args, " ")
			r := runCLI(t, "", "", args...)
			r.wantCode(t, apperr.ExitNotFound)
			obj := parseJSONObject(t, label, r.stdout)
			if obj["status"] != "error" {
				t.Errorf("%s: status = %v, want \"error\"", label, obj["status"])
			}
			errMsg, ok := obj["error"].(string)
			if !ok || strings.TrimSpace(errMsg) == "" {
				t.Errorf("%s: error = %v, want non-empty string", label, obj["error"])
			}
		}

		// Usage/validation/git error JSON envelopes on remaining --json commands
		nonGitDir := t.TempDir()
		nonChangeErrCases := []struct {
			args []string
			code int
		}{
			{[]string{"attention", "add", "bob", "--json"}, apperr.ExitUsage},
			{[]string{"attention", "remove", "bob", "--json"}, apperr.ExitUsage},
			{[]string{"add-reviewer", "bob", "--json"}, apperr.ExitUsage},
			{[]string{"remove-reviewer", "bob", "--json"}, apperr.ExitUsage},
			{[]string{"install-hook", "--json"}, apperr.ExitError},
			{[]string{"trees", "--json"}, apperr.ExitError},
			{[]string{"tree", "setup", "12345", "--json"}, apperr.ExitError},
			{[]string{"tree", "cleanup", "--json"}, apperr.ExitError},
			{[]string{"tree", "rebase", "--json"}, apperr.ExitError},
			{[]string{"workspace", "12345", "--json"}, apperr.ExitError},
		}
		for _, tc := range nonChangeErrCases {
			label := strings.Join(tc.args, " ")
			r := runCLI(t, nonGitDir, "", tc.args...)
			r.wantCode(t, tc.code)
			obj := parseJSONObject(t, label, r.stdout)
			if obj["status"] != "error" {
				t.Errorf("%s: status = %v, want \"error\"", label, obj["status"])
			}
			errMsg, ok := obj["error"].(string)
			if !ok || strings.TrimSpace(errMsg) == "" {
				t.Errorf("%s: error = %v, want non-empty string", label, obj["error"])
			}
		}

		// Server 500 error JSON envelopes for list/search/projects/groups/analyze
		srv.StatusHooks["/changes/"] = http.StatusInternalServerError
		srv.StatusHooks["/projects/"] = http.StatusInternalServerError
		srv.StatusHooks["/groups/"] = http.StatusInternalServerError
		for _, args := range [][]string{
			{"list", "--json"},
			{"mine", "--json"},
			{"incoming", "--json"},
			{"team", "--json"},
			{"search", "is:open", "--json"},
			{"projects", "--json"},
			{"groups", "--json"},
			{"analyze", "--json"},
		} {
			label := strings.Join(args, " ")
			r := runCLI(t, "", "", args...)
			r.wantCode(t, apperr.ExitNetwork)
			obj := parseJSONObject(t, label, r.stdout)
			if obj["status"] != "error" {
				t.Errorf("%s: status = %v, want \"error\"", label, obj["status"])
			}
			errMsg, ok := obj["error"].(string)
			if !ok || strings.TrimSpace(errMsg) == "" {
				t.Errorf("%s: error = %v, want non-empty string", label, obj["error"])
			}
		}
		delete(srv.StatusHooks, "/changes/")
		delete(srv.StatusHooks, "/projects/")
		delete(srv.StatusHooks, "/groups/")

		// status --json when auth fails returns status=error, connected=false
		srv.StatusHooks["/accounts/self"] = http.StatusUnauthorized
		r := runCLI(t, "", "", "status", "--json")
		r.wantCode(t, apperr.ExitAuth)
		sObj := parseJSONObject(t, "status 401", r.stdout)
		if sObj["status"] != "error" {
			t.Errorf("status 401: status = %v, want \"error\"", sObj["status"])
		}
		// status --json with missing config returns standard error JSON envelope
		t.Setenv("GER_CONFIG_DIR", t.TempDir())
		r = runCLI(t, "", "", "status", "--json")
		r.wantCode(t, apperr.ExitConfig)
		sCfgObj := parseJSONObject(t, "status missing config", r.stdout)
		if sCfgObj["status"] != "error" {
			t.Errorf("status missing config: status = %v, want \"error\"", sCfgObj["status"])
		}
		if errMsg, ok := sCfgObj["error"].(string); !ok || errMsg == "" {
			t.Errorf("status missing config: error = %v, want non-empty string", sCfgObj["error"])
		}
		// doctor --json with missing config returns status=fail, non-null checks
		r = runCLI(t, "", "", "doctor", "--json")
		r.wantCode(t, apperr.ExitError)
		dObj := parseJSONObject(t, "doctor fail", r.stdout)
		if dObj["status"] != "fail" {
			t.Errorf("doctor fail: status = %v, want \"fail\"", dObj["status"])
		}
		assertNonNullList(t, "doctor fail", dObj, "checks")

		// Verify ErrorJSON helper directly produces status=error and non-empty error
		ej := parseJSONObject(t, "ErrorJSON", output.ErrorJSON("boom"))
		if ej["status"] != "error" || ej["error"] != "boom" {
			t.Errorf("ErrorJSON unexpected: %v", ej)
		}
	})
}

func TestExitCodeMatrix(t *testing.T) {
	t.Run("0 success", func(t *testing.T) {
		setupTestServer(t)
		runCLI(t, "", "", "status").wantCode(t, apperr.ExitOK)
		runCLI(t, "", "", "show", "12345").wantCode(t, apperr.ExitOK)
	})

	t.Run("2 missing or broken config", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("GER_CONFIG_DIR", "")
		t.Setenv("GERRIT_HOST", "")
		t.Setenv("GERRIT_USERNAME", "")
		t.Setenv("GERRIT_PASSWORD", "")

		runCLI(t, "", "", "show", "12345").wantCode(t, apperr.ExitConfig)

		gerDir := filepath.Join(home, ".ger")
		if err := os.MkdirAll(gerDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(gerDir, "config.json"), []byte("{broken"), 0o600); err != nil {
			t.Fatal(err)
		}
		runCLI(t, "", "", "show", "12345").wantCode(t, apperr.ExitConfig)
	})

	t.Run("3 auth error 401 and 403", func(t *testing.T) {
		srv, _ := setupTestServer(t)

		srv.StatusHooks["/changes/"] = http.StatusUnauthorized
		runCLI(t, "", "", "show", "12345").wantCode(t, apperr.ExitAuth)

		srv.StatusHooks["/changes/"] = http.StatusForbidden
		runCLI(t, "", "", "show", "12345").wantCode(t, apperr.ExitAuth)
	})

	t.Run("4 server 500 and network error", func(t *testing.T) {
		srv, _ := setupTestServer(t)

		srv.StatusHooks["/changes/"] = http.StatusInternalServerError
		runCLI(t, "", "", "show", "12345").wantCode(t, apperr.ExitNetwork)

		delete(srv.StatusHooks, "/changes/")
		srv.Close()
		runCLI(t, "", "", "show", "12345").wantCode(t, apperr.ExitNetwork)
	})

	t.Run("5 not found", func(t *testing.T) {
		setupTestServer(t)
		runCLI(t, "", "", "show", "99999").wantCode(t, apperr.ExitNotFound)
		runCLI(t, "", "", "comment", "12345", "--reply-to", "nonexistent", "-m", "hi").wantCode(t, apperr.ExitNotFound)
	})

	t.Run("64 usage and validation errors", func(t *testing.T) {
		setupTestServer(t)
		runCLI(t, "", "", "show", "12345", "--json", "--xml").wantCode(t, apperr.ExitUsage)
		runCLI(t, "", "", "comment", "12345", "--file", "src/cache.go", "--line", "1", "--side", "INVALID", "-m", "hi").wantCode(t, apperr.ExitUsage)
		runCLI(t, "", "", "review", "12345", "-m", "hi", "--notify", "bogus").wantCode(t, apperr.ExitUsage)
		runCLI(t, "", "", "show", "12345", "--patchset", "0").wantCode(t, apperr.ExitUsage)
	})

	t.Run("130 context canceled", func(t *testing.T) {
		setupTestServer(t)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		var out, errb bytes.Buffer
		env := &Env{
			Stdin:  strings.NewReader(""),
			Stdout: &out,
			Stderr: &errb,
			Sleep:  func(context.Context, time.Duration) error { return nil },
		}
		code := Execute(ctx, []string{"show", "12345"}, env)
		if code != apperr.ExitInterrupted {
			t.Fatalf("exit code = %d, want %d (ExitInterrupted)\nstdout:\n%s\nstderr:\n%s", code, apperr.ExitInterrupted, out.String(), errb.String())
		}
	})
}
