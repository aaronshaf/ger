package output

import (
	"encoding/xml"
	"io"
	"strings"
	"testing"

	"github.com/aaronshaf/ger/internal/gerrit"
)

func cov100IDs(thread []CommentWithContext) []string {
	ids := make([]string, 0, len(thread))
	for _, item := range thread {
		ids = append(ids, item.Comment.ID)
	}
	return ids
}

func TestTimeAgoCov100OlderThanEightWeeksReturnsDatePrefix(t *testing.T) {
	got := TimeAgo("2000-01-02 10:00:00.000000000")

	if got != "2000-01-02" {
		t.Fatalf("TimeAgo() = %q, want %q", got, "2000-01-02")
	}
}

func TestGroupCommentItemsCov100OrdersRepliesByUpdated(t *testing.T) {
	items := []CommentWithContext{
		{Comment: gerrit.CommentInfo{ID: "root", Path: "a.go", Line: 10, PatchSet: 1, Updated: "2026-01-01 00:00:00.000000000"}},
		{Comment: gerrit.CommentInfo{ID: "r-late", InReplyTo: "root", Path: "a.go", Line: 10, PatchSet: 1, Updated: "2026-01-03 00:00:00.000000000"}},
		{Comment: gerrit.CommentInfo{ID: "r-early", InReplyTo: "root", Path: "a.go", Line: 10, PatchSet: 1, Updated: "2026-01-02 00:00:00.000000000"}},
	}

	threads := groupCommentItemsIntoThreads(items)

	if len(threads) != 1 {
		t.Fatalf("got %d threads, want 1", len(threads))
	}
	want := []string{"root", "r-early", "r-late"}
	if got := cov100IDs(threads[0]); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("thread order = %v, want %v", got, want)
	}
}

func TestGroupCommentItemsCov100TiesOrderByPatchSet(t *testing.T) {
	const ts = "2026-01-02 00:00:00.000000000"
	items := []CommentWithContext{
		{Comment: gerrit.CommentInfo{ID: "root", Path: "a.go", Line: 10, PatchSet: 1, Updated: "2026-01-01 00:00:00.000000000"}},
		{Comment: gerrit.CommentInfo{ID: "r-ps2", InReplyTo: "root", Path: "a.go", Line: 10, PatchSet: 2, Updated: ts}},
		{Comment: gerrit.CommentInfo{ID: "r-ps1", InReplyTo: "root", Path: "a.go", Line: 10, PatchSet: 1, Updated: ts}},
	}

	threads := groupCommentItemsIntoThreads(items)

	if len(threads) != 1 {
		t.Fatalf("got %d threads, want 1", len(threads))
	}
	want := []string{"root", "r-ps1", "r-ps2"}
	if got := cov100IDs(threads[0]); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("thread order = %v, want %v", got, want)
	}
}

func TestSameCommentLocationCov100RangePresenceMismatch(t *testing.T) {
	withRange := gerrit.CommentInfo{Path: "a.go", Range: &gerrit.CommentRange{StartLine: 3, EndLine: 4}}
	withoutRange := gerrit.CommentInfo{Path: "a.go"}

	if sameCommentLocation(withRange, withoutRange) {
		t.Fatal("sameCommentLocation(range, no range) = true, want false")
	}
	if sameCommentLocation(withoutRange, withRange) {
		t.Fatal("sameCommentLocation(no range, range) = true, want false")
	}
	if !sameCommentLocation(withoutRange, gerrit.CommentInfo{Path: "a.go"}) {
		t.Fatal("sameCommentLocation(no range, no range) = false, want true")
	}
}

func TestFormatCommentsPrettyCov100ShowsSideForRange(t *testing.T) {
	items := []CommentWithContext{
		{Comment: gerrit.CommentInfo{
			ID:      "c1",
			Path:    "a.go",
			Side:    "PARENT",
			Range:   &gerrit.CommentRange{StartLine: 3, EndLine: 4},
			Message: "range comment",
		}},
	}

	got := FormatCommentsPretty(Styler{}, items)

	if !strings.Contains(got, "Lines 3-4 (PARENT):") {
		t.Fatalf("output missing side suffix:\n%s", got)
	}
}

func TestFormatCommentsXMLCov100EmitsCharacterOffsets(t *testing.T) {
	start, end := 5, 9
	items := []CommentWithContext{
		{Comment: gerrit.CommentInfo{
			ID:      "c1",
			Path:    "a.go",
			Range:   &gerrit.CommentRange{StartLine: 1, EndLine: 2, StartCharacter: &start, EndCharacter: &end},
			Message: "char range",
		}},
	}

	got := FormatCommentsXML("change-1", items)

	if !strings.Contains(got, "<start_character>5</start_character>") {
		t.Fatalf("output missing start_character:\n%s", got)
	}
	if !strings.Contains(got, "<end_character>9</end_character>") {
		t.Fatalf("output missing end_character:\n%s", got)
	}
	dec := xml.NewDecoder(strings.NewReader(got))
	for {
		_, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("output is not well-formed XML: %v\n%s", err, got)
		}
	}
}
