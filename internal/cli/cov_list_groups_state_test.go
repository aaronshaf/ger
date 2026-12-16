package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/aaronshaf/ger/internal/apperr"
	"github.com/aaronshaf/ger/internal/fakegerrit"
	"github.com/aaronshaf/ger/internal/gerrit"
	"github.com/aaronshaf/ger/internal/output"
	"github.com/spf13/cobra"
)

func boolPtr(b bool) *bool { return &b }

func intPtr(i int) *int { return &i }

func labelWithScore(score int) *gerrit.LabelInfo {
	return &gerrit.LabelInfo{All: []gerrit.ApprovalInfo{{Value: score}}}
}

func labelApproved(score int) *gerrit.LabelInfo {
	v := score
	return &gerrit.LabelInfo{Approved: &gerrit.AccountInfo{Name: "A"}, Value: &v}
}

func labelRejected(score int) *gerrit.LabelInfo {
	v := score
	return &gerrit.LabelInfo{Rejected: &gerrit.AccountInfo{Name: "B"}, Value: &v}
}

// --- projects & groups ---

func TestCovProjectsAllFormats(t *testing.T) {
	srv, _ := setupTestServer(t)

	r := runCLI(t, "", "", "projects")
	r.wantCode(t, 0)
	r.wantOut(t, "demo-repo", "other-repo")

	runCLI(t, "", "", "projects", "--pattern", "demo", "--json").wantOut(t, `"count"`, `"demo-repo"`)
	runCLI(t, "", "", "projects", "--xml").wantOut(t, "<projects_result>", "<name>demo-repo</name>")

	srv.Projects = map[string]gerrit.ProjectInfo{}
	for _, mode := range []string{"", "--json", "--xml"} {
		args := []string{"projects"}
		if mode != "" {
			args = append(args, mode)
		}
		empty := runCLI(t, "", "", args...)
		empty.wantCode(t, 0)
		switch mode {
		case "--json":
			empty.wantOut(t, `"projects": []`)
		case "--xml":
			empty.wantOut(t, "<projects />")
		default:
			empty.wantOut(t, "No projects found")
		}
	}
}

func TestCovGroupsAllFormatsAndFlags(t *testing.T) {
	srv, _ := setupTestServer(t)
	gid := 99
	visFalse := false
	srv.Groups["id-only"] = gerrit.GroupDetailInfo{
		GroupInfo: gerrit.GroupInfo{
			ID: "uuid-id-only", Description: "anon group", Owner: "admins",
			OwnerID: "oid-1", GroupID: &gid, CreatedOn: "2020-06-01",
			URL:     "https://gerrit.example/groups/id-only",
			Options: &gerrit.GroupOptions{VisibleToAll: &visFalse},
		},
	}

	r := runCLI(t, "", "", "groups")
	r.wantCode(t, 0)
	r.wantOut(t, "Available groups", "reviewers", "id-only", "Description:", "Owner:")

	runCLI(t, "", "", "groups",
		"--owned", "--project", "demo-repo", "--user", "alice",
		"--pattern", "rev", "--limit", "5", "--json",
	).wantOut(t, `"groups"`, `"visible_to_all"`)

	gotFlags := false
	for _, req := range srv.GetRequests() {
		if req.Method == "GET" && strings.Contains(req.Path, "/groups/") &&
			strings.Contains(req.Query, "owned") &&
			strings.Contains(req.Query, "p=demo-repo") &&
			strings.Contains(req.Query, "user=alice") &&
			strings.Contains(req.Query, "n=5") {
			gotFlags = true
		}
	}
	if !gotFlags {
		t.Fatal("groups list missing expected query flags")
	}

	runCLI(t, "", "", "groups", "--xml").wantOut(t, "<groups_result>", "<count>")

	srv.Groups = map[string]gerrit.GroupDetailInfo{}
	for _, mode := range []string{"", "--json", "--xml"} {
		args := []string{"groups"}
		if mode != "" {
			args = append(args, mode)
		}
		empty := runCLI(t, "", "", args...)
		empty.wantCode(t, 0)
		switch mode {
		case "--json":
			empty.wantOut(t, `"count": 0`, `"groups": []`)
		case "--xml":
			empty.wantOut(t, "<count>0</count>", "<groups />")
		default:
			empty.wantOut(t, "No groups found")
		}
	}
}

