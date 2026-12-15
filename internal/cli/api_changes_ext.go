package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/aaronshaf/ger/internal/apperr"
	"github.com/aaronshaf/ger/internal/gerrit"
	"github.com/aaronshaf/ger/internal/output"
)

func attachChangesExtCmds(root *cobra.Command, env *Env) {
	root.AddCommand(
		newCreateChangeCmd(env),
		newDeleteChangeCmd(env),
		newCommitMsgCmd(env),
		newEditCmd(env),
		newBlameCmd(env),
		newIncludedInCmd(env),
		newMessagesCmd(env),
		newVotesCmd(env),
		newActionsCmd(env),
		newDescriptionCmd(env),
		newIgnoreCmd(env),
		newMarkReviewedCmd(env),
		newAssigneeCmd(env),
		newCheckCmd(env),
		newIndexCmd(env),
		newPureRevertCmd(env),
		newRevertSubmissionCmd(env),
		newRebaseChainCmd(env),
		newMergeListCmd(env),
		newArchiveCmd(env),
	)
}

func resolveChangeAndTarget(env *Env, cmd *cobra.Command, changeFlag string, args []string, targetName string) (string, string, error) {
	changeArg := changeFlag
	target := args[len(args)-1]
	if len(args) == 2 {
		if changeFlag != "" {
			return "", "", apperr.New(apperr.KindUsage, "use either -c/--change or a change-id argument, not both")
		}
		changeArg = args[0]
	}
	if strings.TrimSpace(target) == "" {
		return "", "", apperr.New(apperr.KindUsage, "%s cannot be empty", targetName)
	}
	changeID, err := env.resolveChangeID(cmd.Context(), changeArg)
	if err != nil {
		return "", "", err
	}
	return changeID, target, nil
}

func resolvePositiveFlag(cmd *cobra.Command, name string, val int) error {
	if cmd.Flags().Changed(name) && val <= 0 {
		return apperr.New(apperr.KindUsage, "--%s must be a positive integer", name)
	}
	return nil
}

func writeXMLResult(env *Env, rootTag string, body func(*strings.Builder)) {
	var b strings.Builder
	b.WriteString(output.XMLHeader + "\n")
	b.WriteString("<" + rootTag + ">\n")
	b.WriteString("  <status>success</status>\n")
	if body != nil {
		body(&b)
	}
	b.WriteString("</" + rootTag + ">")
	env.println(b.String())
}

func isHex40(s string) bool {
	if len(s) != 40 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
		if !isHex {
			return false
		}
	}
	return true
}

func newCreateChangeCmd(env *Env) *cobra.Command {
	var (
		project   string
		branch    string
		subject   string
		topic     string
		base      string
		wip       bool
		private   bool
		notifyRaw string
		jsonOut   bool
		xmlOut    bool
	)
	cmd := &cobra.Command{
		Use:   "create-change",
		Short: "Create a new empty Gerrit change",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			if strings.TrimSpace(project) == "" {
				return apperr.New(apperr.KindUsage, "--project is required")
			}
			if strings.TrimSpace(branch) == "" {
				return apperr.New(apperr.KindUsage, "--branch is required")
			}
			if strings.TrimSpace(subject) == "" {
				return apperr.New(apperr.KindUsage, "--subject is required")
			}
			notify, err := parseNotifyLevel(notifyRaw)
			if err != nil {
				return err
			}
			client, cfg, err := env.client()
			if err != nil {
				return err
			}
			in := gerrit.ChangeCreateInput{
				Project:        project,
				Branch:         branch,
				Subject:        subject,
				Topic:          topic,
				WorkInProgress: wip,
				IsPrivate:      private,
				Notify:         notify,
			}
			if base != "" {
				if isHex40(base) {
					in.BaseCommit = base
				} else {
					in.BaseChange = base
				}
			}
			ch, err := client.CreateChange(cmd.Context(), in)
			if err != nil {
				return err
			}
			url := actionURL(cfg.NormalizedHost(), ch)
			switch {
			case jsonOut:
				env.println(output.JSON(map[string]any{
					"status":        "success",
					"change_number": ch.Number,
					"change_id":     ch.ChangeID,
					"project":       ch.Project,
					"branch":        ch.Branch,
					"subject":       ch.Subject,
					"url":           url,
				}))
			case xmlOut:
				writeXMLResult(env, "create_change_result", func(b *strings.Builder) {
					fmt.Fprintf(b, "  <change_number>%d</change_number>\n", ch.Number)
					fmt.Fprintf(b, "  <change_id>%s</change_id>\n", output.EscapeXML(ch.ChangeID))
					fmt.Fprintf(b, "  <project>%s</project>\n", output.CDATA(ch.Project))
					fmt.Fprintf(b, "  <branch>%s</branch>\n", output.CDATA(ch.Branch))
					fmt.Fprintf(b, "  <subject>%s</subject>\n", output.CDATA(ch.Subject))
					fmt.Fprintf(b, "  <url>%s</url>\n", output.EscapeXML(url))
				})
			default:
				env.printf("✓ Created change %d: %s\n%s\n", ch.Number, ch.Subject, url)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&project, "project", "", "Project name (required)")
	cmd.Flags().StringVar(&branch, "branch", "", "Target branch (required)")
	cmd.Flags().StringVar(&subject, "subject", "", "Commit subject (required)")
	cmd.Flags().StringVar(&topic, "topic", "", "Change topic")
	cmd.Flags().StringVar(&base, "base", "", "Base change ID or 40-hex commit SHA")
	cmd.Flags().BoolVar(&wip, "wip", false, "Create as work-in-progress")
	cmd.Flags().BoolVar(&private, "private", false, "Create as private change")
	cmd.Flags().StringVar(&notifyRaw, "notify", "", "Notification level: none, owner, owner_reviewers, all")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "create_change_result")
	return cmd
}

func newDeleteChangeCmd(env *Env) *cobra.Command {
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "delete-change [change-id]",
		Short: "Delete a change (auto-detects from HEAD if omitted)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			changeID, err := actionChangeID(env, cmd, args)
			if err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			if err := client.DeleteChange(cmd.Context(), changeID); err != nil {
				return err
			}
			switch {
			case jsonOut:
				env.println(output.JSON(map[string]any{
					"status":    "success",
					"change_id": changeID,
				}))
			case xmlOut:
				writeXMLResult(env, "delete_change_result", func(b *strings.Builder) {
					fmt.Fprintf(b, "  <change_id>%s</change_id>\n", output.EscapeXML(changeID))
				})
			default:
				env.printf("✓ Deleted change %s\n", changeID)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "delete_change_result")
	return cmd
}

func newCommitMsgCmd(env *Env) *cobra.Command {
	var (
		setMsg    string
		notifyRaw string
		jsonOut   bool
		xmlOut    bool
	)
	cmd := &cobra.Command{
		Use:   "commit-msg [change-id]",
		Short: "Get or set a change's commit message",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			setChanged := cmd.Flags().Changed("set")
			if setChanged && strings.TrimSpace(setMsg) == "" {
				return apperr.New(apperr.KindUsage, "--set commit message cannot be empty")
			}
			notify, err := parseNotifyLevel(notifyRaw)
			if err != nil {
				return err
			}
			changeID, err := actionChangeID(env, cmd, args)
			if err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			if setChanged {
				if err := client.SetCommitMessage(cmd.Context(), changeID, setMsg, notify); err != nil {
					return err
				}
				switch {
				case jsonOut:
					res := map[string]any{"status": "success", "change_id": changeID, "message": setMsg}
					if notify != "" {
						res["notify"] = notify
					}
					env.println(output.JSON(res))
				case xmlOut:
					writeXMLResult(env, "commit_msg_result", func(b *strings.Builder) {
						fmt.Fprintf(b, "  <change_id>%s</change_id>\n", output.EscapeXML(changeID))
						fmt.Fprintf(b, "  <message>%s</message>\n", output.CDATA(setMsg))
						if notify != "" {
							fmt.Fprintf(b, "  <notify>%s</notify>\n", output.EscapeXML(notify))
						}
					})
				default:
					env.printf("✓ Updated commit message on change %s\n", changeID)
				}
				return nil
			}
			info, err := client.GetCommitMessage(cmd.Context(), changeID)
			if err != nil {
				return err
			}
			footerKeys := make([]string, 0, len(info.Footers))
			for k := range info.Footers {
				footerKeys = append(footerKeys, k)
			}
			sort.Strings(footerKeys)
			switch {
			case jsonOut:
				footers := info.Footers
				if footers == nil {
					footers = map[string]string{}
				}
				env.println(output.JSON(map[string]any{
					"status":       "success",
					"change_id":    changeID,
					"subject":      info.Subject,
					"full_message": info.FullMessage,
					"footers":      footers,
				}))
			case xmlOut:
				writeXMLResult(env, "commit_msg_result", func(b *strings.Builder) {
					fmt.Fprintf(b, "  <change_id>%s</change_id>\n", output.EscapeXML(changeID))
					fmt.Fprintf(b, "  <subject>%s</subject>\n", output.CDATA(info.Subject))
					fmt.Fprintf(b, "  <full_message>%s</full_message>\n", output.CDATA(info.FullMessage))
					b.WriteString("  <footers>\n")
					for _, k := range footerKeys {
						fmt.Fprintf(b, "    <footer key=\"%s\">%s</footer>\n", output.EscapeXML(k), output.CDATA(info.Footers[k]))
					}
					b.WriteString("  </footers>\n")
				})
			default:
				if info.FullMessage != "" {
					env.println(strings.TrimRight(info.FullMessage, "\n"))
				} else {
					env.println(info.Subject)
				}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&setMsg, "set", "", "Set new commit message")
	cmd.Flags().StringVar(&notifyRaw, "notify", "", "Notification level when updating commit message")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "commit_msg_result")
	return cmd
}

