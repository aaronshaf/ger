//go:build unix

package config

import (
	"os"
	"strings"
	"syscall"
	"testing"
)

func TestCov95WriteTempFileErrors(t *testing.T) {
	isolateEnv(t)
	dir := t.TempDir()
	t.Setenv("GER_CONFIG_DIR", dir)
	cfg := &Config{Host: "https://gerrit.example.com", Username: "alice", Password: strings.Repeat("x", 2048)}

	var orig syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_FSIZE, &orig); err != nil {
		t.Skip(err)
	}
	tight := orig
	tight.Cur = 128
	if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &tight); err != nil {
		t.Skip(err)
	}
	defer func() { _ = syscall.Setrlimit(syscall.RLIMIT_FSIZE, &orig) }()

	err := Write(cfg)
	assertConfigError(t, err)

	entries, readErr := os.ReadDir(dir)
	if readErr != nil {
		t.Fatal(readErr)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".config-") {
			t.Errorf("temp file left behind after EFBIG write failure: %q", e.Name())
		}
	}
}