func TestCovGroupsShowAndMembers(t *testing.T) {
	srv, _ := setupTestServer(t)
	visFalse := false
	srv.Groups["rich"] = gerrit.GroupDetailInfo{
		GroupInfo: gerrit.GroupInfo{
			ID: "uuid-rich", Name: "rich-group", Description: "Detailed",
			Owner: "Administrators", GroupID: intPtr(77),
			Options: &gerrit.GroupOptions{VisibleToAll: &visFalse},
		},
		Members: []gerrit.AccountInfo{
			{AccountID: 1001, Name: "Alice Example", Email: "alice@example.com", Username: "alice"},
		},
		Includes: []gerrit.GroupInfo{
			{ID: "sub-uuid", Name: "sub-team"},
		},
	}
	srv.Groups["lonely"] = gerrit.GroupDetailInfo{
		GroupInfo: gerrit.GroupInfo{ID: "uuid-lonely", Name: "lonely"},
		Members:   nil,
		Includes:  nil,
	}

	runCLI(t, "", "", "groups-show", "rich").wantOut(t,
		"Group: rich-group", "Visible to all: No", "Members (1):", "Subgroups (1):", "sub-team")
	runCLI(t, "", "", "groups-show", "rich", "--json").wantOut(t, `"members"`, `"subgroups"`)
	runCLI(t, "", "", "groups-show", "rich", "--xml").wantOut(t, "<members>", "<subgroups>")

	runCLI(t, "", "", "groups-show", "lonely").wantOut(t, "Members: None", "Subgroups: None")
	runCLI(t, "", "", "groups-show", "lonely", "--json").wantOut(t, `"members": []`, `"subgroups": []`)

	srv.Groups["empty-members"] = gerrit.GroupDetailInfo{
		GroupInfo: gerrit.GroupInfo{ID: "uuid-em", Name: "empty-members"},
	}
	runCLI(t, "", "", "groups-members", "empty-members").wantOut(t, `has no members`)
	runCLI(t, "", "", "groups-members", "empty-members", "--json").wantOut(t, `"members": []`)
	runCLI(t, "", "", "groups-members", "empty-members", "--xml").wantOut(t, "<members />")

	runCLI(t, "", "", "groups-members", "rich", "--json").wantOut(t, `"count": 1`, "alice@example.com")
	runCLI(t, "", "", "groups-members", "rich").wantOut(t, "Members of", "Alice Example")
}

// --- list helpers & runList ---

func TestCovFmtLabelHelpers(t *testing.T) {
	var buf bytes.Buffer
	s := output.NewStyler(&buf)

	if got := fmtCR(s, nil); !strings.Contains(got, "—") {
		t.Fatalf("fmtCR nil = %q", got)
	}
	for _, tc := range []struct {
		l    *gerrit.LabelInfo
		want string
	}{
		{labelApproved(2), "+2"},
		{labelApproved(1), "+1"},
		{labelWithScore(0), "0"},
		{labelRejected(-1), "-1"},
		{labelRejected(-2), "-2"},
	} {
		got := output.StripANSI(fmtCR(s, tc.l))
		if !strings.Contains(got, tc.want) {
			t.Fatalf("fmtCR %+v got %q want contains %q", tc.l, got, tc.want)
		}
	}

	if got := fmtVerified(s, nil); !strings.Contains(got, "—") {
		t.Fatal(got)
	}
	if got := output.StripANSI(fmtVerified(s, labelWithScore(0))); !strings.Contains(got, "—") {
		t.Fatal(got)
	}
	if got := output.StripANSI(fmtVerified(s, labelApproved(1))); !strings.Contains(got, "V+") {
		t.Fatal(got)
	}
	if got := output.StripANSI(fmtVerified(s, labelRejected(-1))); !strings.Contains(got, "V-") {
		t.Fatal(got)
	}

	if got := fmtLabelScore(s, nil); !strings.Contains(got, "—") {
		t.Fatal(got)
	}
	if got := output.StripANSI(fmtLabelScore(s, labelApproved(2))); !strings.Contains(got, "+2") {
		t.Fatal(got)
	}
	if got := output.StripANSI(fmtLabelScore(s, labelRejected(-1))); !strings.Contains(got, "-1") {
		t.Fatal(got)
	}
}

func TestCovAttentionAccountHelpers(t *testing.T) {
	ch := gerrit.ChangeInfo{
		AttentionSet: map[string]gerrit.AttentionSetEntry{
			"9003": {Account: gerrit.AccountInfo{Email: "only@example.com"}},
			"9001": {Account: gerrit.AccountInfo{Username: "u1", Name: "Name One"}},
			"9002": {Account: gerrit.AccountInfo{Name: "Name Two"}},
		},
	}
	names := attentionAccountNames(ch)
	if len(names) != 3 || names[0] != "u1" || names[1] != "Name Two" || names[2] != "only@example.com" {
		t.Fatalf("names = %v", names)
	}
	if !userInAttentionSet(ch, "u1") || !userInAttentionSet(ch, "only@example.com") || !userInAttentionSet(ch, "Name Two") {
		t.Fatal("userInAttentionSet should match username/email/name")
	}
	if userInAttentionSet(ch, "") || userInAttentionSet(gerrit.ChangeInfo{}, "x") {
		t.Fatal("expected false for empty inputs")
	}
}

func TestCovRunListEmptyAndDetailed(t *testing.T) {
	srv, _ := setupTestServer(t)
	srv.Changes = map[string]*gerrit.ChangeInfo{}

	runCLI(t, "", "", "mine").wantOut(t, "No changes found")
	runCLI(t, "", "", "mine", "--json").wantOut(t, `"count": 0`, `"changes": []`)
	runCLI(t, "", "", "mine", "--xml").wantOut(t, `<changes count="0">`)
	runCLI(t, "", "", "incoming").wantOut(t, "No changes need your review")
	runCLI(t, "", "", "incoming", "--json").wantOut(t, `"count": 0`)

	srv.Changes["12345"] = &gerrit.ChangeInfo{
		Number: 12345, Subject: "label parade", Project: "demo-repo", Branch: "main",
		Status: "NEW", ChangeID: "Ix", Owner: &gerrit.AccountInfo{Name: "Alice"},
		Updated: "2026-01-01 12:00:00.000000000",
		Labels: map[string]*gerrit.LabelInfo{
			"Code-Review": labelApproved(2),
			"QA-Review":   labelApproved(1),
			"Lint-Review": labelRejected(-1),
			"Verified":    labelApproved(1),
			"Custom":      labelRejected(-2),
		},
	}
	det := runCLI(t, "", "", "list", "--detailed")
	det.wantCode(t, 0)
	det.wantOut(t, "Custom:-2", "Lint-Review:-1", "Code-Review:+2")

	srv.Changes = map[string]*gerrit.ChangeInfo{"12345": srv.Changes["12345"]}
	r := runCLI(t, "", "", "list", "--reviewer", "--attention", "-n", "3")
	r.wantCode(t, 0)
	found := false
	for _, req := range srv.GetRequests() {
		if strings.Contains(req.Query, "attention%3Aalice") && strings.Contains(req.Query, "reviewer%3Aalice") && strings.Contains(req.Query, "n=3") {
			found = true
		}
	}
	if !found {
		t.Fatal("list --reviewer --attention query not found")
	}
}

