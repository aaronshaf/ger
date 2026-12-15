package cli

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/aaronshaf/ger/internal/apperr"
	"github.com/aaronshaf/ger/internal/gerrit"
	"github.com/aaronshaf/ger/internal/output"
)

func newCommentCmd(env *Env) *cobra.Command {
	var (
		message    string
		file       string
		line       int
		side       string
		replyTo    string
		unresolved bool
		batch      bool
		jsonOut    bool
		xmlOut     bool
	)

	cmd := &cobra.Command{
		Use:   "comment [change-id]",
		Short: "Post a comment, reply, or batch comments on a change",
		Long: `Post an overall comment, line comment, smart thread reply, or batch comments.

Examples:
  # Post a general comment on a change
  ger comment 12345 -m "Looks good to me!"

  # Post a comment using piped input
  echo "Review feedback" | ger comment 12345

  # Post a line-specific comment
  ger comment 12345 --file src/main.go --line 42 -m "Consider renaming"

  # Smart reply to any comment across all patchsets (no --file/--line needed; resolves by default)
  ger comment 12345 --reply-to 37935b71_9e79a76c -m "Done, fixed"

  # Reply while keeping the thread unresolved
  ger comment 12345 --reply-to 37935b71_9e79a76c --unresolved -m "What do you think?"

  # Batch comments and/or replies (JSON array on stdin)
  echo '[
    {"file": "src/main.go", "line": 10, "message": "Good refactor"},
    {"in_reply_to": "37935b71_9e79a76c", "message": "Done"}
  ]' | ger comment 12345 --batch`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}

			arg := ""
			if len(args) > 0 {
				arg = args[0]
			}
			changeID, err := env.resolveChangeID(cmd.Context(), arg)
			if err != nil {
				return err
			}

			replyChanged := cmd.Flags().Changed("reply-to")
			unresolvedChanged := cmd.Flags().Changed("unresolved")

			if replyChanged {
				if batch {
					return apperr.New(apperr.KindUsage, "--reply-to cannot be used with --batch")
				}
				if strings.TrimSpace(replyTo) == "" {
					return apperr.New(apperr.KindValidation, "--reply-to comment ID cannot be empty")
				}
			}
			if cmd.Flags().Changed("line") && line <= 0 {
				return apperr.New(apperr.KindValidation, "--line must be a positive integer")
			}
			if side != "" && side != "PARENT" && side != "REVISION" {
				return apperr.New(apperr.KindValidation, "invalid --side %q (must be PARENT or REVISION)", side)
			}

			client, _, err := env.client()
			if err != nil {
				return err
			}

			// Mode 1: Batch mode
			if batch {
				return runBatchComment(cmd, env, client, changeID, message, jsonOut, xmlOut)
			}

			// Resolve message (flag or piped stdin)
			msg := message
			if msg == "" {
				piped, ok, readErr := env.readPipedStdin(cmd.Context())
				if readErr != nil {
					return readErr
				}
				if ok {
					msg = strings.TrimSpace(piped)
				}
			}
			if msg == "" {
				if replyChanged {
					return apperr.New(apperr.KindUsage, `Message is required when replying. Use -m "your message" or pipe content to stdin`)
				}
				if file != "" || line > 0 {
					return apperr.New(apperr.KindUsage, `Message is required for line comments. Use -m "your message"`)
				}
				return apperr.New(apperr.KindUsage, `Message is required. Use -m "your message" or pipe content to stdin`)
			}

			// Mode 2: Smart --reply-to <comment-id>
			if replyChanged {
				allComments, err := client.GetAllComments(cmd.Context(), changeID)
				if err != nil {
					return apperr.WrapPreserve(apperr.KindNetwork, err, "Failed to fetch comments for reply lookup: %v", err)
				}
				idx := gerrit.IndexCommentsByID(allComments)
				var unresolvedOverride *bool
				if unresolvedChanged {
					unresolvedOverride = gerrit.BoolPtr(unresolved)
				}
				resolved, err := gerrit.ResolveReply(idx, replyTo, msg, file, line, nil, side, unresolvedOverride)
				if err != nil {
					return err
				}

				change, err := client.GetChange(cmd.Context(), changeID)
				if err != nil {
					return apperr.WrapPreserve(apperr.KindNetwork, err, "Failed to get change: %v", err)
				}

				review := gerrit.ReviewInput{
					Comments: map[string][]gerrit.CommentInput{
						resolved.Path: {resolved.Input},
					},
				}
				if err := client.PostReviewToRevision(cmd.Context(), changeID, resolved.Revision, review); err != nil {
					return apperr.WrapPreserve(
						apperr.KindNetwork,
						err,
						"Failed to post reply to %s (patchset %s): %v",
						resolved.Path,
						resolved.Revision,
						err,
					)
				}

				renderReplyOutput(env, change, changeID, resolved, jsonOut, xmlOut)
				return nil
			}

			// Mode 3: Line / file comment
			if file != "" || line > 0 {
				if file == "" {
					return apperr.New(apperr.KindUsage, "--file is required when --line is specified")
				}
				ci := gerrit.CommentInput{
					Line:    line,
					Message: msg,
					Side:    side,
				}
				if unresolvedChanged {
					ci.Unresolved = gerrit.BoolPtr(unresolved)
				}

				change, err := client.GetChange(cmd.Context(), changeID)
				if err != nil {
					return apperr.WrapPreserve(apperr.KindNetwork, err, "Failed to get change: %v", err)
				}
				review := gerrit.ReviewInput{
					Comments: map[string][]gerrit.CommentInput{
						file: {ci},
					},
				}
				if err := client.PostReview(cmd.Context(), changeID, review); err != nil {
					return apperr.WrapPreserve(
						apperr.KindNetwork,
						err,
						"Failed to post comment: %v\nTried to post to %s:%d: %q",
						err,
						file,
						line,
						msg,
					)
				}

				renderInlineCommentOutput(env, change, changeID, file, ci, jsonOut, xmlOut)
				return nil
			}

			// Mode 4: Overall change comment
			change, err := client.GetChange(cmd.Context(), changeID)
			if err != nil {
				return apperr.WrapPreserve(apperr.KindNetwork, err, "Failed to get change: %v", err)
			}
			review := gerrit.ReviewInput{Message: msg}
			if err := client.PostReview(cmd.Context(), changeID, review); err != nil {
				preview := msg
				if runes := []rune(preview); len(runes) > 50 {
					preview = string(runes[:50]) + "..."
				}
				return apperr.WrapPreserve(
					apperr.KindNetwork,
					err,
					"Failed to post comment: %v\nTried to post overall comment: %q",
					err,
					preview,
				)
			}

			renderOverallCommentOutput(env, change, changeID, msg, jsonOut, xmlOut)
			return nil
		},
	}

	cmd.Flags().StringVarP(&message, "message", "m", "", "Comment message")
	cmd.Flags().StringVar(&file, "file", "", "File path for line-specific comment (relative to repo root)")
	cmd.Flags().IntVar(&line, "line", 0, "Line number in the file")
	cmd.Flags().StringVar(&side, "side", "", "Diff side: PARENT or REVISION")
	cmd.Flags().StringVar(&replyTo, "reply-to", "", "Reply to a comment ID across any patchset (resolves thread by default)")
	cmd.Flags().BoolVar(&unresolved, "unresolved", false, "Mark comment as unresolved")
	cmd.Flags().BoolVar(&batch, "batch", false, "Read batch comments JSON from stdin")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "comment_result")
	return cmd
}

