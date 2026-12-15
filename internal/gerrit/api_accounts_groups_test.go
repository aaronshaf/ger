package gerrit

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

type acctRecorded struct {
	method, uri, ctype, body string
}

// acctServer answers every request with status and body and records what it received.
func acctServer(t *testing.T, status int, body string) (*Client, func() []acctRecorded) {
	t.Helper()
	var mu sync.Mutex
	var reqs []acctRecorded
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		reqs = append(reqs, acctRecorded{r.Method, r.URL.RequestURI(), r.Header.Get("Content-Type"), string(b)})
		mu.Unlock()
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return NewClientWith(srv.URL, "", nil), func() []acctRecorded {
		mu.Lock()
		defer mu.Unlock()
		return append([]acctRecorded(nil), reqs...)
	}
}

func errOnly[T any](_ T, err error) error { return err }

type acctCase struct {
	name, method, uri, ctype, body string
	call                           func(context.Context, *Client) error
}

func acctCases() []acctCase {
	return []acctCase{
		{name: "query with options", method: "GET", uri: "/a/accounts/?S=10&n=5&o=DETAILS&q=ada",
			call: func(ctx context.Context, c *Client) error { return errOnly(c.QueryAccounts(ctx, "ada", 5, 10, true)) }},
		{name: "query minimal", method: "GET", uri: "/a/accounts/?q=ada",
			call: func(ctx context.Context, c *Client) error { return errOnly(c.QueryAccounts(ctx, "ada", 0, 0, false)) }},
		{name: "get account", method: "GET", uri: "/a/accounts/self",
			call: func(ctx context.Context, c *Client) error { return errOnly(c.GetAccount(ctx, "self")) }},
		{name: "get account detail", method: "GET", uri: "/a/accounts/self/detail",
			call: func(ctx context.Context, c *Client) error { return errOnly(c.GetAccountDetail(ctx, "self")) }},
		{name: "create account", method: "PUT", uri: "/a/accounts/bot",
			body: `{"name":"Bot","email":"bot@example.com","http_password":"pw","groups":["Administrators"]}`,
			call: func(ctx context.Context, c *Client) error {
				return errOnly(c.CreateAccount(ctx, "bot", AccountInput{Name: "Bot", Email: "bot@example.com", HTTPPassword: "pw", Groups: []string{"Administrators"}}))
			}},
		{name: "get name", method: "GET", uri: "/a/accounts/self/name",
			call: func(ctx context.Context, c *Client) error { return errOnly(c.GetAccountName(ctx, "self")) }},
		{name: "set name", method: "PUT", uri: "/a/accounts/self/name", body: `{"name":"Ada"}`,
			call: func(ctx context.Context, c *Client) error { return errOnly(c.SetAccountName(ctx, "self", "Ada")) }},
		{name: "get status", method: "GET", uri: "/a/accounts/self/status",
			call: func(ctx context.Context, c *Client) error { return errOnly(c.GetAccountStatus(ctx, "self")) }},
		{name: "set status", method: "PUT", uri: "/a/accounts/self/status", body: `{"status":"ooo"}`,
			call: func(ctx context.Context, c *Client) error { return errOnly(c.SetAccountStatus(ctx, "self", "ooo")) }},
		{name: "list emails", method: "GET", uri: "/a/accounts/self/emails/",
			call: func(ctx context.Context, c *Client) error { return errOnly(c.ListAccountEmails(ctx, "self")) }},
		{name: "add email", method: "PUT", uri: "/a/accounts/self/emails/a@example.com",
			body: `{"email":"a@example.com","no_confirmation":true}`,
			call: func(ctx context.Context, c *Client) error {
				return c.AddAccountEmail(ctx, "self", "a@example.com", true)
			}},
		{name: "delete email", method: "DELETE", uri: "/a/accounts/self/emails/a@example.com",
			call: func(ctx context.Context, c *Client) error { return c.DeleteAccountEmail(ctx, "self", "a@example.com") }},
		{name: "prefer email", method: "PUT", uri: "/a/accounts/self/emails/a@example.com/preferred",
			call: func(ctx context.Context, c *Client) error { return c.SetPreferredEmail(ctx, "self", "a@example.com") }},
		{name: "list ssh keys", method: "GET", uri: "/a/accounts/self/sshkeys",
			call: func(ctx context.Context, c *Client) error { return errOnly(c.ListSSHKeys(ctx, "self")) }},
		{name: "get ssh key", method: "GET", uri: "/a/accounts/self/sshkeys/3",
			call: func(ctx context.Context, c *Client) error { return errOnly(c.GetSSHKey(ctx, "self", 3)) }},
		{name: "add ssh key", method: "POST", uri: "/a/accounts/self/sshkeys", ctype: "text/plain", body: "ssh-ed25519 AAAA",
			call: func(ctx context.Context, c *Client) error {
				return errOnly(c.AddSSHKey(ctx, "self", "ssh-ed25519 AAAA"))
			}},
		{name: "delete ssh key", method: "DELETE", uri: "/a/accounts/self/sshkeys/3",
			call: func(ctx context.Context, c *Client) error { return c.DeleteSSHKey(ctx, "self", 3) }},
		{name: "list gpg keys", method: "GET", uri: "/a/accounts/self/gpgkeys",
			call: func(ctx context.Context, c *Client) error { return errOnly(c.ListGPGKeys(ctx, "self")) }},
		{name: "get prefs", method: "GET", uri: "/a/accounts/self/preferences",
			call: func(ctx context.Context, c *Client) error { return errOnly(c.GetAccountPreferences(ctx, "self")) }},
		{name: "set prefs", method: "PUT", uri: "/a/accounts/self/preferences", body: `{"show_site_header":true}`,
			call: func(ctx context.Context, c *Client) error {
				return errOnly(c.SetAccountPreferences(ctx, "self", map[string]any{"show_site_header": true}))
			}},
		{name: "get diff prefs", method: "GET", uri: "/a/accounts/self/preferences.diff",
			call: func(ctx context.Context, c *Client) error { return errOnly(c.GetDiffPreferences(ctx, "self")) }},
		{name: "set diff prefs", method: "PUT", uri: "/a/accounts/self/preferences.diff", body: `{"context":10}`,
			call: func(ctx context.Context, c *Client) error {
				return errOnly(c.SetDiffPreferences(ctx, "self", map[string]any{"context": 10}))
			}},
		{name: "get edit prefs", method: "GET", uri: "/a/accounts/self/preferences.edit",
			call: func(ctx context.Context, c *Client) error { return errOnly(c.GetEditPreferences(ctx, "self")) }},
		{name: "set edit prefs", method: "PUT", uri: "/a/accounts/self/preferences.edit", body: `{"tab_size":4}`,
			call: func(ctx context.Context, c *Client) error {
				return errOnly(c.SetEditPreferences(ctx, "self", map[string]any{"tab_size": 4}))
			}},
		{name: "get watched", method: "GET", uri: "/a/accounts/self/watched.projects",
			call: func(ctx context.Context, c *Client) error { return errOnly(c.GetWatchedProjects(ctx, "self")) }},
		{name: "set watched", method: "POST", uri: "/a/accounts/self/watched.projects", body: `[{"project":"p","notify_new_changes":true}]`,
			call: func(ctx context.Context, c *Client) error {
				return errOnly(c.SetWatchedProjects(ctx, "self", []ProjectWatchInfo{{Project: "p", NotifyNewChanges: true}}))
			}},
		{name: "delete watched", method: "POST", uri: "/a/accounts/self/watched.projects:delete", body: `[{"project":"p","notify_new_changes":true}]`,
			call: func(ctx context.Context, c *Client) error {
				return c.DeleteWatchedProjects(ctx, "self", []ProjectWatchInfo{{Project: "p", NotifyNewChanges: true}})
			}},
		{name: "list stars", method: "GET", uri: "/a/accounts/self/starred.changes",
			call: func(ctx context.Context, c *Client) error { return errOnly(c.ListStarredChanges(ctx, "self")) }},
		{name: "star change", method: "PUT", uri: "/a/accounts/self/starred.changes/123",
			call: func(ctx context.Context, c *Client) error { return c.StarChange(ctx, "self", "123") }},
		{name: "unstar change", method: "DELETE", uri: "/a/accounts/self/starred.changes/123",
			call: func(ctx context.Context, c *Client) error { return c.UnstarChange(ctx, "self", "123") }},
		{name: "capabilities", method: "GET", uri: "/a/accounts/self/capabilities",
			call: func(ctx context.Context, c *Client) error { return errOnly(c.GetAccountCapabilities(ctx, "self")) }},
		{name: "account groups", method: "GET", uri: "/a/accounts/self/groups",
			call: func(ctx context.Context, c *Client) error { return errOnly(c.GetAccountGroups(ctx, "self")) }},
		{name: "get active", method: "GET", uri: "/a/accounts/self/active",
			call: func(ctx context.Context, c *Client) error { return errOnly(c.GetAccountActive(ctx, "self")) }},
		{name: "set active", method: "PUT", uri: "/a/accounts/self/active",
			call: func(ctx context.Context, c *Client) error { return c.SetAccountActive(ctx, "self") }},
		{name: "delete active", method: "DELETE", uri: "/a/accounts/self/active",
			call: func(ctx context.Context, c *Client) error { return c.DeleteAccountActive(ctx, "self") }},
		{name: "external ids", method: "GET", uri: "/a/accounts/self/external.ids",
			call: func(ctx context.Context, c *Client) error { return errOnly(c.GetExternalIDs(ctx, "self")) }},
		{name: "generate http password", method: "PUT", uri: "/a/accounts/self/password.http", body: `{"generate":true}`,
			call: func(ctx context.Context, c *Client) error { return errOnly(c.GenerateHTTPPassword(ctx, "self")) }},
		{name: "delete http password", method: "DELETE", uri: "/a/accounts/self/password.http",
			call: func(ctx context.Context, c *Client) error { return c.DeleteHTTPPassword(ctx, "self") }},
		{name: "index account", method: "POST", uri: "/a/accounts/self/index",
			call: func(ctx context.Context, c *Client) error { return c.IndexAccount(ctx, "self") }},
		{name: "create group", method: "PUT", uri: "/a/groups/team",
			body: `{"description":"d","owner_id":"owner-uuid","visible_to_all":true}`,
			call: func(ctx context.Context, c *Client) error {
				return errOnly(c.CreateGroup(ctx, "team", GroupInput{Description: "d", OwnerID: "owner-uuid", VisibleToAll: true}))
			}},
		{name: "rename group", method: "PUT", uri: "/a/groups/team/name", body: `{"name":"team2"}`,
			call: func(ctx context.Context, c *Client) error { return errOnly(c.RenameGroup(ctx, "team", "team2")) }},
		{name: "get group description", method: "GET", uri: "/a/groups/team/description",
			call: func(ctx context.Context, c *Client) error { return errOnly(c.GetGroupDescription(ctx, "team")) }},
		{name: "set group description", method: "PUT", uri: "/a/groups/team/description", body: `{"description":"desc"}`,
			call: func(ctx context.Context, c *Client) error { return errOnly(c.SetGroupDescription(ctx, "team", "desc")) }},
		{name: "clear group description", method: "DELETE", uri: "/a/groups/team/description",
			call: func(ctx context.Context, c *Client) error { return errOnly(c.SetGroupDescription(ctx, "team", "")) }},
		{name: "get group owner", method: "GET", uri: "/a/groups/team/owner",
			call: func(ctx context.Context, c *Client) error { return errOnly(c.GetGroupOwner(ctx, "team")) }},
		{name: "set group owner", method: "PUT", uri: "/a/groups/team/owner", body: `{"owner":"root"}`,
			call: func(ctx context.Context, c *Client) error { return errOnly(c.SetGroupOwner(ctx, "team", "root")) }},
		{name: "get group options", method: "GET", uri: "/a/groups/team/options",
			call: func(ctx context.Context, c *Client) error { return errOnly(c.GetGroupOptions(ctx, "team")) }},
		{name: "set group options", method: "PUT", uri: "/a/groups/team/options", body: `{"visible_to_all":true}`,
			call: func(ctx context.Context, c *Client) error { return errOnly(c.SetGroupOptions(ctx, "team", true)) }},
		{name: "add group members", method: "POST", uri: "/a/groups/team/members", body: `{"members":["self"]}`,
			call: func(ctx context.Context, c *Client) error {
				return errOnly(c.AddGroupMembers(ctx, "team", []string{"self"}))
			}},
		{name: "remove group members", method: "POST", uri: "/a/groups/team/members.delete", body: `{"members":["self"]}`,
			call: func(ctx context.Context, c *Client) error { return c.RemoveGroupMembers(ctx, "team", []string{"self"}) }},
		{name: "list subgroups", method: "GET", uri: "/a/groups/team/groups/",
			call: func(ctx context.Context, c *Client) error { return errOnly(c.ListIncludedGroups(ctx, "team")) }},
		{name: "add subgroups", method: "POST", uri: "/a/groups/team/groups", body: `{"groups":["child"]}`,
			call: func(ctx context.Context, c *Client) error {
				return errOnly(c.AddIncludedGroups(ctx, "team", []string{"child"}))
			}},
		{name: "remove subgroups", method: "POST", uri: "/a/groups/team/groups.delete", body: `{"groups":["child"]}`,
			call: func(ctx context.Context, c *Client) error {
				return c.RemoveIncludedGroups(ctx, "team", []string{"child"})
			}},
		{name: "group audit log", method: "GET", uri: "/a/groups/team/log.audit",
			call: func(ctx context.Context, c *Client) error { return errOnly(c.GetGroupAuditLog(ctx, "team")) }},
		{name: "index group", method: "POST", uri: "/a/groups/team/index",
			call: func(ctx context.Context, c *Client) error { return c.IndexGroup(ctx, "team") }},
	}
}

