package cli

import (
	"strings"

	"github.com/spf13/cobra"
)

const (
	groupChanges  = "changes"
	groupGit      = "git"
	groupCI       = "ci"
	groupEntities = "entities"
	groupAdmin    = "admin"
)

// autoDetectCommandsHelp lists all commands that auto-detect the change ID from
// HEAD's Change-Id commit message footer when the argument is omitted.
const autoDetectCommandsHelp = `    show, diff, cat, revisions, related, comments, comment, drafts, review,
    vote, build-status, topic, hashtags, attention, rebase, revert, move,
    cherry-pick, private, extract-url, retrigger, files, reviewers,
    add-reviewer, remove-reviewer, suggest-reviewers, bugs, abandon, restore, set-ready, set-wip,
    submit, open, failures, commit-msg, edit, blame, included-in, messages,
    votes, actions, description, ignore, mark-reviewed, assignee, check,
    index, pure-revert, revert-submission, rebase-chain, merge-list,
    archive, delete-change`

func autoDetectHelpList() []string {
	parts := strings.Split(autoDetectCommandsHelp, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		out = append(out, strings.TrimSpace(p))
	}
	return out
}

var commandGroupMap = map[string]string{
	// Changes & Review
	"show":              groupChanges,
	"diff":              groupChanges,
	"cat":               groupChanges,
	"revisions":         groupChanges,
	"related":           groupChanges,
	"comments":          groupChanges,
	"comment":           groupChanges,
	"drafts":            groupChanges,
	"review":            groupChanges,
	"list":              groupChanges,
	"mine":              groupChanges,
	"incoming":          groupChanges,
	"team":              groupChanges,
	"search":            groupChanges,
	"abandon":           groupChanges,
	"restore":           groupChanges,
	"set-ready":         groupChanges,
	"set-wip":           groupChanges,
	"private":           groupChanges,
	"rebase":            groupChanges,
	"revert":            groupChanges,
	"move":              groupChanges,
	"cherry-pick":       groupChanges,
	"submit":            groupChanges,
	"topic":             groupChanges,
	"hashtags":          groupChanges,
	"attention":         groupChanges,
	"vote":              groupChanges,
	"files":             groupChanges,
	"reviewers":         groupChanges,
	"suggest-reviewers": groupChanges,
	"bugs":              groupChanges,
	"add-reviewer":      groupChanges,
	"remove-reviewer":   groupChanges,
	"create-change":     groupChanges,
	"delete-change":     groupChanges,
	"commit-msg":        groupChanges,
	"edit":              groupChanges,
	"blame":             groupChanges,
	"included-in":       groupChanges,
	"messages":          groupChanges,
	"votes":             groupChanges,
	"actions":           groupChanges,
	"description":       groupChanges,
	"ignore":            groupChanges,
	"mark-reviewed":     groupChanges,
	"assignee":          groupChanges,
	"check":             groupChanges,
	"index":             groupChanges,
	"pure-revert":       groupChanges,
	"revert-submission": groupChanges,
	"rebase-chain":      groupChanges,
	"merge-list":        groupChanges,
	"archive":           groupChanges,

	// Git & Worktrees
	"install-hook": groupGit,
	"push":         groupGit,
	"checkout":     groupGit,
	"cherry":       groupGit,
	"open":         groupGit,
	"tree":         groupGit,
	"trees":        groupGit,
	"workspace":    groupGit,

	// CI & Analytics
	"retrigger":    groupCI,
	"build-status": groupCI,
	"extract-url":  groupCI,
	"failures":     groupCI,
	"analyze":      groupCI,

	// Projects, Accounts & Groups
	"projects":       groupEntities,
	"groups":         groupEntities,
	"groups-show":    groupEntities,
	"groups-members": groupEntities,
	"accounts":       groupEntities,

	// Server Admin, Setup & Raw API
	"setup":    groupAdmin,
	"init":     groupAdmin,
	"status":   groupAdmin,
	"doctor":   groupAdmin,
	"profiles": groupAdmin,
	"mcp":      groupAdmin,
	"access":   groupAdmin,
	"config":   groupAdmin,
	"plugins":  groupAdmin,
	"api":      groupAdmin,
	"update":   groupAdmin,
}

func registerCommandGroups(root *cobra.Command) {
	if root == nil {
		return
	}
	root.AddGroup(
		&cobra.Group{ID: groupChanges, Title: "Changes & Review"},
		&cobra.Group{ID: groupGit, Title: "Git & Worktrees"},
		&cobra.Group{ID: groupCI, Title: "CI & Analytics"},
		&cobra.Group{ID: groupEntities, Title: "Projects, Accounts & Groups"},
		&cobra.Group{ID: groupAdmin, Title: "Server Admin, Setup & Raw API"},
	)
	for _, cmd := range root.Commands() {
		name := cmd.Name()
		if name == "help" || name == "completion" {
			continue
		}
		if gid, ok := commandGroupMap[name]; ok {
			cmd.GroupID = gid
		}
	}
}
