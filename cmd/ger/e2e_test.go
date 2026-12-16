package main_test

import (
	"bufio"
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
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/aaronshaf/ger/internal/apperr"
	"github.com/aaronshaf/ger/internal/fakegerrit"
	"github.com/aaronshaf/ger/internal/gerrit"
)

type procResult struct {
	stdout string
	stderr string
	code   int
}

func buildGerBinary(t *testing.T) string {
	t.Helper()
	binName := "ger"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	binPath := filepath.Join(t.TempDir(), binName)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "build", "-o", binPath, ".")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build failed: %v\n%s", err, string(out))
	}
	return binPath
}

func isolatedEnv(home, cfgDir, host, user, pass string) []string {
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		switch k {
		case "HOME", "GER_CONFIG_DIR", "GER_PROFILE", "GERRIT_HOST", "GERRIT_USERNAME", "GERRIT_PASSWORD", "NO_COLOR":
			continue
		default:
			env = append(env, kv)
		}
	}
	env = append(env,
		"HOME="+home,
		"GER_CONFIG_DIR="+cfgDir,
		"GER_PROFILE=",
		"GERRIT_HOST="+host,
		"GERRIT_USERNAME="+user,
		"GERRIT_PASSWORD="+pass,
		"NO_COLOR=1",
	)
	return env
}

func runGer(t *testing.T, bin string, env []string, stdin string, args ...string) procResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = env
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	code := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			code = exitErr.ExitCode()
		} else {
			t.Fatalf("exec %v failed unexpectedly: %v\nstderr:\n%s", args, err, stderr.String())
		}
	}
	return procResult{stdout: stdout.String(), stderr: stderr.String(), code: code}
}

