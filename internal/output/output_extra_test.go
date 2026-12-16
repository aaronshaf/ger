package output

import (
	"bytes"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/aaronshaf/ger/internal/gerrit"
)

type unwrapWriter struct {
	inner io.Writer
}

func (u unwrapWriter) Write(p []byte) (int, error) { return u.inner.Write(p) }
func (u unwrapWriter) Unwrap() io.Writer           { return u.inner }

func TestNewStylerAndTerminal(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	if s := NewStyler(os.Stdout); s.Enabled {
		t.Error("NO_COLOR should disable styler")
	}
	t.Setenv("NO_COLOR", "")
	var buf bytes.Buffer
	if IsTerminal(&buf) {
		t.Error("bytes.Buffer should not be terminal")
	}
	wrapped := unwrapWriter{inner: &buf}
	if IsTerminal(wrapped) {
		t.Error("unwrap to non-terminal should be false")
	}
	disabled := Styler{}
	for _, fn := range []func(string) string{
		disabled.Red, disabled.Green, disabled.Yellow, disabled.Blue,
		disabled.Magenta, disabled.Cyan, disabled.Gray, disabled.Bold,
		disabled.Dim, disabled.BoldGreen, disabled.BoldRed, disabled.BoldCyan,
		disabled.BoldBlue, disabled.BoldYellow,
	} {
		if fn("x") != "x" {
			t.Error("disabled styler should pass through")
		}
	}
	enabled := Styler{Enabled: true}
	if enabled.Red("x") == "x" || !strings.Contains(enabled.Red("x"), "\x1b[31m") {
		t.Error("enabled red should add ANSI")
	}
	if StripANSI(enabled.BoldGreen("hi")) != "hi" {
		t.Error("StripANSI")
	}
}

func TestParseGerritTimeAndFormatDate(t *testing.T) {
	if _, ok := ParseGerritTime(""); ok {
		t.Error("empty time should not parse")
	}
	ts := "2024-06-15 14:30:00.123456789"
	tm, ok := ParseGerritTime(ts)
	if !ok || tm.UTC().Hour() != 14 {
		t.Fatalf("parse: %v %v", tm, ok)
	}
	nowStr := time.Now().UTC().Format("2006-01-02 15:04:05")
	if !strings.Contains(FormatDate(nowStr), ":") {
		t.Errorf("today format: %s", FormatDate(nowStr))
	}
	sameYear := time.Now().UTC().Add(-48 * time.Hour).Format("2006-01-02 15:04:05")
	fd := FormatDate(sameYear)
	if fd == sameYear {
		t.Errorf("same year should format: %s", fd)
	}
	old := "2019-03-01 10:00:00"
	if !strings.Contains(FormatDate(old), "2019") {
		t.Errorf("old year: %s", FormatDate(old))
	}
	if FormatDate("not-a-date") != "not-a-date" {
		t.Error("unparseable passthrough")
	}
}

func TestTimeAgo(t *testing.T) {
	future := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
	if TimeAgo(future) != "0m ago" {
		t.Errorf("future: %q", TimeAgo(future))
	}
	past30m := time.Now().UTC().Add(-30 * time.Minute).Format("2006-01-02 15:04:05")
	if !strings.HasSuffix(TimeAgo(past30m), "m ago") {
		t.Errorf("minutes: %q", TimeAgo(past30m))
	}
	past5h := time.Now().UTC().Add(-5 * time.Hour).Format("2006-01-02 15:04:05")
	if !strings.HasSuffix(TimeAgo(past5h), "h ago") {
		t.Errorf("hours: %q", TimeAgo(past5h))
	}
	past3d := time.Now().UTC().Add(-72 * time.Hour).Format("2006-01-02 15:04:05")
	if !strings.HasSuffix(TimeAgo(past3d), "d ago") {
		t.Errorf("days: %q", TimeAgo(past3d))
	}
	past10d := time.Now().UTC().Add(-10 * 24 * time.Hour).Format("2006-01-02 15:04:05")
	if !strings.HasSuffix(TimeAgo(past10d), "d ago") {
		t.Errorf("days2: %q", TimeAgo(past10d))
	}
	past20d := time.Now().UTC().Add(-20 * 24 * time.Hour).Format("2006-01-02 15:04:05")
	if !strings.HasSuffix(TimeAgo(past20d), "w ago") {
		t.Errorf("weeks: %q", TimeAgo(past20d))
	}
	if TimeAgo("garbage") != "" {
		t.Error("bad time empty")
	}
	old := "2010-01-15 00:00:00"
	ago := TimeAgo(old)
	if ago != "2010-01-15" && !strings.Contains(ago, "2010") {
		t.Errorf("very old: %q", ago)
	}
}