func newEditCmd(env *Env) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "edit",
		Short: "Manage a server-side change edit",
	}
	cmd.AddCommand(
		newEditShowCmd(env),
		newEditPutCmd(env),
		newEditCatCmd(env),
		newEditDeleteFileCmd(env),
		newEditRenameCmd(env),
		newEditRestoreCmd(env),
		newEditMessageCmd(env),
		newEditPublishCmd(env),
		newEditRebaseCmd(env),
		newEditDeleteCmd(env),
	)
	return cmd
}

func newEditShowCmd(env *Env) *cobra.Command {
	var listFiles, jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "show [change-id]",
		Short: "Show the active change edit and modified files",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			changeID, err := actionChangeID(env, cmd, args)
			if err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			edit, err := client.GetChangeEdit(cmd.Context(), changeID, listFiles)
			if err != nil {
				return err
			}
			if edit == nil {
				switch {
				case jsonOut:
					env.println(output.JSON(map[string]any{
						"status":    "success",
						"change_id": changeID,
						"has_edit":  false,
						"files":     []any{},
					}))
				case xmlOut:
					writeXMLResult(env, "edit_show_result", func(b *strings.Builder) {
						fmt.Fprintf(b, "  <change_id>%s</change_id>\n", output.EscapeXML(changeID))
						b.WriteString("  <has_edit>false</has_edit>\n")
						b.WriteString("  <files />\n")
					})
				default:
					env.printf("No active change edit on change %s\n", changeID)
				}
				return nil
			}
			type editFile struct {
				Path          string `json:"path"`
				Status        string `json:"status"`
				LinesInserted int    `json:"lines_inserted"`
				LinesDeleted  int    `json:"lines_deleted"`
			}
			files := make([]editFile, 0, len(edit.Files))
			for p, fi := range edit.Files {
				st := fi.Status
				if st == "" {
					st = "M"
				}
				files = append(files, editFile{Path: p, Status: st, LinesInserted: fi.LinesInserted, LinesDeleted: fi.LinesDeleted})
			}
			sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
			commitSHA, commitSubj := "", ""
			if edit.Commit != nil {
				commitSHA = edit.Commit.Commit
				commitSubj = edit.Commit.Subject
			}
			switch {
			case jsonOut:
				env.println(output.JSON(map[string]any{
					"status":                "success",
					"change_id":             changeID,
					"has_edit":              true,
					"base_revision":         edit.BaseRevision,
					"base_patch_set_number": edit.BasePatchSetNumber,
					"ref":                   edit.Ref,
					"commit":                commitSHA,
					"subject":               commitSubj,
					"files":                 files,
				}))
			case xmlOut:
				writeXMLResult(env, "edit_show_result", func(b *strings.Builder) {
					fmt.Fprintf(b, "  <change_id>%s</change_id>\n", output.EscapeXML(changeID))
					b.WriteString("  <has_edit>true</has_edit>\n")
					fmt.Fprintf(b, "  <base_revision>%s</base_revision>\n", output.EscapeXML(edit.BaseRevision))
					fmt.Fprintf(b, "  <base_patch_set_number>%d</base_patch_set_number>\n", edit.BasePatchSetNumber)
					fmt.Fprintf(b, "  <ref>%s</ref>\n", output.EscapeXML(edit.Ref))
					if commitSHA != "" {
						fmt.Fprintf(b, "  <commit>%s</commit>\n", output.EscapeXML(commitSHA))
					}
					if commitSubj != "" {
						fmt.Fprintf(b, "  <subject>%s</subject>\n", output.CDATA(commitSubj))
					}
					b.WriteString("  <files>\n")
					for _, f := range files {
						b.WriteString("    <file>\n")
						fmt.Fprintf(b, "      <path>%s</path>\n", output.CDATA(f.Path))
						fmt.Fprintf(b, "      <status>%s</status>\n", output.EscapeXML(f.Status))
						fmt.Fprintf(b, "      <lines_inserted>%d</lines_inserted>\n", f.LinesInserted)
						fmt.Fprintf(b, "      <lines_deleted>%d</lines_deleted>\n", f.LinesDeleted)
						b.WriteString("    </file>\n")
					}
					b.WriteString("  </files>\n")
				})
			default:
				env.printf("Change edit for %s (base PS%d %s)\n", changeID, edit.BasePatchSetNumber, edit.BaseRevision)
				if edit.Ref != "" {
					env.printf("  Ref: %s\n", edit.Ref)
				}
				if commitSubj != "" {
					env.printf("  Subject: %s\n", commitSubj)
				}
				for _, f := range files {
					env.printf("  %s %s\n", f.Status, f.Path)
				}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&listFiles, "list", true, "Include edited file list")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "edit_show_result")
	return cmd
}

