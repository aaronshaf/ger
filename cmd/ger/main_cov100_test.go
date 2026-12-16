package main

import (
	"bytes"
	"io"
	"os"
	"strings"
	"testing"
)

func isolateCov100Home(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GER_CONFIG_DIR", t.TempDir())
	t.Setenv("GER_PROFILE", "")
}

func TestRunCov100VersionFlagExitsZero(t *testing.T) {
	isolateCov100Home(t)

	var stdout, stderr bytes.Buffer
	code := run([]string{"--version"}, strings.NewReader(""), &stdout, &stderr)

	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", code, stderr.String())
	}
	if strings.TrimSpace(stdout.String()) == "" {
		t.Fatal("expected version output on stdout")
	}
	if stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", stderr.String())
	}
}

func TestRunCov100UnknownFlagExitsUsage(t *testing.T) {
	isolateCov100Home(t)

	var stdout, stderr bytes.Buffer
	code := run([]string{"--unknown-flag"}, strings.NewReader(""), &stdout, &stderr)

	if code != 64 {
		t.Fatalf("exit code = %d, want 64; stderr=%q", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "unknown flag") {
		t.Fatalf("stderr = %q, want it to mention the unknown flag", stderr.String())
	}
}

func TestMainCov100PassesRunCodeToExitFunc(t *testing.T) {
	isolateCov100Home(t)

	origExit := exitFunc
	origArgs := os.Args
	origStdout := os.Stdout
	t.Cleanup(func() {
		exitFunc = origExit
		os.Args = origArgs
		os.Stdout = origStdout
	})

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	os.Stdout = w

	gotCode := -1
	exitFunc = func(code int) { gotCode = code }
	os.Args = []string{"ger", "--version"}

	main()
	_ = w.Close()
	os.Stdout = origStdout

	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	if gotCode != 0 {
		t.Fatalf("exitFunc got code %d, want 0", gotCode)
	}
	if strings.TrimSpace(string(out)) == "" {
		t.Fatal("expected version output routed to os.Stdout")
	}
}