func TestCovSearchCmd(t *testing.T) {
	srv, _ := setupTestServer(t)
	base := *srv.Changes["12345"]

	srv.Changes = map[string]*gerrit.ChangeInfo{}
	runCLI(t, "", "", "search", "is:open", "--json").wantOut(t, `"count": 0`)
	runCLI(t, "", "", "search", "is:open", "--xml").wantOut(t, "<search_results>")
	runCLI(t, "", "", "search", "is:open").wantOut(t, "No changes found")

	ch1 := base
	ch2 := base
	ch2.Number = 99999
	ch2.Project = "other-repo"
	ch2.WorkInProgress = true
	srv.Changes["12345"] = &ch1
	srv.Changes["99999"] = &ch2
	runCLI(t, "", "", "search", "is:open").wantOut(t, "Search results", "other-repo", "demo-repo")

	before := len(srv.GetRequests())
	inline := runCLI(t, "", "", "search", "is:open limit:50", "--json")
	inline.wantCode(t, 0)
	has50, has25 := false, false
	for _, req := range srv.GetRequests()[before:] {
		if req.Method == "GET" && strings.Contains(req.Path, "/changes/") {
			if strings.Contains(req.Query, "limit%3A50") || strings.Contains(req.Query, "limit:50") {
				has50 = true
			}
			if strings.Contains(req.Query, "n=25") {
				has25 = true
			}
		}
	}
	if !has50 || has25 {
		t.Fatalf("inline limit:50 query: has50=%v has25=%v", has50, has25)
	}

	explicit := runCLI(t, "", "", "search", "is:open limit:50", "-n", "5", "--json")
	explicit.wantCode(t, 0)
	foundN5 := false
	for _, req := range srv.GetRequests() {
		if req.Method == "GET" && strings.Contains(req.Query, "n=5") {
			foundN5 = true
		}
	}
	if !foundN5 {
		t.Fatal("expected n=5 when -n 5 overrides inline limit")
	}
}

// --- reviewers ---

func TestCovReviewersIdentityVariants(t *testing.T) {
	srv, _ := setupTestServer(t)
	srv.Reviewers["12345"] = []gerrit.ReviewerListItem{
		{Username: "onlyuser", Approvals: map[string]string{"X": "+1"}},
		{Email: "solo@example.com"},
		{AccountID: 4242},
		{},
	}

	runCLI(t, "", "", "reviewers", "12345").wantOut(t, "onlyuser", "solo@example.com", "#4242", "unknown")
	runCLI(t, "", "", "reviewers", "12345", "--json").wantCode(t, 0)

	srv.Reviewers["12345"] = nil
	runCLI(t, "", "", "reviewers", "12345").wantOut(t, "No reviewers")
}

func TestCovFilesEmptyJSONArray(t *testing.T) {
	srv, _ := setupTestServer(t)
	srv.Changes["55555"] = &gerrit.ChangeInfo{
		ID:      "demo-repo~main~I5555555555555555555555555555555555555555",
		Project: "demo-repo", Branch: "main",
		ChangeID: "I5555555555555555555555555555555555555555",
		Number:   55555, Status: "NEW", Subject: "empty",
	}
	srv.Files["55555"] = map[string]gerrit.FileInfo{}
	runCLI(t, "", "", "files", "55555", "--json").wantOut(t, `"files": []`)
	runCLI(t, "", "", "files", "55555", "--xml").wantOut(t, "<files>")
	runCLI(t, "", "", "files", "55555").wantCode(t, 0)
}

