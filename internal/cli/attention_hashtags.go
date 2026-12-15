package cli

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/aaronshaf/ger/internal/apperr"
	"github.com/aaronshaf/ger/internal/gerrit"
	"github.com/aaronshaf/ger/internal/output"
)

func newAttentionCmd(env *Env) *cobra.Command {
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "attention [change-id]",
		Short: "List or manage users in a change's attention set",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			arg := ""
			if len(args) > 0 {
				arg = args[0]
			}
			changeID, err := env.resolveChangeID(cmd.Context(), arg)
			if err != nil {
				if errors.Is(err, context.Canceled) {
					return err
				}
				return apperr.New(apperr.KindUsage, "Change ID is required. Use an argument or run from a branch with an active change.")
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			entries, err := client.GetAttentionSet(cmd.Context(), changeID)
			if err != nil {
				return err
			}
			sorted := sortAttentionEntries(entries)
			return renderAttentionList(env, changeID, sorted, jsonOut, xmlOut)
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "attention_result")
	cmd.AddCommand(newAttentionAddCmd(env))
	cmd.AddCommand(newAttentionRemoveCmd(env))
	return cmd
}

type attentionRow struct {
	key     string
	account gerrit.AccountInfo
	reason  string
	updated string
}

func sortAttentionEntries(entries map[string]gerrit.AttentionSetEntry) []attentionRow {
	if len(entries) == 0 {
		return nil
	}
	keys := make([]string, 0, len(entries))
	for k := range entries {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	rows := make([]attentionRow, 0, len(keys))
	for _, k := range keys {
		ent := entries[k]
		rows = append(rows, attentionRow{
			key:     k,
			account: ent.Account,
			reason:  ent.Reason,
			updated: ent.LastUpdate,
		})
	}
	sort.SliceStable(rows, func(i, j int) bool {
		li := attentionSortLabel(rows[i])
		lj := attentionSortLabel(rows[j])
		if li != lj {
			return li < lj
		}
		return rows[i].key < rows[j].key
	})
	return rows
}

func attentionSortLabel(r attentionRow) string {
	if r.account.Name != "" {
		return r.account.Name
	}
	if r.account.Username != "" {
		return r.account.Username
	}
	if r.account.Email != "" {
		return r.account.Email
	}
	return r.key
}

func formatAttentionAccount(a gerrit.AccountInfo) string {
	if a.Name != "" && a.Email != "" {
		return fmt.Sprintf("%s <%s>", a.Name, a.Email)
	}
	return a.Label()
}

func renderAttentionList(env *Env, changeID string, rows []attentionRow, jsonOut, xmlOut bool) error {
	switch {
	case jsonOut:
		set := make([]map[string]any, 0, len(rows))
		for _, r := range rows {
			m := map[string]any{
				"account": formatAttentionAccount(r.account),
			}
			if r.reason != "" {
				m["reason"] = r.reason
			}
			if r.updated != "" {
				m["last_update"] = r.updated
			}
			set = append(set, m)
		}
		env.println(output.JSON(map[string]any{
			"status":        "success",
			"change_id":     changeID,
			"count":         len(rows),
			"attention_set": set,
		}))
	case xmlOut:
		env.println(output.XMLHeader)
		env.println("<attention_result>")
		env.println("  <status>success</status>")
		env.printf("  <change_id>%s</change_id>\n", output.EscapeXML(changeID))
		env.printf("  <count>%d</count>\n", len(rows))
		if len(rows) > 0 {
			env.println("  <attention_set>")
			for _, r := range rows {
				env.println("    <entry>")
				env.printf("      <account>%s</account>\n", output.CDATA(formatAttentionAccount(r.account)))
				if r.reason != "" {
					env.printf("      <reason>%s</reason>\n", output.CDATA(r.reason))
				}
				if r.updated != "" {
					env.printf("      <last_update>%s</last_update>\n", output.EscapeXML(r.updated))
				}
				env.println("    </entry>")
			}
			env.println("  </attention_set>")
		}
		env.println("</attention_result>")
	default:
		if len(rows) == 0 {
			env.println("Attention set is empty")
			return nil
		}
		s := env.outStyle()
		for i, r := range rows {
			if i > 0 {
				env.println("")
			}
			env.printf("%s\n", s.Bold(formatAttentionAccount(r.account)))
			if r.reason != "" {
				env.printf("  %s: %s\n", s.BoldCyan("Reason"), r.reason)
			}
			if r.updated != "" {
				env.printf("  %s: %s\n", s.BoldCyan("Updated"), output.TimeAgo(r.updated))
			}
		}
	}
	return nil
}

func newAttentionAddCmd(env *Env) *cobra.Command {
	var (
		changeFlag string
		reason     string
		notifyRaw  string
		jsonOut    bool
		xmlOut     bool
	)
	cmd := &cobra.Command{
		Use:   "add <user>",
		Short: "Add a user to a change's attention set",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runAttentionAddRemove(cmd, env, args[0], changeFlag, reason, notifyRaw, true, jsonOut, xmlOut)
		},
	}
	cmd.Flags().StringVarP(&changeFlag, "change", "c", "", "Change ID (auto-detected from HEAD when omitted)")
	cmd.Flags().StringVarP(&reason, "reason", "m", "", "Reason for adding the user")
	cmd.Flags().StringVar(&notifyRaw, "notify", "", "Notification level: none, owner, owner_reviewers, all")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "attention_result")
	return cmd
}