func TestCompiledBinaryE2E(t *testing.T) {
	bin := buildGerBinary(t)

	srv := fakegerrit.New()
	defer srv.Close()

	// Seed extra fixtures before starting the listening HTTP wrapper so Go's
	// race detector observes a happens-before edge between these writes and
	// incoming request handler goroutines.
	srv.Changes["55555"] = &gerrit.ChangeInfo{
		ID:       "demo-repo~main~I5555555555555555555555555555555555555555",
		Project:  "demo-repo",
		Branch:   "main",
		ChangeID: "I5555555555555555555555555555555555555555",
		Subject:  "pending ci change",
		Status:   "NEW",
		Number:   55555,
	}
	srv.Messages["55555"] = []gerrit.MessageInfo{
		{
			ID:             "m_start",
			Date:           "2026-01-12 14:00:00.000000000",
			RevisionNumber: 1,
			Message:        "Patch Set 1:\n\nBuild Started https://jenkins.example.com/job/demo/1/",
		},
	}
	srv.FileContents["big/file.txt"] = strings.Repeat("0123456789abcdef\n", 16*1024) // ~272KB (> OS pipe buffer)

	front := httptest.NewServer(srv.Server.Config.Handler)
	defer front.Close()

	home := t.TempDir()
	cfgDir := filepath.Join(home, "empty-cfg")
	env := isolatedEnv(home, cfgDir, front.URL, fakegerrit.Username, fakegerrit.Password)

	t.Run("version and help", func(t *testing.T) {
		rVer := runGer(t, bin, env, "", "--version")
		if rVer.code != apperr.ExitOK || strings.TrimSpace(rVer.stdout) == "" {
			t.Fatalf("--version: code=%d stdout=%q stderr=%q", rVer.code, rVer.stdout, rVer.stderr)
		}

		rHelp := runGer(t, bin, env, "", "--help")
		if rHelp.code != apperr.ExitOK || !strings.Contains(rHelp.stdout, "Gerrit Code Review CLI") {
			t.Fatalf("--help: code=%d stdout=%q stderr=%q", rHelp.code, rHelp.stdout, rHelp.stderr)
		}
	})

	t.Run("core read commands JSON, XML, and raw content", func(t *testing.T) {
		rShow := runGer(t, bin, env, "", "show", "12345", "--json")
		if rShow.code != apperr.ExitOK {
			t.Fatalf("show --json failed: code=%d stderr=%s", rShow.code, rShow.stderr)
		}
		var showObj map[string]any
		if err := json.Unmarshal([]byte(rShow.stdout), &showObj); err != nil {
			t.Fatalf("show --json invalid JSON: %v\n%s", err, rShow.stdout)
		}
		if showObj["status"] != "success" {
			t.Fatalf("show --json status=%v", showObj["status"])
		}

		rList := runGer(t, bin, env, "", "list", "--xml")
		if rList.code != apperr.ExitOK {
			t.Fatalf("list --xml failed: code=%d stderr=%s", rList.code, rList.stderr)
		}
		dec := xml.NewDecoder(strings.NewReader(rList.stdout))
		for {
			_, err := dec.Token()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatalf("list --xml invalid XML: %v\n%s", err, rList.stdout)
			}
		}

		rCat := runGer(t, bin, env, "", "cat", "12345", "src/cache.go")
		if rCat.code != apperr.ExitOK || rCat.stdout != srv.FileContents["src/cache.go"] {
			t.Fatalf("cat: code=%d stdout=%q want=%q stderr=%s",
				rCat.code, rCat.stdout, srv.FileContents["src/cache.go"], rCat.stderr)
		}

		rDrafts := runGer(t, bin, env, "", "drafts", "12345", "--json")
		if rDrafts.code != apperr.ExitOK {
			t.Fatalf("drafts --json failed: code=%d stderr=%s", rDrafts.code, rDrafts.stderr)
		}
		var draftsObj map[string]any
		if err := json.Unmarshal([]byte(rDrafts.stdout), &draftsObj); err != nil || draftsObj["status"] != "success" {
			t.Fatalf("drafts --json invalid: err=%v out=%s", err, rDrafts.stdout)
		}

		rComments := runGer(t, bin, env, "", "comments", "12345", "--json")
		if rComments.code != apperr.ExitOK {
			t.Fatalf("comments --json failed: code=%d stderr=%s", rComments.code, rComments.stderr)
		}
		var commentsObj map[string]any
		if err := json.Unmarshal([]byte(rComments.stdout), &commentsObj); err != nil || commentsObj["status"] != "success" {
			t.Fatalf("comments --json invalid: err=%v out=%s", err, rComments.stdout)
		}
	})

	t.Run("real stdin pipe batch comment", func(t *testing.T) {
		batchPayload := `[{"file":"src/cache.go","line":5,"message":"e2e batch line comment"}]`
		r := runGer(t, bin, env, batchPayload, "comment", "12345", "--batch", "--json")
		if r.code != apperr.ExitOK {
			t.Fatalf("comment --batch --json failed: code=%d stdout=%s stderr=%s", r.code, r.stdout, r.stderr)
		}
		var out map[string]any
		if err := json.Unmarshal([]byte(r.stdout), &out); err != nil || out["status"] != "success" {
			t.Fatalf("invalid batch JSON output: err=%v out=%s", err, r.stdout)
		}
		posted := srv.GetPostedReviews()
		if len(posted) == 0 {
			t.Fatal("expected posted review in fakegerrit")
		}
		last := posted[len(posted)-1]
		if cs := last.Body.Comments["src/cache.go"]; len(cs) != 1 || cs[0].Message != "e2e batch line comment" {
			t.Fatalf("unexpected posted review: %+v", last)
		}
	})

	t.Run("real OS exit codes", func(t *testing.T) {
		// 404 -> ExitNotFound (5)
		r404 := runGer(t, bin, env, "", "show", "99999")
		if r404.code != apperr.ExitNotFound {
			t.Fatalf("404 exit code = %d, want %d (ExitNotFound)", r404.code, apperr.ExitNotFound)
		}

		// 401 -> ExitAuth (3)
		badPassEnv := isolatedEnv(home, cfgDir, front.URL, fakegerrit.Username, "wrong-password")
		r401 := runGer(t, bin, badPassEnv, "", "show", "12345")
		if r401.code != apperr.ExitAuth {
			t.Fatalf("401 exit code = %d, want %d (ExitAuth)", r401.code, apperr.ExitAuth)
		}

		// unknown flag and --json --xml -> ExitUsage (64)
		rUnknown := runGer(t, bin, env, "", "show", "12345", "--does-not-exist")
		if rUnknown.code != apperr.ExitUsage {
			t.Fatalf("unknown flag exit code = %d, want %d (ExitUsage)", rUnknown.code, apperr.ExitUsage)
		}
		rConflict := runGer(t, bin, env, "", "show", "12345", "--json", "--xml")
		if rConflict.code != apperr.ExitUsage {
			t.Fatalf("--json --xml exit code = %d, want %d (ExitUsage)", rConflict.code, apperr.ExitUsage)
		}

		// unreachable host -> ExitNetwork (4)
		closedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		closedURL := closedSrv.URL
		closedSrv.Close()
		netEnv := isolatedEnv(home, cfgDir, closedURL, fakegerrit.Username, fakegerrit.Password)
		rNet := runGer(t, bin, netEnv, "", "show", "12345")
		if rNet.code != apperr.ExitNetwork {
			t.Fatalf("unreachable host exit code = %d, want %d (ExitNetwork)", rNet.code, apperr.ExitNetwork)
		}
	})

	t.Run("SIGINT and SIGTERM interrupt build-status watch with exit 130", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("Unix signals not supported on Windows")
		}

		for _, sig := range []os.Signal{os.Interrupt, syscall.SIGTERM} {
			sigName := sig.String()
			t.Run(sigName, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()

				cmd := exec.CommandContext(ctx, bin, "build-status", "55555", "--watch", "--interval", "10")
				cmd.Env = env
				stdoutPipe, err := cmd.StdoutPipe()
				if err != nil {
					t.Fatal(err)
				}
				var stderr bytes.Buffer
				cmd.Stderr = &stderr

				if err := cmd.Start(); err != nil {
					t.Fatalf("Start failed: %v", err)
				}

				firstLine := make(chan string, 1)
				go func() {
					sc := bufio.NewScanner(stdoutPipe)
					if sc.Scan() {
						firstLine <- sc.Text()
					}
					close(firstLine)
				}()

				select {
				case line, ok := <-firstLine:
					if !ok || !strings.Contains(line, `"state":"running"`) {
						_ = cmd.Process.Kill()
						_ = cmd.Wait()
						t.Fatalf("unexpected first watch line: ok=%v line=%q stderr=%s", ok, line, stderr.String())
					}
				case <-time.After(5 * time.Second):
					_ = cmd.Process.Kill()
					_ = cmd.Wait()
					t.Fatalf("timed out waiting for watch initial output; stderr=%s", stderr.String())
				}

				if err := cmd.Process.Signal(sig); err != nil {
					t.Fatalf("Signal(%v) failed: %v", sig, err)
				}

				waitErr := cmd.Wait()
				var exitErr *exec.ExitError
				if !errors.As(waitErr, &exitErr) {
					t.Fatalf("expected ExitError with code %d, got %v (stderr=%s)", apperr.ExitInterrupted, waitErr, stderr.String())
				}
				if exitErr.ExitCode() != apperr.ExitInterrupted {
					t.Fatalf("signal %v exit code = %d, want %d (stderr=%s)", sig, exitErr.ExitCode(), apperr.ExitInterrupted, stderr.String())
				}
			})
		}
	})

	t.Run("SIGPIPE broken pipe exits cleanly without panic", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("SIGPIPE semantics are Unix-specific")
		}

		pr, pw, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer pr.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		cmd := exec.CommandContext(ctx, bin, "cat", "12345", "big/file.txt")
		cmd.Env = env
		cmd.Stdout = pw
		var stderr bytes.Buffer
		cmd.Stderr = &stderr

		if err := cmd.Start(); err != nil {
			_ = pw.Close()
			t.Fatal(err)
		}
		_ = pw.Close()

		buf := make([]byte, 16)
		if _, err := io.ReadFull(pr, buf); err != nil {
			t.Fatalf("ReadFull 16 bytes failed: %v", err)
		}
		_ = pr.Close()

		waitErr := cmd.Wait()
		if stderr.Len() != 0 {
			t.Fatalf("expected empty stderr on broken pipe, got:\n%s", stderr.String())
		}
		if waitErr != nil {
			t.Fatalf("expected exit 0 on broken pipe, got %v", waitErr)
		}
	})

	t.Run("8 concurrent OS subprocesses", func(t *testing.T) {
		const n = 8
		var (
			wg   sync.WaitGroup
			mu   sync.Mutex
			errs []string
		)
		cmds := [][]string{
			{"show", "12345", "--json"},
			{"list", "--json"},
			{"comments", "12345", "--json"},
			{"drafts", "12345", "--json"},
			{"files", "12345", "--json"},
			{"revisions", "12345", "--json"},
			{"related", "12345", "--json"},
			{"projects", "--json"},
		}

		for i := range n {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				args := cmds[idx%len(cmds)]
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				defer cancel()
				cmd := exec.CommandContext(ctx, bin, args...)
				cmd.Env = env
				var out, errb bytes.Buffer
				cmd.Stdout = &out
				cmd.Stderr = &errb
				if err := cmd.Run(); err != nil {
					mu.Lock()
					errs = append(errs, fmt.Sprintf("proc %d %v failed: %v stderr=%s", idx, args, err, errb.String()))
					mu.Unlock()
					return
				}
				var js map[string]any
				if err := json.Unmarshal(out.Bytes(), &js); err != nil || js["status"] != "success" {
					mu.Lock()
					errs = append(errs, fmt.Sprintf("proc %d %v invalid JSON: err=%v out=%s", idx, args, err, out.String()))
					mu.Unlock()
				}
			}(i)
		}
		wg.Wait()
		if len(errs) > 0 {
			t.Fatalf("concurrent subprocess failures:\n%s", strings.Join(errs, "\n"))
		}
	})
}

