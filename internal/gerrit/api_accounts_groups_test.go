package gerrit

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAccountsGroupsAPIRequests(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/a/") {
			t.Errorf("path %s", r.URL.Path)
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/accounts/"):
			w.Write([]byte(")]}'\n[]"))
		case strings.HasSuffix(r.URL.Path, "/sshkeys") && r.Method == "POST":
			if r.Header.Get("Content-Type") != "text/plain" {
				t.Errorf("content type %s", r.Header.Get("Content-Type"))
			}
			w.Write([]byte(")]}'\n{\"seq\":1}"))
		case strings.HasSuffix(r.URL.Path, "/active"):
			w.Write([]byte(")]}'\ntrue"))
		case strings.HasSuffix(r.URL.Path, "/name"):
			w.Write([]byte(")]}'\n\"Ada\""))
		case strings.HasSuffix(r.URL.Path, "/groups/"):
			w.Write([]byte(")]}'\n[]"))
		default:
			w.Write([]byte(")]}'\n{}"))
		}
	}))
	defer s.Close()
	c := NewClientWith(s.URL, "", nil)
	ctx := context.Background()
	if _, e := c.QueryAccounts(ctx, "ada", 5, 0, true); e != nil {
		t.Fatal(e)
	}
	if n, e := c.GetAccountName(ctx, "self"); e != nil || n != "Ada" {
		t.Fatalf("name %q %v", n, e)
	}
	if _, e := c.AddSSHKey(ctx, "self", "ssh-ed25519 AAA"); e != nil {
		t.Fatal(e)
	}
	if active, e := c.GetAccountActive(ctx, "self"); e != nil || !active {
		t.Fatalf("active %v %v", active, e)
	}
	if _, e := c.ListIncludedGroups(ctx, "root"); e != nil {
		t.Fatal(e)
	}
	for _, f := range []func() error{
		func() error { return c.SetAccountName(ctx, "self", "Ada") }, func() error { return c.SetAccountStatus(ctx, "self", "ready") }, func() error { _, e := c.CreateGroup(ctx, "team", GroupInput{}); return e }, func() error { return c.RenameGroup(ctx, "team", "team2") }, func() error { return c.SetGroupDescription(ctx, "team", "desc") }, func() error { return c.SetGroupOwner(ctx, "team", "self") }, func() error { return c.SetGroupOptions(ctx, "team", true) }, func() error { return c.AddGroupMembers(ctx, "team", []string{"self"}) }, func() error { return c.RemoveGroupMembers(ctx, "team", []string{"self"}) }, func() error { return c.AddIncludedGroups(ctx, "team", []string{"child"}) }, func() error { return c.RemoveIncludedGroups(ctx, "team", []string{"child"}) }, func() error { return c.IndexGroup(ctx, "team") }, func() error { return c.IndexAccount(ctx, "self") },
	} {
		if e := f(); e != nil {
			t.Fatal(e)
		}
	}
}
