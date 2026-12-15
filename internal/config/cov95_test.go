package config

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
)

func TestCov95WriteRenameFailureAndRewrite(t *testing.T) {
	t.Run("config path is directory", func(t *testing.T) {
		isolateEnv(t)
		dir := t.TempDir()
		t.Setenv("GER_CONFIG_DIR", dir)
		if err := os.Mkdir(filepath.Join(dir, "config.json"), 0o700); err != nil {
			t.Fatal(err)
		}
		cfg := &Config{Host: "https://gerrit.example.com", Username: "alice", Password: "pw"}
		err := Write(cfg)
		assertConfigError(t, err)
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".config-") {
				t.Errorf("temp file should be cleaned up, found %q", e.Name())
			}
		}
	})

	t.Run("atomic rewrite preserves 0600", func(t *testing.T) {
		isolateEnv(t)
		dir := t.TempDir()
		t.Setenv("GER_CONFIG_DIR", dir)
		cfg := &Config{Host: "https://gerrit.example.com", Username: "alice", Password: "pw"}
		if err := Write(cfg); err != nil {
			t.Fatal(err)
		}
		cfg.Password = "pw2"
		if err := Write(cfg); err != nil {
			t.Fatalf("rewrite: %v", err)
		}
		if runtime.GOOS != "windows" {
			info, err := os.Stat(filepath.Join(dir, "config.json"))
			if err != nil {
				t.Fatal(err)
			}
			if info.Mode().Perm() != 0o600 {
				t.Errorf("perm = %o, want 0600", info.Mode().Perm())
			}
		}
		raw, err := os.ReadFile(filepath.Join(dir, "config.json"))
		if err != nil {
			t.Fatal(err)
		}
		var decoded Config
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatal(err)
		}
		if decoded.Password != "pw2" {
			t.Errorf("password = %q", decoded.Password)
		}
	})
}

func TestCov95WriteTempFileErrors(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("RLIMIT_FSIZE not used on Windows")
	}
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

	err := Write(cfg)
	_ = syscall.Setrlimit(syscall.RLIMIT_FSIZE, &orig)
	assertConfigError(t, err)
}

func TestCov95WriteDirResolutionError(t *testing.T) {
	isolateEnv(t)
	t.Setenv("HOME", "")
	t.Setenv("GER_CONFIG_DIR", "")
	cfg := &Config{Host: "https://gerrit.example.com", Username: "alice", Password: "pw"}
	err := Write(cfg)
	assertConfigError(t, err)
	if _, statErr := os.Stat(filepath.Join(".ger", "config.json")); statErr == nil {
		t.Error("should not create config when Dir fails")
	}
}

func TestCov95WriteTinyFileSizeLimit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("RLIMIT_FSIZE not used on Windows")
	}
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
	err := Write(cfg)
	_ = syscall.Setrlimit(syscall.RLIMIT_FSIZE, &orig)
	if err == nil {
		t.Fatal("expected write failure under tiny RLIMIT_FSIZE")
	}
	assertConfigError(t, err)
}

func TestCov95ReadAndHostHelpers(t *testing.T) {
	isolateEnv(t)
	dir := t.TempDir()
	t.Setenv("GER_CONFIG_DIR", dir)
	// Host with only scheme after normalize edge via Read path.
	if err := os.WriteFile(filepath.Join(dir, "config.json"),
		[]byte(`{"host":"https://gerrit.example.com/r/","username":"u","password":"p"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := Read(nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.NormalizedHost() != "https://gerrit.example.com/r" {
		t.Errorf("NormalizedHost = %q", got.NormalizedHost())
	}
	hdr := got.AuthHeader()
	if !strings.HasPrefix(hdr, "Basic ") {
		t.Errorf("AuthHeader = %q", hdr)
	}
	if err := ValidateHost("https://gerrit.example.com/r"); err != nil {
		t.Errorf("ValidateHost valid: %v", err)
	}
	if nh := NormalizeHost("host.example.com/"); nh != "https://host.example.com" {
		t.Errorf("NormalizeHost = %q", nh)
	}
}

func FuzzValidateHost(f *testing.F) {
	f.Add("https://gerrit.example.com")
	f.Add("not a url")
	f.Add("https://alice:secret@gerrit.example.com")
	f.Fuzz(func(t *testing.T, raw string) {
		_ = ValidateHost(raw)
	})
}

func FuzzNormalizeHost(f *testing.F) {
	f.Add("gerrit.example.com")
	f.Add("https://gerrit.example.com/path?q=1")
	f.Fuzz(func(t *testing.T, raw string) {
		first := NormalizeHost(raw)
		second := NormalizeHost(first)
		if strings.HasSuffix(first, "/") && first != "" {
			t.Fatalf("trailing slash: %q", first)
		}
		if err := ValidateHost(first); err == nil && first != "" {
			if second != first {
				t.Fatalf("not idempotent on valid host: %q -> %q -> %q", raw, first, second)
			}
			u, parseErr := url.Parse(first)
			if parseErr != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
				t.Fatalf("valid host with creds/query/fragment: %q", first)
			}
		}
	})
}
