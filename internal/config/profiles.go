package config

import (
	"fmt"
	"io"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"

	"github.com/aaronshaf/ger/internal/apperr"
)

const maxProfileNameLength = 64

var profileNamePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]*$`)

// ReadOptions selects a profile for ReadWithOptions.
type ReadOptions struct {
	Profile     string
	RemoteHosts []string
}

// ProfileSummary describes one named profile. It never includes the password.
type ProfileSummary struct {
	Name             string `json:"name"`
	Host             string `json:"host"`
	Username         string `json:"username"`
	RetriggerComment string `json:"retrigger_comment,omitempty"`
	Default          bool   `json:"default"`
}

// ValidateProfileName reports whether name can be used as a profile name.
func ValidateProfileName(name string) error {
	if strings.TrimSpace(name) == "" {
		return apperr.New(apperr.KindConfig, "Profile name is required")
	}
	if len(name) > maxProfileNameLength || !profileNamePattern.MatchString(name) {
		return apperr.New(apperr.KindConfig, "Invalid profile name %q: use up to %d letters, digits, '.', '_', or '-', starting with a letter or digit", name, maxProfileNameLength)
	}
	return nil
}

// ReadWithOptions loads the active configuration. A named profile comes from
// opts.Profile, then GER_PROFILE. Without a name, it matches opts.RemoteHosts,
// then defaultProfile, then the flat top-level fields, then a single profile.
func ReadWithOptions(warn io.Writer, opts ReadOptions) (*Config, error) {
	profile := strings.TrimSpace(opts.Profile)
	if profile == "" {
		profile = strings.TrimSpace(os.Getenv("GER_PROFILE"))
	}

	if p, err := Path(); err == nil {
		fc, readErr := readFileConfig(p, warn)
		if readErr != nil {
			return nil, readErr
		}
		if fc != nil {
			if fc.migrated {
				if err := fc.Config.Validate(); err != nil {
					return nil, err
				}
				if writeErr := Write(&fc.Config); writeErr != nil && warn != nil {
					fmt.Fprintf(warn, "Warning: Failed to save migrated config to disk: %v\n", writeErr)
				}
			}
			return fc.resolve(profile, opts.RemoteHosts)
		}
	}

	if profile != "" {
		return nil, apperr.New(apperr.KindConfig, "Profile %q not found: no configuration file exists. Run \"ger setup --profile %s\".", profile, profile)
	}

	if envCfg := readEnv(); envCfg != nil {
		if err := envCfg.Validate(); err != nil {
			return nil, apperr.Wrap(apperr.KindConfig, err, "Invalid environment configuration: %v", err)
		}
		return envCfg, nil
	}

	return nil, apperr.New(
		apperr.KindConfig,
		`Configuration not found. Run "ger setup" to set up your credentials or set GERRIT_HOST, GERRIT_USERNAME, and GERRIT_PASSWORD environment variables.`,
	)
}

// WriteProfile stores cfg as the named profile. It becomes the default when
// setDefault is true or when no default and no top-level host exist.
func WriteProfile(name string, cfg *Config, setDefault bool) error {
	if err := ValidateProfileName(name); err != nil {
		return err
	}
	if cfg == nil {
		return apperr.New(apperr.KindConfig, "Profile configuration is required")
	}
	profile := normalizeProfile(*cfg)
	if err := profile.Validate(); err != nil {
		return err
	}
	fc, err := loadForUpdate()
	if err != nil {
		return err
	}
	if fc.Profiles == nil {
		fc.Profiles = map[string]Config{}
	}
	fc.Profiles[name] = profile
	if setDefault || (fc.DefaultProfile == "" && strings.TrimSpace(fc.Host) == "") {
		fc.DefaultProfile = name
	}
	return writeFileConfig(fc)
}

// SetDefaultProfile makes name the defaultProfile. The profile must exist.
func SetDefaultProfile(name string) error {
	fc, err := loadForUpdate()
	if err != nil {
		return err
	}
	if _, ok := fc.Profiles[name]; !ok {
		return missingProfileError(name, fc.Profiles)
	}
	fc.DefaultProfile = name
	return writeFileConfig(fc)
}

// DeleteProfile removes name. It clears defaultProfile when that pointed to name.
func DeleteProfile(name string) error {
	fc, err := loadForUpdate()
	if err != nil {
		return err
	}
	if _, ok := fc.Profiles[name]; !ok {
		return missingProfileError(name, fc.Profiles)
	}
	delete(fc.Profiles, name)
	if fc.DefaultProfile == name {
		fc.DefaultProfile = ""
	}
	return writeFileConfig(fc)
}

// ListProfiles returns the profiles sorted by name and the defaultProfile name.
// The result is never nil and never includes passwords.
func ListProfiles(warn io.Writer) ([]ProfileSummary, string, error) {
	p, err := Path()
	if err != nil {
		return nil, "", err
	}
	fc, err := readFileConfig(p, warn)
	if err != nil {
		return nil, "", err
	}
	if fc == nil {
		return []ProfileSummary{}, "", nil
	}
	names := profileNames(fc.Profiles)
	summaries := make([]ProfileSummary, 0, len(names))
	for _, name := range names {
		profile := fc.Profiles[name]
		summaries = append(summaries, ProfileSummary{
			Name:             name,
			Host:             profile.Host,
			Username:         profile.Username,
			RetriggerComment: profile.RetriggerComment,
			Default:          name == fc.DefaultProfile,
		})
	}
	return summaries, fc.DefaultProfile, nil
}

// loadForUpdate returns the file config, or an empty one when no file exists.
func loadForUpdate() (*fileConfig, error) {
	p, err := Path()
	if err != nil {
		return nil, err
	}
	fc, err := readFileConfig(p, nil)
	if err != nil {
		return nil, err
	}
	if fc == nil {
		return &fileConfig{}, nil
	}
	return fc, nil
}

func (fc *fileConfig) resolve(profile string, remoteHosts []string) (*Config, error) {
	if profile != "" {
		return fc.profile(profile)
	}
	if len(fc.Profiles) == 0 {
		return fc.flat()
	}
	if name, ok := fc.matchRemote(remoteHosts); ok {
		return fc.profile(name)
	}
	if fc.DefaultProfile != "" {
		return fc.profile(fc.DefaultProfile)
	}
	if strings.TrimSpace(fc.Host) != "" {
		return fc.flat()
	}
	names := profileNames(fc.Profiles)
	if len(names) == 1 {
		return fc.profile(names[0])
	}
	return nil, apperr.New(apperr.KindConfig, "Multiple profiles configured (%s) and no defaultProfile set; pass --profile or run `ger profiles use <name>`", strings.Join(names, ", "))
}

func (fc *fileConfig) flat() (*Config, error) {
	cfg := fc.Config
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

func (fc *fileConfig) profile(name string) (*Config, error) {
	stored, ok := fc.Profiles[name]
	if !ok {
		return nil, missingProfileError(name, fc.Profiles)
	}
	cfg := normalizeProfile(stored)
	if err := cfg.Validate(); err != nil {
		return nil, apperr.Wrap(apperr.KindConfig, err, "Invalid profile %q: %v", name, err)
	}
	cfg.ActiveProfile = name
	return &cfg, nil
}

// matchRemote returns the first profile, in name order, whose host matches a remote hostname.
func (fc *fileConfig) matchRemote(remoteHosts []string) (string, bool) {
	for _, name := range profileNames(fc.Profiles) {
		host := hostnameOf(fc.Profiles[name].Host)
		if host == "" {
			continue
		}
		for _, remote := range remoteHosts {
			if strings.EqualFold(strings.TrimSpace(remote), host) {
				return name, true
			}
		}
	}
	return "", false
}

func normalizeProfile(c Config) Config {
	c.Host = NormalizeHost(c.Host)
	c.Username = strings.TrimSpace(c.Username)
	return c
}

func hostnameOf(raw string) string {
	u, err := url.Parse(NormalizeHost(raw))
	if err != nil {
		return ""
	}
	return u.Hostname()
}

func profileNames(profiles map[string]Config) []string {
	names := make([]string, 0, len(profiles))
	for name := range profiles {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func missingProfileError(name string, profiles map[string]Config) error {
	names := profileNames(profiles)
	if len(names) == 0 {
		return apperr.New(apperr.KindConfig, "Profile %q not found: no profiles are configured", name)
	}
	return apperr.New(apperr.KindConfig, "Profile %q not found. Available profiles: %s", name, strings.Join(names, ", "))
}
