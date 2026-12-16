package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aaronshaf/ger/internal/apperr"
	"github.com/aaronshaf/ger/internal/config"
	"github.com/aaronshaf/ger/internal/fakegerrit"
	"github.com/aaronshaf/ger/internal/gerrit"
)

func cov95SaveGlobals(t *testing.T) {
	t.Helper()
	prevURL, prevBin, prevVersion := updateReleaseURL, updateGoBinary, Version
	t.Cleanup(func() {
		updateReleaseURL, updateGoBinary, Version = prevURL, prevBin, prevVersion
	})
}

func cov95Run(t *testing.T, ctx context.Context, env *Env, args ...string) cliResult {
	t.Helper()
	var out, errb bytes.Buffer
	env.Stdout = &out
	env.Stderr = &errb
	if env.Stdin == nil {
		env.Stdin = strings.NewReader("")
	}
	code := Execute(ctx, args, env)
	return cliResult{stdout: out.String(), stderr: errb.String(), code: code}
}

func cov95NoSleep(context.Context, time.Duration) error { return nil }

func cov95IsolateConfigEnv(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GER_CONFIG_DIR", "")
	t.Setenv("NO_COLOR", "1")
	t.Setenv("GERRIT_HOST", "")
	t.Setenv("GERRIT_USERNAME", "")
	t.Setenv("GERRIT_PASSWORD", "")
	t.Setenv("GERRIT_RETRIGGER_COMMENT", "")
}

func cov95WriteConfig(t *testing.T, host, retrigger string) {
	t.Helper()
	if err := config.Write(&config.Config{
		Host:             host,
		Username:         fakegerrit.Username,
		Password:         fakegerrit.Password,
		RetriggerComment: retrigger,
	}); err != nil {
		t.Fatal(err)
	}
}

func cov95Scripted(t *testing.T, respond func(call int) (int, any)) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n := int(calls.Add(1))
		status, body := respond(n)
		if status != http.StatusOK {
			http.Error(w, "simulated", status)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write([]byte(")]}'\n"))
		_ = json.NewEncoder(w).Encode(body)
	}))
	t.Cleanup(srv.Close)
	return srv, &calls
}

var (
	cov95BuildStarted = gerrit.MessageInfo{
		ID:             "m1",
		Author:         &gerrit.AccountInfo{Name: "CI Bot"},
		Date:           "2026-01-12 14:00:00.000000000",
		RevisionNumber: 3,
		Message:        "Patch Set 3:\n\nBuild Started https://ci.example.com/job/demo/99/",
	}
)

func cov95Verdict(id, text string) gerrit.MessageInfo {
	return gerrit.MessageInfo{
		ID:             id,
		Author:         &gerrit.AccountInfo{Name: "CI Bot"},
		Date:           "2026-01-12 14:05:00.000000000",
		RevisionNumber: 3,
		Message:        text,
	}
}

func cov95Msgs(msgs ...gerrit.MessageInfo) map[string]any {
	return map[string]any{"messages": msgs}
}

func cov95StateLines(t *testing.T, stdout string) []string {
	t.Helper()
	var states []string
	for _, line := range strings.Split(strings.TrimSpace(stdout), "\n") {
		if line == "" {
			continue
		}
		var v struct {
			State string `json:"state"`
		}
		if err := json.Unmarshal([]byte(line), &v); err != nil {
			t.Fatalf("stdout line %q is not state JSON: %v", line, err)
		}
		states = append(states, v.State)
	}
	return states
}

type cov95ReleaseHits struct {
	mu   sync.Mutex
	hits int
	ua   string
}

func cov95ReleaseServer(t *testing.T, status int, body string) (*httptest.Server, *cov95ReleaseHits) {
	t.Helper()
	hits := &cov95ReleaseHits{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.mu.Lock()
		hits.hits++
		hits.ua = r.Header.Get("User-Agent")
		hits.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv, hits
}

func cov95FakeGo(t *testing.T, exitCode int) (bin, argsFile string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script fixture is Unix-only")
	}
	dir := t.TempDir()
	bin = filepath.Join(dir, "fake-go")
	argsFile = filepath.Join(dir, "args.txt")
	script := fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' \"$@\" > %q\nexit %d\n", argsFile, exitCode)
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil { //nolint:gosec // test fixture executable
		t.Fatal(err)
	}
	return bin, argsFile
}

func TestCov95UpdateCommand(t *testing.T) {
	const installArgs = "install\ngithub.com/aaronshaf/ger/cmd/ger@latest\n"
	closedURL := func(t *testing.T) string {
		srv := httptest.NewServer(http.NotFoundHandler())
		u := srv.URL
		srv.Close()
		return u
	}
	cases := []struct {
		name        string
		version     string
		args        []string
		status      int
		body        string
		releaseURL  func(t *testing.T, srvURL string) string
		installExit int
		missingBin  bool
		wantCode    int
		wantOut     []string
		wantErr     []string
		wantInstall bool
		wantHits    int
	}{
		{
			name:     "up to date",
			version:  "1.2.3",
			status:   http.StatusOK,
			body:     `{"tag_name":"v1.2.3"}`,
			wantCode: 0,
			wantOut:  []string{"Current: 1.2.3", "Latest:  v1.2.3", "Already up to date (1.2.3)"},
			wantHits: 1,
		},
		{
			name:     "up to date when Version has leading v and tag does not",
			version:  "v1.2.3",
			status:   http.StatusOK,
			body:     `{"tag_name":"1.2.3"}`,
			wantCode: 0,
			wantOut:  []string{"Already up to date (v1.2.3)"},
			wantHits: 1,
		},
		{
			name:        "newer release installs latest",
			version:     "1.2.3",
			status:      http.StatusOK,
			body:        `{"tag_name":"v1.3.0"}`,
			wantCode:    0,
			wantOut:     []string{"Latest:  v1.3.0", "Installing github.com/aaronshaf/ger/cmd/ger@latest...", "ger updated successfully"},
			wantInstall: true,
			wantHits:    1,
		},
		{
			name:        "skip-pull skips the release check",
			version:     "1.2.3",
			args:        []string{"--skip-pull"},
			status:      http.StatusOK,
			body:        `{"tag_name":"v1.2.3"}`,
			wantCode:    0,
			wantOut:     []string{"ger updated successfully"},
			wantInstall: true,
			wantHits:    0,
		},
		{
			name:        "install command fails",
			version:     "1.2.3",
			status:      http.StatusOK,
			body:        `{"tag_name":"v1.3.0"}`,
			installExit: 1,
			wantCode:    70,
			wantErr:     []string{"Install failed"},
			wantInstall: true,
			wantHits:    1,
		},
		{
			name:        "install binary missing",
			version:     "1.2.3",
			args:        []string{"--skip-pull"},
			missingBin:  true,
			wantCode:    70,
			wantErr:     []string{"Install failed"},
			wantInstall: false,
		},
		{
			name:       "malformed release URL",
			version:    "1.2.3",
			releaseURL: func(*testing.T, string) string { return "http://[::1" },
			wantCode:   4,
			wantErr:    []string{"Failed to check latest version"},
		},
		{
			name:       "unreachable release server",
			version:    "1.2.3",
			releaseURL: func(t *testing.T, _ string) string { return closedURL(t) },
			wantCode:   4,
			wantErr:    []string{"Failed to check latest version"},
		},
		{
			name:        "non-200 status falls through to install",
			version:     "1.2.3",
			status:      http.StatusInternalServerError,
			body:        `{"tag_name":"v1.2.3"}`,
			wantCode:    0,
			wantOut:     []string{"ger updated successfully"},
			wantInstall: true,
			wantHits:    1,
		},
		{
			name:        "invalid JSON falls through to install",
			version:     "1.2.3",
			status:      http.StatusOK,
			body:        `not json`,
			wantCode:    0,
			wantOut:     []string{"ger updated successfully"},
			wantInstall: true,
			wantHits:    1,
		},
		{
			name:        "empty tag falls through to install",
			version:     "1.2.3",
			status:      http.StatusOK,
			body:        `{"tag_name":""}`,
			wantCode:    0,
			wantOut:     []string{"ger updated successfully"},
			wantInstall: true,
			wantHits:    1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cov95SaveGlobals(t)
			Version = tc.version

			srv, hits := cov95ReleaseServer(t, tc.status, tc.body)
			updateReleaseURL = srv.URL
			if tc.releaseURL != nil {
				updateReleaseURL = tc.releaseURL(t, srv.URL)
			}

			bin, argsFile := cov95FakeGo(t, tc.installExit)
			if tc.missingBin {
				bin = filepath.Join(t.TempDir(), "no-such-go")
			}
			updateGoBinary = bin

			r := runCLI(t, "", "", append([]string{"update"}, tc.args...)...)
			r.wantCode(t, tc.wantCode)
			r.wantOut(t, tc.wantOut...)
			r.wantErr(t, tc.wantErr...)

			hits.mu.Lock()
			gotHits, gotUA := hits.hits, hits.ua
			hits.mu.Unlock()
			if gotHits != tc.wantHits {
				t.Errorf("release server hits = %d, want %d", gotHits, tc.wantHits)
			}
			if tc.wantHits > 0 {
				if want := "ger/" + tc.version; gotUA != want {
					t.Errorf("User-Agent = %q, want %q", gotUA, want)
				}
			}

			got, err := os.ReadFile(argsFile)
			if tc.wantInstall {
				if err != nil {
					t.Fatalf("install was expected to run: %v", err)
				}
				if string(got) != installArgs {
					t.Errorf("install args = %q, want %q", string(got), installArgs)
				}
			} else if err == nil {
				t.Errorf("install ran unexpectedly with args %q", string(got))
			}
		})
	}
}

