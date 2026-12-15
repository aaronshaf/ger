package cli

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/aaronshaf/ger/internal/apperr"
	"github.com/aaronshaf/ger/internal/gerrit"
	"github.com/aaronshaf/ger/internal/git"
	"github.com/aaronshaf/ger/internal/output"
)

func newInstallHookCmd(env *Env) *cobra.Command {
	var (
		force   bool
		jsonOut bool
		xmlOut  bool
	)
	cmd := &cobra.Command{
		Use:   "install-hook",
		Short: "Install the Gerrit commit-msg hook for automatic Change-Id generation",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			exists, err := git.HasCommitMsgHook(cmd.Context(), env.WorkDir)
			if err != nil {
				return err
			}
			s := env.outStyle()
			if exists && !force {
				switch {
				case jsonOut:
					env.println(output.JSON(map[string]any{
						"status":  "skipped",
						"message": "commit-msg hook already installed",
						"hint":    "Use --force to overwrite",
					}))
				case xmlOut:
					env.println(output.XMLHeader)
					env.println("<install_hook_result>")
					env.println("  <status>skipped</status>")
					env.println("  <message><![CDATA[commit-msg hook already installed]]></message>")
					env.println("  <hint><![CDATA[Use --force to overwrite]]></hint>")
					env.println("</install_hook_result>")
				default:
					env.println(s.Yellow("commit-msg hook already installed"))
					env.println(s.Dim("Use --force to overwrite"))
				}
				return nil
			}

			client, cfg, err := env.client()
			if err != nil {
				return err
			}
			if !jsonOut && !xmlOut {
				if exists && force {
					env.println(s.Yellow("Overwriting existing commit-msg hook..."))
				}
				env.printf("Installing commit-msg hook from %s...\n", cfg.NormalizedHost())
			}

			content, err := client.DownloadCommitMsgHook(cmd.Context())
			if err != nil {
				return apperr.WrapPreserve(apperr.KindNetwork, err, "Failed to download commit-msg hook: %v", err)
			}
			if _, err := git.WriteCommitMsgHook(cmd.Context(), env.WorkDir, content); err != nil {
				return err
			}

			switch {
			case jsonOut:
				env.println(output.JSON(map[string]any{
					"status":  "success",
					"message": "commit-msg hook installed successfully",
				}))
			case xmlOut:
				env.println(output.XMLHeader)
				env.println("<install_hook_result>")
				env.println("  <status>success</status>")
				env.println("  <message><![CDATA[commit-msg hook installed successfully]]></message>")
				env.println("</install_hook_result>")
			default:
				env.println("commit-msg hook installed successfully")
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "Overwrite existing hook")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "install_hook_result")
	return cmd
}