func TestAccountsGroupsRequestShapes(t *testing.T) {
	for _, tc := range acctCases() {
		t.Run(tc.name, func(t *testing.T) {
			c, reqs := acctServer(t, http.StatusOK, ")]}'\nnull")
			if err := tc.call(context.Background(), c); err != nil {
				t.Fatal(err)
			}
			got := reqs()
			if len(got) != 1 {
				t.Fatalf("requests = %d, want 1", len(got))
			}
			r := got[0]
			if r.method != tc.method || r.uri != tc.uri || r.body != tc.body {
				t.Fatalf("got %s %s %q, want %s %s %q", r.method, r.uri, r.body, tc.method, tc.uri, tc.body)
			}
			if tc.ctype != "" && r.ctype != tc.ctype {
				t.Fatalf("content type %q, want %q", r.ctype, tc.ctype)
			}
		})
	}
}

func TestAccountsGroupsPropagateHTTPErrors(t *testing.T) {
	for _, tc := range acctCases() {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := acctServer(t, http.StatusNotFound, "missing")
			if err := tc.call(context.Background(), c); err == nil {
				t.Fatal("want error on 404")
			}
		})
	}
}

func TestQueryAccountsAndGPGKeysReturnNonNilOnNull(t *testing.T) {
	c, _ := acctServer(t, http.StatusOK, ")]}'\nnull")
	accounts, err := c.QueryAccounts(context.Background(), "ada", 0, 0, false)
	if err != nil || accounts == nil {
		t.Fatalf("accounts = %v, %v", accounts, err)
	}
	keys, err := c.ListGPGKeys(context.Background(), "self")
	if err != nil || keys == nil {
		t.Fatalf("gpg keys = %v, %v", keys, err)
	}
}

