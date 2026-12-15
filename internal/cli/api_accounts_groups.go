package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/aaronshaf/ger/internal/apperr"
	"github.com/aaronshaf/ger/internal/gerrit"
	"github.com/aaronshaf/ger/internal/output"
)

// acctOp runs one Gerrit call for a command. a holds the positional arguments.
type acctOp func(c *cobra.Command, cl *gerrit.Client, a []string) (any, error)

// accountAck reports a mutation that has no Gerrit payload of its own.
type accountAck struct {
	Action string `json:"action"`
	ID     string `json:"id"`
	Target string `json:"target,omitempty"`
}

func (a accountAck) text() string {
	if a.Target == "" {
		return a.Action + " " + a.ID
	}
	return a.Action + " " + a.Target + " on " + a.ID
}

// acctCmd builds a leaf command. tag is the XML result element without its _result suffix.
func acctCmd(env *Env, tag, use, short string, args cobra.PositionalArgs, op acctOp) *cobra.Command {
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   use,
		Short: short,
		Args:  args,
		RunE: func(c *cobra.Command, a []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			cl, _, err := env.client()
			if err != nil {
				return err
			}
			v, err := op(c, cl, a)
			if err != nil {
				return err
			}
			return emitAccountResult(env, tag+"_result", jsonOut, xmlOut, v)
		},
	}
	addAdminOutputFlags(cmd, &jsonOut, &xmlOut, tag+"_result")
	return cmd
}

func emitAccountResult(env *Env, tag string, jsonOut, xmlOut bool, v any) error {
	return emitAdmin(env, tag, jsonOut, xmlOut, map[string]any{"status": "success", "result": v}, func() {
		switch x := v.(type) {
		case string:
			env.println(x)
		case accountAck:
			env.println(x.text())
		default:
			env.println(output.JSON(v))
		}
	})
}

// acctID returns the account from a, or the authenticated account when none is given.
func acctID(a []string) string {
	if len(a) > 0 {
		return a[0]
	}
	return "self"
}

func acctParseSeq(s string) (int, error) {
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, apperr.Wrap(apperr.KindUsage, err, "SSH key sequence must be a number: %s", s)
	}
	return n, nil
}

// acctReadKey returns key text, or the contents of the file named by "@path".
func acctReadKey(env *Env, s string) (string, error) {
	path, ok := strings.CutPrefix(s, "@")
	if !ok {
		return s, nil
	}
	if !filepath.IsAbs(path) && env.WorkDir != "" {
		path = filepath.Join(env.WorkDir, path)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", apperr.Wrap(apperr.KindUsage, err, "Failed to read SSH key file %s: %v", path, err)
	}
	return strings.TrimSpace(string(b)), nil
}

func acctParseObject(s string) (map[string]any, error) {
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		return nil, apperr.Wrap(apperr.KindUsage, err, "Expected a JSON object: %v", err)
	}
	if m == nil {
		return nil, apperr.New(apperr.KindUsage, "Expected a JSON object, got null")
	}
	return m, nil
}

func acctParseWatch(s string) ([]gerrit.ProjectWatchInfo, error) {
	var items []gerrit.ProjectWatchInfo
	if err := json.Unmarshal([]byte(s), &items); err != nil {
		return nil, apperr.Wrap(apperr.KindUsage, err, "Expected a JSON array of watched projects: %v", err)
	}
	if items == nil {
		return nil, apperr.New(apperr.KindUsage, "Expected a JSON array of watched projects, got null")
	}
	return items, nil
}

// acctPrefsOp reads preferences, or replaces them when --set-json is given.
func acctPrefsOp(
	get func(*gerrit.Client, context.Context, string) (map[string]any, error),
	set func(*gerrit.Client, context.Context, string, map[string]any) (map[string]any, error),
) acctOp {
	return func(c *cobra.Command, cl *gerrit.Client, a []string) (any, error) {
		id := acctID(a)
		if !c.Flags().Changed("set-json") {
			return get(cl, c.Context(), id)
		}
		raw, _ := c.Flags().GetString("set-json")
		prefs, err := acctParseObject(raw)
		if err != nil {
			return nil, err
		}
		return set(cl, c.Context(), id, prefs)
	}
}