func newEditPutCmd(env *Env) *cobra.Command {
	var (
		changeFlag string
		data       string
		inputPath  string
		jsonOut    bool
		xmlOut     bool
	)
	cmd := &cobra.Command{
		Use:   "put [change-id] <file>",
		Short: "Create or update a file in a change edit",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			dataChanged := cmd.Flags().Changed("data")
			inputChanged := cmd.Flags().Changed("input")
			if dataChanged && inputChanged {
				return apperr.New(apperr.KindUsage, "--data and --input are mutually exclusive")
			}
			if inputChanged && strings.TrimSpace(inputPath) == "" {
				return apperr.New(apperr.KindUsage, "--input file path cannot be empty")
			}
			changeID, filePath, err := resolveChangeAndTarget(env, cmd, changeFlag, args, "file path")
			if err != nil {
				return err
			}
			var content []byte
			switch {
			case inputChanged:
				resolvedPath := inputPath
				if !filepath.IsAbs(resolvedPath) && env.WorkDir != "" {
					resolvedPath = filepath.Join(env.WorkDir, resolvedPath)
				}
				content, err = os.ReadFile(resolvedPath)
				if err != nil {
					return apperr.ExitWith(apperr.ExitIO, fmt.Sprintf("Failed to read input file %s: %v", resolvedPath, err), false)
				}
			case dataChanged:
				content = []byte(data)
			default:
				piped, ok, readErr := env.readPipedStdin(cmd.Context())
				if readErr != nil {
					return readErr
				}
				if !ok {
					return apperr.New(apperr.KindUsage, "Content is required via --data, --input, or piped stdin")
				}
				content = []byte(piped)
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			if err := client.PutChangeEditFile(cmd.Context(), changeID, filePath, content); err != nil {
				return err
			}
			switch {
			case jsonOut:
				env.println(output.JSON(map[string]any{
					"status":    "success",
					"change_id": changeID,
					"file":      filePath,
					"bytes":     len(content),
				}))
			case xmlOut:
				writeXMLResult(env, "edit_put_result", func(b *strings.Builder) {
					fmt.Fprintf(b, "  <change_id>%s</change_id>\n", output.EscapeXML(changeID))
					fmt.Fprintf(b, "  <file>%s</file>\n", output.CDATA(filePath))
					fmt.Fprintf(b, "  <bytes>%d</bytes>\n", len(content))
				})
			default:
				env.printf("✓ Updated %s in change edit for %s (%d bytes)\n", filePath, changeID, len(content))
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&changeFlag, "change", "c", "", "Change ID (default: Change-Id from HEAD)")
	cmd.Flags().StringVar(&data, "data", "", "Inline file content")
	cmd.Flags().StringVar(&inputPath, "input", "", "Local file path to upload")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "edit_put_result")
	return cmd
}

func newEditCatCmd(env *Env) *cobra.Command {
	var (
		changeFlag string
		jsonOut    bool
		xmlOut     bool
	)
	cmd := &cobra.Command{
		Use:   "cat [change-id] <file>",
		Short: "Print a file's content from the active change edit",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			changeID, filePath, err := resolveChangeAndTarget(env, cmd, changeFlag, args, "file path")
			if err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			content, err := client.GetChangeEditFileContent(cmd.Context(), changeID, filePath)
			if err != nil {
				return err
			}
			switch {
			case jsonOut:
				env.println(output.JSON(map[string]any{
					"status":    "success",
					"change_id": changeID,
					"file":      filePath,
					"content":   string(content),
				}))
			case xmlOut:
				writeXMLResult(env, "edit_cat_result", func(b *strings.Builder) {
					fmt.Fprintf(b, "  <change_id>%s</change_id>\n", output.EscapeXML(changeID))
					fmt.Fprintf(b, "  <file>%s</file>\n", output.CDATA(filePath))
					fmt.Fprintf(b, "  <content>%s</content>\n", output.CDATA(string(content)))
				})
			default:
				_, _ = env.Stdout.Write(content)
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&changeFlag, "change", "c", "", "Change ID (default: Change-Id from HEAD)")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "edit_cat_result")
	return cmd
}

func newEditDeleteFileCmd(env *Env) *cobra.Command {
	var (
		changeFlag string
		jsonOut    bool
		xmlOut     bool
	)
	cmd := &cobra.Command{
		Use:   "delete-file [change-id] <file>",
		Short: "Delete a file in a change edit",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			changeID, filePath, err := resolveChangeAndTarget(env, cmd, changeFlag, args, "file path")
			if err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			if err := client.DeleteChangeEditFile(cmd.Context(), changeID, filePath); err != nil {
				return err
			}
			switch {
			case jsonOut:
				env.println(output.JSON(map[string]any{
					"status":    "success",
					"change_id": changeID,
					"file":      filePath,
				}))
			case xmlOut:
				writeXMLResult(env, "edit_delete_file_result", func(b *strings.Builder) {
					fmt.Fprintf(b, "  <change_id>%s</change_id>\n", output.EscapeXML(changeID))
					fmt.Fprintf(b, "  <file>%s</file>\n", output.CDATA(filePath))
				})
			default:
				env.printf("✓ Deleted %s in change edit for %s\n", filePath, changeID)
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&changeFlag, "change", "c", "", "Change ID (default: Change-Id from HEAD)")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "edit_delete_file_result")
	return cmd
}

func newEditRenameCmd(env *Env) *cobra.Command {
	var (
		changeFlag string
		jsonOut    bool
		xmlOut     bool
	)
	cmd := &cobra.Command{
		Use:   "rename [change-id] <old> <new>",
		Short: "Rename a file in a change edit",
		Args:  cobra.RangeArgs(1, 3),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			if len(args) < 2 {
				return apperr.New(apperr.KindUsage, "usage: ger edit rename [change-id] <old> <new>")
			}
			changeArg := changeFlag
			var oldPath, newPath string
			if len(args) == 3 {
				if changeFlag != "" {
					return apperr.New(apperr.KindUsage, "use either -c/--change or a change-id argument, not both")
				}
				changeArg, oldPath, newPath = args[0], args[1], args[2]
			} else {
				oldPath, newPath = args[0], args[1]
			}
			if strings.TrimSpace(oldPath) == "" || strings.TrimSpace(newPath) == "" {
				return apperr.New(apperr.KindUsage, "old and new file paths cannot be empty")
			}
			changeID, err := env.resolveChangeID(cmd.Context(), changeArg)
			if err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			if err := client.RenameChangeEditFile(cmd.Context(), changeID, oldPath, newPath); err != nil {
				return err
			}
			switch {
			case jsonOut:
				env.println(output.JSON(map[string]any{
					"status":    "success",
					"change_id": changeID,
					"old_path":  oldPath,
					"new_path":  newPath,
				}))
			case xmlOut:
				writeXMLResult(env, "edit_rename_result", func(b *strings.Builder) {
					fmt.Fprintf(b, "  <change_id>%s</change_id>\n", output.EscapeXML(changeID))
					fmt.Fprintf(b, "  <old_path>%s</old_path>\n", output.CDATA(oldPath))
					fmt.Fprintf(b, "  <new_path>%s</new_path>\n", output.CDATA(newPath))
				})
			default:
				env.printf("✓ Renamed %s -> %s in change edit for %s\n", oldPath, newPath, changeID)
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&changeFlag, "change", "c", "", "Change ID (default: Change-Id from HEAD)")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "edit_rename_result")
	return cmd
}

func newEditRestoreCmd(env *Env) *cobra.Command {
	var (
		changeFlag string
		jsonOut    bool
		xmlOut     bool
	)
	cmd := &cobra.Command{
		Use:   "restore [change-id] <file>",
		Short: "Restore a file in a change edit",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			changeID, filePath, err := resolveChangeAndTarget(env, cmd, changeFlag, args, "file path")
			if err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			if err := client.RestoreChangeEditFile(cmd.Context(), changeID, filePath); err != nil {
				return err
			}
			switch {
			case jsonOut:
				env.println(output.JSON(map[string]any{
					"status":       "success",
					"change_id":    changeID,
					"restore_path": filePath,
				}))
			case xmlOut:
				writeXMLResult(env, "edit_restore_result", func(b *strings.Builder) {
					fmt.Fprintf(b, "  <change_id>%s</change_id>\n", output.EscapeXML(changeID))
					fmt.Fprintf(b, "  <restore_path>%s</restore_path>\n", output.CDATA(filePath))
				})
			default:
				env.printf("✓ Restored %s in change edit for %s\n", filePath, changeID)
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&changeFlag, "change", "c", "", "Change ID (default: Change-Id from HEAD)")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "edit_restore_result")
	return cmd
}

func newEditMessageCmd(env *Env) *cobra.Command {
	var (
		setMsg  string
		jsonOut bool
		xmlOut  bool
	)
	cmd := &cobra.Command{
		Use:   "message [change-id]",
		Short: "Get or set the commit message of a change edit",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			setChanged := cmd.Flags().Changed("set")
			if setChanged && strings.TrimSpace(setMsg) == "" {
				return apperr.New(apperr.KindUsage, "--set commit message cannot be empty")
			}
			changeID, err := actionChangeID(env, cmd, args)
			if err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			msg := setMsg
			if setChanged {
				if err := client.SetChangeEditMessage(cmd.Context(), changeID, setMsg); err != nil {
					return err
				}
			} else {
				msg, err = client.GetChangeEditMessage(cmd.Context(), changeID)
				if err != nil {
					return err
				}
			}
			switch {
			case jsonOut:
				env.println(output.JSON(map[string]any{
					"status":    "success",
					"change_id": changeID,
					"message":   msg,
				}))
			case xmlOut:
				writeXMLResult(env, "edit_message_result", func(b *strings.Builder) {
					fmt.Fprintf(b, "  <change_id>%s</change_id>\n", output.EscapeXML(changeID))
					fmt.Fprintf(b, "  <message>%s</message>\n", output.CDATA(msg))
				})
			default:
				if setChanged {
					env.printf("✓ Updated change edit commit message on %s\n", changeID)
				} else {
					env.println(strings.TrimRight(msg, "\n"))
				}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&setMsg, "set", "", "Set new commit message on the change edit")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "edit_message_result")
	return cmd
}

func newEditPublishCmd(env *Env) *cobra.Command {
	var (
		notifyRaw string
		jsonOut   bool
		xmlOut    bool
	)
	cmd := &cobra.Command{
		Use:   "publish [change-id]",
		Short: "Publish the active change edit as a new patchset",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			notify, err := parseNotifyLevel(notifyRaw)
			if err != nil {
				return err
			}
			changeID, err := actionChangeID(env, cmd, args)
			if err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			if err := client.PublishChangeEdit(cmd.Context(), changeID, notify); err != nil {
				return err
			}
			switch {
			case jsonOut:
				res := map[string]any{"status": "success", "change_id": changeID}
				if notify != "" {
					res["notify"] = notify
				}
				env.println(output.JSON(res))
			case xmlOut:
				writeXMLResult(env, "edit_publish_result", func(b *strings.Builder) {
					fmt.Fprintf(b, "  <change_id>%s</change_id>\n", output.EscapeXML(changeID))
					if notify != "" {
						fmt.Fprintf(b, "  <notify>%s</notify>\n", output.EscapeXML(notify))
					}
				})
			default:
				env.printf("✓ Published change edit on %s\n", changeID)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&notifyRaw, "notify", "", "Notification level: none, owner, owner_reviewers, all")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "edit_publish_result")
	return cmd
}

func newEditRebaseCmd(env *Env) *cobra.Command {
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "rebase [change-id]",
		Short: "Rebase the active change edit onto the current patchset",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			changeID, err := actionChangeID(env, cmd, args)
			if err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			if err := client.RebaseChangeEdit(cmd.Context(), changeID); err != nil {
				return err
			}
			switch {
			case jsonOut:
				env.println(output.JSON(map[string]any{"status": "success", "change_id": changeID}))
			case xmlOut:
				writeXMLResult(env, "edit_rebase_result", func(b *strings.Builder) {
					fmt.Fprintf(b, "  <change_id>%s</change_id>\n", output.EscapeXML(changeID))
				})
			default:
				env.printf("✓ Rebased change edit on %s\n", changeID)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "edit_rebase_result")
	return cmd
}

func newEditDeleteCmd(env *Env) *cobra.Command {
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "delete [change-id]",
		Short: "Delete the active change edit",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			changeID, err := actionChangeID(env, cmd, args)
			if err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			if err := client.DeleteChangeEdit(cmd.Context(), changeID); err != nil {
				return err
			}
			switch {
			case jsonOut:
				env.println(output.JSON(map[string]any{"status": "success", "change_id": changeID}))
			case xmlOut:
				writeXMLResult(env, "edit_delete_result", func(b *strings.Builder) {
					fmt.Fprintf(b, "  <change_id>%s</change_id>\n", output.EscapeXML(changeID))
				})
			default:
				env.printf("✓ Deleted change edit on %s\n", changeID)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "edit_delete_result")
	return cmd
}

func newBlameCmd(env *Env) *cobra.Command {
	var (
		changeFlag string
		patchset   int
		base       bool
		jsonOut    bool
		xmlOut     bool
	)
	cmd := &cobra.Command{
		Use:   "blame [change-id] <file>",
		Short: "Show git blame information for a file in a change revision",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			if err := resolvePositiveFlag(cmd, "patchset", patchset); err != nil {
				return err
			}
			changeID, filePath, err := resolveChangeAndTarget(env, cmd, changeFlag, args, "file path")
			if err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			rev := revisionFor(patchset)
			entries, err := client.GetFileBlame(cmd.Context(), changeID, rev, filePath, base)
			if err != nil {
				return err
			}
			switch {
			case jsonOut:
				env.println(output.JSON(map[string]any{
					"status":    "success",
					"change_id": changeID,
					"file":      filePath,
					"revision":  rev,
					"base":      base,
					"blame":     entries,
				}))
			case xmlOut:
				writeXMLResult(env, "blame_result", func(b *strings.Builder) {
					fmt.Fprintf(b, "  <change_id>%s</change_id>\n", output.EscapeXML(changeID))
					fmt.Fprintf(b, "  <file>%s</file>\n", output.CDATA(filePath))
					fmt.Fprintf(b, "  <revision>%s</revision>\n", output.EscapeXML(rev))
					fmt.Fprintf(b, "  <base>%t</base>\n", base)
					b.WriteString("  <blame>\n")
					for _, e := range entries {
						b.WriteString("    <entry>\n")
						fmt.Fprintf(b, "      <author>%s</author>\n", output.CDATA(e.Author))
						fmt.Fprintf(b, "      <id>%s</id>\n", output.EscapeXML(e.ID))
						fmt.Fprintf(b, "      <time>%d</time>\n", e.Time)
						fmt.Fprintf(b, "      <commit>%s</commit>\n", output.CDATA(e.Commit))
						b.WriteString("      <ranges>\n")
						for _, r := range e.Ranges {
							fmt.Fprintf(b, "        <range><start>%d</start><end>%d</end></range>\n", r.Start, r.End)
						}
						b.WriteString("      </ranges>\n")
						b.WriteString("    </entry>\n")
					}
					b.WriteString("  </blame>\n")
				})
			default:
				if len(entries) == 0 {
					env.printf("No blame entries for %s\n", filePath)
					return nil
				}
				for _, e := range entries {
					sha := e.ID
					if len(sha) > 7 {
						sha = sha[:7]
					}
					var ranges []string
					for _, r := range e.Ranges {
						ranges = append(ranges, fmt.Sprintf("L%d-%d", r.Start, r.End))
					}
					env.printf("%s  %-20s  %s\n", sha, e.Author, strings.Join(ranges, ","))
				}
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&changeFlag, "change", "c", "", "Change ID (default: Change-Id from HEAD)")
	cmd.Flags().IntVar(&patchset, "patchset", 0, "Patchset number (default: current)")
	cmd.Flags().BoolVar(&base, "base", false, "Blame the base commit instead of the revision")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "blame_result")
	return cmd
}

func newIncludedInCmd(env *Env) *cobra.Command {
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "included-in [change-id]",
		Short: "List branches and tags that include a merged change",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			changeID, err := actionChangeID(env, cmd, args)
			if err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			info, err := client.GetChangeIncludedIn(cmd.Context(), changeID)
			if err != nil {
				return err
			}
			switch {
			case jsonOut:
				res := map[string]any{
					"status":    "success",
					"change_id": changeID,
					"branches":  info.Branches,
					"tags":      info.Tags,
				}
				if len(info.External) > 0 {
					res["external"] = info.External
				}
				env.println(output.JSON(res))
			case xmlOut:
				writeXMLResult(env, "included_in_result", func(b *strings.Builder) {
					fmt.Fprintf(b, "  <change_id>%s</change_id>\n", output.EscapeXML(changeID))
					b.WriteString("  <branches>\n")
					for _, br := range info.Branches {
						fmt.Fprintf(b, "    <branch>%s</branch>\n", output.CDATA(br))
					}
					b.WriteString("  </branches>\n")
					b.WriteString("  <tags>\n")
					for _, t := range info.Tags {
						fmt.Fprintf(b, "    <tag>%s</tag>\n", output.CDATA(t))
					}
					b.WriteString("  </tags>\n")
				})
			default:
				if len(info.Branches) == 0 && len(info.Tags) == 0 {
					env.printf("Change %s is not included in any branches or tags\n", changeID)
					return nil
				}
				if len(info.Branches) > 0 {
					env.println("Branches:")
					for _, br := range info.Branches {
						env.printf("  %s\n", br)
					}
				}
				if len(info.Tags) > 0 {
					env.println("Tags:")
					for _, t := range info.Tags {
						env.printf("  %s\n", t)
					}
				}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "included_in_result")
	return cmd
}

func writeMessageXML(b *strings.Builder, indent string, m gerrit.MessageInfo) {
	fmt.Fprintf(b, "%s<message>\n", indent)
	fmt.Fprintf(b, "%s  <id>%s</id>\n", indent, output.EscapeXML(m.ID))
	if m.Author != nil {
		fmt.Fprintf(b, "%s  <author>%s</author>\n", indent, output.CDATA(m.Author.Label()))
	}
	if m.Date != "" {
		fmt.Fprintf(b, "%s  <date>%s</date>\n", indent, output.EscapeXML(m.Date))
	}
	if m.RevisionNumber > 0 {
		fmt.Fprintf(b, "%s  <revision_number>%d</revision_number>\n", indent, m.RevisionNumber)
	}
	if m.Tag != "" {
		fmt.Fprintf(b, "%s  <tag>%s</tag>\n", indent, output.EscapeXML(m.Tag))
	}
	fmt.Fprintf(b, "%s  <body>%s</body>\n", indent, output.CDATA(m.Message))
	fmt.Fprintf(b, "%s</message>\n", indent)
}

func newMessagesCmd(env *Env) *cobra.Command {
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "messages [change-id]",
		Short: "List, inspect, or delete change messages",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			changeID, err := actionChangeID(env, cmd, args)
			if err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			msgs, err := client.ListChangeMessages(cmd.Context(), changeID)
			if err != nil {
				return err
			}
			switch {
			case jsonOut:
				env.println(output.JSON(map[string]any{
					"status":    "success",
					"change_id": changeID,
					"count":     len(msgs),
					"messages":  msgs,
				}))
			case xmlOut:
				writeXMLResult(env, "messages_result", func(b *strings.Builder) {
					fmt.Fprintf(b, "  <change_id>%s</change_id>\n", output.EscapeXML(changeID))
					fmt.Fprintf(b, "  <count>%d</count>\n", len(msgs))
					b.WriteString("  <messages>\n")
					for _, m := range msgs {
						writeMessageXML(b, "    ", m)
					}
					b.WriteString("  </messages>\n")
				})
			default:
				if len(msgs) == 0 {
					env.printf("No messages on change %s\n", changeID)
					return nil
				}
				for _, m := range msgs {
					author := "Unknown"
					if m.Author != nil {
						author = m.Author.Label()
					}
					env.printf("[%s] PS%d %s (%s)\n  %s\n", m.ID, m.RevisionNumber, author, output.FormatDate(m.Date), m.Message)
				}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "messages_result")
	cmd.AddCommand(newMessagesGetCmd(env), newMessagesDeleteCmd(env))
	return cmd
}

func newMessagesGetCmd(env *Env) *cobra.Command {
	var (
		changeFlag string
		jsonOut    bool
		xmlOut     bool
	)
	cmd := &cobra.Command{
		Use:   "get [change-id] <msg-id>",
		Short: "Get a single change message by ID",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			changeID, msgID, err := resolveChangeAndTarget(env, cmd, changeFlag, args, "message ID")
			if err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			m, err := client.GetChangeMessage(cmd.Context(), changeID, msgID)
			if err != nil {
				return err
			}
			switch {
			case jsonOut:
				env.println(output.JSON(map[string]any{
					"status":    "success",
					"change_id": changeID,
					"message":   m,
				}))
			case xmlOut:
				writeXMLResult(env, "message_result", func(b *strings.Builder) {
					fmt.Fprintf(b, "  <change_id>%s</change_id>\n", output.EscapeXML(changeID))
					writeMessageXML(b, "  ", *m)
				})
			default:
				author := "Unknown"
				if m.Author != nil {
					author = m.Author.Label()
				}
				env.printf("[%s] PS%d %s (%s)\n%s\n", m.ID, m.RevisionNumber, author, output.FormatDate(m.Date), m.Message)
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&changeFlag, "change", "c", "", "Change ID (default: Change-Id from HEAD)")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "message_result")
	return cmd
}

func newMessagesDeleteCmd(env *Env) *cobra.Command {
	var (
		changeFlag string
		reason     string
		jsonOut    bool
		xmlOut     bool
	)
	cmd := &cobra.Command{
		Use:   "delete [change-id] <msg-id>",
		Short: "Delete a change message by ID",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			changeID, msgID, err := resolveChangeAndTarget(env, cmd, changeFlag, args, "message ID")
			if err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			m, err := client.DeleteChangeMessage(cmd.Context(), changeID, msgID, reason)
			if err != nil {
				return err
			}
			switch {
			case jsonOut:
				res := map[string]any{"status": "success", "change_id": changeID, "message_id": msgID, "message": m}
				if reason != "" {
					res["reason"] = reason
				}
				env.println(output.JSON(res))
			case xmlOut:
				writeXMLResult(env, "message_delete_result", func(b *strings.Builder) {
					fmt.Fprintf(b, "  <change_id>%s</change_id>\n", output.EscapeXML(changeID))
					fmt.Fprintf(b, "  <message_id>%s</message_id>\n", output.EscapeXML(msgID))
					if reason != "" {
						fmt.Fprintf(b, "  <reason>%s</reason>\n", output.CDATA(reason))
					}
					if m != nil {
						writeMessageXML(b, "  ", *m)
					}
				})
			default:
				env.printf("✓ Deleted message %s on change %s\n", msgID, changeID)
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&changeFlag, "change", "c", "", "Change ID (default: Change-Id from HEAD)")
	cmd.Flags().StringVar(&reason, "reason", "", "Reason for deleting the change message")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "message_delete_result")
	return cmd
}

func newVotesCmd(env *Env) *cobra.Command {
	var (
		changeFlag string
		jsonOut    bool
		xmlOut     bool
	)
	cmd := &cobra.Command{
		Use:   "votes [change-id] <reviewer>",
		Short: "List or delete votes for a reviewer on a change",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			changeID, reviewer, err := resolveChangeAndTarget(env, cmd, changeFlag, args, "reviewer")
			if err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			votes, err := client.ListReviewerVotes(cmd.Context(), changeID, reviewer)
			if err != nil {
				return err
			}
			labels := make([]string, 0, len(votes))
			for l := range votes {
				labels = append(labels, l)
			}
			sort.Strings(labels)
			switch {
			case jsonOut:
				env.println(output.JSON(map[string]any{
					"status":    "success",
					"change_id": changeID,
					"reviewer":  reviewer,
					"votes":     votes,
				}))
			case xmlOut:
				writeXMLResult(env, "votes_result", func(b *strings.Builder) {
					fmt.Fprintf(b, "  <change_id>%s</change_id>\n", output.EscapeXML(changeID))
					fmt.Fprintf(b, "  <reviewer>%s</reviewer>\n", output.CDATA(reviewer))
					b.WriteString("  <votes>\n")
					for _, l := range labels {
						fmt.Fprintf(b, "    <vote><label>%s</label><value>%d</value></vote>\n", output.CDATA(l), votes[l])
					}
					b.WriteString("  </votes>\n")
				})
			default:
				if len(labels) == 0 {
					env.printf("No votes for %s on change %s\n", reviewer, changeID)
					return nil
				}
				for _, l := range labels {
					env.printf("%s: %+d\n", l, votes[l])
				}
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&changeFlag, "change", "c", "", "Change ID (default: Change-Id from HEAD)")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "votes_result")
	cmd.AddCommand(newVotesDeleteCmd(env))
	return cmd
}

func newVotesDeleteCmd(env *Env) *cobra.Command {
	var (
		changeFlag   string
		reviewerFlag string
		notifyRaw    string
		jsonOut      bool
		xmlOut       bool
	)
	cmd := &cobra.Command{
		Use:   "delete [change-id] [reviewer] <label>",
		Short: "Delete a reviewer's vote on a label",
		Args:  cobra.RangeArgs(1, 3),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			notify, err := parseNotifyLevel(notifyRaw)
			if err != nil {
				return err
			}
			var changeArg, reviewer, label string
			if strings.TrimSpace(reviewerFlag) != "" {
				reviewer = strings.TrimSpace(reviewerFlag)
				switch len(args) {
				case 1:
					changeArg, label = changeFlag, args[0]
				case 2:
					if changeFlag != "" {
						return apperr.New(apperr.KindUsage, "use either -c/--change or a change-id argument, not both")
					}
					changeArg, label = args[0], args[1]
				default:
					return apperr.New(apperr.KindUsage, "too many arguments when --reviewer is set")
				}
			} else {
				switch len(args) {
				case 2:
					changeArg, reviewer, label = changeFlag, args[0], args[1]
				case 3:
					if changeFlag != "" {
						return apperr.New(apperr.KindUsage, "use either -c/--change or a change-id argument, not both")
					}
					changeArg, reviewer, label = args[0], args[1], args[2]
				default:
					return apperr.New(apperr.KindUsage, "reviewer and label are required (pass <reviewer> <label> or use --reviewer)")
				}
			}
			if strings.TrimSpace(reviewer) == "" || strings.TrimSpace(label) == "" {
				return apperr.New(apperr.KindUsage, "reviewer and label cannot be empty")
			}
			changeID, err := env.resolveChangeID(cmd.Context(), changeArg)
			if err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			if err := client.DeleteVote(cmd.Context(), changeID, reviewer, label, notify); err != nil {
				return err
			}
			switch {
			case jsonOut:
				res := map[string]any{"status": "success", "change_id": changeID, "reviewer": reviewer, "label": label}
				if notify != "" {
					res["notify"] = notify
				}
				env.println(output.JSON(res))
			case xmlOut:
				writeXMLResult(env, "vote_delete_result", func(b *strings.Builder) {
					fmt.Fprintf(b, "  <change_id>%s</change_id>\n", output.EscapeXML(changeID))
					fmt.Fprintf(b, "  <reviewer>%s</reviewer>\n", output.CDATA(reviewer))
					fmt.Fprintf(b, "  <label>%s</label>\n", output.CDATA(label))
					if notify != "" {
						fmt.Fprintf(b, "  <notify>%s</notify>\n", output.EscapeXML(notify))
					}
				})
			default:
				env.printf("✓ Deleted vote %s for %s on change %s\n", label, reviewer, changeID)
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&changeFlag, "change", "c", "", "Change ID (default: Change-Id from HEAD)")
	cmd.Flags().StringVarP(&reviewerFlag, "reviewer", "r", "", "Reviewer identifier")
	cmd.Flags().StringVar(&notifyRaw, "notify", "", "Notification level: none, owner, owner_reviewers, all")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "vote_delete_result")
	return cmd
}

func newActionsCmd(env *Env) *cobra.Command {
	var (
		patchset int
		jsonOut  bool
		xmlOut   bool
	)
	cmd := &cobra.Command{
		Use:   "actions [change-id]",
		Short: "List available REST actions for a change or patchset",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			if err := resolvePositiveFlag(cmd, "patchset", patchset); err != nil {
				return err
			}
			changeID, err := actionChangeID(env, cmd, args)
			if err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			var raw map[string]gerrit.ActionInfo
			rev := ""
			if cmd.Flags().Changed("patchset") {
				rev = strconv.Itoa(patchset)
				raw, err = client.GetRevisionActions(cmd.Context(), changeID, rev)
			} else {
				raw, err = client.GetChangeActions(cmd.Context(), changeID)
			}
			if err != nil {
				return err
			}
			type actionRow struct {
				Name    string `json:"name"`
				Method  string `json:"method,omitempty"`
				Label   string `json:"label,omitempty"`
				Title   string `json:"title,omitempty"`
				Enabled bool   `json:"enabled"`
			}
			rows := make([]actionRow, 0, len(raw))
			for k, a := range raw {
				rows = append(rows, actionRow{Name: k, Method: a.Method, Label: a.Label, Title: a.Title, Enabled: a.Enabled})
			}
			sort.Slice(rows, func(i, j int) bool { return rows[i].Name < rows[j].Name })
			switch {
			case jsonOut:
				res := map[string]any{"status": "success", "change_id": changeID, "actions": rows}
				if rev != "" {
					res["revision"] = rev
				}
				env.println(output.JSON(res))
			case xmlOut:
				writeXMLResult(env, "actions_result", func(b *strings.Builder) {
					fmt.Fprintf(b, "  <change_id>%s</change_id>\n", output.EscapeXML(changeID))
					if rev != "" {
						fmt.Fprintf(b, "  <revision>%s</revision>\n", output.EscapeXML(rev))
					}
					b.WriteString("  <actions>\n")
					for _, a := range rows {
						b.WriteString("    <action>\n")
						fmt.Fprintf(b, "      <name>%s</name>\n", output.EscapeXML(a.Name))
						fmt.Fprintf(b, "      <method>%s</method>\n", output.EscapeXML(a.Method))
						fmt.Fprintf(b, "      <label>%s</label>\n", output.CDATA(a.Label))
						fmt.Fprintf(b, "      <title>%s</title>\n", output.CDATA(a.Title))
						fmt.Fprintf(b, "      <enabled>%t</enabled>\n", a.Enabled)
						b.WriteString("    </action>\n")
					}
					b.WriteString("  </actions>\n")
				})
			default:
				if len(rows) == 0 {
					env.printf("No actions available for change %s\n", changeID)
					return nil
				}
				for _, a := range rows {
					state := "disabled"
					if a.Enabled {
						state = "enabled"
					}
					env.printf("%-16s %-6s %-8s %s\n", a.Name, a.Method, state, a.Label)
				}
			}
			return nil
		},
	}
	cmd.Flags().IntVar(&patchset, "patchset", 0, "Patchset number for revision-level actions")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "actions_result")
	return cmd
}