func parseBatchPayload(raw string) ([]gerrit.BatchEntry, string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, "", apperr.New(apperr.KindValidation, "Invalid batch input format: stdin is empty")
	}

	// Primary format: JSON array of BatchEntry.
	if strings.HasPrefix(trimmed, "[") {
		var entries []gerrit.BatchEntry
		if err := json.Unmarshal([]byte(trimmed), &entries); err != nil {
			return nil, "", formatBatchJSONError(trimmed, err)
		}
		return entries, "", nil
	}

	// Also support object form: {"message": "...", "comments": [...]}.
	if strings.HasPrefix(trimmed, "{") {
		var wrapper struct {
			Message  string              `json:"message"`
			Comments []gerrit.BatchEntry `json:"comments"`
		}
		if err := json.Unmarshal([]byte(trimmed), &wrapper); err != nil {
			return nil, "", formatBatchJSONError(trimmed, err)
		}
		return wrapper.Comments, wrapper.Message, nil
	}

	return nil, "", formatBatchJSONError(trimmed, fmt.Errorf("expected a JSON array or object"))
}

func formatBatchJSONError(raw string, err error) error {
	lines := strings.Split(raw, "\n")
	previewLines := lines
	truncated := ""
	if len(lines) > 10 {
		previewLines = lines[:10]
		truncated = fmt.Sprintf("\n... (%d more lines)", len(lines)-10)
	}
	return apperr.New(
		apperr.KindValidation,
		"Invalid batch input format.\nInvalid JSON input: %v\nInput (%d chars, %d lines):\n%s%s\n\nExpected format: [{\"file\": \"path/to/file\", \"line\": 123, \"message\": \"comment text\"}] or [{\"in_reply_to\": \"<comment-id>\", \"message\": \"Done\"}]",
		err,
		len(raw),
		len(lines),
		strings.Join(previewLines, "\n"),
		truncated,
	)
}

