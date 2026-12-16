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

func newFilesCmd(env *Env) *cobra.Command {
	var (
		jsonOut, xmlOut bool
		patchset        int
		base            string
	)
	cmd := &cobra.Command{
		Use:   "files [change-id]",
		Short: "List files changed in a Gerrit change (auto-detects from HEAD if omitted)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			if cmd.Flags().Changed("patchset") && patchset <= 0 {
				return apperr.New(apperr.KindUsage, "--patchset must be a positive integer")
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
			rev := "current"
			if patchset > 0 {
				rev = strconv.Itoa(patchset)
			}
			filesMap, err := client.GetFilesWithBase(cmd.Context(), changeID, rev, base)
			if err != nil {
				return err
			}

			type fileItem struct {
				Path          string `json:"path"`
				Status        string `json:"status"`
				LinesInserted int    `json:"lines_inserted"`
				LinesDeleted  int    `json:"lines_deleted"`
			}
			items := make([]fileItem, 0, len(filesMap))
			for p, info := range filesMap {
				if gerrit.IsMagicFile(p) {
					continue
				}
				st := info.Status
				if st == "" {
					st = "M"
				}
				items = append(items, fileItem{
					Path:          p,
					Status:        st,
					LinesInserted: info.LinesInserted,
					LinesDeleted:  info.LinesDeleted,
				})
			}
			sort.Slice(items, func(i, j int) bool { return items[i].Path < items[j].Path })

			switch {
			case jsonOut:
				env.println(output.JSON(map[string]any{
					"status":    "success",
					"change_id": changeID,
					"files":     items,
				}))
			case xmlOut:
				env.println(output.XMLHeader)
				env.println("<files_result>")
				env.println("  <status>success</status>")
				env.printf("  <change_id>%s</change_id>\n", output.CDATA(changeID))
				env.println("  <files>")
				for _, f := range items {
					env.println("    <file>")
					env.printf("      <path>%s</path>\n", output.CDATA(f.Path))
					env.printf("      <status>%s</status>\n", output.EscapeXML(f.Status))
					env.printf("      <lines_inserted>%d</lines_inserted>\n", f.LinesInserted)
					env.printf("      <lines_deleted>%d</lines_deleted>\n", f.LinesDeleted)
					env.println("    </file>")
				}
				env.println("  </files>")
				env.println("</files_result>")
			default:
				for _, f := range items {
					env.printf("%s %s\n", f.Status, f.Path)
				}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	cmd.Flags().IntVar(&patchset, "patchset", 0, "Patchset number to list files for (default: current)")
	cmd.Flags().StringVar(&base, "base", "", "Base patchset to diff against")
	setXMLTag(cmd, "files_result")
	return cmd
}

func sortedApprovalLabels(approvals map[string]string) []string {
	labels := make([]string, 0, len(approvals))
	for label := range approvals {
		labels = append(labels, label)
	}
	sort.Strings(labels)
	return labels
}

func formatNonZeroApprovals(approvals map[string]string) string {
	var parts []string
	for _, label := range sortedApprovalLabels(approvals) {
		value := strings.TrimSpace(approvals[label])
		if value == "" || value == "0" {
			continue
		}
		parts = append(parts, label+":"+value)
	}
	if len(parts) == 0 {
		return ""
	}
	return "  [" + strings.Join(parts, ", ") + "]"
}

func newReviewersCmd(env *Env) *cobra.Command {
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "reviewers [change-id]",
		Short: "List reviewers on a Gerrit change (auto-detects from HEAD if omitted)",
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
			reviewers, err := client.GetReviewers(cmd.Context(), changeID)
			if err != nil {
				return err
			}

			switch {
			case jsonOut:
				items := make([]map[string]any, 0, len(reviewers))
				for _, r := range reviewers {
					m := map[string]any{}
					if r.AccountID != 0 {
						m["account_id"] = r.AccountID
					}
					if r.Name != "" {
						m["name"] = r.Name
					}
					if r.Email != "" {
						m["email"] = r.Email
					}
					if r.Username != "" {
						m["username"] = r.Username
					}
					if len(r.Approvals) > 0 {
						m["approvals"] = r.Approvals
					}
					items = append(items, m)
				}
				env.println(output.JSON(map[string]any{
					"status":    "success",
					"change_id": changeID,
					"reviewers": items,
				}))
			case xmlOut:
				env.println(output.XMLHeader)
				env.println("<reviewers_result>")
				env.println("  <status>success</status>")
				env.printf("  <change_id>%s</change_id>\n", output.CDATA(changeID))
				env.println("  <reviewers>")
				for _, r := range reviewers {
					env.println("    <reviewer>")
					if r.AccountID != 0 {
						env.printf("      <account_id>%d</account_id>\n", r.AccountID)
					}
					if r.Name != "" {
						env.printf("      <name>%s</name>\n", output.CDATA(r.Name))
					}
					if r.Email != "" {
						env.printf("      <email>%s</email>\n", output.CDATA(r.Email))
					}
					if r.Username != "" {
						env.printf("      <username>%s</username>\n", output.CDATA(r.Username))
					}
					if len(r.Approvals) > 0 {
						env.println("      <approvals>")
						for _, label := range sortedApprovalLabels(r.Approvals) {
							env.printf("        <approval label=\"%s\">%s</approval>\n", output.EscapeXML(label), output.CDATA(r.Approvals[label]))
						}
						env.println("      </approvals>")
					}
					env.println("    </reviewer>")
				}
				env.println("  </reviewers>")
				env.println("</reviewers_result>")
			default:
				if len(reviewers) == 0 {
					env.println("No reviewers")
					return nil
				}
				for _, r := range reviewers {
					name := r.Name
					if name == "" {
						name = r.Username
					}
					if name == "" && r.AccountID != 0 {
						name = fmt.Sprintf("#%d", r.AccountID)
					}
					switch {
					case name != "" && r.Email != "":
						env.println(fmt.Sprintf("%s <%s>", name, r.Email) + formatNonZeroApprovals(r.Approvals))
					case name != "":
						env.println(name + formatNonZeroApprovals(r.Approvals))
					case r.Email != "":
						env.println(r.Email + formatNonZeroApprovals(r.Approvals))
					default:
						env.println("unknown" + formatNonZeroApprovals(r.Approvals))
					}
				}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "reviewers_result")
	return cmd
}

func parseNotifyLevel(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	upper := strings.ToUpper(strings.TrimSpace(raw))
	switch upper {
	case "NONE", "OWNER", "OWNER_REVIEWERS", "ALL":
		return upper, nil
	default:
		return "", apperr.New(apperr.KindValidation, "Invalid notify level: %s. Valid values: none, owner, owner_reviewers, all", raw)
	}
}

func newAddReviewerCmd(env *Env) *cobra.Command {
	var (
		changeFlag string
		cc         bool
		group      bool
		notifyRaw  string
		jsonOut    bool
		xmlOut     bool
	)
	cmd := &cobra.Command{
		Use:   "add-reviewer <reviewers...>",
		Short: "Add reviewers or groups to a change",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, reviewers []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			changeID, err := env.resolveChangeID(cmd.Context(), changeFlag)
			if err != nil {
				return apperr.New(apperr.KindUsage, "Change ID is required. Use -c <change-id> or run from a branch with an active change.")
			}
			if group {
				var emails []string
				for _, r := range reviewers {
					if strings.Contains(r, "@") {
						emails = append(emails, r)
					}
				}
				if len(emails) > 0 {
					return apperr.New(apperr.KindValidation, "The --group flag expects group identifiers, but received email-like input: %s. Did you mean to omit --group?", strings.Join(emails, ", "))
				}
			}
			notify, err := parseNotifyLevel(notifyRaw)
			if err != nil {
				return err
			}

			client, _, err := env.client()
			if err != nil {
				return err
			}

			state := "REVIEWER"
			if cc {
				state = "CC"
			}
			entityType := "individual"
			stateLabel := "reviewer"
			if group {
				entityType = "group"
				stateLabel = "group"
			}
			if cc {
				stateLabel = "cc"
			}

			type addResult struct {
				input   string
				name    string
				errMsg  string
				success bool
			}
			results := make([]addResult, 0, len(reviewers))
			allOK := true
			for _, r := range reviewers {
				apiRes, err := client.AddReviewer(cmd.Context(), changeID, gerrit.ReviewerInput{
					Reviewer: r,
					State:    state,
					Notify:   notify,
				})
				if err != nil {
					allOK = false
					results = append(results, addResult{input: r, errMsg: err.Error()})
					continue
				}
				if apiRes.Error != "" {
					allOK = false
					results = append(results, addResult{input: r, errMsg: apiRes.Error})
					continue
				}
				name := r
				if len(apiRes.Reviewers) > 0 {
					name = apiRes.Reviewers[0].Label()
				} else if len(apiRes.CCs) > 0 {
					name = apiRes.CCs[0].Label()
				}
				results = append(results, addResult{input: r, name: name, success: true})
			}

			statusStr := "success"
			if !allOK {
				statusStr = "partial_failure"
			}
			switch {
			case jsonOut:
				items := make([]map[string]any, 0, len(results))
				for _, r := range results {
					if r.success {
						items = append(items, map[string]any{"input": r.input, "name": r.name, "status": "added"})
					} else {
						items = append(items, map[string]any{"input": r.input, "error": r.errMsg, "status": "failed"})
					}
				}
				env.println(output.JSON(map[string]any{
					"status":      statusStr,
					"change_id":   changeID,
					"state":       state,
					"entity_type": entityType,
					"reviewers":   items,
				}))
			case xmlOut:
				env.println(output.XMLHeader)
				env.println("<add_reviewer_result>")
				env.printf("  <change_id>%s</change_id>\n", output.EscapeXML(changeID))
				env.printf("  <state>%s</state>\n", output.EscapeXML(state))
				env.printf("  <entity_type>%s</entity_type>\n", output.EscapeXML(entityType))
				env.println("  <reviewers>")
				for _, r := range results {
					if r.success {
						env.println(`    <reviewer status="added">`)
						env.printf("      <input>%s</input>\n", output.EscapeXML(r.input))
						env.printf("      <name>%s</name>\n", output.CDATA(r.name))
						env.println("    </reviewer>")
					} else {
						env.println(`    <reviewer status="failed">`)
						env.printf("      <input>%s</input>\n", output.EscapeXML(r.input))
						env.printf("      <error>%s</error>\n", output.CDATA(r.errMsg))
						env.println("    </reviewer>")
					}
				}
				env.println("  </reviewers>")
				env.printf("  <status>%s</status>\n", statusStr)
				env.println("</add_reviewer_result>")
			default:
				for _, r := range results {
					if r.success {
						env.printf("✓ Added %s as %s\n", r.name, stateLabel)
					} else {
						env.warnf("✗ Failed to add %s: %s\n", r.input, r.errMsg)
					}
				}
			}
			if !allOK {
				return apperr.ExitWith(apperr.ExitError, "Failed to add one or more reviewers", true)
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&changeFlag, "change", "c", "", "Change ID (auto-detects from HEAD if omitted)")
	cmd.Flags().BoolVar(&cc, "cc", false, "Add as CC instead of reviewer")
	cmd.Flags().BoolVar(&group, "group", false, "Add as group instead of individual reviewer")
	cmd.Flags().StringVar(&notifyRaw, "notify", "", "Notification level: none, owner, owner_reviewers, all")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "add_reviewer_result")
	return cmd
}

func newRemoveReviewerCmd(env *Env) *cobra.Command {
	var (
		changeFlag string
		notifyRaw  string
		jsonOut    bool
		xmlOut     bool
	)
	cmd := &cobra.Command{
		Use:   "remove-reviewer <reviewers...>",
		Short: "Remove reviewers from a change",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, reviewers []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			changeID, err := env.resolveChangeID(cmd.Context(), changeFlag)
			if err != nil {
				return apperr.New(apperr.KindUsage, "Change ID is required. Use -c <change-id> or run from a branch with an active change.")
			}
			notify, err := parseNotifyLevel(notifyRaw)
			if err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}

			type rmResult struct {
				input   string
				errMsg  string
				success bool
			}
			results := make([]rmResult, 0, len(reviewers))
			allOK := true
			for _, r := range reviewers {
				if err := client.RemoveReviewer(cmd.Context(), changeID, r, notify); err != nil {
					allOK = false
					results = append(results, rmResult{input: r, errMsg: err.Error()})
					continue
				}
				results = append(results, rmResult{input: r, success: true})
			}

			statusStr := "success"
			if !allOK {
				statusStr = "partial_failure"
			}
			switch {
			case jsonOut:
				items := make([]map[string]any, 0, len(results))
				for _, r := range results {
					if r.success {
						items = append(items, map[string]any{"input": r.input, "status": "removed"})
					} else {
						items = append(items, map[string]any{"input": r.input, "error": r.errMsg, "status": "failed"})
					}
				}
				env.println(output.JSON(map[string]any{
					"status":    statusStr,
					"change_id": changeID,
					"reviewers": items,
				}))
			case xmlOut:
				env.println(output.XMLHeader)
				env.println("<remove_reviewer_result>")
				env.printf("  <change_id>%s</change_id>\n", output.EscapeXML(changeID))
				env.println("  <reviewers>")
				for _, r := range results {
					if r.success {
						env.println(`    <reviewer status="removed">`)
						env.printf("      <input>%s</input>\n", output.EscapeXML(r.input))
						env.println("    </reviewer>")
					} else {
						env.println(`    <reviewer status="failed">`)
						env.printf("      <input>%s</input>\n", output.EscapeXML(r.input))
						env.printf("      <error>%s</error>\n", output.CDATA(r.errMsg))
						env.println("    </reviewer>")
					}
				}
				env.println("  </reviewers>")
				env.printf("  <status>%s</status>\n", statusStr)
				env.println("</remove_reviewer_result>")
			default:
				for _, r := range results {
					if r.success {
						env.printf("✓ Removed %s\n", r.input)
					} else {
						env.warnf("✗ Failed to remove %s: %s\n", r.input, r.errMsg)
					}
				}
			}
			if !allOK {
				return apperr.ExitWith(apperr.ExitError, "Failed to remove one or more reviewers", true)
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&changeFlag, "change", "c", "", "Change ID (auto-detects from HEAD if omitted)")
	cmd.Flags().StringVar(&notifyRaw, "notify", "", "Notification level: none, owner, owner_reviewers, all")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "remove_reviewer_result")
	return cmd
}
