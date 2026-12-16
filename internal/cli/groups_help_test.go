package cli

import (
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func TestRegisterCommandGroupsAllTopLevelClassified(t *testing.T) {
	registerCommandGroups(nil)

	root := newRoot(&Env{})
	root.InitDefaultHelpCmd()
	root.AddCommand(&cobra.Command{Use: "profiles", Short: "Manage named Gerrit profiles"})
	registerCommandGroups(root)

	wantGroups := map[string]string{
		groupChanges:  "Changes & Review",
		groupGit:      "Git & Worktrees",
		groupCI:       "CI & Analytics",
		groupEntities: "Projects, Accounts & Groups",
		groupAdmin:    "Server Admin, Setup & Raw API",
	}

	gotGroups := make(map[string]string, len(root.Groups()))
	for _, g := range root.Groups() {
		gotGroups[g.ID] = g.Title
	}
	if len(gotGroups) != len(wantGroups) {
		t.Fatalf("registered %d groups, want %d: %+v", len(gotGroups), len(wantGroups), gotGroups)
	}
	for id, title := range wantGroups {
		if gotGroups[id] != title {
			t.Errorf("group %q title = %q, want %q", id, gotGroups[id], title)
		}
	}

	seenBuiltins := map[string]bool{}
	for _, cmd := range root.Commands() {
		name := cmd.Name()
		if name == "help" || name == "completion" {
			seenBuiltins[name] = true
			if cmd.GroupID != "" {
				t.Errorf("builtin command %q got GroupID %q, want empty", name, cmd.GroupID)
			}
			continue
		}
		if cmd.GroupID == "" {
			t.Errorf("top-level command %q has empty GroupID; classify it in commandGroupMap", name)
			continue
		}
		if _, ok := wantGroups[cmd.GroupID]; !ok {
			t.Errorf("top-level command %q has unknown GroupID %q", name, cmd.GroupID)
		}
	}
	if !seenBuiltins["help"] || !seenBuiltins["completion"] {
		t.Errorf("expected both help and completion builtins, got %+v", seenBuiltins)
	}

	usage := root.UsageString()
	for _, title := range wantGroups {
		if !strings.Contains(usage, title) {
			t.Errorf("UsageString() missing group heading %q\n%s", title, usage)
		}
	}
}

func TestRegisterCommandGroupsLeavesUnknownUnassigned(t *testing.T) {
	root := &cobra.Command{Use: "ger"}
	unknown := &cobra.Command{Use: "mystery-new-cmd", Short: "Unclassified"}
	root.AddCommand(unknown)

	registerCommandGroups(root)

	if unknown.GroupID != "" {
		t.Fatalf("unclassified command got GroupID %q, want empty so contract test catches missing entries", unknown.GroupID)
	}
}

func TestAutoDetectCommandsHelpMatchesRootCommands(t *testing.T) {
	root := newRoot(&Env{})
	topLevel := make(map[string]bool, len(root.Commands()))
	for _, cmd := range root.Commands() {
		topLevel[cmd.Name()] = true
	}

	list := autoDetectHelpList()
	if len(list) == 0 {
		t.Fatal("autoDetectHelpList() returned empty list")
	}

	seen := make(map[string]bool, len(list))
	for _, name := range list {
		if name == "" {
			t.Fatal("autoDetectHelpList() contains empty command name")
		}
		if seen[name] {
			t.Errorf("autoDetectCommandsHelp lists duplicate command %q", name)
		}
		seen[name] = true
		if !topLevel[name] {
			t.Errorf("autoDetectCommandsHelp references %q which is not a top-level command on root", name)
		}
		if !strings.Contains(autoDetectCommandsHelp, name) {
			t.Errorf("autoDetectCommandsHelp constant missing %q", name)
		}
	}

	for _, want := range []string{
		"show", "failures", "commit-msg", "edit", "blame", "included-in",
		"messages", "votes", "actions", "description", "ignore", "mark-reviewed",
		"assignee", "check", "index", "pure-revert", "revert-submission",
		"rebase-chain", "merge-list", "archive", "delete-change",
	} {
		if !seen[want] {
			t.Errorf("autoDetectCommandsHelp missing expected command %q", want)
		}
	}
}