func newDescriptionCmd(env *Env) *cobra.Command {
	var (
		patchset int
		setDesc  string
		jsonOut  bool
		xmlOut   bool
	)
	cmd := &cobra.Command{
		Use:   "description [change-id]",
		Short: "Get or set a patchset's description",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			if err := resolvePositiveFlag(cmd, "patchset", patchset); err != nil {
				return err
			}
			changeID, err := actionChangeID(env, cmd, args)
			if err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			rev := revisionFor(patchset)
			setChanged := cmd.Flags().Changed("set")
			var desc string
			if setChanged {
				desc, err = client.SetRevisionDescription(cmd.Context(), changeID, rev, setDesc)
			} else {
				desc, err = client.GetRevisionDescription(cmd.Context(), changeID, rev)
			}
			if err != nil {
				return err
			}
			switch {
			case jsonOut:
				env.println(output.JSON(map[string]any{
					"status":      "success",
					"change_id":   changeID,
					"revision":    rev,
					"description": desc,
				}))
			case xmlOut:
				writeXMLResult(env, "description_result", func(b *strings.Builder) {
					fmt.Fprintf(b, "  <change_id>%s</change_id>\n", output.EscapeXML(changeID))
					fmt.Fprintf(b, "  <revision>%s</revision>\n", output.EscapeXML(rev))
					fmt.Fprintf(b, "  <description>%s</description>\n", output.CDATA(desc))
				})
			default:
				switch {
				case setChanged:
					env.printf("✓ Updated description for %s (%s)\n", changeID, rev)
				case desc == "":
					env.println("(empty)")
				default:
					env.println(desc)
				}
			}
			return nil
		},
	}
	cmd.Flags().IntVar(&patchset, "patchset", 0, "Patchset number (default: current)")
	cmd.Flags().StringVar(&setDesc, "set", "", "Set patchset description")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "description_result")
	return cmd
}