// acctSetJSONFlag adds the --set-json flag used by the preference commands.
func acctSetJSONFlag(cmd *cobra.Command) {
	cmd.Flags().String("set-json", "", "Replace preferences with this JSON object")
}

func newAccountsCmd(env *Env) *cobra.Command {
	root := &cobra.Command{Use: "accounts", Short: "Manage Gerrit accounts"}

	search := acctCmd(env, "accounts_search", "search <query>", "Search accounts", cobra.ExactArgs(1),
		func(c *cobra.Command, cl *gerrit.Client, a []string) (any, error) {
			limit, _ := c.Flags().GetInt("limit")
			start, _ := c.Flags().GetInt("start")
			details, _ := c.Flags().GetBool("details")
			return cl.QueryAccounts(c.Context(), a[0], limit, start, details)
		})
	search.Flags().Int("limit", 25, "Maximum accounts to return")
	search.Flags().Int("start", 0, "Accounts to skip")
	search.Flags().Bool("details", false, "Include account details")

	get := acctCmd(env, "accounts_get", "get [id]", "Show an account", cobra.MaximumNArgs(1),
		func(c *cobra.Command, cl *gerrit.Client, a []string) (any, error) {
			if detail, _ := c.Flags().GetBool("detail"); detail {
				return cl.GetAccountDetail(c.Context(), acctID(a))
			}
			return cl.GetAccount(c.Context(), acctID(a))
		})
	get.Flags().Bool("detail", false, "Show the detailed account view")

	create := acctCmd(env, "accounts_create", "create <username>", "Create an account", cobra.ExactArgs(1),
		func(c *cobra.Command, cl *gerrit.Client, a []string) (any, error) {
			name, _ := c.Flags().GetString("name")
			email, _ := c.Flags().GetString("email")
			pw, _ := c.Flags().GetString("http-password")
			return cl.CreateAccount(c.Context(), a[0], gerrit.AccountInput{Name: name, Email: email, HTTPPassword: pw})
		})
	create.Flags().String("name", "", "Full name")
	create.Flags().String("email", "", "Email address")
	create.Flags().String("http-password", "", "HTTP password")

	name := acctCmd(env, "accounts_name", "name [id]", "Show or set the full name", cobra.MaximumNArgs(1),
		func(c *cobra.Command, cl *gerrit.Client, a []string) (any, error) {
			if c.Flags().Changed("set") {
				v, _ := c.Flags().GetString("set")
				return cl.SetAccountName(c.Context(), acctID(a), v)
			}
			return cl.GetAccountName(c.Context(), acctID(a))
		})
	name.Flags().String("set", "", "Set the full name")

	status := acctCmd(env, "accounts_status", "status [id]", "Show or set the status text", cobra.MaximumNArgs(1),
		func(c *cobra.Command, cl *gerrit.Client, a []string) (any, error) {
			if c.Flags().Changed("set") {
				v, _ := c.Flags().GetString("set")
				return cl.SetAccountStatus(c.Context(), acctID(a), v)
			}
			return cl.GetAccountStatus(c.Context(), acctID(a))
		})
	status.Flags().String("set", "", "Set the status text")

	emails := acctCmd(env, "accounts_emails", "emails [id]", "List or change email addresses", cobra.MaximumNArgs(1),
		func(c *cobra.Command, cl *gerrit.Client, a []string) (any, error) {
			return cl.ListAccountEmails(c.Context(), acctID(a))
		})
	emailAdd := acctCmd(env, "accounts_emails_add", "add <email> [id]", "Add an email address", cobra.RangeArgs(1, 2),
		func(c *cobra.Command, cl *gerrit.Client, a []string) (any, error) {
			noConfirm, _ := c.Flags().GetBool("no-confirm")
			id := acctID(a[1:])
			if err := cl.AddAccountEmail(c.Context(), id, a[0], noConfirm); err != nil {
				return nil, err
			}
			return accountAck{Action: "added", ID: id, Target: a[0]}, nil
		})
	emailAdd.Flags().Bool("no-confirm", false, "Skip the confirmation email")
	emailDelete := acctCmd(env, "accounts_emails_delete", "delete <email> [id]", "Delete an email address", cobra.RangeArgs(1, 2),
		func(c *cobra.Command, cl *gerrit.Client, a []string) (any, error) {
			id := acctID(a[1:])
			if err := cl.DeleteAccountEmail(c.Context(), id, a[0]); err != nil {
				return nil, err
			}
			return accountAck{Action: "deleted", ID: id, Target: a[0]}, nil
		})
	emailPrefer := acctCmd(env, "accounts_emails_prefer", "prefer <email> [id]", "Make an email address the preferred one", cobra.RangeArgs(1, 2),
		func(c *cobra.Command, cl *gerrit.Client, a []string) (any, error) {
			id := acctID(a[1:])
			if err := cl.SetPreferredEmail(c.Context(), id, a[0]); err != nil {
				return nil, err
			}
			return accountAck{Action: "preferred", ID: id, Target: a[0]}, nil
		})
	emails.AddCommand(emailAdd, emailDelete, emailPrefer)

	sshKeys := acctCmd(env, "accounts_ssh_keys", "ssh-keys [id]", "List or manage SSH keys", cobra.MaximumNArgs(1),
		func(c *cobra.Command, cl *gerrit.Client, a []string) (any, error) {
			return cl.ListSSHKeys(c.Context(), acctID(a))
		})
	sshGet := acctCmd(env, "accounts_ssh_keys_get", "get <seq> [id]", "Show one SSH key", cobra.RangeArgs(1, 2),
		func(c *cobra.Command, cl *gerrit.Client, a []string) (any, error) {
			seq, err := acctParseSeq(a[0])
			if err != nil {
				return nil, err
			}
			return cl.GetSSHKey(c.Context(), acctID(a[1:]), seq)
		})
	sshAdd := acctCmd(env, "accounts_ssh_keys_add", "add <key-or-@file> [id]", "Add an SSH public key", cobra.RangeArgs(1, 2),
		func(c *cobra.Command, cl *gerrit.Client, a []string) (any, error) {
			key, err := acctReadKey(env, a[0])
			if err != nil {
				return nil, err
			}
			return cl.AddSSHKey(c.Context(), acctID(a[1:]), key)
		})
	sshDelete := acctCmd(env, "accounts_ssh_keys_delete", "delete <seq> [id]", "Delete an SSH key", cobra.RangeArgs(1, 2),
		func(c *cobra.Command, cl *gerrit.Client, a []string) (any, error) {
			seq, err := acctParseSeq(a[0])
			if err != nil {
				return nil, err
			}
			id := acctID(a[1:])
			if err := cl.DeleteSSHKey(c.Context(), id, seq); err != nil {
				return nil, err
			}
			return accountAck{Action: "deleted", ID: id, Target: "ssh key " + a[0]}, nil
		})
	sshKeys.AddCommand(sshGet, sshAdd, sshDelete)

	gpgKeys := acctCmd(env, "accounts_gpg_keys", "gpg-keys [id]", "List GPG keys", cobra.MaximumNArgs(1),
		func(c *cobra.Command, cl *gerrit.Client, a []string) (any, error) {
			return cl.ListGPGKeys(c.Context(), acctID(a))
		})

	prefs := acctCmd(env, "accounts_prefs", "prefs [id]", "Show or replace general preferences", cobra.MaximumNArgs(1),
		acctPrefsOp((*gerrit.Client).GetAccountPreferences, (*gerrit.Client).SetAccountPreferences))
	acctSetJSONFlag(prefs)
	diffPrefs := acctCmd(env, "accounts_diff_prefs", "diff-prefs [id]", "Show or replace diff preferences", cobra.MaximumNArgs(1),
		acctPrefsOp((*gerrit.Client).GetDiffPreferences, (*gerrit.Client).SetDiffPreferences))
	acctSetJSONFlag(diffPrefs)
	editPrefs := acctCmd(env, "accounts_edit_prefs", "edit-prefs [id]", "Show or replace edit preferences", cobra.MaximumNArgs(1),
		acctPrefsOp((*gerrit.Client).GetEditPreferences, (*gerrit.Client).SetEditPreferences))
	acctSetJSONFlag(editPrefs)

	watched := acctCmd(env, "accounts_watched", "watched [id]", "List, set, or delete watched projects", cobra.MaximumNArgs(1),
		func(c *cobra.Command, cl *gerrit.Client, a []string) (any, error) {
			id := acctID(a)
			if c.Flags().Changed("delete-json") && c.Flags().Changed("set-json") {
				return nil, apperr.New(apperr.KindUsage, "--set-json and --delete-json are mutually exclusive")
			}
			if c.Flags().Changed("delete-json") {
				raw, _ := c.Flags().GetString("delete-json")
				items, err := acctParseWatch(raw)
				if err != nil {
					return nil, err
				}
				if err := cl.DeleteWatchedProjects(c.Context(), id, items); err != nil {
					return nil, err
				}
				return accountAck{Action: "deleted", ID: id, Target: "watched projects"}, nil
			}
			if c.Flags().Changed("set-json") {
				raw, _ := c.Flags().GetString("set-json")
				items, err := acctParseWatch(raw)
				if err != nil {
					return nil, err
				}
				return cl.SetWatchedProjects(c.Context(), id, items)
			}
			return cl.GetWatchedProjects(c.Context(), id)
		})
	watched.Flags().String("set-json", "", "Add or update watched projects from this JSON array")
	watched.Flags().String("delete-json", "", "Stop watching projects in this JSON array")

	stars := acctCmd(env, "accounts_stars", "stars [id]", "List or change starred changes", cobra.MaximumNArgs(1),
		func(c *cobra.Command, cl *gerrit.Client, a []string) (any, error) {
			return cl.ListStarredChanges(c.Context(), acctID(a))
		})
	starAdd := acctCmd(env, "accounts_stars_add", "add <change-id> [id]", "Star a change", cobra.RangeArgs(1, 2),
		func(c *cobra.Command, cl *gerrit.Client, a []string) (any, error) {
			id := acctID(a[1:])
			changeID := gerrit.ExtractChangeNumber(a[0])
			if err := cl.StarChange(c.Context(), id, changeID); err != nil {
				return nil, err
			}
			return accountAck{Action: "starred", ID: id, Target: changeID}, nil
		})
	starRemove := acctCmd(env, "accounts_stars_remove", "remove <change-id> [id]", "Remove a star from a change", cobra.RangeArgs(1, 2),
		func(c *cobra.Command, cl *gerrit.Client, a []string) (any, error) {
			id := acctID(a[1:])
			changeID := gerrit.ExtractChangeNumber(a[0])
			if err := cl.UnstarChange(c.Context(), id, changeID); err != nil {
				return nil, err
			}
			return accountAck{Action: "unstarred", ID: id, Target: changeID}, nil
		})
	stars.AddCommand(starAdd, starRemove)

	capabilities := acctCmd(env, "accounts_capabilities", "capabilities [id]", "Show account capabilities", cobra.MaximumNArgs(1),
		func(c *cobra.Command, cl *gerrit.Client, a []string) (any, error) {
			return cl.GetAccountCapabilities(c.Context(), acctID(a))
		})

	groups := acctCmd(env, "accounts_groups", "groups [id]", "List groups an account belongs to", cobra.MaximumNArgs(1),
		func(c *cobra.Command, cl *gerrit.Client, a []string) (any, error) {
			return cl.GetAccountGroups(c.Context(), acctID(a))
		})

	active := acctCmd(env, "accounts_active", "active [id]", "Show, enable, or disable an account", cobra.MaximumNArgs(1),
		func(c *cobra.Command, cl *gerrit.Client, a []string) (any, error) {
			enable, _ := c.Flags().GetBool("enable")
			disable, _ := c.Flags().GetBool("disable")
			if enable && disable {
				return nil, apperr.New(apperr.KindUsage, "--enable and --disable are mutually exclusive")
			}
			id := acctID(a)
			switch {
			case enable:
				if err := cl.SetAccountActive(c.Context(), id); err != nil {
					return nil, err
				}
				return accountAck{Action: "enabled", ID: id}, nil
			case disable:
				if err := cl.DeleteAccountActive(c.Context(), id); err != nil {
					return nil, err
				}
				return accountAck{Action: "disabled", ID: id}, nil
			default:
				return cl.GetAccountActive(c.Context(), id)
			}
		})
	active.Flags().Bool("enable", false, "Enable the account")
	active.Flags().Bool("disable", false, "Disable the account")

	externalIDs := acctCmd(env, "accounts_external_ids", "external-ids [id]", "List external identities", cobra.MaximumNArgs(1),
		func(c *cobra.Command, cl *gerrit.Client, a []string) (any, error) {
			return cl.GetExternalIDs(c.Context(), acctID(a))
		})

	httpPassword := acctCmd(env, "accounts_http_password", "http-password [id]", "Generate or delete the HTTP password", cobra.MaximumNArgs(1),
		func(c *cobra.Command, cl *gerrit.Client, a []string) (any, error) {
			gen, _ := c.Flags().GetBool("generate")
			del, _ := c.Flags().GetBool("delete")
			if gen == del {
				return nil, apperr.New(apperr.KindUsage, "Use exactly one of --generate or --delete")
			}
			id := acctID(a)
			if gen {
				return cl.GenerateHTTPPassword(c.Context(), id)
			}
			if err := cl.DeleteHTTPPassword(c.Context(), id); err != nil {
				return nil, err
			}
			return accountAck{Action: "deleted", ID: id, Target: "http password"}, nil
		})
	httpPassword.Flags().Bool("generate", false, "Generate a new HTTP password")
	httpPassword.Flags().Bool("delete", false, "Delete the HTTP password")

	index := acctCmd(env, "accounts_index", "index [id]", "Reindex an account", cobra.MaximumNArgs(1),
		func(c *cobra.Command, cl *gerrit.Client, a []string) (any, error) {
			id := acctID(a)
			if err := cl.IndexAccount(c.Context(), id); err != nil {
				return nil, err
			}
			return accountAck{Action: "indexed", ID: id}, nil
		})

	root.AddCommand(search, get, create, name, status, emails, sshKeys, gpgKeys, prefs, diffPrefs, editPrefs,
		watched, stars, capabilities, groups, active, externalIDs, httpPassword, index)
	return root
}

