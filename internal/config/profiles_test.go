package config

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aaronshaf/ger/internal/apperr"
)

const multiProfileJSON = `{
  "host": "",
  "username": "",
  "password": "",
  "defaultProfile": "work",
  "profiles": {
    "work": {"host": "https://gerrit.corp.example", "username": "alice", "password": "work-pass", "retriggerComment": "recheck"},
    "oss": {"host": "https://gerrit.oss.example/", "username": "alice-oss", "password": "oss-pass"}
  }
}
`

func isolateProfiles(t *testing.T) string {
	t.Helper()
	home := isolateEnv(t)
	t.Setenv("GER_PROFILE", "")
	return home
}

func configFile(t *testing.T, home string) string {
	t.Helper()
	return filepath.Join(home, ".ger", "config.json")
}

func writeConfigFile(t *testing.T, home, content string) {
	t.Helper()
	dir := filepath.Join(home, ".ger")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configFile(t, home), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func assertKindConfig(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	ae, ok := apperr.As(err)
	if !ok {
		t.Fatalf("error %v is not an apperr.Error", err)
	}
	if ae.Kind != apperr.KindConfig {
		t.Fatalf("Kind = %v, want KindConfig", ae.Kind)
	}
}

func TestValidateProfileName(t *testing.T) {
	valid := []string{"work", "a", "Work.prod_1-2", strings.Repeat("a", 64)}
	for _, name := range valid {
		if err := ValidateProfileName(name); err != nil {
			t.Errorf("ValidateProfileName(%q) = %v, want nil", name, err)
		}
	}

	invalid := []string{"", "   ", " work", "work ", "wo rk", "-work", ".work", "work/x", "wörk", strings.Repeat("a", 65)}
	for _, name := range invalid {
		assertKindConfig(t, ValidateProfileName(name))
	}
}

func TestWriteFlatFormatIsUnchangedWithoutProfiles(t *testing.T) {
	home := isolateProfiles(t)
	if err := Write(&Config{Host: "https://gerrit.example.com", Username: "alice", Password: "pw", RetriggerComment: "recheck", ActiveProfile: "ignored"}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(configFile(t, home))
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n" +
		"  \"host\": \"https://gerrit.example.com\",\n" +
		"  \"username\": \"alice\",\n" +
		"  \"password\": \"pw\",\n" +
		"  \"retriggerComment\": \"recheck\"\n" +
		"}\n"
	if string(data) != want {
		t.Errorf("flat file = %q, want %q", data, want)
	}
}

func TestWritePreservesExistingProfiles(t *testing.T) {
	home := isolateProfiles(t)
	writeConfigFile(t, home, multiProfileJSON)

	if err := Write(&Config{Host: "https://flat.example.com", Username: "bob", Password: "flat-pass"}); err != nil {
		t.Fatal(err)
	}

	summaries, def, err := ListProfiles(nil)
	if err != nil {
		t.Fatal(err)
	}
	if def != "work" || len(summaries) != 2 {
		t.Fatalf("after Write: default = %q, profiles = %d; want work, 2", def, len(summaries))
	}
	got, err := Read(nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Host != "https://gerrit.corp.example" || got.ActiveProfile != "work" {
		t.Errorf("Read() = %+v, want work profile", got)
	}
	flat := readRawFlat(t, home)
	if flat.Host != "https://flat.example.com" || flat.Username != "bob" {
		t.Errorf("top-level fields = %+v, want rewritten flat values", flat)
	}
}

func TestWriteOverwritesUnreadableFile(t *testing.T) {
	home := isolateProfiles(t)
	writeConfigFile(t, home, "{not json")

	if err := Write(&Config{Host: "https://gerrit.example.com", Username: "alice", Password: "pw"}); err != nil {
		t.Fatalf("Write over corrupt file: %v", err)
	}
	got, err := Read(nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Host != "https://gerrit.example.com" {
		t.Errorf("Host = %q", got.Host)
	}
}

func TestWriteMigratesLegacyNestedFile(t *testing.T) {
	home := isolateProfiles(t)
	writeConfigFile(t, home, `{"credentials": {"host": "gerrit.legacy.example", "username": "alice", "password": "pw"}}`)

	if err := Write(&Config{Host: "https://gerrit.new.example", Username: "alice", Password: "pw2"}); err != nil {
		t.Fatal(err)
	}
	summaries, def, err := ListProfiles(nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(summaries) != 0 || def != "" {
		t.Errorf("legacy migration produced profiles %v, default %q", summaries, def)
	}
}

func TestWriteProfileCreatesDefaultFromEmptyFile(t *testing.T) {
	home := isolateProfiles(t)
	err := WriteProfile("work", &Config{Host: "gerrit.corp.example", Username: " alice ", Password: "pw", RetriggerComment: "recheck"}, false)
	if err != nil {
		t.Fatal(err)
	}

	raw := readRawFile(t, home)
	if raw["defaultProfile"] != "work" {
		t.Errorf("defaultProfile = %v, want work", raw["defaultProfile"])
	}
	profiles, ok := raw["profiles"].(map[string]any)
	if !ok {
		t.Fatalf("profiles = %#v", raw["profiles"])
	}
	work, ok := profiles["work"].(map[string]any)
	if !ok {
		t.Fatalf("profiles.work = %#v", profiles["work"])
	}
	if work["host"] != "https://gerrit.corp.example" || work["username"] != "alice" {
		t.Errorf("stored profile = %#v, want normalized host and trimmed username", work)
	}
	if _, present := work["ActiveProfile"]; present {
		t.Error("ActiveProfile was serialized")
	}
}

func TestWriteProfileDefaultRules(t *testing.T) {
	home := isolateProfiles(t)
	cfg := &Config{Host: "https://a.example", Username: "alice", Password: "pw"}
	if err := WriteProfile("alpha", cfg, false); err != nil {
		t.Fatal(err)
	}
	if err := WriteProfile("beta", cfg, false); err != nil {
		t.Fatal(err)
	}
	if _, def, _ := ListProfiles(nil); def != "alpha" {
		t.Errorf("default after second profile = %q, want alpha", def)
	}
	if err := WriteProfile("gamma", cfg, true); err != nil {
		t.Fatal(err)
	}
	if _, def, _ := ListProfiles(nil); def != "gamma" {
		t.Errorf("default after setDefault = %q, want gamma", def)
	}

	writeConfigFile(t, home, `{"host": "https://flat.example", "username": "alice", "password": "pw"}`)
	if err := WriteProfile("beta", cfg, false); err != nil {
		t.Fatal(err)
	}
	if _, def, _ := ListProfiles(nil); def != "" {
		t.Errorf("default with top-level host = %q, want empty", def)
	}
}

func TestWriteProfileErrors(t *testing.T) {
	isolateProfiles(t)
	valid := &Config{Host: "https://a.example", Username: "alice", Password: "pw"}

	assertKindConfig(t, WriteProfile("bad name", valid, false))
	assertKindConfig(t, WriteProfile("work", nil, false))
	assertKindConfig(t, WriteProfile("work", &Config{Host: "https://a.example", Username: "alice"}, false))

	home := t.TempDir()
	t.Setenv("GER_CONFIG_DIR", "")
	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "")
	assertKindConfig(t, WriteProfile("work", valid, false))

	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	writeConfigFile(t, home, "{not json")
	assertKindConfig(t, WriteProfile("work", valid, false))

	writeConfigFile(t, home, "{}")
	restore := stubTempFailure(t)
	defer restore()
	assertKindConfig(t, WriteProfile("work", valid, false))
}

func TestReadWithProfileOption(t *testing.T) {
	home := isolateProfiles(t)
	writeConfigFile(t, home, multiProfileJSON)

	got, err := ReadWithOptions(nil, ReadOptions{Profile: "  oss  "})
	if err != nil {
		t.Fatal(err)
	}
	if got.ActiveProfile != "oss" || got.Host != "https://gerrit.oss.example" || got.Username != "alice-oss" {
		t.Errorf("oss profile = %+v", got)
	}
	if got.RetriggerComment != "" {
		t.Errorf("RetriggerComment = %q, want empty", got.RetriggerComment)
	}
}

func TestReadWithProfileFromEnvAndOptionPrecedence(t *testing.T) {
	home := isolateProfiles(t)
	writeConfigFile(t, home, multiProfileJSON)

	t.Setenv("GER_PROFILE", "oss")
	got, err := ReadWithOptions(nil, ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got.ActiveProfile != "oss" {
		t.Errorf("ActiveProfile from GER_PROFILE = %q, want oss", got.ActiveProfile)
	}

	got, err = ReadWithOptions(nil, ReadOptions{Profile: "work"})
	if err != nil {
		t.Fatal(err)
	}
	if got.ActiveProfile != "work" {
		t.Errorf("ActiveProfile with option = %q, want work", got.ActiveProfile)
	}
}

func TestReadWithMissingProfile(t *testing.T) {
	home := isolateProfiles(t)
	writeConfigFile(t, home, multiProfileJSON)

	_, err := ReadWithOptions(nil, ReadOptions{Profile: "nope"})
	assertKindConfig(t, err)
	if !strings.Contains(err.Error(), `"nope"`) || !strings.Contains(err.Error(), "oss, work") {
		t.Errorf("error = %q, want missing name and sorted available profiles", err.Error())
	}

	writeConfigFile(t, home, `{"host": "https://flat.example", "username": "alice", "password": "pw"}`)
	_, err = ReadWithOptions(nil, ReadOptions{Profile: "nope"})
	assertKindConfig(t, err)
	if !strings.Contains(err.Error(), "no profiles are configured") {
		t.Errorf("error = %q, want none-configured message", err.Error())
	}
}

func TestReadWithoutFileAndProfileIsRejected(t *testing.T) {
	isolateProfiles(t)
	_, err := ReadWithOptions(nil, ReadOptions{Profile: "work"})
	assertKindConfig(t, err)
	if !strings.Contains(err.Error(), `ger setup --profile work`) {
		t.Errorf("error = %q, want setup hint", err.Error())
	}

	t.Setenv("GER_PROFILE", "work")
	_, err = Read(nil)
	assertKindConfig(t, err)
}

func TestReadWithoutFileAndNoProfileUsesEnvironment(t *testing.T) {
	isolateProfiles(t)
	t.Setenv("GERRIT_HOST", "gerrit.env.example")
	t.Setenv("GERRIT_USERNAME", "env-user")
	t.Setenv("GERRIT_PASSWORD", "env-pass")
	got, err := ReadWithOptions(nil, ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got.Host != "https://gerrit.env.example" || got.ActiveProfile != "" {
		t.Errorf("env config = %+v", got)
	}
}

func TestReadWithoutHomeAndEnvironmentFails(t *testing.T) {
	isolateProfiles(t)
	t.Setenv("GER_CONFIG_DIR", "")
	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "")
	_, err := ReadWithOptions(nil, ReadOptions{})
	assertKindConfig(t, err)
}

func TestReadWithInvalidEnvironmentFails(t *testing.T) {
	isolateProfiles(t)
	t.Setenv("GERRIT_HOST", "https://gerrit.example.com?x=1")
	t.Setenv("GERRIT_USERNAME", "env-user")
	t.Setenv("GERRIT_PASSWORD", "env-pass")
	_, err := Read(nil)
	assertKindConfig(t, err)
}

func TestReadWithRemoteHostMatch(t *testing.T) {
	home := isolateProfiles(t)
	writeConfigFile(t, home, `{
  "defaultProfile": "work",
  "profiles": {
    "work": {"host": "https://gerrit.corp.example", "username": "alice", "password": "pw"},
    "oss": {"host": "gerrit.oss.example", "username": "alice-oss", "password": "pw"},
    "alt": {"host": "https://GERRIT.OSS.EXAMPLE:8443", "username": "alt", "password": "pw"},
    "nohost": {"host": "", "username": "x", "password": "pw"},
    "broken": {"host": "https://[::1", "username": "x", "password": "pw"}
  }
}`)

	got, err := ReadWithOptions(nil, ReadOptions{RemoteHosts: []string{"", "  Gerrit.OSS.example  "}})
	if err != nil {
		t.Fatal(err)
	}
	if got.ActiveProfile != "alt" {
		t.Errorf("ActiveProfile = %q, want alt (sorted match on hostname)", got.ActiveProfile)
	}

	got, err = ReadWithOptions(nil, ReadOptions{RemoteHosts: []string{"gerrit.corp.example"}})
	if err != nil {
		t.Fatal(err)
	}
	if got.ActiveProfile != "work" {
		t.Errorf("ActiveProfile = %q, want work", got.ActiveProfile)
	}

	got, err = ReadWithOptions(nil, ReadOptions{RemoteHosts: []string{"unknown.example"}})
	if err != nil {
		t.Fatal(err)
	}
	if got.ActiveProfile != "work" {
		t.Errorf("no match: ActiveProfile = %q, want default work", got.ActiveProfile)
	}
}

func TestReadWithRemoteHostMatchPicksFirstSortedProfile(t *testing.T) {
	home := isolateProfiles(t)
	writeConfigFile(t, home, `{
  "profiles": {
    "zeta": {"host": "https://gerrit.shared.example", "username": "z", "password": "pw"},
    "alpha": {"host": "https://gerrit.shared.example", "username": "a", "password": "pw"}
  }
}`)
	got, err := ReadWithOptions(nil, ReadOptions{RemoteHosts: []string{"gerrit.shared.example"}})
	if err != nil {
		t.Fatal(err)
	}
	if got.ActiveProfile != "alpha" {
		t.Errorf("ActiveProfile = %q, want alpha", got.ActiveProfile)
	}
}

func TestReadWithRemoteMatchInvalidProfileReturnsError(t *testing.T) {
	home := isolateProfiles(t)
	writeConfigFile(t, home, `{
  "profiles": {
    "work": {"host": "https://gerrit.corp.example", "username": "", "password": "pw"}
  }
}`)
	_, err := ReadWithOptions(nil, ReadOptions{RemoteHosts: []string{"gerrit.corp.example"}})
	assertKindConfig(t, err)
	if !strings.Contains(err.Error(), `Invalid profile "work"`) {
		t.Errorf("error = %q, want invalid profile message", err.Error())
	}
}

func TestReadWithDefaultProfileFallbacks(t *testing.T) {
	home := isolateProfiles(t)

	writeConfigFile(t, home, `{
  "host": "https://flat.example",
  "username": "flat",
  "password": "pw",
  "profiles": {"work": {"host": "https://gerrit.corp.example", "username": "alice", "password": "pw"}}
}`)
	got, err := Read(nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Host != "https://flat.example" || got.ActiveProfile != "" {
		t.Errorf("top-level host should win over unset default: %+v", got)
	}

	writeConfigFile(t, home, `{
  "defaultProfile": "missing",
  "profiles": {"work": {"host": "https://gerrit.corp.example", "username": "alice", "password": "pw"}}
}`)
	_, err = Read(nil)
	assertKindConfig(t, err)

	writeConfigFile(t, home, `{
  "defaultProfile": "work",
  "profiles": {"work": {"host": "https://gerrit.corp.example", "username": "", "password": "pw"}}
}`)
	_, err = Read(nil)
	assertKindConfig(t, err)
}

func TestReadWithSingleProfileAndMultipleProfilesWithoutDefault(t *testing.T) {
	home := isolateProfiles(t)

	writeConfigFile(t, home, `{
  "profiles": {"only": {"host": "https://gerrit.only.example", "username": "alice", "password": "pw"}}
}`)
	got, err := Read(nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.ActiveProfile != "only" {
		t.Errorf("ActiveProfile = %q, want only", got.ActiveProfile)
	}

	writeConfigFile(t, home, `{
  "profiles": {
    "work": {"host": "https://gerrit.corp.example", "username": "alice", "password": "pw"},
    "oss": {"host": "https://gerrit.oss.example", "username": "alice", "password": "pw"}
  }
}`)
	_, err = Read(nil)
	assertKindConfig(t, err)
	if !strings.Contains(err.Error(), "Multiple profiles configured (oss, work)") {
		t.Errorf("error = %q, want sorted profile names", err.Error())
	}
}

func TestReadLegacyMigrationWithProfileOptionFails(t *testing.T) {
	home := isolateProfiles(t)
	writeConfigFile(t, home, `{"credentials": {"host": "https://gerrit.legacy.example", "username": "alice", "password": "pw"}}`)

	got, err := ReadWithOptions(nil, ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got.Host != "https://gerrit.legacy.example" {
		t.Errorf("Host = %q", got.Host)
	}

	writeConfigFile(t, home, `{"credentials": {"host": "https://gerrit.legacy.example", "username": "alice", "password": "pw"}}`)
	_, err = ReadWithOptions(nil, ReadOptions{Profile: "work"})
	assertKindConfig(t, err)
}

func TestReadLegacyMigrationRejectsInvalidHost(t *testing.T) {
	home := isolateProfiles(t)
	writeConfigFile(t, home, `{"credentials": {"host": "https://gerrit.example.com?x=1", "username": "alice", "password": "pw"}}`)
	_, err := Read(nil)
	assertKindConfig(t, err)
}

func TestReadCorruptFileReturnsParseError(t *testing.T) {
	home := isolateProfiles(t)
	writeConfigFile(t, home, "{not json")
	_, err := ReadWithOptions(nil, ReadOptions{Profile: "work"})
	assertKindConfig(t, err)
	if !strings.Contains(err.Error(), "Failed to parse config file") {
		t.Errorf("error = %q, want parse error", err.Error())
	}
}

func TestReadWarnsOnWorldReadableProfilesFile(t *testing.T) {
	home := isolateProfiles(t)
	writeConfigFile(t, home, multiProfileJSON)
	if err := os.Chmod(configFile(t, home), 0o644); err != nil {
		t.Fatal(err)
	}
	var warn bytes.Buffer
	if _, err := ReadWithOptions(&warn, ReadOptions{Profile: "work"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(warn.String(), "readable by other users") {
		t.Errorf("warning = %q", warn.String())
	}
}

func TestReadWithPathFailureFallsBackToEnvironment(t *testing.T) {
	isolateProfiles(t)
	t.Setenv("GER_CONFIG_DIR", "")
	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "")
	t.Setenv("GERRIT_HOST", "gerrit.env.example")
	t.Setenv("GERRIT_USERNAME", "env-user")
	t.Setenv("GERRIT_PASSWORD", "env-pass")
	got, err := ReadWithOptions(nil, ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got.Host != "https://gerrit.env.example" {
		t.Errorf("Host = %q", got.Host)
	}
}

func TestSetDefaultProfile(t *testing.T) {
	home := isolateProfiles(t)
	writeConfigFile(t, home, multiProfileJSON)

	if err := SetDefaultProfile("oss"); err != nil {
		t.Fatal(err)
	}
	if _, def, _ := ListProfiles(nil); def != "oss" {
		t.Errorf("default = %q, want oss", def)
	}

	assertKindConfig(t, SetDefaultProfile("missing"))
}

func TestSetDefaultProfileErrors(t *testing.T) {
	home := isolateProfiles(t)
	assertKindConfig(t, SetDefaultProfile("work"))

	writeConfigFile(t, home, "{not json")
	assertKindConfig(t, SetDefaultProfile("work"))

	writeConfigFile(t, home, multiProfileJSON)
	restore := stubTempFailure(t)
	defer restore()
	assertKindConfig(t, SetDefaultProfile("oss"))
}

func TestDeleteProfile(t *testing.T) {
	home := isolateProfiles(t)
	writeConfigFile(t, home, multiProfileJSON)

	if err := DeleteProfile("oss"); err != nil {
		t.Fatal(err)
	}
	summaries, def, err := ListProfiles(nil)
	if err != nil {
		t.Fatal(err)
	}
	if def != "work" || len(summaries) != 1 || summaries[0].Name != "work" {
		t.Errorf("after deleting oss: default %q, summaries %+v", def, summaries)
	}

	if err := DeleteProfile("work"); err != nil {
		t.Fatal(err)
	}
	summaries, def, err = ListProfiles(nil)
	if err != nil {
		t.Fatal(err)
	}
	if def != "" || len(summaries) != 0 {
		t.Errorf("after deleting default: default %q, summaries %+v; want cleared", def, summaries)
	}

	assertKindConfig(t, DeleteProfile("work"))
}

func TestDeleteProfileErrors(t *testing.T) {
	home := isolateProfiles(t)
	assertKindConfig(t, DeleteProfile("work"))

	writeConfigFile(t, home, "{not json")
	assertKindConfig(t, DeleteProfile("work"))

	writeConfigFile(t, home, multiProfileJSON)
	restore := stubTempFailure(t)
	defer restore()
	assertKindConfig(t, DeleteProfile("oss"))
}

func TestListProfilesSortsAndHidesPasswords(t *testing.T) {
	home := isolateProfiles(t)
	writeConfigFile(t, home, multiProfileJSON)

	summaries, def, err := ListProfiles(nil)
	if err != nil {
		t.Fatal(err)
	}
	if def != "work" {
		t.Errorf("default = %q, want work", def)
	}
	want := []ProfileSummary{
		{Name: "oss", Host: "https://gerrit.oss.example/", Username: "alice-oss", Default: false},
		{Name: "work", Host: "https://gerrit.corp.example", Username: "alice", RetriggerComment: "recheck", Default: true},
	}
	if len(summaries) != len(want) {
		t.Fatalf("summaries = %+v, want %+v", summaries, want)
	}
	for i := range want {
		if summaries[i] != want[i] {
			t.Errorf("summaries[%d] = %+v, want %+v", i, summaries[i], want[i])
		}
	}

	data, err := json.Marshal(summaries)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"work-pass", "oss-pass", "password"} {
		if strings.Contains(string(data), secret) {
			t.Errorf("ListProfiles JSON leaks %q: %s", secret, data)
		}
	}
	if !strings.Contains(string(data), `"retrigger_comment":"recheck"`) {
		t.Errorf("JSON = %s, want retrigger_comment key", data)
	}
}

func TestListProfilesEmptyCases(t *testing.T) {
	home := isolateProfiles(t)

	summaries, def, err := ListProfiles(nil)
	if err != nil {
		t.Fatal(err)
	}
	if summaries == nil || len(summaries) != 0 || def != "" {
		t.Errorf("no file: summaries = %#v, default %q; want empty non-nil, \"\"", summaries, def)
	}

	writeConfigFile(t, home, `{"host": "https://flat.example", "username": "alice", "password": "pw"}`)
	summaries, def, err = ListProfiles(nil)
	if err != nil {
		t.Fatal(err)
	}
	if summaries == nil || len(summaries) != 0 || def != "" {
		t.Errorf("flat file: summaries = %#v, default %q", summaries, def)
	}
}

func TestListProfilesErrors(t *testing.T) {
	home := isolateProfiles(t)
	writeConfigFile(t, home, "{not json")
	_, _, err := ListProfiles(nil)
	assertKindConfig(t, err)

	t.Setenv("GER_CONFIG_DIR", "")
	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "")
	_, _, err = ListProfiles(nil)
	assertKindConfig(t, err)
}

func readRawFile(t *testing.T, home string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(configFile(t, home))
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	return raw
}

func readRawFlat(t *testing.T, home string) Config {
	t.Helper()
	data, err := os.ReadFile(configFile(t, home))
	if err != nil {
		t.Fatal(err)
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	return cfg
}

func stubTempFailure(t *testing.T) func() {
	t.Helper()
	orig := createTempConfig
	createTempConfig = func(string, string) (tempConfigFile, error) {
		return nil, os.ErrPermission
	}
	return func() { createTempConfig = orig }
}
