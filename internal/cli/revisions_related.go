package cli

import (
	"fmt"
	"sort"
	"strconv"
	"sync"

	"github.com/spf13/cobra"

	"github.com/aaronshaf/ger/internal/apperr"
	"github.com/aaronshaf/ger/internal/gerrit"
	"github.com/aaronshaf/ger/internal/output"
)

func newRevisionsCmd(env *Env) *cobra.Command {
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{Use: "revisions [change-id]", Short: "List patchset revisions for a change", Args: cobra.MaximumNArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
			return err
		}
		arg := ""
		if len(args) > 0 {
			arg = args[0]
		}
		id, err := env.resolveChangeID(cmd.Context(), arg)
		if err != nil {
			return err
		}
		client, _, err := env.client()
		if err != nil {
			return err
		}
		ch, err := client.GetChangeDetail(cmd.Context(), id)
		if err != nil {
			return err
		}
		type row struct {
			Number      int    `json:"number" xml:"number"`
			Commit      string `json:"commit" xml:"commit"`
			Kind        string `json:"kind" xml:"kind"`
			Uploader    string `json:"uploader" xml:"uploader"`
			Created     string `json:"created" xml:"created"`
			Ref         string `json:"ref" xml:"ref"`
			Description string `json:"description" xml:"description"`
			Current     bool   `json:"current" xml:"current"`
		}
		type revEntry struct {
			sha string
			rev *gerrit.RevisionInfo
		}
		revs := make([]revEntry, 0, len(ch.Revisions))
		for sha, r := range ch.Revisions {
			if r != nil {
				revs = append(revs, revEntry{sha: sha, rev: r})
			}
		}
		sort.Slice(revs, func(i, j int) bool { return revs[i].rev.Number < revs[j].rev.Number })
		rows := make([]row, 0, len(revs))
		current := ch.CurrentPatchSetNumber()
		for _, item := range revs {
			r := item.rev
			commit := item.sha
			if r.Commit != nil && r.Commit.Commit != "" {
				commit = r.Commit.Commit
			}
			uploader := "Unknown"
			if r.Uploader != nil {
				uploader = r.Uploader.Label()
			}
			isCurrent := (item.sha != "" && item.sha == ch.CurrentRevision) || (commit != "" && commit == ch.CurrentRevision)
			rows = append(rows, row{r.Number, commit, r.Kind, uploader, r.Created, r.Ref, r.Description, isCurrent})
		}
		switch {
		case jsonOut:
			env.println(output.JSON(map[string]any{"status": "success", "change_id": id, "change_number": ch.Number, "current_patchset": current, "count": len(rows), "revisions": rows}))
		case xmlOut:
			env.println(output.XMLHeader)
			env.println("<revisions_result>")
			env.println("  <status>success</status>")
			env.printf("  <change_id>%s</change_id>\n", output.EscapeXML(id))
			env.printf("  <change_number>%d</change_number>\n", ch.Number)
			env.printf("  <current_patchset>%d</current_patchset>\n", current)
			env.println("  <revisions>")
			for _, r := range rows {
				env.println("    <revision>")
				env.printf("      <number>%d</number>\n", r.Number)
				env.printf("      <commit>%s</commit>\n", output.EscapeXML(r.Commit))
				env.printf("      <kind>%s</kind>\n", output.EscapeXML(r.Kind))
				env.printf("      <uploader>%s</uploader>\n", output.CDATA(r.Uploader))
				env.printf("      <created>%s</created>\n", output.EscapeXML(r.Created))
				env.printf("      <ref>%s</ref>\n", output.EscapeXML(r.Ref))
				env.printf("      <description>%s</description>\n", output.CDATA(r.Description))
				env.printf("      <current>%t</current>\n", r.Current)
				env.println("    </revision>")
			}
			env.println("  </revisions>")
			env.println("</revisions_result>")
		default:
			env.printf("Revisions for change %d: %s\n", ch.Number, ch.Subject)
			for _, r := range rows {
				sha := r.Commit
				if len(sha) > 7 {
					sha = sha[:7]
				}
				ps := fmt.Sprintf("PS%d", r.Number)
				badge := ""
				if r.Current {
					badge = " * (current)"
				}
				env.printf("%-5s %-16s %-7s %-20s %-14s %s%s\n", ps, r.Kind, sha, r.Uploader, output.FormatDate(r.Created), r.Ref, badge)
				if r.Description != "" {
					env.printf("      %s\n", r.Description)
				}
			}
		}
		return nil
	}}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "revisions_result")
	return cmd
}