func mcpIsolatedEnv(home string) []string {
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		switch k {
		case "HOME", "USERPROFILE", "GER_CONFIG_DIR", "GER_PROFILE", "GERRIT_HOST", "GERRIT_USERNAME", "GERRIT_PASSWORD", "NO_COLOR":
			continue
		default:
			env = append(env, kv)
		}
	}
	env = append(env,
		"HOME="+home,
		"USERPROFILE="+home,
		"GER_CONFIG_DIR=",
		"GER_PROFILE=",
		"GERRIT_HOST=",
		"GERRIT_USERNAME=",
		"GERRIT_PASSWORD=",
		"NO_COLOR=1",
	)
	return env
}

func readMCPStdoutLines(t *testing.T, r io.Reader) []string {
	t.Helper()
	var lines []string
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 10*1024*1024)
	for sc.Scan() {
		if s := strings.TrimSpace(sc.Text()); s != "" {
			lines = append(lines, s)
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("read MCP stdout: %v", err)
	}
	return lines
}

func mcpResponsesByID(t *testing.T, lines []string) map[int]map[string]any {
	t.Helper()
	byID := make(map[int]map[string]any)
	for _, line := range lines {
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("invalid JSON-RPC: %v\n%s", err, line)
		}
		if _, ok := m["method"].(string); ok {
			continue
		}
		id, ok := m["id"].(float64)
		if !ok {
			continue
		}
		byID[int(id)] = m
	}
	return byID
}