func runSimpleChangeToggle(
	env *Env,
	cmd *cobra.Command,
	args []string,
	jsonOut, xmlOut bool,
	xmlTag, fieldName string,
	active bool,
	activeMsg, inactiveMsg string,
	fn func(context.Context, *gerrit.Client, string) error,
) error {
	if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
		return err
	}
	changeID, err := actionChangeID(env, cmd, args)
	if err != nil {
		return err
	}
	client, _, err := env.client()
	if err != nil {
		return err
	}
	if err := fn(cmd.Context(), client, changeID); err != nil {
		return err
	}
	switch {
	case jsonOut:
		env.println(output.JSON(map[string]any{
			"status":    "success",
			"change_id": changeID,
			fieldName:   active,
		}))
	case xmlOut:
		writeXMLResult(env, xmlTag, func(b *strings.Builder) {
			fmt.Fprintf(b, "  <change_id>%s</change_id>\n", output.EscapeXML(changeID))
			fmt.Fprintf(b, "  <%s>%t</%s>\n", fieldName, active, fieldName)
		})
	default:
		if active {
			env.printf("✓ %s %s\n", activeMsg, changeID)
		} else {
			env.printf("✓ %s %s\n", inactiveMsg, changeID)
		}
	}
	return nil
}

func newIgnoreCmd(env *Env) *cobra.Command {
	var unignore, jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "ignore [change-id]",
		Short: "Ignore or unignore notifications for a change",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runSimpleChangeToggle(env, cmd, args, jsonOut, xmlOut, "ignore_result", "ignored", !unignore,
				"Ignored change", "Unignored change",
				func(ctx context.Context, c *gerrit.Client, id string) error {
					if unignore {
						return c.UnignoreChange(ctx, id)
					}
					return c.IgnoreChange(ctx, id)
				})
		},
	}
	cmd.Flags().BoolVar(&unignore, "unignore", false, "Stop ignoring the change")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "ignore_result")
	return cmd
}