func newPushCmd(env *Env) *cobra.Command {
	var (
		branch    string
		topic     string
		reviewers []string
		ccs       []string
		wip       bool
		ready     bool
		hashtags  []string
		private   bool
		draft     bool
		dryRun    bool
	)
	cmd := &cobra.Command{
		Use:   "push",
		Short: "Push commits to Gerrit for code review",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := git.ValidateEmails(reviewers, "reviewer"); err != nil {
				return err
			}
			if err := git.ValidateEmails(ccs, "cc"); err != nil {
				return err
			}
			if !git.IsRepo(cmd.Context(), env.WorkDir) {
				return apperr.New(apperr.KindGit, "Not in a git repository")
			}
			client, cfg, err := env.client()
			if err != nil {
				return err
			}

			remote := git.FindMatchingRemote(cmd.Context(), env.WorkDir, cfg.NormalizedHost(), "push")
			if remote == "" {
				return apperr.New(apperr.KindGit, "No git remote found matching Gerrit host: %s\nPlease ensure your git remote points to the Gerrit server.", cfg.NormalizedHost())
			}

			// Ensure HEAD commit has a Change-Id (auto-install hook & amend if missing;
			// skip mutations when --dry-run is active).
			if !git.CommitHasChangeID(cmd.Context(), env.WorkDir, "HEAD") {
				if dryRun {
					env.println(env.outStyle().Yellow("Note: HEAD commit is missing Change-Id (skipping hook install/amend in --dry-run mode)"))
				} else {
					hasHook, err := git.HasCommitMsgHook(cmd.Context(), env.WorkDir)
					if err != nil {
						return err
					}
					if !hasHook {
						env.printf("Installing commit-msg hook from %s...\n", cfg.NormalizedHost())
						content, err := client.DownloadCommitMsgHook(cmd.Context())
						if err != nil {
							return apperr.WrapPreserve(apperr.KindNetwork, err, "Failed to download commit-msg hook: %v", err)
						}
						if _, err := git.WriteCommitMsgHook(cmd.Context(), env.WorkDir, content); err != nil {
							return err
						}
						env.println("commit-msg hook installed successfully")
						env.println("Amending commit to add Change-Id...")
						if err := git.AmendWithChangeID(cmd.Context(), env.WorkDir); err != nil {
							return err
						}
						env.println("Change-Id added to commit")
					} else {
						return apperr.New(apperr.KindGit, "Commit is missing Change-Id. The commit-msg hook is installed but did not run.\nPlease amend your commit: git commit --amend")
					}
				}
			}

			targetBranch := branch
			if targetBranch == "" {
				targetBranch = git.DetectTargetBranch(cmd.Context(), env.WorkDir, remote)
			}
			if err := git.ValidateGitSafe(targetBranch, "target branch"); err != nil {
				return err
			}
			refspec := git.BuildPushRefspec(targetBranch, git.PushSpecOptions{
				Topic:     topic,
				Reviewers: reviewers,
				CCs:       ccs,
				Hashtags:  hashtags,
				WIP:       wip,
				Ready:     ready,
				Private:   private,
				Draft:     draft,
			})
			currentBranch := git.CurrentBranch(cmd.Context(), env.WorkDir)
			if currentBranch == "" {
				currentBranch = "HEAD"
			}

			s := env.outStyle()
			if dryRun {
				env.println(s.Yellow("Dry run mode - no changes will be pushed") + "\n")
			}
			env.println(s.Bold("Pushing to Gerrit"))
			env.printf("  Remote: %s (%s)\n", remote, cfg.NormalizedHost())
			env.printf("  Branch: %s -> %s\n", currentBranch, targetBranch)
			if topic != "" {
				env.printf("  Topic: %s\n", topic)
			}
			if len(reviewers) > 0 {
				env.printf("  Reviewers: %s\n", strings.Join(reviewers, ", "))
			}
			if len(ccs) > 0 {
				env.printf("  CC: %s\n", strings.Join(ccs, ", "))
			}
			if wip || draft {
				env.printf("  Status: %s\n", s.Yellow("Work-in-Progress"))
			}
			if ready {
				env.printf("  Status: %s\n", s.Green("Ready for Review"))
			}
			if len(hashtags) > 0 {
				env.printf("  Hashtags: %s\n", strings.Join(hashtags, ", "))
			}
			env.println("")

			pushArgs := []string{"push"}
			if dryRun {
				pushArgs = append(pushArgs, "--dry-run")
			}
			pushArgs = append(pushArgs, remote, "HEAD:"+refspec)

			out, pushErr := git.RunCombined(cmd.Context(), env.WorkDir, pushArgs...)
			if pushErr != nil {
				if strings.Contains(out, "no new changes") {
					env.println(s.Yellow("No new changes to push"))
					return nil
				}
				if strings.Contains(out, "Permission denied") || strings.Contains(out, "authentication failed") {
					return apperr.New(apperr.KindAuth, "Authentication failed. Please check your credentials with: ger status")
				}
				if strings.Contains(out, "prohibited by Gerrit") {
					return apperr.New(apperr.KindGit, "Push rejected by Gerrit:\n%s", strings.TrimSpace(out))
				}
				return apperr.New(apperr.KindGit, "Push failed:\n%s", strings.TrimSpace(out))
			}

			env.println(s.Green("Push successful!"))
			if changeURL := git.ExtractPushChangeURL(out); changeURL != "" {
				env.printf("\n  %s\n", s.Cyan(changeURL))
			}

			var remoteLines []string
			for _, line := range strings.Split(out, "\n") {
				if strings.HasPrefix(line, "remote:") {
					trimmed := strings.TrimSpace(strings.TrimPrefix(line, "remote:"))
					if trimmed != "" {
						remoteLines = append(remoteLines, trimmed)
					}
				}
			}
			if len(remoteLines) > 0 {
				env.println("\nGerrit response:")
				for _, l := range remoteLines {
					env.printf("  %s\n", l)
				}
			}
			return nil
		},
	}

	cmd.Flags().StringVarP(&branch, "branch", "b", "", "Target branch (default: auto-detect)")
	cmd.Flags().StringVarP(&topic, "topic", "t", "", "Set change topic")
	cmd.Flags().StringArrayVarP(&reviewers, "reviewer", "r", nil, "Add reviewer(s)")
	cmd.Flags().StringArrayVar(&ccs, "cc", nil, "Add CC recipient(s)")
	cmd.Flags().BoolVar(&wip, "wip", false, "Mark as work-in-progress")
	cmd.Flags().BoolVar(&ready, "ready", false, "Mark as ready for review")
	cmd.Flags().StringArrayVar(&hashtags, "hashtag", nil, "Add hashtag(s)")
	cmd.Flags().BoolVar(&private, "private", false, "Mark change as private")
	cmd.Flags().BoolVar(&draft, "draft", false, "Alias for --wip")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Show what would be pushed without pushing")
	return cmd
}

