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

	"github.com/aaronshaf/ger/internal/apperr"
	"github.com/aaronshaf/ger/internal/config"
	"github.com/aaronshaf/ger/internal/fakegerrit"
)

func TestProfilesCommandLifecycleAndFormats(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GER_CONFIG_DIR", "")
	t.Setenv("GER_PROFILE", "")
	t.Setenv("GERRIT_HOST", "")
	t.Setenv("GERRIT_USERNAME", "")
	t.Setenv("GERRIT_PASSWORD", "")
	t.Setenv("GERRIT_RETRIGGER_COMMENT", "")

	// Empty state (pretty, JSON, XML).
	rEmpty := runCLI(t, "", "", "profiles")
	rEmpty.wantCode(t, apperr.ExitOK)
	rEmpty.wantOut(t, "No named profiles configured")

	rEmptyJSON := runCLI(t, "", "", "profiles", "list", "--json")
	rEmptyJSON.wantCode(t, apperr.ExitOK)
	rEmptyJSON.wantOut(t, `"profiles": []`)

	rEmptyXML := runCLI(t, "", "", "profiles", "--xml")
	rEmptyXML.wantCode(t, apperr.ExitOK)
	rEmptyXML.wantOut(t, "<profiles_result>", "<profiles>")

	// Mutually exclusive flags on list, use, delete.
	runCLI(t, "", "", "profiles", "--json", "--xml").wantCode(t, apperr.ExitUsage)
	runCLI(t, "", "", "profiles", "use", "work", "--json", "--xml").wantCode(t, apperr.ExitUsage)
	runCLI(t, "", "", "profiles", "delete", "work", "--json", "--xml").wantCode(t, apperr.ExitUsage)

	// Missing profile errors on use/delete.
	runCLI(t, "", "", "profiles", "use", "nope").wantCode(t, apperr.ExitConfig)
	runCLI(t, "", "", "profiles", "delete", "nope").wantCode(t, apperr.ExitConfig)

	// Configure two named profiles via `ger setup --profile` and `config.WriteProfile`.
	srv1 := fakegerrit.New()
	t.Cleanup(srv1.Close)
	srv2 := fakegerrit.New()
	t.Cleanup(srv2.Close)

	setupInput := srv1.URL + "\n" + fakegerrit.Username + "\n" + fakegerrit.Password + "\nrecheck\n"
	rSetup := runCLI(t, "", setupInput, "setup", "--profile", "work", "--default")
	rSetup.wantCode(t, apperr.ExitOK)
	rSetup.wantOut(t, "Configuration saved successfully")

	// Re-running setup on existing profile keeps existing values on Enter.
	rSetupKeep := runCLI(t, "", "\n\n\n\n", "setup", "--profile", "work")
	rSetupKeep.wantCode(t, apperr.ExitOK)

	// Invalid profile name rejected before prompting, and --default requires --profile.
	runCLI(t, "", "", "setup", "--profile", "bad name!").wantCode(t, apperr.ExitConfig)
	runCLI(t, "", "", "setup", "--default").wantCode(t, apperr.ExitUsage)

	// normalizeVoteArgs skips --profile <name> when locating vote/review subcommand.
	gotNorm := normalizeVoteArgs([]string{"--profile", "work", "vote", "12345", "--label", "Code-Review", "+2"})
	if strings.Join(gotNorm, " ") != "--profile work vote 12345 --label Code-Review=+2" {
		t.Fatalf("normalizeVoteArgs(--profile) = %q", strings.Join(gotNorm, " "))
	}

	// Unwritable config dir surfaces WriteProfile error in setup --profile.
	notADir := filepath.Join(t.TempDir(), "file-blocker")
	if err := os.WriteFile(notADir, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GER_CONFIG_DIR", notADir)
	runCLI(t, "", setupInput, "setup", "--profile", "work").wantCode(t, apperr.ExitConfig)
	t.Setenv("GER_CONFIG_DIR", "")

	if err := config.WriteProfile("aosp", &config.Config{
		Host:     srv2.URL,
		Username: "bob",
		Password: "secret2",
	}, false); err != nil {
		t.Fatal(err)
	}

	// List populated profiles (pretty, JSON, XML) and verify passwords never leak.
	rPretty := runCLI(t, "", "", "profiles")
	rPretty.wantCode(t, apperr.ExitOK)
	rPretty.wantOut(t, "* work", "  aosp")
	if strings.Contains(rPretty.stdout, fakegerrit.Password) || strings.Contains(rPretty.stdout, "secret2") {
		t.Fatalf("password leaked in profiles output: %s", rPretty.stdout)
	}

	rJSON := runCLI(t, "", "", "profiles", "--json")
	rJSON.wantCode(t, apperr.ExitOK)
	rJSON.wantOut(t, `"default_profile": "work"`, `"retrigger_comment": "recheck"`)
	if strings.Contains(rJSON.stdout, fakegerrit.Password) || strings.Contains(rJSON.stdout, "secret2") {
		t.Fatalf("password leaked in profiles --json: %s", rJSON.stdout)
	}

	rXML := runCLI(t, "", "", "profiles", "--xml")
	rXML.wantCode(t, apperr.ExitOK)
	rXML.wantOut(t, "<default_profile>work</default_profile>", "<retrigger_comment><![CDATA[recheck]]></retrigger_comment>")

	// Doctor displays active profile name when using a named profile.
	rDoc := runCLI(t, t.TempDir(), "", "doctor", "--profile", "work", "--json")
	rDoc.wantCode(t, apperr.ExitOK)
	rDoc.wantOut(t, "profile: work")

	// `ger profiles use` (pretty, JSON, XML).
	runCLI(t, "", "", "profiles", "use", "aosp").wantOut(t, "Default profile set to aosp")
	runCLI(t, "", "", "profiles", "use", "work", "--json").wantOut(t, `"default_profile": "work"`)
	runCLI(t, "", "", "profiles", "use", "aosp", "--xml").wantOut(t, "<default_profile>aosp</default_profile>")

	// `ger profiles delete` (pretty, JSON, XML).
	runCLI(t, "", "", "profiles", "delete", "aosp").wantOut(t, "Deleted profile aosp")
	if err := config.WriteProfile("extra1", &config.Config{Host: srv2.URL, Username: "u", Password: "p"}, false); err != nil {
		t.Fatal(err)
	}
	if err := config.WriteProfile("extra2", &config.Config{Host: srv2.URL, Username: "u", Password: "p"}, false); err != nil {
		t.Fatal(err)
	}
	runCLI(t, "", "", "profiles", "delete", "extra1", "--json").wantOut(t, `"deleted": "extra1"`)
	runCLI(t, "", "", "profiles", "delete", "extra2", "--xml").wantOut(t, "<deleted>extra2</deleted>")

	// ListProfiles error propagation on corrupted config.json.
	cfgPath, err := config.Path()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, []byte("{bad json"), 0o600); err != nil {
		t.Fatal(err)
	}
	runCLI(t, "", "", "profiles").wantCode(t, apperr.ExitConfig)
}

