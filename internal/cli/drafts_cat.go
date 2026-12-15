package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/aaronshaf/ger/internal/apperr"
	"github.com/aaronshaf/ger/internal/gerrit"
	"github.com/aaronshaf/ger/internal/output"
)

const draftsPublishAll = "PUBLISH_ALL_REVISIONS"

func revisionFor(patchset int) string {
	if patchset > 0 {
		return fmt.Sprint(patchset)
	}
	return "current"
}

func optionalArg(args []string) string {
	if len(args) > 0 {
		return args[0]
	}
	return ""
}

func newDraftsCmd(env *Env) *cobra.Command {
	var jsonOut, xmlOut bool

	cmd := &cobra.Command{
		Use:   "drafts [change-id]",
		Short: "List, add, delete, and publish your draft comments",
		Long: `List your unpublished draft comments across all patchsets.

Subcommands:
  add      Create a draft comment, or a draft reply with --reply-to
  delete   Delete a draft by ID
  publish  Publish all your drafts on the change in one review

Auto-detects Change-Id from HEAD commit when change-id is omitted.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			changeID, err := env.resolveChangeID(cmd.Context(), optionalArg(args))
			if err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			byPath, err := client.GetDrafts(cmd.Context(), changeID)
			if err != nil {
				return err
			}
			withCtx := fetchCommentsWithContext(cmd.Context(), client, changeID, gerrit.FlattenComments(byPath))

			switch {
			case jsonOut:
				items := make([]map[string]any, 0, len(withCtx))
				for _, item := range withCtx {
					items = append(items, commentJSONEntry(item))
				}
				env.println(output.JSON(map[string]any{
					"status":      "success",
					"change_id":   changeID,
					"draft_count": len(items),
					"drafts":      items,
				}))
			case xmlOut:
				env.println(renderDraftsXML(changeID, withCtx))
			case len(withCtx) == 0:
				env.println("No draft comments found on this change")
			default:
				env.println(output.FormatCommentsPretty(env.outStyle(), withCtx))
			}
			return nil
		},
	}

	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "drafts_result")
	cmd.AddCommand(newDraftsAddCmd(env), newDraftsDeleteCmd(env), newDraftsPublishCmd(env))
	return cmd
}

func renderDraftsXML(changeID string, items []output.CommentWithContext) string {
	var b strings.Builder
	b.WriteString(output.XMLHeader + "\n")
	b.WriteString("<drafts_result>\n")
	b.WriteString("  <status>success</status>\n")
	fmt.Fprintf(&b, "  <change_id>%s</change_id>\n", output.EscapeXML(changeID))
	fmt.Fprintf(&b, "  <draft_count>%d</draft_count>\n", len(items))
	b.WriteString("  <drafts>\n")
	for _, item := range items {
		writeDraftXMLWithContext(&b, item.Comment, item.Context, "    ")
	}
	b.WriteString("  </drafts>\n")
	b.WriteString("</drafts_result>")
	return b.String()
}

func writeDraftXML(b *strings.Builder, c gerrit.CommentInfo, indent string) {
	writeDraftXMLWithContext(b, c, nil, indent)
}

func writeDraftXMLWithContext(b *strings.Builder, c gerrit.CommentInfo, ctx *gerrit.DiffContext, indent string) {
	fmt.Fprintf(b, "%s<draft>\n", indent)
	fmt.Fprintf(b, "%s  <id>%s</id>\n", indent, output.EscapeXML(c.ID))
	fmt.Fprintf(b, "%s  <path>%s</path>\n", indent, output.CDATA(c.Path))
	if c.PatchSet > 0 {
		fmt.Fprintf(b, "%s  <patch_set>%d</patch_set>\n", indent, c.PatchSet)
	}
	if c.Side != "" {
		fmt.Fprintf(b, "%s  <side>%s</side>\n", indent, output.EscapeXML(c.Side))
	}
	if c.Line > 0 {
		fmt.Fprintf(b, "%s  <line>%d</line>\n", indent, c.Line)
	}
	if c.Range != nil {
		fmt.Fprintf(b, "%s  <range>\n", indent)
		fmt.Fprintf(b, "%s    <start_line>%d</start_line>\n", indent, c.Range.StartLine)
		fmt.Fprintf(b, "%s    <end_line>%d</end_line>\n", indent, c.Range.EndLine)
		if c.Range.StartCharacter != nil {
			fmt.Fprintf(b, "%s    <start_character>%d</start_character>\n", indent, *c.Range.StartCharacter)
		}
		if c.Range.EndCharacter != nil {
			fmt.Fprintf(b, "%s    <end_character>%d</end_character>\n", indent, *c.Range.EndCharacter)
		}
		fmt.Fprintf(b, "%s  </range>\n", indent)
	}
	if c.Author != nil {
		fmt.Fprintf(b, "%s  <author>\n", indent)
		if c.Author.Name != "" {
			fmt.Fprintf(b, "%s    <name>%s</name>\n", indent, output.CDATA(c.Author.Name))
		}
		if c.Author.Email != "" {
			fmt.Fprintf(b, "%s    <email>%s</email>\n", indent, output.EscapeXML(c.Author.Email))
		}
		if c.Author.AccountID != 0 {
			fmt.Fprintf(b, "%s    <account_id>%d</account_id>\n", indent, c.Author.AccountID)
		}
		fmt.Fprintf(b, "%s  </author>\n", indent)
	}
	if c.Updated != "" {
		fmt.Fprintf(b, "%s  <updated>%s</updated>\n", indent, output.EscapeXML(c.Updated))
	}
	if c.InReplyTo != "" {
		fmt.Fprintf(b, "%s  <in_reply_to>%s</in_reply_to>\n", indent, output.EscapeXML(c.InReplyTo))
	}
	if c.Tag != "" {
		fmt.Fprintf(b, "%s  <tag>%s</tag>\n", indent, output.EscapeXML(c.Tag))
	}
	if c.Unresolved != nil {
		fmt.Fprintf(b, "%s  <unresolved>%t</unresolved>\n", indent, *c.Unresolved)
	}
	fmt.Fprintf(b, "%s  <message>%s</message>\n", indent, output.CDATA(c.Message))
	if ctx.HasContent() {
		fmt.Fprintf(b, "%s  <diff_context>\n", indent)
		if len(ctx.Before) > 0 {
			fmt.Fprintf(b, "%s    <before>\n", indent)
			for _, l := range ctx.Before {
				fmt.Fprintf(b, "%s      <line>%s</line>\n", indent, output.CDATA(l))
			}
			fmt.Fprintf(b, "%s    </before>\n", indent)
		}
		if ctx.Line != "" {
			fmt.Fprintf(b, "%s    <target_line>%s</target_line>\n", indent, output.CDATA(ctx.Line))
		}
		if len(ctx.After) > 0 {
			fmt.Fprintf(b, "%s    <after>\n", indent)
			for _, l := range ctx.After {
				fmt.Fprintf(b, "%s      <line>%s</line>\n", indent, output.CDATA(l))
			}
			fmt.Fprintf(b, "%s    </after>\n", indent)
		}
		fmt.Fprintf(b, "%s  </diff_context>\n", indent)
	}
	fmt.Fprintf(b, "%s</draft>\n", indent)
}

func newDraftsAddCmd(env *Env) *cobra.Command {
	var (
		file       string
		line       int
		side       string
		patchset   int
		replyTo    string
		unresolved bool
		message    string
		jsonOut    bool
		xmlOut     bool
	)

	cmd := &cobra.Command{
		Use:   "add [change-id]",
		Short: "Create a draft comment that stays unpublished until you publish it",
		Long: `Create a draft comment on a change. Drafts are visible only to you until
you publish them with "ger drafts publish".

With --reply-to, the draft inherits the parent comment's file, line, range,
and side, and targets the parent's patchset unless --patchset is given.

Examples:
  ger drafts add 12345 --file src/main.go --line 42 -m "Consider renaming"
  ger drafts add --reply-to 37935b71_9e79a76c -m "Done"

Reads the message from stdin when -m is omitted.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			if cmd.Flags().Changed("line") && line <= 0 {
				return apperr.New(apperr.KindUsage, "--line must be a positive integer")
			}
			if cmd.Flags().Changed("patchset") && patchset <= 0 {
				return apperr.New(apperr.KindUsage, "--patchset must be a positive integer")
			}
			if side != "" && side != "PARENT" && side != "REVISION" {
				return apperr.New(apperr.KindUsage, "invalid --side %q (must be PARENT or REVISION)", side)
			}
			replyChanged := cmd.Flags().Changed("reply-to")
			if replyChanged && strings.TrimSpace(replyTo) == "" {
				return apperr.New(apperr.KindUsage, "--reply-to comment ID cannot be empty")
			}
			if !replyChanged && file == "" {
				return apperr.New(apperr.KindUsage, "--file is required unless --reply-to is set")
			}

			msg := message
			if msg == "" {
				piped, ok, err := env.readPipedStdin(cmd.Context())
				if err != nil {
					return err
				}
				if ok {
					msg = strings.TrimSpace(piped)
				}
			}
			if strings.TrimSpace(msg) == "" {
				return apperr.New(apperr.KindUsage, `Message is required. Use -m "your message" or pipe content to stdin`)
			}

			changeID, err := env.resolveChangeID(cmd.Context(), optionalArg(args))
			if err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}

			rev := revisionFor(patchset)
			var input gerrit.DraftInput
			if replyChanged {
				allComments, err := client.GetAllComments(cmd.Context(), changeID)
				if err != nil {
					return apperr.WrapPreserve(apperr.KindNetwork, err, "Failed to fetch comments for reply lookup: %v", err)
				}
				var unresolvedOverride *bool
				if cmd.Flags().Changed("unresolved") {
					unresolvedOverride = gerrit.BoolPtr(unresolved)
				}
				resolved, err := gerrit.ResolveReply(gerrit.IndexCommentsByID(allComments), replyTo, msg, file, line, nil, side, unresolvedOverride)
				if err != nil {
					return err
				}
				if patchset <= 0 {
					rev = resolved.Revision
				}
				input = gerrit.DraftInput{
					Path:       resolved.Path,
					Side:       resolved.Input.Side,
					Line:       resolved.Input.Line,
					Range:      resolved.Input.Range,
					InReplyTo:  resolved.Input.InReplyTo,
					Message:    resolved.Input.Message,
					Unresolved: resolved.Input.Unresolved,
				}
			} else {
				input = gerrit.DraftInput{Path: file, Side: side, Line: line, Message: msg}
				if cmd.Flags().Changed("unresolved") {
					input.Unresolved = gerrit.BoolPtr(unresolved)
				}
			}

			created, err := client.CreateDraft(cmd.Context(), changeID, rev, input)
			if err != nil {
				return apperr.WrapPreserve(apperr.KindNetwork, err, "Failed to create draft on %s: %v", input.Path, err)
			}
			renderDraftCreated(env, changeID, *created, jsonOut, xmlOut)
			return nil
		},
	}

	cmd.Flags().StringVar(&file, "file", "", "File path for the draft (required unless --reply-to is set)")
	cmd.Flags().IntVar(&line, "line", 0, "Line number in the file")
	cmd.Flags().StringVar(&side, "side", "", "Diff side: PARENT or REVISION")
	cmd.Flags().IntVar(&patchset, "patchset", 0, "Patchset to attach the draft to (default: current, or the parent's patchset with --reply-to)")
	cmd.Flags().StringVar(&replyTo, "reply-to", "", "Draft a reply to a comment ID across any patchset")
	cmd.Flags().BoolVar(&unresolved, "unresolved", false, "Mark the draft as unresolved")
	cmd.Flags().StringVarP(&message, "message", "m", "", "Draft message")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "draft_result")
	return cmd
}

