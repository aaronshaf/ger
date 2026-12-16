// Package config reads, validates, migrates, and writes ger's configuration file
// (~/.ger/config.json) with environment-variable fallback.
package config

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"

	"github.com/aaronshaf/ger/internal/apperr"
)

// Config is the flat on-disk configuration stored at ~/.ger/config.json.
type Config struct {
	Host             string `json:"host"`
	Username         string `json:"username"`
	Password         string `json:"password"`
	RetriggerComment string `json:"retriggerComment,omitempty"`
	ActiveProfile    string `json:"-"`
}

// fileConfig is the full on-disk shape: flat top-level fields plus optional named profiles.
type fileConfig struct {
	Config
	DefaultProfile string            `json:"defaultProfile,omitempty"`
	Profiles       map[string]Config `json:"profiles,omitempty"`
	migrated       bool
}

type legacyNestedConfig struct {
	Credentials *struct {
		Host     string `json:"host"`
		Username string `json:"username"`
		Password string `json:"password"`
	} `json:"credentials"`
	RetriggerComment string `json:"retriggerComment,omitempty"`
}

// NormalizeHost ensures host has an http(s) scheme and no trailing slash.
func NormalizeHost(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if !strings.HasPrefix(s, "http://") && !strings.HasPrefix(s, "https://") {
		s = "https://" + s
	}
	for {
		next := strings.TrimRight(strings.TrimSpace(s), "/")
		if next == s {
			return s
		}
		s = next
	}
}

// ValidateHost verifies that raw is a valid http(s) URL with a host and no
// embedded credentials, whitespace, query, or fragment.
func ValidateHost(raw string) error {
	if strings.IndexFunc(raw, unicode.IsSpace) >= 0 {
		return apperr.New(apperr.KindConfig, "Invalid Gerrit host URL %q: whitespace is not allowed", redactURL(raw))
	}
	u, err := url.Parse(raw)
	switch {
	case err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "":
		return apperr.New(apperr.KindConfig, "Invalid Gerrit host URL %q: must start with http:// or https:// and include a host", redactURL(raw))
	case u.User != nil:
		return apperr.New(apperr.KindConfig, "Invalid Gerrit host URL: remove credentials from the URL; use username and password settings")
	case u.RawQuery != "" || u.Fragment != "":
		return apperr.New(apperr.KindConfig, "Invalid Gerrit host URL %q: query strings and fragments are not allowed", raw)
	}
	return nil
}

func redactURL(raw string) string {
	if u, err := url.Parse(raw); err == nil && u.User != nil {
		return "(url with credentials)"
	}
	return raw
}

// Validate checks that required fields are present and valid.
func (c *Config) Validate() error {
	if strings.TrimSpace(c.Host) == "" {
		return apperr.New(apperr.KindConfig, "Invalid configuration: host is required")
	}
	if err := ValidateHost(c.Host); err != nil {
		return err
	}
	if strings.TrimSpace(c.Username) == "" {
		return apperr.New(apperr.KindConfig, "Invalid configuration: username is required")
	}
	if c.Password == "" {
		return apperr.New(apperr.KindConfig, "Invalid configuration: password is required")
	}
	return nil
}

// NormalizedHost returns Host without any trailing slash.
func (c *Config) NormalizedHost() string {
	return strings.TrimRight(c.Host, "/")
}

// AuthHeader returns the HTTP Basic Authorization header value.
func (c *Config) AuthHeader() string {
	token := base64.StdEncoding.EncodeToString([]byte(c.Username + ":" + c.Password))
	return "Basic " + token
}

// Dir returns the ger configuration directory (~/.ger).
func Dir() (string, error) {
	if override := os.Getenv("GER_CONFIG_DIR"); override != "" {
		return filepath.Clean(override), nil
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", apperr.Wrap(apperr.KindConfig, err, "Failed to determine home directory")
	}
	return filepath.Join(home, ".ger"), nil
}

// Path returns the configuration file path (~/.ger/config.json).
func Path() (string, error) {
	dir, err := Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "config.json"), nil
}

// Read loads the configuration from ~/.ger/config.json, automatically migrating
// legacy nested config if encountered, or falls back to GERRIT_HOST,
// GERRIT_USERNAME, and GERRIT_PASSWORD environment variables.
func Read(warn io.Writer) (*Config, error) {
	return ReadWithOptions(warn, ReadOptions{})
}

