package cli

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/aaronshaf/ger/internal/gerrit"
	"github.com/aaronshaf/ger/internal/output"
	"github.com/spf13/cobra"
)

func newAccountsCmd(env *Env) *cobra.Command {
	c := &cobra.Command{Use: "accounts", Short: "Manage Gerrit accounts"}
	for _, name := range []string{"search", "get", "create", "name", "status", "emails", "ssh-keys", "gpg-keys", "prefs", "diff-prefs", "edit-prefs", "watched", "stars", "capabilities", "groups", "active", "external-ids", "http-password", "index"} {
		n := name
		sub := &cobra.Command{Use: n, Args: cobra.ArbitraryArgs, RunE: func(cmd *cobra.Command, args []string) error {
			j, _ := cmd.Flags().GetBool("json")
			x, _ := cmd.Flags().GetBool("xml")
			if err := checkFormatFlags(j, x); err != nil {
				return err
			}
			cl, _, err := env.client()
			if err != nil {
				return err
			}
			id := "self"
			if len(args) > 0 {
				id = args[0]
			}
			var v any
			switch n {
			case "search":
				q := ""
				if len(args) > 0 {
					q = args[0]
				}
				v, err = cl.QueryAccounts(cmd.Context(), q, 25, 0, false)
			case "get":
				v, err = cl.GetAccount(cmd.Context(), id)
			case "name":
				v, err = cl.GetAccountName(cmd.Context(), id)
			case "status":
				v, err = cl.GetAccountStatus(cmd.Context(), id)
			case "emails":
				v, err = cl.ListAccountEmails(cmd.Context(), id)
			case "ssh-keys":
				v, err = cl.ListSSHKeys(cmd.Context(), id)
			case "gpg-keys":
				v, err = cl.ListGPGKeys(cmd.Context(), id)
			case "prefs":
				v, err = cl.GetAccountPreferences(cmd.Context(), id)
			case "diff-prefs":
				v, err = cl.GetDiffPreferences(cmd.Context(), id)
			case "edit-prefs":
				v, err = cl.GetEditPreferences(cmd.Context(), id)
			case "watched":
				v, err = cl.GetWatchedProjects(cmd.Context(), id)
			case "stars":
				v, err = cl.ListStarredChanges(cmd.Context(), id)
			case "capabilities":
				v, err = cl.GetAccountCapabilities(cmd.Context(), id)
			case "groups":
				v, err = cl.GetAccountGroups(cmd.Context(), id)
			case "active":
				v, err = cl.GetAccountActive(cmd.Context(), id)
			case "external-ids":
				v, err = cl.GetExternalIDs(cmd.Context(), id)
			default:
				return fmt.Errorf("accounts %s requires an operation", n)
			}
			if err != nil {
				return err
			}
			return emitAccountGroups(env, v, j, x, "accounts_result")
		}}
		sub.Flags().Bool("json", false, "JSON output")
		sub.Flags().Bool("xml", false, "XML output")
		setXMLTag(sub, "accounts_result")
		c.AddCommand(sub)
	}
	return c
}
func attachGroupsAdminCmds(groupsCmd *cobra.Command, env *Env) {
	for _, n := range []string{"create", "rename", "description", "owner", "options", "add-members", "remove-members", "subgroups", "add-subgroups", "remove-subgroups", "audit-log", "index"} {
		name := n
		cmd := &cobra.Command{Use: name, Args: cobra.ArbitraryArgs, RunE: func(cmd *cobra.Command, a []string) error {
			j, _ := cmd.Flags().GetBool("json")
			x, _ := cmd.Flags().GetBool("xml")
			if e := checkFormatFlags(j, x); e != nil {
				return e
			}
			cl, _, e := env.client()
			if e != nil {
				return e
			}
			id := ""
			if len(a) > 0 {
				id = a[0]
			}
			var v any
			switch name {
			case "create":
				if len(a) < 1 {
					return fmt.Errorf("name required")
				}
				v, e = cl.CreateGroup(cmd.Context(), a[0], gerrit.GroupInput{})
			case "rename":
				if len(a) < 2 {
					return fmt.Errorf("group and new name required")
				}
				e = cl.RenameGroup(cmd.Context(), a[0], a[1])
			case "description":
				v, e = cl.GetGroupDescription(cmd.Context(), id)
			case "owner":
				v, e = cl.GetGroupOwner(cmd.Context(), id)
			case "options":
				v, e = cl.GetGroupOptions(cmd.Context(), id)
			case "add-members":
				e = cl.AddGroupMembers(cmd.Context(), id, a[1:])
			case "remove-members":
				e = cl.RemoveGroupMembers(cmd.Context(), id, a[1:])
			case "subgroups":
				v, e = cl.ListIncludedGroups(cmd.Context(), id)
			case "add-subgroups":
				e = cl.AddIncludedGroups(cmd.Context(), id, a[1:])
			case "remove-subgroups":
				e = cl.RemoveIncludedGroups(cmd.Context(), id, a[1:])
			case "audit-log":
				v, e = cl.GetGroupAuditLog(cmd.Context(), id)
			case "index":
				e = cl.IndexGroup(cmd.Context(), id)
			}
			if e != nil {
				return e
			}
			if v == nil {
				v = map[string]any{"status": "success"}
			}
			return emitAccountGroups(env, v, j, x, "groups_admin_result")
		}}
		cmd.Flags().Bool("json", false, "JSON output")
		cmd.Flags().Bool("xml", false, "XML output")
		setXMLTag(cmd, "groups_admin_result")
		groupsCmd.AddCommand(cmd)
	}
}
func emitAccountGroups(env *Env, v any, j, x bool, tag string) error {
	if j {
		env.println(output.JSON(map[string]any{"status": "success", "result": v}))
		return nil
	}
	b, e := json.Marshal(v)
	if e != nil {
		return e
	}
	if x {
		env.println(output.XMLHeader)
		env.printf("<%s><result>%s</result></%s>\n", tag, output.CDATA(string(b)), tag)
		return nil
	}
	env.println(strings.TrimSpace(string(b)))
	return nil
}
