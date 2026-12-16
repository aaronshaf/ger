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
	outLines := strings.Split(strings.TrimSpace(r.stdout), "\n")
	if len(outLines) != 6 {
		t.Fatalf("expected 6 JSON-RPC response lines, got %d:\n%s", len(outLines), r.stdout)
	}
	for i, line := range outLines {
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("line %d invalid JSON-RPC: %v\n%s", i, err, line)
		}
	}
	if !strings.Contains(outLines[0], `"2025-06-18"`) {
		t.Fatalf("unexpected initialize response: %s", outLines[0])
	}
	if !strings.Contains(outLines[1], `"gerrit_api"`) {
		t.Fatalf("tools/list missing gerrit_api: %s", outLines[1])
	}
	if !strings.Contains(outLines[2], `"structuredContent"`) || !strings.Contains(outLines[2], `"isError":false`) {
		t.Fatalf("expected successful structuredContent from gerrit_show: %s", outLines[2])
	}
	if !strings.Contains(outLines[3], `"isError":true`) {
		t.Fatalf("expected isError:true for 404 change: %s", outLines[3])
	}
	if !strings.Contains(outLines[4], `"isError":false`) {
		t.Fatalf("expected negation query -is:wip to succeed via -- separator: %s", outLines[4])
	}
	if strings.Contains(outLines[5], "no such file") || strings.Contains(outLines[5], "Failed to read") {
		t.Fatalf("gerrit_api must not interpret @-prefixed body as local file path: %s", outLines[5])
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