func TestGetAccountActiveTreatsEmptyBodyAsInactive(t *testing.T) {
	c, _ := acctServer(t, http.StatusNoContent, "")
	active, err := c.GetAccountActive(context.Background(), "self")
	if err != nil || active {
		t.Fatalf("active = %v, %v; want false, nil", active, err)
	}
	c, _ = acctServer(t, http.StatusOK, ")]}'\n\"ok\"")
	active, err = c.GetAccountActive(context.Background(), "self")
	if err != nil || !active {
		t.Fatalf("active = %v, %v; want true, nil", active, err)
	}
}

func TestAddSSHKeyDecodesStoredKey(t *testing.T) {
	c, _ := acctServer(t, http.StatusCreated, ")]}'\n{\"seq\":2,\"algorithm\":\"ssh-ed25519\"}")
	key, err := c.AddSSHKey(context.Background(), "self", "ssh-ed25519 AAAA")
	if err != nil || key.Seq != 2 || key.Algorithm != "ssh-ed25519" {
		t.Fatalf("key = %+v, %v", key, err)
	}
}

func TestAddSSHKeyRejectsMalformedBody(t *testing.T) {
	c, _ := acctServer(t, http.StatusOK, "{")
	if _, err := c.AddSSHKey(context.Background(), "self", "ssh-ed25519 AAAA"); err == nil {
		t.Fatal("want parse error")
	}
}
