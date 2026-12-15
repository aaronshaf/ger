package output

import (
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/aaronshaf/ger/internal/gerrit"
)

// ParseGerritTime parses Gerrit timestamps ("2006-01-02 15:04:05.000000000" or RFC3339).
func ParseGerritTime(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, false
	}
	layouts := []string{
		"2006-01-02 15:04:05.999999999",
		"2006-01-02 15:04:05",
		time.RFC3339Nano,
		time.RFC3339,
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC(), true
		}
	}
	return time.Time{}, false
}

// FormatDate formats a Gerrit timestamp into a short human-readable string.
func FormatDate(s string) string {
	t, ok := ParseGerritTime(s)
	if !ok {
		return s
	}
	local := t.Local()
	now := time.Now()
	if local.Year() == now.Year() && local.YearDay() == now.YearDay() {
		return local.Format("3:04 PM")
	}
	if local.Year() == now.Year() {
		return local.Format("Jan 02")
	}
	return local.Format("Jan 02, 2006")
}

// TimeAgo renders a Gerrit timestamp relative to now (e.g. "5m ago", "2h ago", "3d ago").
func TimeAgo(s string) string {
	t, ok := ParseGerritTime(s)
	if !ok {
		return ""
	}
	d := time.Since(t)
	if d < 0 {
		d = 0
	}
	mins := int(d.Minutes())
	if mins < 60 {
		return fmt.Sprintf("%dm ago", mins)
	}
	hrs := mins / 60
	if hrs < 24 {
		return fmt.Sprintf("%dh ago", hrs)
	}
	days := hrs / 24
	if days < 14 {
		return fmt.Sprintf("%dd ago", days)
	}
	weeks := days / 7
	if weeks < 8 {
		return fmt.Sprintf("%dw ago", weeks)
	}
	if len(s) >= 10 {
		return s[:10]
	}
	return t.Format("2006-01-02")
}

// PadRight pads s (ignoring ANSI escape codes) to at least width runes.
func PadRight(s string, width int) string {
	vis := utf8.RuneCountInString(StripANSI(s))
	if vis >= width {
		return s
	}
	return s + strings.Repeat(" ", width-vis)
}

// Truncate truncates s to at most maxRunes runes, appending "…" if truncated.
func Truncate(s string, maxRunes int) string {
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	if maxRunes <= 1 {
		return "…"
	}
	return string(runes[:maxRunes-1]) + "…"
}

// DiffStats summarizes line and file counts in a unified diff.
type DiffStats struct {
	Additions int
	Deletions int
	Files     int
}

// FormatDiffSummary formats a one-line diff statistics summary.
func FormatDiffSummary(s Styler, stats DiffStats) string {
	var b strings.Builder
	b.WriteString(s.Bold("Changes summary:") + " ")
	if stats.Files > 0 {
		plural := "s"
		if stats.Files == 1 {
			plural = ""
		}
		fmt.Fprintf(&b, "%d file%s changed", stats.Files, plural)
	}
	if stats.Additions > 0 || stats.Deletions > 0 {
		if stats.Files > 0 {
			b.WriteString(", ")
		}
		if stats.Additions > 0 {
			plural := "s"
			if stats.Additions == 1 {
				plural = ""
			}
			b.WriteString(s.Green(fmt.Sprintf("+%d addition%s", stats.Additions, plural)))
		}
		if stats.Additions > 0 && stats.Deletions > 0 {
			b.WriteString(", ")
		}
		if stats.Deletions > 0 {
			plural := "s"
			if stats.Deletions == 1 {
				plural = ""
			}
			b.WriteString(s.Red(fmt.Sprintf("-%d deletion%s", stats.Deletions, plural)))
		}
	}
	if stats.Files == 0 && stats.Additions == 0 && stats.Deletions == 0 {
		b.WriteString("No changes detected")
	}
	return b.String()
}

// FormatDiffPretty colorizes a unified diff with a summary header.
func FormatDiffPretty(s Styler, diffContent string) string {
	if diffContent == "" {
		return FormatDiffSummary(s, DiffStats{}) + "\n\nNo diff content available"
	}
	lines := strings.Split(diffContent, "\n")
	formatted := make([]string, 0, len(lines))
	var stats DiffStats
	inHunk := false
	for _, line := range lines {
		switch {
		case strings.HasPrefix(line, "diff --git"):
			inHunk = false
			stats.Files++
			formatted = append(formatted, s.BoldBlue(line))
		case !inHunk && strings.HasPrefix(line, "index "):
			formatted = append(formatted, s.Dim(line))
		case !inHunk && strings.HasPrefix(line, "--- "):
			formatted = append(formatted, s.Red(line))
		case !inHunk && strings.HasPrefix(line, "+++ "):
			formatted = append(formatted, s.Green(line))
		case strings.HasPrefix(line, "@@"):
			inHunk = true
			formatted = append(formatted, s.Cyan(line))
		case strings.HasPrefix(line, "+"):
			stats.Additions++
			formatted = append(formatted, s.Green(line))
		case strings.HasPrefix(line, "-"):
			stats.Deletions++
			formatted = append(formatted, s.Red(line))
		case strings.HasPrefix(line, " "):
			formatted = append(formatted, s.Dim(line))
		default:
			formatted = append(formatted, line)
		}
	}
	return FormatDiffSummary(s, stats) + "\n\n" + strings.Join(formatted, "\n")
}