func newRelatedCmd(env *Env) *cobra.Command {
	var patchset int
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{Use: "related [change-id]", Short: "Show related and submitted-together changes", Args: cobra.MaximumNArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		if cmd.Flags().Changed("patchset") && patchset <= 0 {
			return apperr.New(apperr.KindUsage, "--patchset must be a positive integer")
		}
		if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
			return err
		}
		arg := ""
		if len(args) > 0 {
			arg = args[0]
		}
		id, err := env.resolveChangeID(cmd.Context(), arg)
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
		var ch *gerrit.ChangeInfo
		var rel *gerrit.RelatedChangesInfo
		var sub *gerrit.SubmittedTogetherInfo
		var e1, e2, e3 error
		var wg sync.WaitGroup
		wg.Add(3)
		go func() { defer wg.Done(); ch, e1 = client.GetChange(cmd.Context(), id) }()
		go func() { defer wg.Done(); rel, e2 = client.GetRelatedChanges(cmd.Context(), id, rev) }()
		go func() { defer wg.Done(); sub, e3 = client.GetSubmittedTogether(cmd.Context(), id) }()
		wg.Wait()
		if e1 != nil {
			return e1
		}
		if e2 != nil {
			return e2
		}
		if e3 != nil && cmd.Context().Err() != nil {
			return cmd.Context().Err()
		}
		if rel == nil {
			rel = &gerrit.RelatedChangesInfo{}
		}
		if sub == nil || e3 != nil {
			sub = &gerrit.SubmittedTogetherInfo{}
		}
		type relation struct {
			ChangeID      string `json:"change_id" xml:"change_id"`
			Commit        string `json:"commit" xml:"commit"`
			Number        int    `json:"change_number" xml:"change_number"`
			Revision      int    `json:"revision_number" xml:"revision_number"`
			Current       int    `json:"current_revision_number" xml:"current_revision_number"`
			Status        string `json:"status" xml:"status"`
			Subject       string `json:"subject" xml:"subject"`
			Outdated      bool   `json:"outdated" xml:"outdated"`
			CurrentChange bool   `json:"current" xml:"current"`
		}
		rs := make([]relation, 0, len(rel.Changes))
		for _, c := range rel.Changes {
			commit, subject := "", ""
			if c.Commit != nil {
				commit = c.Commit.Commit
				subject = c.Commit.Subject
			}
			rs = append(rs, relation{c.ChangeID, commit, c.ChangeNumber, c.RevisionNumber, c.CurrentRevisionNumber, c.Status, subject, c.RevisionNumber > 0 && c.CurrentRevisionNumber > 0 && c.RevisionNumber != c.CurrentRevisionNumber, c.ChangeNumber == ch.Number})
		}
		st := make([]map[string]any, 0, len(sub.Changes))
		for _, c := range sub.Changes {
			st = append(st, map[string]any{"change_id": c.ChangeID, "change_number": c.Number, "subject": c.Subject, "status": c.Status, "current_patchset": c.CurrentPatchSetNumber()})
		}
		switch {
		case jsonOut:
			env.println(output.JSON(map[string]any{"status": "success", "change_id": id, "change_number": ch.Number, "related": rs, "submitted_together": st, "non_visible_changes": sub.NonVisibleChanges}))
		case xmlOut:
			env.println(output.XMLHeader)
			env.println("<related_result>")
			env.println("  <status>success</status>")
			env.printf("  <change_id>%s</change_id>\n", output.EscapeXML(id))
			env.printf("  <change_number>%d</change_number>\n", ch.Number)
			env.println("  <related>")
			for _, r := range rs {
				env.println("    <change>")
				env.printf("      <change_id>%s</change_id>\n", output.EscapeXML(r.ChangeID))
				env.printf("      <change_number>%d</change_number>\n", r.Number)
				env.printf("      <commit>%s</commit>\n", output.EscapeXML(r.Commit))
				env.printf("      <revision_number>%d</revision_number>\n", r.Revision)
				env.printf("      <current_revision_number>%d</current_revision_number>\n", r.Current)
				env.printf("      <status>%s</status>\n", output.EscapeXML(r.Status))
				env.printf("      <subject>%s</subject>\n", output.EscapeXML(r.Subject))
				env.printf("      <outdated>%t</outdated>\n", r.Outdated)
				env.printf("      <current>%t</current>\n", r.CurrentChange)
				env.println("    </change>")
			}
			env.println("  </related>")
			env.println("  <submitted_together>")
			for _, c := range sub.Changes {
				env.printf("    <change><change_id>%s</change_id><change_number>%d</change_number><subject>%s</subject><status>%s</status></change>\n", output.EscapeXML(c.ChangeID), c.Number, output.EscapeXML(c.Subject), output.EscapeXML(c.Status))
			}
			env.println("  </submitted_together>")
			env.printf("  <non_visible_changes>%d</non_visible_changes>\n", sub.NonVisibleChanges)
			env.println("</related_result>")
		default:
			if len(rs) == 0 {
				env.println("No related changes (standalone change)")
			} else {
				env.println("Relation chain")
				for _, r := range rs {
					mark := " "
					if r.CurrentChange {
						mark = "→"
					}
					if r.Number == 0 {
						sha := r.Commit
						if len(sha) > 7 {
							sha = sha[:7]
						}
						env.printf("%s %s %s\n", mark, sha, r.Subject)
						continue
					}
					outdated := ""
					if r.Outdated {
						outdated = " [OUTDATED]"
					}
					env.printf("%s #%d %s PS%d/%d%s %s\n", mark, r.Number, r.Status, r.Revision, r.Current, outdated, r.Subject)
				}
			}
			if len(sub.Changes) > 1 || sub.NonVisibleChanges > 0 {
				env.println("Submitted together")
				for _, c := range sub.Changes {
					env.printf("#%d %s %s\n", c.Number, c.Status, c.Subject)
				}
				if sub.NonVisibleChanges > 0 {
					env.printf("%d non-visible change(s)\n", sub.NonVisibleChanges)
				}
			}
		}
		return nil
	}}
	cmd.Flags().IntVar(&patchset, "patchset", 0, "Specific patchset number")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "related_result")
	return cmd
}