func TestCovAddRemoveReviewerPartialAndValidation(t *testing.T) {
	setupTestServer(t)

	bad := runCLI(t, t.TempDir(), "", "add-reviewer", "bob")
	bad.wantCode(t, 64)
	bad.wantErr(t, "Change ID is required")

	runCLI(t, "", "", "add-reviewer", "bob", "-c", "12345", "--notify", "nope").wantCode(t, 64)

	_, home := setupTestServer(t)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/a/") {
			http.NotFound(w, r)
			return
		}
		user, pass, ok := r.BasicAuth()
		if !ok || user != fakegerrit.Username || pass != fakegerrit.Password {
			http.Error(w, "auth", http.StatusUnauthorized)
			return
		}
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/reviewers") {
			var in gerrit.ReviewerInput
			_ = json.NewDecoder(r.Body).Decode(&in)
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_, _ = w.Write([]byte(")]}'\n"))
			if in.Reviewer == "bad-one" {
				_ = json.NewEncoder(w).Encode(gerrit.ReviewerResult{Error: "not allowed"})
				return
			}
			_ = json.NewEncoder(w).Encode(gerrit.ReviewerResult{
				Reviewers: []gerrit.AccountInfo{{Name: in.Reviewer, Username: in.Reviewer}},
			})
			return
		}
		http.Error(w, "not found", http.StatusNotFound)
	}))
	t.Cleanup(ts.Close)
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GER_CONFIG_DIR", "")
	t.Setenv("GERRIT_HOST", "")
	t.Setenv("GERRIT_USERNAME", "")
	t.Setenv("GERRIT_PASSWORD", "")
	writeTestConfig(t, home, ts.URL)

	pretty := runCLI(t, "", "", "add-reviewer", "good-one", "bad-one", "-c", "12345")
	pretty.wantCode(t, apperr.ExitError)
	pretty.wantOut(t, "Added good-one")
	pretty.wantErr(t, "Failed to add bad-one")
	if strings.Contains(pretty.stderr, "✗ Error:") {
		t.Errorf("pretty partial failure emitted duplicate error on stderr:\n%s", pretty.stderr)
	}

	jsonRes := runCLI(t, "", "", "add-reviewer", "good-one", "bad-one", "-c", "12345", "--json")
	jsonRes.wantCode(t, apperr.ExitError)
	jsonRes.wantOut(t, `"partial_failure"`)
	if jsonRes.stderr != "" {
		t.Errorf("json partial failure unexpectedly wrote to stderr:\n%s", jsonRes.stderr)
	}
	jsonDec := json.NewDecoder(strings.NewReader(jsonRes.stdout))
	var jsonPayload map[string]any
	if err := jsonDec.Decode(&jsonPayload); err != nil {
		t.Fatalf("json partial failure invalid JSON: %v\n%s", err, jsonRes.stdout)
	}
	var extraJSON any
	if err := jsonDec.Decode(&extraJSON); err != io.EOF {
		t.Fatalf("json partial failure emitted multiple JSON objects (err=%v):\n%s", err, jsonRes.stdout)
	}

	xmlRes := runCLI(t, "", "", "add-reviewer", "good-one", "bad-one", "-c", "12345", "--xml")
	xmlRes.wantCode(t, apperr.ExitError)
	xmlRes.wantOut(t, `<status>partial_failure</status>`)
	if xmlRes.stderr != "" {
		t.Errorf("xml partial failure unexpectedly wrote to stderr:\n%s", xmlRes.stderr)
	}
	if strings.Count(xmlRes.stdout, "<?xml ") != 1 {
		t.Fatalf("xml partial failure emitted %d XML declarations, want 1:\n%s", strings.Count(xmlRes.stdout, "<?xml "), xmlRes.stdout)
	}
	xmlDec := xml.NewDecoder(strings.NewReader(strings.TrimSpace(xmlRes.stdout)))
	var xmlRoot struct{}
	if err := xmlDec.Decode(&xmlRoot); err != nil {
		t.Fatalf("xml partial failure invalid XML: %v\n%s", err, xmlRes.stdout)
	}
	var extraXML struct{}
	if err := xmlDec.Decode(&extraXML); err != io.EOF {
		t.Fatalf("xml partial failure emitted trailing XML content (%v):\n%s", err, xmlRes.stdout)
	}

	runCLI(t, "", "", "add-reviewer", "reviewers", "-c", "12345", "--group").wantCode(t, 0)

}

func TestCovRemoveReviewerPartialFailure(t *testing.T) {
	srv, _ := setupTestServer(t)
	srv.StatusHooks["/reviewers/missing/delete"] = http.StatusNotFound
	rm := runCLI(t, "", "", "remove-reviewer", "bob", "missing", "-c", "12345")
	rm.wantCode(t, apperr.ExitError)
	rm.wantErr(t, "Failed to remove missing")
	rmJSON := runCLI(t, "", "", "remove-reviewer", "bob", "missing", "-c", "12345", "--json")
	rmJSON.wantCode(t, apperr.ExitError)
	rmJSON.wantOut(t, `"partial_failure"`)
	rmXML := runCLI(t, "", "", "remove-reviewer", "bob", "missing", "-c", "12345", "--xml")
	rmXML.wantCode(t, apperr.ExitError)
	rmXML.wantOut(t, "partial_failure")
}

