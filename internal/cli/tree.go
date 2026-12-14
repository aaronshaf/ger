package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/aaronshaf/ger/internal/apperr"
	"github.com/aaronshaf/ger/internal/gerrit"
	"github.com/aaronshaf/ger/internal/git"
	"github.com/aaronshaf/ger/internal/output"
)

var digitsOnlyRe = regexp.MustCompile(`^\d+$`)

func newTreeCmd(env *Env) *cobra.Command {
	tree := &cobra.Command{
		Use:   "tree",
		Short: "Manage git worktrees for reviewing Gerrit changes",
	}
	tree.AddCommand(
		newTreeSetupCmd(env),
		newTreeCleanupCmd(env),
		newTreeRebaseCmd(env),
	)
	return tree
}

func runWorktreeSetup(cmd *cobra.Command, env *Env, changeSpec, xmlTag string, jsonOut, xmlOut, deprecated bool) error {
	if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
		return err
	}
	if deprecated && !jsonOut && !xmlOut {
		env.warnf("Note: \"ger workspace\" is deprecated. Use \"ger tree setup\" instead.\n")
	}
	if !git.IsRepo(cmd.Context(), env.WorkDir) {
		return apperr.New(apperr.KindGit, "Not in a git repository. Please run this command from within a git repository.")
	}
	repoRoot, err := git.MainRepoRoot(cmd.Context(), env.WorkDir)
	if err != nil {
		return err
	}
	parsed := gerrit.ParseChangeInput(changeSpec)

	client, cfg, err := env.client()
	if err != nil {
		return err
	}
	matchingRemote := git.FindMatchingRemote(cmd.Context(), repoRoot, cfg.NormalizedHost(), "fetch")
	if matchingRemote == "" {
		return apperr.New(apperr.KindGit, "No git remote found matching Gerrit host: %s", cfg.NormalizedHost())
	}

	s := env.outStyle()
	if !jsonOut && !xmlOut && !deprecated {
		env.println(s.Bold("Setting up worktree for change " + s.Cyan(parsed.ChangeID) + "..."))
	}

	ch, err := client.GetChange(cmd.Context(), parsed.ChangeID)
	if err != nil {
		return err
	}
	if !jsonOut && !xmlOut && !deprecated {
		env.println(s.Dim(fmt.Sprintf("  %d: %s", ch.Number, ch.Subject)))
	}

	targetPS := "current"
	if parsed.PatchSet > 0 {
		targetPS = strconv.Itoa(parsed.PatchSet)
	}
	rev, err := client.GetRevision(cmd.Context(), parsed.ChangeID, targetPS)
	if err != nil {
		return err
	}
	if err := git.ValidateGerritRef(rev.Ref); err != nil {
		return err
	}

	wsName := strconv.Itoa(ch.Number)
	worktreeDir := filepath.Join(repoRoot, ".ger", wsName)

	if _, err := os.Stat(worktreeDir); err == nil {
		switch {
		case jsonOut:
			env.println(output.JSON(map[string]any{"status": "success", "path": worktreeDir, "exists": true}))
		case xmlOut:
			env.println(output.XMLHeader)
			env.printf("<%s>\n", xmlTag)
			env.printf("  <path>%s</path>\n", output.EscapeXML(worktreeDir))
			env.println("  <exists>true</exists>")
			env.printf("</%s>\n", xmlTag)
		default:
			if deprecated {
				env.printf("✓ Workspace already exists at: %s\n  Run: cd %s\n", worktreeDir, worktreeDir)
			} else {
				env.println(s.Yellow("  Worktree already exists"))
				env.printf("\n  %s %s\n", s.Bold("cd"), s.Green(worktreeDir))
			}
		}
		return nil
	}

	if err := os.MkdirAll(filepath.Join(repoRoot, ".ger"), 0o750); err != nil {
		return apperr.Wrap(apperr.KindGit, err, "Failed to create .ger directory: %v", err)
	}

	if !jsonOut && !xmlOut {
		if deprecated {
			env.printf("Fetching change %d: %s\n", ch.Number, ch.Subject)
		} else {
			env.println(s.Dim("  Fetching " + rev.Ref + "..."))
		}
	}
	if _, err := git.Run(cmd.Context(), repoRoot, "fetch", matchingRemote, rev.Ref); err != nil {
		return apperr.Wrap(apperr.KindGit, err, "Failed to fetch change: %v", err)
	}

	if !jsonOut && !xmlOut {
		if deprecated {
			env.printf("Creating worktree at: %s\n", worktreeDir)
		} else {
			env.println(s.Dim("  Creating worktree..."))
		}
	}
	if _, err := git.Run(cmd.Context(), repoRoot, "worktree", "add", worktreeDir, "FETCH_HEAD"); err != nil {
		return apperr.Wrap(apperr.KindGit, err, "Failed to create worktree: %v", err)
	}

	switch {
	case jsonOut:
		env.println(output.JSON(map[string]any{
			"status":        "success",
			"path":          worktreeDir,
			"change_number": ch.Number,
			"subject":       ch.Subject,
			"created":       true,
		}))
	case xmlOut:
		env.println(output.XMLHeader)
		env.printf("<%s>\n", xmlTag)
		env.printf("  <path>%s</path>\n", output.EscapeXML(worktreeDir))
		env.printf("  <change_number>%d</change_number>\n", ch.Number)
		env.printf("  <subject>%s</subject>\n", output.CDATA(ch.Subject))
		env.println("  <created>true</created>")
		env.printf("</%s>\n", xmlTag)
	default:
		if deprecated {
			env.println("✓ Workspace created successfully!")
			env.printf("  Run: cd %s\n", worktreeDir)
		} else {
			env.println(s.Green("\n  ✓ Worktree ready"))
			env.printf("\n  %s %s\n", s.Bold("cd"), s.Green(worktreeDir))
		}
	}
	return nil
}

