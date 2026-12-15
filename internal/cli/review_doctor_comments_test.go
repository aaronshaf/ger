package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/aaronshaf/ger/internal/apperr"
	"github.com/aaronshaf/ger/internal/gerrit"
	"github.com/aaronshaf/ger/internal/output"
)

func runSingleCmd(t *testing.T, build func(*Env) *cobra.Command, workDir, stdin string, args ...string) cliResult {
	t.Helper()
	var out, errb bytes.Buffer
	env := &Env{
		Stdin:   strings.NewReader(stdin),
		Stdout:  &out,
		Stderr:  &errb,
		WorkDir: workDir,
		Version: "test",
		Sleep:   func(context.Context, time.Duration) error { return nil },
	}
	cmd := build(env)
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	cmd.SetArgs(args)
	cmd.SetOut(env.Stdout)
	cmd.SetErr(env.Stderr)

	execCmd, err := cmd.ExecuteContextC(context.Background())
	if err == nil {
		return cliResult{stdout: out.String(), stderr: errb.String(), code: apperr.ExitOK}
	}
	if errors.Is(err, context.Canceled) {
		return cliResult{stdout: out.String(), stderr: errb.String(), code: apperr.ExitInterrupted}
	}
	if ae, ok := apperr.As(err); ok && ae.Silent {
		return cliResult{stdout: out.String(), stderr: errb.String(), code: apperr.ExitCode(err)}
	}
	if _, ok := apperr.As(err); !ok {
		err = apperr.New(apperr.KindUsage, "%s", strings.TrimPrefix(err.Error(), "Error: "))
	}
	env.reportError(execCmd, err)
	return cliResult{stdout: out.String(), stderr: errb.String(), code: apperr.ExitCode(err)}
}

func TestCommentsThreadedGroupingRobotAndRangeContext(t *testing.T) {
	srv, _ := setupTestServer(t)

	// 1. Default pretty output groups replies under root with `  ↳ ` and marks resolved thread accurately.
	rPretty := runCLI(t, "", "", "comments", "12345")
	rPretty.wantCode(t, 0)
	rPretty.wantOut(t,
		"  ↳ Alice Example • PS2",
		"    Switched to RWMutex in PS2",
		"  ↳ Bob Reviewer • PS3",
		"    Still waiting on benchmark numbers",
	)

	// Thread A root must NOT be stamped [UNRESOLVED] because its reply resolved it;
	// Thread B root MUST be stamped [UNRESOLVED].
	for _, line := range strings.Split(rPretty.stdout, "\n") {
		if strings.Contains(line, "id:c_threadA_root") && strings.Contains(line, "[UNRESOLVED]") {
			t.Errorf("resolved thread A root falsely tagged [UNRESOLVED]: %q", line)
		}
		if strings.Contains(line, "id:c_threadB_root") && !strings.Contains(line, "[UNRESOLVED]") {
			t.Errorf("unresolved thread B root missing [UNRESOLVED]: %q", line)
		}
	}
	rPretty.wantOut(t, "[RESOLVED]")

	// Root must appear before its reply in output.
	idxRootA := strings.Index(rPretty.stdout, "id:c_threadA_root")
	idxReplyA := strings.Index(rPretty.stdout, "id:c_threadA_reply")
	if idxRootA < 0 || idxReplyA < 0 || idxReplyA < idxRootA {
		t.Errorf("expected thread A root before reply (root=%d, reply=%d)", idxRootA, idxReplyA)
	}

	// 2. Filtered --patchset 1 still knows thread A is resolved across patchsets.
	rPS1 := runCLI(t, "", "", "comments", "12345", "--patchset", "1")
	rPS1.wantCode(t, 0)
	for _, line := range strings.Split(rPS1.stdout, "\n") {
		if strings.Contains(line, "id:c_threadA_root") && strings.Contains(line, "[UNRESOLVED]") {
			t.Errorf("--patchset 1 falsely tagged resolved thread A root [UNRESOLVED]: %q", line)
		}
		if strings.Contains(line, "id:c_commit_ps1") && !strings.Contains(line, "[UNRESOLVED]") {
			t.Errorf("--patchset 1 missing [UNRESOLVED] on c_commit_ps1: %q", line)
		}
	}

	// 3. --robot merges robot comments (both with Author and with nil Author -> RobotID).
	srv.RobotComments["12345"]["src/cache.go"] = append(srv.RobotComments["12345"]["src/cache.go"], gerrit.RobotCommentInfo{
		CommentInfo: gerrit.CommentInfo{
			ID:       "rc_nil_author",
			PatchSet: 3,
			Line:     10,
			Message:  "Consider adding context parameter",
			Updated:  "2026-01-12 15:40:00.000000000",
		},
		RobotID: "static-analyzer",
	})
	rRobot := runCLI(t, "", "", "comments", "12345", "--robot", "--json")
	rRobot.wantCode(t, 0)
	var robotResp struct {
		CommentCount int `json:"comment_count"`
		Comments     []struct {
			ID     string `json:"id"`
			Author *struct {
				Name string `json:"name"`
			} `json:"author"`
		} `json:"comments"`
	}
	if err := json.Unmarshal([]byte(rRobot.stdout), &robotResp); err != nil {
		t.Fatal(err)
	}
	if robotResp.CommentCount != 8 {
		t.Fatalf("expected 8 comments with --robot, got %d", robotResp.CommentCount)
	}
	foundNilAuthorBot := false
	for _, c := range robotResp.Comments {
		if c.ID == "rc_nil_author" {
			foundNilAuthorBot = true
			if c.Author == nil || c.Author.Name != "static-analyzer" {
				t.Errorf("expected nil-author robot comment to get RobotID as author name, got %+v", c.Author)
			}
		}
	}
	if !foundNilAuthorBot {
		t.Error("missing rc_nil_author in --robot output")
	}

	// 4. Range-only comment (Line == 0, Range != nil) extracts diff context at StartLine.
	srv.Comments["12345"]["src/cache.go"] = append(srv.Comments["12345"]["src/cache.go"], gerrit.CommentInfo{
		ID:       "c_range_only",
		PatchSet: 3,
		Line:     0,
		Range:    &gerrit.CommentRange{StartLine: 6, EndLine: 7},
		Message:  "Check mutex fields",
		Author:   &gerrit.AccountInfo{Name: "Bob Reviewer"},
		Updated:  "2026-01-12 15:45:00.000000000",
	})
	rRangeJSON := runCLI(t, "", "", "comments", "12345", "--current", "--json")
	rRangeJSON.wantCode(t, 0)
	rRangeJSON.wantOut(t, `"id": "c_range_only"`, `"  mu sync.Mutex"`)

	rRangePretty := runCLI(t, "", "", "comments", "12345", "--current")
	rRangePretty.wantCode(t, 0)
	rRangePretty.wantOut(t, "Lines 6-7:", ">   mu sync.Mutex")
}