func newMarkReviewedCmd(env *Env) *cobra.Command {
	var unreviewed, jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "mark-reviewed [change-id]",
		Short: "Mark a change reviewed or unreviewed for the current user",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runSimpleChangeToggle(env, cmd, args, jsonOut, xmlOut, "mark_reviewed_result", "reviewed", !unreviewed,
				"Marked change reviewed:", "Marked change unreviewed:",
				func(ctx context.Context, c *gerrit.Client, id string) error {
					if unreviewed {
						return c.MarkChangeUnreviewed(ctx, id)
					}
					return c.MarkChangeReviewed(ctx, id)
				})
		},
	}
	cmd.Flags().BoolVar(&unreviewed, "unreviewed", false, "Mark the change as unreviewed")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "mark_reviewed_result")
	return cmd
}

func newAssigneeCmd(env *Env) *cobra.Command {
	var (
		setAssignee string
		del         bool
		jsonOut     bool
		xmlOut      bool
	)
	cmd := &cobra.Command{
		Use:   "assignee [change-id]",
		Short: "Get, set, or delete the assignee of a change",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			setChanged := cmd.Flags().Changed("set")
			if setChanged && del {
				return apperr.New(apperr.KindUsage, "--set and --delete are mutually exclusive")
			}
			if setChanged && strings.TrimSpace(setAssignee) == "" {
				return apperr.New(apperr.KindUsage, "--set assignee cannot be empty")
			}
			changeID, err := actionChangeID(env, cmd, args)
			if err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			if del {
				if err := client.DeleteAssignee(cmd.Context(), changeID); err != nil {
					return err
				}
				switch {
				case jsonOut:
					env.println(output.JSON(map[string]any{"status": "success", "change_id": changeID, "deleted": true}))
				case xmlOut:
					writeXMLResult(env, "assignee_result", func(b *strings.Builder) {
						fmt.Fprintf(b, "  <change_id>%s</change_id>\n", output.EscapeXML(changeID))
						b.WriteString("  <deleted>true</deleted>\n")
					})
				default:
					env.printf("✓ Removed assignee from change %s\n", changeID)
				}
				return nil
			}
			var acct *gerrit.AccountInfo
			if setChanged {
				acct, err = client.SetAssignee(cmd.Context(), changeID, setAssignee)
			} else {
				acct, err = client.GetAssignee(cmd.Context(), changeID)
			}
			if err != nil {
				return err
			}
			switch {
			case jsonOut:
				env.println(output.JSON(map[string]any{
					"status":    "success",
					"change_id": changeID,
					"assignee":  acct,
				}))
			case xmlOut:
				writeXMLResult(env, "assignee_result", func(b *strings.Builder) {
					fmt.Fprintf(b, "  <change_id>%s</change_id>\n", output.EscapeXML(changeID))
					if acct == nil {
						b.WriteString("  <assignee />\n")
						return
					}
					b.WriteString("  <assignee>\n")
					if acct.AccountID != 0 {
						fmt.Fprintf(b, "    <account_id>%d</account_id>\n", acct.AccountID)
					}
					if acct.Name != "" {
						fmt.Fprintf(b, "    <name>%s</name>\n", output.CDATA(acct.Name))
					}
					if acct.Email != "" {
						fmt.Fprintf(b, "    <email>%s</email>\n", output.EscapeXML(acct.Email))
					}
					if acct.Username != "" {
						fmt.Fprintf(b, "    <username>%s</username>\n", output.EscapeXML(acct.Username))
					}
					b.WriteString("  </assignee>\n")
				})
			default:
				if acct == nil {
					env.printf("No assignee on change %s\n", changeID)
				} else if setChanged {
					env.printf("✓ Assigned change %s to %s\n", changeID, acct.Label())
				} else {
					env.println(acct.Label())
				}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&setAssignee, "set", "", "Set assignee (username, email, or account ID)")
	cmd.Flags().BoolVar(&del, "delete", false, "Remove the current assignee")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "assignee_result")
	return cmd
}