func attachGroupsAdminCmds(groupsCmd *cobra.Command, env *Env) {
	create := acctCmd(env, "groups_create", "create <name>", "Create a group", cobra.ExactArgs(1),
		func(c *cobra.Command, cl *gerrit.Client, a []string) (any, error) {
			desc, _ := c.Flags().GetString("description")
			owner, _ := c.Flags().GetString("owner")
			vis, _ := c.Flags().GetBool("visible-to-all")
			return cl.CreateGroup(c.Context(), a[0], gerrit.GroupInput{Description: desc, OwnerID: owner, VisibleToAll: vis})
		})
	create.Flags().String("description", "", "Group description")
	create.Flags().String("owner", "", "Owning group ID")
	create.Flags().Bool("visible-to-all", false, "Make the group visible to all registered users")

	rename := acctCmd(env, "groups_rename", "rename <group> <new-name>", "Rename a group", cobra.ExactArgs(2),
		func(c *cobra.Command, cl *gerrit.Client, a []string) (any, error) {
			return cl.RenameGroup(c.Context(), a[0], a[1])
		})

	description := acctCmd(env, "groups_description", "description <group> [desc]", "Show or set a group description", cobra.RangeArgs(1, 2),
		func(c *cobra.Command, cl *gerrit.Client, a []string) (any, error) {
			if len(a) == 2 {
				return cl.SetGroupDescription(c.Context(), a[0], a[1])
			}
			return cl.GetGroupDescription(c.Context(), a[0])
		})

	owner := acctCmd(env, "groups_owner", "owner <group> [owner]", "Show or set the owning group", cobra.RangeArgs(1, 2),
		func(c *cobra.Command, cl *gerrit.Client, a []string) (any, error) {
			if len(a) == 2 {
				return cl.SetGroupOwner(c.Context(), a[0], a[1])
			}
			return cl.GetGroupOwner(c.Context(), a[0])
		})

	options := acctCmd(env, "groups_options", "options <group>", "Show or set group options", cobra.ExactArgs(1),
		func(c *cobra.Command, cl *gerrit.Client, a []string) (any, error) {
			if c.Flags().Changed("visible-to-all") {
				vis, _ := c.Flags().GetBool("visible-to-all")
				return cl.SetGroupOptions(c.Context(), a[0], vis)
			}
			return cl.GetGroupOptions(c.Context(), a[0])
		})
	options.Flags().Bool("visible-to-all", false, "Make the group visible to all registered users")

	addMembers := acctCmd(env, "groups_add_members", "add-members <group> <user>...", "Add members to a group", cobra.MinimumNArgs(2),
		func(c *cobra.Command, cl *gerrit.Client, a []string) (any, error) {
			return cl.AddGroupMembers(c.Context(), a[0], a[1:])
		})

	removeMembers := acctCmd(env, "groups_remove_members", "remove-members <group> <user>...", "Remove members from a group", cobra.MinimumNArgs(2),
		func(c *cobra.Command, cl *gerrit.Client, a []string) (any, error) {
			if err := cl.RemoveGroupMembers(c.Context(), a[0], a[1:]); err != nil {
				return nil, err
			}
			return accountAck{Action: "removed", ID: a[0], Target: strings.Join(a[1:], ", ")}, nil
		})

	subgroups := acctCmd(env, "groups_subgroups", "subgroups <group>", "List subgroups", cobra.ExactArgs(1),
		func(c *cobra.Command, cl *gerrit.Client, a []string) (any, error) {
			return cl.ListIncludedGroups(c.Context(), a[0])
		})

	addSubgroups := acctCmd(env, "groups_add_subgroups", "add-subgroups <group> <subgroup>...", "Add subgroups to a group", cobra.MinimumNArgs(2),
		func(c *cobra.Command, cl *gerrit.Client, a []string) (any, error) {
			return cl.AddIncludedGroups(c.Context(), a[0], a[1:])
		})

	removeSubgroups := acctCmd(env, "groups_remove_subgroups", "remove-subgroups <group> <subgroup>...", "Remove subgroups from a group", cobra.MinimumNArgs(2),
		func(c *cobra.Command, cl *gerrit.Client, a []string) (any, error) {
			if err := cl.RemoveIncludedGroups(c.Context(), a[0], a[1:]); err != nil {
				return nil, err
			}
			return accountAck{Action: "removed", ID: a[0], Target: strings.Join(a[1:], ", ")}, nil
		})

	auditLog := acctCmd(env, "groups_audit_log", "audit-log <group>", "Show the group audit log", cobra.ExactArgs(1),
		func(c *cobra.Command, cl *gerrit.Client, a []string) (any, error) {
			return cl.GetGroupAuditLog(c.Context(), a[0])
		})

	index := acctCmd(env, "groups_index", "index <group>", "Reindex a group", cobra.ExactArgs(1),
		func(c *cobra.Command, cl *gerrit.Client, a []string) (any, error) {
			if err := cl.IndexGroup(c.Context(), a[0]); err != nil {
				return nil, err
			}
			return accountAck{Action: "indexed", ID: a[0]}, nil
		})

	groupsCmd.AddCommand(create, rename, description, owner, options, addMembers, removeMembers,
		subgroups, addSubgroups, removeSubgroups, auditLog, index)
}
