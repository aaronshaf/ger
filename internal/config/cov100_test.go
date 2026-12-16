package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aaronshaf/ger/internal/apperr"
)

type cov100TempFile struct {
	*os.File
	chmodErr error
	closeErr error
	closed   bool
}

func (f *cov100TempFile) Chmod(mode os.FileMode) error {
	if f.chmodErr != nil {
		return f.chmodErr
	}
	return f.File.Chmod(mode)
}

func (f *cov100TempFile) Close() error {
	f.closed = true
	err := f.File.Close()
	if f.closeErr != nil {
		return f.closeErr
	}
	return err
}

func setupCov100Config(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GER_CONFIG_DIR", dir)
	return dir
}

func cov100ValidConfig() *Config {
	return &Config{
		Host:     "https://gerrit.example.com",
		Username: "tester",
		Password: "synthetic-password",
	}
}

func cov100ConfigDirEntries(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestWriteCov100MarshalErrorReturnsConfigError(t *testing.T) {
	dir := setupCov100Config(t)
	orig := marshalConfig
	t.Cleanup(func() { marshalConfig = orig })
	marshalConfig = func(any, string, string) ([]byte, error) {
		return nil, errors.New("synthetic marshal failure")
	}

	err := Write(cov100ValidConfig())

	ae, ok := apperr.As(err)
	if !ok || ae.Kind != apperr.KindConfig {
		t.Fatalf("Write() error = %v, want KindConfig apperr", err)
	}
	if !strings.Contains(err.Error(), "Failed to encode config") {
		t.Fatalf("Write() error = %q, want it to mention encoding", err.Error())
	}
	if _, statErr := os.Stat(filepath.Join(dir, "config.json")); !os.IsNotExist(statErr) {
		t.Fatalf("config.json exists after encode failure: %v", statErr)
	}
}

func TestWriteCov100ChmodErrorClosesAndCleansTemp(t *testing.T) {
	dir := setupCov100Config(t)
	orig := createTempConfig
	t.Cleanup(func() { createTempConfig = orig })

	var fake *cov100TempFile
	createTempConfig = func(d, pattern string) (tempConfigFile, error) {
		f, err := os.CreateTemp(d, pattern)
		if err != nil {
			return nil, err
		}
		fake = &cov100TempFile{File: f, chmodErr: errors.New("synthetic chmod failure")}
		return fake, nil
	}

	err := Write(cov100ValidConfig())

	ae, ok := apperr.As(err)
	if !ok || ae.Kind != apperr.KindConfig {
		t.Fatalf("Write() error = %v, want KindConfig apperr", err)
	}
	if !strings.Contains(err.Error(), "Failed to set config file permissions") {
		t.Fatalf("Write() error = %q, want permissions message", err.Error())
	}
	if fake == nil || !fake.closed {
		t.Fatal("Write() did not close the temp file after chmod failure")
	}
	if names := cov100ConfigDirEntries(t, dir); len(names) != 0 {
		t.Fatalf("config dir not empty after failed write: %v", names)
	}
}

func TestWriteCov100CloseErrorReturnsCloseMessage(t *testing.T) {
	dir := setupCov100Config(t)
	orig := createTempConfig
	t.Cleanup(func() { createTempConfig = orig })

	createTempConfig = func(d, pattern string) (tempConfigFile, error) {
		f, err := os.CreateTemp(d, pattern)
		if err != nil {
			return nil, err
		}
		return &cov100TempFile{File: f, closeErr: errors.New("synthetic close failure")}, nil
	}

	err := Write(cov100ValidConfig())

	ae, ok := apperr.As(err)
	if !ok || ae.Kind != apperr.KindConfig {
		t.Fatalf("Write() error = %v, want KindConfig apperr", err)
	}
	if !strings.Contains(err.Error(), "Failed to close config file") {
		t.Fatalf("Write() error = %q, want close message", err.Error())
	}
	if _, statErr := os.Stat(filepath.Join(dir, "config.json")); !os.IsNotExist(statErr) {
		t.Fatalf("config.json exists after close failure: %v", statErr)
	}
	if names := cov100ConfigDirEntries(t, dir); len(names) != 0 {
		t.Fatalf("config dir not empty after failed write: %v", names)
	}
}

func TestWriteCov100SuccessWritesJSONWithoutSeams(t *testing.T) {
	dir := setupCov100Config(t)

	if err := Write(cov100ValidConfig()); err != nil {
		t.Fatalf("Write() error = %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	var got Config
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("written config is not valid JSON: %v", err)
	}
	if got.Host != "https://gerrit.example.com" || got.Username != "tester" {
		t.Fatalf("written config = %+v", got)
	}
}
