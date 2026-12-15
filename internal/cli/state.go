package cli

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/aaronshaf/ger/internal/apperr"
	"github.com/aaronshaf/ger/internal/gerrit"
	"github.com/aaronshaf/ger/internal/output"
)

func newAbandonCmd(env *Env) *cobra.Command {
	var (
		message string
		jsonOut bool
		xmlOut  bool
	)
	cmd := &cobra.Command{
		Use:   "abandon [change-id]",
		Short: "Abandon a change (auto-detects from HEAD if omitted)",
		Args:  cobra.MaximumNArgs(1),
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
			client, _, err := env.client()
			if err != nil {
				return err
			}
			ch, _ := client.GetChange(cmd.Context(), changeID)
			if err := client.AbandonChange(cmd.Context(), changeID, message); err != nil {
				return err
			}

			switch {
			case jsonOut:
				res := map[string]any{"status": "success"}
				if ch != nil {
					res["change_number"] = ch.Number
					res["subject"] = ch.Subject
				} else {
					res["change_id"] = changeID
				}
				if message != "" {
					res["message"] = message
				}
				env.println(output.JSON(res))
			case xmlOut:
				env.println(output.XMLHeader)
				env.println("<abandon_result>")
				env.println("  <status>success</status>")
				if ch != nil {
					env.printf("  <change_number>%d</change_number>\n", ch.Number)
					env.printf("  <subject>%s</subject>\n", output.CDATA(ch.Subject))
				} else {
					env.printf("  <change_id>%s</change_id>\n", output.EscapeXML(changeID))
				}
				if message != "" {
					env.printf("  <message>%s</message>\n", output.CDATA(message))
				}
				env.println("</abandon_result>")
			default:
				if ch != nil {
					env.printf("✓ Abandoned change %d: %s\n", ch.Number, ch.Subject)
				} else {
					env.printf("✓ Abandoned change %s\n", changeID)
				}
				if message != "" {
					env.printf("  Message: %s\n", message)
				}
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&message, "message", "m", "", "Abandon message")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "abandon_result")
	return cmd
}

func newRestoreCmd(env *Env) *cobra.Command {
	var (
		message string
		jsonOut bool
		xmlOut  bool
	)
	cmd := &cobra.Command{
		Use:   "restore [change-id]",
		Short: "Restore an abandoned change",
		Args:  cobra.MaximumNArgs(1),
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
			client, _, err := env.client()
			if err != nil {
				return err
			}
			ch, err := client.RestoreChange(cmd.Context(), changeID, message)
			if err != nil {
				return err
			}

			switch {
			case jsonOut:
				res := map[string]any{
					"status":        "success",
					"change_number": ch.Number,
					"subject":       ch.Subject,
				}
				if message != "" {
					res["message"] = message
				}
				env.println(output.JSON(res))
			case xmlOut:
				env.println(output.XMLHeader)
				env.println("<restore_result>")
				env.println("  <status>success</status>")
				env.printf("  <change_number>%d</change_number>\n", ch.Number)
				env.printf("  <subject>%s</subject>\n", output.CDATA(ch.Subject))
				if message != "" {
					env.printf("  <message>%s</message>\n", output.CDATA(message))
				}
				env.println("</restore_result>")
			default:
				env.printf("✓ Restored change %d: %s\n", ch.Number, ch.Subject)
				if message != "" {
					env.printf("  Message: %s\n", message)
				}
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&message, "message", "m", "", "Restoration message")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "restore_result")
	return cmd
}