func TestReviewCommandAtomicAndBatch(t *testing.T) {
	srv, _ := setupTestServer(t)

	// 1. --ready and --wip together rejected with exit 64.
	runSingleCmd(t, newReviewCmd, "", "", "12345", "--ready", "--wip").wantCode(t, apperr.ExitUsage)

	// 2. No action and empty stdin rejected with exit 64.
	runSingleCmd(t, newReviewCmd, "", "", "12345").wantCode(t, apperr.ExitUsage)

	// 3. Atomic vote + message + --notify none + --ready.
	r1 := runSingleCmd(t, newReviewCmd, "", "", "12345", "--code-review", "2", "-m", "Looks good!", "--notify", "none", "--ready", "--json")
	r1.wantCode(t, 0)
	r1.wantOut(t, `"status": "success"`, `"Code-Review": 2`, `"ready": true`, `"notify": "NONE"`)

	posted := srv.GetPostedReviews()
	if len(posted) != 1 {
		t.Fatalf("expected 1 posted review, got %d", len(posted))
	}
	if posted[0].Revision != "current" || posted[0].Body.Labels["Code-Review"] != 2 ||
		posted[0].Body.Message != "Looks good!" || posted[0].Body.Notify != "NONE" || !posted[0].Body.Ready {
		t.Errorf("unexpected atomic review payload: %+v", posted[0])
	}

	// 4. Piped stdin as message when -m and --batch are omitted + XML output.
	rPipe := runSingleCmd(t, newReviewCmd, "", "Piped review note\n", "12345", "--wip", "--xml")
	rPipe.wantCode(t, 0)
	rPipe.wantOut(t, "<review_result>", "<wip>true</wip>", "<![CDATA[Piped review note]]>")
	posted = srv.GetPostedReviews()
	if len(posted) != 2 || posted[1].Body.Message != "Piped review note" || !posted[1].Body.WorkInProgress {
		t.Errorf("unexpected piped review payload: %+v", posted)
	}

	// 5. --batch + votes coalescing on current patchset (PS3) into a SINGLE POST.
	samePSBatch := `[
		{"in_reply_to": "c_threadB_reply", "message": "Benchmarks added"},
		{"file": "src/cache.go", "line": 12, "message": "Nice cleanup", "unresolved": false}
	]`
	rCoalesce := runSingleCmd(t, newReviewCmd, "", samePSBatch, "12345", "--batch", "--code-review", "2", "--verified", "1", "-m", "Ship it")
	rCoalesce.wantCode(t, 0)
	rCoalesce.wantOut(t, "Comments: 2 posted", "Code-Review +2", "Verified +1", "Message: Ship it")

	posted = srv.GetPostedReviews()
	if len(posted) != 3 {
		t.Fatalf("expected 1 coalesced POST (total 3), got %d", len(posted))
	}
	p3 := posted[2]
	if p3.Revision != "3" || len(p3.Body.Comments["src/cache.go"]) != 2 ||
		p3.Body.Labels["Code-Review"] != 2 || p3.Body.Labels["Verified"] != 1 || p3.Body.Message != "Ship it" {
		t.Errorf("expected coalesced PS3 review POST, got %+v", p3)
	}

	// 6. --batch targeting older patchset (PS1) + votes -> 2 POSTs: PS1 reply first, then labels/message on "current".
	oldPSBatch := `[{"in_reply_to": "c_commit_ps1", "message": "Fixed subject"}]`
	rSplit := runSingleCmd(t, newReviewCmd, "", oldPSBatch, "12345", "--batch", "--code-review", "2", "--label", "API-Review:1", "--notify", "none", "-m", "All addressed", "--json")
	rSplit.wantCode(t, 0)
	rSplit.wantOut(t, `"comment_count": 1`, `"API-Review": 1`)

	posted = srv.GetPostedReviews()
	if len(posted) != 5 {
		t.Fatalf("expected 2 POSTs for older-PS batch + votes (total 5), got %d", len(posted))
	}
	oldPost := posted[3]
	curPost := posted[4]
	if oldPost.Revision != "1" || len(oldPost.Body.Labels) != 0 || oldPost.Body.Notify != "NONE" || len(oldPost.Body.Comments["/COMMIT_MSG"]) != 1 {
		t.Errorf("unexpected older-PS POST: %+v", oldPost)
	}
	if curPost.Revision != "current" || curPost.Body.Labels["Code-Review"] != 2 || curPost.Body.Labels["API-Review"] != 1 ||
		curPost.Body.Message != "All addressed" || curPost.Body.Notify != "NONE" {
		t.Errorf("unexpected current-PS vote POST: %+v", curPost)
	}
}