// FormatFilesList formats a list of changed file paths for pretty output.
func FormatFilesList(s Styler, files []string) string {
	if len(files) == 0 {
		return "No files changed"
	}
	var b strings.Builder
	b.WriteString(s.Bold(fmt.Sprintf("Changed files (%d):", len(files))))
	for _, f := range files {
		b.WriteString("\n  " + s.Blue("•") + " " + f)
	}
	return b.String()
}

// CommentWithContext pairs a CommentInfo with optional diff context and
// optional cross-patchset thread resolution state.
type CommentWithContext struct {
	Comment          gerrit.CommentInfo
	Context          *gerrit.DiffContext
	ThreadUnresolved *bool
}

// DisplayPath returns a human-readable file header while preserving raw Gerrit paths.
func DisplayPath(rawPath string) string {
	switch rawPath {
	case "/COMMIT_MSG":
		return "Commit Message (/COMMIT_MSG)"
	case "/PATCHSET_LEVEL":
		return "Patchset Level (/PATCHSET_LEVEL)"
	default:
		return rawPath
	}
}

func commentLessByLocation(a, b gerrit.CommentInfo) bool {
	if a.Path != b.Path {
		return a.Path < b.Path
	}
	if a.Line != b.Line {
		return a.Line < b.Line
	}
	if a.PatchSet != b.PatchSet {
		return a.PatchSet < b.PatchSet
	}
	if a.Updated != b.Updated {
		return a.Updated < b.Updated
	}
	return a.ID < b.ID
}

func groupCommentItemsIntoThreads(items []CommentWithContext) [][]CommentWithContext {
	byID := make(map[string]int, len(items))
	for i, item := range items {
		if id := item.Comment.ID; id != "" {
			if _, exists := byID[id]; !exists {
				byID[id] = i
			}
		}
	}

	children := make(map[int][]int)
	var rootIdxs []int
	for i, item := range items {
		if replyTo := item.Comment.InReplyTo; replyTo != "" {
			if pIdx, exists := byID[replyTo]; exists && pIdx != i {
				children[pIdx] = append(children[pIdx], i)
				continue
			}
		}
		rootIdxs = append(rootIdxs, i)
	}

	type threadedNode struct {
		idx   int
		depth int
	}
	visited := make([]bool, len(items))
	var collect func(idx, depth int, out *[]threadedNode)
	collect = func(idx, depth int, out *[]threadedNode) {
		if visited[idx] {
			return
		}
		visited[idx] = true
		*out = append(*out, threadedNode{idx: idx, depth: depth})
		for _, childIdx := range children[idx] {
			collect(childIdx, depth+1, out)
		}
	}

	buildThread := func(nodes []threadedNode) []CommentWithContext {
		sort.SliceStable(nodes, func(i, j int) bool {
			a, b := nodes[i], nodes[j]
			if (a.depth == 0) != (b.depth == 0) {
				return a.depth == 0
			}
			ca, cb := items[a.idx].Comment, items[b.idx].Comment
			if ca.Updated != cb.Updated {
				return ca.Updated < cb.Updated
			}
			if a.depth != b.depth {
				return a.depth < b.depth
			}
			if ca.PatchSet != cb.PatchSet {
				return ca.PatchSet < cb.PatchSet
			}
			return ca.ID < cb.ID
		})
		thread := make([]CommentWithContext, len(nodes))
		for i, n := range nodes {
			thread[i] = items[n.idx]
		}
		return thread
	}

	var threads [][]CommentWithContext
	for _, rIdx := range rootIdxs {
		var nodes []threadedNode
		collect(rIdx, 0, &nodes)
		if len(nodes) > 0 {
			threads = append(threads, buildThread(nodes))
		}
	}
	for i := range items {
		if visited[i] {
			continue
		}
		var nodes []threadedNode
		collect(i, 0, &nodes)
		if len(nodes) > 0 {
			threads = append(threads, buildThread(nodes))
		}
	}

	sort.SliceStable(threads, func(i, j int) bool {
		return commentLessByLocation(threads[i][0].Comment, threads[j][0].Comment)
	})
	return threads
}