func writeTestConfig(t *testing.T, home, host string) {
	t.Helper()
	gerDir := filepath.Join(home, ".ger")
	if err := os.MkdirAll(gerDir, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := fmt.Sprintf(`{"host":%q,"username":%q,"password":%q}`, host, fakegerrit.Username, fakegerrit.Password)
	if err := os.WriteFile(filepath.Join(gerDir, "config.json"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
}

// --- state commands ---

func TestCovStateLifecycleFormats(t *testing.T) {
	setupTestServer(t)

	for _, tc := range []struct {
		cmd  string
		args []string
		want string
	}{
		{"abandon", []string{"12345", "-m", "bye", "--json"}, `"change_number": 12345`},
		{"abandon", []string{"12345", "--xml"}, "<abandon_result>"},
		{"restore", []string{"12345", "-m", "back", "--json"}, `"status": "success"`},
		{"restore", []string{"12345", "--xml"}, "<restore_result>"},
		{"set-wip", []string{"12345", "-m", "wip", "--json"}, `"status": "success"`},
		{"set-wip", []string{"12345"}, "work-in-progress"},
		{"set-ready", []string{"12345", "--xml"}, "<set_ready_result>"},
		{"set-ready", []string{"12345"}, "ready for review"},
		{"rebase", []string{"12345", "--base", "main", "--json"}, `"base": "main"`},
		{"rebase", []string{"12345", "--base", "main", "--xml"}, "<base><![CDATA[main]]></base>"},
	} {
		r := runCLI(t, "", "", append([]string{tc.cmd}, tc.args...)...)
		r.wantCode(t, 0)
		r.wantOut(t, tc.want)
	}
}

func TestCovSubmitSuccessAndBlockedFormats(t *testing.T) {
	srv, _ := setupTestServer(t)
	tr := true
	srv.Changes["12345"].Submittable = &tr
	runCLI(t, "", "", "submit", "12345").wantOut(t, "Submitted change")
	runCLI(t, "", "", "submit", "12345", "--xml").wantOut(t, "<submit_status>MERGED</submit_status>")

	srv2, _ := setupTestServer(t)
	f := false
	srv2.Changes["12345"].Submittable = &f
	runCLI(t, "", "", "submit", "12345", "--json").wantOut(t, `"status": "error"`)
	runCLI(t, "", "", "submit", "12345", "--xml").wantOut(t, "<submittable>false</submittable>")
}

func TestCovTopicCmd(t *testing.T) {
	srv, _ := setupTestServer(t)
	delete(srv.Topics, "12345")

	runCLI(t, "", "", "topic", "12345").wantOut(t, "No topic set")
	runCLI(t, "", "", "topic", "12345", "--json").wantOut(t, `"topic": null`)
	runCLI(t, "", "", "topic", "12345", "--xml").wantOut(t, "<topic />")

	runCLI(t, "", "", "topic", "12345", "new-topic", "--xml").wantOut(t, "<topic><![CDATA[new-topic]]></topic>")
	runCLI(t, "", "", "topic", "12345", "new-topic").wantOut(t, "Set topic")

	runCLI(t, "", "", "topic", "12345", "--delete", "--json").wantOut(t, `"action": "deleted"`)
	runCLI(t, "", "", "topic", "12345", "--delete").wantOut(t, "Removed topic")
}

func TestCovVoteCmd(t *testing.T) {
	setupTestServer(t)

	runCLI(t, "", "", "vote", "12345").wantCode(t, 64)
	runCLI(t, "", "", "vote", "12345", "--label", "badfmt").wantCode(t, 64)
	runCLI(t, "", "", "vote", "12345", "--label", "X=abc").wantCode(t, 64)

	runCLI(t, "", "", "vote", "12345", "--code-review", "2", "--verified", "-1").wantOut(t, "Code-Review: +2", "Verified: -1")
	runCLI(t, "", "", "vote", "12345", "--code-review", "2", "--xml").wantOut(t, `<label name="Code-Review">2</label>`)
}

// --- root Execute helpers ---

type failAfterWriter struct {
	n          int
	limit      int
	err        error
	underlying io.Writer
}

func (f *failAfterWriter) Write(p []byte) (int, error) {
	if f.limit >= 0 && f.n >= f.limit {
		return 0, f.err
	}
	n, err := f.underlying.Write(p)
	f.n += n
	if err != nil {
		return n, err
	}
	if f.limit >= 0 && f.n >= f.limit {
		return n, f.err
	}
	return n, nil
}

type pipeErr struct{}

func (pipeErr) Error() string   { return "write: broken pipe" }
func (pipeErr) Timeout() bool   { return true }
func (pipeErr) Temporary() bool { return true }

func TestCovExecuteStreamsAndIO(t *testing.T) {
	setupTestServer(t)

	if got := Execute(context.Background(), []string{"projects"}, &Env{}); got != apperr.ExitOK {
		t.Fatalf("nil streams exit = %d", got)
	}

	var stderr bytes.Buffer
	fw := &failAfterWriter{limit: 0, err: errors.New("disk full"), underlying: &bytes.Buffer{}}
	code := Execute(context.Background(), []string{"projects"}, &Env{Stdout: fw, Stderr: &stderr})
	if code != apperr.ExitIO {
		t.Fatalf("ExitIO = %d stderr=%q", code, stderr.String())
	}

	epipe := &failAfterWriter{limit: 0, err: syscall.EPIPE, underlying: &bytes.Buffer{}}
	if got := Execute(context.Background(), []string{"projects"}, &Env{Stdout: epipe, Stderr: &bytes.Buffer{}}); got != 0 {
		t.Fatalf("EPIPE exit = %d want 0", got)
	}

	ew := &errWriter{w: &bytes.Buffer{}}
	if ew.Unwrap() == nil {
		t.Fatal("Unwrap returned nil")
	}
	env := &Env{Stdout: ew, Stderr: &bytes.Buffer{}}
	_ = env.errStyle()

	if xmlResultTag(nil) != "error_result" {
		t.Fatal(xmlResultTag(nil))
	}
	cmd := &cobra.Command{Use: "foo-bar"}
	if xmlResultTag(cmd) != "foo_bar_result" {
		t.Fatalf("default tag = %q", xmlResultTag(cmd))
	}
	setXMLTag(cmd, "custom_tag")
	if xmlResultTag(cmd) != "custom_tag" {
		t.Fatal()
	}

	unchanged := []string{"show", "12345", "--label", "Foo", "1"}
	got := normalizeVoteArgs(unchanged)
	if len(got) != len(unchanged) {
		t.Fatalf("non-vote args unchanged: %v", got)
	}
	for i := range unchanged {
		if got[i] != unchanged[i] {
			t.Fatalf("non-vote arg[%d] = %q want %q", i, got[i], unchanged[i])
		}
	}
	got = normalizeVoteArgs([]string{"vote", "12345", "--label", "Code-Review", "2"})
	if got[len(got)-1] != "Code-Review=2" {
		t.Fatalf("normalize vote = %v", got)
	}
	got = normalizeVoteArgs([]string{"vote", "12345", "--", "--label", "X", "1"})
	if got[len(got)-1] != "1" || got[len(got)-2] != "X" {
		t.Fatalf("normalize should not rewrite after --: %v", got)
	}
}

func TestCovEnvSleep(t *testing.T) {
	env := &Env{}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := env.sleep(ctx, time.Millisecond); err == nil {
		t.Fatal("expected cancel")
	}

	var slept time.Duration
	env2 := &Env{Sleep: func(_ context.Context, d time.Duration) error {
		slept = d
		return nil
	}}
	if err := env2.sleep(context.Background(), 50*time.Millisecond); err != nil || slept != 50*time.Millisecond {
		t.Fatalf("sleep override: %v %v", slept, err)
	}
}

// --- attention_hashtags helpers ---

func TestCovAttentionSortAndResolve(t *testing.T) {
	setupTestServer(t)
	entries := map[string]gerrit.AttentionSetEntry{
		"z-key":  {Account: gerrit.AccountInfo{Username: "zack"}, Reason: "z"},
		"a-key":  {Account: gerrit.AccountInfo{Name: "Alice"}, Reason: "a"},
		"e-only": {Account: gerrit.AccountInfo{Email: "e@x.com"}, Reason: "e"},
	}
	rows := sortAttentionEntries(entries)
	if len(rows) != 3 {
		t.Fatalf("rows %d", len(rows))
	}
	labels := []string{attentionSortLabel(rows[0]), attentionSortLabel(rows[1]), attentionSortLabel(rows[2])}
	if labels[0] != "Alice" || labels[1] != "e@x.com" || labels[2] != "zack" {
		t.Fatalf("sort labels %v", labels)
	}

	if formatAttentionAccount(gerrit.AccountInfo{Name: "Bob", Email: "bob@x.com"}) != "Bob <bob@x.com>" {
		t.Fatal()
	}
	if formatAttentionAccount(gerrit.AccountInfo{Username: "solo"}) == "" {
		t.Fatal()
	}

	setupTestServer(t)
	env := testEnv()
	runSubCmd(t, env, newAttentionCmd(env), "add", "bob", "-c", "12345", "--xml").wantOut(t, "<action>add</action>")
	runSubCmd(t, env, newAttentionCmd(env), "remove", "alice@example.com", "-c", "12345").wantCode(t, 0)
}

// --- show helpers ---

func TestCovShowHelperFunctions(t *testing.T) {
	for status, sym := range map[string]string{
		"SATISFIED": "✓", "OVERRIDDEN": "✓", "UNSATISFIED": "✗", "ERROR": "✗",
		"NOT_APPLICABLE": "–", "WEIRD": "?",
	} {
		if got := submitRequirementSymbol(status); got != sym {
			t.Fatalf("%s -> %q", status, got)
		}
	}

	sr := gerrit.SubmitRequirementResultInfo{
		Status: "ERROR",
		SubmittabilityExpressionResult: &gerrit.SubmitRequirementExpressionResult{
			ErrorMessage: "eval failed",
		},
	}
	if submitRequirementErrorMessage(sr) != "eval failed" {
		t.Fatal()
	}
	if submitRequirementErrorMessage(gerrit.SubmitRequirementResultInfo{Status: "ERROR"}) != "" {
		t.Fatal()
	}

	if formatReviewerIdentity(gerrit.AccountInfo{Name: "same@x.com", Email: "same@x.com"}) == "" {
		t.Fatal()
	}

	m := map[string]gerrit.AttentionSetEntry{
		"2": {Account: gerrit.AccountInfo{AccountID: 2, Name: "B"}},
		"1": {Account: gerrit.AccountInfo{AccountID: 1, Name: "A"}},
	}
	ent := sortedAttentionEntries(m)
	if len(ent) != 2 || ent[0].Account.Name != "A" {
		t.Fatalf("%+v", ent)
	}

	srv, _ := setupTestServer(t)
	ch := srv.Changes["12345"]
	ch.SubmitRequirements = []gerrit.SubmitRequirementResultInfo{
		{Name: "Over", Status: "OVERRIDDEN"},
		{Name: "N/A", Status: "NOT_APPLICABLE"},
		{Name: "Err", Status: "ERROR", Description: "desc only"},
		{Name: "Bad", Status: "MYSTERY"},
	}
	ch.Reviewers = map[string][]gerrit.AccountInfo{
		"REVIEWER": {{Name: "same@x.com", Email: "same@x.com"}},
	}
	var out bytes.Buffer
	env := &Env{Stdout: &out, Stderr: &bytes.Buffer{}}
	renderShowPretty(env, showData{ch: ch, showDiff: false})
	plain := out.String()
	for _, sub := range []string{"✓ Over", "– N/A", "✗ Err", "? Bad", "Reviewers: same@x.com"} {
		if !strings.Contains(plain, sub) {
			t.Fatalf("missing %q in:\n%s", sub, plain)
		}
	}
}

// --- related ---

func TestCovRelatedScenarios(t *testing.T) {
	srv, _ := setupTestServer(t)
	srv.RelatedChanges["12345"] = &gerrit.RelatedChangesInfo{Changes: []gerrit.RelatedChangeAndCommitInfo{}}
	runCLI(t, "", "", "related", "12345").wantOut(t, "No related changes")

	srv.RelatedChanges["12345"] = &gerrit.RelatedChangesInfo{
		Changes: []gerrit.RelatedChangeAndCommitInfo{
			{
				ChangeNumber: 0,
				Commit:       &gerrit.CommitInfo{Commit: "deadbeef", Subject: "orphan commit"},
			},
		},
	}
	runCLI(t, "", "", "related", "12345").wantOut(t, "deadbee", "orphan commit")

	ch := *srv.Changes["12345"]
	ch2 := ch
	ch2.Number = 12346
	ch2.Subject = "sibling"
	srv.SubmittedTogether["12345"] = &gerrit.SubmittedTogetherInfo{
		Changes:           []gerrit.ChangeInfo{ch, ch2},
		NonVisibleChanges: 2,
	}
	runCLI(t, "", "", "related", "12345").wantOut(t, "Submitted together", "non-visible change(s)")

	srv3, _ := setupTestServer(t)
	srv3.StatusHooks["submitted_together"] = http.StatusInternalServerError
	runCLI(t, "", "", "related", "12345", "--json").wantCode(t, 0)
}

// --- actions via runCLI ---

func TestCovActionCommandsRunCLI(t *testing.T) {
	setupTestServer(t)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"revert", "12345", "--json"}, "revert_number"},
		{[]string{"revert", "12345", "--xml"}, "<revert_result>"},
		{[]string{"move", "12345", "--branch", "release", "--json"}, "change_number"},
		{[]string{"move", "12345", "--branch", "release", "--xml"}, "<move_result>"},
		{[]string{"cherry-pick", "12345", "--branch", "release", "--json"}, "change_id"},
		{[]string{"cherry-pick", "12345", "--branch", "release", "--xml"}, "<cherry_pick_result>"},
		{[]string{"private", "12345", "--json"}, `"private": true`},
		{[]string{"private", "12345", "--xml"}, "<private_result>"},
		{[]string{"private", "12345", "--remove", "--json"}, `"private": false`},
	} {
		r := runCLI(t, "", "", tc.args...)
		r.wantCode(t, 0)
		r.wantOut(t, tc.want)
	}

	runCLI(t, t.TempDir(), "", "revert", "--notify", "bad").wantCode(t, 64)
	runCLI(t, "", "", "cherry-pick", "12345", "--branch", "x", "--notify", "bad").wantCode(t, 64)
	runCLI(t, "", "", "move", "12345").wantCode(t, 64)
	runCLI(t, "", "", "cherry-pick", "12345", "--branch", "x", "--patchset", "0").wantCode(t, 64)
}