func newCheckoutCmd(env *Env) *cobra.Command {
	var (
		detach     bool
		remoteFlag string
	)
	cmd := &cobra.Command{
		Use:   "checkout <change-id>",
		Short: "Fetch and checkout a Gerrit change",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			parsed := gerrit.ParseChangeInput(args[0])
			if !git.IsRepo(cmd.Context(), env.WorkDir) {
				return apperr.New(apperr.KindGit, "Not in a git repository")
			}
			client, cfg, err := env.client()
			if err != nil {
				return err
			}
			ch, err := client.GetChange(cmd.Context(), parsed.ChangeID)
			if err != nil {
				return err
			}

			var rev *gerrit.RevisionInfo
			if parsed.PatchSet > 0 {
				rev, err = client.GetRevision(cmd.Context(), parsed.ChangeID, strconv.Itoa(parsed.PatchSet))
				if err != nil {
					return err
				}
			} else if ch.CurrentRevision != "" && ch.Revisions != nil && ch.Revisions[ch.CurrentRevision] != nil {
				rev = ch.Revisions[ch.CurrentRevision]
			} else {
				rev, err = client.GetRevision(cmd.Context(), parsed.ChangeID, "current")
				if err != nil {
					return err
				}
			}

			if err := git.ValidateGerritRef(rev.Ref); err != nil {
				return err
			}
			remote := remoteFlag
			if remote == "" {
				remote = git.FindMatchingRemote(cmd.Context(), env.WorkDir, cfg.NormalizedHost(), "fetch")
			}
			if remote == "" {
				remote = "origin"
			}
			if err := git.ValidateGitSafe(remote, "remote"); err != nil {
				return err
			}

			branchName := fmt.Sprintf("review/%d", ch.Number)
			if err := git.ValidateGitSafe(branchName, "branch name"); err != nil {
				return err
			}
			if err := git.ValidateGitSafe(ch.Branch, "target branch"); err != nil {
				return err
			}

			s := env.outStyle()
			env.println(s.Bold("Checking out Gerrit change"))
			env.printf("  Change: %d - %s\n", ch.Number, ch.Subject)
			env.printf("  Patchset: %d\n", rev.Number)
			env.printf("  Status: %s\n", ch.Status)
			env.printf("  Branch: %s\n", branchName)
			env.printf("  Remote: %s\n\n", remote)

			env.println(s.Cyan(fmt.Sprintf("Fetching %s...", rev.Ref)))
			if err := git.RunStreaming(cmd.Context(), env.WorkDir, env.Stdin, env.Stdout, env.Stderr, "fetch", remote, rev.Ref); err != nil {
				return apperr.Wrap(apperr.KindGit, err, "Failed to fetch change from remote: %v", err)
			}

			if detach {
				if err := git.RunStreaming(cmd.Context(), env.WorkDir, env.Stdin, env.Stdout, env.Stderr, "checkout", "FETCH_HEAD"); err != nil {
					return apperr.Wrap(apperr.KindGit, err, "Failed to checkout in detached HEAD mode: %v", err)
				}
				env.println(s.Green("Checked out in detached HEAD mode"))
			} else {
				curBranch := git.CurrentBranch(cmd.Context(), env.WorkDir)
				if git.LocalBranchExists(cmd.Context(), env.WorkDir, branchName) {
					if curBranch != branchName {
						if err := git.RunStreaming(cmd.Context(), env.WorkDir, env.Stdin, env.Stdout, env.Stderr, "checkout", branchName); err != nil {
							return apperr.Wrap(apperr.KindGit, err, "Failed to switch to branch: %v", err)
						}
					}
					if err := git.RunStreaming(cmd.Context(), env.WorkDir, env.Stdin, env.Stdout, env.Stderr, "reset", "--hard", "FETCH_HEAD"); err != nil {
						return apperr.Wrap(apperr.KindGit, err, "Failed to update branch: %v", err)
					}
					env.println(s.Green("Updated and checked out " + branchName))
				} else {
					if err := git.RunStreaming(cmd.Context(), env.WorkDir, env.Stdin, env.Stdout, env.Stderr, "checkout", "-b", branchName, "FETCH_HEAD"); err != nil {
						return apperr.Wrap(apperr.KindGit, err, "Failed to create branch: %v", err)
					}
					env.println(s.Green("Created and checked out " + branchName))
				}
				upstreamRef := remote + "/" + ch.Branch
				if _, err := git.Run(cmd.Context(), env.WorkDir, "branch", "--set-upstream-to="+upstreamRef, branchName); err == nil {
					env.printf("Tracking %s\n", upstreamRef)
				} else {
					env.println(s.Yellow("Note: Could not set upstream tracking to " + upstreamRef))
				}
			}

			env.printf("\n%s\n", s.Cyan(fmt.Sprintf("Change URL: %s/c/%s/+/%d", cfg.NormalizedHost(), ch.Project, ch.Number)))
			return nil
		},
	}
	cmd.Flags().BoolVar(&detach, "detach", false, "Checkout as detached HEAD without creating branch")
	cmd.Flags().StringVar(&remoteFlag, "remote", "", "Use specific git remote (default: auto-detect)")
	return cmd
}