func isThreadUnresolved(thread []CommentWithContext) bool {
	for i := len(thread) - 1; i >= 0; i-- {
		if thread[i].ThreadUnresolved != nil {
			return *thread[i].ThreadUnresolved
		}
	}
	latest := thread[len(thread)-1].Comment
	return latest.Unresolved != nil && *latest.Unresolved
}

func sameCommentLocation(a, b gerrit.CommentInfo) bool {
	if a.Path != b.Path || a.Line != b.Line || a.Side != b.Side {
		return false
	}
	if a.Line > 0 {
		return true
	}
	if (a.Range == nil) != (b.Range == nil) {
		return false
	}
	if a.Range != nil && (a.Range.StartLine != b.Range.StartLine || a.Range.EndLine != b.Range.EndLine) {
		return false
	}
	return true
}

func writeDiffContextPretty(b *strings.Builder, s Styler, ctx *gerrit.DiffContext, indent string) {
	if !ctx.HasContent() {
		return
	}
	fmt.Fprintf(b, "%s%s\n", indent, s.Dim("───────────────────"))
	for _, l := range ctx.Before {
		fmt.Fprintf(b, "%s%s\n", indent, s.Dim("  "+l))
	}
	if ctx.Line != "" {
		fmt.Fprintf(b, "%s%s\n", indent, s.Green("> "+ctx.Line))
	}
	for _, l := range ctx.After {
		fmt.Fprintf(b, "%s%s\n", indent, s.Dim("  "+l))
	}
	fmt.Fprintf(b, "%s%s\n", indent, s.Dim("───────────────────"))
}