func cov95AnalyzeFixtures(srv *fakegerrit.Server) {
	srv.Changes = map[string]*gerrit.ChangeInfo{}
	add := func(num int, project string, owner *gerrit.AccountInfo, submitted, updated string) {
		srv.Changes[strconv.Itoa(num)] = &gerrit.ChangeInfo{
			Number:    num,
			Project:   project,
			Status:    "MERGED",
			Owner:     owner,
			Submitted: submitted,
			Updated:   updated,
		}
	}
	alice := &gerrit.AccountInfo{AccountID: 1001, Name: "Alice Example", Email: "alice@example.com"}
	bob := &gerrit.AccountInfo{AccountID: 1002, Name: "Bob Reviewer", Email: "bob@example.com"}
	add(1, "demo-repo", alice, "2026-02-03 10:00:00.000000000", "")
	add(2, "demo-repo", alice, "2026-02-10 10:00:00.000000000", "")
	add(3, "tools/cli", bob, "2026-03-01 10:00:00.000000000", "")
	add(4, "tools/cli", nil, "", "2026-03-05 10:00:00.000000000")
}

func TestCov95AnalyzeFormats(t *testing.T) {
	srv, home := setupTestServer(t)
	_ = home
	cov95AnalyzeFixtures(srv)

	base := []string{"analyze", "--start-date", "2026-01-01", "--end-date", "2026-12-31"}
	withFlags := func(extra ...string) []string { return append(append([]string{}, base...), extra...) }

	t.Run("pretty", func(t *testing.T) {
		r := runCLI(t, "", "", base...)
		r.wantCode(t, 0)
		r.wantOut(t,
			"Fetching merged changes from 2026-01-01 to 2026-12-31...",
			"Contribution Analytics",
			"2026-01-01  →  2026-12-31",
			"Total merged: 4",
			"Changes by Repository",
			"Changes by Author",
			"Alice Example",
			"Timeline",
			"2026-02",
			"2026-03",
		)
		r.wantOut(t, "Bob Reviewer")
	})

	t.Run("json", func(t *testing.T) {
		r := runCLI(t, "", "", withFlags("--json")...)
		r.wantCode(t, 0)
		var res analyticsResult
		if err := json.Unmarshal([]byte(r.stdout), &res); err != nil {
			t.Fatalf("stdout is not analytics JSON: %v\n%s", err, r.stdout)
		}
		if res.TotalMerged != 4 {
			t.Errorf("totalMerged = %d, want 4", res.TotalMerged)
		}
		if res.DateRange.Start != "2026-01-01" || res.DateRange.End != "2026-12-31" {
			t.Errorf("dateRange = %+v", res.DateRange)
		}
		wantRepos := []repoStats{{Name: "demo-repo", Count: 2}, {Name: "tools/cli", Count: 2}}
		if !reflect.DeepEqual(res.ByRepo, wantRepos) {
			t.Errorf("byRepo = %+v, want %+v", res.ByRepo, wantRepos)
		}
		wantAuthors := []authorStats{
			{Name: "Alice Example", Email: "alice@example.com", Count: 2},
			{Name: "Bob Reviewer", Email: "bob@example.com", Count: 1},
		}
		if !reflect.DeepEqual(res.ByAuthor, wantAuthors) {
			t.Errorf("byAuthor = %+v, want %+v", res.ByAuthor, wantAuthors)
		}
		wantTimeline := []monthStats{{Month: "2026-02", Count: 2}, {Month: "2026-03", Count: 2}}
		if !reflect.DeepEqual(res.Timeline, wantTimeline) {
			t.Errorf("timeline = %+v, want %+v", res.Timeline, wantTimeline)
		}
	})

	t.Run("xml", func(t *testing.T) {
		r := runCLI(t, "", "", withFlags("--xml")...)
		r.wantCode(t, 0)
		r.wantOut(t,
			"<analytics>",
			"<total_merged>4</total_merged>",
			`<date_range start="2026-01-01" end="2026-12-31"/>`,
			`<repo name="demo-repo" count="2"/>`,
			`<author name="Alice Example" email="alice@example.com" count="2"/>`,
			`<month value="2026-03" count="2"/>`,
			"</analytics>",
		)
	})

	t.Run("markdown", func(t *testing.T) {
		r := runCLI(t, "", "", withFlags("--markdown")...)
		r.wantCode(t, 0)
		r.wantOut(t,
			"# Contribution Analytics",
			"**Total merged:** 4",
			"| demo-repo | 2 |",
			"| Bob Reviewer | bob@example.com | 1 |",
			"| 2026-02 | 2 |",
		)
	})

	t.Run("csv", func(t *testing.T) {
		r := runCLI(t, "", "", withFlags("--csv")...)
		r.wantCode(t, 0)
		r.wantOut(t,
			"section,key,count\n",
			`repo,"demo-repo",2`,
			`author,"Alice Example <alice@example.com>",2`,
			`timeline,"2026-03",2`,
		)
	})

	t.Run("output file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "report.md")
		r := runCLI(t, "", "", withFlags("--markdown", "--output", path)...)
		r.wantCode(t, 0)
		r.wantOut(t, "Output written to "+path)
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(string(b), "# Contribution Analytics") || !strings.HasSuffix(string(b), "\n") {
			t.Errorf("report file = %q", string(b))
		}
	})

	t.Run("output file write error", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "missing", "report.md")
		r := runCLI(t, "", "", withFlags("--output", path)...)
		r.wantCode(t, 70)
		r.wantErr(t, "Failed to write output file")
	})

	t.Run("json and xml are exclusive", func(t *testing.T) {
		r := runCLI(t, "", "", withFlags("--json", "--xml")...)
		r.wantCode(t, 64)
		r.wantErr(t, "mutually exclusive")
	})

	t.Run("repo filter reaches the query", func(t *testing.T) {
		r := runCLI(t, "", "", withFlags("--json", "--repo", "demo-repo")...)
		r.wantCode(t, 0)
		var found bool
		for _, req := range srv.GetRequests() {
			if strings.Contains(req.Query, "project%3Ademo-repo") {
				found = true
			}
		}
		if !found {
			t.Errorf("no request carried the project filter")
		}
	})

	t.Run("default dates use the current year", func(t *testing.T) {
		r := runCLI(t, "", "", "analyze")
		r.wantCode(t, 0)
		want := fmt.Sprintf("Fetching merged changes from %d-01-01 to ", time.Now().Year())
		r.wantOut(t, want)
	})

	t.Run("fetch failure", func(t *testing.T) {
		srv.StatusHooks["/a/changes/"] = http.StatusInternalServerError
		defer delete(srv.StatusHooks, "/a/changes/")
		r := runCLI(t, "", "", withFlags("--json")...)
		r.wantCode(t, 4)
	})
}

func TestCov95AnalyzeMissingConfig(t *testing.T) {
	_, home := setupTestServer(t)
	if err := os.Remove(filepath.Join(home, ".ger", "config.json")); err != nil {
		t.Fatal(err)
	}
	r := runCLI(t, "", "", "analyze", "--json")
	r.wantCode(t, 2)
	r.wantOut(t, `"status": "error"`, "Configuration not found")
}

func cov95BarRows(stdout, from, to string) int {
	start := strings.Index(stdout, from)
	if start < 0 {
		return -1
	}
	section := stdout[start+len(from):]
	if to != "" {
		if end := strings.Index(section, to); end >= 0 {
			section = section[:end]
		}
	}
	rows := 0
	for _, line := range strings.Split(section, "\n") {
		if strings.ContainsAny(line, "█░") {
			rows++
		}
	}
	return rows
}