func TestE2EMCPServerStdio(t *testing.T) {
	binPath := buildGerBinary(t)

	srv := fakegerrit.New()
	defer srv.Close()

	home := t.TempDir()
	gerDir := filepath.Join(home, ".ger")
	if err := os.MkdirAll(gerDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gerDir, "config.json"), []byte(srv.ConfigJSON()), 0o600); err != nil {
		t.Fatal(err)
	}
	env := mcpIsolatedEnv(home)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, binPath, "mcp", "--read-only", "--poll-interval", "20ms")
	cmd.Env = env

	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	req := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2026-07-28"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"resources/read","params":{"uri":"gerrit://schema/types.d.ts"}}`,
		`{"jsonrpc":"2.0","id":4,"method":"prompts/get","params":{"name":"review-change","arguments":{"change_id":"12345"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"events/list"}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"gerrit_show","arguments":{"change_id":"12345","no_diff":true}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"gerrit_review","arguments":{"change_id":"12345","message":"blocked"}}}`,
	}, "\n") + "\n"

	var stdoutBuf bytes.Buffer
	readDone := make(chan error, 1)
	go func() {
		_, err := io.Copy(&stdoutBuf, stdoutPipe)
		readDone <- err
	}()

	if _, err := io.WriteString(stdinPipe, req); err != nil {
		t.Fatal(err)
	}
	if err := stdinPipe.Close(); err != nil {
		t.Fatal(err)
	}

	waitErr := cmd.Wait()
	if copyErr := <-readDone; copyErr != nil {
		t.Fatalf("read stdout: %v", copyErr)
	}
	stdoutLines := readMCPStdoutLines(t, strings.NewReader(stdoutBuf.String()))

	if waitErr != nil {
		t.Fatalf("ger mcp wait: %v stderr=%q", waitErr, stderr.String())
	}
	if stderr.Len() != 0 {
		t.Fatalf("expected empty stderr, got:\n%s", stderr.String())
	}

	resp := mcpResponsesByID(t, stdoutLines)
	for _, id := range []int{1, 2, 3, 4, 5, 6, 7} {
		if resp[id] == nil {
			t.Fatalf("missing response id=%d in:\n%s", id, strings.Join(stdoutLines, "\n"))
		}
	}

	initRes := resp[1]["result"].(map[string]any)
	if initRes["protocolVersion"] != "2026-07-28" {
		t.Fatalf("protocolVersion = %v", initRes["protocolVersion"])
	}
	caps := initRes["capabilities"].(map[string]any)
	if caps["resources"].(map[string]any)["subscribe"] != true {
		t.Fatalf("resources.subscribe missing: %v", caps)
	}
	for _, key := range []string{"tools", "prompts"} {
		if caps[key] == nil {
			t.Fatalf("capability %q missing", key)
		}
	}
	ext := caps["extensions"].(map[string]any)["io.modelcontextprotocol/events"].(map[string]any)
	if ext == nil {
		t.Fatalf("events extension missing: %v", caps)
	}

	listRes := resp[2]["result"].(map[string]any)
	tools := listRes["tools"].([]any)
	if len(tools) != 7 {
		t.Fatalf("read-only tool count = %d, want 7", len(tools))
	}
	for _, tool := range tools {
		tm := tool.(map[string]any)
		if tm["outputSchema"] == nil {
			t.Fatalf("tool %q missing outputSchema", tm["name"])
		}
	}

	typesText := resp[3]["result"].(map[string]any)["contents"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(typesText, "declare namespace gerrit") {
		t.Fatalf("types.d.ts missing namespace")
	}
	if !strings.Contains(typesText, "Promise<") {
		t.Fatalf("types.d.ts missing typed Promise signatures")
	}
	if strings.Contains(typesText, "function gerrit_review(") {
		t.Fatalf("write tool gerrit_review must be omitted in read-only types.d.ts")
	}

	promptRes := resp[4]["result"].(map[string]any)
	msgs := promptRes["messages"].([]any)
	if len(msgs) == 0 {
		t.Fatal("empty prompt messages")
	}
	msg := msgs[0].(map[string]any)
	content := msg["content"].(map[string]any)["text"].(string)
	if strings.TrimSpace(content) == "" {
		t.Fatal("empty prompt text")
	}

	evList := resp[5]["result"].(map[string]any)
	eventTypes := evList["eventTypes"].([]any)
	if len(eventTypes) != 3 {
		t.Fatalf("event type count = %d", len(eventTypes))
	}
	wantEvents := map[string]bool{
		"gerrit.change.updated":   false,
		"gerrit.comment.created":  false,
		"gerrit.incoming.updated": false,
	}
	for _, et := range eventTypes {
		name := et.(map[string]any)["name"].(string)
		if _, ok := wantEvents[name]; ok {
			wantEvents[name] = true
		}
	}
	for name, seen := range wantEvents {
		if !seen {
			t.Fatalf("missing event type %q", name)
		}
	}

	showRes := resp[6]["result"].(map[string]any)
	if showRes["structuredContent"] == nil || showRes["isError"] == true {
		t.Fatalf("gerrit_show failed: %v", showRes)
	}

	reviewErr := resp[7]["error"].(map[string]any)
	if int(reviewErr["code"].(float64)) != -32602 {
		t.Fatalf("gerrit_review expected -32602, got %v", reviewErr)
	}
}
