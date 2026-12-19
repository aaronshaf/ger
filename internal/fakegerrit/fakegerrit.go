// Package fakegerrit provides an in-memory HTTP Gerrit test server using
// synthetic data only, recording all write requests for assertions.
package fakegerrit

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/aaronshaf/ger/internal/gerrit"
)

const (
	Username = "alice"
	Password = "test-http-password" //nolint:gosec // test fixture credential for in-memory fake Gerrit server
)

// PostedReview records a POST /a/changes/{id}/revisions/{rev}/review request.
type PostedReview struct {
	ChangeID string
	Revision string
	Body     gerrit.ReviewInput
}

// RequestLog records a single HTTP request received by the fake server.
type RequestLog struct {
	Method string
	Path   string
	Query  string
	Body   string
}

// Server is an in-memory fake Gerrit REST server.
type Server struct {
	*httptest.Server

	mu                sync.Mutex
	Changes           map[string]*gerrit.ChangeInfo
	Comments          map[string]map[string][]gerrit.CommentInfo
	Drafts            map[string]map[string][]gerrit.CommentInfo
	PortedComments    map[string]map[string][]gerrit.CommentInfo
	RobotComments     map[string]map[string][]gerrit.RobotCommentInfo
	Files             map[string]map[string]gerrit.FileInfo
	FileContents      map[string]string // key: "<path>" or "parent<n>:<path>"
	Mergeable         map[string]*gerrit.MergeableInfo
	BaseFiles         map[string]map[string]gerrit.FileInfo // key: "<num>:<base>"
	FileDiffs         map[string]*gerrit.FileDiffContent
	BaseFileDiffs     map[string]*gerrit.FileDiffContent // key: "<base>:<path>"
	Patches           map[string]string
	Messages          map[string][]gerrit.MessageInfo
	Reviewers         map[string][]gerrit.ReviewerListItem
	Suggestions       []gerrit.SuggestedReviewer
	CommitMessages    map[string]string
	Topics            map[string]string
	Hashtags          map[string][]string
	AttentionSet      map[string]map[string]gerrit.AttentionSetEntry
	RelatedChanges    map[string]*gerrit.RelatedChangesInfo
	SubmittedTogether map[string]*gerrit.SubmittedTogetherInfo
	Projects          map[string]gerrit.ProjectInfo
	Groups            map[string]gerrit.GroupDetailInfo
	CommitMsgHook     string

	Requests      []RequestLog
	PostedReviews []PostedReview
	StatusHooks   map[string]int // optional path-substring -> HTTP status override
}

// New starts a new fake Gerrit server populated with rich synthetic fixtures.
func New() *Server {
	s := &Server{
		Changes:           map[string]*gerrit.ChangeInfo{},
		Comments:          map[string]map[string][]gerrit.CommentInfo{},
		Drafts:            map[string]map[string][]gerrit.CommentInfo{},
		PortedComments:    map[string]map[string][]gerrit.CommentInfo{},
		RobotComments:     map[string]map[string][]gerrit.RobotCommentInfo{},
		Files:             map[string]map[string]gerrit.FileInfo{},
		FileContents:      map[string]string{},
		Mergeable:         map[string]*gerrit.MergeableInfo{},
		BaseFiles:         map[string]map[string]gerrit.FileInfo{},
		FileDiffs:         map[string]*gerrit.FileDiffContent{},
		BaseFileDiffs:     map[string]*gerrit.FileDiffContent{},
		Patches:           map[string]string{},
		Messages:          map[string][]gerrit.MessageInfo{},
		Reviewers:         map[string][]gerrit.ReviewerListItem{},
		Topics:            map[string]string{},
		Hashtags:          map[string][]string{},
		AttentionSet:      map[string]map[string]gerrit.AttentionSetEntry{},
		RelatedChanges:    map[string]*gerrit.RelatedChangesInfo{},
		SubmittedTogether: map[string]*gerrit.SubmittedTogetherInfo{},
		Projects:          map[string]gerrit.ProjectInfo{},
		Groups:            map[string]gerrit.GroupDetailInfo{},
		StatusHooks:       map[string]int{},
		CommitMsgHook:     "#!/bin/sh\necho 'Change-Id: I1111111111111111111111111111111111111111' >> \"$1\"\n",
	}
	s.seedDefaults()
	s.Server = httptest.NewServer(http.HandlerFunc(s.handle))
	return s
}

