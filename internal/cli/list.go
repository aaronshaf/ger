package cli

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/aaronshaf/ger/internal/gerrit"
	"github.com/aaronshaf/ger/internal/output"
)

type listOpts struct {
	status      string
	limit       int
	detailed    bool
	reviewer    bool
	allVerified bool
	filter      string
	jsonOut     bool
	xmlOut      bool
}

func newListCmd(env *Env) *cobra.Command {
	var opts listOpts
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List your changes or changes needing your review",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runList(cmd, env, opts)
		},
	}
	cmd.Flags().StringVar(&opts.status, "status", "open", "Filter by status: open, merged, abandoned")
	cmd.Flags().IntVarP(&opts.limit, "limit", "n", 25, "Maximum number of changes to show")
	cmd.Flags().BoolVar(&opts.detailed, "detailed", false, "Show detailed information for each change")
	cmd.Flags().BoolVar(&opts.reviewer, "reviewer", false, "Show changes where you are a reviewer")
	cmd.Flags().BoolVar(&opts.jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&opts.xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "list_result")
	return cmd
}

func newMineCmd(env *Env) *cobra.Command {
	var opts listOpts
	cmd := &cobra.Command{
		Use:   "mine",
		Short: `Show your open changes (alias for "ger list")`,
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runList(cmd, env, opts)
		},
	}
	cmd.Flags().StringVar(&opts.status, "status", "open", "Filter by status: open, merged, abandoned")
	cmd.Flags().IntVarP(&opts.limit, "limit", "n", 25, "Maximum number of changes to show")
	cmd.Flags().BoolVar(&opts.detailed, "detailed", false, "Show detailed information for each change")
	cmd.Flags().BoolVar(&opts.jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&opts.xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "list_result")
	return cmd
}

func newReviewerListCmd(env *Env, name, short string) *cobra.Command {
	var opts listOpts
	opts.reviewer = true
	cmd := &cobra.Command{
		Use:   name,
		Short: short,
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			opts.reviewer = true
			return runList(cmd, env, opts)
		},
	}
	cmd.Flags().StringVar(&opts.status, "status", "open", "Filter by status: open, merged, abandoned")
	cmd.Flags().IntVarP(&opts.limit, "limit", "n", 25, "Maximum number of changes to show")
	cmd.Flags().BoolVar(&opts.detailed, "detailed", false, "Show detailed information for each change")
	cmd.Flags().BoolVar(&opts.allVerified, "all-verified", false, "Include all verification states")
	cmd.Flags().StringVarP(&opts.filter, "filter", "f", "", "Append custom Gerrit query syntax")
	cmd.Flags().BoolVar(&opts.jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&opts.xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "list_result")
	return cmd
}

func newIncomingCmd(env *Env) *cobra.Command {
	return newReviewerListCmd(env, "incoming", `Show changes where you are a reviewer or CC'd (alias for "ger list --reviewer")`)
}

func newTeamCmd(env *Env) *cobra.Command {
	return newReviewerListCmd(env, "team", `Show changes where you are a reviewer or CC'd (alias for "ger list --reviewer")`)
}