func runBatchComment(cmd *cobra.Command, env *Env, client *gerrit.Client, changeID, cliMessage string, jsonOut, xmlOut bool) error {
	raw, _, err := env.readPipedStdin(cmd.Context())
	if err != nil {
		return err
	}
	entries, topMsg, err := parseBatchPayload(raw)
	if err != nil {
		return err
	}
	if strings.TrimSpace(topMsg) == "" {
		topMsg = cliMessage
	}

	// Only fetch all comments if any entry uses in_reply_to.
	needsLookup := false
	for _, e := range entries {
		if strings.TrimSpace(e.InReplyTo) != "" {
			needsLookup = true
			break
		}
	}

	var parentIndex map[string]gerrit.CommentInfo
	if needsLookup {
		allComments, err := client.GetAllComments(cmd.Context(), changeID)
		if err != nil {
			return apperr.WrapPreserve(apperr.KindNetwork, err, "Failed to fetch comments for batch reply resolution: %v", err)
		}
		parentIndex = gerrit.IndexCommentsByID(allComments)
	}

	// Fetch change metadata first so current patchset replies coalesce with fresh
	// current-patchset comments into a single review POST.
	change, err := client.GetChange(cmd.Context(), changeID)
	if err != nil {
		return apperr.WrapPreserve(apperr.KindNetwork, err, "Failed to get change: %v", err)
	}

	// Pre-flight validate ALL entries & group by target patch_set BEFORE posting anything.
	batches, err := gerrit.ResolveBatchEntries(entries, parentIndex, topMsg, change.CurrentPatchSetNumber())
	if err != nil {
		return err
	}

	for _, b := range batches {
		if err := client.PostReviewToRevision(cmd.Context(), changeID, b.Revision, b.Review); err != nil {
			return apperr.WrapPreserve(
				apperr.KindNetwork,
				err,
				"Failed to post comment (revision %s): %v\nTried to post: %s",
				b.Revision,
				err,
				gerrit.DescribeBatchError(b.Review),
			)
		}
	}

	renderBatchOutput(env, change, changeID, batches, jsonOut, xmlOut)
	return nil
}

func writeXMLRange(env *Env, indent string, r *gerrit.CommentRange) {
	if r == nil {
		return
	}
	env.printf("%s<range>\n", indent)
	env.printf("%s  <start_line>%d</start_line>\n", indent, r.StartLine)
	env.printf("%s  <end_line>%d</end_line>\n", indent, r.EndLine)
	if r.StartCharacter != nil {
		env.printf("%s  <start_character>%d</start_character>\n", indent, *r.StartCharacter)
	}
	if r.EndCharacter != nil {
		env.printf("%s  <end_character>%d</end_character>\n", indent, *r.EndCharacter)
	}
	env.printf("%s</range>\n", indent)
}

func renderOverallCommentOutput(env *Env, ch *gerrit.ChangeInfo, changeID, msg string, jsonOut, xmlOut bool) {
	switch {
	case jsonOut:
		env.println(output.JSON(map[string]any{
			"status":         "success",
			"change_id":      changeID,
			"change_number":  ch.Number,
			"change_subject": ch.Subject,
			"change_status":  ch.Status,
			"message":        msg,
		}))
	case xmlOut:
		env.println(output.XMLHeader)
		env.println("<comment_result>")
		env.println("  <status>success</status>")
		env.printf("  <change_id>%s</change_id>\n", output.EscapeXML(changeID))
		env.printf("  <change_number>%d</change_number>\n", ch.Number)
		env.printf("  <change_subject>%s</change_subject>\n", output.CDATA(ch.Subject))
		env.printf("  <change_status>%s</change_status>\n", output.EscapeXML(ch.Status))
		env.printf("  <message>%s</message>\n", output.CDATA(msg))
		env.println("</comment_result>")
	default:
		env.println("✓ Comment posted successfully!")
		env.printf("Change: %s (%s)\n", ch.Subject, ch.Status)
	}
}