func newSetStateCmd(env *Env, name, short, xmlTag, verb string, setFn func(*gerrit.Client, *cobra.Command, string, string) error) *cobra.Command {
	var (
		message string
		jsonOut bool
		xmlOut  bool
	)
	cmd := &cobra.Command{
		Use:   name + " [change-id]",
		Short: short,
		Args:  cobra.MaximumNArgs(1),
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
			client, _, err := env.client()
			if err != nil {
				return err
			}
			ch, _ := client.GetChange(cmd.Context(), changeID)
			if err := setFn(client, cmd, changeID, message); err != nil {
				return err
			}

			switch {
			case jsonOut:
				res := map[string]any{"status": "success"}
				if ch != nil {
					res["change_number"] = ch.Number
					res["subject"] = ch.Subject
				} else {
					res["change_id"] = changeID
				}
				if message != "" {
					res["message"] = message
				}
				env.println(output.JSON(res))
			case xmlOut:
				env.println(output.XMLHeader)
				env.printf("<%s>\n", xmlTag)
				env.println("  <status>success</status>")
				if ch != nil {
					env.printf("  <change_number>%d</change_number>\n", ch.Number)
					env.printf("  <subject>%s</subject>\n", output.CDATA(ch.Subject))
				} else {
					env.printf("  <change_id>%s</change_id>\n", output.EscapeXML(changeID))
				}
				if message != "" {
					env.printf("  <message>%s</message>\n", output.CDATA(message))
				}
				env.printf("</%s>\n", xmlTag)
			default:
				if ch != nil {
					env.printf("✓ Marked change %d as %s: %s\n", ch.Number, verb, ch.Subject)
				} else {
					env.printf("✓ Marked change %s as %s\n", changeID, verb)
				}
				if message != "" {
					env.printf("  Message: %s\n", message)
				}
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&message, "message", "m", "", "Message to include with the status change")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, xmlTag)
	return cmd
}

func newSetReadyCmd(env *Env) *cobra.Command {
	return newSetStateCmd(env, "set-ready", "Mark a WIP change as ready for review", "set_ready_result", "ready for review",
		func(c *gerrit.Client, cmd *cobra.Command, id, msg string) error {
			return c.SetReady(cmd.Context(), id, msg)
		})
}

func newSetWIPCmd(env *Env) *cobra.Command {
	return newSetStateCmd(env, "set-wip", "Mark a change as work-in-progress", "set_wip_result", "work-in-progress",
		func(c *gerrit.Client, cmd *cobra.Command, id, msg string) error {
			return c.SetWIP(cmd.Context(), id, msg)
		})
}

func newRebaseCmd(env *Env) *cobra.Command {
	var (
		base           string
		allowConflicts bool
		jsonOut        bool
		xmlOut         bool
	)
	cmd := &cobra.Command{
		Use:   "rebase [change-id]",
		Short: "Rebase a change onto target branch (auto-detects from HEAD if omitted)",
		Args:  cobra.MaximumNArgs(1),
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
			client, _, err := env.client()
			if err != nil {
				return err
			}
			ch, err := client.RebaseChange(cmd.Context(), changeID, gerrit.RebaseOptions{
				Base:           base,
				AllowConflicts: allowConflicts,
			})
			if err != nil {
				return err
			}

			switch {
			case jsonOut:
				res := map[string]any{
					"status":        "success",
					"change_number": ch.Number,
					"subject":       ch.Subject,
					"branch":        ch.Branch,
				}
				if base != "" {
					res["base"] = base
				}
				env.println(output.JSON(res))
			case xmlOut:
				env.println(output.XMLHeader)
				env.println("<rebase_result>")
				env.println("  <status>success</status>")
				env.printf("  <change_number>%d</change_number>\n", ch.Number)
				env.printf("  <subject>%s</subject>\n", output.CDATA(ch.Subject))
				env.printf("  <branch>%s</branch>\n", output.EscapeXML(ch.Branch))
				if base != "" {
					env.printf("  <base>%s</base>\n", output.CDATA(base))
				}
				env.println("</rebase_result>")
			default:
				env.printf("✓ Rebased change %d: %s\n", ch.Number, ch.Subject)
				env.printf("  Branch: %s\n", ch.Branch)
				if base != "" {
					env.printf("  Base: %s\n", base)
				}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&base, "base", "", "Base revision to rebase onto (default: target branch HEAD)")
	cmd.Flags().BoolVar(&allowConflicts, "allow-conflicts", false, "Allow rebasing even if conflicts exist")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "rebase_result")
	return cmd
}

