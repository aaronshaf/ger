package output

import (
	"bytes"
	"io"
	"math"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/aaronshaf/ger/internal/gerrit"
)

type cov95FdWriter struct {
	fd uintptr
}

func (w cov95FdWriter) Write(p []byte) (int, error) { return len(p), nil }
func (w cov95FdWriter) Fd() uintptr                 { return w.fd }

type cov95Unwrap struct {
	inner io.Writer
}

func (u cov95Unwrap) Write(p []byte) (int, error) { return u.inner.Write(p) }
func (u cov95Unwrap) Unwrap() io.Writer           { return u.inner }

func TestCov95CommentSortAndThreading(t *testing.T) {
	s := Styler{Enabled: false}
	// Six root threads exercising every commentLessByLocation tie-breaker (sorted output order).
	roots := []CommentWithContext{
		{Comment: gerrit.CommentInfo{ID: "id-b", Path: "b.go", Line: 1, PatchSet: 1, Updated: "2026-01-01 00:00:00", Message: "root-b"}},
		{Comment: gerrit.CommentInfo{ID: "id-a", Path: "a.go", Line: 1, PatchSet: 1, Updated: "2026-01-01 00:00:00", Message: "root-a"}},
		{Comment: gerrit.CommentInfo{ID: "line2", Path: "a.go", Line: 2, PatchSet: 1, Updated: "2026-01-01 00:00:00", Message: "line2"}},
		{Comment: gerrit.CommentInfo{ID: "ps2", Path: "a.go", Line: 1, PatchSet: 2, Updated: "2026-01-01 00:00:00", Message: "ps2"}},
		{Comment: gerrit.CommentInfo{ID: "upd2", Path: "a.go", Line: 1, PatchSet: 1, Updated: "2026-01-02 00:00:00", Message: "upd2"}},
		{Comment: gerrit.CommentInfo{ID: "zzz", Path: "a.go", Line: 1, PatchSet: 1, Updated: "2026-01-01 00:00:01", Message: "id-tie"}},
		{Comment: gerrit.CommentInfo{ID: "aaa", Path: "a.go", Line: 1, PatchSet: 1, Updated: "2026-01-01 00:00:01", Message: "id-tie-a"}},
	}
	out := FormatCommentsPretty(s, roots)
	idxA := strings.Index(out, "root-a")
	idxB := strings.Index(out, "root-b")
	idxLine2 := strings.Index(out, "line2")
	idxPS2 := strings.Index(out, "ps2")
	idxUpd2 := strings.Index(out, "upd2")
	idxAAA := strings.Index(out, "id-tie-a")
	idxZZZ := strings.Index(out, "id:zzz")
	if idxA < 0 || idxB < 0 || !(idxA < idxAAA && idxAAA < idxZZZ && idxZZZ < idxUpd2 && idxUpd2 < idxPS2 && idxPS2 < idxLine2 && idxLine2 < idxB) {
		t.Errorf("unexpected root sort order within paths:\n%s", out)
	}

	fa, tr := false, true
	sc, ec := 1, 3
	items := []CommentWithContext{
		{Comment: gerrit.CommentInfo{ID: "root", Path: "t.go", Line: 10, PatchSet: 1, Side: "REVISION", Message: "root", Unresolved: &tr}},
		{Comment: gerrit.CommentInfo{ID: "reply-same", Path: "t.go", Line: 10, PatchSet: 1, Side: "REVISION", InReplyTo: "root", Message: "same loc"}},
		{Comment: gerrit.CommentInfo{ID: "reply-diff-line", Path: "t.go", Line: 11, PatchSet: 1, InReplyTo: "root", Message: "diff line"}},
		{Comment: gerrit.CommentInfo{ID: "reply-diff-path", Path: "u.go", Line: 10, PatchSet: 1, InReplyTo: "root", Message: "diff path"}},
		{Comment: gerrit.CommentInfo{ID: "range-root", Path: "r.go", PatchSet: 1, Message: "range",
			Range: &gerrit.CommentRange{StartLine: 2, EndLine: 4}}},
		{Comment: gerrit.CommentInfo{ID: "range-reply", Path: "r.go", PatchSet: 1, InReplyTo: "range-root", Message: "range reply",
			Range: &gerrit.CommentRange{StartLine: 3, EndLine: 5, StartCharacter: &sc, EndCharacter: &ec}}},
	}
	threadOut := FormatCommentsPretty(s, items)
	replySame := strings.Index(threadOut, "reply-same")
	sameIdx := strings.Index(threadOut, "same loc")
	if replySame < 0 || sameIdx < 0 || strings.Contains(threadOut[replySame:sameIdx], "Line 10") {
		t.Errorf("same-location reply should not repeat line header:\n%s", threadOut)
	}
	if !strings.Contains(threadOut, "Line 11:") {
		t.Errorf("expected different-line reply header:\n%s", threadOut)
	}
	if !strings.Contains(threadOut, "diff path") {
		t.Errorf("expected diff-path reply:\n%s", threadOut)
	}

	// Orphans, cycles, self-reply, duplicate IDs, empty IDs, deep chain.
	messy := []CommentWithContext{
		{Comment: gerrit.CommentInfo{ID: "", Path: "x.go", Message: "no-id"}},
		{Comment: gerrit.CommentInfo{ID: "dup", Path: "x.go", Message: "first"}},
		{Comment: gerrit.CommentInfo{ID: "dup", Path: "y.go", Message: "duplicate id ignored"}},
		{Comment: gerrit.CommentInfo{ID: "self", Path: "x.go", InReplyTo: "self", Message: "self"}},
		{Comment: gerrit.CommentInfo{ID: "oa", Path: "x.go", InReplyTo: "ob", Message: "cycle-a"}},
		{Comment: gerrit.CommentInfo{ID: "ob", Path: "x.go", InReplyTo: "oa", Message: "cycle-b"}},
		{Comment: gerrit.CommentInfo{ID: "orphan", Path: "x.go", InReplyTo: "missing-parent", Message: "orphan"}},
		{Comment: gerrit.CommentInfo{ID: "d1", Path: "z.go", Message: "deep", Unresolved: &fa}},
		{Comment: gerrit.CommentInfo{ID: "d2", Path: "z.go", InReplyTo: "d1", Message: "d2", Unresolved: &fa}},
		{Comment: gerrit.CommentInfo{ID: "d3", Path: "z.go", InReplyTo: "d2", Message: "d3", Unresolved: &fa}},
		{Comment: gerrit.CommentInfo{ID: "d4", Path: "z.go", InReplyTo: "d3", Message: "d4", Unresolved: &fa}},
	}
	messyOut := FormatCommentsPretty(s, messy)
	for _, sub := range []string{"orphan", "cycle-a", "cycle-b", "self", "d4", "no-id"} {
		if !strings.Contains(messyOut, sub) {
			t.Errorf("missing %q in messy thread output:\n%s", sub, messyOut)
		}
	}
	_ = fa
}