func newCheckCmd(env *Env) *cobra.Command {
	var (
		fix                  bool
		deleteMissingCommits bool
		expectMergedAs       string
		jsonOut              bool
		xmlOut               bool
	)
	cmd := &cobra.Command{
		Use:   "check [change-id]",
		Short: "Check or fix change consistency on the server",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			if !fix && (deleteMissingCommits || strings.TrimSpace(expectMergedAs) != "") {
				return apperr.New(apperr.KindUsage, "--delete-missing-commit and --expect-merged-as require --fix")
			}
			changeID, err := actionChangeID(env, cmd, args)
			if err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			var res *gerrit.ChangeCheckResult
			if fix {
				res, err = client.FixChange(cmd.Context(), changeID, gerrit.FixInput{
					DeletePatchSetIfCommitMissing: deleteMissingCommits,
					ExpectMergedAs:                expectMergedAs,
				})
			} else {
				res, err = client.CheckChange(cmd.Context(), changeID)
			}
			if err != nil {
				return err
			}
			problems := res.Problems
			if problems == nil {
				problems = []gerrit.ProblemInfo{}
			}
			switch {
			case jsonOut:
				env.println(output.JSON(map[string]any{
					"status":        "success",
					"change_id":     changeID,
					"change_number": res.Number,
					"fixed":         fix,
					"problem_count": len(problems),
					"problems":      problems,
				}))
			case xmlOut:
				writeXMLResult(env, "check_result", func(b *strings.Builder) {
					fmt.Fprintf(b, "  <change_id>%s</change_id>\n", output.EscapeXML(changeID))
					fmt.Fprintf(b, "  <change_number>%d</change_number>\n", res.Number)
					fmt.Fprintf(b, "  <fixed>%t</fixed>\n", fix)
					fmt.Fprintf(b, "  <problem_count>%d</problem_count>\n", len(problems))
					b.WriteString("  <problems>\n")
					for _, p := range problems {
						b.WriteString("    <problem>\n")
						if p.Status != "" {
							fmt.Fprintf(b, "      <status>%s</status>\n", output.EscapeXML(p.Status))
						}
						if p.Outcome != "" {
							fmt.Fprintf(b, "      <outcome>%s</outcome>\n", output.EscapeXML(p.Outcome))
						}
						fmt.Fprintf(b, "      <message>%s</message>\n", output.CDATA(p.Message))
						b.WriteString("    </problem>\n")
					}
					b.WriteString("  </problems>\n")
				})
			default:
				if len(problems) == 0 {
					env.printf("✓ No problems found on change %s\n", changeID)
					return nil
				}
				env.printf("Found %d problem(s) on change %s:\n", len(problems), changeID)
				for _, p := range problems {
					env.printf("  [%s] %s\n", p.Status, p.Message)
				}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&fix, "fix", false, "Attempt to fix detected consistency problems")
	cmd.Flags().BoolVar(&deleteMissingCommits, "delete-missing-commit", false, "Delete patchsets whose commits are missing when --fix is set")
	cmd.Flags().StringVar(&expectMergedAs, "expect-merged-as", "", "Expected merged commit SHA when --fix is set")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "check_result")
	return cmd
}

func newIndexCmd(env *Env) *cobra.Command {
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "index [change-id]",
		Short: "Re-index a change in Gerrit's secondary index",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			changeID, err := actionChangeID(env, cmd, args)
			if err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			if err := client.IndexChange(cmd.Context(), changeID); err != nil {
				return err
			}
			switch {
			case jsonOut:
				env.println(output.JSON(map[string]any{"status": "success", "change_id": changeID, "indexed": true}))
			case xmlOut:
				writeXMLResult(env, "index_result", func(b *strings.Builder) {
					fmt.Fprintf(b, "  <change_id>%s</change_id>\n", output.EscapeXML(changeID))
					b.WriteString("  <indexed>true</indexed>\n")
				})
			default:
				env.printf("✓ Re-indexed change %s\n", changeID)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "index_result")
	return cmd
}

func newPureRevertCmd(env *Env) *cobra.Command {
	var (
		original string
		jsonOut  bool
		xmlOut   bool
	)
	cmd := &cobra.Command{
		Use:   "pure-revert [change-id]",
		Short: "Check whether a change is a pure revert",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			changeID, err := actionChangeID(env, cmd, args)
			if err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			info, err := client.GetPureRevert(cmd.Context(), changeID, original)
			if err != nil {
				return err
			}
			switch {
			case jsonOut:
				res := map[string]any{"status": "success", "change_id": changeID, "is_pure_revert": info.IsPureRevert}
				if original != "" {
					res["claimed_original"] = original
				}
				env.println(output.JSON(res))
			case xmlOut:
				writeXMLResult(env, "pure_revert_result", func(b *strings.Builder) {
					fmt.Fprintf(b, "  <change_id>%s</change_id>\n", output.EscapeXML(changeID))
					fmt.Fprintf(b, "  <is_pure_revert>%t</is_pure_revert>\n", info.IsPureRevert)
					if original != "" {
						fmt.Fprintf(b, "  <claimed_original>%s</claimed_original>\n", output.EscapeXML(original))
					}
				})
			default:
				if info.IsPureRevert {
					env.printf("Change %s is a pure revert\n", changeID)
				} else {
					env.printf("Change %s is NOT a pure revert\n", changeID)
				}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&original, "original", "", "Claimed original commit SHA-1")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "pure_revert_result")
	return cmd
}

func newRevertSubmissionCmd(env *Env) *cobra.Command {
	var (
		message   string
		notifyRaw string
		jsonOut   bool
		xmlOut    bool
	)
	cmd := &cobra.Command{
		Use:   "revert-submission [change-id]",
		Short: "Revert all changes from a submission",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			notify, err := parseNotifyLevel(notifyRaw)
			if err != nil {
				return err
			}
			changeID, err := actionChangeID(env, cmd, args)
			if err != nil {
				return err
			}
			client, cfg, err := env.client()
			if err != nil {
				return err
			}
			info, err := client.RevertSubmission(cmd.Context(), changeID, message, notify)
			if err != nil {
				return err
			}
			host := cfg.NormalizedHost()
			type revRow struct {
				ChangeNumber int    `json:"change_number"`
				ChangeID     string `json:"change_id"`
				Project      string `json:"project,omitempty"`
				Branch       string `json:"branch,omitempty"`
				Subject      string `json:"subject"`
				URL          string `json:"url"`
			}
			rows := make([]revRow, 0, len(info.RevertChanges))
			for i := range info.RevertChanges {
				ch := &info.RevertChanges[i]
				rows = append(rows, revRow{
					ChangeNumber: ch.Number,
					ChangeID:     ch.ChangeID,
					Project:      ch.Project,
					Branch:       ch.Branch,
					Subject:      ch.Subject,
					URL:          actionURL(host, ch),
				})
			}
			switch {
			case jsonOut:
				env.println(output.JSON(map[string]any{
					"status":         "success",
					"change_id":      changeID,
					"count":          len(rows),
					"revert_changes": rows,
				}))
			case xmlOut:
				writeXMLResult(env, "revert_submission_result", func(b *strings.Builder) {
					fmt.Fprintf(b, "  <change_id>%s</change_id>\n", output.EscapeXML(changeID))
					fmt.Fprintf(b, "  <count>%d</count>\n", len(rows))
					b.WriteString("  <revert_changes>\n")
					for _, r := range rows {
						b.WriteString("    <change>\n")
						fmt.Fprintf(b, "      <change_number>%d</change_number>\n", r.ChangeNumber)
						fmt.Fprintf(b, "      <change_id>%s</change_id>\n", output.EscapeXML(r.ChangeID))
						fmt.Fprintf(b, "      <branch>%s</branch>\n", output.CDATA(r.Branch))
						fmt.Fprintf(b, "      <subject>%s</subject>\n", output.CDATA(r.Subject))
						fmt.Fprintf(b, "      <url>%s</url>\n", output.EscapeXML(r.URL))
						b.WriteString("    </change>\n")
					}
					b.WriteString("  </revert_changes>\n")
				})
			default:
				env.printf("✓ Reverted submission for %s (%d change(s)):\n", changeID, len(rows))
				for _, r := range rows {
					env.printf("  %d: %s (%s)\n", r.ChangeNumber, r.Subject, r.URL)
				}
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&message, "message", "m", "", "Revert commit message")
	cmd.Flags().StringVar(&notifyRaw, "notify", "", "Notification level: none, owner, owner_reviewers, all")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "revert_submission_result")
	return cmd
}