func TestCov95AnalyzeTruncatesPretty(t *testing.T) {
	srv, _ := setupTestServer(t)
	srv.Changes = map[string]*gerrit.ChangeInfo{}
	num := 0
	add := func(project, owner string, month int) {
		num++
		srv.Changes[strconv.Itoa(num)] = &gerrit.ChangeInfo{
			Number:    num,
			Project:   project,
			Owner:     &gerrit.AccountInfo{AccountID: 5000 + num, Name: owner},
			Submitted: fmt.Sprintf("2026-%02d-15 10:00:00.000000000", month),
		}
	}
	longRepo := "long-" + strings.Repeat("x", 40)
	longAuthor := "A Contributor With An Extremely Long Display Name"
	for i := range 15 {
		add(fmt.Sprintf("r%02d", i), fmt.Sprintf("Writer%02d", i%11), i%12+1)
	}
	add(longRepo, longAuthor, 1)
	add(longRepo, longAuthor, 2)

	r := runCLI(t, "", "", "analyze", "--start-date", "2026-01-01", "--end-date", "2026-12-31")
	r.wantCode(t, 0)
	if got := cov95BarRows(r.stdout, "Changes by Repository", "Changes by Author"); got != 15 {
		t.Errorf("repository rows = %d, want 15", got)
	}
	if got := cov95BarRows(r.stdout, "Changes by Author", "Timeline"); got != 10 {
		t.Errorf("author rows = %d, want 10", got)
	}
	if got := cov95BarRows(r.stdout, "Timeline", ""); got != 12 {
		t.Errorf("timeline rows = %d, want 12", got)
	}
	r.wantOut(t, "...xxxx", "A Contributor With An ...")
	r.noOut(t, "r14")
}

func TestCov95AnalyzeCapped(t *testing.T) {
	srv, _ := setupTestServer(t)
	srv.Changes = map[string]*gerrit.ChangeInfo{}
	for i := range 500 {
		num := 1000 + i
		srv.Changes[strconv.Itoa(num)] = &gerrit.ChangeInfo{
			Number:      num,
			Project:     "bulk-repo",
			Owner:       &gerrit.AccountInfo{AccountID: 2000, Name: "Bulk Author", Email: "bulk@example.com"},
			Submitted:   "2026-03-10 10:00:00.000000000",
			MoreChanges: true,
		}
	}

	r := runCLI(t, "", "", "analyze", "--json", "--start-date", "2026-01-01", "--end-date", "2026-12-31")
	r.wantCode(t, 0)
	r.wantErr(t, "Warning: results capped at 500")
	var res analyticsResult
	if err := json.Unmarshal([]byte(r.stdout), &res); err != nil {
		t.Fatalf("stdout is not analytics JSON: %v", err)
	}
	if res.TotalMerged != 500 {
		t.Errorf("totalMerged = %d, want 500", res.TotalMerged)
	}
}

func TestCov95BuildAnalyticsFallbacks(t *testing.T) {
	changes := []gerrit.ChangeInfo{
		{Project: "p1", Owner: &gerrit.AccountInfo{AccountID: 77}, Submitted: "2026-04-01 00:00:00"},
		{Project: "p1", Owner: &gerrit.AccountInfo{AccountID: 88, Name: "Zed"}, Updated: "2026-05-01 00:00:00"},
		{Project: "p2", Owner: nil, Created: "2026-05-15 00:00:00"},
		{Project: "p2", Owner: &gerrit.AccountInfo{Name: "Zed"}},
		{Project: "p3"},
	}
	res := buildAnalytics(changes, "2026-01-01", "2026-12-31")

	if res.TotalMerged != 5 {
		t.Errorf("TotalMerged = %d, want 5", res.TotalMerged)
	}
	wantAuthors := []authorStats{
		{Name: "Zed", Email: "", Count: 2},
		{Name: "Unknown", Email: "", Count: 1},
	}
	if !reflect.DeepEqual(res.ByAuthor, wantAuthors) {
		t.Errorf("ByAuthor = %+v, want %+v", res.ByAuthor, wantAuthors)
	}
	wantTimeline := []monthStats{{Month: "2026-04", Count: 1}, {Month: "2026-05", Count: 2}}
	if !reflect.DeepEqual(res.Timeline, wantTimeline) {
		t.Errorf("Timeline = %+v, want %+v", res.Timeline, wantTimeline)
	}
	wantRepos := []repoStats{{Name: "p1", Count: 2}, {Name: "p2", Count: 2}, {Name: "p3", Count: 1}}
	if !reflect.DeepEqual(res.ByRepo, wantRepos) {
		t.Errorf("ByRepo = %+v, want %+v", res.ByRepo, wantRepos)
	}
}

func TestCov95RetriggerPrompt(t *testing.T) {
	t.Run("pretty prompt saves comment and posts", func(t *testing.T) {
		srv, home := setupTestServer(t)
		_ = home
		cov95WriteConfig(t, srv.URL, "")

		r := runCLI(t, "", "Please retrigger CI\n", "retrigger", "12345")
		r.wantCode(t, 0)
		r.wantOut(t,
			"No retrigger comment configured.",
			"CI retrigger comment:",
			"Retrigger comment saved to config",
			"CI retrigger comment posted",
		)
		cfg, err := config.Read(nil)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.RetriggerComment != "Please retrigger CI" {
			t.Errorf("saved RetriggerComment = %q", cfg.RetriggerComment)
		}
		posted := srv.GetPostedReviews()
		if len(posted) != 1 || posted[0].Body.Message != "Please retrigger CI" {
			t.Errorf("posted reviews = %+v", posted)
		}
	})

	t.Run("json prompt is silent on stdout", func(t *testing.T) {
		srv, _ := setupTestServer(t)
		cov95WriteConfig(t, srv.URL, "")

		r := runCLI(t, "", "retrigger now\n", "retrigger", "12345", "--json")
		r.wantCode(t, 0)
		r.noOut(t, "No retrigger comment configured.", "CI retrigger comment:")
		var got map[string]string
		if err := json.Unmarshal([]byte(r.stdout), &got); err != nil {
			t.Fatalf("stdout is not JSON: %v\n%s", err, r.stdout)
		}
		if got["status"] != "success" || got["change_id"] != "12345" {
			t.Errorf("json = %v", got)
		}
		cfg, _ := config.Read(nil)
		if cfg.RetriggerComment != "retrigger now" {
			t.Errorf("saved RetriggerComment = %q", cfg.RetriggerComment)
		}
	})

	t.Run("xml prompt", func(t *testing.T) {
		srv, _ := setupTestServer(t)
		cov95WriteConfig(t, srv.URL, "")

		r := runCLI(t, "", "retrigger xml\n", "retrigger", "12345", "--xml")
		r.wantCode(t, 0)
		r.wantOut(t, "<retrigger>", "<status>success</status>", "<change_id><![CDATA[12345]]></change_id>")
		r.noOut(t, "CI retrigger comment:")
	})

	t.Run("configured comment skips prompt", func(t *testing.T) {
		srv, _ := setupTestServer(t)
		_ = srv

		r := runCLI(t, "", "ignored\n", "retrigger", "12345")
		r.wantCode(t, 0)
		r.noOut(t, "No retrigger comment configured.")
		posted := srv.GetPostedReviews()
		if len(posted) != 1 || posted[0].Body.Message != "recheck" {
			t.Errorf("posted reviews = %+v", posted)
		}
	})

	t.Run("empty stdin is a validation error", func(t *testing.T) {
		srv, _ := setupTestServer(t)
		cov95WriteConfig(t, srv.URL, "")

		r := runCLI(t, "", "   \n", "retrigger", "12345")
		if r.code == 0 {
			t.Fatalf("exit code = 0, want failure\n%s", r.stdout)
		}
		r.wantErr(t, "Retrigger comment cannot be empty")
		if n := len(srv.GetPostedReviews()); n != 0 {
			t.Errorf("posted %d reviews, want 0", n)
		}
	})

	t.Run("empty stdin with json reports JSON error", func(t *testing.T) {
		srv, _ := setupTestServer(t)
		cov95WriteConfig(t, srv.URL, "")

		r := runCLI(t, "", "", "retrigger", "12345", "--json")
		if r.code == 0 {
			t.Fatalf("exit code = 0, want failure")
		}
		r.wantOut(t, `"status": "error"`, "Retrigger comment cannot be empty")
	})

	t.Run("json and xml are exclusive", func(t *testing.T) {
		setupTestServer(t)
		r := runCLI(t, "", "", "retrigger", "12345", "--json", "--xml")
		r.wantCode(t, 64)
		r.wantErr(t, "mutually exclusive")
	})

	t.Run("post error", func(t *testing.T) {
		srv, _ := setupTestServer(t)
		srv.StatusHooks["/revisions/current/review"] = http.StatusInternalServerError
		r := runCLI(t, "", "", "retrigger", "12345")
		if r.code == 0 {
			t.Fatalf("exit code = 0, want failure\n%s", r.stdout)
		}
		r.noOut(t, "CI retrigger comment posted")
	})

	t.Run("head auto-detect failure", func(t *testing.T) {
		setupTestServer(t)
		r := runCLI(t, t.TempDir(), "", "retrigger")
		if r.code == 0 {
			t.Fatalf("exit code = 0, want failure\n%s", r.stdout)
		}
	})

	t.Run("unwritable config dir on save", func(t *testing.T) {
		srv, _ := setupTestServer(t)
		blocker := filepath.Join(t.TempDir(), "not-a-dir")
		if err := os.WriteFile(blocker, []byte("file"), 0o600); err != nil {
			t.Fatal(err)
		}
		// Read credentials from env vars so config.Read succeeds, then point
		// GER_CONFIG_DIR at a regular file so config.Write fails on every OS.
		t.Setenv("GER_CONFIG_DIR", blocker)
		t.Setenv("GERRIT_HOST", srv.URL)
		t.Setenv("GERRIT_USERNAME", fakegerrit.Username)
		t.Setenv("GERRIT_PASSWORD", fakegerrit.Password)

		r := runCLI(t, "", "comment\n", "retrigger", "12345")
		r.wantCode(t, 2)
		r.wantErr(t, "Failed to")
		if n := len(srv.GetPostedReviews()); n != 0 {
			t.Errorf("posted %d reviews after failed save, want 0", n)
		}
	})
}

