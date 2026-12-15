package cli

import (
	"github.com/spf13/cobra"
	"testing"
)

func TestAccountsAndGroupsAdminCommandsAttach(t *testing.T) {
	env := &Env{}
	root := &cobra.Command{Use: "ger"}
	accounts := newAccountsCmd(env)
	root.AddCommand(accounts)
	groups := &cobra.Command{Use: "groups"}
	attachGroupsAdminCmds(groups, env)
	root.AddCommand(groups)
	for _, name := range []string{"search", "get", "create", "name", "status", "emails", "ssh-keys", "gpg-keys", "prefs", "diff-prefs", "edit-prefs", "watched", "stars", "capabilities", "groups", "active", "external-ids", "http-password", "index"} {
		if accounts.Commands() == nil {
			t.Fatal("no account commands")
		}
		if _, _, e := accounts.Find([]string{name}); e != nil {
			t.Errorf("account command %s not found", name)
		}
	}
	for _, name := range []string{"create", "rename", "description", "owner", "options", "add-members", "remove-members", "subgroups", "add-subgroups", "remove-subgroups", "audit-log", "index"} {
		if _, _, e := groups.Find([]string{name}); e != nil {
			t.Errorf("group admin command %s not found", name)
		}
	}
}