func submitBlockReasons(ch *gerrit.ChangeInfo) []string {
	var reasons []string
	if ch.Status != "NEW" {
		reasons = append(reasons, fmt.Sprintf("Change status is %s (must be NEW)", ch.Status))
	}
	if ch.WorkInProgress {
		reasons = append(reasons, "Change is marked as work-in-progress")
	}
	if len(ch.SubmitRequirements) > 0 {
		for _, sr := range ch.SubmitRequirements {
			var reason string
			switch sr.Status {
			case "UNSATISFIED":
				reason = fmt.Sprintf("Unsatisfied submit requirement %q", sr.Name)
			case "ERROR":
				reason = fmt.Sprintf("Submit requirement %q could not be evaluated", sr.Name)
			default:
				continue
			}
			detail := sr.Description
			if e := sr.SubmittabilityExpressionResult; e != nil && e.ErrorMessage != "" {
				detail = e.ErrorMessage
			}
			if detail != "" {
				reason += ": " + detail
			}
			reasons = append(reasons, reason)
		}
	} else {
		if cr := ch.Labels["Code-Review"]; cr != nil && cr.Approved == nil {
			reasons = append(reasons, "Missing Code-Review+2 approval")
		}
		if v := ch.Labels["Verified"]; v != nil && v.Approved == nil {
			reasons = append(reasons, "Missing Verified+1 approval")
		}
	}
	return reasons
}

func newSubmitCmd(env *Env) *cobra.Command {
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "submit [change-id]",
		Short: "Submit a change for merging",
		Args:  cobra.MaximumNArgs(1),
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
			client, _, err := env.client()
			if err != nil {
				return err
			}
			ch, err := client.GetChangeDetail(cmd.Context(), changeID)
			if err != nil {
				return err
			}

			if ch.Submittable != nil && !*ch.Submittable {
				reasons := submitBlockReasons(ch)
				if ch.Status == "NEW" && (ch.Mergeable == nil || !*ch.Mergeable) {
					m, mergeErr := client.GetMergeable(cmd.Context(), changeID, "current")
					if mergeErr != nil && cmd.Context().Err() != nil {
						return cmd.Context().Err()
					}
					if mergeErr == nil && m != nil && !m.Mergeable {
						reasons = appendMergeConflictReasons(reasons, m.Conflicts)
					} else if ch.Mergeable != nil && !*ch.Mergeable {
						reasons = appendMergeConflictReasons(reasons, nil)
					}
				} else if ch.Mergeable != nil && !*ch.Mergeable {
					reasons = appendMergeConflictReasons(reasons, nil)
				}
				if len(reasons) == 0 {
					reasons = append(reasons, "Change does not meet submit requirements")
				}

				switch {
				case jsonOut:
					env.println(output.JSON(map[string]any{
						"status":        "error",
						"change_number": ch.Number,
						"subject":       ch.Subject,
						"submittable":   false,
						"reasons":       reasons,
					}))
				case xmlOut:
					env.println(output.XMLHeader)
					env.println("<submit_result>")
					env.println("  <status>error</status>")
					env.printf("  <change_number>%d</change_number>\n", ch.Number)
					env.printf("  <subject>%s</subject>\n", output.CDATA(ch.Subject))
					env.println("  <submittable>false</submittable>")
					env.println("  <reasons>")
					for _, r := range reasons {
						env.printf("    <reason>%s</reason>\n", output.CDATA(r))
					}
					env.println("  </reasons>")
					env.println("</submit_result>")
				default:
					env.warnf("✗ Change %d cannot be submitted:\n  %s\n\n  Reasons:\n", ch.Number, ch.Subject)
					for _, r := range reasons {
						env.warnf("  - %s\n", r)
					}
				}
				return apperr.ExitWith(apperr.ExitError, "Change cannot be submitted", true)
			}

			res, err := client.SubmitChange(cmd.Context(), changeID)
			if err != nil {
				return err
			}
			switch {
			case jsonOut:
				env.println(output.JSON(map[string]any{
					"status":        "success",
					"change_number": ch.Number,
					"subject":       ch.Subject,
					"submit_status": res.Status,
				}))
			case xmlOut:
				env.println(output.XMLHeader)
				env.println("<submit_result>")
				env.println("  <status>success</status>")
				env.printf("  <change_number>%d</change_number>\n", ch.Number)
				env.printf("  <subject>%s</subject>\n", output.CDATA(ch.Subject))
				env.printf("  <submit_status>%s</submit_status>\n", output.EscapeXML(res.Status))
				env.println("</submit_result>")
			default:
				env.printf("✓ Submitted change %d: %s\n", ch.Number, ch.Subject)
				env.printf("  Status: %s\n", res.Status)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "submit_result")
	return cmd
}