func newCherryCmd(env *Env) *cobra.Command {
	var (
		noCommit   bool
		noVerify   bool
		remoteFlag string
	)
	cmd := &cobra.Command{
		Use:   "cherry <change-id>",
		Short: "Fetch and cherry-pick a Gerrit change onto the current branch",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			parsed := gerrit.ParseChangeInput(args[0])
			if !git.IsRepo(cmd.Context(), env.WorkDir) {
				return apperr.New(apperr.KindGit, "Not in a git repository")
			}
			client, cfg, err := env.client()
			if err != nil {
				return err
			}
			ch, err := client.GetChange(cmd.Context(), parsed.ChangeID)
			if err != nil {
				return err
			}

			var rev *gerrit.RevisionInfo
			if parsed.PatchSet > 0 {
				rev, err = client.GetRevision(cmd.Context(), parsed.ChangeID, strconv.Itoa(parsed.PatchSet))
				if err != nil {
					return err
				}
			} else if ch.CurrentRevision != "" && ch.Revisions != nil && ch.Revisions[ch.CurrentRevision] != nil {
				rev = ch.Revisions[ch.CurrentRevision]
			} else {
				rev, err = client.GetRevision(cmd.Context(), parsed.ChangeID, "current")
				if err != nil {
					return err
				}
			}

			if err := git.ValidateGerritRef(rev.Ref); err != nil {
				return err
			}
			remote := remoteFlag
			if remote == "" {
				remote = git.FindMatchingRemote(cmd.Context(), env.WorkDir, cfg.NormalizedHost(), "fetch")
			}
			if remote == "" {
				remote = "origin"
			}
			if err := git.ValidateGitSafe(remote, "remote"); err != nil {
				return err
			}

			s := env.outStyle()
			env.println(s.Bold("Cherry-picking Gerrit change"))
			env.printf("  Change:   %s — %s\n", s.Cyan(strconv.Itoa(ch.Number)), ch.Subject)
			env.printf("  Patchset: %d\n", rev.Number)
			env.printf("  Branch:   %s\n", ch.Branch)
			env.printf("  Remote:   %s\n\n", remote)

			env.println(s.Dim(fmt.Sprintf("Fetching %s...", rev.Ref)))
			if err := git.RunStreaming(cmd.Context(), env.WorkDir, env.Stdin, env.Stdout, env.Stderr, "fetch", remote, rev.Ref); err != nil {
				return apperr.Wrap(apperr.KindGit, err, "Failed to fetch: %v", err)
			}

			var cpArgs []string
			if noVerify {
				// git cherry-pick does not accept --no-verify; override core.hooksPath
				// to bypass commit hooks cleanly.
				cpArgs = append(cpArgs, "-c", "core.hooksPath="+os.DevNull)
			}
			cpArgs = append(cpArgs, "cherry-pick")
			if noCommit {
				cpArgs = append(cpArgs, "-n")
			}
			cpArgs = append(cpArgs, "FETCH_HEAD")

			env.println(s.Dim("Running " + git.FormatCommand(cpArgs) + "..."))
			if err := git.RunStreaming(cmd.Context(), env.WorkDir, env.Stdin, env.Stdout, env.Stderr, cpArgs...); err != nil {
				return apperr.Wrap(apperr.KindGit, err, "Cherry-pick failed: %v", err)
			}

			env.println("")
			if noCommit {
				env.println(s.Green("✓ Changes staged (not committed). Review then run git commit."))
			} else {
				env.println(s.Green(fmt.Sprintf("✓ Cherry-picked change %d successfully", ch.Number)))
			}
			return nil
		},
	}
	cmd.Flags().BoolVarP(&noCommit, "no-commit", "n", false, "Stage changes without committing")
	cmd.Flags().BoolVar(&noVerify, "no-verify", false, "Bypass git commit hooks during cherry-pick")
	cmd.Flags().StringVar(&remoteFlag, "remote", "", "Use specific git remote (default: auto-detect)")
	setXMLTag(cmd, "cherry_result")
	return cmd
}

func newOpenCmd(env *Env) *cobra.Command {
	return &cobra.Command{
		Use:   "open [change-id]",
		Short: "Open a change in the browser (auto-detects from HEAD if omitted)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			arg := ""
			if len(args) > 0 {
				arg = args[0]
			}
			changeID, err := env.resolveChangeID(cmd.Context(), arg)
			if err != nil {
				return err
			}
			client, cfg, err := env.client()
			if err != nil {
				return err
			}
			ch, err := client.GetChange(cmd.Context(), changeID)
			if err != nil {
				return err
			}
			changeURL := fmt.Sprintf("%s/c/%s/+/%d", cfg.NormalizedHost(), ch.Project, ch.Number)
			openBin, openArgs, err := git.OpenURLCommand(changeURL)
			if err != nil {
				return err
			}
			if err := exec.CommandContext(cmd.Context(), openBin, openArgs...).Run(); err != nil {
				return apperr.Wrap(apperr.KindInternal, err, "Failed to open URL: %v", err)
			}
			env.printf("Opened: %s\n", changeURL)
			return nil
		},
	}
}
