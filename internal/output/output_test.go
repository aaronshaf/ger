package output

import (
	"strings"
	"testing"

	"github.com/aaronshaf/ger/internal/gerrit"
)

func TestXMLSanitizationAndCDATA(t *testing.T) {
	got := CDATA("hello ]]> \x1b[31mred\x1b[0m \x00 world")
	if strings.Contains(got, "\x00") || strings.Contains(got, "\x1b") {
		t.Errorf("control/ANSI chars leaked into CDATA: %q", got)
	}
	if !strings.Contains(got, "]]]]><![CDATA[>") {
		t.Errorf("CDATA end sequence not split: %q", got)
	}
	esc := EscapeXML(`a & b < c > d "e" 'f'`)
	if esc != "a &amp; b &lt; c &gt; d &quot;e&quot; &apos;f&apos;" {
		t.Errorf("EscapeXML mismatch: %q", esc)
	}
}

func TestFormatCommentsIncludesPatchSet(t *testing.T) {
	tr := true
	items := []CommentWithContext{
		{
			Comment: gerrit.CommentInfo{
				ID:         "cid1",
				Path:       "/COMMIT_MSG",
				PatchSet:   2,
				Line:       3,
				Message:    "Check subject",
				Author:     &gerrit.AccountInfo{Name: "Alice", Email: "alice@example.com"},
				Updated:    "2026-01-10 10:00:00.000000000",
				Unresolved: &tr,
			},
		},
	}

	pretty := FormatCommentsPretty(Styler{}, items)
	if !strings.Contains(pretty, "PS2") || !strings.Contains(pretty, "/COMMIT_MSG") || !strings.Contains(pretty, "id:cid1") {
		t.Errorf("pretty output missing patchset/path/id:\n%s", pretty)
	}

	xml := FormatCommentsXML("12345", items)
	if !strings.Contains(xml, "<patch_set>2</patch_set>") || !strings.Contains(xml, "<path><![CDATA[/COMMIT_MSG]]></path>") {
		t.Errorf("xml output missing patch_set or raw path:\n%s", xml)
	}
}
