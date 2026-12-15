package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aaronshaf/ger/internal/gerrit"
)

func TestStatusShowDiffAndAutoDetectFromHead(t *testing.T) {
	setupTestServer(t)

	// status
	runCLI(t, "", "", "status").wantCode(t, 0)
	rStatusJSON := runCLI(t, "", "", "status", "--json")
	rStatusJSON.wantCode(t, 0)
	rStatusJSON.wantOut(t, `"connected": true`)

	rStatusXML := runCLI(t, "", "", "status", "--xml")
	rStatusXML.wantCode(t, 0)
	rStatusXML.wantOut(t, "<connected>true</connected>")

	// Create a git repo whose HEAD has the Change-Id matching fixture change 12345.
	repo := initTempGitRepo(t, "feat: test\n\nChange-Id: I0123456789abcdef0123456789abcdef01234567")

	// show auto-detects from HEAD
	rShow := runCLI(t, repo, "", "show", "--json")
	rShow.wantCode(t, 0)
	rShow.wantOut(t, `"number": 12345`, `"feat: add widget caching"`, `"patch_set": 1`)

	rShowXML := runCLI(t, repo, "", "show", "--xml")
	rShowXML.wantCode(t, 0)
	rShowXML.wantOut(t, "<show_result>", "<number>12345</number>", "<patch_set>1</patch_set>")

	rShowPretty := runCLI(t, repo, "", "show")
	rShowPretty.wantCode(t, 0)
	rShowPretty.wantOut(t, "Change 12345", "Bob Reviewer", "caching added")

	// diff auto-detects from HEAD
	rDiff := runCLI(t, repo, "", "diff")
	rDiff.wantCode(t, 0)
	rDiff.wantOut(t, "caching added")

	rDiffFiles := runCLI(t, repo, "", "diff", "--files-only", "--json")
	rDiffFiles.wantCode(t, 0)
	rDiffFiles.wantOut(t, `"src/cache.go"`, `"README.md"`)

	rDiffFile := runCLI(t, repo, "", "diff", "--file", "src/cache.go", "--xml")
	rDiffFile.wantCode(t, 0)
	rDiffFile.wantOut(t, "<diff_result>", "package cache")

	// Mutual exclusivity of --json and --xml
	runCLI(t, repo, "", "show", "--json", "--xml").wantCode(t, 64)
}

