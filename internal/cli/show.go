package cli

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/spf13/cobra"

	"github.com/aaronshaf/ger/internal/apperr"
	"github.com/aaronshaf/ger/internal/gerrit"
	"github.com/aaronshaf/ger/internal/output"
)

func formatReviewerIdentity(a gerrit.AccountInfo) string {
	if a.Name != "" && a.Email != "" && a.Name != a.Email {
		return fmt.Sprintf("%s <%s>", a.Name, a.Email)
	}
	return a.Label()
}

type labelVote struct {
	Name  string `json:"name"`
	Value int    `json:"value"`
}

type labelSummary struct {
	Name  string      `json:"name"`
	Score int         `json:"score"`
	Votes []labelVote `json:"votes"`
}

type showData struct {
	ch       *gerrit.ChangeInfo
	diff     string
	showDiff bool
	comments []output.CommentWithContext
	messages []gerrit.MessageInfo
}

func newShowCmd(env *Env) *cobra.Command {
	var jsonOut, xmlOut, noDiff, metaOnly bool
	var patchset int
	cmd := &cobra.Command{
		Use:   "show [change-id]",
		Short: "Show comprehensive change information (auto-detects from HEAD if omitted)",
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

			var (
				ch         *gerrit.ChangeInfo
				diffStr    string
				byPath     map[string][]gerrit.CommentInfo
				chErr      error
				diffErr    error
				commentErr error
			)

			var wg sync.WaitGroup
			wg.Add(1)
			go func() {
				defer wg.Done()
				ch, chErr = client.GetChangeDetail(cmd.Context(), changeID)
			}()
			if !metaOnly {
				wg.Add(1)
				go func() {
					defer wg.Done()
					byPath, commentErr = client.GetAllComments(cmd.Context(), changeID)
				}()
			}
			if !noDiff && !metaOnly {
				wg.Add(1)
				go func() {
					defer wg.Done()
					diffStr, diffErr = client.GetPatch(cmd.Context(), changeID, rev)
				}()
			}
			wg.Wait()

			if chErr != nil {
				return chErr
			}
			if diffErr != nil {
				return diffErr
			}
			if commentErr != nil {
				return commentErr
			}

			var withCtx []output.CommentWithContext
			if !metaOnly {
				comments := gerrit.FlattenComments(byPath)
				sort.SliceStable(comments, func(i, j int) bool {
					return comments[i].Updated < comments[j].Updated
				})
				withCtx = fetchCommentsWithContext(cmd.Context(), client, changeID, comments)
			}
			messages := gerrit.FilterMeaningfulMessages(ch.Messages)
			sort.SliceStable(messages, func(i, j int) bool {
				return messages[i].Date < messages[j].Date
			})

			data := showData{
				ch:       ch,
				diff:     diffStr,
				showDiff: !noDiff && !metaOnly,
				comments: withCtx,
				messages: messages,
			}
			switch {
			case jsonOut:
				renderShowJSON(env, data)
			case xmlOut:
				renderShowXML(env, data)
			default:
				renderShowPretty(env, data)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	cmd.Flags().BoolVar(&noDiff, "no-diff", false, "Skip fetching and printing the diff")
	cmd.Flags().BoolVar(&metaOnly, "meta-only", false, "Fetch only change detail metadata (1 HTTP request; skips diff and comments)")
	cmd.Flags().IntVar(&patchset, "patchset", 0, "Patchset number whose diff to show (default: current)")
	setXMLTag(cmd, "show_result")
	return cmd
}

// summarizeLabels returns labels that have a score or votes, sorted by name.
func summarizeLabels(labels map[string]*gerrit.LabelInfo) []labelSummary {
	names := make([]string, 0, len(labels))
	for name := range labels {
		names = append(names, name)
	}
	sort.Strings(names)

	var out []labelSummary
	for _, name := range names {
		l := labels[name]
		if l == nil {
			continue
		}
		var votes []labelVote
		for _, a := range l.All {
			if a.Value == 0 {
				continue
			}
			votes = append(votes, labelVote{Name: a.Label(), Value: a.Value})
		}
		score, hasScore := l.Score()
		if !hasScore {
			score = 0
		}
		if len(votes) == 0 && score != 0 {
			if holder := labelHolder(l); holder != nil {
				votes = append(votes, labelVote{Name: holder.Label(), Value: score})
			}
		}
		if score == 0 && len(votes) == 0 {
			continue
		}
		out = append(out, labelSummary{Name: name, Score: score, Votes: votes})
	}
	return out
}

func labelHolder(l *gerrit.LabelInfo) *gerrit.AccountInfo {
	for _, a := range []*gerrit.AccountInfo{l.Rejected, l.Approved, l.Disliked, l.Recommended} {
		if a != nil {
			return a
		}
	}
	return nil
}

func formatLabelsPretty(labels []labelSummary) string {
	parts := make([]string, 0, len(labels))
	for _, l := range labels {
		entry := fmt.Sprintf("%s: %+d", l.Name, l.Score)
		if len(l.Votes) > 0 {
			names := make([]string, 0, len(l.Votes))
			for _, v := range l.Votes {
				names = append(names, v.Name)
			}
			entry += fmt.Sprintf(" (%s)", strings.Join(names, ", "))
		}
		parts = append(parts, entry)
	}
	return strings.Join(parts, ", ")
}

func submitRequirementSymbol(status string) string {
	switch status {
	case "SATISFIED", "OVERRIDDEN":
		return "✓"
	case "UNSATISFIED", "ERROR":
		return "✗"
	case "NOT_APPLICABLE":
		return "–"
	default:
		return "?"
	}
}

func submitRequirementErrorMessage(sr gerrit.SubmitRequirementResultInfo) string {
	if sr.SubmittabilityExpressionResult != nil && sr.SubmittabilityExpressionResult.ErrorMessage != "" {
		return sr.SubmittabilityExpressionResult.ErrorMessage
	}
	return ""
}

func isFailingSubmitRequirement(sr gerrit.SubmitRequirementResultInfo) bool {
	return sr.Status == "UNSATISFIED" || sr.Status == "ERROR"
}

func sortedAttentionEntries(m map[string]gerrit.AttentionSetEntry) []gerrit.AttentionSetEntry {
	entries := make([]gerrit.AttentionSetEntry, 0, len(m))
	for _, e := range m {
		entries = append(entries, e)
	}
	sort.SliceStable(entries, func(i, j int) bool {
		li, lj := entries[i].Account.Label(), entries[j].Account.Label()
		if li != lj {
			return li < lj
		}
		return entries[i].Account.AccountID < entries[j].Account.AccountID
	})
	return entries
}

func patchsetCounts(ch *gerrit.ChangeInfo) (current, total int) {
	current = ch.CurrentPatchSetNumber()
	total = len(ch.Revisions)
	if total == 0 {
		total = current
	}
	return current, total
}

func renderShowPretty(env *Env, d showData) {
	ch := d.ch
	s := env.outStyle()
	env.println(strings.Repeat("━", 80))
	env.printf("📋 Change %d: %s\n", ch.Number, ch.Subject)
	env.println(strings.Repeat("━", 80))
	env.println("")

	env.println("📝 Details:")
	env.printf("   Project: %s\n", ch.Project)
	env.printf("   Branch: %s\n", ch.Branch)
	env.printf("   Status: %s\n", ch.Status)
	if ch.Topic != "" {
		env.printf("   Topic: %s\n", ch.Topic)
	}
	if current, total := patchsetCounts(ch); current > 0 {
		env.printf("   Patchset: %d (%d total)\n", current, total)
	}
	ownerLabel := "Unknown"
	if ch.Owner != nil {
		ownerLabel = ch.Owner.Label()
	}
	env.printf("   Owner: %s\n", ownerLabel)
	created := "Unknown"
	if ch.Created != "" {
		created = output.FormatDate(ch.Created)
	}
	updated := "Unknown"
	if ch.Updated != "" {
		updated = output.FormatDate(ch.Updated)
	}
	env.printf("   Created: %s\n", created)
	env.printf("   Updated: %s\n", updated)
	if ch.WorkInProgress {
		env.println("   Work in progress: yes")
	}
	if ch.IsPrivate {
		env.println("   Private: yes")
	}
	if ch.Submittable != nil {
		if *ch.Submittable {
			env.println("   Submittable: yes")
		} else {
			env.println("   Submittable: no")
		}
	}
	if ch.Mergeable != nil {
		if *ch.Mergeable {
			env.println("   Mergeable: yes")
		} else {
			env.println("   Mergeable: no (merge conflict)")
		}
	}
	if ch.UnresolvedCommentCount != nil {
		env.printf("   Unresolved comments: %d\n", *ch.UnresolvedCommentCount)
	}
	if len(ch.Hashtags) > 0 {
		env.printf("   Hashtags: %s\n", strings.Join(ch.Hashtags, ", "))
	}
	reviewers := ch.Reviewers["REVIEWER"]
	ccs := ch.Reviewers["CC"]
	if len(reviewers) > 0 {
		labels := make([]string, len(reviewers))
		for i, r := range reviewers {
			labels[i] = formatReviewerIdentity(r)
		}
		env.printf("   Reviewers: %s\n", strings.Join(labels, ", "))
	}
	if len(ccs) > 0 {
		labels := make([]string, len(ccs))
		for i, c := range ccs {
			labels[i] = formatReviewerIdentity(c)
		}
		env.printf("   CCs: %s\n", strings.Join(labels, ", "))
	}
	if labels := summarizeLabels(ch.Labels); len(labels) > 0 {
		env.printf("   Labels: %s\n", formatLabelsPretty(labels))
	}
	env.printf("   Change-Id: %s\n", ch.ChangeID)
	env.println("")

	if len(ch.SubmitRequirements) > 0 {
		env.println("✅ Submit Requirements:")
		for _, sr := range ch.SubmitRequirements {
			line := fmt.Sprintf("   %s %s", submitRequirementSymbol(sr.Status), sr.Name)
			if isFailingSubmitRequirement(sr) {
				detail := submitRequirementErrorMessage(sr)
				if detail == "" {
					detail = sr.Description
				}
				if detail != "" {
					line += ": " + detail
				}
			}
			env.println(line)
		}
		env.println("")
	}

	if len(ch.AttentionSet) > 0 {
		env.println("👀 Attention Set:")
		for _, e := range sortedAttentionEntries(ch.AttentionSet) {
			line := "   " + e.Account.Label()
			if e.Reason != "" {
				line += ": " + e.Reason
			}
			env.println(line)
		}
		env.println("")
	}

	if d.showDiff {
		env.println("🔍 Diff:")
		env.println(strings.Repeat("─", 40))
		env.println(output.FormatDiffPretty(s, d.diff))
		env.println("")
	}

	if len(d.comments) > 0 {
		env.println("💬 Inline Comments:")
		env.println(strings.Repeat("─", 40))
		env.println(output.FormatCommentsPretty(s, d.comments))
		env.println("")
	}

	if len(d.messages) > 0 {
		env.println("📝 Review Activity:")
		env.println(strings.Repeat("─", 40))
		for _, m := range d.messages {
			clean := strings.TrimSpace(m.Message)
			if len(clean) < 10 && (strings.Contains(clean, "Build") || strings.Contains(clean, "Patch")) {
				continue
			}
			author := "Unknown"
			if m.Author != nil {
				author = m.Author.Label()
			}
			env.printf("📅 %s - %s\n", output.FormatDate(m.Date), author)
			env.printf("   %s\n\n", clean)
		}
	}

	if len(d.comments) == 0 && len(d.messages) == 0 {
		env.println("💬 Comments & Activity:")
		env.println(strings.Repeat("─", 40))
		env.println("No comments or review activity found.")
	}
}

func accountToMap(a gerrit.AccountInfo) map[string]any {
	m := map[string]any{}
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
	return m
}

func submitRequirementsToMaps(srs []gerrit.SubmitRequirementResultInfo) []map[string]any {
	out := make([]map[string]any, 0, len(srs))
	for _, sr := range srs {
		m := map[string]any{"name": sr.Name, "status": sr.Status}
		if sr.Description != "" {
			m["description"] = sr.Description
		}
		if msg := submitRequirementErrorMessage(sr); msg != "" {
			m["error_message"] = msg
		}
		out = append(out, m)
	}
	return out
}

func attentionSetToMaps(m map[string]gerrit.AttentionSetEntry) []map[string]any {
	entries := sortedAttentionEntries(m)
	out := make([]map[string]any, 0, len(entries))
	for _, e := range entries {
		item := map[string]any{"account": accountToMap(e.Account)}
		if e.Reason != "" {
			item["reason"] = e.Reason
		}
		if e.LastUpdate != "" {
			item["last_update"] = e.LastUpdate
		}
		out = append(out, item)
	}
	return out
}

func renderShowJSON(env *Env, d showData) {
	ch := d.ch
	owner := map[string]any{}
	if ch.Owner != nil {
		if ch.Owner.Name != "" {
			owner["name"] = ch.Owner.Name
		}
		if ch.Owner.Email != "" {
			owner["email"] = ch.Owner.Email
		}
	}
	reviewers := ch.Reviewers["REVIEWER"]
	ccs := ch.Reviewers["CC"]
	revList := make([]map[string]any, 0, len(reviewers))
	for _, r := range reviewers {
		revList = append(revList, accountToMap(r))
	}
	ccList := make([]map[string]any, 0, len(ccs))
	for _, c := range ccs {
		ccList = append(ccList, accountToMap(c))
	}

	changeMap := map[string]any{
		"id":               ch.ChangeID,
		"number":           ch.Number,
		"subject":          ch.Subject,
		"status":           ch.Status,
		"project":          ch.Project,
		"branch":           ch.Branch,
		"owner":            owner,
		"reviewers":        revList,
		"ccs":              ccList,
		"work_in_progress": ch.WorkInProgress,
		"is_private":       ch.IsPrivate,
	}
	if current, total := patchsetCounts(ch); current > 0 {
		changeMap["patchset"] = current
		changeMap["patchsets"] = total
	}
	if ch.Topic != "" {
		changeMap["topic"] = ch.Topic
	}
	if ch.Created != "" {
		changeMap["created"] = ch.Created
	}
	if ch.Updated != "" {
		changeMap["updated"] = ch.Updated
	}
	if ch.Submittable != nil {
		changeMap["submittable"] = *ch.Submittable
	}
	if ch.Mergeable != nil {
		changeMap["mergeable"] = *ch.Mergeable
	}
	if ch.UnresolvedCommentCount != nil {
		changeMap["unresolved_comment_count"] = *ch.UnresolvedCommentCount
	}
	if len(ch.Hashtags) > 0 {
		changeMap["hashtags"] = ch.Hashtags
	}
	if labels := summarizeLabels(ch.Labels); len(labels) > 0 {
		changeMap["labels"] = labels
	}
	if len(ch.SubmitRequirements) > 0 {
		changeMap["submit_requirements"] = submitRequirementsToMaps(ch.SubmitRequirements)
	}
	if len(ch.AttentionSet) > 0 {
		changeMap["attention_set"] = attentionSetToMaps(ch.AttentionSet)
	}

	commentList := make([]map[string]any, 0, len(d.comments))
	for _, item := range d.comments {
		c := item.Comment
		cm := map[string]any{
			"id":      c.ID,
			"message": c.Message,
		}
		if c.Path != "" {
			cm["path"] = c.Path
		}
		if c.PatchSet > 0 {
			cm["patch_set"] = c.PatchSet
		}
		if c.Side != "" {
			cm["side"] = c.Side
		}
		if c.Line > 0 {
			cm["line"] = c.Line
		}
		if c.Range != nil {
			cm["range"] = c.Range
		}
		if c.Author != nil {
			cm["author"] = accountToMap(*c.Author)
		}
		if c.Updated != "" {
			cm["updated"] = c.Updated
		}
		if c.Unresolved != nil {
			cm["unresolved"] = *c.Unresolved
		}
		if c.InReplyTo != "" {
			cm["in_reply_to"] = c.InReplyTo
		}
		if item.Context.HasContent() {
			cm["context"] = item.Context
		}
		commentList = append(commentList, cm)
	}

	msgList := make([]map[string]any, 0, len(d.messages))
	for _, m := range d.messages {
		mm := map[string]any{
			"id":      m.ID,
			"date":    m.Date,
			"message": m.Message,
		}
		if m.Author != nil {
			mm["author"] = accountToMap(*m.Author)
		}
		if m.RevisionNumber > 0 {
			mm["revision"] = m.RevisionNumber
		}
		if m.Tag != "" {
			mm["tag"] = m.Tag
		}
		msgList = append(msgList, mm)
	}

	env.println(output.JSON(map[string]any{
		"status":   "success",
		"change":   changeMap,
		"diff":     d.diff,
		"comments": commentList,
		"messages": msgList,
	}))
}

func writeLabelsXML(b *strings.Builder, labels []labelSummary) {
	b.WriteString("    <labels>\n")
	for _, l := range labels {
		b.WriteString("      <label>\n")
		fmt.Fprintf(b, "        <name>%s</name>\n", output.CDATA(l.Name))
		fmt.Fprintf(b, "        <score>%d</score>\n", l.Score)
		b.WriteString("        <votes>\n")
		for _, v := range l.Votes {
			b.WriteString("          <vote>\n")
			fmt.Fprintf(b, "            <name>%s</name>\n", output.CDATA(v.Name))
			fmt.Fprintf(b, "            <value>%d</value>\n", v.Value)
			b.WriteString("          </vote>\n")
		}
		b.WriteString("        </votes>\n")
		b.WriteString("      </label>\n")
	}
	b.WriteString("    </labels>\n")
}

func writeSubmitRequirementsXML(b *strings.Builder, srs []gerrit.SubmitRequirementResultInfo) {
	b.WriteString("    <submit_requirements>\n")
	for _, sr := range srs {
		b.WriteString("      <submit_requirement>\n")
		fmt.Fprintf(b, "        <name>%s</name>\n", output.CDATA(sr.Name))
		fmt.Fprintf(b, "        <status>%s</status>\n", output.EscapeXML(sr.Status))
		if sr.Description != "" {
			fmt.Fprintf(b, "        <description>%s</description>\n", output.CDATA(sr.Description))
		}
		if msg := submitRequirementErrorMessage(sr); msg != "" {
			fmt.Fprintf(b, "        <error_message>%s</error_message>\n", output.CDATA(msg))
		}
		b.WriteString("      </submit_requirement>\n")
	}
	b.WriteString("    </submit_requirements>\n")
}

func writeAttentionSetXML(b *strings.Builder, m map[string]gerrit.AttentionSetEntry) {
	b.WriteString("    <attention_set>\n")
	for _, e := range sortedAttentionEntries(m) {
		b.WriteString("      <user>\n")
		if e.Account.AccountID != 0 {
			fmt.Fprintf(b, "        <account_id>%d</account_id>\n", e.Account.AccountID)
		}
		if e.Account.Name != "" {
			fmt.Fprintf(b, "        <name>%s</name>\n", output.CDATA(e.Account.Name))
		}
		if e.Account.Email != "" {
			fmt.Fprintf(b, "        <email>%s</email>\n", output.EscapeXML(e.Account.Email))
		}
		if e.Account.Username != "" {
			fmt.Fprintf(b, "        <username>%s</username>\n", output.EscapeXML(e.Account.Username))
		}
		if e.Reason != "" {
			fmt.Fprintf(b, "        <reason>%s</reason>\n", output.CDATA(e.Reason))
		}
		b.WriteString("      </user>\n")
	}
	b.WriteString("    </attention_set>\n")
}

func renderShowXML(env *Env, d showData) {
	ch := d.ch
	var b strings.Builder
	b.WriteString(output.XMLHeader + "\n")
	b.WriteString("<show_result>\n")
	b.WriteString("  <status>success</status>\n")
	b.WriteString("  <change>\n")
	fmt.Fprintf(&b, "    <id>%s</id>\n", output.EscapeXML(ch.ChangeID))
	fmt.Fprintf(&b, "    <number>%d</number>\n", ch.Number)
	fmt.Fprintf(&b, "    <subject>%s</subject>\n", output.CDATA(ch.Subject))
	fmt.Fprintf(&b, "    <status>%s</status>\n", output.EscapeXML(ch.Status))
	fmt.Fprintf(&b, "    <project>%s</project>\n", output.EscapeXML(ch.Project))
	fmt.Fprintf(&b, "    <branch>%s</branch>\n", output.EscapeXML(ch.Branch))
	if ch.Topic != "" {
		fmt.Fprintf(&b, "    <topic>%s</topic>\n", output.CDATA(ch.Topic))
	}
	b.WriteString("    <owner>\n")
	if ch.Owner != nil {
		if ch.Owner.Name != "" {
			fmt.Fprintf(&b, "      <name>%s</name>\n", output.CDATA(ch.Owner.Name))
		}
		if ch.Owner.Email != "" {
			fmt.Fprintf(&b, "      <email>%s</email>\n", output.EscapeXML(ch.Owner.Email))
		}
	}
	b.WriteString("    </owner>\n")

	reviewers := ch.Reviewers["REVIEWER"]
	ccs := ch.Reviewers["CC"]
	b.WriteString("    <reviewers>\n")
	fmt.Fprintf(&b, "      <count>%d</count>\n", len(reviewers))
	for _, r := range reviewers {
		b.WriteString("      <reviewer>\n")
		if r.AccountID != 0 {
			fmt.Fprintf(&b, "        <account_id>%d</account_id>\n", r.AccountID)
		}
		if r.Name != "" {
			fmt.Fprintf(&b, "        <name>%s</name>\n", output.CDATA(r.Name))
		}
		if r.Email != "" {
			fmt.Fprintf(&b, "        <email>%s</email>\n", output.EscapeXML(r.Email))
		}
		if r.Username != "" {
			fmt.Fprintf(&b, "        <username>%s</username>\n", output.EscapeXML(r.Username))
		}
		b.WriteString("      </reviewer>\n")
	}
	b.WriteString("    </reviewers>\n")

	b.WriteString("    <ccs>\n")
	fmt.Fprintf(&b, "      <count>%d</count>\n", len(ccs))
	for _, c := range ccs {
		b.WriteString("      <cc>\n")
		if c.AccountID != 0 {
			fmt.Fprintf(&b, "        <account_id>%d</account_id>\n", c.AccountID)
		}
		if c.Name != "" {
			fmt.Fprintf(&b, "        <name>%s</name>\n", output.CDATA(c.Name))
		}
		if c.Email != "" {
			fmt.Fprintf(&b, "        <email>%s</email>\n", output.EscapeXML(c.Email))
		}
		if c.Username != "" {
			fmt.Fprintf(&b, "        <username>%s</username>\n", output.EscapeXML(c.Username))
		}
		b.WriteString("      </cc>\n")
	}
	b.WriteString("    </ccs>\n")
	fmt.Fprintf(&b, "    <created>%s</created>\n", output.EscapeXML(ch.Created))
	fmt.Fprintf(&b, "    <updated>%s</updated>\n", output.EscapeXML(ch.Updated))
	if current, total := patchsetCounts(ch); current > 0 {
		fmt.Fprintf(&b, "    <patchset>%d</patchset>\n", current)
		fmt.Fprintf(&b, "    <patchsets>%d</patchsets>\n", total)
	}
	fmt.Fprintf(&b, "    <work_in_progress>%t</work_in_progress>\n", ch.WorkInProgress)
	fmt.Fprintf(&b, "    <is_private>%t</is_private>\n", ch.IsPrivate)
	if ch.Submittable != nil {
		fmt.Fprintf(&b, "    <submittable>%t</submittable>\n", *ch.Submittable)
	}
	if ch.Mergeable != nil {
		fmt.Fprintf(&b, "    <mergeable>%t</mergeable>\n", *ch.Mergeable)
	}
	if ch.UnresolvedCommentCount != nil {
		fmt.Fprintf(&b, "    <unresolved_comment_count>%d</unresolved_comment_count>\n", *ch.UnresolvedCommentCount)
	}
	if len(ch.Hashtags) > 0 {
		b.WriteString("    <hashtags>\n")
		for _, t := range ch.Hashtags {
			fmt.Fprintf(&b, "      <hashtag>%s</hashtag>\n", output.CDATA(t))
		}
		b.WriteString("    </hashtags>\n")
	}
	if labels := summarizeLabels(ch.Labels); len(labels) > 0 {
		writeLabelsXML(&b, labels)
	}
	if len(ch.SubmitRequirements) > 0 {
		writeSubmitRequirementsXML(&b, ch.SubmitRequirements)
	}
	if len(ch.AttentionSet) > 0 {
		writeAttentionSetXML(&b, ch.AttentionSet)
	}
	b.WriteString("  </change>\n")
	fmt.Fprintf(&b, "  <diff>%s</diff>\n", output.CDATA(d.diff))

	b.WriteString("  <comments>\n")
	fmt.Fprintf(&b, "    <count>%d</count>\n", len(d.comments))
	for _, item := range d.comments {
		c := item.Comment
		b.WriteString("    <comment>\n")
		if c.ID != "" {
			fmt.Fprintf(&b, "      <id>%s</id>\n", output.EscapeXML(c.ID))
		}
		if c.Path != "" {
			fmt.Fprintf(&b, "      <path>%s</path>\n", output.CDATA(c.Path))
		}
		if c.PatchSet > 0 {
			fmt.Fprintf(&b, "      <patch_set>%d</patch_set>\n", c.PatchSet)
		}
		if c.Side != "" {
			fmt.Fprintf(&b, "      <side>%s</side>\n", output.EscapeXML(c.Side))
		}
		if c.Line > 0 {
			fmt.Fprintf(&b, "      <line>%d</line>\n", c.Line)
		}
		if c.Range != nil {
			b.WriteString("      <range>\n")
			fmt.Fprintf(&b, "        <start_line>%d</start_line>\n", c.Range.StartLine)
			fmt.Fprintf(&b, "        <end_line>%d</end_line>\n", c.Range.EndLine)
			if c.Range.StartCharacter != nil {
				fmt.Fprintf(&b, "        <start_character>%d</start_character>\n", *c.Range.StartCharacter)
			}
			if c.Range.EndCharacter != nil {
				fmt.Fprintf(&b, "        <end_character>%d</end_character>\n", *c.Range.EndCharacter)
			}
			b.WriteString("      </range>\n")
		}
		if c.Author != nil && c.Author.Name != "" {
			fmt.Fprintf(&b, "      <author>%s</author>\n", output.CDATA(c.Author.Name))
		}
		if c.Updated != "" {
			fmt.Fprintf(&b, "      <updated>%s</updated>\n", output.EscapeXML(c.Updated))
		}
		if c.InReplyTo != "" {
			fmt.Fprintf(&b, "      <in_reply_to>%s</in_reply_to>\n", output.EscapeXML(c.InReplyTo))
		}
		if c.Message != "" {
			fmt.Fprintf(&b, "      <message>%s</message>\n", output.CDATA(c.Message))
		}
		if c.Unresolved != nil {
			fmt.Fprintf(&b, "      <unresolved>%t</unresolved>\n", *c.Unresolved)
		}
		if item.Context.HasContent() {
			b.WriteString("      <diff_context>\n")
			if len(item.Context.Before) > 0 {
				b.WriteString("        <before>\n")
				for _, l := range item.Context.Before {
					fmt.Fprintf(&b, "          <line>%s</line>\n", output.CDATA(l))
				}
				b.WriteString("        </before>\n")
			}
			if item.Context.Line != "" {
				fmt.Fprintf(&b, "        <target_line>%s</target_line>\n", output.CDATA(item.Context.Line))
			}
			if len(item.Context.After) > 0 {
				b.WriteString("        <after>\n")
				for _, l := range item.Context.After {
					fmt.Fprintf(&b, "          <line>%s</line>\n", output.CDATA(l))
				}
				b.WriteString("        </after>\n")
			}
			b.WriteString("      </diff_context>\n")
		}
		b.WriteString("    </comment>\n")
	}
	b.WriteString("  </comments>\n")

	b.WriteString("  <messages>\n")
	fmt.Fprintf(&b, "    <count>%d</count>\n", len(d.messages))
	for _, m := range d.messages {
		b.WriteString("    <message>\n")
		fmt.Fprintf(&b, "      <id>%s</id>\n", output.EscapeXML(m.ID))
		if m.Author != nil && m.Author.Name != "" {
			fmt.Fprintf(&b, "      <author>%s</author>\n", output.CDATA(m.Author.Name))
		}
		if m.Author != nil && m.Author.AccountID != 0 {
			fmt.Fprintf(&b, "      <author_id>%d</author_id>\n", m.Author.AccountID)
		}
		fmt.Fprintf(&b, "      <date>%s</date>\n", output.EscapeXML(m.Date))
		if m.RevisionNumber > 0 {
			fmt.Fprintf(&b, "      <revision>%d</revision>\n", m.RevisionNumber)
		}
		if m.Tag != "" {
			fmt.Fprintf(&b, "      <tag>%s</tag>\n", output.EscapeXML(m.Tag))
		}
		fmt.Fprintf(&b, "      <message>%s</message>\n", output.CDATA(m.Message))
		b.WriteString("    </message>\n")
	}
	b.WriteString("  </messages>\n")
	b.WriteString("</show_result>")
	env.println(b.String())
}
