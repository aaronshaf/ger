package cli

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aaronshaf/ger/internal/apperr"
)

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func startHTTPMCP(t *testing.T, workDir string, extra ...string) (base string, stop func() int) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	stderr := &lockedBuffer{}
	codeCh := make(chan int, 1)
	args := append([]string{"mcp", "--http", "127.0.0.1:0"}, extra...)
	go func() {
		codeCh <- Execute(ctx, args, &Env{
			Stdin:   strings.NewReader(""),
			Stdout:  &lockedBuffer{},
			Stderr:  stderr,
			WorkDir: workDir,
			Sleep:   func(context.Context, time.Duration) error { return nil },
		})
	}()
	re := regexp.MustCompile(`http://[^\s]+/mcp`)
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if m := re.FindString(stderr.String()); m != "" {
			return m, func() int {
				cancel()
				return <-codeCh
			}
		}
		select {
		case code := <-codeCh:
			t.Fatalf("server exited early with %d: %s", code, stderr.String())
		case <-time.After(10 * time.Millisecond):
		}
	}
	cancel()
	t.Fatalf("server did not start: %s", stderr.String())
	return "", nil
}

func postMCP(t *testing.T, url, body, token string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(data)
}

func TestMCPHTTPServesToolsAgainstFakeGerrit(t *testing.T) {
	srv, _ := setupTestServer(t)
	srv.CommitMessages = map[string]string{"12345": "fix: x\n\nBug: 77\n"}
	t.Setenv("GER_MCP_TOKEN", "tok")
	url, stop := startHTTPMCP(t, t.TempDir(), "--max-concurrent", "2", "--allow-origin", "https://ide.example")

	if code, _ := postMCP(t, url, `{"jsonrpc":"2.0","id":1,"method":"ping"}`, ""); code != http.StatusUnauthorized {
		t.Fatalf("no token = %d", code)
	}
	code, body := postMCP(t, url, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"gerrit_bugs","arguments":{"change_id":"12345"}}}`, "tok")
	if code != 200 || !strings.Contains(body, `\"id\": \"77\"`) && !strings.Contains(body, `"id":"77"`) {
		t.Fatalf("bugs = %d %s", code, body)
	}
	if got := stop(); got != apperr.ExitInterrupted {
		t.Fatalf("exit = %d", got)
	}
}

func TestMCPHTTPAndExtensionFlagErrors(t *testing.T) {
	setupTestServer(t)
	dir := t.TempDir()
	runCLI(t, dir, "", "mcp", "--allow-origin", "https://x").wantCode(t, apperr.ExitUsage)
	runCLI(t, dir, "", "mcp", "--max-concurrent", "2").wantCode(t, apperr.ExitUsage)
	runCLI(t, dir, "", "mcp", "--http", "127.0.0.1:0", "--max-concurrent", "-1").wantCode(t, apperr.ExitUsage)
	runCLI(t, dir, "", "mcp", "--extensions", filepath.Join(dir, "missing.json")).wantCode(t, apperr.ExitUsage)
	if r := runCLI(t, dir, "", "mcp", "--http", "not-an-address"); r.code == 0 {
		t.Fatalf("bad address should fail: %+v", r)
	}
	t.Setenv("GER_MCP_TOKEN", "")
	if r := runCLI(t, dir, "", "mcp", "--http", "0.0.0.0:0"); r.code == 0 || !strings.Contains(r.stderr, "bearer token") {
		t.Fatalf("non-loopback without token: %+v", r)
	}
}

func TestMCPExtensionsRunThroughCLI(t *testing.T) {
	srv, _ := setupTestServer(t)
	srv.CommitMessages = map[string]string{"12345": "subject\n\nChange-Id: Iabc\n"}
	dir := t.TempDir()
	file := filepath.Join(dir, "ext.json")
	doc := `{"tools":[{"name":"gerrit_commit_message","description":"Commit message","path":"/changes/{change_id}/message","params":[{"name":"change_id","in":"path","required":true}]}]}`
	if err := os.WriteFile(file, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	req := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"gerrit_commit_message","arguments":{"change_id":"12345"}}}`
	r := runCLI(t, dir, req+"\n", "mcp", "--extensions", file)
	if r.code != 0 || !strings.Contains(r.stdout, "Change-Id: Iabc") {
		t.Fatalf("extension call = %+v", r)
	}
}