func TestCov95BuildStatusWatch(t *testing.T) {
	setupTestServer(t)

	t.Run("running to success", func(t *testing.T) {
		srv, calls := cov95Scripted(t, func(n int) (int, any) {
			if n == 1 {
				return 200, cov95Msgs(cov95BuildStarted)
			}
			return 200, cov95Msgs(cov95BuildStarted, cov95Verdict("m2", "Patch Set 3: Verified+1"))
		})
		cov95WriteConfig(t, srv.URL, "")
		var sleeps []time.Duration
		env := &Env{Sleep: func(_ context.Context, d time.Duration) error {
			sleeps = append(sleeps, d)
			return nil
		}}
		r := cov95Run(t, context.Background(), env, "build-status", "12345", "--watch")
		r.wantCode(t, 0)
		if got := cov95StateLines(t, r.stdout); !reflect.DeepEqual(got, []string{"running", "success"}) {
			t.Errorf("states = %v", got)
		}
		if !reflect.DeepEqual(sleeps, []time.Duration{10 * time.Second}) {
			t.Errorf("sleeps = %v, want one 10s interval", sleeps)
		}
		if calls.Load() != 2 {
			t.Errorf("calls = %d, want 2", calls.Load())
		}
	})

	failureCases := []struct {
		name       string
		args       []string
		wantCode   int
		wantSleeps int
	}{
		{"running to failure with exit-status", []string{"--exit-status"}, 1, 2},
		{"running to failure without exit-status", nil, 0, 2},
	}
	for _, tc := range failureCases {
		t.Run(tc.name, func(t *testing.T) {
			srv, _ := cov95Scripted(t, func(n int) (int, any) {
				if n == 1 {
					return 200, cov95Msgs(cov95BuildStarted)
				}
				return 200, cov95Msgs(cov95BuildStarted, cov95Verdict("m2", "Patch Set 3: Verified-1"))
			})
			cov95WriteConfig(t, srv.URL, "")
			var sleeps int
			env := &Env{Sleep: func(context.Context, time.Duration) error {
				sleeps++
				return nil
			}}
			args := append([]string{"build-status", "12345", "--watch"}, tc.args...)
			r := cov95Run(t, context.Background(), env, args...)
			r.wantCode(t, tc.wantCode)
			if got := cov95StateLines(t, r.stdout); !reflect.DeepEqual(got, []string{"running", "failure"}) {
				t.Errorf("states = %v", got)
			}
			if sleeps != tc.wantSleeps {
				t.Errorf("sleeps = %d, want %d", sleeps, tc.wantSleeps)
			}
		})
	}

	t.Run("not_found breaks immediately", func(t *testing.T) {
		srv, _ := cov95Scripted(t, func(int) (int, any) { return http.StatusNotFound, nil })
		cov95WriteConfig(t, srv.URL, "")
		var sleeps int
		env := &Env{Sleep: func(context.Context, time.Duration) error {
			sleeps++
			return nil
		}}
		r := cov95Run(t, context.Background(), env, "build-status", "12345", "--watch", "--exit-status")
		r.wantCode(t, 0)
		if got := cov95StateLines(t, r.stdout); !reflect.DeepEqual(got, []string{"not_found"}) {
			t.Errorf("states = %v", got)
		}
		if sleeps != 0 {
			t.Errorf("sleeps = %d, want 0", sleeps)
		}
	})

	t.Run("timeout before fetch", func(t *testing.T) {
		srv, calls := cov95Scripted(t, func(int) (int, any) { return 200, cov95Msgs() })
		cov95WriteConfig(t, srv.URL, "")
		t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		var nowCalls int
		env := &Env{
			Sleep: cov95NoSleep,
			Now: func() time.Time {
				nowCalls++
				if nowCalls == 1 {
					return t0
				}
				return t0.Add(2 * time.Second)
			},
		}
		r := cov95Run(t, context.Background(), env, "build-status", "12345", "--watch", "--timeout", "1")
		r.wantCode(t, 2)
		r.wantErr(t, "Build status check timed out after 1s")
		if calls.Load() != 0 {
			t.Errorf("fetched %d times, want 0", calls.Load())
		}
	})

	t.Run("timeout after fetch", func(t *testing.T) {
		srv, calls := cov95Scripted(t, func(int) (int, any) {
			return 200, cov95Msgs(cov95BuildStarted)
		})
		cov95WriteConfig(t, srv.URL, "")
		t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		var nowCalls int
		env := &Env{
			Sleep: cov95NoSleep,
			Now: func() time.Time {
				nowCalls++
				if nowCalls <= 2 {
					return t0
				}
				return t0.Add(2 * time.Second)
			},
		}
		r := cov95Run(t, context.Background(), env, "build-status", "12345", "--watch", "--timeout", "1")
		r.wantCode(t, 2)
		r.noOut(t, `"state"`)
		r.wantErr(t, "timed out after 1s")
		if calls.Load() != 1 {
			t.Errorf("fetched %d times, want 1", calls.Load())
		}
	})

	t.Run("sleep cancelled", func(t *testing.T) {
		srv, _ := cov95Scripted(t, func(int) (int, any) {
			return 200, cov95Msgs(cov95BuildStarted)
		})
		cov95WriteConfig(t, srv.URL, "")
		env := &Env{Sleep: func(context.Context, time.Duration) error { return context.Canceled }}
		r := cov95Run(t, context.Background(), env, "build-status", "12345", "--watch")
		r.wantCode(t, 130)
	})

	t.Run("interval and timeout are clamped to one second", func(t *testing.T) {
		srv, _ := cov95Scripted(t, func(n int) (int, any) {
			if n == 1 {
				return 200, cov95Msgs(cov95BuildStarted)
			}
			return 200, cov95Msgs(cov95BuildStarted, cov95Verdict("m2", "Verified+1"))
		})
		cov95WriteConfig(t, srv.URL, "")
		var sleeps []time.Duration
		t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		env := &Env{
			Sleep: func(_ context.Context, d time.Duration) error {
				sleeps = append(sleeps, d)
				return nil
			},
			Now: func() time.Time { return t0 },
		}
		r := cov95Run(t, context.Background(), env, "build-status", "12345", "--watch", "--interval", "0", "--timeout", "-3")
		r.wantCode(t, 0)
		if !reflect.DeepEqual(sleeps, []time.Duration{time.Second}) {
			t.Errorf("sleeps = %v, want [1s]", sleeps)
		}
	})

	t.Run("custom interval is honored", func(t *testing.T) {
		srv, _ := cov95Scripted(t, func(n int) (int, any) {
			if n == 1 {
				return 200, cov95Msgs(cov95BuildStarted)
			}
			return 200, cov95Msgs(cov95BuildStarted, cov95Verdict("m2", "Verified+1"))
		})
		cov95WriteConfig(t, srv.URL, "")
		var sleeps []time.Duration
		env := &Env{Sleep: func(_ context.Context, d time.Duration) error {
			sleeps = append(sleeps, d)
			return nil
		}}
		r := cov95Run(t, context.Background(), env, "build-status", "12345", "--watch", "-i", "5")
		r.wantCode(t, 0)
		if !reflect.DeepEqual(sleeps, []time.Duration{5 * time.Second}) {
			t.Errorf("sleeps = %v, want [5s]", sleeps)
		}
	})
}