func renderDraftCreated(env *Env, changeID string, c gerrit.CommentInfo, jsonOut, xmlOut bool) {
	switch {
	case jsonOut:
		env.println(output.JSON(map[string]any{
			"status":    "success",
			"change_id": changeID,
			"draft":     commentJSONEntry(output.CommentWithContext{Comment: c}),
		}))
	case xmlOut:
		var b strings.Builder
		b.WriteString(output.XMLHeader + "\n")
		b.WriteString("<draft_result>\n")
		b.WriteString("  <status>success</status>\n")
		fmt.Fprintf(&b, "  <change_id>%s</change_id>\n", output.EscapeXML(changeID))
		writeDraftXML(&b, c, "  ")
		b.WriteString("</draft_result>")
		env.println(b.String())
	default:
		env.printf("✓ Draft created on change %s\n", changeID)
		env.printf("  ID: %s\n", c.ID)
		env.printf("  Path: %s\n", c.Path)
		if c.PatchSet > 0 {
			env.printf("  Patchset: %d\n", c.PatchSet)
		}
		if c.Line > 0 {
			env.printf("  Line: %d\n", c.Line)
		}
		env.printf("  Message: %s\n", c.Message)
	}
}

func newDraftsDeleteCmd(env *Env) *cobra.Command {
	var (
		changeFlag string
		patchset   int
		jsonOut    bool
		xmlOut     bool
	)

	cmd := &cobra.Command{
		Use:   "delete <draft-id>",
		Short: "Delete one of your draft comments",
		Long: `Delete a draft comment by ID.

Without --patchset, the draft's patchset is looked up from your drafts on the
change. Use "ger drafts" to see draft IDs.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			draftID := strings.TrimSpace(args[0])
			if draftID == "" {
				return apperr.New(apperr.KindUsage, "draft ID cannot be empty")
			}
			if cmd.Flags().Changed("patchset") && patchset <= 0 {
				return apperr.New(apperr.KindUsage, "--patchset must be a positive integer")
			}

			changeID, err := env.resolveChangeID(cmd.Context(), changeFlag)
			if err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}

			rev := revisionFor(patchset)
			if !cmd.Flags().Changed("patchset") {
				byPath, err := client.GetDrafts(cmd.Context(), changeID)
				if err != nil {
					return err
				}
				found, ok := gerrit.IndexCommentsByID(byPath)[draftID]
				if !ok {
					return apperr.New(apperr.KindNotFound, "draft %q not found on change %s", draftID, changeID)
				}
				rev = revisionFor(found.PatchSet)
			}

			if err := client.DeleteDraft(cmd.Context(), changeID, rev, draftID); err != nil {
				return apperr.WrapPreserve(apperr.KindNetwork, err, "Failed to delete draft %s: %v", draftID, err)
			}

			switch {
			case jsonOut:
				env.println(output.JSON(map[string]any{
					"status":    "success",
					"change_id": changeID,
					"draft_id":  draftID,
					"revision":  rev,
				}))
			case xmlOut:
				env.println(output.XMLHeader)
				env.println("<draft_delete_result>")
				env.println("  <status>success</status>")
				env.printf("  <change_id>%s</change_id>\n", output.EscapeXML(changeID))
				env.printf("  <draft_id>%s</draft_id>\n", output.EscapeXML(draftID))
				env.printf("  <revision>%s</revision>\n", output.EscapeXML(rev))
				env.println("</draft_delete_result>")
			default:
				env.printf("✓ Draft %s deleted from change %s\n", draftID, changeID)
			}
			return nil
		},
	}

	cmd.Flags().StringVarP(&changeFlag, "change", "c", "", "Change ID (default: Change-Id from HEAD)")
	cmd.Flags().IntVar(&patchset, "patchset", 0, "Patchset the draft is on (default: looked up from the draft)")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "draft_delete_result")
	return cmd
}

func newDraftsPublishCmd(env *Env) *cobra.Command {
	var (
		message   string
		notifyRaw string
		jsonOut   bool
		xmlOut    bool
	)

	cmd := &cobra.Command{
		Use:   "publish [change-id]",
		Short: "Publish all your draft comments on the change in one review",
		Long: `Publish every draft you have on the change, across all patchsets, in one review.

Use -m to add an overall message. When -m is omitted, the message is read from
stdin if stdin is piped.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			notify, err := parseNotifyLevel(notifyRaw)
			if err != nil {
				return err
			}

			msg := message
			if msg == "" {
				piped, ok, readErr := env.readPipedStdin(cmd.Context())
				if readErr != nil {
					return readErr
				}
				if ok {
					msg = piped
				}
			}
			msg = strings.TrimSpace(msg)

			changeID, err := env.resolveChangeID(cmd.Context(), optionalArg(args))
			if err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}

			review := gerrit.ReviewInput{Message: msg, Drafts: draftsPublishAll, Notify: notify}
			if err := client.PostReview(cmd.Context(), changeID, review); err != nil {
				return apperr.WrapPreserve(apperr.KindNetwork, err, "Failed to publish drafts on change %s: %v", changeID, err)
			}

			switch {
			case jsonOut:
				res := map[string]any{"status": "success", "change_id": changeID}
				if msg != "" {
					res["message"] = msg
				}
				if notify != "" {
					res["notify"] = notify
				}
				env.println(output.JSON(res))
			case xmlOut:
				env.println(output.XMLHeader)
				env.println("<drafts_publish_result>")
				env.println("  <status>success</status>")
				env.printf("  <change_id>%s</change_id>\n", output.EscapeXML(changeID))
				if msg != "" {
					env.printf("  <message>%s</message>\n", output.CDATA(msg))
				}
				if notify != "" {
					env.printf("  <notify>%s</notify>\n", output.EscapeXML(notify))
				}
				env.println("</drafts_publish_result>")
			default:
				env.printf("✓ Published all drafts on change %s\n", changeID)
				if msg != "" {
					env.printf("  Message: %s\n", msg)
				}
				if notify != "" {
					env.printf("  Notify: %s\n", notify)
				}
			}
			return nil
		},
	}

	cmd.Flags().StringVarP(&message, "message", "m", "", "Overall review message")
	cmd.Flags().StringVar(&notifyRaw, "notify", "", "Notification level: none, owner, owner_reviewers, all")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "drafts_publish_result")
	return cmd
}

