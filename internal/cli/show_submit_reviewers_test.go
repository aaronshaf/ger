package cli

import (
	"testing"

	"github.com/aaronshaf/ger/internal/fakegerrit"
	"github.com/aaronshaf/ger/internal/gerrit"
)

func countRequests(srv *fakegerrit.Server, match func(fakegerrit.RequestLog) bool) int {
	n := 0
	for _, r := range srv.GetRequests() {
		if match(r) {
			n++
		}
	}
	return n
}

func hasGET(srv *fakegerrit.Server, path string) bool {
	return countRequests(srv, func(r fakegerrit.RequestLog) bool {
		return r.Method == "GET" && r.Path == path
	}) > 0
}

func TestShowPrettyRendersRichMetadata(t *testing.T) {
	setupTestServer(t)

	r := runCLI(t, "", "", "show", "12345")
	r.wantCode(t, 0)
	r.wantOut(t,
		"Patchset: 3 (3 total)",
		"Submittable: yes",
		"Unresolved comments: 3",
		"Hashtags: cache, perf",
		"Labels: Code-Review: +2 (Bob Reviewer), Verified: +1 (CI Bot)",
		"✅ Submit Requirements:",
		"✓ Code-Review",
		"✓ Verified",
		"👀 Attention Set:",
		"Alice Example: Bob Reviewer replied on the change",
	)
}

func TestShowPrettyRendersUnsatisfiedSubmitRequirement(t *testing.T) {
	srv, _ := setupTestServer(t)
	srv.Changes["12345"].SubmitRequirements = append(srv.Changes["12345"].SubmitRequirements, gerrit.SubmitRequirementResultInfo{
		Name:        "QA-Review",
		Description: "Needs QA sign-off",
		Status:      "UNSATISFIED",
	})

	r := runCLI(t, "", "", "show", "12345")
	r.wantCode(t, 0)
	r.wantOut(t, "✗ QA-Review: Needs QA sign-off")
}

func TestShowJSONRendersRichMetadataFromDetailOnly(t *testing.T) {
	srv, _ := setupTestServer(t)

	r := runCLI(t, "", "", "show", "12345", "--json")
	r.wantCode(t, 0)
	r.wantOut(t,
		`"patchset": 3`,
		`"patchsets": 3`,
		`"submittable": true`,
		`"unresolved_comment_count": 3`,
		`"hashtags"`,
		`"labels"`,
		`"submit_requirements"`,
		`"attention_set"`,
		`"Bob Reviewer replied on the change"`,
	)

	if !hasGET(srv, "/a/changes/12345/detail") {
		t.Error("show did not call /detail")
	}
	listCalls := countRequests(srv, func(r fakegerrit.RequestLog) bool {
		return r.Method == "GET" && r.Path == "/a/changes/"
	})
	if listCalls != 0 {
		t.Errorf("show made %d list (/changes/?q=) calls, want 0", listCalls)
	}
}

func TestShowXMLRendersRichMetadataAndDiffContext(t *testing.T) {
	_, _ = setupTestServer(t)

	r := runCLI(t, "", "", "show", "12345", "--xml")
	r.wantCode(t, 0)
	r.wantOut(t,
		"<patchset>3</patchset>",
		"<hashtags>",
		"<labels>",
		"<name><![CDATA[Code-Review]]></name>",
		"<submit_requirements>",
		"<submit_requirement>",
		"<attention_set>",
		"<reason>",
		"<diff_context>",
		"<target_line>",
	)
}

func TestShowNoDiffSkipsPatchFetch(t *testing.T) {
	srv, _ := setupTestServer(t)

	pretty := runCLI(t, "", "", "show", "12345", "--no-diff")
	pretty.wantCode(t, 0)
	pretty.noOut(t, "🔍 Diff:", "caching added")
	pretty.wantOut(t, "Change 12345")

	jsonRes := runCLI(t, "", "", "show", "12345", "--no-diff", "--json")
	jsonRes.wantCode(t, 0)
	jsonRes.wantOut(t, `"diff": ""`)
	jsonRes.noOut(t, "caching added")

	xmlRes := runCLI(t, "", "", "show", "12345", "--no-diff", "--xml")
	xmlRes.wantCode(t, 0)
	xmlRes.noOut(t, "caching added")

	patchCalls := countRequests(srv, func(r fakegerrit.RequestLog) bool {
		return r.Path == "/a/changes/12345/revisions/current/patch"
	})
	if patchCalls != 0 {
		t.Errorf("--no-diff fetched the patch %d times, want 0", patchCalls)
	}
}

func TestShowPatchsetFetchesRequestedRevision(t *testing.T) {
	srv, _ := setupTestServer(t)

	r := runCLI(t, "", "", "show", "12345", "--patchset", "2", "--json")
	r.wantCode(t, 0)

	if !hasGET(srv, "/a/changes/12345/revisions/2/patch") {
		t.Error("--patchset 2 did not fetch revisions/2/patch")
	}
	if !hasGET(srv, "/a/changes/12345/detail") {
		t.Error("show did not call /detail alongside --patchset")
	}
}