func newRebaseChainCmd(env *Env) *cobra.Command {
	var (
		base           string
		allowConflicts bool
		jsonOut        bool
		xmlOut         bool
	)
	cmd := &cobra.Command{
		Use:   "rebase-chain [change-id]",
		Short: "Rebase a chain of dependent changes",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			changeID, err := actionChangeID(env, cmd, args)
			if err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			info, err := client.RebaseChain(cmd.Context(), changeID, gerrit.RebaseOptions{
				Base:           base,
				AllowConflicts: allowConflicts,
			})
			if err != nil {
				return err
			}
			type rebasedRow struct {
				ChangeNumber int    `json:"change_number"`
				ChangeID     string `json:"change_id"`
				Subject      string `json:"subject"`
			}
			rows := make([]rebasedRow, 0, len(info.RebasedChanges))
			for _, c := range info.RebasedChanges {
				rows = append(rows, rebasedRow{ChangeNumber: c.Number, ChangeID: c.ChangeID, Subject: c.Subject})
			}
			switch {
			case jsonOut:
				env.println(output.JSON(map[string]any{
					"status":             "success",
					"change_id":          changeID,
					"contains_conflicts": info.ContainsConflicts,
					"count":              len(rows),
					"rebased_changes":    rows,
				}))
			case xmlOut:
				writeXMLResult(env, "rebase_chain_result", func(b *strings.Builder) {
					fmt.Fprintf(b, "  <change_id>%s</change_id>\n", output.EscapeXML(changeID))
					fmt.Fprintf(b, "  <contains_conflicts>%t</contains_conflicts>\n", info.ContainsConflicts)
					fmt.Fprintf(b, "  <count>%d</count>\n", len(rows))
					b.WriteString("  <rebased_changes>\n")
					for _, r := range rows {
						b.WriteString("    <change>\n")
						fmt.Fprintf(b, "      <change_number>%d</change_number>\n", r.ChangeNumber)
						fmt.Fprintf(b, "      <change_id>%s</change_id>\n", output.EscapeXML(r.ChangeID))
						fmt.Fprintf(b, "      <subject>%s</subject>\n", output.CDATA(r.Subject))
						b.WriteString("    </change>\n")
					}
					b.WriteString("  </rebased_changes>\n")
				})
			default:
				env.printf("✓ Rebased chain for %s (%d change(s), conflicts=%t)\n", changeID, len(rows), info.ContainsConflicts)
				for _, r := range rows {
					env.printf("  %d: %s\n", r.ChangeNumber, r.Subject)
				}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&base, "base", "", "Base commit or change to rebase onto")
	cmd.Flags().BoolVar(&allowConflicts, "allow-conflicts", false, "Allow rebase with conflicts")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "rebase_chain_result")
	return cmd
}

func newMergeListCmd(env *Env) *cobra.Command {
	var (
		patchset int
		parent   int
		links    bool
		jsonOut  bool
		xmlOut   bool
	)
	cmd := &cobra.Command{
		Use:   "merge-list [change-id]",
		Short: "List commits that would be merged by a merge commit",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			if err := resolvePositiveFlag(cmd, "patchset", patchset); err != nil {
				return err
			}
			if err := resolvePositiveFlag(cmd, "parent", parent); err != nil {
				return err
			}
			changeID, err := actionChangeID(env, cmd, args)
			if err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			rev := revisionFor(patchset)
			commits, err := client.GetMergeList(cmd.Context(), changeID, rev, parent, links)
			if err != nil {
				return err
			}
			switch {
			case jsonOut:
				env.println(output.JSON(map[string]any{
					"status":    "success",
					"change_id": changeID,
					"revision":  rev,
					"count":     len(commits),
					"commits":   commits,
				}))
			case xmlOut:
				writeXMLResult(env, "merge_list_result", func(b *strings.Builder) {
					fmt.Fprintf(b, "  <change_id>%s</change_id>\n", output.EscapeXML(changeID))
					fmt.Fprintf(b, "  <revision>%s</revision>\n", output.EscapeXML(rev))
					fmt.Fprintf(b, "  <count>%d</count>\n", len(commits))
					b.WriteString("  <commits>\n")
					for _, c := range commits {
						b.WriteString("    <commit>\n")
						fmt.Fprintf(b, "      <sha>%s</sha>\n", output.EscapeXML(c.Commit))
						fmt.Fprintf(b, "      <subject>%s</subject>\n", output.CDATA(c.Subject))
						if c.Author != nil {
							fmt.Fprintf(b, "      <author>%s</author>\n", output.CDATA(c.Author.Name))
						}
						b.WriteString("    </commit>\n")
					}
					b.WriteString("  </commits>\n")
				})
			default:
				if len(commits) == 0 {
					env.printf("No commits in merge list for %s (%s)\n", changeID, rev)
					return nil
				}
				for _, c := range commits {
					sha := c.Commit
					if len(sha) > 7 {
						sha = sha[:7]
					}
					env.printf("%s %s\n", sha, c.Subject)
				}
			}
			return nil
		},
	}
	cmd.Flags().IntVar(&patchset, "patchset", 0, "Patchset number (default: current)")
	cmd.Flags().IntVar(&parent, "parent", 0, "1-based parent commit number")
	cmd.Flags().BoolVar(&links, "links", false, "Include web links for each commit")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "merge_list_result")
	return cmd
}

func newArchiveCmd(env *Env) *cobra.Command {
	var (
		patchset   int
		format     string
		outputPath string
		jsonOut    bool
		xmlOut     bool
	)
	cmd := &cobra.Command{
		Use:   "archive [change-id]",
		Short: "Download a tar/zip archive of a change revision",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			if err := resolvePositiveFlag(cmd, "patchset", patchset); err != nil {
				return err
			}
			if (jsonOut || xmlOut) && strings.TrimSpace(outputPath) == "" {
				return apperr.New(apperr.KindUsage, "--json and --xml require -o/--output when downloading an archive")
			}
			changeID, err := actionChangeID(env, cmd, args)
			if err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			rev := revisionFor(patchset)
			data, err := client.GetRevisionArchive(cmd.Context(), changeID, rev, format)
			if err != nil {
				return err
			}
			if strings.TrimSpace(outputPath) != "" {
				resolvedOut := outputPath
				if !filepath.IsAbs(resolvedOut) && env.WorkDir != "" {
					resolvedOut = filepath.Join(env.WorkDir, resolvedOut)
				}
				if err := os.WriteFile(resolvedOut, data, 0o644); err != nil { //nolint:gosec // user-requested archive output path
					return apperr.ExitWith(apperr.ExitIO, fmt.Sprintf("Failed to write archive to %s: %v", resolvedOut, err), false)
				}
				switch {
				case jsonOut:
					env.println(output.JSON(map[string]any{
						"status":    "success",
						"change_id": changeID,
						"revision":  rev,
						"format":    format,
						"output":    outputPath,
						"bytes":     len(data),
					}))
				case xmlOut:
					writeXMLResult(env, "archive_result", func(b *strings.Builder) {
						fmt.Fprintf(b, "  <change_id>%s</change_id>\n", output.EscapeXML(changeID))
						fmt.Fprintf(b, "  <revision>%s</revision>\n", output.EscapeXML(rev))
						if format != "" {
							fmt.Fprintf(b, "  <format>%s</format>\n", output.EscapeXML(format))
						}
						fmt.Fprintf(b, "  <output>%s</output>\n", output.CDATA(outputPath))
						fmt.Fprintf(b, "  <bytes>%d</bytes>\n", len(data))
					})
				default:
					env.printf("✓ Wrote %d bytes to %s\n", len(data), outputPath)
				}
				return nil
			}
			_, _ = env.Stdout.Write(data)
			return nil
		},
	}
	cmd.Flags().IntVar(&patchset, "patchset", 0, "Patchset number (default: current)")
	cmd.Flags().StringVar(&format, "format", "tgz", "Archive format (tgz, tar, tbz2, txz, zip)")
	cmd.Flags().StringVarP(&outputPath, "output", "o", "", "Write archive to file instead of stdout")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output when writing with -o/--output")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output when writing with -o/--output")
	setXMLTag(cmd, "archive_result")
	return cmd
}