func (s *Server) seedDefaults() {
	submittable := true
	unresolvedCount := 3
	ch := &gerrit.ChangeInfo{
		ID:                     "demo-repo~main~I0123456789abcdef0123456789abcdef01234567",
		Project:                "demo-repo",
		Branch:                 "main",
		ChangeID:               "I0123456789abcdef0123456789abcdef01234567",
		Subject:                "feat: add widget caching",
		Status:                 "NEW",
		Created:                "2026-01-10 10:00:00.000000000",
		Updated:                "2026-01-12 15:30:00.000000000",
		Insertions:             45,
		Deletions:              8,
		Number:                 12345,
		Owner:                  &gerrit.AccountInfo{AccountID: 1001, Name: "Alice Example", Email: "alice@example.com", Username: "alice"},
		Submittable:            &submittable,
		CurrentRevision:        "rev3sha",
		Topic:                  "caching",
		Hashtags:               []string{"perf", "cache"},
		UnresolvedCommentCount: &unresolvedCount,
		Labels: map[string]*gerrit.LabelInfo{
			"Code-Review": {
				Approved: &gerrit.AccountInfo{AccountID: 1002, Name: "Bob Reviewer"},
				All: []gerrit.ApprovalInfo{
					{AccountInfo: gerrit.AccountInfo{AccountID: 1002, Name: "Bob Reviewer", Email: "bob@example.com"}, Value: 2},
				},
			},
			"Verified": {
				Approved: &gerrit.AccountInfo{AccountID: 1003, Name: "CI Bot"},
				All: []gerrit.ApprovalInfo{
					{AccountInfo: gerrit.AccountInfo{AccountID: 1003, Name: "CI Bot", Email: "ci@example.com"}, Value: 1},
				},
			},
		},
		Revisions: map[string]*gerrit.RevisionInfo{
			"rev1sha": {
				Number:   1,
				Kind:     "REWORK",
				Created:  "2026-01-10 10:00:00.000000000",
				Uploader: &gerrit.AccountInfo{AccountID: 1001, Name: "Alice Example", Email: "alice@example.com"},
				Ref:      "refs/changes/45/12345/1",
				Commit:   &gerrit.CommitInfo{Commit: "rev1sha", Subject: "feat: add widget caching"},
			},
			"rev2sha": {
				Number:      2,
				Kind:        "REWORK",
				Created:     "2026-01-11 09:00:00.000000000",
				Uploader:    &gerrit.AccountInfo{AccountID: 1001, Name: "Alice Example", Email: "alice@example.com"},
				Ref:         "refs/changes/45/12345/2",
				Description: "Switch to RWMutex",
				Commit:      &gerrit.CommitInfo{Commit: "rev2sha", Subject: "feat: add widget caching"},
			},
			"rev3sha": {
				Number:      3,
				Kind:        "TRIVIAL_REBASE",
				Created:     "2026-01-12 15:30:00.000000000",
				Uploader:    &gerrit.AccountInfo{AccountID: 1001, Name: "Alice Example", Email: "alice@example.com"},
				Ref:         "refs/changes/45/12345/3",
				Description: "Rebase onto main",
				Commit:      &gerrit.CommitInfo{Commit: "rev3sha", Subject: "feat: add widget caching"},
			},
		},
		Reviewers: map[string][]gerrit.AccountInfo{
			"REVIEWER": {{AccountID: 1002, Name: "Bob Reviewer", Email: "bob@example.com", Username: "bob"}},
			"CC":       {{AccountID: 1004, Name: "Carol CC", Email: "carol@example.com", Username: "carol"}},
		},
		AttentionSet: map[string]gerrit.AttentionSetEntry{
			"1001": {
				Account:    gerrit.AccountInfo{AccountID: 1001, Name: "Alice Example", Email: "alice@example.com", Username: "alice"},
				LastUpdate: "2026-01-12 08:00:00.000000000",
				Reason:     "Bob Reviewer replied on the change",
			},
		},
		SubmitRequirements: []gerrit.SubmitRequirementResultInfo{
			{
				Name:        "Code-Review",
				Description: "At least one maximum vote for label 'Code-Review' is required",
				Status:      "SATISFIED",
				SubmittabilityExpressionResult: &gerrit.SubmitRequirementExpressionResult{
					Expression:   "label:Code-Review=MAX -label:Code-Review=MIN",
					Fulfilled:    true,
					Status:       "PASS",
					PassingAtoms: []string{"label:Code-Review=MAX"},
				},
			},
			{
				Name:        "Verified",
				Description: "CI verification required",
				Status:      "SATISFIED",
				SubmittabilityExpressionResult: &gerrit.SubmitRequirementExpressionResult{
					Expression:   "label:Verified=+1",
					Fulfilled:    true,
					Status:       "PASS",
					PassingAtoms: []string{"label:Verified=+1"},
				},
			},
		},
	}
	s.Changes["12345"] = ch
	s.Changes[ch.ChangeID] = ch

	t := true
	f := false
	sc := 4
	ec := 18
	s.Comments["12345"] = map[string][]gerrit.CommentInfo{
		"/COMMIT_MSG": {
			{
				ID:         "c_commit_ps1",
				PatchSet:   1,
				Line:       3,
				Message:    "Please clarify commit subject",
				Author:     &gerrit.AccountInfo{AccountID: 1002, Name: "Bob Reviewer", Email: "bob@example.com"},
				Updated:    "2026-01-10 11:00:00.000000000",
				Unresolved: &t,
			},
		},
		"/PATCHSET_LEVEL": {
			{
				ID:         "c_ps_level_ps2",
				PatchSet:   2,
				Message:    "Overall structure looks good, one question about retries.",
				Author:     &gerrit.AccountInfo{AccountID: 1002, Name: "Bob Reviewer", Email: "bob@example.com"},
				Updated:    "2026-01-11 09:00:00.000000000",
				Unresolved: &t,
			},
		},
		"src/cache.go": {
			// Thread A: opened on PS1 (unresolved: true), resolved on PS2 (unresolved: false) -> RESOLVED
			{
				ID:         "c_threadA_root",
				PatchSet:   1,
				Line:       10,
				Side:       "REVISION",
				Message:    "Use sync.RWMutex here",
				Author:     &gerrit.AccountInfo{AccountID: 1002, Name: "Bob Reviewer", Email: "bob@example.com"},
				Updated:    "2026-01-10 12:00:00.000000000",
				Unresolved: &t,
			},
			{
				ID:         "c_threadA_reply",
				PatchSet:   2,
				Line:       10,
				Side:       "REVISION",
				InReplyTo:  "c_threadA_root",
				Message:    "Switched to RWMutex in PS2",
				Author:     &gerrit.AccountInfo{AccountID: 1001, Name: "Alice Example", Email: "alice@example.com"},
				Updated:    "2026-01-11 10:00:00.000000000",
				Unresolved: &f,
			},
			// Thread B: opened on PS2 with range & side=PARENT, still unresolved on PS3 -> UNRESOLVED
			{
				ID:       "c_threadB_root",
				PatchSet: 2,
				Line:     25,
				Side:     "PARENT",
				Range: &gerrit.CommentRange{
					StartLine:      24,
					EndLine:        25,
					StartCharacter: &sc,
					EndCharacter:   &ec,
				},
				Message:    "Why remove the fallback path?",
				Author:     &gerrit.AccountInfo{AccountID: 1002, Name: "Bob Reviewer", Email: "bob@example.com"},
				Updated:    "2026-01-11 12:00:00.000000000",
				Unresolved: &t,
			},
			{
				ID:         "c_threadB_reply",
				PatchSet:   3,
				Line:       25,
				Side:       "PARENT",
				InReplyTo:  "c_threadB_root",
				Message:    "Still waiting on benchmark numbers",
				Author:     &gerrit.AccountInfo{AccountID: 1002, Name: "Bob Reviewer", Email: "bob@example.com"},
				Updated:    "2026-01-12 08:00:00.000000000",
				Unresolved: &t,
			},
		},
	}

	s.Files["12345"] = map[string]gerrit.FileInfo{
		"/COMMIT_MSG":  {Status: "A", LinesInserted: 5},
		"src/cache.go": {Status: "M", LinesInserted: 42, LinesDeleted: 7},
		"README.md":    {Status: "M", LinesInserted: 3, LinesDeleted: 1},
	}

	s.FileDiffs["src/cache.go"] = &gerrit.FileDiffContent{
		Content: []gerrit.DiffContentSection{
			{AB: []string{"package cache", "", "import \"sync\"", "", "type Store struct {", "  mu sync.Mutex", "  data map[string]string", "}", "", "func (s *Store) Get(k string) string {", "  s.mu.Lock()", "  defer s.mu.Unlock()", "  return s.data[k]", "}"}},
		},
	}

	s.Patches["12345"] = "diff --git a/src/cache.go b/src/cache.go\nindex 111..222 100644\n--- a/src/cache.go\n+++ b/src/cache.go\n@@ -1,3 +1,4 @@\n package cache\n+// caching added\n"

	s.Messages["12345"] = []gerrit.MessageInfo{
		{
			ID:             "m1",
			Author:         &gerrit.AccountInfo{AccountID: 1003, Name: "CI Bot", Email: "ci@example.com"},
			Date:           "2026-01-12 14:00:00.000000000",
			RevisionNumber: 3,
			Message:        "Patch Set 3:\n\nBuild Started https://jenkins.example.com/job/demo/99/",
		},
		{
			ID:             "m2",
			Author:         &gerrit.AccountInfo{AccountID: 1003, Name: "CI Bot", Email: "ci@example.com"},
			Date:           "2026-01-12 14:15:00.000000000",
			RevisionNumber: 3,
			Message:        "Patch Set 3: Verified+1\n\nBuild Successful\nhttps://jenkins.example.com/job/demo/99/build-summary-report/",
		},
	}

	s.Reviewers["12345"] = []gerrit.ReviewerListItem{
		{
			AccountID: 1002,
			Name:      "Bob Reviewer",
			Email:     "bob@example.com",
			Username:  "bob",
			Approvals: map[string]string{"Code-Review": "+2", "Verified": " 0"},
		},
	}

	s.Topics["12345"] = "caching"
	s.Hashtags["12345"] = []string{"cache", "perf"}
	s.AttentionSet["12345"] = map[string]gerrit.AttentionSetEntry{
		"1001": ch.AttentionSet["1001"],
	}
	s.RelatedChanges["12345"] = &gerrit.RelatedChangesInfo{
		Changes: []gerrit.RelatedChangeAndCommitInfo{
			{
				Project:               "demo-repo",
				ChangeID:              "I9999999999999999999999999999999999999999",
				ChangeNumber:          12346,
				RevisionNumber:        1,
				CurrentRevisionNumber: 2,
				Status:                "NEW",
				Commit:                &gerrit.CommitInfo{Commit: "childsha", Subject: "feat: wire widget cache into HTTP handler"},
			},
			{
				Project:               "demo-repo",
				ChangeID:              ch.ChangeID,
				ChangeNumber:          12345,
				RevisionNumber:        3,
				CurrentRevisionNumber: 3,
				Status:                "NEW",
				Commit:                &gerrit.CommitInfo{Commit: "rev3sha", Subject: ch.Subject},
			},
			{
				Project:               "demo-repo",
				ChangeID:              "I0000000000000000000000000000000000000001",
				ChangeNumber:          12344,
				RevisionNumber:        2,
				CurrentRevisionNumber: 2,
				Status:                "MERGED",
				Commit:                &gerrit.CommitInfo{Commit: "parentsha", Subject: "refactor: prepare store interface"},
			},
		},
	}
	s.SubmittedTogether["12345"] = &gerrit.SubmittedTogetherInfo{
		Changes: []gerrit.ChangeInfo{*ch},
	}
	s.RobotComments["12345"] = map[string][]gerrit.RobotCommentInfo{
		"src/cache.go": {
			{
				CommentInfo: gerrit.CommentInfo{
					ID:       "rc_lint_ps3",
					PatchSet: 3,
					Line:     6,
					Message:  "Exported struct Store should have a doc comment",
					Author:   &gerrit.AccountInfo{AccountID: 1003, Name: "Lint Bot"},
					Updated:  "2026-01-12 15:35:00.000000000",
				},
				RobotID:    "golangci-lint",
				RobotRunID: "run-99",
			},
		},
	}
	s.Drafts["12345"] = map[string][]gerrit.CommentInfo{
		"src/cache.go": {
			{
				ID:         "d_ps3_1",
				PatchSet:   3,
				Line:       11,
				Message:    "Draft: consider TTL eviction",
				Author:     &gerrit.AccountInfo{AccountID: 1001, Name: "Alice Example", Email: "alice@example.com"},
				Updated:    "2026-01-12 16:00:00.000000000",
				Unresolved: &t,
			},
		},
	}
	s.PortedComments["12345"] = map[string][]gerrit.CommentInfo{
		"src/cache.go": {
			{
				ID:         "c_threadB_root",
				PatchSet:   2,
				Line:       28,
				Side:       "REVISION",
				Message:    "Why remove the fallback path?",
				Author:     &gerrit.AccountInfo{AccountID: 1002, Name: "Bob Reviewer", Email: "bob@example.com"},
				Updated:    "2026-01-11 12:00:00.000000000",
				Unresolved: &t,
			},
		},
	}
	s.FileContents["src/cache.go"] = "package cache\n\nimport \"sync\"\n\ntype Store struct {\n  mu sync.RWMutex\n}\n"
	s.FileContents["parent1:src/cache.go"] = "package cache\n\nimport \"sync\"\n\ntype Store struct {\n  mu sync.Mutex\n}\n"
	s.Mergeable["12345"] = &gerrit.MergeableInfo{
		SubmitType: "CHERRY_PICK",
		Strategy:   "recursive",
		Mergeable:  true,
	}
	s.BaseFiles["12345:2"] = map[string]gerrit.FileInfo{
		"src/cache.go": {Status: "M", LinesInserted: 4, LinesDeleted: 1},
	}
	s.BaseFileDiffs["2:src/cache.go"] = &gerrit.FileDiffContent{
		Content: []gerrit.DiffContentSection{
			{AB: []string{"package cache", "", "import \"sync\"", ""}},
			{A: []string{"  mu sync.Mutex"}, B: []string{"  mu sync.RWMutex"}},
			{AB: []string{"  data map[string]string", "}"}},
		},
	}

	s.Projects["demo-repo"] = gerrit.ProjectInfo{ID: "demo-repo", Name: "demo-repo", Parent: "All-Projects", State: "ACTIVE"}
	s.Projects["other-repo"] = gerrit.ProjectInfo{ID: "other-repo", Name: "other-repo", Parent: "All-Projects", State: "ACTIVE"}

	gid := 42
	vis := true
	s.Groups["reviewers"] = gerrit.GroupDetailInfo{
		GroupInfo: gerrit.GroupInfo{
			ID:          "uuid-reviewers",
			Name:        "reviewers",
			Description: "Core reviewers",
			Owner:       "Administrators",
			GroupID:     &gid,
			Options:     &gerrit.GroupOptions{VisibleToAll: &vis},
		},
		Members: []gerrit.AccountInfo{
			{AccountID: 1002, Name: "Bob Reviewer", Email: "bob@example.com", Username: "bob"},
		},
	}
}

