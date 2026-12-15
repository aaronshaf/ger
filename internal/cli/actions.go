package cli

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/aaronshaf/ger/internal/apperr"
	"github.com/aaronshaf/ger/internal/gerrit"
	"github.com/aaronshaf/ger/internal/output"
)

func actionChangeID(env *Env, cmd *cobra.Command, args []string) (string, error) {
	arg := ""
	if len(args) != 0 {
		arg = args[0]
	}
	return env.resolveChangeID(cmd.Context(), arg)
}

func actionURL(host string, ch *gerrit.ChangeInfo) string {
	return fmt.Sprintf("%s/c/%s/+/%d", host, ch.Project, ch.Number)
}

func newRevertCmd(env *Env) *cobra.Command {
	var message, topic, notifyRaw string
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{Use: "revert [change-id]", Short: "Revert a change on the server", Args: cobra.MaximumNArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
			return err
		}
		notify, err := parseNotifyLevel(notifyRaw)
		if err != nil {
			return err
		}
		id, err := actionChangeID(env, cmd, args)
		if err != nil {
			return err
		}
		client, cfg, err := env.client()
		if err != nil {
			return err
		}
		rev, err := client.RevertChange(cmd.Context(), id, gerrit.RevertInput{Message: message, Topic: topic, Notify: notify})
		if err != nil {
			return err
		}
		url := actionURL(cfg.NormalizedHost(), rev)
		res := map[string]any{"status": "success", "change_id": id, "revert_number": rev.Number, "revert_change_id": rev.ChangeID, "subject": rev.Subject, "branch": rev.Branch, "url": url}
		switch {
		case jsonOut:
			env.println(output.JSON(res))
		case xmlOut:
			env.println(output.XMLHeader)
			env.println("<revert_result>")
			env.println("  <status>success</status>")
			env.printf("  <change_id>%s</change_id>\n", output.EscapeXML(id))
			env.printf("  <revert_number>%d</revert_number>\n", rev.Number)
			env.printf("  <revert_change_id>%s</revert_change_id>\n", output.EscapeXML(rev.ChangeID))
			env.printf("  <subject>%s</subject>\n", output.CDATA(rev.Subject))
			env.printf("  <branch>%s</branch>\n", output.EscapeXML(rev.Branch))
			env.printf("  <url>%s</url>\n", output.EscapeXML(url))
			env.println("</revert_result>")
		default:
			env.printf("✓ Reverted change %s -> new change %d: %s\n%s\n", id, rev.Number, rev.Subject, url)
		}
		return nil
	}}
	cmd.Flags().StringVarP(&message, "message", "m", "", "Revert message")
	cmd.Flags().StringVar(&topic, "topic", "", "Topic for the revert change")
	cmd.Flags().StringVar(&notifyRaw, "notify", "", "Notification level")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output")
	setXMLTag(cmd, "revert_result")
	return cmd
}

func newMoveCmd(env *Env) *cobra.Command {
	var branch, message string
	var keepVotes, jsonOut, xmlOut bool
	cmd := &cobra.Command{Use: "move [change-id]", Short: "Move a change to another branch", Args: cobra.MaximumNArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
			return err
		}
		if strings.TrimSpace(branch) == "" {
			return apperr.New(apperr.KindUsage, "--branch is required")
		}
		id, err := actionChangeID(env, cmd, args)
		if err != nil {
			return err
		}
		client, _, err := env.client()
		if err != nil {
			return err
		}
		ch, err := client.MoveChange(cmd.Context(), id, gerrit.MoveInput{DestinationBranch: branch, Message: message, KeepAllVotes: keepVotes})
		if err != nil {
			return err
		}
		return renderActionChange(env, "move_result", ch, jsonOut, xmlOut)
	}}
	cmd.Flags().StringVarP(&branch, "branch", "b", "", "Destination branch")
	cmd.Flags().StringVarP(&message, "message", "m", "", "Move message")
	cmd.Flags().BoolVar(&keepVotes, "keep-votes", false, "Keep all votes")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output")
	setXMLTag(cmd, "move_result")
	return cmd
}

