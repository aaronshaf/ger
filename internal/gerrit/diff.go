package gerrit

import (
	"fmt"
	"strings"
)

// DiffContext holds lines surrounding a commented line in a file diff.
type DiffContext struct {
	Before []string `json:"before,omitempty"`
	Line   string   `json:"line,omitempty"`
	After  []string `json:"after,omitempty"`
}

// HasContent reports whether any context lines were extracted.
func (d *DiffContext) HasContent() bool {
	return d != nil && (len(d.Before) > 0 || d.Line != "" || len(d.After) > 0)
}

// ExtractDiffContext extracts contextLines before and after targetLine from a
// Gerrit FileDiffContent response. When side == "PARENT", it tracks old-file
// line numbers (AB + A); otherwise it tracks new-file line numbers (AB + B).
func ExtractDiffContext(diff *FileDiffContent, targetLine int, side string, contextLines int) *DiffContext {
	if diff == nil || targetLine <= 0 {
		return nil
	}
	if contextLines <= 0 {
		contextLines = 2
	}

	type numberedLine struct {
		line string
		num  int
	}
	var collected []numberedLine
	currentLine := 1
	isParent := side == "PARENT"

	for _, section := range diff.Content {
		for _, l := range section.AB {
			collected = append(collected, numberedLine{line: l, num: currentLine})
			currentLine++
		}
		if isParent {
			for _, l := range section.A {
				collected = append(collected, numberedLine{line: l, num: currentLine})
				currentLine++
			}
		} else {
			for _, l := range section.B {
				collected = append(collected, numberedLine{line: l, num: currentLine})
				currentLine++
			}
		}
		if section.Skip > 0 {
			if currentLine <= targetLine && targetLine < currentLine+section.Skip {
				return nil
			}
			currentLine += section.Skip
		}
	}

	targetIdx := -1
	for i, item := range collected {
		if item.num == targetLine {
			targetIdx = i
			break
		}
	}
	if targetIdx == -1 {
		return nil
	}

	ctx := &DiffContext{
		Line: collected[targetIdx].line,
	}
	start := max(0, targetIdx-contextLines)
	for i := start; i < targetIdx; i++ {
		ctx.Before = append(ctx.Before, collected[i].line)
	}
	end := min(len(collected), targetIdx+contextLines+1)
	for i := targetIdx + 1; i < end; i++ {
		ctx.After = append(ctx.After, collected[i].line)
	}
	return ctx
}