func TestCov95BuildStatusOneShotAndErrors(t *testing.T) {
	t.Run("one-shot failure with exit-status exits 1", func(t *testing.T) {
		cov95IsolateConfigEnv(t)
		srv, _ := cov95Scripted(t, func(int) (int, any) {
			return 200, cov95Msgs(cov95BuildStarted, cov95Verdict("m2", "Verified-1"))
		})
		cov95WriteConfig(t, srv.URL, "")
		r := cov95Run(t, context.Background(), &Env{}, "build-status", "12345", "--exit-status")
		r.wantCode(t, 1)
		r.wantOut(t, `{"state":"failure"}`)
	})

	t.Run("one-shot running with exit-status exits 0", func(t *testing.T) {
		cov95IsolateConfigEnv(t)
		srv, _ := cov95Scripted(t, func(int) (int, any) {
			return 200, cov95Msgs(cov95BuildStarted)
		})
		cov95WriteConfig(t, srv.URL, "")
		r := cov95Run(t, context.Background(), &Env{}, "build-status", "12345", "--exit-status")
		r.wantCode(t, 0)
		r.wantOut(t, `{"state":"running"}`)
	})

	t.Run("one-shot not_found", func(t *testing.T) {
		cov95IsolateConfigEnv(t)
		srv, _ := cov95Scripted(t, func(int) (int, any) { return http.StatusNotFound, nil })
		cov95WriteConfig(t, srv.URL, "")
		r := cov95Run(t, context.Background(), &Env{}, "build-status", "12345")
		r.wantCode(t, 0)
		r.wantOut(t, `{"state":"not_found"}`)
	})

	t.Run("API error in one-shot mode exits 3", func(t *testing.T) {
		cov95IsolateConfigEnv(t)
		srv, _ := cov95Scripted(t, func(int) (int, any) { return http.StatusInternalServerError, nil })
		cov95WriteConfig(t, srv.URL, "")
		r := cov95Run(t, context.Background(), &Env{}, "build-status", "12345")
		r.wantCode(t, 3)
		r.wantErr(t, "Error:")
	})

	t.Run("API error in watch mode exits 3", func(t *testing.T) {
		cov95IsolateConfigEnv(t)
		srv, _ := cov95Scripted(t, func(int) (int, any) { return http.StatusInternalServerError, nil })
		cov95WriteConfig(t, srv.URL, "")
		r := cov95Run(t, context.Background(), &Env{Sleep: cov95NoSleep}, "build-status", "12345", "--watch")
		r.wantCode(t, 3)
		r.wantErr(t, "Error:")
	})

	t.Run("canceled context during one-shot fetch exits 130", func(t *testing.T) {
		cov95IsolateConfigEnv(t)
		srv, _ := cov95Scripted(t, func(int) (int, any) { return 200, cov95Msgs() })
		cov95WriteConfig(t, srv.URL, "")
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		r := cov95Run(t, ctx, &Env{}, "build-status", "12345")
		r.wantCode(t, 130)
	})

	t.Run("canceled context during HEAD resolution exits 130", func(t *testing.T) {
		setupTestServer(t)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		r := cov95Run(t, ctx, &Env{WorkDir: initTempGitRepo(t, "subject")}, "build-status")
		r.wantCode(t, 130)
	})

	t.Run("HEAD resolution failure exits 3", func(t *testing.T) {
		setupTestServer(t)
		r := cov95Run(t, context.Background(), &Env{WorkDir: t.TempDir()}, "build-status")
		r.wantCode(t, 3)
		r.wantErr(t, "Error:")
	})

	t.Run("missing config exits 3", func(t *testing.T) {
		_, home := setupTestServer(t)
		if err := os.Remove(filepath.Join(home, ".ger", "config.json")); err != nil {
			t.Fatal(err)
		}
		r := cov95Run(t, context.Background(), &Env{}, "build-status", "12345")
		r.wantCode(t, 3)
		r.wantErr(t, "Configuration not found")
	})
}

func TestCov95FailuresLinkDiscovery(t *testing.T) {
	const link = "https://ci.example.com/job/demo/123/build-summary-report/"
	failMsg := "Build Failed\n\nVerified-1 " + link
	ciBot := func(name, username, email string) *gerrit.AccountInfo {
		return &gerrit.AccountInfo{Name: name, Username: username, Email: email}
	}

	cases := []struct {
		name     string
		msgs     []gerrit.MessageInfo
		args     []string
		wantCode int
		wantOut  []string
		noOut    []string
	}{
		{
			name:    "found pretty",
			msgs:    []gerrit.MessageInfo{{ID: "f1", Author: ciBot("CI Bot", "", ""), Message: failMsg}},
			wantOut: []string{link},
		},
		{
			name:    "found JSON",
			msgs:    []gerrit.MessageInfo{{ID: "f1", Author: ciBot("CI Bot", "", ""), Message: failMsg}},
			args:    []string{"--json"},
			wantOut: []string{`"status": "found"`, `"change_id": "12345"`, `"url": "` + link + `"`},
		},
		{
			name:    "found XML",
			msgs:    []gerrit.MessageInfo{{ID: "f1", Author: ciBot("CI Bot", "", ""), Message: failMsg}},
			args:    []string{"--xml"},
			wantOut: []string{"<failures>", "<status>found</status>", "<change_id>12345</change_id>", "<url>" + link + "</url>"},
		},
		{
			name:    "author filter matches Name",
			msgs:    []gerrit.MessageInfo{{ID: "f1", Author: ciBot("Jenkins CI", "", ""), Message: failMsg}},
			args:    []string{"--author", "jenkins"},
			wantOut: []string{link},
		},
		{
			name:    "author filter matches Username when Name is empty",
			msgs:    []gerrit.MessageInfo{{ID: "f1", Author: ciBot("", "jenkins-bot", ""), Message: failMsg}},
			args:    []string{"--author", "jenkins"},
			wantOut: []string{link},
		},
		{
			name:    "author filter matches Email when Name and Username are empty",
			msgs:    []gerrit.MessageInfo{{ID: "f1", Author: ciBot("", "", "jenkins@example.com"), Message: failMsg}},
			args:    []string{"--author", "jenkins"},
			wantOut: []string{link},
		},
		{
			name: "most recent matching message wins",
			msgs: []gerrit.MessageInfo{
				{ID: "old", Author: ciBot("CI Bot", "", ""), Message: "Verified-1 https://ci.example.com/job/demo/1/build-summary-report/"},
				{ID: "new", Author: ciBot("CI Bot", "", ""), Message: failMsg},
			},
			wantOut: []string{link},
			noOut:   []string{"/job/demo/1/"},
		},
		{
			name:     "not found pretty",
			msgs:     nil,
			wantCode: 0,
			wantOut:  []string{"No build failure links found"},
		},
		{
			name:    "not found JSON",
			msgs:    nil,
			args:    []string{"--json"},
			wantOut: []string{`"status": "not_found"`, `"change_id": "12345"`},
		},
		{
			name:    "not found XML",
			msgs:    nil,
			args:    []string{"--xml"},
			wantOut: []string{"<status>not_found</status>", "<change_id>12345</change_id>"},
		},
		{
			name:    "nil author is skipped when author filter set",
			msgs:    []gerrit.MessageInfo{{ID: "x", Author: nil, Message: failMsg}},
			args:    []string{"--author", "jenkins", "--json"},
			wantOut: []string{`"status": "not_found"`},
		},
		{
			name:    "non-matching author is skipped when author filter set",
			msgs:    []gerrit.MessageInfo{{ID: "x", Author: ciBot("Bob Reviewer", "bob", "bob@example.com"), Message: failMsg}},
			args:    []string{"--author", "jenkins", "--json"},
			wantOut: []string{`"status": "not_found"`},
		},
		{
			name:    "message without Verified-1 is skipped",
			msgs:    []gerrit.MessageInfo{{ID: "x", Author: ciBot("CI Bot", "", ""), Message: "Build failed " + link}},
			args:    []string{"--json"},
			wantOut: []string{`"status": "not_found"`},
		},
		{
			name:    "Verified-1 without a URL is skipped",
			msgs:    []gerrit.MessageInfo{{ID: "x", Author: ciBot("CI Bot", "", ""), Message: "Verified-1 see logs"}},
			args:    []string{"--json"},
			wantOut: []string{`"status": "not_found"`},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, _ := setupTestServer(t)
			srv.Messages["12345"] = tc.msgs
			r := runCLI(t, "", "", append([]string{"failures", "12345"}, tc.args...)...)
			r.wantCode(t, tc.wantCode)
			r.wantOut(t, tc.wantOut...)
			r.noOut(t, tc.noOut...)
		})
	}

	t.Run("json and xml are exclusive", func(t *testing.T) {
		setupTestServer(t)
		r := runCLI(t, "", "", "failures", "12345", "--json", "--xml")
		r.wantCode(t, 64)
		r.wantErr(t, "mutually exclusive")
	})

	t.Run("API error", func(t *testing.T) {
		srv, _ := setupTestServer(t)
		srv.StatusHooks["/a/changes/12345"] = http.StatusInternalServerError
		r := runCLI(t, "", "", "failures", "12345")
		if r.code == 0 {
			t.Fatalf("exit code = 0, want failure")
		}
	})
}

