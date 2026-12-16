package config

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMain(m *testing.M) {
	tmp, err := os.MkdirTemp("", "ger-config-test-home-*")
	if err != nil {
		panic(err)
	}
	_ = os.Setenv("HOME", tmp)
	_ = os.Setenv("USERPROFILE", tmp)
	_ = os.Setenv("GER_CONFIG_DIR", filepath.Join(tmp, ".ger"))
	_ = os.Setenv("GER_PROFILE", "")
	code := m.Run()
	_ = os.RemoveAll(tmp)
	os.Exit(code)
}

func isolateEnv(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GER_CONFIG_DIR", "")
	t.Setenv("GER_PROFILE", "")
	t.Setenv("GERRIT_HOST", "")
	t.Setenv("GERRIT_USERNAME", "")
	t.Setenv("GERRIT_PASSWORD", "")
	t.Setenv("GERRIT_RETRIGGER_COMMENT", "")
	return home
}

func TestWriteAndReadFlatConfig(t *testing.T) {
	home := isolateEnv(t)

	cfg := &Config{
		Host:             "https://gerrit.example.com/",
		Username:         "alice",
		Password:         "secret-pass",
		RetriggerComment: "recheck",
	}
	if err := Write(cfg); err != nil {
		t.Fatalf("Write failed: %v", err)
	}

	p := filepath.Join(home, ".ger", "config.json")
	info, err := os.Stat(p)
	if err != nil {
		t.Fatalf("Stat failed: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %o, want 0600", info.Mode().Perm())
	}

	var warn bytes.Buffer
	got, err := Read(&warn)
	if err != nil {
		t.Fatalf("Read failed: %v", err)
	}
	if warn.Len() != 0 {
		t.Errorf("unexpected warning: %s", warn.String())
	}
	if got.Host != "https://gerrit.example.com" {
		t.Errorf("Host = %q, want trailing slash trimmed", got.Host)
	}
	if got.Username != "alice" || got.Password != "secret-pass" || got.RetriggerComment != "recheck" {
		t.Errorf("unexpected config: %+v", got)
	}
	if !strings.HasPrefix(got.AuthHeader(), "Basic ") {
		t.Errorf("AuthHeader = %q, want Basic prefix", got.AuthHeader())
	}
}

func TestLegacyNestedConfigMigration(t *testing.T) {
	home := isolateEnv(t)
	dir := filepath.Join(home, ".ger")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	legacy := `{"credentials":{"host":"https://gerrit.example.com/","username":"bob","password":"pw"}}`
	p := filepath.Join(dir, "config.json")
	if err := os.WriteFile(p, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}

	got, err := Read(nil)
	if err != nil {
		t.Fatalf("Read legacy failed: %v", err)
	}
	if got.Host != "https://gerrit.example.com" || got.Username != "bob" || got.Password != "pw" {
		t.Fatalf("migrated config mismatch: %+v", got)
	}

	// Verify file on disk was rewritten to flat format.
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if _, hasLegacy := m["credentials"]; hasLegacy {
		t.Errorf("expected migrated config to drop legacy credentials key: %s", string(raw))
	}
	if m["username"] != "bob" {
		t.Errorf("expected flat username=bob, got %v", m["username"])
	}
}

func TestEnvVarFallback(t *testing.T) {
	isolateEnv(t)
	t.Setenv("GERRIT_HOST", "gerrit.example.com/")
	t.Setenv("GERRIT_USERNAME", "envuser")
	t.Setenv("GERRIT_PASSWORD", "envpass")

	got, err := Read(nil)
	if err != nil {
		t.Fatalf("Read from env failed: %v", err)
	}
	if got.Host != "https://gerrit.example.com" || got.Username != "envuser" || got.Password != "envpass" {
		t.Fatalf("unexpected env config: %+v", got)
	}
}

func TestValidateHostRejectsCredentialsAndQuery(t *testing.T) {
	cases := []string{
		"ftp://gerrit.example.com",
		"https://user:pass@gerrit.example.com",
		"https://gerrit.example.com?foo=bar",
		"not-a-url",
	}
	for _, raw := range cases {
		if err := ValidateHost(raw); err == nil {
			t.Errorf("ValidateHost(%q) = nil, want error", raw)
		}
	}
	if err := ValidateHost("https://gerrit.example.com:8080/r"); err != nil {
		t.Errorf("ValidateHost valid URL failed: %v", err)
	}
}

func TestReadMissingConfig(t *testing.T) {
	isolateEnv(t)
	if _, err := Read(nil); err == nil {
		t.Fatal("expected error when no config file or env vars exist")
	}
}