func TestDoctorCommandHealthyAndFailingAuth(t *testing.T) {
	srv, _ := setupTestServer(t)

	// Build a healthy git repo with matching remote, executable commit-msg hook, and Change-Id on HEAD.
	repo := initTempGitRepo(t, "feat: doctor check\n\nChange-Id: I0123456789abcdef0123456789abcdef01234567")
	addRemote := exec.Command("git", "remote", "add", "origin", srv.URL+"/demo-repo")
	addRemote.Dir = repo
	if out, err := addRemote.CombinedOutput(); err != nil {
		t.Fatalf("git remote add failed: %v\n%s", err, string(out))
	}
	hookPath := filepath.Join(repo, ".git", "hooks", "commit-msg")
	if err := os.MkdirAll(filepath.Dir(hookPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hookPath, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. Healthy repo -> exit 0 in pretty, JSON, and XML.
	rPretty := runSingleCmd(t, newDoctorCmd, repo, "")
	rPretty.wantCode(t, 0)
	rPretty.wantOut(t, "config", "gerrit_auth", "server_version", "git_repo", "git_remote", "commit_msg_hook", "head_change_id", "3.10.0", "installed", "I0123456789abcdef0123456789abcdef01234567")

	rJSON := runSingleCmd(t, newDoctorCmd, repo, "", "--json")
	rJSON.wantCode(t, 0)
	var docResp struct {
		Status string        `json:"status"`
		OK     bool          `json:"ok"`
		Checks []doctorCheck `json:"checks"`
	}
	if err := json.Unmarshal([]byte(rJSON.stdout), &docResp); err != nil {
		t.Fatal(err)
	}
	if !docResp.OK || docResp.Status != "ok" || len(docResp.Checks) != 7 {
		t.Fatalf("unexpected doctor JSON: %+v", docResp)
	}
	for _, c := range docResp.Checks {
		if c.Status != "ok" {
			t.Errorf("expected check %s to be ok, got %+v", c.Name, c)
		}
	}

	rXML := runSingleCmd(t, newDoctorCmd, repo, "", "--xml")
	rXML.wantCode(t, 0)
	rXML.wantOut(t, "<doctor_result>", "<ok>true</ok>", `name="config" status="ok"`, `name="head_change_id" status="ok"`)

	// 2. Failing auth -> exit 1 AND full report is still printed!
	srv.StatusHooks["/accounts/self"] = 401
	rFailPretty := runSingleCmd(t, newDoctorCmd, repo, "")
	rFailPretty.wantCode(t, 1)
	rFailPretty.wantOut(t, "✗ gerrit_auth", "server_version")

	rFailJSON := runSingleCmd(t, newDoctorCmd, repo, "", "--json")
	rFailJSON.wantCode(t, 1)
	if err := json.Unmarshal([]byte(rFailJSON.stdout), &docResp); err != nil {
		t.Fatalf("expected valid JSON even on exit 1: %v\n%s", err, rFailJSON.stdout)
	}
	if docResp.OK || docResp.Status != "fail" {
		t.Errorf("expected fail doctor JSON, got %+v", docResp)
	}

	rFailXML := runSingleCmd(t, newDoctorCmd, repo, "", "--xml")
	rFailXML.wantCode(t, 1)
	rFailXML.wantOut(t, "<doctor_result>", "<ok>false</ok>", `name="gerrit_auth" status="fail"`)

	// 3. Warnings (non-git dir, world-readable config) still exit 0.
	delete(srv.StatusHooks, "/accounts/self")
	cfgFile := filepath.Join(os.Getenv("HOME"), ".ger", "config.json")
	if err := os.Chmod(cfgFile, 0o644); err != nil {
		t.Fatal(err)
	}
	nonRepo := t.TempDir()
	rWarn := runSingleCmd(t, newDoctorCmd, nonRepo, "", "--json")
	rWarn.wantCode(t, 0)
	if err := json.Unmarshal([]byte(rWarn.stdout), &docResp); err != nil {
		t.Fatal(err)
	}
	if !docResp.OK || docResp.Status != "warn" {
		t.Errorf("expected ok=true, status=warn for non-fatal warnings, got %+v", docResp)
	}
}

func TestAnalyticsRuneSafeTruncation(t *testing.T) {
	res := analyticsResult{
		TotalMerged: 3,
		ByRepo: []repoStats{
			{Name: strings.Repeat("α", 40) + "/repo-日本語", Count: 2},
		},
		ByAuthor: []authorStats{
			{Name: "Joséphine-Élodie " + strings.Repeat("é", 20), Count: 3},
		},
		Timeline: []monthStats{{Month: "2026-01", Count: 3}},
	}
	res.DateRange.Start = "2026-01-01"
	res.DateRange.End = "2026-12-31"

	rendered := renderAnalyticsTerminal(output.Styler{}, res)
	if !utf8.ValidString(rendered) {
		t.Fatalf("renderAnalyticsTerminal produced invalid UTF-8:\n%q", rendered)
	}
	if !strings.Contains(rendered, "...") {
		t.Errorf("expected ellipsis truncation in rendered analytics:\n%s", rendered)
	}
}

func TestReviewBatchOlderPatchsetTagDoesNotSendEmptyCurrentPost(t *testing.T) {
	srv, _ := setupTestServer(t)
	batchJSON := `[{"in_reply_to":"c_commit_ps1","message":"Done on PS1"}]`
	r := runCLI(t, "", batchJSON, "review", "12345", "--batch", "--tag", "autogenerated:tool", "--json")
	r.wantCode(t, 0)

	reviews := srv.GetPostedReviews()
	if len(reviews) != 1 {
		t.Fatalf("expected exactly 1 review POST (no spurious empty current POST), got %d: %+v", len(reviews), reviews)
	}
	if reviews[0].Revision != "1" || reviews[0].Body.Tag != "autogenerated:tool" {
		t.Fatalf("unexpected review POST: %+v", reviews[0])
	}
}
