//go:build unix

package config

import (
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
}

func TestCov95WriteTinyFileSizeLimit(t *testing.T) {
	isolateEnv(t)
	dir := t.TempDir()
	t.Setenv("GER_CONFIG_DIR", dir)
	cfg := &Config{Host: "https://gerrit.example.com", Username: "alice", Password: "pw"}

	var orig syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_FSIZE, &orig); err != nil {
		t.Skip(err)
	}
	tight := orig
	tight.Cur = 1
	if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &tight); err != nil {
		t.Skip(err)
	}
	defer func() { _ = syscall.Setrlimit(syscall.RLIMIT_FSIZE, &orig) }()

	err := Write(cfg)
	if err == nil {
		t.Fatal("expected write failure under tiny RLIMIT_FSIZE")
	}
	assertConfigError(t, err)
}
