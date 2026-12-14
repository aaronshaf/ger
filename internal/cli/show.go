package cli

import (
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/spf13/cobra"

	"github.com/aaronshaf/ger/internal/gerrit"
	"github.com/aaronshaf/ger/internal/output"
)

func formatReviewerIdentity(a gerrit.AccountInfo) string {
	if a.Name != "" && a.Email != "" && a.Name != a.Email {
		return fmt.Sprintf("%s <%s>", a.Name, a.Email)
	}
	return a.Label()
}

func newShowCmd(env *Env) *cobra.Command {
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "show [change-id]",
		Short: "Show comprehensive change information (auto-detects from HEAD if omitted)",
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

			var (
				ch         *gerrit.ChangeInfo
				diffStr    string
				byPath     map[string][]gerrit.CommentInfo
				messages   []gerrit.MessageInfo
				chErr      error
				diffErr    error
				commentErr error
				msgErr     error
			)

			var wg sync.WaitGroup
			wg.Add(4)
			go func() {
				defer wg.Done()
				ch, chErr = client.GetChange(cmd.Context(), changeID)
			}()
			go func() {
				defer wg.Done()
				diffStr, diffErr = client.GetPatch(cmd.Context(), changeID, "current")
			}()
			go func() {
				defer wg.Done()
				byPath, commentErr = client.GetAllComments(cmd.Context(), changeID)
			}()
			go func() {
				defer wg.Done()
				messages, msgErr = client.GetMessages(cmd.Context(), changeID)
			}()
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
			if msgErr != nil {
				return msgErr
			}

			reviewers := ch.Reviewers["REVIEWER"]
			ccs := ch.Reviewers["CC"]
			if len(reviewers) == 0 && len(ccs) == 0 {
				if detailed, err := client.ListChanges(cmd.Context(), fmt.Sprintf("change:%d", ch.Number)); err == nil && len(detailed) > 0 {
					for _, cand := range detailed {
						if cand.Number == ch.Number {
							reviewers = cand.Reviewers["REVIEWER"]
							ccs = cand.Reviewers["CC"]
							break
						}
					}
				}
			}

			comments := gerrit.FlattenComments(byPath)
			sort.SliceStable(comments, func(i, j int) bool {
				return comments[i].Updated < comments[j].Updated
			})
			sort.SliceStable(messages, func(i, j int) bool {
				return messages[i].Date < messages[j].Date
			})
			withCtx := fetchCommentsWithContext(cmd.Context(), client, changeID, comments)

			switch {
			case jsonOut:
				renderShowJSON(env, ch, reviewers, ccs, diffStr, withCtx, messages)
			case xmlOut:
				renderShowXML(env, ch, reviewers, ccs, diffStr, withCtx, messages)
			default:
				renderShowPretty(env, ch, reviewers, ccs, diffStr, withCtx, messages)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "show_result")
	return cmd
}

func renderShowPretty(env *Env, ch *gerrit.ChangeInfo, reviewers, ccs []gerrit.AccountInfo, diffStr string, comments []output.CommentWithContext, messages []gerrit.MessageInfo) {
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
	env.printf("   Change-Id: %s\n", ch.ChangeID)
	env.println("")

	env.println("🔍 Diff:")
	env.println(strings.Repeat("─", 40))
	env.println(output.FormatDiffPretty(s, diffStr))
	env.println("")

	if len(comments) > 0 {
		env.println("💬 Inline Comments:")
		env.println(strings.Repeat("─", 40))
		env.println(output.FormatCommentsPretty(s, comments))
		env.println("")
	}

	if len(messages) > 0 {
		env.println("📝 Review Activity:")
		env.println(strings.Repeat("─", 40))
		for _, m := range messages {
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

	if len(comments) == 0 && len(messages) == 0 {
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

func renderShowJSON(env *Env, ch *gerrit.ChangeInfo, reviewers, ccs []gerrit.AccountInfo, diffStr string, comments []output.CommentWithContext, messages []gerrit.MessageInfo) {
	owner := map[string]any{}
	if ch.Owner != nil {
		if ch.Owner.Name != "" {
			owner["name"] = ch.Owner.Name
		}
		if ch.Owner.Email != "" {
			owner["email"] = ch.Owner.Email
		}
	}
	revList := make([]map[string]any, 0, len(reviewers))
	for _, r := range reviewers {
		revList = append(revList, accountToMap(r))
	}
	ccList := make([]map[string]any, 0, len(ccs))
	for _, c := range ccs {
		ccList = append(ccList, accountToMap(c))
	}

	changeMap := map[string]any{
		"id":        ch.ChangeID,
		"number":    ch.Number,
		"subject":   ch.Subject,
		"status":    ch.Status,
		"project":   ch.Project,
		"branch":    ch.Branch,
		"owner":     owner,
		"reviewers": revList,
		"ccs":       ccList,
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

	commentList := make([]map[string]any, 0, len(comments))
	for _, item := range comments {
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

	msgList := make([]map[string]any, 0, len(messages))
	for _, m := range messages {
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
		"diff":     diffStr,
		"comments": commentList,
		"messages": msgList,
	}))
}

func renderShowXML(env *Env, ch *gerrit.ChangeInfo, reviewers, ccs []gerrit.AccountInfo, diffStr string, comments []output.CommentWithContext, messages []gerrit.MessageInfo) {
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
	b.WriteString("  </change>\n")
	fmt.Fprintf(&b, "  <diff>%s</diff>\n", output.CDATA(diffStr))

	b.WriteString("  <comments>\n")
	fmt.Fprintf(&b, "    <count>%d</count>\n", len(comments))
	for _, item := range comments {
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
		b.WriteString("    </comment>\n")
	}
	b.WriteString("  </comments>\n")

	b.WriteString("  <messages>\n")
	fmt.Fprintf(&b, "    <count>%d</count>\n", len(messages))
	for _, m := range messages {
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