func TestCov95DiffValidation(t *testing.T) {
	setupTestServer(t)
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"patchset zero", []string{"diff", "12345", "--patchset", "0"}, "--patchset must be a positive integer"},
		{"patchset negative", []string{"diff", "12345", "--patchset", "-2"}, "--patchset must be a positive integer"},
		{"blank base", []string{"diff", "12345", "--base", " "}, "--base must not be empty"},
		{"invalid format", []string{"diff", "12345", "--format", "xml"}, `Invalid --format "xml"`},
		{"json and xml exclusive", []string{"diff", "12345", "--json", "--xml"}, "mutually exclusive"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := runCLI(t, "", "", tc.args...)
			r.wantCode(t, 64)
			r.wantErr(t, tc.want)
		})
	}
}

func TestCov95DiffFilesMode(t *testing.T) {
	t.Run("pretty", func(t *testing.T) {
		setupTestServer(t)
		r := runCLI(t, "", "", "diff", "12345", "--format", "files")
		r.wantCode(t, 0)
		r.wantOut(t, "Changed files (3):", "src/cache.go", "README.md")
	})

	t.Run("json", func(t *testing.T) {
		setupTestServer(t)
		r := runCLI(t, "", "", "diff", "12345", "--format", "files", "--json")
		r.wantCode(t, 0)
		var got struct {
			Status   string   `json:"status"`
			ChangeID string   `json:"change_id"`
			Files    []string `json:"files"`
		}
		if err := json.Unmarshal([]byte(r.stdout), &got); err != nil {
			t.Fatalf("not JSON: %v\n%s", err, r.stdout)
		}
		want := []string{"/COMMIT_MSG", "README.md", "src/cache.go"}
		if got.Status != "success" || got.ChangeID != "12345" || !reflect.DeepEqual(got.Files, want) {
			t.Errorf("got %+v, want files %v", got, want)
		}
	})

	t.Run("files-only xml", func(t *testing.T) {
		setupTestServer(t)
		r := runCLI(t, "", "", "diff", "12345", "--files-only", "--xml")
		r.wantCode(t, 0)
		r.wantOut(t, "<diff_result>", "<status>success</status>", "<file>src/cache.go</file>", "<file>README.md</file>")
	})

	t.Run("API error", func(t *testing.T) {
		srv, _ := setupTestServer(t)
		srv.StatusHooks["/revisions/current/files"] = http.StatusInternalServerError
		r := runCLI(t, "", "", "diff", "12345", "--files-only")
		if r.code == 0 {
			t.Fatalf("exit code = 0, want failure")
		}
	})
}

func TestCov95DiffSingleFileAndWholeChange(t *testing.T) {
	t.Run("single file json format pretty", func(t *testing.T) {
		setupTestServer(t)
		r := runCLI(t, "", "", "diff", "12345", "--file", "src/cache.go", "--format", "json")
		r.wantCode(t, 0)
		r.wantOut(t, `"content"`, "package cache")
	})

	t.Run("single file json format JSON", func(t *testing.T) {
		setupTestServer(t)
		r := runCLI(t, "", "", "diff", "12345", "--file", "src/cache.go", "--format", "json", "--json")
		r.wantCode(t, 0)
		var got struct {
			Status   string         `json:"status"`
			ChangeID string         `json:"change_id"`
			Content  map[string]any `json:"content"`
		}
		if err := json.Unmarshal([]byte(r.stdout), &got); err != nil {
			t.Fatalf("not JSON: %v\n%s", err, r.stdout)
		}
		if got.Status != "success" || got.ChangeID != "12345" || got.Content == nil {
			t.Errorf("got %+v", got)
		}
	})

	t.Run("single file json format XML", func(t *testing.T) {
		setupTestServer(t)
		r := runCLI(t, "", "", "diff", "12345", "--file", "src/cache.go", "--format", "json", "--xml")
		r.wantCode(t, 0)
		r.wantOut(t, "<diff_result>", "<change_id>12345</change_id>", "<content><![CDATA[{")
	})

	t.Run("single file unified pretty", func(t *testing.T) {
		setupTestServer(t)
		r := runCLI(t, "", "", "diff", "12345", "--file", "src/cache.go")
		r.wantCode(t, 0)
		r.wantOut(t, "package cache")
	})

	t.Run("single file unified JSON", func(t *testing.T) {
		setupTestServer(t)
		r := runCLI(t, "", "", "diff", "12345", "--file", "src/cache.go", "--json")
		r.wantCode(t, 0)
		var got struct {
			Status  string `json:"status"`
			Content string `json:"content"`
		}
		if err := json.Unmarshal([]byte(r.stdout), &got); err != nil {
			t.Fatalf("not JSON: %v\n%s", err, r.stdout)
		}
		if got.Status != "success" || !strings.Contains(got.Content, "package cache") {
			t.Errorf("got %+v", got)
		}
	})

	t.Run("single file unified API error", func(t *testing.T) {
		srv, _ := setupTestServer(t)
		srv.StatusHooks["cache.go/diff"] = http.StatusInternalServerError
		r := runCLI(t, "", "", "diff", "12345", "--file", "src/cache.go", "--format", "unified")
		if r.code == 0 {
			t.Fatalf("exit code = 0, want failure")
		}
	})

	t.Run("single file json API error", func(t *testing.T) {
		srv, _ := setupTestServer(t)
		srv.StatusHooks["cache.go/diff"] = http.StatusInternalServerError
		r := runCLI(t, "", "", "diff", "12345", "--file", "src/cache.go", "--format", "json")
		if r.code == 0 {
			t.Fatalf("exit code = 0, want failure")
		}
	})

	t.Run("whole change json pretty", func(t *testing.T) {
		setupTestServer(t)
		r := runCLI(t, "", "", "diff", "12345", "--format", "json")
		r.wantCode(t, 0)
		var got map[string]any
		if err := json.Unmarshal([]byte(r.stdout), &got); err != nil {
			t.Fatalf("not JSON: %v\n%s", err, r.stdout)
		}
		if _, ok := got["src/cache.go"]; !ok {
			t.Errorf("file map missing src/cache.go: %v", got)
		}
	})

	t.Run("whole change json JSON", func(t *testing.T) {
		setupTestServer(t)
		r := runCLI(t, "", "", "diff", "12345", "--format", "json", "--json")
		r.wantCode(t, 0)
		var got struct {
			Status  string         `json:"status"`
			Content map[string]any `json:"content"`
		}
		if err := json.Unmarshal([]byte(r.stdout), &got); err != nil {
			t.Fatalf("not JSON: %v\n%s", err, r.stdout)
		}
		if got.Status != "success" {
			t.Errorf("status = %q", got.Status)
		}
		if _, ok := got.Content["README.md"]; !ok {
			t.Errorf("content missing README.md: %v", got.Content)
		}
	})

	t.Run("whole change json XML", func(t *testing.T) {
		setupTestServer(t)
		r := runCLI(t, "", "", "diff", "12345", "--format", "json", "--xml")
		r.wantCode(t, 0)
		r.wantOut(t, "<diff_result>", "<content><![CDATA[{")
	})

	t.Run("whole change json API error", func(t *testing.T) {
		srv, _ := setupTestServer(t)
		srv.StatusHooks["/revisions/current/files"] = http.StatusInternalServerError
		r := runCLI(t, "", "", "diff", "12345", "--format", "json")
		if r.code == 0 {
			t.Fatalf("exit code = 0, want failure")
		}
	})

	t.Run("patchset selects revision", func(t *testing.T) {
		srv, _ := setupTestServer(t)
		r := runCLI(t, "", "", "diff", "12345", "--patchset", "2", "--json")
		r.wantCode(t, 0)
		var seen bool
		for _, req := range srv.GetRequests() {
			if strings.Contains(req.Path, "/revisions/2/patch") {
				seen = true
			}
		}
		if !seen {
			t.Errorf("patch was not requested for revision 2")
		}
	})
}