func TestCovAdditionalRootAndList(t *testing.T) {
	oldVer := Version
	Version = "cov-1.2.3"
	t.Cleanup(func() { Version = oldVer })
	if resolveVersion() != "cov-1.2.3" {
		t.Fatal(resolveVersion())
	}

	env := &Env{Stdin: strings.NewReader("piped\n")}
	data, ok, err := env.readPipedStdin(context.Background())
	if err != nil || !ok || !strings.Contains(data, "piped") {
		t.Fatalf("readPipedStdin = %q %v %v", data, ok, err)
	}
	pr, _ := io.Pipe()
	env2 := &Env{Stdin: pr}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := env2.readPipedStdin(ctx); err == nil {
		t.Fatal("expected cancel from readPipedStdin")
	}

	env3 := &Env{}
	if err := env3.sleep(context.Background(), time.Millisecond); err != nil {
		t.Fatal(err)
	}

	srv, _ := setupTestServer(t)
	srv.Changes = map[string]*gerrit.ChangeInfo{}
	runCLI(t, "", "", "incoming", "--xml").wantOut(t, `<changes count="0">`)

	names := attentionAccountNames(gerrit.ChangeInfo{
		AttentionSet: map[string]gerrit.AttentionSetEntry{
			"only-key": {Account: gerrit.AccountInfo{}},
		},
	})
	if len(names) != 1 || names[0] != "only-key" {
		t.Fatalf("names %v", names)
	}

	var buf bytes.Buffer
	s := output.NewStyler(&buf)
	_ = fmtLabelScore(s, &gerrit.LabelInfo{All: []gerrit.ApprovalInfo{{Value: 0}}})
}