func runList(cmd *cobra.Command, env *Env, opts listOpts) error {
	if err := checkFormatFlags(opts.jsonOut, opts.xmlOut); err != nil {
		return err
	}
	client, cfg, err := env.client()
	if err != nil {
		return err
	}
	status := opts.status
	if status == "" {
		status = "open"
	}
	limit := opts.limit
	if limit <= 0 {
		limit = 25
	}
	user := cfg.Username
	var query string
	if opts.reviewer {
		query = fmt.Sprintf("(reviewer:%s OR cc:%s) status:%s", user, user, status)
	} else {
		query = fmt.Sprintf("owner:%s status:%s", user, status)
	}
	if opts.filter != "" {
		query += " " + opts.filter
	}

	changes, err := client.ListChanges(cmd.Context(), query)
	if err != nil {
		return err
	}
	if len(changes) > limit {
		changes = changes[:limit]
	}

	switch {
	case opts.jsonOut:
		items := make([]map[string]any, 0, len(changes))
		for _, c := range changes {
			m := map[string]any{
				"number":    c.Number,
				"subject":   c.Subject,
				"project":   c.Project,
				"branch":    c.Branch,
				"status":    c.Status,
				"change_id": c.ChangeID,
			}
			if c.Updated != "" {
				m["updated"] = c.Updated
			}
			if c.Owner != nil && c.Owner.Name != "" {
				m["owner"] = c.Owner.Name
			}
			if len(c.Labels) > 0 {
				m["labels"] = c.Labels
			}
			items = append(items, m)
		}
		env.println(output.JSON(map[string]any{
			"status":  "success",
			"count":   len(items),
			"changes": items,
		}))
	case opts.xmlOut:
		env.println(output.XMLHeader)
		env.printf(`<changes count="%d">`+"\n", len(changes))
		for _, c := range changes {
			env.println("  <change>")
			env.printf("    <number>%d</number>\n", c.Number)
			env.printf("    <subject>%s</subject>\n", output.CDATA(c.Subject))
			env.printf("    <project>%s</project>\n", output.EscapeXML(c.Project))
			env.printf("    <branch>%s</branch>\n", output.EscapeXML(c.Branch))
			env.printf("    <status>%s</status>\n", output.EscapeXML(c.Status))
			env.printf("    <change_id>%s</change_id>\n", output.EscapeXML(c.ChangeID))
			if c.Updated != "" {
				env.printf("    <updated>%s</updated>\n", output.EscapeXML(c.Updated))
			}
			if c.Owner != nil && c.Owner.Name != "" {
				env.printf("    <owner>%s</owner>\n", output.EscapeXML(c.Owner.Name))
			}
			env.println("  </change>")
		}
		env.println("</changes>")
	default:
		s := env.outStyle()
		if len(changes) == 0 {
			if opts.reviewer {
				env.println(s.Dim("No changes need your review."))
			} else {
				env.println(s.Dim("No changes found."))
			}
			return nil
		}
		if opts.detailed {
			for i, ch := range changes {
				if i > 0 {
					env.println("")
				}
				renderDetailedChange(env, s, ch)
			}
			return nil
		}
		renderListTable(env, s, changes, opts.reviewer)
	}
	return nil
}

func fmtCR(s output.Styler, l *gerrit.LabelInfo) string {
	if l == nil {
		return s.Gray("—")
	}
	score, ok := l.Score()
	if !ok || score == 0 {
		return s.Gray("0")
	}
	switch {
	case score >= 2:
		return s.BoldGreen("+2")
	case score == 1:
		return s.Cyan("+1")
	case score == -1:
		return s.Yellow("-1")
	default:
		return s.BoldRed("-2")
	}
}

func fmtVerified(s output.Styler, l *gerrit.LabelInfo) string {
	if l == nil {
		return s.Gray("—")
	}
	score, ok := l.Score()
	if !ok || score == 0 {
		return s.Gray("—")
	}
	if score > 0 {
		return s.Green("V+")
	}
	return s.Red("V-")
}

func fmtLabelScore(s output.Styler, l *gerrit.LabelInfo) string {
	if l == nil {
		return s.Gray("—")
	}
	score, ok := l.Score()
	if !ok || score == 0 {
		return s.Gray("—")
	}
	if score > 0 {
		return s.Green(fmt.Sprintf("+%d", score))
	}
	return s.Red(strconv.Itoa(score))
}

func renderListTable(env *Env, s output.Styler, changes []gerrit.ChangeInfo, showOwner bool) {
	const (
		colChange      = 8
		colSubjectMine = 58
		colSubjectTeam = 45
		colOwner       = 20
		colScore       = 4
		colVerified    = 8
		colUpdated     = 10
	)
	colSubject := colSubjectMine
	if showOwner {
		colSubject = colSubjectTeam
	}

	env.println("")
	ownerHdr := ""
	ownerDiv := ""
	if showOwner {
		ownerHdr = "  " + s.Bold(output.PadRight("Owner", colOwner))
		ownerDiv = "  " + strings.Repeat("─", colOwner)
	}
	env.printf("  %s  %s%s  %s  %s  %s  %s  %s\n",
		s.Bold(output.PadRight("Change", colChange)),
		s.Bold(output.PadRight("Subject", colSubject)),
		ownerHdr,
		s.Bold(output.PadRight("CR", colScore)),
		s.Bold(output.PadRight("QR", colScore)),
		s.Bold(output.PadRight("LR", colScore)),
		s.Bold(output.PadRight("Verified", colVerified)),
		s.Bold("Updated"),
	)
	env.printf("  %s  %s%s  %s  %s  %s  %s  %s\n",
		strings.Repeat("─", colChange),
		strings.Repeat("─", colSubject),
		ownerDiv,
		strings.Repeat("─", colScore),
		strings.Repeat("─", colScore),
		strings.Repeat("─", colScore),
		strings.Repeat("─", colVerified),
		strings.Repeat("─", colUpdated),
	)

	for _, ch := range changes {
		num := s.Cyan(output.PadRight(strconv.Itoa(ch.Number), colChange))
		subj := output.PadRight(output.Truncate(ch.Subject, colSubject), colSubject)
		ownerCol := ""
		if showOwner {
			owner := "—"
			if ch.Owner != nil {
				owner = ch.Owner.Label()
			}
			ownerCol = "  " + output.PadRight(output.Truncate(owner, colOwner), colOwner)
		}
		cr := output.PadRight(fmtCR(s, ch.Labels["Code-Review"]), colScore)
		qr := output.PadRight(fmtLabelScore(s, ch.Labels["QA-Review"]), colScore)
		lr := output.PadRight(fmtLabelScore(s, ch.Labels["Lint-Review"]), colScore)
		ver := output.PadRight(fmtVerified(s, ch.Labels["Verified"]), colVerified)
		ts := ch.Updated
		if ts == "" {
			ts = ch.Created
		}
		env.printf("  %s  %s%s  %s  %s  %s  %s  %s\n", num, subj, ownerCol, cr, qr, lr, ver, output.TimeAgo(ts))
	}
	env.println("")
}

