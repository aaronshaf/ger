package cli

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/spf13/cobra"
)

const acctNullOK = ")]}'\nnull"

type acctHit struct {
	method, uri, ctype, body string
}

type acctFake struct {
	mu   sync.Mutex
	hits []acctHit
}

// startAcctFake serves Gerrit responses chosen by respond and points the config at the server.
func startAcctFake(t *testing.T, respond func(method, path string) (int, string)) *acctFake {
	t.Helper()
	f := &acctFake{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.hits = append(f.hits, acctHit{r.Method, r.URL.RequestURI(), r.Header.Get("Content-Type"), string(b)})
		f.mu.Unlock()
		status, body := respond(r.Method, r.URL.Path)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	acctWriteConfig(t, srv.URL)
	return f
}

func (f *acctFake) last(t *testing.T) acctHit {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.hits) == 0 {
		t.Fatal("no request reached the fake server")
	}
	return f.hits[len(f.hits)-1]
}

func acctOK(string, string) (int, string)   { return http.StatusOK, acctNullOK }
func acctFail(string, string) (int, string) { return http.StatusNotFound, "missing" }

func acctWriteConfig(t *testing.T, host string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GER_CONFIG_DIR", "")
	t.Setenv("NO_COLOR", "1")
	t.Setenv("GERRIT_HOST", "")
	t.Setenv("GERRIT_USERNAME", "")
	t.Setenv("GERRIT_PASSWORD", "")
	gerDir := filepath.Join(home, ".ger")
	if err := os.MkdirAll(gerDir, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := `{"host": "` + host + `", "username": "tester", "password": "secret"}`
	if err := os.WriteFile(filepath.Join(gerDir, "config.json"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
}

// acctRun executes argv against the accounts and groups admin commands and returns stdout.
func acctRun(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out, errb bytes.Buffer
	env := &Env{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errb, WorkDir: t.TempDir(), Version: "test"}
	root := &cobra.Command{Use: "ger", SilenceUsage: true, SilenceErrors: true}
	root.AddCommand(newAccountsCmd(env))
	groups := &cobra.Command{Use: "groups"}
	attachGroupsAdminCmds(groups, env)
	root.AddCommand(groups)
	root.SetArgs(args)
	root.SetOut(&out)
	root.SetErr(&errb)
	err := root.ExecuteContext(context.Background())
	return out.String(), err
}

func TestAccountsGroupsCommandRequests(t *testing.T) {
	rows := []struct {
		args              []string
		method, uri, body string
	}{
		{[]string{"accounts", "search", "ada"}, "GET", "/a/accounts/?n=25&q=ada", ""},
		{[]string{"accounts", "search", "ada", "--limit", "5", "--start", "2", "--details"}, "GET", "/a/accounts/?S=2&n=5&o=DETAILS&q=ada", ""},
		{[]string{"accounts", "get"}, "GET", "/a/accounts/self", ""},
		{[]string{"accounts", "get", "bot", "--detail"}, "GET", "/a/accounts/bot/detail", ""},
		{[]string{"accounts", "create", "bot", "--name", "Bot", "--email", "b@example.com", "--http-password", "pw"}, "PUT", "/a/accounts/bot", `{"name":"Bot","email":"b@example.com","http_password":"pw"}`},
		{[]string{"accounts", "name"}, "GET", "/a/accounts/self/name", ""},
		{[]string{"accounts", "name", "bot", "--set", "Ada"}, "PUT", "/a/accounts/bot/name", `{"name":"Ada"}`},
		{[]string{"accounts", "status", "--set", "ooo"}, "PUT", "/a/accounts/self/status", `{"status":"ooo"}`},
		{[]string{"accounts", "status", "bot"}, "GET", "/a/accounts/bot/status", ""},
		{[]string{"accounts", "emails"}, "GET", "/a/accounts/self/emails/", ""},
		{[]string{"accounts", "emails", "bot"}, "GET", "/a/accounts/bot/emails/", ""},
		{[]string{"accounts", "emails", "add", "a@example.com"}, "PUT", "/a/accounts/self/emails/a@example.com", `{"email":"a@example.com","no_confirmation":false}`},
		{[]string{"accounts", "emails", "add", "a@example.com", "bot", "--no-confirm"}, "PUT", "/a/accounts/bot/emails/a@example.com", `{"email":"a@example.com","no_confirmation":true}`},
		{[]string{"accounts", "emails", "delete", "a@example.com"}, "DELETE", "/a/accounts/self/emails/a@example.com", ""},
		{[]string{"accounts", "emails", "prefer", "a@example.com", "bot"}, "PUT", "/a/accounts/bot/emails/a@example.com/preferred", ""},
		{[]string{"accounts", "ssh-keys"}, "GET", "/a/accounts/self/sshkeys", ""},
		{[]string{"accounts", "ssh-keys", "get", "3", "bot"}, "GET", "/a/accounts/bot/sshkeys/3", ""},
		{[]string{"accounts", "ssh-keys", "add", "ssh-ed25519 AAAA"}, "POST", "/a/accounts/self/sshkeys", "ssh-ed25519 AAAA"},
		{[]string{"accounts", "ssh-keys", "delete", "3", "bot"}, "DELETE", "/a/accounts/bot/sshkeys/3", ""},
		{[]string{"accounts", "gpg-keys"}, "GET", "/a/accounts/self/gpgkeys", ""},
		{[]string{"accounts", "prefs"}, "GET", "/a/accounts/self/preferences", ""},
		{[]string{"accounts", "prefs", "--set-json", `{"a":1}`}, "PUT", "/a/accounts/self/preferences", `{"a":1}`},
		{[]string{"accounts", "diff-prefs", "bot"}, "GET", "/a/accounts/bot/preferences.diff", ""},
		{[]string{"accounts", "diff-prefs", "--set-json", `{"context":5}`}, "PUT", "/a/accounts/self/preferences.diff", `{"context":5}`},
		{[]string{"accounts", "edit-prefs"}, "GET", "/a/accounts/self/preferences.edit", ""},
		{[]string{"accounts", "edit-prefs", "--set-json", `{"tab_size":2}`}, "PUT", "/a/accounts/self/preferences.edit", `{"tab_size":2}`},
		{[]string{"accounts", "watched"}, "GET", "/a/accounts/self/watched.projects", ""},
		{[]string{"accounts", "watched", "--set-json", `[{"project":"p"}]`}, "POST", "/a/accounts/self/watched.projects", `[{"project":"p"}]`},
		{[]string{"accounts", "watched", "--delete-json", `[{"project":"p"}]`}, "POST", "/a/accounts/self/watched.projects:delete", `[{"project":"p"}]`},
		{[]string{"accounts", "stars"}, "GET", "/a/accounts/self/starred.changes", ""},
		{[]string{"accounts", "stars", "add", "123"}, "PUT", "/a/accounts/self/starred.changes/123", ""},
		{[]string{"accounts", "stars", "remove", "123", "bot"}, "DELETE", "/a/accounts/bot/starred.changes/123", ""},
		{[]string{"accounts", "capabilities"}, "GET", "/a/accounts/self/capabilities", ""},
		{[]string{"accounts", "groups", "bot"}, "GET", "/a/accounts/bot/groups", ""},
		{[]string{"accounts", "active"}, "GET", "/a/accounts/self/active", ""},
		{[]string{"accounts", "active", "--enable"}, "PUT", "/a/accounts/self/active", ""},
		{[]string{"accounts", "active", "--disable", "bot"}, "DELETE", "/a/accounts/bot/active", ""},
		{[]string{"accounts", "external-ids"}, "GET", "/a/accounts/self/external.ids", ""},
		{[]string{"accounts", "http-password", "--generate"}, "PUT", "/a/accounts/self/password.http", `{"generate":true}`},
		{[]string{"accounts", "http-password", "--delete", "bot"}, "DELETE", "/a/accounts/bot/password.http", ""},
		{[]string{"accounts", "index", "bot"}, "POST", "/a/accounts/bot/index", ""},
		{[]string{"groups", "create", "team", "--description", "d", "--owner", "root", "--visible-to-all"}, "PUT", "/a/groups/team", `{"description":"d","owner_id":"root","visible_to_all":true}`},
		{[]string{"groups", "rename", "team", "team2"}, "PUT", "/a/groups/team/name", `{"name":"team2"}`},
		{[]string{"groups", "description", "team"}, "GET", "/a/groups/team/description", ""},
		{[]string{"groups", "description", "team", "new desc"}, "PUT", "/a/groups/team/description", `{"description":"new desc"}`},
		{[]string{"groups", "description", "team", ""}, "DELETE", "/a/groups/team/description", ""},
		{[]string{"groups", "owner", "team"}, "GET", "/a/groups/team/owner", ""},
		{[]string{"groups", "owner", "team", "root"}, "PUT", "/a/groups/team/owner", `{"owner":"root"}`},
		{[]string{"groups", "options", "team"}, "GET", "/a/groups/team/options", ""},
		{[]string{"groups", "options", "team", "--visible-to-all"}, "PUT", "/a/groups/team/options", `{"visible_to_all":true}`},
		{[]string{"groups", "add-members", "team", "a", "b"}, "POST", "/a/groups/team/members", `{"members":["a","b"]}`},
		{[]string{"groups", "remove-members", "team", "a"}, "POST", "/a/groups/team/members.delete", `{"members":["a"]}`},
		{[]string{"groups", "subgroups", "team"}, "GET", "/a/groups/team/groups/", ""},
		{[]string{"groups", "add-subgroups", "team", "child"}, "POST", "/a/groups/team/groups", `{"groups":["child"]}`},
		{[]string{"groups", "remove-subgroups", "team", "child"}, "POST", "/a/groups/team/groups.delete", `{"groups":["child"]}`},
		{[]string{"groups", "audit-log", "team"}, "GET", "/a/groups/team/log.audit", ""},
		{[]string{"groups", "index", "team"}, "POST", "/a/groups/team/index", ""},
	}
	for _, row := range rows {
		t.Run(strings.Join(row.args, " "), func(t *testing.T) {
			f := startAcctFake(t, acctOK)
			if _, err := acctRun(t, row.args...); err != nil {
				t.Fatal(err)
			}
			got := f.last(t)
			if got.method != row.method || got.uri != row.uri || got.body != row.body {
				t.Fatalf("got %s %s %q, want %s %s %q", got.method, got.uri, got.body, row.method, row.uri, row.body)
			}
		})
	}
}

func TestAccountsGroupsCommandsReportGerritErrors(t *testing.T) {
	for _, args := range [][]string{
		{"accounts", "search", "ada"},
		{"accounts", "get", "bot", "--detail"},
		{"accounts", "name", "--set", "x"},
		{"accounts", "emails", "add", "a@example.com"},
		{"accounts", "ssh-keys", "add", "ssh-ed25519 AAAA"},
		{"accounts", "watched", "--delete-json", `[{"project":"p"}]`},
		{"accounts", "active", "--enable"},
		{"accounts", "http-password", "--generate"},
		{"groups", "create", "team"},
		{"groups", "options", "team", "--visible-to-all"},
		{"groups", "add-members", "team", "a"},
		{"groups", "index", "team"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			startAcctFake(t, acctFail)
			if _, err := acctRun(t, args...); err == nil {
				t.Fatal("want error from Gerrit")
			}
		})
	}
}

func TestAccountsGroupsRejectInvalidArguments(t *testing.T) {
	for _, args := range [][]string{
		{"accounts", "search"},
		{"accounts", "create"},
		{"accounts", "emails", "add"},
		{"accounts", "ssh-keys", "get", "x"},
		{"accounts", "ssh-keys", "delete", "x"},
		{"accounts", "ssh-keys", "add", "@" + filepath.Join(t.TempDir(), "missing.pub")},
		{"accounts", "stars", "add"},
		{"accounts", "active", "--enable", "--disable"},
		{"accounts", "http-password"},
		{"accounts", "http-password", "--generate", "--delete"},
		{"accounts", "prefs", "--set-json", "[1]"},
		{"accounts", "diff-prefs", "--set-json", "nope"},
		{"accounts", "watched", "--set-json", "{}"},
		{"accounts", "watched", "--delete-json", "x"},
		{"groups", "rename", "team"},
		{"groups", "add-members", "team"},
		{"groups", "remove-subgroups", "team"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			startAcctFake(t, acctOK)
			if _, err := acctRun(t, args...); err == nil {
				t.Fatal("want error")
			}
		})
	}
}

func TestAccountsGroupsHumanOutput(t *testing.T) {
	t.Run("string result prints as text", func(t *testing.T) {
		startAcctFake(t, func(string, string) (int, string) { return http.StatusOK, `)]}'` + "\n" + `"Ada"` })
		out, err := acctRun(t, "accounts", "name")
		if err != nil || out != "Ada\n" {
			t.Fatalf("out %q, err %v", out, err)
		}
	})
	t.Run("204 active response prints false", func(t *testing.T) {
		startAcctFake(t, func(string, string) (int, string) { return http.StatusNoContent, "" })
		out, err := acctRun(t, "accounts", "active")
		if err != nil || out != "false\n" {
			t.Fatalf("out %q, err %v", out, err)
		}
	})
	t.Run("ack with target names the account", func(t *testing.T) {
		startAcctFake(t, acctOK)
		out, err := acctRun(t, "accounts", "emails", "add", "a@example.com", "bot")
		if err != nil || out != "added a@example.com on bot\n" {
			t.Fatalf("out %q, err %v", out, err)
		}
	})
	t.Run("ack without target names the subject", func(t *testing.T) {
		startAcctFake(t, acctOK)
		out, err := acctRun(t, "accounts", "index", "bot")
		if err != nil || out != "indexed bot\n" {
			t.Fatalf("out %q, err %v", out, err)
		}
	})
	t.Run("json wraps the result", func(t *testing.T) {
		startAcctFake(t, acctOK)
		out, err := acctRun(t, "accounts", "index", "bot", "--json")
		if err != nil || !strings.Contains(out, `"status": "success"`) || !strings.Contains(out, `"action": "indexed"`) {
			t.Fatalf("out %q, err %v", out, err)
		}
	})
	t.Run("xml uses the command result tag", func(t *testing.T) {
		startAcctFake(t, acctOK)
		out, err := acctRun(t, "accounts", "get", "--xml")
		if err != nil || !strings.Contains(out, "<accounts_get_result>") {
			t.Fatalf("out %q, err %v", out, err)
		}
	})
	t.Run("group xml uses its own result tag", func(t *testing.T) {
		startAcctFake(t, acctOK)
		out, err := acctRun(t, "groups", "create", "team", "--xml")
		if err != nil || !strings.Contains(out, "<groups_create_result>") {
			t.Fatalf("out %q, err %v", out, err)
		}
	})
	t.Run("json and xml are exclusive", func(t *testing.T) {
		startAcctFake(t, acctOK)
		if _, err := acctRun(t, "accounts", "get", "--json", "--xml"); err == nil {
			t.Fatal("want error")
		}
	})
}

func TestAccountsSSHKeyReadsFile(t *testing.T) {
	key := filepath.Join(t.TempDir(), "id.pub")
	if err := os.WriteFile(key, []byte("ssh-ed25519 BBBB\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f := startAcctFake(t, acctOK)
	if _, err := acctRun(t, "accounts", "ssh-keys", "add", "@"+key); err != nil {
		t.Fatal(err)
	}
	got := f.last(t)
	if got.method != "POST" || got.uri != "/a/accounts/self/sshkeys" || got.ctype != "text/plain" || got.body != "ssh-ed25519 BBBB" {
		t.Fatalf("request %+v", got)
	}
}

func TestAccountsCommandFailsWithoutConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GERRIT_HOST", "")
	t.Setenv("GERRIT_USERNAME", "")
	t.Setenv("GERRIT_PASSWORD", "")
	if _, err := acctRun(t, "accounts", "get"); err == nil {
		t.Fatal("want error without config")
	}
}

func TestAccountsReviewFixGuards(t *testing.T) {
	t.Run("watched rejects set-json and delete-json together", func(t *testing.T) {
		startAcctFake(t, acctOK)
		_, err := acctRun(t, "accounts", "watched", "--set-json", `[{"project":"p"}]`, "--delete-json", `[{"project":"p"}]`)
		if err == nil || !strings.Contains(err.Error(), "mutually exclusive") {
			t.Fatalf("got err=%v, want mutually exclusive", err)
		}
	})
	t.Run("null JSON payloads are rejected", func(t *testing.T) {
		startAcctFake(t, acctOK)
		if _, err := acctRun(t, "accounts", "prefs", "--set-json", "null"); err == nil {
			t.Fatal("expected error for null prefs JSON")
		}
		if _, err := acctRun(t, "accounts", "watched", "--set-json", "null"); err == nil {
			t.Fatal("expected error for null watched JSON")
		}
	})
	t.Run("stars normalizes full change URL", func(t *testing.T) {
		f := startAcctFake(t, acctOK)
		if _, err := acctRun(t, "accounts", "stars", "add", "https://gerrit.example.com/c/my-proj/+/54321"); err != nil {
			t.Fatal(err)
		}
		if got := f.last(t).uri; got != "/a/accounts/self/starred.changes/54321" {
			t.Fatalf("uri = %q, want /a/accounts/self/starred.changes/54321", got)
		}
	})
	t.Run("ssh-keys add resolves @relative against WorkDir", func(t *testing.T) {
		f := startAcctFake(t, acctOK)
		wd := t.TempDir()
		if err := os.WriteFile(filepath.Join(wd, "rel.pub"), []byte("ssh-ed25519 WORKDIR\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		var out, errb bytes.Buffer
		env := &Env{Stdout: &out, Stderr: &errb, WorkDir: wd}
		root := &cobra.Command{Use: "ger", SilenceUsage: true, SilenceErrors: true}
		root.AddCommand(newAccountsCmd(env))
		root.SetArgs([]string{"accounts", "ssh-keys", "add", "@rel.pub"})
		if err := root.Execute(); err != nil {
			t.Fatal(err)
		}
		if got := f.last(t).body; got != "ssh-ed25519 WORKDIR" {
			t.Fatalf("body = %q, want ssh-ed25519 WORKDIR", got)
		}
	})
}