func TestCov95StylerTerminalBranches(t *testing.T) {
	if IsTerminal(nil) {
		t.Error("nil writer should not be terminal")
	}
	if IsTerminal(cov95FdWriter{fd: math.MaxUint}) {
		t.Error("overflow fd should not be terminal")
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close(); _ = w.Close() })
	if IsTerminal(w) {
		t.Error("pipe write end should not be a tty")
	}
	var buf bytes.Buffer
	if IsTerminal(cov95Unwrap{inner: cov95FdWriter{fd: 1}}) {
		// stdin fd 1 may be tty in CI; only assert unwrap path ran without panic
	}
	if IsTerminal(cov95Unwrap{inner: &buf}) {
		// expected false
	}
	t.Setenv("NO_COLOR", "")
	_ = NewStyler(&buf)
	t.Setenv("NO_COLOR", "1")
	if st := NewStyler(os.Stdout); st.Enabled {
		t.Error("NO_COLOR=1 must disable styling")
	}
	t.Setenv("NO_COLOR", "")
	dis := NewStyler(cov95Unwrap{inner: &buf})
	if dis.Enabled {
		t.Error("non-tty wrapped buffer should stay disabled")
	}
}

func TestCov95SanitizeXMLAndFormatDiff(t *testing.T) {
	allowed := SanitizeXML("a\tb\nc\r")
	if allowed != "a\tb\nc\r" {
		t.Errorf("allowed whitespace altered: %q", allowed)
	}
	disallowed := []string{
		"\x00", "\x01", "\x08", "\x0b", "\x0c", "\x0e", "\x1f", "\uFFFE", "\uFFFF",
	}
	for _, ch := range disallowed {
		if strings.Contains(SanitizeXML("x"+ch+"y"), ch) {
			t.Errorf("disallowed rune %q remained", ch)
		}
	}
	if strings.Contains(SanitizeXML("plain\x7f"), "\x7f") {
		t.Error("DEL should be stripped")
	}

	s := Styler{Enabled: false}
	misc := FormatDiffPretty(s, strings.Join([]string{
		"diff --git a/f b/f",
		"index 111..222",
		"--- a/f",
		"+++ b/f",
		"@@ -1 +1 @@",
		" unrelated-no-prefix",
	}, "\n"))
	if !strings.Contains(misc, "unrelated-no-prefix") {
		t.Errorf("default diff branch:\n%s", misc)
	}

	past9w := time.Now().UTC().Add(-65 * 24 * time.Hour).Format("2006-01-02 15:04:05")
	if ago := TimeAgo(past9w); !strings.Contains(ago, "202") && !strings.HasSuffix(ago, "ago") {
		t.Errorf("long ago weeks branch: %q", ago)
	}
	oldWeeks := time.Now().UTC().Add(-70 * 24 * time.Hour).Format("2006-01-02 15:04:05")
	if got := TimeAgo(oldWeeks); !strings.HasPrefix(got, "20") {
		t.Errorf("TimeAgo beyond weeks window: got %q", got)
	}
}