func renderDetailedChange(env *Env, s output.Styler, ch gerrit.ChangeInfo) {
	env.printf("%s   %s\n", s.BoldCyan("Change:"), s.Bold(strconv.Itoa(ch.Number)))
	env.printf("%s  %s\n", s.BoldCyan("Subject:"), ch.Subject)
	env.printf("%s   %s\n", s.BoldCyan("Status:"), ch.Status)
	env.printf("%s  %s\n", s.BoldCyan("Project:"), ch.Project)
	env.printf("%s   %s\n", s.BoldCyan("Branch:"), ch.Branch)
	if ch.Owner != nil && ch.Owner.Name != "" {
		env.printf("%s    %s\n", s.BoldCyan("Owner:"), ch.Owner.Name)
	}
	if ch.Updated != "" {
		env.printf("%s  %s\n", s.BoldCyan("Updated:"), output.TimeAgo(ch.Updated))
	}
	if len(ch.Labels) > 0 {
		names := make([]string, 0, len(ch.Labels))
		for k := range ch.Labels {
			names = append(names, k)
		}
		sort.Strings(names)
		var scores []string
		for _, k := range names {
			if sc, ok := ch.Labels[k].Score(); ok {
				if sc > 0 {
					scores = append(scores, fmt.Sprintf("%s:%s", k, s.Green(fmt.Sprintf("+%d", sc))))
				} else {
					scores = append(scores, fmt.Sprintf("%s:%s", k, s.Red(strconv.Itoa(sc))))
				}
			}
		}
		if len(scores) > 0 {
			env.printf("%s  %s\n", s.BoldCyan("Reviews:"), strings.Join(scores, "  "))
		}
	}
}