func appendMergeConflictReasons(reasons []string, conflicts []string) []string {
	reasons = append(reasons, "Change has merge conflicts")
	for _, file := range conflicts {
		reasons = append(reasons, "Conflict: "+file)
	}
	return reasons
}

func newTopicCmd(env *Env) *cobra.Command {
	var (
		del     bool
		jsonOut bool
		xmlOut  bool
	)
	cmd := &cobra.Command{
		Use:   "topic [change-id] [topic]",
		Short: "Get, set, or remove topic for a change (auto-detects from HEAD if omitted)",
		Args:  cobra.MaximumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			var changeArg, topicArg string
			if len(args) >= 1 {
				changeArg = args[0]
			}
			if len(args) >= 2 {
				topicArg = args[1]
			}
			changeID, err := env.resolveChangeID(cmd.Context(), changeArg)
			if err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}

			if del {
				if err := client.DeleteTopic(cmd.Context(), changeID); err != nil {
					return err
				}
				switch {
				case jsonOut:
					env.println(output.JSON(map[string]any{"status": "success", "action": "deleted", "change_id": changeID}))
				case xmlOut:
					env.println(output.XMLHeader)
					env.println("<topic_result>")
					env.println("  <status>success</status>")
					env.println("  <action>deleted</action>")
					env.printf("  <change_id>%s</change_id>\n", output.CDATA(changeID))
					env.println("</topic_result>")
				default:
					env.printf("✓ Removed topic from change %s\n", changeID)
				}
				return nil
			}

			if strings.TrimSpace(topicArg) != "" {
				newTopic, err := client.SetTopic(cmd.Context(), changeID, topicArg)
				if err != nil {
					return err
				}
				switch {
				case jsonOut:
					env.println(output.JSON(map[string]any{"status": "success", "action": "set", "change_id": changeID, "topic": newTopic}))
				case xmlOut:
					env.println(output.XMLHeader)
					env.println("<topic_result>")
					env.println("  <status>success</status>")
					env.println("  <action>set</action>")
					env.printf("  <change_id>%s</change_id>\n", output.CDATA(changeID))
					env.printf("  <topic>%s</topic>\n", output.CDATA(newTopic))
					env.println("</topic_result>")
				default:
					env.printf("✓ Set topic on change %s: %s\n", changeID, newTopic)
				}
				return nil
			}

			cur, err := client.GetTopic(cmd.Context(), changeID)
			if err != nil {
				return err
			}
			switch {
			case jsonOut:
				var topicVal any
				if cur != "" {
					topicVal = cur
				}
				env.println(output.JSON(map[string]any{"status": "success", "action": "get", "change_id": changeID, "topic": topicVal}))
			case xmlOut:
				env.println(output.XMLHeader)
				env.println("<topic_result>")
				env.println("  <status>success</status>")
				env.println("  <action>get</action>")
				env.printf("  <change_id>%s</change_id>\n", output.CDATA(changeID))
				if cur != "" {
					env.printf("  <topic>%s</topic>\n", output.CDATA(cur))
				} else {
					env.println("  <topic />")
				}
				env.println("</topic_result>")
			default:
				if cur != "" {
					env.println(cur)
				} else {
					env.printf("No topic set for change %s\n", changeID)
				}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&del, "delete", false, "Remove the topic from the change")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "topic_result")
	return cmd
}