func TestPadRightAndTruncate(t *testing.T) {
	s := Styler{Enabled: true}.Red("ab")
	padded := PadRight(s, 5)
	if len(StripANSI(padded)) < 5 {
		t.Errorf("pad: %q", padded)
	}
	if Truncate("hello", 10) != "hello" {
		t.Error("no truncate")
	}
	if Truncate("hello", 3) != "he…" {
		t.Errorf("truncate: %q", Truncate("hello", 3))
	}
	if Truncate("xy", 1) != "…" {
		t.Errorf("truncate 1: %q", Truncate("xy", 1))
	}
}

func TestFormatDiffPrettyAndFiles(t *testing.T) {
	s := Styler{Enabled: false}
	empty := FormatDiffPretty(s, "")
	if !strings.Contains(empty, "No diff content") {
		t.Errorf("empty diff: %s", empty)
	}
	diff := strings.Join([]string{
		"diff --git a/f b/f",
		"--- a/f",
		"+++ b/f",
		"@@ -1 +1 @@",
		"-old",
		"+new",
		" ctx",
	}, "\n")
	pretty := FormatDiffPretty(s, diff)
	for _, sub := range []string{"Changes summary", "+1", "-1", "ctx"} {
		if !strings.Contains(pretty, sub) {
			t.Errorf("missing %q in:\n%s", sub, pretty)
		}
	}
	if FormatFilesList(s, nil) != "No files changed" {
		t.Error("empty files")
	}
	files := FormatFilesList(s, []string{"a.go", "b.go"})
	if !strings.Contains(files, "2") || !strings.Contains(files, "a.go") {
		t.Errorf("files list: %s", files)
	}
}

func TestFormatCommentsPrettyAndXMLExtra(t *testing.T) {
	s := Styler{Enabled: false}
	tr, fa := true, false
	ctx := &gerrit.DiffContext{Before: []string{"a"}, Line: "target", After: []string{"b"}}
	items := []CommentWithContext{
		{
			Comment: gerrit.CommentInfo{
				ID: "root", Path: "f.go", Line: 10, PatchSet: 1, Message: "fix",
				Author: &gerrit.AccountInfo{Name: "Alice"}, Updated: "2026-01-01 10:00:00",
				Unresolved: &tr, Side: "REVISION",
			},
			Context: ctx,
		},
		{
			Comment: gerrit.CommentInfo{
				ID: "reply", Path: "f.go", Line: 10, PatchSet: 2, Message: "done",
				InReplyTo: "root", Updated: "2026-01-02 10:00:00", Unresolved: &fa,
			},
		},
	}
	pretty := FormatCommentsPretty(s, items)
	for _, sub := range []string{"[RESOLVED]", "target", "reply-to:root", "↳"} {
		if !strings.Contains(pretty, sub) {
			t.Errorf("pretty missing %q:\n%s", sub, pretty)
		}
	}
	sc, ec := 1, 5
	rangeItems := []CommentWithContext{{
		Comment: gerrit.CommentInfo{
			ID: "r", Path: "g.go", PatchSet: 1, Message: "range",
			Range: &gerrit.CommentRange{StartLine: 2, EndLine: 4, StartCharacter: &sc, EndCharacter: &ec},
		},
	}}
	if !strings.Contains(FormatCommentsPretty(s, rangeItems), "Lines 2-4") {
		t.Error("range comment")
	}

	xml := FormatCommentsXML("12345", items)
	if !strings.Contains(xml, "diff_context") || !strings.Contains(xml, "Alice") {
		t.Errorf("xml missing fields:\n%s", xml)
	}
	tagged := []CommentWithContext{{Comment: gerrit.CommentInfo{ID: "t", Message: "m", Tag: "jenkins"}}}
	tx := FormatCommentsXML("1", tagged)
	if !strings.Contains(tx, "<tag>jenkins</tag>") {
		t.Errorf("tag xml: %s", tx)
	}
}