// ConfigJSON returns a ~/.ger/config.json pointing at this fake server.
func (s *Server) ConfigJSON() string {
	b, _ := json.MarshalIndent(map[string]string{
		"host":             s.URL,
		"username":         Username,
		"password":         Password,
		"retriggerComment": "recheck",
	}, "", "  ")
	return string(b)
}

func (s *Server) writeGerritJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write([]byte(")]}'\n"))
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) lookupChangeLocked(id string) *gerrit.ChangeInfo {
	if ch, ok := s.Changes[id]; ok {
		return ch
	}
	return nil
}

func (s *Server) canonicalNumLocked(id string) string {
	if ch := s.lookupChangeLocked(id); ch != nil {
		return fmt.Sprintf("%d", ch.Number)
	}
	return id
}

func (s *Server) handle(w http.ResponseWriter, r *http.Request) {
	bodyBytes, _ := io.ReadAll(r.Body)

	s.mu.Lock()
	defer s.mu.Unlock()

	s.Requests = append(s.Requests, RequestLog{
		Method: r.Method,
		Path:   r.URL.Path,
		Query:  r.URL.RawQuery,
		Body:   string(bodyBytes),
	})

	for sub, code := range s.StatusHooks {
		if strings.Contains(r.URL.Path, sub) {
			http.Error(w, fmt.Sprintf("simulated %d", code), code)
			return
		}
	}

	if r.URL.Path == "/tools/hooks/commit-msg" || r.URL.Path == "/a/tools/hooks/commit-msg" {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte(s.CommitMsgHook))
		return
	}

	// Authenticate /a/ endpoints
	if strings.HasPrefix(r.URL.Path, "/a/") {
		user, pass, ok := r.BasicAuth()
		if !ok || user != Username || pass != Password {
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
	}

	p := strings.TrimPrefix(r.URL.EscapedPath(), "/a")

	switch {
	case p == "/accounts/self":
		s.writeGerritJSON(w, gerrit.AccountInfo{AccountID: 1001, Name: "Alice Example", Email: "alice@example.com", Username: "alice"})
		return
	case p == "/config/server/version":
		s.writeGerritJSON(w, "3.10.0")
		return
	case p == "/projects/":
		s.writeGerritJSON(w, s.Projects)
		return
	case p == "/groups/":
		out := map[string]gerrit.GroupInfo{}
		for name, g := range s.Groups {
			out[name] = g.GroupInfo
		}
		s.writeGerritJSON(w, out)
		return
	case strings.HasPrefix(p, "/groups/"):
		rest := strings.TrimPrefix(p, "/groups/")
		if strings.HasSuffix(rest, "/detail") {
			gid, _ := url.PathUnescape(strings.TrimSuffix(rest, "/detail"))
			if g, ok := s.Groups[gid]; ok {
				s.writeGerritJSON(w, g)
				return
			}
			http.Error(w, "Not found", http.StatusNotFound)
			return
		}
		if strings.HasSuffix(rest, "/members/") {
			gid, _ := url.PathUnescape(strings.TrimSuffix(rest, "/members/"))
			if g, ok := s.Groups[gid]; ok {
				s.writeGerritJSON(w, g.Members)
				return
			}
			http.Error(w, "Not found", http.StatusNotFound)
			return
		}
	case p == "/changes/":
		// Deduplicate by change number and sort deterministically.
		seen := map[int]bool{}
		var list []gerrit.ChangeInfo
		for _, ch := range s.Changes {
			if seen[ch.Number] {
				continue
			}
			seen[ch.Number] = true
			list = append(list, *ch)
		}
		sort.Slice(list, func(i, j int) bool { return list[i].Number > list[j].Number })
		if nStr := r.URL.Query().Get("n"); nStr != "" {
			if n, err := strconv.Atoi(nStr); err == nil && n > 0 && len(list) > n {
				list = list[:n]
			}
		}
		s.writeGerritJSON(w, list)
		return
	case strings.HasPrefix(p, "/changes/"):
		s.handleChangesLocked(w, r, strings.TrimPrefix(p, "/changes/"), bodyBytes)
		return
	}

	http.Error(w, "not found: "+r.URL.Path, http.StatusNotFound)
}

