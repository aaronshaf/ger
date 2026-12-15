package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/aaronshaf/ger/internal/apperr"
)

func assertConfigError(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	ae, ok := apperr.As(err)
	if !ok {
		t.Fatalf("expected *apperr.Error, got %T: %v", err, err)
	}
	if ae.Kind != apperr.KindConfig {
		t.Errorf("error Kind = %v, want KindConfig (%v): %v", ae.Kind, apperr.KindConfig, err)
	}
}

func TestDirAndPath(t *testing.T) {
	home := isolateEnv(t)

	dir, err := Dir()
	if err != nil {
		t.Fatalf("Dir() failed: %v", err)
	}
	wantDefault := filepath.Join(home, ".ger")
	if dir != wantDefault {
		t.Errorf("Dir() = %q, want %q", dir, wantDefault)
	}

	p, err := Path()
	if err != nil {
		t.Fatalf("Path() failed: %v", err)
	}
	if wantPath := filepath.Join(wantDefault, "config.json"); p != wantPath {
		t.Errorf("Path() = %q, want %q", p, wantPath)
	}

	override := filepath.Join(t.TempDir(), "custom-ger", "")
	t.Setenv("GER_CONFIG_DIR", override+string(filepath.Separator))
	dir, err = Dir()
	if err != nil {
		t.Fatalf("Dir() with override failed: %v", err)
	}
	if dir != filepath.Clean(override) {
		t.Errorf("Dir() with GER_CONFIG_DIR = %q, want %q", dir, filepath.Clean(override))
	}

	p, err = Path()
	if err != nil {
		t.Fatalf("Path() with override failed: %v", err)
	}
	if wantPath := filepath.Join(filepath.Clean(override), "config.json"); p != wantPath {
		t.Errorf("Path() with override = %q, want %q", p, wantPath)
	}

	t.Setenv("GER_CONFIG_DIR", "")
	t.Setenv("HOME", "")
	if _, err := Dir(); err == nil {
		t.Error("Dir() with empty HOME and empty GER_CONFIG_DIR = nil, want error")
	} else {
		assertConfigError(t, err)
	}
	if _, err := Path(); err == nil {
		t.Error("Path() with empty HOME = nil, want error")
	}
}

func TestNormalizeHostAndNormalizedHost(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"   \t\n ", ""},
		{"gerrit.example.com", "https://gerrit.example.com"},
		{"gerrit.example.com/", "https://gerrit.example.com"},
		{"http://gerrit.example.com///", "http://gerrit.example.com"},
		{"  https://gerrit.example.com:8080/r/  ", "https://gerrit.example.com:8080/r"},
	}
	for _, tc := range cases {
		if got := NormalizeHost(tc.in); got != tc.want {
			t.Errorf("NormalizeHost(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	cfg := &Config{Host: "https://gerrit.example.com///"}
	if got := cfg.NormalizedHost(); got != "https://gerrit.example.com" {
		t.Errorf("NormalizedHost() = %q, want %q", got, "https://gerrit.example.com")
	}
}

func TestValidateHostEdgeCases(t *testing.T) {
	invalid := []struct {
		name string
		raw  string
	}{
		{"missing scheme", "gerrit.example.com"},
		{"ftp scheme", "ftp://gerrit.example.com"},
		{"embedded creds https", "https://alice:super-secret-pw@gerrit.example.com"},
		{"embedded creds ftp", "ftp://alice:super-secret-pw@gerrit.example.com"},
		{"query string", "https://gerrit.example.com?foo=bar"},
		{"fragment", "https://gerrit.example.com#section"},
		{"empty host", "https://"},
		{"empty string", ""},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateHost(tc.raw)
			assertConfigError(t, err)
			if strings.Contains(err.Error(), "super-secret-pw") {
				t.Fatalf("error message leaked password: %s", err.Error())
			}
		})
	}

	valid := []string{
		"http://localhost:8080",
		"https://gerrit.example.com",
		"https://gerrit.example.com:8443/r",
	}
	for _, raw := range valid {
		if err := ValidateHost(raw); err != nil {
			t.Errorf("ValidateHost(%q) unexpected error: %v", raw, err)
		}
	}
}

func TestConfigValidateEdgeCases(t *testing.T) {
	cases := []struct {
		name string
		cfg  Config
	}{
		{"empty host", Config{Host: "  ", Username: "alice", Password: "pw"}},
		{"invalid host", Config{Host: "ftp://bad", Username: "alice", Password: "pw"}},
		{"empty username", Config{Host: "https://gerrit.example.com", Username: "  ", Password: "pw"}},
		{"empty password", Config{Host: "https://gerrit.example.com", Username: "alice", Password: ""}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assertConfigError(t, tc.cfg.Validate())
		})
	}

	okCfg := Config{Host: "https://gerrit.example.com", Username: "alice", Password: "pw"}
	if err := okCfg.Validate(); err != nil {
		t.Fatalf("valid config returned error: %v", err)
	}
}