func TestCovResolveAttentionAccountIDPaths(t *testing.T) {
	srv, _ := setupTestServer(t)
	srv.AttentionSet["12345"] = map[string]gerrit.AttentionSetEntry{
		"1001": {Account: gerrit.AccountInfo{AccountID: 1001, Username: "alice", Name: "Alice", Email: "alice@example.com"}},
	}
	env := testEnv()
	client, _, err := env.client()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for user, want := range map[string]string{
		"1001": "1001", "alice": "1001", "Alice": "1001", "alice@example.com": "1001",
		"stranger": "stranger",
	} {
		got, err := resolveAttentionAccountID(ctx, client, "12345", user)
		if err != nil || got != want {
			t.Fatalf("user %q => %q err=%v", user, got, err)
		}
	}
}

func TestCovSubmitBlockReasonsBranches(t *testing.T) {
	reasons := submitBlockReasons(&gerrit.ChangeInfo{Status: "MERGED", WorkInProgress: true})
	if len(reasons) == 0 || !strings.Contains(reasons[0], "MERGED") {
		t.Fatalf("%v", reasons)
	}
	ch := &gerrit.ChangeInfo{
		Status: "NEW",
		SubmitRequirements: []gerrit.SubmitRequirementResultInfo{{
			Name: "Gate", Status: "ERROR",
			SubmittabilityExpressionResult: &gerrit.SubmitRequirementExpressionResult{ErrorMessage: "boom"},
		}},
	}
	reasons = submitBlockReasons(ch)
	if !strings.Contains(reasons[0], "could not be evaluated") || !strings.Contains(reasons[0], "boom") {
		t.Fatalf("%v", reasons)
	}
	ch2 := &gerrit.ChangeInfo{Status: "NEW", SubmitRequirements: nil, Labels: map[string]*gerrit.LabelInfo{
		"Code-Review": {Approved: nil},
		"Verified":    {Approved: nil},
	}}
	reasons = submitBlockReasons(ch2)
	if len(reasons) < 2 {
		t.Fatalf("%v", reasons)
	}
}

