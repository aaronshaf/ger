package cli

import (
	"strings"
	"testing"

	"github.com/aaronshaf/ger/internal/gerrit"
)

func TestCoverageCommentRenderFormatsAndValidation(t *testing.T) {
	setupTestServer(t)
	for _, tc := range []struct {
		name     string
		args     []string
		stdin    string
		wantCode int
		want     []string
	}{
		{"inline pretty", []string{"comment", "12345", "--file", "src/cache.go", "--line", "10", "--side", "REVISION", "--unresolved", "-m", "Inline note"}, "", 0, []string{"src/cache.go", "10", "Inline note"}},
		{"inline JSON", []string{"comment", "12345", "--file", "src/cache.go", "--line", "10", "--side", "REVISION", "--unresolved", "-m", "Inline note", "--json"}, "", 0, []string{`"status": "success"`, `"side": "REVISION"`, `"unresolved": true`}},
		{"inline XML", []string{"comment", "12345", "--file", "src/cache.go", "--line", "10", "--side", "REVISION", "--unresolved", "-m", "Inline note", "--xml"}, "", 0, []string{"<comment_result>", "<line>10</line>", "REVISION", "Inline note"}},
		{"file comment", []string{"comment", "12345", "--file", "src/cache.go", "-m", "File note", "--json"}, "", 0, []string{`"file": "src/cache.go"`, "File note"}},
		{"overall pretty", []string{"comment", "12345", "-m", "Overall"}, "", 0, []string{"feat: add widget caching"}},
		{"overall JSON", []string{"comment", "12345", "-m", "Overall", "--json"}, "", 0, []string{`"status": "success"`, `"message": "Overall"`}},
		{"overall XML", []string{"comment", "12345", "-m", "Overall", "--xml"}, "", 0, []string{"<comment_result>", "<![CDATA[Overall]]>"}},
		{"overall piped", []string{"comment", "12345"}, "Piped msg\n", 0, []string{"Comment posted successfully"}},
		{"reply XML range", []string{"comment", "12345", "--reply-to", "c_threadB_root", "-m", "Reply", "--xml"}, "", 0, []string{"<range>", "<start_line>24</start_line>", "<end_line>25</end_line>", "<start_character>"}},
		{"reply JSON range", []string{"comment", "12345", "--reply-to", "c_threadB_root", "-m", "Reply", "--json"}, "", 0, []string{`"in_reply_to": "c_threadB_root"`, `"range"`}},
		{"batch range XML", []string{"comment", "12345", "--batch", "--xml"}, `[{"file":"src/cache.go","line":10,"message":"range","range":{"start_line":9,"end_line":10,"start_character":2,"end_character":4}}]`, 0, []string{"<range>", "<start_character>2</start_character>", "<end_character>4</end_character>"}},
		{"reply and batch", []string{"comment", "12345", "--reply-to", "x", "--batch"}, "[]", 64, []string{"cannot be used with --batch"}},
		{"empty reply", []string{"comment", "12345", "--reply-to", "", "-m", "x"}, "", 64, []string{"cannot be empty"}},
		{"zero line", []string{"comment", "12345", "--file", "x", "--line", "0", "-m", "x"}, "", 64, []string{"positive integer"}},
		{"bad side", []string{"comment", "12345", "--side", "OTHER", "-m", "x"}, "", 64, []string{"invalid --side"}},
		{"line no file", []string{"comment", "12345", "--line", "10", "-m", "x"}, "", 64, []string{"--file is required"}},
		{"missing inline msg", []string{"comment", "12345", "--file", "x", "--line", "2"}, "", 64, []string{"Message is required for line comments"}},
		{"missing reply msg", []string{"comment", "12345", "--reply-to", "c_commit_ps1"}, "", 64, []string{"Message is required when replying"}},
		{"missing overall msg", []string{"comment", "12345"}, "", 64, []string{"Message is required"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := runCLI(t, "", tc.stdin, tc.args...)
			r.wantCode(t, tc.wantCode)
			for _, s := range tc.want {
				if !strings.Contains(r.stdout+r.stderr, s) {
					t.Errorf("output missing %q:\n%s\n%s", s, r.stdout, r.stderr)
				}
			}
		})
	}
}

func TestCoverageBatchPayloadErrorsAndWrapper(t *testing.T) {
	for _, input := range []string{"", "not json", "[\n" + strings.Repeat(" bad\n", 14)} {
		_, _, err := parseBatchPayload(input)
		if err == nil {
			t.Fatalf("parseBatchPayload(%q) unexpectedly succeeded", input)
		}
	}
	_, _, err := parseBatchPayload("[\n" + strings.Repeat(" bad\n", 14))
	if !strings.Contains(err.Error(), "more lines") {
		t.Fatalf("long error not truncated: %v", err)
	}
	entries, message, err := parseBatchPayload(`{"message":"top","comments":[{"file":"src/cache.go","line":10,"message":"hi"}]}`)
	if err != nil || message != "top" || len(entries) != 1 {
		t.Fatalf("wrapper parse = %#v, %q, %v", entries, message, err)
	}
}