func newCherryPickCmd(env *Env) *cobra.Command {
	var branch, message, base, notifyRaw string
	var patchset int
	var keepReviewers, allowConflicts, jsonOut, xmlOut bool
	cmd := &cobra.Command{Use: "cherry-pick [change-id]", Short: "Cherry-pick a change on the server", Args: cobra.MaximumNArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
			return err
		}
		if strings.TrimSpace(branch) == "" {
			return apperr.New(apperr.KindUsage, "--branch is required")
		}
		if cmd.Flags().Changed("patchset") && patchset <= 0 {
			return apperr.New(apperr.KindUsage, "--patchset must be a positive integer")
		}
		notify, err := parseNotifyLevel(notifyRaw)
		if err != nil {
			return err
		}
		id, err := actionChangeID(env, cmd, args)
		if err != nil {
			return err
		}
		client, cfg, err := env.client()
		if err != nil {
			return err
		}
		rev := "current"
		if patchset > 0 {
			rev = strconv.Itoa(patchset)
		}
		ch, err := client.CherryPickRevision(cmd.Context(), id, rev, gerrit.CherryPickInput{Message: message, Destination: branch, Base: base, KeepReviewers: keepReviewers, AllowConflicts: allowConflicts, Notify: notify})
		if err != nil {
			return err
		}
		url := actionURL(cfg.NormalizedHost(), ch)
		return renderCherryPick(env, ch, url, jsonOut, xmlOut)
	}}
	cmd.Flags().StringVarP(&branch, "branch", "b", "", "Destination branch")
	cmd.Flags().StringVarP(&message, "message", "m", "", "Cherry-pick message")
	cmd.Flags().IntVar(&patchset, "patchset", 0, "Patchset to cherry-pick")
	cmd.Flags().StringVar(&base, "base", "", "Base commit SHA")
	cmd.Flags().BoolVar(&keepReviewers, "keep-reviewers", false, "Keep reviewers")
	cmd.Flags().BoolVar(&allowConflicts, "allow-conflicts", false, "Allow conflicts")
	cmd.Flags().StringVar(&notifyRaw, "notify", "", "Notification level")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output")
	setXMLTag(cmd, "cherry_pick_result")
	return cmd
}

func newPrivateCmd(env *Env) *cobra.Command {
	var message string
	var remove, jsonOut, xmlOut bool
	cmd := &cobra.Command{Use: "private [change-id]", Short: "Mark a change private or public", Args: cobra.MaximumNArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
			return err
		}
		id, err := actionChangeID(env, cmd, args)
		if err != nil {
			return err
		}
		client, _, err := env.client()
		if err != nil {
			return err
		}
		if remove {
			err = client.UnsetPrivate(cmd.Context(), id, message)
		} else {
			err = client.SetPrivate(cmd.Context(), id, message)
		}
		if err != nil {
			return err
		}
		priv := !remove
		switch {
		case jsonOut:
			res := map[string]any{"status": "success", "change_id": id, "private": priv}
			if message != "" {
				res["message"] = message
			}
			env.println(output.JSON(res))
		case xmlOut:
			env.println(output.XMLHeader)
			env.println("<private_result>")
			env.println("  <status>success</status>")
			env.printf("  <change_id>%s</change_id>\n", output.EscapeXML(id))
			env.printf("  <private>%t</private>\n", priv)
			if message != "" {
				env.printf("  <message>%s</message>\n", output.CDATA(message))
			}
			env.println("</private_result>")
		default:
			if priv {
				env.printf("✓ Marked change %s private\n", id)
			} else {
				env.printf("✓ Made change %s public\n", id)
			}
			if message != "" {
				env.printf("  Message: %s\n", message)
			}
		}
		return nil
	}}
	cmd.Flags().BoolVar(&remove, "remove", false, "Make the change public")
	cmd.Flags().StringVarP(&message, "message", "m", "", "Message to include")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output")
	setXMLTag(cmd, "private_result")
	return cmd
}

func renderActionChange(env *Env, tag string, ch *gerrit.ChangeInfo, jsonOut, xmlOut bool) error {
	res := map[string]any{"status": "success", "change_number": ch.Number, "subject": ch.Subject, "branch": ch.Branch}
	switch {
	case jsonOut:
		env.println(output.JSON(res))
	case xmlOut:
		env.println(output.XMLHeader)
		env.printf("<%s>\n  <status>success</status>\n  <change_number>%d</change_number>\n  <subject>%s</subject>\n  <branch>%s</branch>\n</%s>\n", tag, ch.Number, output.CDATA(ch.Subject), output.EscapeXML(ch.Branch), tag)
	default:
		env.printf("✓ Updated change %d: %s (branch %s)\n", ch.Number, ch.Subject, ch.Branch)
	}
	return nil
}

func renderCherryPick(env *Env, ch *gerrit.ChangeInfo, url string, jsonOut, xmlOut bool) error {
	res := map[string]any{"status": "success", "change_number": ch.Number, "change_id": ch.ChangeID, "branch": ch.Branch, "subject": ch.Subject, "url": url}
	switch {
	case jsonOut:
		env.println(output.JSON(res))
	case xmlOut:
		env.println(output.XMLHeader)
		env.println("<cherry_pick_result>")
		env.println("  <status>success</status>")
		env.printf("  <change_number>%d</change_number>\n  <change_id>%s</change_id>\n  <branch>%s</branch>\n  <subject>%s</subject>\n  <url>%s</url>\n", ch.Number, output.EscapeXML(ch.ChangeID), output.EscapeXML(ch.Branch), output.CDATA(ch.Subject), output.EscapeXML(url))
		env.println("</cherry_pick_result>")
	default:
		env.printf("✓ Cherry-picked change %d: %s (branch %s)\n%s\n", ch.Number, ch.Subject, ch.Branch, url)
	}
	return nil
}