// ConvertToUnifiedDiff formats a Gerrit FileDiffContent as a unified diff string
// with proper @@ hunk headers and 3-line context around changed sections.
func ConvertToUnifiedDiff(diff *FileDiffContent, filePath string) string {
	if diff == nil {
		return ""
	}
	var lines []string
	if len(diff.DiffHeader) > 0 {
		lines = append(lines, diff.DiffHeader...)
	} else {
		oldName := "a/" + filePath
		newName := "b/" + filePath
		if diff.ChangeType == "ADDED" {
			oldName = "/dev/null"
		} else if diff.ChangeType == "DELETED" {
			newName = "/dev/null"
		}
		lines = append(lines, fmt.Sprintf("diff --git a/%s b/%s", filePath, filePath))
		lines = append(lines, "--- "+oldName, "+++ "+newName)
	}
	if diff.Binary {
		lines = append(lines, fmt.Sprintf("Binary files a/%s and b/%s differ", filePath, filePath))
		return strings.Join(lines, "\n")
	}

	const ctxLines = 3
	type hunk struct {
		oldStart int
		oldCount int
		newStart int
		newCount int
		body     []string
	}

	oldLine, newLine := 1, 1
	var hunks []hunk
	var cur *hunk

	flush := func() {
		if cur != nil {
			hunks = append(hunks, *cur)
			cur = nil
		}
	}

	hasChanges := false
	for _, s := range diff.Content {
		if len(s.A) > 0 || len(s.B) > 0 {
			hasChanges = true
			break
		}
	}

	// If there are no change sections (e.g. context-only mock diff), emit all AB
	// lines cleanly under a single hunk so callers still see the file content.
	if !hasChanges {
		var body []string
		for _, section := range diff.Content {
			for _, l := range section.AB {
				body = append(body, " "+l)
			}
			if section.Skip > 0 {
				oldLine += section.Skip
				newLine += section.Skip
			}
		}
		if len(body) > 0 {
			lines = append(lines, fmt.Sprintf("@@ -1,%d +1,%d @@", len(body), len(body)))
			lines = append(lines, body...)
		}
		return strings.Join(lines, "\n")
	}

	for i, section := range diff.Content {
		if section.Skip > 0 {
			flush()
			oldLine += section.Skip
			newLine += section.Skip
			continue
		}
		if len(section.AB) > 0 {
			n := len(section.AB)
			hasPrevChange := cur != nil
			hasNextChange := false
			for j := i + 1; j < len(diff.Content); j++ {
				if diff.Content[j].Skip > 0 {
					break
				}
				if len(diff.Content[j].A) > 0 || len(diff.Content[j].B) > 0 {
					hasNextChange = true
					break
				}
			}

			switch {
			case hasPrevChange && hasNextChange && n <= ctxLines*2:
				// Small bridge between two changes: keep in same hunk.
				for _, l := range section.AB {
					cur.body = append(cur.body, " "+l)
					cur.oldCount++
					cur.newCount++
				}
			case hasPrevChange:
				// Trailing context for current hunk.
				trail := min(n, ctxLines)
				for _, l := range section.AB[:trail] {
					cur.body = append(cur.body, " "+l)
					cur.oldCount++
					cur.newCount++
				}
				flush()
				if hasNextChange {
					leadStart := max(trail, n-ctxLines)
					cur = &hunk{
						oldStart: oldLine + leadStart,
						newStart: newLine + leadStart,
					}
					for _, l := range section.AB[leadStart:] {
						cur.body = append(cur.body, " "+l)
						cur.oldCount++
						cur.newCount++
					}
				}
			case hasNextChange:
				leadStart := max(0, n-ctxLines)
				cur = &hunk{
					oldStart: oldLine + leadStart,
					newStart: newLine + leadStart,
				}
				for _, l := range section.AB[leadStart:] {
					cur.body = append(cur.body, " "+l)
					cur.oldCount++
					cur.newCount++
				}
			}
			oldLine += n
			newLine += n
		}
		if len(section.A) > 0 || len(section.B) > 0 {
			if cur == nil {
				cur = &hunk{oldStart: oldLine, newStart: newLine}
			}
			for _, l := range section.A {
				cur.body = append(cur.body, "-"+l)
				cur.oldCount++
				oldLine++
			}
			for _, l := range section.B {
				cur.body = append(cur.body, "+"+l)
				cur.newCount++
				newLine++
			}
		}
	}
	flush()

	for _, h := range hunks {
		lines = append(lines, fmt.Sprintf("@@ -%d,%d +%d,%d @@", h.oldStart, h.oldCount, h.newStart, h.newCount))
		lines = append(lines, h.body...)
	}
	return strings.Join(lines, "\n")
}

// FilterMeaningfulMessages drops empty messages and noisy auto-generated Gerrit tags.
func FilterMeaningfulMessages(messages []MessageInfo) []MessageInfo {
	out := make([]MessageInfo, 0, len(messages))
	for _, msg := range messages {
		if strings.TrimSpace(msg.Message) == "" {
			continue
		}
		if msg.Tag == "autogenerated:gerrit:newPatchSet" || msg.Tag == "autogenerated:gerrit:merged" {
			continue
		}
		out = append(out, msg)
	}
	return out
}

// IsMagicFile reports whether path is one of Gerrit's special virtual files.
func IsMagicFile(path string) bool {
	return path == "/COMMIT_MSG" || path == "/MERGE_LIST" || path == "/PATCHSET_LEVEL"
}