// FormatCommentsPretty formats comments grouped into threads under each file
// path, with patch_set, comment ID, thread resolution state, and diff context.
func FormatCommentsPretty(s Styler, items []CommentWithContext) string {
	if len(items) == 0 {
		return "No comments found on this change"
	}
	var b strings.Builder
	plural := "s"
	if len(items) == 1 {
		plural = ""
	}
	fmt.Fprintf(&b, "Found %d comment%s:\n", len(items), plural)

	threads := groupCommentItemsIntoThreads(items)
	currentPath := ""
	for _, thread := range threads {
		root := thread[0]
		if root.Comment.Path != currentPath {
			currentPath = root.Comment.Path
			fmt.Fprintf(&b, "\n%s\n", s.Blue("═══ "+DisplayPath(currentPath)+" ═══"))
		}

		unresolved := isThreadUnresolved(thread)
		for idx, item := range thread {
			isReply := idx > 0
			c := item.Comment

			author := "Unknown"
			if c.Author != nil {
				author = c.Author.Label()
			}
			var meta []string
			meta = append(meta, author)
			if c.PatchSet > 0 {
				meta = append(meta, fmt.Sprintf("PS%d", c.PatchSet))
			}
			if c.Updated != "" {
				meta = append(meta, FormatDate(c.Updated))
			}
			if c.ID != "" {
				meta = append(meta, "id:"+c.ID)
			}
			if c.InReplyTo != "" {
				meta = append(meta, "reply-to:"+c.InReplyTo)
			}

			if isReply {
				fmt.Fprintf(&b, "  ↳ %s\n", s.Dim(strings.Join(meta, " • ")))
			} else {
				statusPrefix := ""
				if unresolved {
					statusPrefix = s.Yellow("[UNRESOLVED]") + " "
				} else if c.Unresolved != nil && *c.Unresolved {
					statusPrefix = s.Dim("[RESOLVED]") + " "
				}
				fmt.Fprintf(&b, "\n%s%s\n", statusPrefix, s.Dim(strings.Join(meta, " • ")))
			}

			if !isReply || !sameCommentLocation(c, root.Comment) {
				lineIndent := ""
				if isReply {
					lineIndent = "  "
				}
				if c.Line > 0 {
					sideSuffix := ""
					if c.Side != "" {
						sideSuffix = " (" + c.Side + ")"
					}
					fmt.Fprintf(&b, "%s%s\n", lineIndent, s.Dim(fmt.Sprintf("Line %d%s:", c.Line, sideSuffix)))
					writeDiffContextPretty(&b, s, item.Context, lineIndent)
				} else if c.Range != nil {
					sideSuffix := ""
					if c.Side != "" {
						sideSuffix = " (" + c.Side + ")"
					}
					fmt.Fprintf(&b, "%s%s\n", lineIndent, s.Dim(fmt.Sprintf("Lines %d-%d%s:", c.Range.StartLine, c.Range.EndLine, sideSuffix)))
					writeDiffContextPretty(&b, s, item.Context, lineIndent)
				}
			}

			msgIndent := "  "
			if isReply {
				msgIndent = "    "
			}
			for _, line := range strings.Split(c.Message, "\n") {
				fmt.Fprintf(&b, "%s%s\n", msgIndent, line)
			}
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// FormatCommentsXML formats comments in XML including patch_set and raw Gerrit paths.
func FormatCommentsXML(changeID string, items []CommentWithContext) string {
	var b strings.Builder
	b.WriteString(XMLHeader + "\n")
	b.WriteString("<comments_result>\n")
	fmt.Fprintf(&b, "  <change_id>%s</change_id>\n", EscapeXML(changeID))
	fmt.Fprintf(&b, "  <comment_count>%d</comment_count>\n", len(items))
	b.WriteString("  <comments>\n")
	for _, item := range items {
		c := item.Comment
		b.WriteString("    <comment>\n")
		fmt.Fprintf(&b, "      <id>%s</id>\n", EscapeXML(c.ID))
		if c.Path != "" {
			fmt.Fprintf(&b, "      <path>%s</path>\n", CDATA(c.Path))
		}
		if c.PatchSet > 0 {
			fmt.Fprintf(&b, "      <patch_set>%d</patch_set>\n", c.PatchSet)
		}
		if c.Side != "" {
			fmt.Fprintf(&b, "      <side>%s</side>\n", EscapeXML(c.Side))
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
		if c.Author != nil {
			b.WriteString("      <author>\n")
			if c.Author.Name != "" {
				fmt.Fprintf(&b, "        <name>%s</name>\n", CDATA(c.Author.Name))
			}
			if c.Author.Email != "" {
				fmt.Fprintf(&b, "        <email>%s</email>\n", EscapeXML(c.Author.Email))
			}
			if c.Author.AccountID != 0 {
				fmt.Fprintf(&b, "        <account_id>%d</account_id>\n", c.Author.AccountID)
			}
			b.WriteString("      </author>\n")
		}
		if c.Updated != "" {
			fmt.Fprintf(&b, "      <updated>%s</updated>\n", EscapeXML(c.Updated))
		}
		if c.Unresolved != nil {
			fmt.Fprintf(&b, "      <unresolved>%t</unresolved>\n", *c.Unresolved)
		}
		if c.InReplyTo != "" {
			fmt.Fprintf(&b, "      <in_reply_to>%s</in_reply_to>\n", EscapeXML(c.InReplyTo))
		}
		if c.Tag != "" {
			fmt.Fprintf(&b, "      <tag>%s</tag>\n", EscapeXML(c.Tag))
		}
		fmt.Fprintf(&b, "      <message>%s</message>\n", CDATA(c.Message))
		if item.Context.HasContent() {
			b.WriteString("      <diff_context>\n")
			if len(item.Context.Before) > 0 {
				b.WriteString("        <before>\n")
				for _, l := range item.Context.Before {
					fmt.Fprintf(&b, "          <line>%s</line>\n", CDATA(l))
				}
				b.WriteString("        </before>\n")
			}
			if item.Context.Line != "" {
				fmt.Fprintf(&b, "        <target_line>%s</target_line>\n", CDATA(item.Context.Line))
			}
			if len(item.Context.After) > 0 {
				b.WriteString("        <after>\n")
				for _, l := range item.Context.After {
					fmt.Fprintf(&b, "          <line>%s</line>\n", CDATA(l))
				}
				b.WriteString("        </after>\n")
			}
			b.WriteString("      </diff_context>\n")
		}
		b.WriteString("    </comment>\n")
	}
	b.WriteString("  </comments>\n")
	b.WriteString("</comments_result>")
	return b.String()
}

// StatusIndicators returns compact status symbols for a change in search results.
func StatusIndicators(ch gerrit.ChangeInfo) []string {
	var indicators []string
	hasApproved := false
	if cr := ch.Labels["Code-Review"]; cr != nil {
		if score, ok := cr.Score(); ok {
			switch {
			case score >= 2:
				indicators = append(indicators, "✓")
				hasApproved = true
			case score <= -2:
				indicators = append(indicators, "✗")
			case score == 1:
				indicators = append(indicators, "↑")
			case score == -1:
				indicators = append(indicators, "↓")
			}
		}
	}
	if v := ch.Labels["Verified"]; v != nil {
		if score, ok := v.Score(); ok {
			if score > 0 && !hasApproved {
				indicators = append(indicators, "✓")
			} else if score < 0 {
				indicators = append(indicators, "✗")
			}
		}
	}
	return indicators
}