func (s *Server) handleChangesLocked(w http.ResponseWriter, r *http.Request, rest string, body []byte) {
	parts := strings.Split(rest, "/")
	changeID, _ := url.PathUnescape(parts[0])
	ch := s.lookupChangeLocked(changeID)
	if ch == nil {
		http.Error(w, "change not found", http.StatusNotFound)
		return
	}
	numKey := s.canonicalNumLocked(changeID)

	// GET /changes/{id} or GET /changes/{id}/detail
	if (len(parts) == 1 || (len(parts) == 2 && parts[1] == "detail")) && r.Method == http.MethodGet {
		out := *ch
		if len(parts) == 2 || strings.Contains(r.URL.RawQuery, "MESSAGES") {
			out.Messages = s.Messages[numKey]
		}
		if att, ok := s.AttentionSet[numKey]; ok {
			out.AttentionSet = att
		}
		if tags, ok := s.Hashtags[numKey]; ok {
			out.Hashtags = tags
		}
		s.writeGerritJSON(w, out)
		return
	}

	// GET /changes/{id}/comments (cross-patchset!)
	if len(parts) == 2 && parts[1] == "comments" && r.Method == http.MethodGet {
		cm := s.Comments[numKey]
		if cm == nil {
			cm = map[string][]gerrit.CommentInfo{}
		}
		s.writeGerritJSON(w, cm)
		return
	}

	// GET /changes/{id}/drafts (all patchsets)
	if len(parts) == 2 && parts[1] == "drafts" && r.Method == http.MethodGet {
		dm := s.Drafts[numKey]
		if dm == nil {
			dm = map[string][]gerrit.CommentInfo{}
		}
		s.writeGerritJSON(w, dm)
		return
	}

	// GET /changes/{id}/robotcomments
	if len(parts) == 2 && parts[1] == "robotcomments" && r.Method == http.MethodGet {
		cm := s.RobotComments[numKey]
		if cm == nil {
			cm = map[string][]gerrit.RobotCommentInfo{}
		}
		s.writeGerritJSON(w, cm)
		return
	}

	// GET/POST /changes/{id}/attention and DELETE /changes/{id}/attention/{account}
	if len(parts) == 2 && parts[1] == "attention" {
		switch r.Method {
		case http.MethodGet:
			att := s.AttentionSet[numKey]
			list := make([]gerrit.AttentionSetEntry, 0, len(att))
			for _, v := range att {
				list = append(list, v)
			}
			sort.Slice(list, func(i, j int) bool {
				return list[i].Account.AccountID < list[j].Account.AccountID
			})
			s.writeGerritJSON(w, list)
			return
		case http.MethodPost:
			var in gerrit.AttentionInput
			_ = json.Unmarshal(body, &in)
			if s.AttentionSet[numKey] == nil {
				s.AttentionSet[numKey] = map[string]gerrit.AttentionSetEntry{}
			}
			acct := gerrit.AccountInfo{AccountID: 2002, Name: in.User, Email: in.User, Username: in.User}
			s.AttentionSet[numKey][in.User] = gerrit.AttentionSetEntry{
				Account:    acct,
				LastUpdate: "2026-01-12 16:00:00.000000000",
				Reason:     in.Reason,
			}
			s.writeGerritJSON(w, acct)
			return
		}
	}
	if len(parts) == 3 && parts[1] == "attention" && r.Method == http.MethodDelete {
		acctID, _ := url.PathUnescape(parts[2])
		if att := s.AttentionSet[numKey]; att != nil {
			delete(att, acctID)
			for k, v := range att {
				if v.Account.Username == acctID || v.Account.Email == acctID || strconv.Itoa(v.Account.AccountID) == acctID {
					delete(att, k)
				}
			}
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}

	// GET/POST /changes/{id}/hashtags
	if len(parts) == 2 && parts[1] == "hashtags" {
		switch r.Method {
		case http.MethodGet:
			tags := append([]string(nil), s.Hashtags[numKey]...)
			s.writeGerritJSON(w, tags)
			return
		case http.MethodPost:
			var in gerrit.HashtagsInput
			_ = json.Unmarshal(body, &in)
			set := map[string]bool{}
			for _, t := range s.Hashtags[numKey] {
				set[t] = true
			}
			for _, t := range in.Add {
				set[t] = true
			}
			for _, t := range in.Remove {
				delete(set, t)
			}
			out := make([]string, 0, len(set))
			for t := range set {
				out = append(out, t)
			}
			sort.Strings(out)
			s.Hashtags[numKey] = out
			ch.Hashtags = out
			s.writeGerritJSON(w, out)
			return
		}
	}

	// GET /changes/{id}/submitted_together
	if len(parts) == 2 && parts[1] == "submitted_together" && r.Method == http.MethodGet {
		info := s.SubmittedTogether[numKey]
		if info == nil {
			info = &gerrit.SubmittedTogetherInfo{Changes: []gerrit.ChangeInfo{*ch}}
		}
		s.writeGerritJSON(w, info)
		return
	}

	// POST /changes/{id}/abandon|restore|ready|wip|submit
	if len(parts) == 2 && r.Method == http.MethodPost {
		switch parts[1] {
		case "abandon":
			ch.Status = "ABANDONED"
			s.writeGerritJSON(w, ch)
			return
		case "restore":
			ch.Status = "NEW"
			s.writeGerritJSON(w, ch)
			return
		case "ready":
			ch.WorkInProgress = false
			s.writeGerritJSON(w, map[string]any{})
			return
		case "wip":
			ch.WorkInProgress = true
			s.writeGerritJSON(w, map[string]any{})
			return
		case "submit":
			ch.Status = "MERGED"
			s.writeGerritJSON(w, gerrit.SubmitInfo{Status: "MERGED", ChangeID: ch.ChangeID})
			return
		case "revert":
			var in gerrit.RevertInput
			_ = json.Unmarshal(body, &in)
			revCh := &gerrit.ChangeInfo{
				ID:       ch.Project + "~" + ch.Branch + "~I" + strings.Repeat("e", 40),
				Project:  ch.Project,
				Branch:   ch.Branch,
				ChangeID: "I" + strings.Repeat("e", 40),
				Subject:  fmt.Sprintf("Revert \"%s\"", ch.Subject),
				Status:   "NEW",
				Number:   ch.Number + 100,
				Topic:    in.Topic,
			}
			s.Changes[strconv.Itoa(revCh.Number)] = revCh
			s.writeGerritJSON(w, revCh)
			return
		case "move":
			var in gerrit.MoveInput
			_ = json.Unmarshal(body, &in)
			ch.Branch = in.DestinationBranch
			s.writeGerritJSON(w, ch)
			return
		case "private":
			ch.IsPrivate = true
			s.writeGerritJSON(w, ch)
			return
		case "reviewers":
			var in gerrit.ReviewerInput
			_ = json.Unmarshal(body, &in)
			acct := gerrit.AccountInfo{AccountID: 2001, Name: in.Reviewer, Email: in.Reviewer}
			res := gerrit.ReviewerResult{Input: in.Reviewer}
			if in.State == "CC" {
				res.CCs = []gerrit.AccountInfo{acct}
			} else {
				res.Reviewers = []gerrit.AccountInfo{acct}
			}
			s.writeGerritJSON(w, res)
			return
		}
	}

	// DELETE /changes/{id}/private
	if len(parts) == 2 && parts[1] == "private" && r.Method == http.MethodDelete {
		ch.IsPrivate = false
		w.WriteHeader(http.StatusNoContent)
		return
	}

	// GET /changes/{id}/reviewers
	if len(parts) == 2 && parts[1] == "reviewers" && r.Method == http.MethodGet {
		s.writeGerritJSON(w, s.Reviewers[numKey])
		return
	}

	// GET /changes/{id}/suggest_reviewers
	if len(parts) == 2 && parts[1] == "suggest_reviewers" && r.Method == http.MethodGet {
		out := []gerrit.SuggestedReviewer{}
		q := strings.ToLower(r.URL.Query().Get("q"))
		for _, sg := range s.Suggestions {
			if sg.Account != nil && strings.Contains(strings.ToLower(sg.Account.Name+sg.Account.Username), q) ||
				sg.Group != nil && strings.Contains(strings.ToLower(sg.Group.Name), q) {
				out = append(out, sg)
			}
		}
		s.writeGerritJSON(w, out)
		return
	}

	// GET /changes/{id}/message
	if len(parts) == 2 && parts[1] == "message" && r.Method == http.MethodGet {
		full := s.CommitMessages[numKey]
		if full == "" {
			full = ch.Subject + "\n\nChange-Id: " + ch.ChangeID + "\n"
		}
		s.writeGerritJSON(w, gerrit.CommitMessageInfo{Subject: ch.Subject, FullMessage: full})
		return
	}

	// POST /changes/{id}/reviewers/{acct}/delete
	if len(parts) == 4 && parts[1] == "reviewers" && parts[3] == "delete" && r.Method == http.MethodPost {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	// GET/PUT/DELETE /changes/{id}/topic
	if len(parts) == 2 && parts[1] == "topic" {
		switch r.Method {
		case http.MethodGet:
			if t := s.Topics[numKey]; t != "" {
				s.writeGerritJSON(w, t)
			} else {
				w.WriteHeader(http.StatusNoContent)
			}
			return
		case http.MethodPut:
			var in struct {
				Topic string `json:"topic"`
			}
			_ = json.Unmarshal(body, &in)
			s.Topics[numKey] = in.Topic
			s.writeGerritJSON(w, in.Topic)
			return
		case http.MethodDelete:
			delete(s.Topics, numKey)
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}

	// /changes/{id}/revisions/{rev}/...
	if len(parts) >= 4 && parts[1] == "revisions" {
		rev := parts[2]
		sub := parts[3]
		switch {
		case sub == "review" && r.Method == http.MethodPost:
			var in gerrit.ReviewInput
			_ = json.Unmarshal(body, &in)
			s.PostedReviews = append(s.PostedReviews, PostedReview{
				ChangeID: changeID,
				Revision: rev,
				Body:     in,
			})
			s.writeGerritJSON(w, map[string]any{})
			return
		case sub == "rebase" && r.Method == http.MethodPost:
			s.writeGerritJSON(w, ch)
			return
		case sub == "files" && len(parts) == 4 && r.Method == http.MethodGet:
			if base := r.URL.Query().Get("base"); base != "" {
				if bf, ok := s.BaseFiles[numKey+":"+base]; ok {
					s.writeGerritJSON(w, bf)
					return
				}
			}
			s.writeGerritJSON(w, s.Files[numKey])
			return
		case sub == "files" && len(parts) == 6 && parts[5] == "diff" && r.Method == http.MethodGet:
			fp, _ := url.PathUnescape(parts[4])
			if base := r.URL.Query().Get("base"); base != "" {
				if bd, ok := s.BaseFileDiffs[base+":"+fp]; ok {
					s.writeGerritJSON(w, bd)
					return
				}
			}
			if d, ok := s.FileDiffs[fp]; ok {
				s.writeGerritJSON(w, d)
				return
			}
			http.Error(w, "diff not found", http.StatusNotFound)
			return
		case sub == "files" && len(parts) == 6 && parts[5] == "content" && r.Method == http.MethodGet:
			fp, _ := url.PathUnescape(parts[4])
			key := fp
			if pStr := r.URL.Query().Get("parent"); pStr != "" {
				key = "parent" + pStr + ":" + fp
			}
			if content, ok := s.FileContents[key]; ok {
				_, _ = w.Write([]byte(base64.StdEncoding.EncodeToString([]byte(content))))
				return
			}
			http.Error(w, "file content not found", http.StatusNotFound)
			return
		case sub == "mergeable" && len(parts) == 4 && r.Method == http.MethodGet:
			m := s.Mergeable[numKey]
			if m == nil {
				m = &gerrit.MergeableInfo{SubmitType: "MERGE_IF_NECESSARY", Mergeable: true}
			}
			s.writeGerritJSON(w, m)
			return
		case sub == "ported_comments" && len(parts) == 4 && r.Method == http.MethodGet:
			pc := s.PortedComments[numKey]
			if pc == nil {
				pc = map[string][]gerrit.CommentInfo{}
			}
			s.writeGerritJSON(w, pc)
			return
		case sub == "drafts" && len(parts) == 4 && r.Method == http.MethodPut:
			var in gerrit.DraftInput
			_ = json.Unmarshal(body, &in)
			ps := ch.CurrentPatchSetNumber()
			if n, err := strconv.Atoi(rev); err == nil && n > 0 {
				ps = n
			}
			if s.Drafts[numKey] == nil {
				s.Drafts[numKey] = map[string][]gerrit.CommentInfo{}
			}
			id := fmt.Sprintf("draft_%d_%d", ps, len(s.Drafts[numKey][in.Path])+1)
			created := gerrit.CommentInfo{
				ID:         id,
				Path:       in.Path,
				PatchSet:   ps,
				Side:       in.Side,
				Line:       in.Line,
				Range:      in.Range,
				InReplyTo:  in.InReplyTo,
				Message:    in.Message,
				Unresolved: in.Unresolved,
				Updated:    "2026-01-12 16:30:00.000000000",
			}
			s.Drafts[numKey][in.Path] = append(s.Drafts[numKey][in.Path], created)
			s.writeGerritJSON(w, created)
			return
		case sub == "drafts" && len(parts) == 5 && r.Method == http.MethodDelete:
			did, _ := url.PathUnescape(parts[4])
			found := false
			for fp, list := range s.Drafts[numKey] {
				filtered := list[:0]
				for _, d := range list {
					if d.ID == did {
						found = true
						continue
					}
					filtered = append(filtered, d)
				}
				if len(filtered) == 0 {
					delete(s.Drafts[numKey], fp)
				} else {
					s.Drafts[numKey][fp] = filtered
				}
			}
			if !found {
				http.Error(w, "draft not found", http.StatusNotFound)
				return
			}
			w.WriteHeader(http.StatusNoContent)
			return
		case sub == "cherrypick" && len(parts) == 4 && r.Method == http.MethodPost:
			var in gerrit.CherryPickInput
			_ = json.Unmarshal(body, &in)
			cpCh := &gerrit.ChangeInfo{
				ID:       ch.Project + "~" + in.Destination + "~" + ch.ChangeID,
				Project:  ch.Project,
				Branch:   in.Destination,
				ChangeID: ch.ChangeID,
				Subject:  ch.Subject,
				Status:   "NEW",
				Number:   ch.Number + 200,
			}
			s.Changes[strconv.Itoa(cpCh.Number)] = cpCh
			s.writeGerritJSON(w, cpCh)
			return
		case sub == "related" && len(parts) == 4 && r.Method == http.MethodGet:
			rel := s.RelatedChanges[numKey]
			if rel == nil {
				rel = &gerrit.RelatedChangesInfo{Changes: []gerrit.RelatedChangeAndCommitInfo{}}
			}
			s.writeGerritJSON(w, rel)
			return
		case sub == "patch" && r.Method == http.MethodGet:
			patch := s.Patches[numKey]
			_, _ = w.Write([]byte(base64.StdEncoding.EncodeToString([]byte(patch))))
			return
		case sub == "comments" && r.Method == http.MethodGet:
			cm := s.Comments[numKey]
			if cm == nil {
				cm = map[string][]gerrit.CommentInfo{}
			}
			s.writeGerritJSON(w, cm)
			return
		}
	}

	http.Error(w, "unhandled change endpoint: "+r.URL.Path, http.StatusNotFound)
}

// GetPostedReviews returns a snapshot of posted reviews.
func (s *Server) GetPostedReviews() []PostedReview {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := make([]PostedReview, len(s.PostedReviews))
	copy(cp, s.PostedReviews)
	return cp
}

// GetRequests returns a snapshot of all received requests.
func (s *Server) GetRequests() []RequestLog {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := make([]RequestLog, len(s.Requests))
	copy(cp, s.Requests)
	return cp
}