func newSearchCmd(env *Env) *cobra.Command {
	var (
		limit   int
		jsonOut bool
		xmlOut  bool
	)
	cmd := &cobra.Command{
		Use:   "search [query]",
		Short: "Search changes using Gerrit query syntax",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			q := "is:open"
			if len(args) > 0 && strings.TrimSpace(args[0]) != "" {
				q = strings.TrimSpace(args[0])
			}
			lim := limit
			if lim < 1 {
				lim = 25
			}
			if !strings.Contains(q, "limit:") {
				q = fmt.Sprintf("%s limit:%d", q, lim)
			}

			changes, err := client.ListChanges(cmd.Context(), q)
			if err != nil {
				return err
			}

			type projectGroup struct {
				project string
				changes []gerrit.ChangeInfo
			}
			byProj := map[string][]gerrit.ChangeInfo{}
			for _, ch := range changes {
				byProj[ch.Project] = append(byProj[ch.Project], ch)
			}
			projNames := make([]string, 0, len(byProj))
			for p := range byProj {
				projNames = append(projNames, p)
			}
			sort.Strings(projNames)
			groups := make([]projectGroup, 0, len(projNames))
			for _, p := range projNames {
				list := byProj[p]
				sort.SliceStable(list, func(i, j int) bool {
					return list[i].Updated > list[j].Updated
				})
				groups = append(groups, projectGroup{project: p, changes: list})
			}

			switch {
			case jsonOut:
				items := make([]map[string]any, 0, len(changes))
				for _, g := range groups {
					for _, ch := range g.changes {
						ownerName := "Unknown"
						if ch.Owner != nil && ch.Owner.Name != "" {
							ownerName = ch.Owner.Name
						}
						m := map[string]any{
							"number":    ch.Number,
							"id":        ch.ID,
							"change_id": ch.ChangeID,
							"subject":   ch.Subject,
							"status":    ch.Status,
							"project":   g.project,
							"branch":    ch.Branch,
							"owner":     ownerName,
						}
						if ch.Owner != nil {
							if ch.Owner.AccountID != 0 {
								m["owner_account_id"] = ch.Owner.AccountID
							}
							if ch.Owner.Email != "" {
								m["owner_email"] = ch.Owner.Email
							}
							if ch.Owner.Username != "" {
								m["owner_username"] = ch.Owner.Username
							}
						}
						if ch.Created != "" {
							m["created"] = ch.Created
						}
						if ch.Updated != "" {
							m["updated"] = ch.Updated
						}
						if ch.Insertions != 0 {
							m["insertions"] = ch.Insertions
						}
						if ch.Deletions != 0 {
							m["deletions"] = ch.Deletions
						}
						if ch.CurrentRevision != "" {
							m["current_revision"] = ch.CurrentRevision
						}
						if ch.Submittable != nil {
							m["submittable"] = *ch.Submittable
						}
						if ch.WorkInProgress {
							m["work_in_progress"] = true
						}
						if ch.Topic != "" {
							m["topic"] = ch.Topic
						}
						if len(ch.Labels) > 0 {
							m["labels"] = ch.Labels
						}
						if revs := ch.Reviewers["REVIEWER"]; len(revs) > 0 {
							arr := make([]map[string]any, 0, len(revs))
							for _, r := range revs {
								arr = append(arr, accountToMap(r))
							}
							m["reviewers"] = arr
						}
						if ccs := ch.Reviewers["CC"]; len(ccs) > 0 {
							arr := make([]map[string]any, 0, len(ccs))
							for _, r := range ccs {
								arr = append(arr, accountToMap(r))
							}
							m["cc"] = arr
						}
						items = append(items, m)
					}
				}
				env.println(output.JSON(map[string]any{
					"status":  "success",
					"query":   q,
					"count":   len(changes),
					"changes": items,
				}))
			case xmlOut:
				env.println(output.XMLHeader)
				env.println("<search_results>")
				env.printf("  <query>%s</query>\n", output.CDATA(q))
				env.printf("  <count>%d</count>\n", len(changes))
				if len(changes) > 0 {
					env.println("  <changes>")
					for _, g := range groups {
						env.printf(`    <project name="%s">`+"\n", output.EscapeXML(g.project))
						for _, ch := range g.changes {
							ownerName := "Unknown"
							if ch.Owner != nil && ch.Owner.Name != "" {
								ownerName = ch.Owner.Name
							}
							env.println("      <change>")
							env.printf("        <number>%d</number>\n", ch.Number)
							env.printf("        <subject>%s</subject>\n", output.CDATA(ch.Subject))
							env.printf("        <status>%s</status>\n", output.EscapeXML(ch.Status))
							env.printf("        <owner>%s</owner>\n", output.EscapeXML(ownerName))
							env.printf("        <branch>%s</branch>\n", output.EscapeXML(ch.Branch))
							if ch.Updated != "" {
								env.printf("        <updated>%s</updated>\n", output.EscapeXML(ch.Updated))
							}
							if ch.Owner != nil && ch.Owner.Email != "" {
								env.printf("        <owner_email>%s</owner_email>\n", output.EscapeXML(ch.Owner.Email))
							}
							env.println("      </change>")
						}
						env.println("    </project>")
					}
					env.println("  </changes>")
				}
				env.println("</search_results>")
			default:
				s := env.outStyle()
				if len(changes) == 0 {
					env.println(s.Yellow("No changes found"))
					return nil
				}
				env.printf("%s\n\n", s.Blue(fmt.Sprintf("Search results (%d)", len(changes))))
				for _, g := range groups {
					env.println(s.Gray(g.project))
					for _, ch := range g.changes {
						inds := output.StatusIndicators(ch)
						indPart := ""
						if len(inds) > 0 {
							indPart = strings.Join(inds, " ") + " "
						}
						datePart := ""
						if ch.Updated != "" {
							datePart = " • " + output.FormatDate(ch.Updated)
						}
						ownerName := "Unknown"
						if ch.Owner != nil && ch.Owner.Name != "" {
							ownerName = ch.Owner.Name
						}
						env.printf("  %s%s %s\n", indPart, s.Yellow(fmt.Sprintf("#%d", ch.Number)), ch.Subject)
						env.printf("    %s\n", s.Gray(fmt.Sprintf("by %s • %s%s", ownerName, ch.Status, datePart)))
					}
					env.println("")
				}
			}
			return nil
		},
	}
	cmd.Flags().IntVarP(&limit, "limit", "n", 25, "Limit results (default: 25)")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "search_result")
	return cmd
}