func TestProfileAutoMatchFromGitRemote(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GER_CONFIG_DIR", "")
	t.Setenv("GER_PROFILE", "")
	t.Setenv("GERRIT_HOST", "")
	t.Setenv("GERRIT_USERNAME", "")
	t.Setenv("GERRIT_PASSWORD", "")

	srv := fakegerrit.New()
	t.Cleanup(srv.Close)
	// Configure "other" as default, and "local" matching 127.0.0.1.
	if err := config.WriteProfile("other", &config.Config{
		Host:     "https://unreachable.invalid",
		Username: "alice",
		Password: "p1",
	}, true); err != nil {
		t.Fatal(err)
	}
	if err := config.WriteProfile("local", &config.Config{
		Host:     srv.URL,
		Username: fakegerrit.Username,
		Password: fakegerrit.Password,
	}, false); err != nil {
		t.Fatal(err)
	}

	repo := t.TempDir()
	for _, args := range [][]string{
		{"init"},
		{"remote", "add", "origin", srv.URL + "/demo"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}

	// Without --profile, git remote 127.0.0.1 auto-matches profile "local" instead of default "other"!
	r := runCLI(t, repo, "", "doctor", "--json")
	r.wantCode(t, apperr.ExitOK)
	r.wantOut(t, "profile: local")
}

type failingMCPReader struct{}

func (failingMCPReader) Read([]byte) (int, error) { return 0, errors.New("stdin broken") }

func parseRPCResponsesByID(t *testing.T, stdout string) map[int]map[string]any {
	t.Helper()
	byID := make(map[int]map[string]any)
	for _, line := range strings.Split(strings.TrimSpace(stdout), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("invalid JSON-RPC line: %v\n%s", err, line)
		}
		if _, isNotif := m["method"].(string); isNotif {
			continue
		}
		idVal, ok := m["id"].(float64)
		if !ok {
			continue
		}
		byID[int(idVal)] = m
	}
	return byID
}