func newCatCmd(env *Env) *cobra.Command {
	var (
		changeFlag string
		patchset   int
		parent     int
		jsonOut    bool
		xmlOut     bool
	)

	cmd := &cobra.Command{
		Use:   "cat [change-id] <file>",
		Short: "Print a file's raw content at a patchset, or at one of its parents",
		Long: `Print a file's content to stdout at the current patchset, or at --patchset <n>.
Use --parent <n> to read the file from the n-th parent commit instead.

Save a file locally with: ger cat src/main.go > local.go

Accepts "ger cat <file> -c <change-id>" or "ger cat <change-id> <file>".
Auto-detects Change-Id from HEAD commit when no change-id is given.`,
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			if cmd.Flags().Changed("patchset") && patchset <= 0 {
				return apperr.New(apperr.KindUsage, "--patchset must be a positive integer")
			}
			if cmd.Flags().Changed("parent") && parent <= 0 {
				return apperr.New(apperr.KindUsage, "--parent must be a positive integer")
			}

			changeArg := changeFlag
			filePath := args[len(args)-1]
			if len(args) == 2 {
				if changeFlag != "" {
					return apperr.New(apperr.KindUsage, "use either -c/--change or a change-id argument, not both")
				}
				changeArg = args[0]
			}
			if strings.TrimSpace(filePath) == "" {
				return apperr.New(apperr.KindUsage, "file path cannot be empty")
			}

			changeID, err := env.resolveChangeID(cmd.Context(), changeArg)
			if err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}

			rev := revisionFor(patchset)
			content, err := client.GetFileContent(cmd.Context(), changeID, rev, filePath, parent)
			if err != nil {
				return err
			}

			switch {
			case jsonOut:
				res := map[string]any{
					"status":    "success",
					"change_id": changeID,
					"file":      filePath,
					"revision":  rev,
					"content":   string(content),
				}
				if parent > 0 {
					res["parent"] = parent
				}
				env.println(output.JSON(res))
			case xmlOut:
				env.println(output.XMLHeader)
				env.println("<cat_result>")
				env.println("  <status>success</status>")
				env.printf("  <change_id>%s</change_id>\n", output.EscapeXML(changeID))
				env.printf("  <file>%s</file>\n", output.CDATA(filePath))
				env.printf("  <revision>%s</revision>\n", output.EscapeXML(rev))
				if parent > 0 {
					env.printf("  <parent>%d</parent>\n", parent)
				}
				env.printf("  <content>%s</content>\n", output.CDATA(string(content)))
				env.println("</cat_result>")
			default:
				_, _ = env.Stdout.Write(content)
			}
			return nil
		},
	}

	cmd.Flags().StringVarP(&changeFlag, "change", "c", "", "Change ID (default: Change-Id from HEAD)")
	cmd.Flags().IntVar(&patchset, "patchset", 0, "Patchset number (default: current)")
	cmd.Flags().IntVar(&parent, "parent", 0, "Read from parent N (1-based) instead of the patchset")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "cat_result")
	return cmd
}