func TestListSearchStateVoteTopicReviewers(t *testing.T) {
	srv, _ := setupTestServer(t)

	// list / mine / incoming / team / search
	for _, sub := range []string{"list", "mine", "incoming", "team"} {
		r := runCLI(t, "", "", sub, "--json")
		r.wantCode(t, 0)
		r.wantOut(t, `"number": 12345`)
	}
	runCLI(t, "", "", "list", "--detailed").wantCode(t, 0)
	runCLI(t, "", "", "search", "owner:self", "-n", "10", "--xml").wantCode(t, 0)

	// topic get / set / delete
	rTopicGet := runCLI(t, "", "", "topic", "12345")
	rTopicGet.wantCode(t, 0)
	rTopicGet.wantOut(t, "caching")

	rTopicSet := runCLI(t, "", "", "topic", "12345", "new-topic", "--json")
	rTopicSet.wantCode(t, 0)
	rTopicSet.wantOut(t, `"topic": "new-topic"`)

	rTopicDel := runCLI(t, "", "", "topic", "12345", "--delete", "--xml")
	rTopicDel.wantCode(t, 0)
	rTopicDel.wantOut(t, "<action>deleted</action>")

	// vote with --code-review -1, --verified 1, and BOTH --label Name Val and --label Name=Val!
	rVote := runCLI(t, "", "", "vote", "12345", "--code-review", "-1", "--verified", "1", "--label", "API-Review", "-1", "--label", "QA-Review=2", "-m", "Needs work", "--json")
	rVote.wantCode(t, 0)
	rVote.wantOut(t, `"Code-Review": -1`, `"Verified": 1`, `"API-Review": -1`, `"QA-Review": 2`)

	reviews := srv.GetPostedReviews()
	last := reviews[len(reviews)-1]
	if last.Body.Labels["Code-Review"] != -1 || last.Body.Labels["API-Review"] != -1 || last.Body.Labels["QA-Review"] != 2 {
		t.Errorf("unexpected posted vote labels: %+v", last.Body.Labels)
	}

	// state transitions: set-wip, set-ready, rebase, abandon, restore, submit
	runCLI(t, "", "", "set-wip", "12345", "-m", "wip", "--json").wantCode(t, 0)
	runCLI(t, "", "", "set-ready", "12345", "-m", "ready", "--xml").wantCode(t, 0)
	runCLI(t, "", "", "rebase", "12345", "--allow-conflicts", "--json").wantCode(t, 0)
	runCLI(t, "", "", "abandon", "12345", "-m", "dup", "--json").wantCode(t, 0)
	runCLI(t, "", "", "restore", "12345", "-m", "reopen", "--xml").wantCode(t, 0)
	runCLI(t, "", "", "submit", "12345", "--json").wantCode(t, 0)

	// files & reviewers & add/remove reviewer
	rFiles := runCLI(t, "", "", "files", "12345", "--json")
	rFiles.wantCode(t, 0)
	rFiles.wantOut(t, `"src/cache.go"`)
	rFiles.noOut(t, "/COMMIT_MSG")

	runCLI(t, "", "", "reviewers", "12345", "--xml").wantCode(t, 0)
	runCLI(t, "", "", "add-reviewer", "dev@example.com", "-c", "12345", "--cc", "--notify", "none", "--json").wantCode(t, 0)
	runCLI(t, "", "", "remove-reviewer", "dev@example.com", "-c", "12345", "--xml").wantCode(t, 0)

	// Reject email with --group
	runCLI(t, "", "", "add-reviewer", "--group", "dev@example.com", "-c", "12345").wantCode(t, 64)
}

func TestProjectsGroupsCIAnalyticsAndGitHelpers(t *testing.T) {
	srv, _ := setupTestServer(t)

	// projects & groups
	rProj := runCLI(t, "", "", "projects", "--json")
	rProj.wantCode(t, 0)
	rProj.wantOut(t, `"demo-repo"`, `"other-repo"`)

	runCLI(t, "", "", "groups", "--json").wantCode(t, 0)
	runCLI(t, "", "", "groups-show", "reviewers", "--xml").wantCode(t, 0)
	runCLI(t, "", "", "groups-members", "reviewers", "--json").wantCode(t, 0)

	// retrigger
	rRetrig := runCLI(t, "", "", "retrigger", "12345", "--json")
	rRetrig.wantCode(t, 0)

	// extract-url
	rURL := runCLI(t, "", "", "extract-url", "build-summary-report", "12345", "--json")
	rURL.wantCode(t, 0)
	rURL.wantOut(t, "build-summary-report")

	// build-status success (exit 0)
	rBS := runCLI(t, "", "", "build-status", "12345")
	rBS.wantCode(t, 0)
	rBS.wantOut(t, `{"state":"success"}`)

	// build-status failure with --exit-status (exit 1)
	srv.Messages["12345"] = []gerrit.MessageInfo{
		{ID: "f1", Author: &gerrit.AccountInfo{Name: "CI Bot"}, Date: "2026-01-12 15:00:00", RevisionNumber: 3, Message: "Build Started"},
		{ID: "f2", Author: &gerrit.AccountInfo{Name: "CI Bot"}, Date: "2026-01-12 15:05:00", RevisionNumber: 3, Message: "Patch Set 3: Verified-1\nhttps://jenkins.example.com/job/demo/100//build-summary-report/"},
	}
	rFail := runCLI(t, "", "", "build-status", "12345", "--exit-status")
	rFail.wantCode(t, 1)
	rFail.wantOut(t, `{"state":"failure"}`)

	// build-status 404 returns not_found with exit 0
	r404 := runCLI(t, "", "", "build-status", "99999")
	r404.wantCode(t, 0)
	r404.wantOut(t, `{"state":"not_found"}`)

	// failures finds the Jenkins Verified-1 URL
	rFailures := runCLI(t, "", "", "failures", "12345", "--json")
	rFailures.wantCode(t, 0)
	rFailures.wantOut(t, `"status": "found"`, "demo/100//build-summary-report/")

	// analyze JSON / XML / Markdown / CSV / --output
	rAnalyze := runCLI(t, "", "", "analyze", "--start-date", "2026-01-01", "--end-date", "2026-12-31", "--json")
	rAnalyze.wantCode(t, 0)
	var aOut map[string]any
	if err := json.Unmarshal([]byte(rAnalyze.stdout), &aOut); err != nil {
		t.Fatalf("invalid analyze JSON: %v", err)
	}
	outFile := filepath.Join(t.TempDir(), "report.md")
	runCLI(t, "", "", "analyze", "--markdown", "--output", outFile).wantCode(t, 0)
	data, err := os.ReadFile(outFile)
	if err != nil || !strings.Contains(string(data), "# Contribution Analytics") {
		t.Fatalf("analyze --output failed: err=%v content=%q", err, string(data))
	}

	// install-hook into temp git repo
	repo := initTempGitRepo(t, "init")
	rHook := runCLI(t, repo, "", "install-hook", "--json")
	rHook.wantCode(t, 0)
	rHook.wantOut(t, `"status": "success"`)
	// Second run without --force skips
	rHook2 := runCLI(t, repo, "", "install-hook", "--json")
	rHook2.wantCode(t, 0)
	rHook2.wantOut(t, `"status": "skipped"`)

	// trees in temp git repo
	rTrees := runCLI(t, repo, "", "trees", "--all", "--json")
	rTrees.wantCode(t, 0)
	rTrees.wantOut(t, `"worktrees"`)
}