func TestCov95DiffAgainstBase(t *testing.T) {
	addBaseFiles := func(srv *fakegerrit.Server, names ...string) {
		for _, n := range names {
			srv.BaseFiles["12345:2"][n] = gerrit.FileInfo{Status: "M", LinesInserted: 1}
			srv.BaseFileDiffs["2:"+n] = &gerrit.FileDiffContent{
				Content: []gerrit.DiffContentSection{{AB: []string{"line one", "line two"}}},
			}
		}
	}

	t.Run("concurrent fetch returns every non-magic file", func(t *testing.T) {
		srv, _ := setupTestServer(t)
		addBaseFiles(srv, "docs/a.md", "docs/b.md")
		srv.BaseFiles["12345:2"]["/COMMIT_MSG"] = gerrit.FileInfo{Status: "A"}
		r := runCLI(t, "", "", "diff", "12345", "--base", "2", "--json")
		r.wantCode(t, 0)
		var got struct {
			Content string `json:"content"`
		}
		if err := json.Unmarshal([]byte(r.stdout), &got); err != nil {
			t.Fatalf("not JSON: %v\n%s", err, r.stdout)
		}
		for _, want := range []string{"docs/a.md", "docs/b.md", "src/cache.go"} {
			if !strings.Contains(got.Content, want) {
				t.Errorf("content missing %s", want)
			}
		}
		if strings.Contains(got.Content, "/COMMIT_MSG") {
			t.Errorf("magic file leaked into diff")
		}
	})

	t.Run("concurrent fetch XML", func(t *testing.T) {
		srv, _ := setupTestServer(t)
		addBaseFiles(srv, "docs/a.md")
		r := runCLI(t, "", "", "diff", "12345", "--base", "2", "--xml")
		r.wantCode(t, 0)
		r.wantOut(t, "<diff_result>", "<change_id>12345</change_id>", "<content><![CDATA[")
	})

	t.Run("concurrent fetch pretty", func(t *testing.T) {
		srv, _ := setupTestServer(t)
		addBaseFiles(srv, "docs/a.md")
		r := runCLI(t, "", "", "diff", "12345", "--base", "2")
		r.wantCode(t, 0)
		r.wantOut(t, "docs/a.md")
	})

	t.Run("one file erroring cancels the batch", func(t *testing.T) {
		srv, _ := setupTestServer(t)
		var names []string
		for i := range 10 {
			names = append(names, fmt.Sprintf("docs/f%02d.md", i))
		}
		names = append(names, "docs/bad.md")
		addBaseFiles(srv, names...)
		srv.StatusHooks["docs/bad.md/diff"] = http.StatusInternalServerError
		r := runCLI(t, "", "", "diff", "12345", "--base", "2")
		if r.code == 0 {
			t.Fatalf("exit code = 0, want failure\n%s", r.stdout)
		}
	})

	t.Run("files listing against base errors", func(t *testing.T) {
		srv, _ := setupTestServer(t)
		srv.StatusHooks["/revisions/current/files"] = http.StatusInternalServerError
		r := runCLI(t, "", "", "diff", "12345", "--base", "2")
		if r.code == 0 {
			t.Fatalf("exit code = 0, want failure")
		}
	})
}

func TestCov95SetupPrompts(t *testing.T) {
	t.Run("new config is verified and saved", func(t *testing.T) {
		srv, home := setupTestServer(t)
		if err := os.Remove(filepath.Join(home, ".ger", "config.json")); err != nil {
			t.Fatal(err)
		}
		stdin := srv.URL + "\nalice\n" + fakegerrit.Password + "\nrecheck-me\n"
		r := runCLI(t, "", stdin, "setup")
		r.wantCode(t, 0)
		r.wantOut(t, "Successfully authenticated", "Configuration saved successfully!")
		cfg, err := config.Read(nil)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Host != srv.URL || cfg.Username != "alice" || cfg.RetriggerComment != "recheck-me" {
			t.Errorf("saved config = %+v", cfg)
		}
	})

	t.Run("re-run with blank answers keeps existing values", func(t *testing.T) {
		srv, _ := setupTestServer(t)
		r := runCLI(t, "", "\n\n\n\n", "init")
		r.wantCode(t, 0)
		r.wantOut(t, "Press Enter to keep existing values", "Configuration saved successfully!")
		cfg, err := config.Read(nil)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Host != srv.URL || cfg.Password != fakegerrit.Password || cfg.RetriggerComment != "recheck" {
			t.Errorf("config changed: %+v", cfg)
		}
	})

	t.Run("invalid credentials return auth error", func(t *testing.T) {
		srv, home := setupTestServer(t)
		if err := os.Remove(filepath.Join(home, ".ger", "config.json")); err != nil {
			t.Fatal(err)
		}
		r := runCLI(t, "", srv.URL+"\nalice\nwrong-password\n\n", "setup")
		r.wantCode(t, 3)
		r.wantErr(t, "Invalid credentials")
	})

	t.Run("forbidden credentials return access denied", func(t *testing.T) {
		srv, home := setupTestServer(t)
		if err := os.Remove(filepath.Join(home, ".ger", "config.json")); err != nil {
			t.Fatal(err)
		}
		srv.StatusHooks["/a/config/server/version"] = http.StatusForbidden
		r := runCLI(t, "", srv.URL+"\nalice\n"+fakegerrit.Password+"\n\n", "setup")
		r.wantCode(t, 3)
		r.wantErr(t, "Access denied")
	})

	t.Run("other server error is returned", func(t *testing.T) {
		srv, home := setupTestServer(t)
		if err := os.Remove(filepath.Join(home, ".ger", "config.json")); err != nil {
			t.Fatal(err)
		}
		srv.StatusHooks["/a/config/server/version"] = http.StatusInternalServerError
		r := runCLI(t, "", srv.URL+"\nalice\n"+fakegerrit.Password+"\n\n", "setup")
		if r.code == 0 {
			t.Fatalf("exit code = 0, want failure")
		}
		r.noOut(t, "Configuration saved successfully!")
	})

	t.Run("invalid host is a config error", func(t *testing.T) {
		_, home := setupTestServer(t)
		if err := os.Remove(filepath.Join(home, ".ger", "config.json")); err != nil {
			t.Fatal(err)
		}
		r := runCLI(t, "", "https://gerrit.example.com?x=1\nalice\npw\n\n", "setup")
		r.wantCode(t, 2)
		r.wantErr(t, "query strings and fragments are not allowed")
	})

	for _, tc := range []struct {
		name  string
		stdin string
		want  string
	}{
		{"blank username is rejected", "https://gerrit.example.com\n\npw\n\n", "username is required"},
		{"blank password is rejected", "https://gerrit.example.com\nalice\n\n\n", "password is required"},
		{"closed stdin cancels setup", "", "Setup cancelled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, home := setupTestServer(t)
			if err := os.Remove(filepath.Join(home, ".ger", "config.json")); err != nil {
				t.Fatal(err)
			}
			r := runCLI(t, "", tc.stdin, "setup")
			r.wantCode(t, 2)
			r.wantErr(t, tc.want)
		})
	}

	t.Run("unwritable config directory fails to save", func(t *testing.T) {
		srv, _ := setupTestServer(t)
		blocker := filepath.Join(t.TempDir(), "blocker")
		if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("GER_CONFIG_DIR", filepath.Join(blocker, "ger"))
		r := runCLI(t, "", srv.URL+"\nalice\n"+fakegerrit.Password+"\n\n", "setup")
		r.wantCode(t, 2)
		r.wantErr(t, "Failed to create config directory")
	})
}

type cov95FailingReader struct{}

func (cov95FailingReader) Read([]byte) (int, error) { return 0, errors.New("boom") }