func TestReadUTF8BOMAndPermissionsWarning(t *testing.T) {
	home := isolateEnv(t)
	dir := filepath.Join(home, ".ger")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "config.json")
	content := append([]byte("\xef\xbb\xbf"), []byte(`{"host":"https://gerrit.example.com/","username":" alice ","password":"pw"}`)...)
	if err := os.WriteFile(p, content, 0o644); err != nil {
		t.Fatal(err)
	}

	var warn bytes.Buffer
	got, err := Read(&warn)
	if err != nil {
		t.Fatalf("Read failed: %v", err)
	}
	if got.Host != "https://gerrit.example.com" || got.Username != "alice" || got.Password != "pw" {
		t.Errorf("unexpected config: %+v", got)
	}
	if runtime.GOOS != "windows" && !strings.Contains(warn.String(), "chmod 600") {
		t.Errorf("expected chmod 600 warning for 0644 config, got %q", warn.String())
	}

	// Ensure warn == nil works even with 0644 permissions.
	if _, err := Read(nil); err != nil {
		t.Fatalf("Read(nil) failed: %v", err)
	}
}

func TestReadLegacyMigrationErrorsAndReadOnlyWarning(t *testing.T) {
	t.Run("read-only dir warns on migration write failure", func(t *testing.T) {
		if runtime.GOOS == "windows" || os.Geteuid() == 0 {
			t.Skip("POSIX directory permissions required")
		}
		isolateEnv(t)
		dir := t.TempDir()
		t.Setenv("GER_CONFIG_DIR", dir)

		legacy := `{"credentials":{"host":"gerrit.example.com/","username":"bob","password":"pw"},"retriggerComment":"recheck"}`
		p := filepath.Join(dir, "config.json")
		if err := os.WriteFile(p, []byte(legacy), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

		var warn bytes.Buffer
		got, err := Read(&warn)
		if err != nil {
			t.Fatalf("Read legacy in read-only dir failed: %v", err)
		}
		if got.Host != "https://gerrit.example.com" || got.RetriggerComment != "recheck" {
			t.Errorf("unexpected migrated config: %+v", got)
		}
		if !strings.Contains(warn.String(), "Failed to save migrated config") {
			t.Errorf("expected migration write failure warning, got %q", warn.String())
		}
	})

	t.Run("invalid legacy config returns KindConfig", func(t *testing.T) {
		isolateEnv(t)
		dir := t.TempDir()
		t.Setenv("GER_CONFIG_DIR", dir)

		legacy := `{"credentials":{"host":"https://user:secret@gerrit.example.com","username":"bob","password":"pw"}}`
		if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(legacy), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := Read(nil)
		assertConfigError(t, err)
	})
}

func TestReadInvalidAndIncompleteConfigs(t *testing.T) {
	cases := []struct {
		name    string
		content string
	}{
		{"invalid json", `{not valid json`},
		{"missing host", `{"username":"alice","password":"pw"}`},
		{"missing username", `{"host":"https://gerrit.example.com","password":"pw"}`},
		{"missing password", `{"host":"https://gerrit.example.com","username":"alice"}`},
		{"invalid host", `{"host":"ftp://gerrit.example.com","username":"alice","password":"pw"}`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			isolateEnv(t)
			dir := t.TempDir()
			t.Setenv("GER_CONFIG_DIR", dir)
			if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(tc.content), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := Read(nil)
			assertConfigError(t, err)
		})
	}

	t.Run("unreadable config path returns KindConfig", func(t *testing.T) {
		isolateEnv(t)
		dir := t.TempDir()
		t.Setenv("GER_CONFIG_DIR", dir)
		// Create config.json as a directory so os.ReadFile fails with non-ErrNotExist.
		if err := os.Mkdir(filepath.Join(dir, "config.json"), 0o700); err != nil {
			t.Fatal(err)
		}
		_, err := Read(nil)
		assertConfigError(t, err)
	})
}