func TestInteractiveSetup(t *testing.T) {
	srv, home := setupTestServer(t)
	// Remove existing config so setup writes fresh config.
	_ = os.Remove(filepath.Join(home, ".ger", "config.json"))

	stdin := srv.URL + "\nalice\ntest-http-password\nrecheck\n"
	r := runCLI(t, "", stdin, "setup")
	r.wantCode(t, 0)
	r.wantOut(t, "Successfully authenticated", "Configuration saved successfully!")
}

func TestRootWiredNewCommands(t *testing.T) {
	srv, _ := setupTestServer(t)

	// doctor
	rDoc := runCLI(t, "", "", "doctor", "--json")
	rDoc.wantCode(t, 0)
	rDoc.wantOut(t, `"gerrit_auth"`, `"server_version"`)

	// revisions & related
	rRev := runCLI(t, "", "", "revisions", "12345", "--json")
	rRev.wantCode(t, 0)
	rRev.wantOut(t, `"current_patchset": 3`)

	rRel := runCLI(t, "", "", "related", "12345", "--json")
	rRel.wantCode(t, 0)
	rRel.wantOut(t, `"outdated": true`)

	// attention & hashtags
	rAtt := runCLI(t, "", "", "attention", "12345", "--json")
	rAtt.wantCode(t, 0)
	rAtt.wantOut(t, `"Alice Example`)

	rTag := runCLI(t, "", "", "hashtags", "12345", "--json")
	rTag.wantCode(t, 0)
	rTag.wantOut(t, `"perf"`)

	// review with Commander-style `--label Name Value` normalization
	rReview := runCLI(t, "", "", "review", "12345", "--code-review", "2", "--label", "QA-Review", "1", "-m", "LGTM", "--notify", "none", "--json")
	rReview.wantCode(t, 0)
	rReview.wantOut(t, `"Code-Review": 2`, `"QA-Review": 1`, `"notify": "NONE"`)

	reviews := srv.GetPostedReviews()
	last := reviews[len(reviews)-1]
	if last.Body.Labels["Code-Review"] != 2 || last.Body.Labels["QA-Review"] != 1 || last.Body.Notify != "NONE" {
		t.Fatalf("unexpected review POST: %+v", last.Body)
	}
}