func TestShowRejectsNonPositivePatchset(t *testing.T) {
	setupTestServer(t)

	runCLI(t, "", "", "show", "12345", "--patchset", "0").wantCode(t, 64)
	runCLI(t, "", "", "show", "12345", "--patchset", "-1").wantCode(t, 64)
}

func TestSubmitBlockedByCustomSubmitRequirement(t *testing.T) {
	srv, _ := setupTestServer(t)
	ch := srv.Changes["12345"]
	f := false
	ch.Submittable = &f
	ch.SubmitRequirements = append(ch.SubmitRequirements, gerrit.SubmitRequirementResultInfo{
		Name:        "QA-Review",
		Description: "Needs QA sign-off",
		Status:      "UNSATISFIED",
	})

	pretty := runCLI(t, "", "", "submit", "12345")
	pretty.wantCode(t, 1)
	pretty.wantErr(t, `Unsatisfied submit requirement "QA-Review": Needs QA sign-off`)

	jsonRes := runCLI(t, "", "", "submit", "12345", "--json")
	jsonRes.wantCode(t, 1)
	jsonRes.wantOut(t, `"status": "error"`, `"submittable": false`, "QA-Review", "Needs QA sign-off")

	xmlRes := runCLI(t, "", "", "submit", "12345", "--xml")
	xmlRes.wantCode(t, 1)
	xmlRes.wantOut(t, "<submit_result>", "<reason>", "QA-Review")

	submitCalls := countRequests(srv, func(r fakegerrit.RequestLog) bool {
		return r.Method == "POST" && r.Path == "/a/changes/12345/submit"
	})
	if submitCalls != 0 {
		t.Errorf("blocked submit posted %d submit requests, want 0", submitCalls)
	}
}

func TestSubmitFallsBackToLabelChecksWithoutSubmitRequirements(t *testing.T) {
	srv, _ := setupTestServer(t)
	ch := srv.Changes["12345"]
	f := false
	ch.Submittable = &f
	ch.SubmitRequirements = nil
	ch.Labels["Code-Review"].Approved = nil

	r := runCLI(t, "", "", "submit", "12345", "--json")
	r.wantCode(t, 1)
	r.wantOut(t, "Missing Code-Review+2 approval")
}

func TestReviewersShowApprovals(t *testing.T) {
	setupTestServer(t)

	pretty := runCLI(t, "", "", "reviewers", "12345")
	pretty.wantCode(t, 0)
	pretty.wantOut(t, "Bob Reviewer <bob@example.com>  [Code-Review:+2]")
	pretty.noOut(t, "Verified")

	jsonRes := runCLI(t, "", "", "reviewers", "12345", "--json")
	jsonRes.wantCode(t, 0)
	jsonRes.wantOut(t, `"approvals"`, `"Code-Review": "+2"`)

	xmlRes := runCLI(t, "", "", "reviewers", "12345", "--xml")
	xmlRes.wantCode(t, 0)
	xmlRes.wantOut(t, "<approvals>", `<approval label="Code-Review"><![CDATA[+2]]></approval>`)
}

func TestFilesPatchsetAndBaseReturnsBaseDiffedFiles(t *testing.T) {
	srv, _ := setupTestServer(t)

	r := runCLI(t, "", "", "files", "12345", "--patchset", "3", "--base", "2", "--json")
	r.wantCode(t, 0)
	r.wantOut(t, `"src/cache.go"`)
	r.noOut(t, "README.md", "/COMMIT_MSG")

	baseCalls := countRequests(srv, func(req fakegerrit.RequestLog) bool {
		return req.Method == "GET" && req.Path == "/a/changes/12345/revisions/3/files" && req.Query == "base=2"
	})
	if baseCalls != 1 {
		t.Errorf("files --patchset 3 --base 2 made %d matching requests, want 1", baseCalls)
	}

	runCLI(t, "", "", "files", "12345", "--patchset", "0").wantCode(t, 64)
}

func TestSummarizeLabelsRejectionPrecedence(t *testing.T) {
	labels := map[string]*gerrit.LabelInfo{
		"Code-Review": {
			Approved: &gerrit.AccountInfo{Name: "Alice"},
			Rejected: &gerrit.AccountInfo{Name: "Bob"},
			All: []gerrit.ApprovalInfo{
				{AccountInfo: gerrit.AccountInfo{Name: "Alice"}, Value: 2},
				{AccountInfo: gerrit.AccountInfo{Name: "Bob"}, Value: -2},
			},
		},
		"Legacy-Label": {
			Approved: &gerrit.AccountInfo{Name: "Alice"},
			Rejected: &gerrit.AccountInfo{Name: "Bob"},
		},
	}
	got := summarizeLabels(labels)
	if len(got) != 2 {
		t.Fatalf("expected 2 summarized labels, got %+v", got)
	}
	if got[0].Name != "Code-Review" || got[0].Score != -2 {
		t.Errorf("Code-Review with +2 and -2 should summarize to -2, got %+v", got[0])
	}
	if got[1].Name != "Legacy-Label" || got[1].Score != -2 || len(got[1].Votes) != 1 || got[1].Votes[0].Name != "Bob" {
		t.Errorf("Legacy-Label holder should match Rejected (-2 by Bob), got %+v", got[1])
	}
}