func TestReadEnvFallbackEdgeCases(t *testing.T) {
	t.Run("retrigger comment from env", func(t *testing.T) {
		isolateEnv(t)
		t.Setenv("GERRIT_HOST", "gerrit.example.com")
		t.Setenv("GERRIT_USERNAME", "envuser")
		t.Setenv("GERRIT_PASSWORD", "envpass")
		t.Setenv("GERRIT_RETRIGGER_COMMENT", "  recheck please  ")

		got, err := Read(nil)
		if err != nil {
			t.Fatalf("Read failed: %v", err)
		}
		if got.RetriggerComment != "recheck please" {
			t.Errorf("RetriggerComment = %q, want %q", got.RetriggerComment, "recheck please")
		}
	})

	t.Run("invalid GERRIT_HOST returns KindConfig", func(t *testing.T) {
		for _, badHost := range []string{"https://", "https://gerrit.example.com?bad=1", "https://gerrit.example.com#frag"} {
			isolateEnv(t)
			t.Setenv("GERRIT_HOST", badHost)
			t.Setenv("GERRIT_USERNAME", "envuser")
			t.Setenv("GERRIT_PASSWORD", "envpass")

			_, err := Read(nil)
			assertConfigError(t, err)
		}
	})

	t.Run("embedded credentials in GERRIT_HOST do not leak password", func(t *testing.T) {
		isolateEnv(t)
		t.Setenv("GERRIT_HOST", "https://alice:my-secret-pass@gerrit.example.com")
		t.Setenv("GERRIT_USERNAME", "envuser")
		t.Setenv("GERRIT_PASSWORD", "envpass")

		_, err := Read(nil)
		assertConfigError(t, err)
		if strings.Contains(err.Error(), "my-secret-pass") {
			t.Fatalf("env validation error leaked password: %s", err.Error())
		}
	})

	t.Run("partial env vars return KindConfig not found", func(t *testing.T) {
		isolateEnv(t)
		t.Setenv("GERRIT_HOST", "https://gerrit.example.com")
		t.Setenv("GERRIT_USERNAME", "envuser")

		_, err := Read(nil)
		assertConfigError(t, err)
	})
}

func TestWriteEdgeCasesAndAtomicPermissions(t *testing.T) {
	t.Run("creates dir 0700 and file 0600 with normalized fields", func(t *testing.T) {
		isolateEnv(t)
		dir := filepath.Join(t.TempDir(), "nested", "ger-cfg")
		t.Setenv("GER_CONFIG_DIR", dir)

		cfg := &Config{
			Host:     "https://gerrit.example.com///",
			Username: "  alice  ",
			Password: "pw",
		}
		if err := Write(cfg); err != nil {
			t.Fatalf("Write failed: %v", err)
		}

		if runtime.GOOS != "windows" {
			dInfo, err := os.Stat(dir)
			if err != nil {
				t.Fatal(err)
			}
			if dInfo.Mode().Perm() != 0o700 {
				t.Errorf("dir perm = %o, want 0700", dInfo.Mode().Perm())
			}
			fInfo, err := os.Stat(filepath.Join(dir, "config.json"))
			if err != nil {
				t.Fatal(err)
			}
			if fInfo.Mode().Perm() != 0o600 {
				t.Errorf("file perm = %o, want 0600", fInfo.Mode().Perm())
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
		if decoded.Host != "https://gerrit.example.com" {
			t.Errorf("saved Host = %q, want trailing slash stripped", decoded.Host)
		}
		if decoded.Username != "alice" {
			t.Errorf("saved Username = %q, want trimmed", decoded.Username)
		}

		// Ensure no leftover temp files remain.
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 1 || entries[0].Name() != "config.json" {
			t.Errorf("expected only config.json in %s, got %d entries", dir, len(entries))
		}
	})

	t.Run("rejects invalid config without creating file", func(t *testing.T) {
		isolateEnv(t)
		dir := filepath.Join(t.TempDir(), "should-not-exist")
		t.Setenv("GER_CONFIG_DIR", dir)

		err := Write(&Config{Host: "ftp://bad", Username: "alice", Password: "pw"})
		assertConfigError(t, err)
		if _, statErr := os.Stat(dir); !errors.Is(statErr, os.ErrNotExist) {
			t.Errorf("expected config dir not to be created on invalid config, statErr=%v", statErr)
		}
	})

	t.Run("mkdir failure returns KindConfig", func(t *testing.T) {
		isolateEnv(t)
		blocker := filepath.Join(t.TempDir(), "file-blocker")
		if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("GER_CONFIG_DIR", filepath.Join(blocker, "sub"))

		err := Write(&Config{Host: "https://gerrit.example.com", Username: "alice", Password: "pw"})
		assertConfigError(t, err)
	})

	t.Run("read-only dir returns KindConfig", func(t *testing.T) {
		if runtime.GOOS == "windows" || os.Geteuid() == 0 {
			t.Skip("POSIX directory permissions required")
		}
		isolateEnv(t)
		dir := t.TempDir()
		if err := os.Chmod(dir, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
		t.Setenv("GER_CONFIG_DIR", dir)

		err := Write(&Config{Host: "https://gerrit.example.com", Username: "alice", Password: "pw"})
		assertConfigError(t, err)
	})
}