func newAttentionRemoveCmd(env *Env) *cobra.Command {
	var (
		changeFlag string
		reason     string
		notifyRaw  string
		jsonOut    bool
		xmlOut     bool
	)
	cmd := &cobra.Command{
		Use:   "remove <user>",
		Short: "Remove a user from a change's attention set",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runAttentionAddRemove(cmd, env, args[0], changeFlag, reason, notifyRaw, false, jsonOut, xmlOut)
		},
	}
	cmd.Flags().StringVarP(&changeFlag, "change", "c", "", "Change ID (auto-detected from HEAD when omitted)")
	cmd.Flags().StringVarP(&reason, "reason", "m", "", "Reason for removing the user")
	cmd.Flags().StringVar(&notifyRaw, "notify", "", "Notification level: none, owner, owner_reviewers, all")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "attention_result")
	return cmd
}

func runAttentionAddRemove(cmd *cobra.Command, env *Env, user, changeFlag, reason, notifyRaw string, add bool, jsonOut, xmlOut bool) error {
	if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
		return err
	}
	changeID, err := env.resolveChangeID(cmd.Context(), changeFlag)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return err
		}
		return apperr.New(apperr.KindUsage, "Change ID is required. Use -c <change-id> or run from a branch with an active change.")
	}
	notify, err := parseNotifyLevel(notifyRaw)
	if err != nil {
		return err
	}
	if reason == "" {
		if add {
			reason = "Added via ger CLI"
		} else {
			reason = "Removed via ger CLI"
		}
	}
	client, _, err := env.client()
	if err != nil {
		return err
	}

	action := "add"
	if !add {
		action = "remove"
	}

	switch {
	case add:
		_, err = client.AddToAttentionSet(cmd.Context(), changeID, gerrit.AttentionInput{
			User:   user,
			Reason: reason,
			Notify: notify,
		})
	default:
		acctID, resolveErr := resolveAttentionAccountID(cmd.Context(), client, changeID, user)
		if resolveErr != nil {
			return resolveErr
		}
		err = client.RemoveFromAttentionSet(cmd.Context(), changeID, acctID, gerrit.AttentionRemoveInput{
			Reason: reason,
			Notify: notify,
		})
	}
	if err != nil {
		return err
	}

	switch {
	case jsonOut:
		env.println(output.JSON(map[string]any{
			"status":    "success",
			"action":    action,
			"change_id": changeID,
			"user":      user,
		}))
	case xmlOut:
		env.println(output.XMLHeader)
		env.println("<attention_result>")
		env.println("  <status>success</status>")
		env.printf("  <action>%s</action>\n", output.EscapeXML(action))
		env.printf("  <change_id>%s</change_id>\n", output.EscapeXML(changeID))
		env.printf("  <user>%s</user>\n", output.CDATA(user))
		env.println("</attention_result>")
	default:
		verb := "Added"
		if !add {
			verb = "Removed"
		}
		env.printf("✓ %s %s on change %s\n", verb, user, changeID)
	}
	return nil
}