func newTreeSetupCmd(env *Env) *cobra.Command {
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "setup <change-id>",
		Short: "Create a git worktree for reviewing a change",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runWorktreeSetup(cmd, env, args[0], "tree_setup", jsonOut, xmlOut, false)
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "tree_setup_result")
	return cmd
}

func newWorkspaceCmd(env *Env) *cobra.Command {
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "workspace <change-id>",
		Short: `[deprecated: use "ger tree setup"] Create a git worktree for a Gerrit change`,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runWorktreeSetup(cmd, env, args[0], "workspace", jsonOut, xmlOut, true)
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "workspace_result")
	return cmd
}

func newTreeCleanupCmd(env *Env) *cobra.Command {
	var (
		force   bool
		jsonOut bool
		xmlOut  bool
	)
	cmd := &cobra.Command{
		Use:   "cleanup [change-id]",
		Short: "Remove ger-managed worktrees (all, or a specific one by change number)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			if !git.IsRepo(cmd.Context(), env.WorkDir) {
				return apperr.New(apperr.KindGit, "Not in a git repository")
			}
			repoRoot, err := git.MainRepoRoot(cmd.Context(), env.WorkDir)
			if err != nil {
				return err
			}

			var targets []string
			if len(args) > 0 {
				changeNum := args[0]
				if !digitsOnlyRe.MatchString(changeNum) {
					return apperr.New(apperr.KindValidation, "Invalid change ID: %s (must be a numeric change number)", changeNum)
				}
				wtPath := filepath.Join(repoRoot, ".ger", changeNum)
				if _, err := os.Stat(wtPath); os.IsNotExist(err) {
					return apperr.New(apperr.KindNotFound, "No worktree found for change %s", changeNum)
				}
				targets = []string{wtPath}
			} else {
				gerDir := filepath.Join(repoRoot, ".ger")
				entries, _ := os.ReadDir(gerDir)
				for _, e := range entries {
					if e.IsDir() && digitsOnlyRe.MatchString(e.Name()) {
						targets = append(targets, filepath.Join(gerDir, e.Name()))
					}
				}
				if len(targets) == 0 {
					switch {
					case jsonOut:
						env.println(output.JSON(map[string]any{"status": "success", "removed": []string{}}))
					case xmlOut:
						env.println(output.XMLHeader)
						env.println("<tree_cleanup>")
						env.println("  <status>success</status>")
						env.println("  <removed></removed>")
						env.println("</tree_cleanup>")
					default:
						env.println(env.outStyle().Dim("  No ger-managed worktrees to clean up"))
					}
					return nil
				}
			}

			s := env.outStyle()
			removed := make([]string, 0)
			failed := make([]string, 0)
			for _, wt := range targets {
				if !jsonOut && !xmlOut {
					env.println(s.Dim("  Removing " + wt + "..."))
				}
				rmArgs := []string{"worktree", "remove"}
				if force {
					rmArgs = append(rmArgs, "--force")
				}
				rmArgs = append(rmArgs, wt)
				if _, err := git.Run(cmd.Context(), repoRoot, rmArgs...); err == nil {
					removed = append(removed, wt)
				} else {
					failed = append(failed, wt)
					if !jsonOut && !xmlOut {
						env.println(s.Yellow("  Warning: Could not remove " + wt + " (uncommitted changes? use --force)"))
					}
				}
			}
			_, _ = git.Run(cmd.Context(), repoRoot, "worktree", "prune")

			switch {
			case jsonOut:
				env.println(output.JSON(map[string]any{"status": "success", "removed": removed, "failed": failed}))
			case xmlOut:
				env.println(output.XMLHeader)
				env.println("<tree_cleanup>")
				env.println("  <status>success</status>")
				env.println("  <removed>")
				for _, p := range removed {
					env.printf("    <path>%s</path>\n", output.CDATA(p))
				}
				env.println("  </removed>")
				env.println("  <failed>")
				for _, p := range failed {
					env.printf("    <path>%s</path>\n", output.CDATA(p))
				}
				env.println("  </failed>")
				env.println("</tree_cleanup>")
			default:
				if len(removed) > 0 {
					plural := "s"
					if len(removed) == 1 {
						plural = ""
					}
					env.println(s.Green(fmt.Sprintf("\n  ✓ Removed %d worktree%s", len(removed), plural)))
				} else {
					env.println(s.Yellow("  No worktrees were removed"))
				}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "Force removal even with uncommitted changes")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "tree_cleanup_result")
	return cmd
}