func TestCov95ReadPipedStdin(t *testing.T) {
	t.Run("nil stdin reads nothing", func(t *testing.T) {
		e := &Env{}
		data, ok, err := e.readPipedStdin(context.Background())
		if err != nil || ok || data != "" {
			t.Errorf("got (%q, %v, %v), want empty, false, nil", data, ok, err)
		}
	})

	t.Run("BOM is stripped", func(t *testing.T) {
		e := &Env{Stdin: strings.NewReader("\uFEFFhello\n")}
		data, ok, err := e.readPipedStdin(context.Background())
		if err != nil || !ok || data != "hello\n" {
			t.Errorf("got (%q, %v, %v), want hello, true, nil", data, ok, err)
		}
	})

	t.Run("reader error is internal", func(t *testing.T) {
		e := &Env{Stdin: cov95FailingReader{}}
		_, ok, err := e.readPipedStdin(context.Background())
		if ok {
			t.Errorf("ok = true on read error")
		}
		ae, isAppErr := apperr.As(err)
		if !isAppErr || ae.Kind != apperr.KindInternal || !strings.Contains(err.Error(), "Failed to read stdin: boom") {
			t.Errorf("err = %v, want internal stdin read error", err)
		}
	})

	t.Run("pipe from a non-terminal file is read", func(t *testing.T) {
		pr, pw, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = pr.Close() }()
		if _, err := io.WriteString(pw, "piped body"); err != nil {
			t.Fatal(err)
		}
		_ = pw.Close()
		e := &Env{Stdin: pr}
		data, ok, err := e.readPipedStdin(context.Background())
		if err != nil || !ok || data != "piped body" {
			t.Errorf("got (%q, %v, %v), want piped body, true, nil", data, ok, err)
		}
	})

	t.Run("canceled context while the reader blocks", func(t *testing.T) {
		pr, pw, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_ = pw.Close()
			_ = pr.Close()
		})
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		e := &Env{Stdin: pr}
		data, ok, err := e.readPipedStdin(ctx)
		if !errors.Is(err, context.Canceled) || ok || data != "" {
			t.Errorf("got (%q, %v, %v), want context.Canceled", data, ok, err)
		}
	})
}

func TestCov95ResolveVersion(t *testing.T) {
	cov95SaveGlobals(t)
	t.Run("explicit Version wins", func(t *testing.T) {
		Version = "v9.9.9"
		if got := resolveVersion(); got != "v9.9.9" {
			t.Errorf("resolveVersion() = %q, want v9.9.9", got)
		}
	})
	t.Run("empty Version falls back to build info", func(t *testing.T) {
		Version = ""
		got := resolveVersion()
		if got == "" {
			t.Errorf("resolveVersion() returned empty string")
		}
	})
}

func TestCov95NormalizeVoteArgs(t *testing.T) {
	cases := []struct {
		name string
		in   []string
		want []string
	}{
		{"nil input", nil, nil},
		{"empty input", []string{}, []string{}},
		{"vote label pair", []string{"vote", "12345", "--label", "Code-Review", "2"}, []string{"vote", "12345", "--label", "Code-Review=2"}},
		{"review negative score", []string{"review", "12345", "--label", "Verified", "-1"}, []string{"review", "12345", "--label", "Verified=-1"}},
		{"global flag before subcommand", []string{"--json", "vote", "--label", "X", "1"}, []string{"--json", "vote", "--label", "X=1"}},
		{"label name with equals is untouched", []string{"vote", "--label", "X=1", "2"}, []string{"vote", "--label", "X=1", "2"}},
		{"label name with colon is untouched", []string{"vote", "--label", "a:b", "2"}, []string{"vote", "--label", "a:b", "2"}},
		{"non-integer value is untouched", []string{"vote", "--label", "X", "maybe"}, []string{"vote", "--label", "X", "maybe"}},
		{"other subcommand is untouched", []string{"show", "--label", "X", "2"}, []string{"show", "--label", "X", "2"}},
		{"no subcommand is untouched", []string{"--json"}, []string{"--json"}},
		{"label flag without value is untouched", []string{"vote", "--label", "X"}, []string{"vote", "--label", "X"}},
		{"double dash stops rewriting", []string{"vote", "--", "--label", "X", "2"}, []string{"vote", "--", "--label", "X", "2"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := normalizeVoteArgs(tc.in)
			if len(got) != len(tc.want) || (len(got) > 0 && !reflect.DeepEqual(got, tc.want)) {
				t.Errorf("normalizeVoteArgs(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestCov95UnknownCommandIsUsageError(t *testing.T) {
	setupTestServer(t)
	r := runCLI(t, "", "", "no-such-command")
	r.wantCode(t, 64)
	r.wantErr(t, "unknown command")
}

func TestCov95BuildStatusCancellation(t *testing.T) {
	t.Run("context canceled during sleep stops the next fetch", func(t *testing.T) {
		cov95IsolateConfigEnv(t)
		srv, calls := cov95Scripted(t, func(int) (int, any) {
			return 200, cov95Msgs(cov95BuildStarted)
		})
		cov95WriteConfig(t, srv.URL, "")
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		env := &Env{Sleep: func(context.Context, time.Duration) error {
			cancel()
			return nil
		}}
		r := cov95Run(t, ctx, env, "build-status", "12345", "--watch")
		r.wantCode(t, 130)
		if got := cov95StateLines(t, r.stdout); !reflect.DeepEqual(got, []string{"running"}) {
			t.Errorf("states = %v, want [running]", got)
		}
		if calls.Load() != 1 {
			t.Errorf("fetched %d times, want 1", calls.Load())
		}
	})

	t.Run("sleep canceled after failure", func(t *testing.T) {
		cov95IsolateConfigEnv(t)
		srv, _ := cov95Scripted(t, func(int) (int, any) {
			return 200, cov95Msgs(cov95BuildStarted, cov95Verdict("m2", "Verified-1"))
		})
		cov95WriteConfig(t, srv.URL, "")
		env := &Env{Sleep: func(context.Context, time.Duration) error { return context.Canceled }}
		r := cov95Run(t, context.Background(), env, "build-status", "12345", "--watch", "--exit-status")
		r.wantCode(t, 130)
		if got := cov95StateLines(t, r.stdout); !reflect.DeepEqual(got, []string{"failure"}) {
			t.Errorf("states = %v, want [failure]", got)
		}
	})
}

func TestCov95SetupClosedStdinAtEachPrompt(t *testing.T) {
	for _, tc := range []struct {
		name  string
		stdin string
	}{
		{"closed at username", "https://gerrit.example.com\n"},
		{"closed at password", "https://gerrit.example.com\nalice\n"},
		{"closed at retrigger prompt", "https://gerrit.example.com\nalice\npw\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, home := setupTestServer(t)
			if err := os.Remove(filepath.Join(home, ".ger", "config.json")); err != nil {
				t.Fatal(err)
			}
			r := runCLI(t, "", tc.stdin, "setup")
			r.wantCode(t, 2)
			r.wantErr(t, "Setup cancelled")
		})
	}
}

func TestCov95ConfigAndResolutionErrors(t *testing.T) {
	t.Run("retrigger without config", func(t *testing.T) {
		_, home := setupTestServer(t)
		if err := os.Remove(filepath.Join(home, ".ger", "config.json")); err != nil {
			t.Fatal(err)
		}
		r := runCLI(t, "", "", "retrigger", "12345")
		r.wantCode(t, 2)
		r.wantErr(t, "Configuration not found")
	})

	t.Run("diff without config", func(t *testing.T) {
		_, home := setupTestServer(t)
		if err := os.Remove(filepath.Join(home, ".ger", "config.json")); err != nil {
			t.Fatal(err)
		}
		r := runCLI(t, "", "", "diff", "12345")
		r.wantCode(t, 2)
		r.wantErr(t, "Configuration not found")
	})

	t.Run("diff HEAD resolution failure", func(t *testing.T) {
		setupTestServer(t)
		r := runCLI(t, t.TempDir(), "", "diff")
		if r.code == 0 {
			t.Fatalf("exit code = 0, want failure")
		}
	})

	t.Run("failures without config", func(t *testing.T) {
		_, home := setupTestServer(t)
		if err := os.Remove(filepath.Join(home, ".ger", "config.json")); err != nil {
			t.Fatal(err)
		}
		r := runCLI(t, "", "", "failures", "12345")
		r.wantCode(t, 2)
		r.wantErr(t, "Configuration not found")
	})

	t.Run("failures HEAD resolution failure", func(t *testing.T) {
		setupTestServer(t)
		r := runCLI(t, t.TempDir(), "", "failures")
		if r.code == 0 {
			t.Fatalf("exit code = 0, want failure")
		}
	})

	t.Run("vote flag after double dash is not rewritten", func(t *testing.T) {
		in := []string{"--", "vote", "--label", "X", "1"}
		if got := normalizeVoteArgs(in); !reflect.DeepEqual(got, in) {
			t.Errorf("normalizeVoteArgs(%q) = %q, want unchanged", in, got)
		}
	})
}