func renderInlineCommentOutput(env *Env, ch *gerrit.ChangeInfo, changeID, file string, ci gerrit.CommentInput, jsonOut, xmlOut bool) {
	switch {
	case jsonOut:
		cObj := map[string]any{
			"file":    file,
			"message": ci.Message,
		}
		if ci.Line > 0 {
			cObj["line"] = ci.Line
		}
		if ci.Side != "" {
			cObj["side"] = ci.Side
		}
		if ci.Unresolved != nil {
			cObj["unresolved"] = *ci.Unresolved
		}
		env.println(output.JSON(map[string]any{
			"status":         "success",
			"change_id":      changeID,
			"change_number":  ch.Number,
			"change_subject": ch.Subject,
			"change_status":  ch.Status,
			"comment":        cObj,
		}))
	case xmlOut:
		env.println(output.XMLHeader)
		env.println("<comment_result>")
		env.println("  <status>success</status>")
		env.printf("  <change_id>%s</change_id>\n", output.EscapeXML(changeID))
		env.printf("  <change_number>%d</change_number>\n", ch.Number)
		env.printf("  <change_subject>%s</change_subject>\n", output.CDATA(ch.Subject))
		env.printf("  <change_status>%s</change_status>\n", output.EscapeXML(ch.Status))
		env.println("  <comment>")
		env.printf("    <file>%s</file>\n", output.EscapeXML(file))
		if ci.Line > 0 {
			env.printf("    <line>%d</line>\n", ci.Line)
		}
		if ci.Side != "" {
			env.printf("    <side>%s</side>\n", output.EscapeXML(ci.Side))
		}
		env.printf("    <message>%s</message>\n", output.CDATA(ci.Message))
		if ci.Unresolved != nil && *ci.Unresolved {
			env.println("    <unresolved>true</unresolved>")
		}
		env.println("  </comment>")
		env.println("</comment_result>")
	default:
		env.println("✓ Comment posted successfully!")
		env.printf("Change: %s (%s)\n", ch.Subject, ch.Status)
		if ci.Line > 0 {
			env.printf("File: %s, Line: %d\n", file, ci.Line)
		} else {
			env.printf("File: %s\n", file)
		}
		env.printf("Message: %s\n", ci.Message)
		if ci.Unresolved != nil && *ci.Unresolved {
			env.println("Status: Unresolved")
		}
	}
}

func renderReplyOutput(env *Env, ch *gerrit.ChangeInfo, changeID string, r *gerrit.ResolvedReply, jsonOut, xmlOut bool) {
	isUnresolved := r.Input.Unresolved != nil && *r.Input.Unresolved
	switch {
	case jsonOut:
		cObj := map[string]any{
			"file":        r.Path,
			"in_reply_to": r.Input.InReplyTo,
			"message":     r.Input.Message,
			"unresolved":  isUnresolved,
		}
		if r.PatchSet > 0 {
			cObj["patch_set"] = r.PatchSet
		}
		if r.Input.Line > 0 {
			cObj["line"] = r.Input.Line
		}
		if r.Input.Range != nil {
			cObj["range"] = r.Input.Range
		}
		if r.Input.Side != "" {
			cObj["side"] = r.Input.Side
		}
		env.println(output.JSON(map[string]any{
			"status":         "success",
			"change_id":      changeID,
			"change_number":  ch.Number,
			"change_subject": ch.Subject,
			"change_status":  ch.Status,
			"comment":        cObj,
		}))
	case xmlOut:
		env.println(output.XMLHeader)
		env.println("<comment_result>")
		env.println("  <status>success</status>")
		env.printf("  <change_id>%s</change_id>\n", output.EscapeXML(changeID))
		env.printf("  <change_number>%d</change_number>\n", ch.Number)
		env.printf("  <change_subject>%s</change_subject>\n", output.CDATA(ch.Subject))
		env.printf("  <change_status>%s</change_status>\n", output.EscapeXML(ch.Status))
		env.println("  <comment>")
		env.printf("    <file>%s</file>\n", output.EscapeXML(r.Path))
		if r.PatchSet > 0 {
			env.printf("    <patch_set>%d</patch_set>\n", r.PatchSet)
		}
		if r.Input.Line > 0 {
			env.printf("    <line>%d</line>\n", r.Input.Line)
		}
		writeXMLRange(env, "    ", r.Input.Range)
		if r.Input.Side != "" {
			env.printf("    <side>%s</side>\n", output.EscapeXML(r.Input.Side))
		}
		env.printf("    <in_reply_to>%s</in_reply_to>\n", output.EscapeXML(r.Input.InReplyTo))
		env.printf("    <message>%s</message>\n", output.CDATA(r.Input.Message))
		env.printf("    <unresolved>%t</unresolved>\n", isUnresolved)
		env.println("  </comment>")
		env.println("</comment_result>")
	default:
		env.println("✓ Comment posted successfully!")
		env.printf("Change: %s (%s)\n", ch.Subject, ch.Status)
		loc := r.Path
		if r.Input.Line > 0 {
			loc = fmt.Sprintf("%s, Line: %d", r.Path, r.Input.Line)
		}
		if r.PatchSet > 0 {
			loc += fmt.Sprintf(" (PS%d)", r.PatchSet)
		}
		env.printf("File: %s\n", loc)
		state := "resolved"
		if isUnresolved {
			state = "unresolved"
		}
		env.printf("Reply to: %s (thread %s)\n", r.Input.InReplyTo, state)
		env.printf("Message: %s\n", r.Input.Message)
		if isUnresolved {
			env.println("Status: Unresolved")
		}
	}
}