func TestCovShowSummarizeAndLabelHolder(t *testing.T) {
	if labelHolder(&gerrit.LabelInfo{}) != nil {
		t.Fatal()
	}
	if labelHolder(&gerrit.LabelInfo{Disliked: &gerrit.AccountInfo{Name: "D"}}) == nil {
		t.Fatal()
	}
	got := summarizeLabels(map[string]*gerrit.LabelInfo{
		"Empty": nil,
		"Zero":  {All: []gerrit.ApprovalInfo{{Value: 0}}},
	})
	if len(got) != 0 {
		t.Fatalf("%+v", got)
	}
}

func TestCovActionsExtraFlags(t *testing.T) {
	setupTestServer(t)
	runCLI(t, "", "", "revert", "12345", "--topic", "revert-topic", "-m", "msg").wantCode(t, 0)
	runCLI(t, "", "", "move", "12345", "--branch", "release", "-m", "moving").wantOut(t, "release")
	runCLI(t, "", "", "cherry-pick", "12345", "--branch", "release", "--patchset", "2", "--notify", "NONE").wantCode(t, 0)
	runCLI(t, "", "", "private", "12345", "--remove").wantOut(t, "public")
}

func TestCovStateAbandonWithMessage(t *testing.T) {
	setupTestServer(t)
	r := runCLI(t, "", "", "abandon", "12345", "-m", "done", "--xml")
	r.wantCode(t, 0)
	r.wantOut(t, "<message><![CDATA[done]]></message>")

	runCLI(t, "", "", "restore", "12345", "-m", "back").wantOut(t, "Message: back")
	runCLI(t, "", "", "rebase", "12345", "--json").wantOut(t, `"branch": "main"`)
	runCLI(t, "", "", "rebase", "12345").wantOut(t, "Rebased change")
}

func TestCovStateWhenChangeDetailMissing(t *testing.T) {
	home := t.TempDir()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/a/") {
			http.NotFound(w, r)
			return
		}
		if user, pass, ok := r.BasicAuth(); !ok || user != fakegerrit.Username || pass != fakegerrit.Password {
			http.Error(w, "auth", http.StatusUnauthorized)
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/a/changes/42" {
			http.NotFound(w, r)
			return
		}
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/abandon") {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_, _ = w.Write([]byte(")]}'\n{}\n"))
			return
		}
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/wip") {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_, _ = w.Write([]byte(")]}'\n{}\n"))
			return
		}
		http.Error(w, "not found", http.StatusNotFound)
	}))
	t.Cleanup(ts.Close)
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GER_CONFIG_DIR", "")
	t.Setenv("GERRIT_HOST", "")
	t.Setenv("GERRIT_USERNAME", "")
	t.Setenv("GERRIT_PASSWORD", "")
	writeTestConfig(t, home, ts.URL)

	runCLI(t, "", "", "abandon", "42", "--json").wantOut(t, `"change_id": "42"`)
	runCLI(t, "", "", "set-wip", "42").wantOut(t, "Marked change 42")
}

func TestCovActionsMoreBranches(t *testing.T) {
	setupTestServer(t)
	revertNoRepo := runCLI(t, t.TempDir(), "", "revert")
	if revertNoRepo.code == 0 {
		t.Fatal("revert without repo/change should fail")
	}
	runCLI(t, "", "", "move", "12345", "--branch", "rel", "--keep-votes", "--json").wantCode(t, 0)
	runCLI(t, "", "", "cherry-pick", "12345", "--branch", "rel", "--base", "abc123", "--keep-reviewers", "--allow-conflicts").wantCode(t, 0)
	runCLI(t, "", "", "private", "12345", "-m", "sec", "--json").wantCode(t, 0)
	runCLI(t, "", "", "private", "12345", "--remove", "-m", "public").wantCode(t, 0)
}