func newTreeRebaseCmd(env *Env) *cobra.Command {
	var (
		onto        string
		interactive bool
		jsonOut     bool
		xmlOut      bool
	)
	cmd := &cobra.Command{
		Use:   "rebase",
		Short: "Fetch origin and rebase the current worktree",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			_, cfg, err := env.client()
			if err != nil {
				return err
			}
			if !git.IsRepo(cmd.Context(), env.WorkDir) {
				return apperr.New(apperr.KindGit, "Not in a git repository")
			}
			repoRoot, err := git.MainRepoRoot(cmd.Context(), env.WorkDir)
			if err != nil {
				return err
			}

			cwd := env.WorkDir
			if cwd == "" {
				cwd, _ = os.Getwd()
			}
			canonPath := func(p string) string {
				if abs, err := filepath.Abs(p); err == nil {
					p = abs
				}
				if resolved, err := filepath.EvalSymlinks(p); err == nil {
					p = resolved
				}
				return filepath.Clean(p)
			}
			canonCwd := canonPath(cwd)
			canonRoot := canonPath(repoRoot)
			gerPrefix := filepath.Join(canonRoot, ".ger") + string(filepath.Separator)
			if !strings.HasPrefix(canonCwd, gerPrefix) {
				return apperr.New(apperr.KindGit, "Not inside a ger-managed worktree.\nRun \"ger tree setup <change-id>\" first, then cd into the worktree.")
			}
			rel := strings.TrimPrefix(canonCwd, gerPrefix)
			seg := strings.Split(rel, string(filepath.Separator))[0]
			if !digitsOnlyRe.MatchString(seg) {
				return apperr.New(apperr.KindGit, "Current directory does not look like a ger worktree: %s", cwd)
			}

			remote := git.FindMatchingRemote(cmd.Context(), repoRoot, cfg.NormalizedHost(), "fetch")
			if remote == "" {
				remote = "origin"
			}
			baseBranch := onto
			if baseBranch == "" {
				baseBranch = git.DetectRebaseBase(cmd.Context(), cwd, remote)
			}
			if err := git.ValidateGitSafe(baseBranch, "base branch"); err != nil {
				return err
			}

			s := env.outStyle()
			if !jsonOut && !xmlOut {
				env.println(s.Bold("Rebasing onto " + s.Cyan(baseBranch) + "..."))
				env.println(s.Dim("  Fetching " + remote + "..."))
			}
			if _, err := git.Run(cmd.Context(), repoRoot, "fetch", remote); err != nil {
				return apperr.Wrap(apperr.KindGit, err, "Failed to fetch %s: %v", remote, err)
			}

			if !jsonOut && !xmlOut {
				env.println(s.Dim("  Running git rebase " + baseBranch + "..."))
			}
			rebaseArgs := []string{"rebase"}
			if interactive {
				rebaseArgs = append(rebaseArgs, "-i")
			}
			rebaseArgs = append(rebaseArgs, baseBranch)
			if err := git.RunStreaming(cmd.Context(), cwd, env.Stdin, env.Stdout, env.Stderr, rebaseArgs...); err != nil {
				return apperr.New(apperr.KindGit, "Rebase failed. Resolve conflicts then run:\n  git rebase --continue\nor abort with:\n  git rebase --abort")
			}

			switch {
			case jsonOut:
				env.println(output.JSON(map[string]any{"status": "success", "base": baseBranch}))
			case xmlOut:
				env.println(output.XMLHeader)
				env.println("<tree_rebase>")
				env.println("  <status>success</status>")
				env.printf("  <base>%s</base>\n", output.CDATA(baseBranch))
				env.println("</tree_rebase>")
			default:
				env.println(s.Green("\n  ✓ Rebase complete"))
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&onto, "onto", "", "Branch to rebase onto (default: auto-detect)")
	cmd.Flags().BoolVarP(&interactive, "interactive", "i", false, "Interactive rebase")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "tree_rebase_result")
	return cmd
}