func TestCoverageBuildStatusParserCases(t *testing.T) {
	cases := []struct {
		msgs []gerrit.MessageInfo
		want string
	}{
		{nil, "pending"},
		{[]gerrit.MessageInfo{{Message: "ordinary message", Date: "1"}}, "pending"},
		{[]gerrit.MessageInfo{{Message: "Build Started", Date: "1", RevisionNumber: 2}}, "running"},
		{[]gerrit.MessageInfo{{Message: "Build Started", Date: "1", RevisionNumber: 2}, {Message: "Verified +1", Date: "2", RevisionNumber: 2}}, "success"},
		{[]gerrit.MessageInfo{{Message: "Build Started", Date: "1", RevisionNumber: 2}, {Message: "Verified -1", Date: "2", RevisionNumber: 2}}, "failure"},
		{[]gerrit.MessageInfo{{Message: "Build Started", Date: "1", RevisionNumber: 2}, {Message: "Verified +1", Date: "2", RevisionNumber: 1}}, "running"},
	}
	for _, tc := range cases {
		if got := ParseBuildStatus(tc.msgs); got != tc.want {
			t.Errorf("ParseBuildStatus = %q, want %q", got, tc.want)
		}
	}
}

func TestCoverageCIExtractURLFormatsAndValidation(t *testing.T) {
	setupTestServer(t)
	for _, tc := range []struct {
		args []string
		code int
		want string
	}{
		{[]string{"extract-url", "jenkins", "12345"}, 0, "jenkins"},
		{[]string{"extract-url", "jenkins", "12345", "--json", "--include-comments"}, 0, `"urls"`},
		{[]string{"extract-url", "jenkins", "12345", "--xml"}, 0, "<extract_url_result>"},
		{[]string{"extract-url", `https?://`, "12345", "--regex"}, 0, "https://"},
		{[]string{"extract-url", "[", "12345", "--regex"}, 64, "Invalid regular expression"},
		{[]string{"extract-url", "", "12345"}, 64, "Pattern cannot be empty"},
		{[]string{"extract-url", strings.Repeat("x", 501), "12345"}, 64, "Pattern is too long"},
	} {
		r := runCLI(t, "", "", tc.args...)
		r.wantCode(t, tc.code)
		if !strings.Contains(r.stdout+r.stderr, tc.want) {
			t.Errorf("%v missing %q: %s %s", tc.args, tc.want, r.stdout, r.stderr)
		}
	}
}

func TestCoverageAnalyticsCSVAndFallbacks(t *testing.T) {
	if got := csvField(`a,"quoted"`); got != `"a,""quoted"""` {
		t.Fatalf("csvField = %q", got)
	}
	changes := []gerrit.ChangeInfo{
		{Project: `repo,"one"`, Owner: &gerrit.AccountInfo{Name: `A "Name"`, Email: "a@example.com"}, Submitted: "2026-02-03 00:00:00"},
		{Project: "fallback", Owner: &gerrit.AccountInfo{AccountID: 77}, Updated: "2026-03-01"},
		{Project: "created", Created: "2026-04-01"},
	}
	res := buildAnalytics(changes, "2026-01-01", "2026-12-31")
	csv := renderAnalyticsCSV(res)
	for _, want := range []string{`"repo,""one"""`, `"A ""Name"" <a@example.com>"`, "2026-02", "2026-03", "2026-04"} {
		if !strings.Contains(csv, want) {
			t.Errorf("CSV missing %q:\n%s", want, csv)
		}
	}
}

func TestCoverageFailuresNotFoundFormats(t *testing.T) {
	srv, _ := setupTestServer(t)
	srv.Messages["12345"] = nil
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"failures", "12345"}, "No build failure links found"},
		{[]string{"failures", "12345", "--json"}, `"status": "not_found"`},
		{[]string{"failures", "12345", "--xml"}, `<status>not_found</status>`},
	} {
		r := runCLI(t, "", "", tc.args...)
		r.wantCode(t, 0)
		if !strings.Contains(r.stdout, tc.want) {
			t.Errorf("%v output missing %q:\n%s", tc.args, tc.want, r.stdout)
		}
	}
}

func TestCoverageSetupAliasKeepAndAuthFailures(t *testing.T) {
	srv, _ := setupTestServer(t)
	// Existing values are retained when each prompt receives Enter.
	kept := runCLI(t, "", "\n\n\n\n", "setup")
	kept.wantCode(t, 0)
	kept.wantOut(t, "Successfully authenticated", "Configuration saved successfully")

	for _, code := range []int{401, 403} {
		srv.StatusHooks["/config/server/version"] = code
		r := runCLI(t, "", "\n\n\n\n", "setup")
		r.wantCode(t, 3)
		if code == 401 {
			r.wantErr(t, "Invalid credentials")
		} else {
			r.wantErr(t, "Access denied")
		}
		delete(srv.StatusHooks, "/config/server/version")
	}

	// init is the setup alias; EOF at the first prompt reports cancellation.
	r := runCLI(t, "", "", "init")
	r.wantCode(t, 2)
	r.wantErr(t, "Setup cancelled")
}