func newVoteCmd(env *Env) *cobra.Command {
	var (
		codeReview int
		verified   int
		rawLabels  []string
		message    string
		jsonOut    bool
		xmlOut     bool
	)
	cmd := &cobra.Command{
		Use:   "vote [change-id]",
		Short: "Cast votes on a change (auto-detects from HEAD if omitted)",
		Args:  cobra.MaximumNArgs(1),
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

			labels := map[string]int{}
			if cmd.Flags().Changed("code-review") {
				labels["Code-Review"] = codeReview
			}
			if cmd.Flags().Changed("verified") {
				labels["Verified"] = verified
			}
			for _, spec := range rawLabels {
				name, valStr, ok := strings.Cut(spec, "=")
				if !ok {
					name, valStr, ok = strings.Cut(spec, ":")
				}
				if !ok || strings.TrimSpace(name) == "" {
					return apperr.New(apperr.KindUsage, "Invalid --label %q: expected <name>=<value> or --label <name> <value>", spec)
				}
				v, convErr := strconv.Atoi(strings.TrimSpace(valStr))
				if convErr != nil {
					return apperr.New(apperr.KindUsage, "Invalid label value for %s: %s (must be an integer)", name, valStr)
				}
				labels[strings.TrimSpace(name)] = v
			}

			if len(labels) == 0 {
				return apperr.New(apperr.KindUsage, "At least one label is required (e.g. --code-review 2, --verified 1, or --label Name=1)")
			}

			client, _, err := env.client()
			if err != nil {
				return err
			}
			if err := client.PostReview(cmd.Context(), changeID, gerrit.ReviewInput{
				Labels:  labels,
				Message: message,
			}); err != nil {
				return err
			}

			labelNames := make([]string, 0, len(labels))
			for k := range labels {
				labelNames = append(labelNames, k)
			}
			sort.Strings(labelNames)

			switch {
			case jsonOut:
				res := map[string]any{
					"status":    "success",
					"change_id": changeID,
					"labels":    labels,
				}
				if message != "" {
					res["message"] = message
				}
				env.println(output.JSON(res))
			case xmlOut:
				env.println(output.XMLHeader)
				env.println("<vote_result>")
				env.println("  <status>success</status>")
				env.printf("  <change_id>%s</change_id>\n", output.EscapeXML(changeID))
				env.println("  <labels>")
				for _, k := range labelNames {
					env.printf(`    <label name="%s">%d</label>`+"\n", output.EscapeXML(k), labels[k])
				}
				env.println("  </labels>")
				if message != "" {
					env.printf("  <message>%s</message>\n", output.CDATA(message))
				}
				env.println("</vote_result>")
			default:
				env.printf("✓ Voted on change %s\n", changeID)
				for _, k := range labelNames {
					v := labels[k]
					sign := ""
					if v >= 0 {
						sign = "+"
					}
					env.printf("  %s: %s%d\n", k, sign, v)
				}
				if message != "" {
					env.printf("  Message: %s\n", message)
				}
			}
			return nil
		},
	}
	cmd.Flags().IntVar(&codeReview, "code-review", 0, "Code-Review vote (-2 to +2)")
	cmd.Flags().IntVar(&verified, "verified", 0, "Verified vote (-1 to +1)")
	cmd.Flags().StringArrayVar(&rawLabels, "label", nil, "Custom label vote: --label Name=Value or --label Name Value (repeatable)")
	cmd.Flags().StringVarP(&message, "message", "m", "", "Comment with vote")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "vote_result")
	return cmd
}
