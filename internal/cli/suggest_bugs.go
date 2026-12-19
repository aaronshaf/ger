package cli

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/spf13/cobra"

	"github.com/aaronshaf/ger/internal/apperr"
	"github.com/aaronshaf/ger/internal/gerrit"
	"github.com/aaronshaf/ger/internal/output"
)

func newSuggestReviewersCmd(env *Env) *cobra.Command {
	var query string
	var limit int
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "suggest-reviewers [change-id]",
		Short: "Suggest reviewers and groups for a change (auto-detects from HEAD if omitted)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			if strings.TrimSpace(query) == "" {
				return apperr.New(apperr.KindUsage, "--query is required")
			}
			if limit < 0 {
				return apperr.New(apperr.KindUsage, "--limit must not be negative")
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
			found, err := client.SuggestReviewers(cmd.Context(), changeID, query, limit)
			if err != nil {
				return err
			}
			switch {
			case jsonOut:
				items := make([]map[string]any, 0, len(found))
				for _, s := range found {
					items = append(items, suggestionMap(s))
				}
				env.println(output.JSON(map[string]any{"status": "success", "change_id": changeID, "query": query, "suggestions": items}))
			case xmlOut:
				writeXMLResult(env, "suggest_reviewers_result", func(b *strings.Builder) {
					fmt.Fprintf(b, "  <change_id>%s</change_id>\n", output.CDATA(changeID))
					b.WriteString("  <suggestions>\n")
					for _, s := range found {
						m := suggestionMap(s)
						fmt.Fprintf(b, "    <suggestion type=\"%s\">\n", output.EscapeXML(m["type"].(string)))
						for _, k := range []string{"account_id", "id", "name", "email", "username"} {
							if v, ok := m[k]; ok {
								fmt.Fprintf(b, "      <%s>%s</%s>\n", k, output.CDATA(fmt.Sprint(v)), k)
							}
						}
						b.WriteString("    </suggestion>\n")
					}
					b.WriteString("  </suggestions>\n")
				})
			default:
				if len(found) == 0 {
					env.println("No suggestions")
					return nil
				}
				for _, s := range found {
					env.println(suggestionLabel(suggestionMap(s)))
				}
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&query, "query", "q", "", "Search text for reviewer suggestions (required)")
	cmd.Flags().IntVar(&limit, "limit", 0, "Maximum number of suggestions (0 uses the server default)")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "suggest_reviewers_result")
	return cmd
}

func suggestionMap(s gerrit.SuggestedReviewer) map[string]any {
	m := map[string]any{"type": "account"}
	if s.Group != nil {
		m["type"] = "group"
		m["id"] = s.Group.ID
		if s.Group.Name != "" {
			m["name"] = s.Group.Name
		}
		return m
	}
	if a := s.Account; a != nil {
		if a.AccountID != 0 {
			m["account_id"] = a.AccountID
		}
		if a.Name != "" {
			m["name"] = a.Name
		}
		if a.Email != "" {
			m["email"] = a.Email
		}
		if a.Username != "" {
			m["username"] = a.Username
		}
	}
	return m
}

func suggestionLabel(m map[string]any) string {
	label := ""
	for _, k := range []string{"name", "username", "id"} {
		if v, ok := m[k].(string); ok && v != "" {
			label = v
			break
		}
	}
	if label == "" {
		label = "unknown"
	}
	if email, ok := m["email"].(string); ok {
		label += " <" + email + ">"
	}
	if m["type"] == "group" {
		label += " (group)"
	}
	return label
}

type bugRef struct {
	ID     string `json:"id"`
	Source string `json:"source"`
}

var (
	bugFooterRe = regexp.MustCompile(`(?i)^(bug|bugs|fixes|closes|resolves|issue|issues|refs|closes-bug|jira)\s*:\s*(.+)$`)
	bugKeyRe    = regexp.MustCompile(`\b[A-Z][A-Z0-9]{1,9}-\d+\b`)
	bugSplitRe  = regexp.MustCompile(`[,\s]+`)
)

// extractBugs returns bug references from message. With no patterns it reads
// Bug/Fixes/Closes style footers and Jira-style keys; with patterns it reads
// only those, using capture group 1 when present.
func extractBugs(message string, patterns []*regexp.Regexp) []bugRef {
	var out []bugRef
	seen := map[string]bool{}
	add := func(id, source string) {
		id = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(id), "#"))
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		out = append(out, bugRef{ID: id, Source: source})
	}
	if len(patterns) > 0 {
		for _, re := range patterns {
			for _, m := range re.FindAllStringSubmatch(message, -1) {
				id := m[0]
				if len(m) > 1 {
					id = m[1]
				}
				add(id, "pattern")
			}
		}
		return out
	}
	for _, line := range strings.Split(message, "\n") {
		if m := bugFooterRe.FindStringSubmatch(strings.TrimSpace(line)); m != nil {
			for _, tok := range bugSplitRe.Split(m[2], -1) {
				add(tok, "footer:"+strings.ToLower(m[1]))
			}
		}
	}
	for _, key := range bugKeyRe.FindAllString(message, -1) {
		add(key, "key")
	}
	return out
}

func newBugsCmd(env *Env) *cobra.Command {
	var patterns []string
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "bugs [change-id]",
		Short: "List bug and issue references in a change's commit message (auto-detects from HEAD if omitted)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			compiled := make([]*regexp.Regexp, 0, len(patterns))
			for _, p := range patterns {
				re, err := regexp.Compile(p)
				if err != nil {
					return apperr.New(apperr.KindUsage, "invalid --pattern %q: %v", p, err)
				}
				compiled = append(compiled, re)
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
			info, err := client.GetCommitMessage(cmd.Context(), changeID)
			if err != nil {
				return err
			}
			bugs := extractBugs(info.FullMessage, compiled)
			switch {
			case jsonOut:
				env.println(output.JSON(map[string]any{"status": "success", "change_id": changeID, "bugs": bugs}))
			case xmlOut:
				writeXMLResult(env, "bugs_result", func(b *strings.Builder) {
					fmt.Fprintf(b, "  <change_id>%s</change_id>\n", output.CDATA(changeID))
					b.WriteString("  <bugs>\n")
					for _, bug := range bugs {
						fmt.Fprintf(b, "    <bug source=\"%s\">%s</bug>\n", output.EscapeXML(bug.Source), output.CDATA(bug.ID))
					}
					b.WriteString("  </bugs>\n")
				})
			default:
				if len(bugs) == 0 {
					env.println("No bug references")
					return nil
				}
				for _, bug := range bugs {
					env.printf("%s (%s)\n", bug.ID, bug.Source)
				}
			}
			return nil
		},
	}
	cmd.Flags().StringArrayVar(&patterns, "pattern", nil, "Regular expression for bug IDs (repeatable; capture group 1 is the ID). Replaces the default footer and key matching")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "bugs_result")
	return cmd
}