func resolveAttentionAccountID(ctx context.Context, client *gerrit.Client, changeID, user string) (string, error) {
	entries, err := client.GetAttentionSet(ctx, changeID)
	if err != nil {
		return "", err
	}
	user = strings.TrimSpace(user)
	for key, ent := range entries {
		acct := ent.Account
		if strings.EqualFold(key, user) ||
			strings.EqualFold(acct.Username, user) ||
			strings.EqualFold(acct.Email, user) ||
			strings.EqualFold(acct.Name, user) ||
			(acct.AccountID != 0 && strconv.Itoa(acct.AccountID) == user) {
			if acct.AccountID != 0 {
				return strconv.Itoa(acct.AccountID), nil
			}
			return key, nil
		}
	}
	return user, nil
}

func newHashtagsCmd(env *Env) *cobra.Command {
	var (
		addTags    []string
		removeTags []string
		jsonOut    bool
		xmlOut     bool
	)
	cmd := &cobra.Command{
		Use:   "hashtags [change-id]",
		Short: "List or update hashtags on a change",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			arg := ""
			if len(args) > 0 {
				arg = args[0]
			}
			changeID, err := env.resolveChangeID(cmd.Context(), arg)
			if err != nil {
				if errors.Is(err, context.Canceled) {
					return err
				}
				return apperr.New(apperr.KindUsage, "Change ID is required. Use an argument or run from a branch with an active change.")
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}

			var tags []string
			if len(addTags) == 0 && len(removeTags) == 0 {
				tags, err = client.GetHashtags(cmd.Context(), changeID)
			} else {
				tags, err = client.SetHashtags(cmd.Context(), changeID, gerrit.HashtagsInput{
					Add:    addTags,
					Remove: removeTags,
				})
			}
			if err != nil {
				return err
			}
			return renderHashtagsResult(env, changeID, tags, jsonOut, xmlOut)
		},
	}
	cmd.Flags().StringArrayVar(&addTags, "add", nil, "Hashtag(s) to add")
	cmd.Flags().StringArrayVar(&removeTags, "remove", nil, "Hashtag(s) to remove")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "hashtags_result")
	return cmd
}

func renderHashtagsResult(env *Env, changeID string, tags []string, jsonOut, xmlOut bool) error {
	if tags == nil {
		tags = []string{}
	}
	switch {
	case jsonOut:
		env.println(output.JSON(map[string]any{
			"status":    "success",
			"change_id": changeID,
			"hashtags":  tags,
		}))
	case xmlOut:
		env.println(output.XMLHeader)
		env.println("<hashtags_result>")
		env.println("  <status>success</status>")
		env.printf("  <change_id>%s</change_id>\n", output.EscapeXML(changeID))
		if len(tags) > 0 {
			env.println("  <hashtags>")
			for _, tag := range tags {
				env.printf("    <tag>%s</tag>\n", output.EscapeXML(tag))
			}
			env.println("  </hashtags>")
		}
		env.println("</hashtags_result>")
	default:
		if len(tags) == 0 {
			env.println("No hashtags set")
			return nil
		}
		for _, tag := range tags {
			env.println(tag)
		}
	}
	return nil
}
