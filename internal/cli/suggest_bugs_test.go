package cli

import (
	"regexp"
	"strings"
	"testing"

	"github.com/aaronshaf/ger/internal/gerrit"
)

func TestSuggestReviewersOutputModes(t *testing.T) {
	srv, _ := setupTestServer(t)
	srv.Suggestions = []gerrit.SuggestedReviewer{
		{Account: &gerrit.AccountInfo{AccountID: 7, Name: "Ada Example", Email: "ada@example.com", Username: "ada"}},
		{Account: &gerrit.AccountInfo{Username: "adam"}},
		{Account: &gerrit.AccountInfo{Name: "Adrian"}},
		{Group: &gerrit.GroupInfo{ID: "g1", Name: "ad-team"}},
		{Group: &gerrit.GroupInfo{ID: "ad-nameless"}},
	}
	dir := t.TempDir()

	pretty := runCLI(t, dir, "", "suggest-reviewers", "12345", "-q", "ad")
	if pretty.code != 0 || !strings.Contains(pretty.stdout, "Ada Example <ada@example.com>") || !strings.Contains(pretty.stdout, "ad-team (group)") {
		t.Fatalf("pretty = %+v", pretty)
	}
	if !strings.Contains(pretty.stdout, "adam\n") {
		t.Fatalf("username label missing: %q", pretty.stdout)
	}

	js := runCLI(t, dir, "", "suggest-reviewers", "12345", "--query", "ad", "--limit", "3", "--json")
	if js.code != 0 || !strings.Contains(js.stdout, `"suggestions"`) || !strings.Contains(js.stdout, `"type": "group"`) {
		t.Fatalf("json = %+v", js)
	}

	x := runCLI(t, dir, "", "suggest-reviewers", "12345", "-q", "ada", "--xml")
	if x.code != 0 || !strings.Contains(x.stdout, `<suggestion type="account">`) || !strings.Contains(x.stdout, "<account_id><![CDATA[7]]></account_id>") {
		t.Fatalf("xml = %+v", x)
	}

	empty := runCLI(t, dir, "", "suggest-reviewers", "12345", "-q", "zzz")
	if empty.code != 0 || !strings.Contains(empty.stdout, "No suggestions") {
		t.Fatalf("empty = %+v", empty)
	}

	unknown := &gerrit.SuggestedReviewer{}
	if got := suggestionLabel(suggestionMap(*unknown)); got != "unknown" {
		t.Fatalf("label = %q", got)
	}
}

func TestSuggestReviewersErrors(t *testing.T) {
	srv, _ := setupTestServer(t)
	dir := t.TempDir()
	cases := [][]string{
		{"suggest-reviewers", "12345"},
		{"suggest-reviewers", "12345", "-q", "x", "--limit", "-1"},
		{"suggest-reviewers", "12345", "-q", "x", "--json", "--xml"},
		{"suggest-reviewers", "-q", "x"},
		{"suggest-reviewers", "nope!", "-q", "x"},
	}
	for _, args := range cases {
		if r := runCLI(t, dir, "", args...); r.code == 0 {
			t.Fatalf("%v should fail: %+v", args, r)
		}
	}
	srv.StatusHooks = map[string]int{"suggest_reviewers": 500}
	if r := runCLI(t, dir, "", "suggest-reviewers", "12345", "-q", "x"); r.code == 0 {
		t.Fatalf("server error should fail: %+v", r)
	}
	t.Setenv("HOME", t.TempDir())
	if r := runCLI(t, dir, "", "suggest-reviewers", "12345", "-q", "x"); r.code == 0 {
		t.Fatalf("missing config should fail: %+v", r)
	}
}

func TestExtractBugs(t *testing.T) {
	msg := "feat: x\n\nFixes: #12, ABC-7\nBug: 99\nSee also PROJ-10 and ABC-7.\nChange-Id: I1\n"
	got := extractBugs(msg, nil)
	var ids []string
	for _, b := range got {
		ids = append(ids, b.ID+"="+b.Source)
	}
	want := "12=footer:fixes,ABC-7=footer:fixes,99=footer:bug,PROJ-10=key"
	if strings.Join(ids, ",") != want {
		t.Fatalf("ids = %s, want %s", strings.Join(ids, ","), want)
	}
	pat := []*regexp.Regexp{regexp.MustCompile(`TICKET-(\d+)`), regexp.MustCompile(`zz+`)}
	got = extractBugs("TICKET-5 TICKET-5 zzz TICKET-6", pat)
	if len(got) != 3 || got[0].ID != "5" || got[1].ID != "6" || got[2].ID != "zzz" || got[0].Source != "pattern" {
		t.Fatalf("pattern got = %+v", got)
	}
	if got := extractBugs("nothing here", nil); len(got) != 0 {
		t.Fatalf("expected none, got %+v", got)
	}
	if got := extractBugs("Bug: , \n", nil); len(got) != 0 {
		t.Fatalf("blank tokens: %+v", got)
	}
}

func TestBugsCommand(t *testing.T) {
	srv, _ := setupTestServer(t)
	srv.CommitMessages = map[string]string{"12345": "fix: thing\n\nBug: 42\nChange-Id: I1\n"}
	dir := t.TempDir()

	pretty := runCLI(t, dir, "", "bugs", "12345")
	if pretty.code != 0 || !strings.Contains(pretty.stdout, "42 (footer:bug)") {
		t.Fatalf("pretty = %+v", pretty)
	}
	js := runCLI(t, dir, "", "bugs", "12345", "--json")
	if js.code != 0 || !strings.Contains(js.stdout, `"id": "42"`) {
		t.Fatalf("json = %+v", js)
	}
	x := runCLI(t, dir, "", "bugs", "12345", "--xml")
	if x.code != 0 || !strings.Contains(x.stdout, `<bug source="footer:bug"><![CDATA[42]]></bug>`) {
		t.Fatalf("xml = %+v", x)
	}
	custom := runCLI(t, dir, "", "bugs", "12345", "--pattern", `Bug: (\d+)`)
	if custom.code != 0 || !strings.Contains(custom.stdout, "42 (pattern)") {
		t.Fatalf("custom = %+v", custom)
	}
	srv.CommitMessages = map[string]string{"12345": "fix: nothing\n"}
	none := runCLI(t, dir, "", "bugs", "12345")
	if none.code != 0 || !strings.Contains(none.stdout, "No bug references") {
		t.Fatalf("none = %+v", none)
	}
	for _, args := range [][]string{
		{"bugs", "12345", "--pattern", "("},
		{"bugs", "12345", "--json", "--xml"},
		{"bugs"},
		{"bugs", "99999"},
	} {
		if r := runCLI(t, dir, "", args...); r.code == 0 {
			t.Fatalf("%v should fail: %+v", args, r)
		}
	}
	t.Setenv("HOME", t.TempDir())
	if r := runCLI(t, dir, "", "bugs", "12345"); r.code == 0 {
		t.Fatalf("missing config should fail: %+v", r)
	}
}