// readFileConfig returns nil, nil when missing; it neither validates nor rewrites.
func readFileConfig(p string, warn io.Writer) (*fileConfig, error) {
	data, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, apperr.Wrap(apperr.KindConfig, err, "Failed to read config file %s: %v", p, err)
	}
	if info, err := os.Stat(p); err == nil && runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		if warn != nil {
			fmt.Fprintf(warn, "Warning: %s is readable by other users; run: chmod 600 %s\n", p, p)
		}
	}

	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))

	var legacy legacyNestedConfig
	if err := json.Unmarshal(data, &legacy); err == nil && legacy.Credentials != nil {
		return &fileConfig{
			Config: Config{
				Host:             NormalizeHost(legacy.Credentials.Host),
				Username:         strings.TrimSpace(legacy.Credentials.Username),
				Password:         legacy.Credentials.Password,
				RetriggerComment: legacy.RetriggerComment,
			},
			migrated: true,
		}, nil
	}

	var fc fileConfig
	if err := json.Unmarshal(data, &fc); err != nil {
		return nil, apperr.Wrap(apperr.KindConfig, err, "Failed to parse config file %s: %v", p, err)
	}
	fc.Host = strings.TrimRight(strings.TrimSpace(fc.Host), "/")
	fc.Username = strings.TrimSpace(fc.Username)
	return &fc, nil
}

func readEnv() *Config {
	host := strings.TrimSpace(os.Getenv("GERRIT_HOST"))
	user := strings.TrimSpace(os.Getenv("GERRIT_USERNAME"))
	pass := os.Getenv("GERRIT_PASSWORD")
	if host == "" || user == "" || pass == "" {
		return nil
	}
	return &Config{
		Host:             NormalizeHost(host),
		Username:         user,
		Password:         pass,
		RetriggerComment: strings.TrimSpace(os.Getenv("GERRIT_RETRIGGER_COMMENT")),
	}
}

type tempConfigFile interface {
	Name() string
	Write([]byte) (int, error)
	Chmod(os.FileMode) error
	Close() error
}

var (
	marshalConfig    = json.MarshalIndent
	createTempConfig = func(dir, pattern string) (tempConfigFile, error) {
		return os.CreateTemp(dir, pattern)
	}
)

// Write validates and atomically writes cfg to ~/.ger/config.json with mode 0600.
// Named profiles and the default profile already on disk are kept.
func Write(cfg *Config) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	fc := &fileConfig{Config: *cfg}
	if existing := loadExisting(); existing != nil {
		fc.DefaultProfile = existing.DefaultProfile
		fc.Profiles = existing.Profiles
	}
	return writeFileConfig(fc)
}

// loadExisting returns the readable config file, or nil when it is missing or unreadable.
func loadExisting() *fileConfig {
	p, err := Path()
	if err != nil {
		return nil
	}
	fc, err := readFileConfig(p, nil)
	if err != nil {
		return nil
	}
	return fc
}

func writeFileConfig(fc *fileConfig) error {
	dir, err := Dir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return apperr.Wrap(apperr.KindConfig, err, "Failed to create config directory %s: %v", dir, err)
	}
	fc.Host = strings.TrimRight(strings.TrimSpace(fc.Host), "/")
	fc.Username = strings.TrimSpace(fc.Username)

	data, err := marshalConfig(fc, "", "  ")
	if err != nil {
		return apperr.Wrap(apperr.KindConfig, err, "Failed to encode config: %v", err)
	}
	data = append(data, '\n')

	p := filepath.Join(dir, "config.json")
	tmp, err := createTempConfig(dir, ".config-*.json")
	if err != nil {
		return apperr.Wrap(apperr.KindConfig, err, "Failed to write config file: %v", err)
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return apperr.Wrap(apperr.KindConfig, err, "Failed to write config file: %v", err)
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return apperr.Wrap(apperr.KindConfig, err, "Failed to set config file permissions: %v", err)
	}
	if err := tmp.Close(); err != nil {
		return apperr.Wrap(apperr.KindConfig, err, "Failed to close config file: %v", err)
	}
	if err := os.Rename(tmpName, p); err != nil {
		return apperr.Wrap(apperr.KindConfig, err, "Failed to save config file: %v", err)
	}
	return nil
}