func renderBatchOutput(env *Env, ch *gerrit.ChangeInfo, changeID string, batches []gerrit.RevisionBatch, jsonOut, xmlOut bool) {
	var all []gerrit.ResolvedBatchComment
	for _, b := range batches {
		all = append(all, b.Entries...)
	}

	switch {
	case jsonOut:
		items := make([]map[string]any, 0, len(all))
		for _, rc := range all {
			obj := map[string]any{
				"file":    rc.Path,
				"message": rc.Input.Message,
			}
			if rc.PatchSet > 0 {
				obj["patch_set"] = rc.PatchSet
			}
			if rc.Input.Line > 0 {
				obj["line"] = rc.Input.Line
			}
			if rc.Input.Range != nil {
				obj["range"] = rc.Input.Range
			}
			if rc.Input.Side != "" {
				obj["side"] = rc.Input.Side
			}
			if rc.Input.InReplyTo != "" {
				obj["in_reply_to"] = rc.Input.InReplyTo
			}
			if rc.Input.Unresolved != nil {
				obj["unresolved"] = *rc.Input.Unresolved
			}
			items = append(items, obj)
		}
		env.println(output.JSON(map[string]any{
			"status":         "success",
			"change_id":      changeID,
			"change_number":  ch.Number,
			"change_subject": ch.Subject,
			"change_status":  ch.Status,
			"comments":       items,
		}))
	case xmlOut:
		env.println(output.XMLHeader)
		env.println("<comment_result>")
		env.println("  <status>success</status>")
		env.printf("  <change_id>%s</change_id>\n", output.EscapeXML(changeID))
		env.printf("  <change_number>%d</change_number>\n", ch.Number)
		env.printf("  <change_subject>%s</change_subject>\n", output.CDATA(ch.Subject))
		env.printf("  <change_status>%s</change_status>\n", output.EscapeXML(ch.Status))
		env.println("  <comments>")
		for _, rc := range all {
			env.println("    <comment>")
			env.printf("      <file>%s</file>\n", output.EscapeXML(rc.Path))
			if rc.PatchSet > 0 {
				env.printf("      <patch_set>%d</patch_set>\n", rc.PatchSet)
			}
			if rc.Input.Line > 0 {
				env.printf("      <line>%d</line>\n", rc.Input.Line)
			}
			writeXMLRange(env, "      ", rc.Input.Range)
			if rc.Input.Side != "" {
				env.printf("      <side>%s</side>\n", output.EscapeXML(rc.Input.Side))
			}
			if rc.Input.InReplyTo != "" {
				env.printf("      <in_reply_to>%s</in_reply_to>\n", output.EscapeXML(rc.Input.InReplyTo))
			}
			env.printf("      <message>%s</message>\n", output.CDATA(rc.Input.Message))
			if rc.Input.Unresolved != nil {
				env.printf("      <unresolved>%s</unresolved>\n", strconv.FormatBool(*rc.Input.Unresolved))
			}
			env.println("    </comment>")
		}
		env.println("  </comments>")
		env.println("</comment_result>")
	default:
		env.println("✓ Comment posted successfully!")
		env.printf("Change: %s (%s)\n", ch.Subject, ch.Status)
		if len(batches) > 1 {
			env.printf("Posted %d comment(s) across %d patchset(s)\n", len(all), len(batches))
		} else {
			env.printf("Posted %d line comment(s)\n", len(all))
		}
	}
}