func TestMCPCommandEndToEndAndErrors(t *testing.T) {
	srv, _ := setupTestServer(t)
	if err := config.WriteProfile("alt", &config.Config{
		Host:     srv.URL,
		Username: fakegerrit.Username,
		Password: fakegerrit.Password,
	}, false); err != nil {
		t.Fatal(err)
	}

	workDir := t.TempDir()
	reqLines := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"gerrit_show","arguments":{"change_id":"12345","no_diff":true,"work_dir":` + mustJSONQuote(t, workDir) + `,"profile":"alt"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"gerrit_show","arguments":{"change_id":"99999"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"gerrit_search","arguments":{"query":"-is:wip","limit":5}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"gerrit_api","arguments":{"method":"POST","path":"/changes/12345/topic","body":"@/nonexistent/local/file"}}}`,
	}, "\n") + "\n"

	r := runCLI(t, workDir, reqLines, "mcp")
	r.wantCode(t, apperr.ExitOK)
	resp := parseRPCResponsesByID(t, r.stdout)
	for _, id := range []int{1, 2, 3, 4, 5, 6} {
		if resp[id] == nil {
			t.Fatalf("missing JSON-RPC response id=%d in:\n%s", id, r.stdout)
		}
	}
	if !strings.Contains(mustJSONLine(t, resp[1]), `"2025-06-18"`) {
		t.Fatalf("unexpected initialize response: %v", resp[1])
	}
	if !strings.Contains(mustJSONLine(t, resp[2]), `"gerrit_api"`) {
		t.Fatalf("tools/list missing gerrit_api: %v", resp[2])
	}
	line3 := mustJSONLine(t, resp[3])
	if !strings.Contains(line3, `"structuredContent"`) || !strings.Contains(line3, `"isError":false`) {
		t.Fatalf("expected successful structuredContent from gerrit_show: %s", line3)
	}
	if !strings.Contains(mustJSONLine(t, resp[4]), `"isError":true`) {
		t.Fatalf("expected isError:true for 404 change: %v", resp[4])
	}
	if !strings.Contains(mustJSONLine(t, resp[5]), `"isError":false`) {
		t.Fatalf("expected negation query -is:wip to succeed via -- separator: %v", resp[5])
	}
	line6 := mustJSONLine(t, resp[6])
	if strings.Contains(line6, "no such file") || strings.Contains(line6, "Failed to read") {
		t.Fatalf("gerrit_api must not interpret @-prefixed body as local file path: %s", line6)
	}

	runCLI(t, "", "", "mcp", "--poll-interval", "0s").wantCode(t, apperr.ExitUsage)
	runCLI(t, "", "", "mcp", "--poll-interval", "-1s").wantCode(t, apperr.ExitUsage)
	runCLI(t, "", "", "mcp", "--poll-interval", "1s").wantCode(t, apperr.ExitUsage)

	// Verify lightweight 1-HTTP-request polling flags (--meta-only on show, --no-context on comments).
	beforeReqs := len(srv.GetRequests())
	rMeta := runCLI(t, workDir, "", "show", "--meta-only", "--json", "12345")
	rMeta.wantCode(t, apperr.ExitOK)
	rMeta.wantOut(t, `"status": "success"`, `"comments": []`, `"diff": ""`)
	if got := len(srv.GetRequests()) - beforeReqs; got != 1 {
		t.Fatalf("show --meta-only made %d HTTP requests, want strictly 1", got)
	}
	beforeReqs = len(srv.GetRequests())
	rNoCtx := runCLI(t, workDir, "", "comments", "--no-context", "--json", "12345")
	rNoCtx.wantCode(t, apperr.ExitOK)
	rNoCtx.wantOut(t, `"status": "success"`, `"comments":`)
	if got := len(srv.GetRequests()) - beforeReqs; got != 1 {
		t.Fatalf("comments --no-context made %d HTTP requests, want strictly 1 (no diff fan-out)", got)
	}

	fixedNow := time.Date(2026, 12, 16, 8, 0, 0, 0, time.UTC)
	pollReq := strings.Join([]string{
		`{"jsonrpc":"2.0","id":10,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":11,"method":"resources/read","params":{"uri":"gerrit://schema/types.d.ts"}}`,
		`{"jsonrpc":"2.0","id":12,"method":"resources/read","params":{"uri":"gerrit://schema/tools.json"}}`,
		`{"jsonrpc":"2.0","id":13,"method":"resources/read","params":{"uri":"gerrit://profiles"}}`,
		`{"jsonrpc":"2.0","id":14,"method":"prompts/list"}`,
		`{"jsonrpc":"2.0","id":15,"method":"prompts/get","params":{"name":"review-change","arguments":{"change_id":"12345"}}}`,
		`{"jsonrpc":"2.0","id":16,"method":"events/list"}`,
		`{"jsonrpc":"2.0","id":17,"method":"events/poll","params":{"name":"gerrit.change.updated","include_initial":true,"arguments":{"change_id":"12345"}}}`,
		`{"jsonrpc":"2.0","id":18,"method":"logging/setLevel","params":{"level":"info"}}`,
	}, "\n") + "\n"
	var pollOut, pollErr bytes.Buffer
	pollCode := Execute(context.Background(), []string{"mcp", "--poll-interval", "5s"}, &Env{
		Stdin:   strings.NewReader(pollReq),
		Stdout:  &pollOut,
		Stderr:  &pollErr,
		WorkDir: workDir,
		Sleep:   func(context.Context, time.Duration) error { return nil },
		Now:     func() time.Time { return fixedNow },
	})
	if pollCode != apperr.ExitOK {
		t.Fatalf("mcp --poll-interval 5s code = %d, stderr=%q", pollCode, pollErr.String())
	}
	pollResp := parseRPCResponsesByID(t, pollOut.String())
	for _, id := range []int{10, 11, 12, 13, 14, 15, 16, 17, 18} {
		if pollResp[id] == nil {
			t.Fatalf("poll-interval test missing response id=%d in:\n%s", id, pollOut.String())
		}
	}
	if !strings.Contains(mustJSONLine(t, pollResp[11]), "declare namespace gerrit") {
		t.Fatalf("types.d.ts missing namespace: %v", pollResp[11])
	}
	toolsJSON := pollResp[12]["result"].(map[string]any)["contents"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(toolsJSON, `"eventTypes"`) || !strings.Contains(toolsJSON, `"gerrit_show"`) {
		t.Fatalf("tools.json catalog unexpected: %.200s...", toolsJSON)
	}
	if pollResp[13]["error"] != nil {
		t.Fatalf("gerrit://profiles read failed: %v", pollResp[13])
	}
	promptRes := pollResp[15]["result"].(map[string]any)
	msgs := promptRes["messages"].([]any)
	if len(msgs) == 0 {
		t.Fatal("prompts/get returned no messages")
	}
	evList := pollResp[16]["result"].(map[string]any)
	if evList["resultType"] != "complete" || len(evList["eventTypes"].([]any)) != 3 {
		t.Fatalf("events/list unexpected: %v", evList)
	}
	evPoll := pollResp[17]["result"].(map[string]any)
	if len(evPoll["events"].([]any)) < 1 {
		t.Fatalf("events/poll include_initial expected events: %v", evPoll)
	}
	if pollResp[18]["error"] != nil {
		t.Fatalf("logging/setLevel failed: %v", pollResp[18])
	}

	roReq := strings.Join([]string{
		`{"jsonrpc":"2.0","id":20,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":21,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":22,"method":"tools/call","params":{"name":"gerrit_review","arguments":{"change_id":"12345","message":"nope"}}}`,
	}, "\n") + "\n"
	ro := runCLI(t, workDir, roReq, "mcp", "--read-only")
	ro.wantCode(t, apperr.ExitOK)
	roResp := parseRPCResponsesByID(t, ro.stdout)
	listRes := roResp[21]["result"].(map[string]any)
	tools := listRes["tools"].([]any)
	if len(tools) != 7 {
		t.Fatalf("read-only tools/list count = %d, want 7", len(tools))
	}
	for _, tool := range tools {
		tm := tool.(map[string]any)
		ann := tm["annotations"].(map[string]any)
		if ann["readOnlyHint"] != true {
			t.Fatalf("tool %q not read-only", tm["name"])
		}
		if tm["outputSchema"] == nil {
			t.Fatalf("tool %q missing outputSchema", tm["name"])
		}
	}
	reviewErr := roResp[22]["error"].(map[string]any)
	if int(reviewErr["code"].(float64)) != -32602 {
		t.Fatalf("gerrit_review in read-only expected -32602, got %v", reviewErr)
	}

	// Reader I/O error -> ExitInternal.
	var outBuf, errBuf bytes.Buffer
	code := Execute(context.Background(), []string{"mcp"}, &Env{
		Stdin:  failingMCPReader{},
		Stdout: &outBuf,
		Stderr: &errBuf,
		Sleep:  func(context.Context, time.Duration) error { return nil },
	})
	if code != apperr.ExitInternal {
		t.Fatalf("mcp read error code = %d, want %d; stderr=%q", code, apperr.ExitInternal, errBuf.String())
	}

	// Context cancellation -> ExitInterrupted.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	code = Execute(ctx, []string{"mcp"}, &Env{
		Stdin:  strings.NewReader(""),
		Stdout: &bytes.Buffer{},
		Stderr: &bytes.Buffer{},
		Sleep:  func(context.Context, time.Duration) error { return nil },
	})
	if code != apperr.ExitInterrupted {
		t.Fatalf("mcp canceled code = %d, want %d", code, apperr.ExitInterrupted)
	}
}

func mustJSONQuote(t *testing.T, s string) string {
	t.Helper()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func mustJSONLine(t *testing.T, m map[string]any) string {
	t.Helper()
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