func TestStatusIndicators(t *testing.T) {
	cases := []struct {
		labels   map[string]*gerrit.LabelInfo
		wantSubs []string
	}{
		{map[string]*gerrit.LabelInfo{"Code-Review": {All: []gerrit.ApprovalInfo{{Value: 2}}}}, []string{"✓"}},
		{map[string]*gerrit.LabelInfo{"Code-Review": {All: []gerrit.ApprovalInfo{{Value: -2}}}}, []string{"✗"}},
		{map[string]*gerrit.LabelInfo{"Code-Review": {All: []gerrit.ApprovalInfo{{Value: 1}}}}, []string{"↑"}},
		{map[string]*gerrit.LabelInfo{"Code-Review": {All: []gerrit.ApprovalInfo{{Value: -1}}}}, []string{"↓"}},
		{map[string]*gerrit.LabelInfo{"Verified": {All: []gerrit.ApprovalInfo{{Value: 1}}}}, []string{"✓"}},
		{map[string]*gerrit.LabelInfo{"Verified": {All: []gerrit.ApprovalInfo{{Value: -1}}}}, []string{"✗"}},
	}
	for _, tc := range cases {
		ind := StatusIndicators(gerrit.ChangeInfo{Labels: tc.labels})
		for _, w := range tc.wantSubs {
			found := false
			for _, i := range ind {
				if i == w {
					found = true
				}
			}
			if !found {
				t.Errorf("labels %+v indicators %v want contains %q", tc.labels, ind, w)
			}
		}
	}
}

func TestFormatDiffSummaryAndDisplayPath(t *testing.T) {
	s := Styler{Enabled: true}
	sum := FormatDiffSummary(s, DiffStats{Files: 2, Additions: 3, Deletions: 1})
	if !strings.Contains(sum, "2 files") || !strings.Contains(sum, "+3") || !strings.Contains(sum, "-1") {
		t.Errorf("summary: %s", sum)
	}
	empty := FormatDiffSummary(Styler{Enabled: false}, DiffStats{})
	if !strings.Contains(empty, "No changes detected") {
		t.Errorf("empty stats: %q", empty)
	}
	if DisplayPath("/MERGE_LIST") == "" || DisplayPath("x.go") != "x.go" {
		t.Error("DisplayPath")
	}
}

func TestFormatCommentsPrettyEmpty(t *testing.T) {
	if FormatCommentsPretty(Styler{}, nil) != "No comments found on this change" {
		t.Error("empty comments pretty")
	}
}

func TestFormatCommentsUnresolvedThread(t *testing.T) {
	tr := true
	items := []CommentWithContext{
		{Comment: gerrit.CommentInfo{ID: "r", Path: "h.go", Message: "open", Unresolved: &tr}, ThreadUnresolved: &tr},
		{Comment: gerrit.CommentInfo{ID: "c", Path: "h.go", Message: "reply", InReplyTo: "r"}},
	}
	out := FormatCommentsPretty(Styler{Enabled: false}, items)
	if !strings.Contains(out, "UNRESOLVED") {
		t.Errorf("expected unresolved thread:\n%s", out)
	}
}

func TestPadRightNoPadWhenWide(t *testing.T) {
	long := strings.Repeat("w", 20)
	if PadRight(long, 5) != long {
		t.Error("should not pad when already wide")
	}
}

func TestSanitizeInvalidUTF8(t *testing.T) {
	s := SanitizeXML(string([]byte{0xff, 0xfe, 'a'}))
	if !strings.Contains(s, "a") {
		t.Errorf("sanitized: %q", s)
	}
}

func TestJSONMarshalErrorPath(t *testing.T) {
	out := JSON(make(chan int))
	if !strings.Contains(out, `"status":"error"`) {
		t.Errorf("json error fallback: %s", out)
	}
}

func TestFormatDiffPrettyEnabled(t *testing.T) {
	out := FormatDiffPretty(Styler{Enabled: true}, "--- a\n+++ b\n+line\n")
	if StripANSI(out) == out {
		t.Error("expected ANSI in enabled diff pretty")
	}
}

func TestDisplayPathAllMagic(t *testing.T) {
	if !strings.Contains(DisplayPath("/PATCHSET_LEVEL"), "Patchset") {
		t.Error("patchset level path")
	}
}

func TestJSONErrorHelpers(t *testing.T) {
	j := JSON(map[string]int{"a": 1})
	if !strings.Contains(j, `"a": 1`) || strings.Contains(j, "\\u003c") {
		t.Errorf("JSON: %s", j)
	}
	ej := ErrorJSON("oops")
	if !strings.Contains(ej, `"status": "error"`) {
		t.Errorf("ErrorJSON: %s", ej)
	}
	ex := ErrorXML("result", "fail <script>")
	if !strings.Contains(ex, "<result>") || !strings.Contains(ex, "CDATA") {
		t.Errorf("ErrorXML: %s", ex)
	}
	if strings.Contains(SanitizeXML("a\x00b\x1f"), "\x00") {
		t.Error("control char")
	}
	if !strings.Contains(SanitizeXML("]]>"), "]]>") {
		t.Error("SanitizeXML should not split CDATA; CDATA() handles splitting")
	}
	cdata := CDATA("end ]]> here")
	if strings.Contains(cdata, "]]>") && !strings.Contains(cdata, "]]]]>") {
		t.Errorf("CDATA split: %s", cdata)
	}
}