func newTreesCmd(env *Env) *cobra.Command {
	var (
		showAll bool
		jsonOut bool
		xmlOut  bool
	)
	cmd := &cobra.Command{
		Use:   "trees",
		Short: "List ger-managed git worktrees in the current repository",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			if !git.IsRepo(cmd.Context(), env.WorkDir) {
				return apperr.New(apperr.KindGit, "Not in a git repository")
			}
			raw, err := git.Run(cmd.Context(), env.WorkDir, "worktree", "list", "--porcelain")
			if err != nil {
				return apperr.Wrap(apperr.KindGit, err, "Failed to list worktrees: %v", err)
			}
			all := git.ParseWorktreeList(raw)
			entries := make([]git.WorktreeEntry, 0, len(all))
			for _, e := range all {
				if showAll || e.IsGerManaged {
					entries = append(entries, e)
				}
			}

			switch {
			case jsonOut:
				env.println(output.JSON(map[string]any{"status": "success", "worktrees": entries}))
			case xmlOut:
				env.println(output.XMLHeader)
				env.println("<worktrees>")
				for _, e := range entries {
					env.println("  <worktree>")
					env.printf("    <path>%s</path>\n", output.CDATA(e.Path))
					env.printf("    <head>%s</head>\n", output.EscapeXML(e.Head))
					if e.Branch != "" {
						env.printf("    <branch>%s</branch>\n", output.CDATA(e.Branch))
					}
					env.printf("    <detached>%t</detached>\n", e.IsDetached)
					env.printf("    <ger_managed>%t</ger_managed>\n", e.IsGerManaged)
					env.println("  </worktree>")
				}
				env.println("</worktrees>")
			default:
				s := env.outStyle()
				if len(entries) == 0 {
					env.println(s.Dim("  No ger-managed worktrees found"))
					env.println(s.Dim("  Use ger tree setup <change-id> to create one"))
					return nil
				}
				env.println(s.Bold("Worktrees:"))
				for _, e := range entries {
					bInfo := s.Dim("detached HEAD")
					if e.Branch != "" {
						bInfo = s.Yellow(e.Branch)
					}
					env.printf("  %s\n    %s %s\n", s.Green(e.Path), s.Dim(e.Head), bInfo)
				}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&showAll, "all", false, "Show all worktrees including the main checkout")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "trees_result")
	return cmd
}
