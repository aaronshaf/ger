package cli

import (
	"sort"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/aaronshaf/ger/internal/apperr"
	"github.com/aaronshaf/ger/internal/gerrit"
	"github.com/aaronshaf/ger/internal/output"
)

func parseReviewLabels(cmd *cobra.Command, codeReview, verified int, rawLabels []string) (map[string]int, error) {
	labels := map[string]int{}
	if cmd.Flags().Changed("code-review") {
		labels["Code-Review"] = codeReview
	}
	if cmd.Flags().Changed("verified") {
		labels["Verified"] = verified
	}
	for _, spec := range rawLabels {
		name, valStr, ok := strings.Cut(spec, "=")
		if !ok {
			name, valStr, ok = strings.Cut(spec, ":")
		}
		if !ok || strings.TrimSpace(name) == "" {
			return nil, apperr.New(apperr.KindUsage, "Invalid --label %q: expected <name>=<value> or <name>:<value>", spec)
		}
		v, err := strconv.Atoi(strings.TrimSpace(valStr))
		if err != nil {
			return nil, apperr.New(apperr.KindUsage, "Invalid label value for %s: %s (must be an integer)", strings.TrimSpace(name), valStr)
		}
		labels[strings.TrimSpace(name)] = v
	}
	if len(labels) == 0 {
		return nil, nil
	}
	return labels, nil
}

var reviewDraftModes = map[string]string{
	"keep":        "KEEP",
	"publish":     "PUBLISH",
	"publish-all": draftsPublishAll,
	"delete":      "DELETE",
}

func parseReviewDrafts(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	mode, ok := reviewDraftModes[strings.ToLower(strings.TrimSpace(raw))]
	if !ok {
		return "", apperr.New(apperr.KindUsage, "invalid --drafts %q (must be keep, publish, publish-all, or delete)", raw)
	}
	return mode, nil
}

func attentionInputs(users []string, reason string) ([]gerrit.AttentionInput, error) {
	out := make([]gerrit.AttentionInput, 0, len(users))
	for _, u := range users {
		u = strings.TrimSpace(u)
		if u == "" {
			return nil, apperr.New(apperr.KindUsage, "attention set user cannot be empty")
		}
		out = append(out, gerrit.AttentionInput{User: u, Reason: reason})
	}
	return out, nil
}

type reviewExtras struct {
	drafts               string
	omitDuplicates       bool
	addAttention         []gerrit.AttentionInput
	removeAttention      []gerrit.AttentionInput
	ignoreAttentionRules bool
}

func (x reviewExtras) touchesDrafts() bool {
	return x.drafts == "PUBLISH" || x.drafts == draftsPublishAll || x.drafts == "DELETE"
}

func (x reviewExtras) hasAction() bool {
	return x.touchesDrafts() || len(x.addAttention) > 0 || len(x.removeAttention) > 0
}

func (x reviewExtras) applyToAll(r *gerrit.ReviewInput) {
	r.OmitDuplicateComments = x.omitDuplicates
	r.IgnoreAutomaticAttentionSetRules = x.ignoreAttentionRules
	if x.drafts == "KEEP" {
		r.Drafts = "KEEP"
	}
}

func (x reviewExtras) applyToCurrent(r *gerrit.ReviewInput) {
	if x.drafts != "" {
		r.Drafts = x.drafts
	}
	r.AddToAttentionSet = x.addAttention
	r.RemoveFromAttentionSet = x.removeAttention
	r.IgnoreAutomaticAttentionSetRules = x.ignoreAttentionRules
}

func newReviewCmd(env *Env) *cobra.Command {
	var (
		message              string
		codeReview           int
		verified             int
		rawLabels            []string
		batch                bool
		notifyRaw            string
		ready                bool
		wip                  bool
		tag                  string
		draftsRaw            string
		omitDuplicates       bool
		addAttention         []string
		removeAttention      []string
		ignoreAttentionRules bool
		jsonOut              bool
		xmlOut               bool
	)

	cmd := &cobra.Command{
		Use:   "review [change-id]",
		Short: "Submit an atomic review with votes, message, state, and batch comments",
		Long: `Post an atomic Gerrit review combining votes, overall message, ready/WIP
state transitions, notification control, and optional batch inline comments/replies.

When --batch is provided, batch comments JSON is read from stdin, validated
pre-flight, and coalesced with votes/message/flags on the current patchset
(posting older-patchset replies first and votes/ready/wip to "current" if no
batch comment targets the current patchset).

--drafts publish, publish-all, or delete, and --add-attention/--remove-attention,
are attached to the current-patchset review. --omit-duplicates, --drafts keep, and
--ignore-attention-rules apply to every review.

Auto-detects Change-Id from HEAD commit when change-id is omitted.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			if ready && wip {
				return apperr.New(apperr.KindUsage, "--ready and --wip are mutually exclusive")
			}
			notify, err := parseNotifyLevel(notifyRaw)
			if err != nil {
				return err
			}
			labels, err := parseReviewLabels(cmd, codeReview, verified, rawLabels)
			if err != nil {
				return err
			}
			drafts, err := parseReviewDrafts(draftsRaw)
			if err != nil {
				return err
			}
			addInputs, err := attentionInputs(addAttention, "Added via ger review")
			if err != nil {
				return err
			}
			removeInputs, err := attentionInputs(removeAttention, "Removed via ger review")
			if err != nil {
				return err
			}
			extras := reviewExtras{
				drafts:               drafts,
				omitDuplicates:       omitDuplicates,
				addAttention:         addInputs,
				removeAttention:      removeInputs,
				ignoreAttentionRules: ignoreAttentionRules,
			}

			msg := strings.TrimSpace(message)
			if !batch && msg == "" {
				piped, ok, readErr := env.readPipedStdin(cmd.Context())
				if readErr != nil {
					return readErr
				}
				if ok {
					msg = strings.TrimSpace(piped)
				}
			}

			if !batch && msg == "" && len(labels) == 0 && !ready && !wip && !extras.hasAction() {
				return apperr.New(apperr.KindUsage, "At least one action is required (use -m/--message, --code-review, --verified, --label, --batch, --ready, --wip, --drafts publish|publish-all|delete, or --add-attention/--remove-attention)")
			}

			arg := ""
			if len(args) > 0 {
				arg = args[0]
			}
			changeID, err := env.resolveChangeID(cmd.Context(), arg)
			if err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			change, err := client.GetChange(cmd.Context(), changeID)
			if err != nil {
				return apperr.WrapPreserve(apperr.KindNetwork, err, "Failed to get change: %v", err)
			}

			var postedComments []gerrit.ResolvedBatchComment
			if batch {
				raw, _, err := env.readPipedStdin(cmd.Context())
				if err != nil {
					return err
				}
				entries, topMsg, err := parseBatchPayload(raw)
				if err != nil {
					return err
				}
				if strings.TrimSpace(topMsg) != "" {
					msg = strings.TrimSpace(topMsg)
				}

				needsLookup := false
				for _, e := range entries {
					if strings.TrimSpace(e.InReplyTo) != "" {
						needsLookup = true
						break
					}
				}
				var parentIndex map[string]gerrit.CommentInfo
				if needsLookup {
					allComments, err := client.GetAllComments(cmd.Context(), changeID)
					if err != nil {
						return apperr.WrapPreserve(apperr.KindNetwork, err, "Failed to fetch comments for batch reply resolution: %v", err)
					}
					parentIndex = gerrit.IndexCommentsByID(allComments)
				}

				currentPS := change.CurrentPatchSetNumber()
				batches, err := gerrit.ResolveBatchEntries(entries, parentIndex, "", currentPS)
				if err != nil {
					return err
				}

				currentRev := "current"
				if currentPS > 0 {
					currentRev = strconv.Itoa(currentPS)
				}
				curIdx := -1
				for i := range batches {
					if notify != "" {
						batches[i].Review.Notify = notify
					}
					if tag != "" {
						batches[i].Review.Tag = tag
					}
					if batches[i].Revision == currentRev || batches[i].Revision == "current" {
						curIdx = i
					}
				}

				if curIdx >= 0 {
					batches[curIdx].Review.Message = msg
					batches[curIdx].Review.Labels = labels
					batches[curIdx].Review.Ready = ready
					batches[curIdx].Review.WorkInProgress = wip
					extras.applyToCurrent(&batches[curIdx].Review)
				} else if msg != "" || len(labels) > 0 || ready || wip || extras.hasAction() {
					review := gerrit.ReviewInput{
						Message:        msg,
						Labels:         labels,
						Notify:         notify,
						Ready:          ready,
						WorkInProgress: wip,
						Tag:            tag,
					}
					extras.applyToCurrent(&review)
					batches = append(batches, gerrit.RevisionBatch{
						Revision: "current",
						PatchSet: currentPS,
						Review:   review,
					})
				}

				for i := range batches {
					extras.applyToAll(&batches[i].Review)
				}
				for _, b := range batches {
					if err := client.PostReviewToRevision(cmd.Context(), changeID, b.Revision, b.Review); err != nil {
						detail := ""
						if desc := gerrit.DescribeBatchError(b.Review); desc != "" {
							detail = "\nTried to post: " + desc
						}
						if len(postedComments) > 0 {
							detail += "\nNote: " + strconv.Itoa(len(postedComments)) + " earlier-patchset comment(s) were already posted"
						}
						return apperr.WrapPreserve(
							apperr.KindNetwork,
							err,
							"Failed to post review (revision %s): %v%s",
							b.Revision,
							err,
							detail,
						)
					}
					postedComments = append(postedComments, b.Entries...)
				}
			} else {
				review := gerrit.ReviewInput{
					Message:        msg,
					Tag:            tag,
					Labels:         labels,
					Notify:         notify,
					Ready:          ready,
					WorkInProgress: wip,
				}
				extras.applyToAll(&review)
				extras.applyToCurrent(&review)
				if err := client.PostReview(cmd.Context(), changeID, review); err != nil {
					return apperr.WrapPreserve(apperr.KindNetwork, err, "Failed to post review: %v", err)
				}
			}

			renderReviewOutput(env, change, changeID, msg, labels, len(postedComments), ready, wip, notify, tag, jsonOut, xmlOut)
			return nil
		},
	}

	cmd.Flags().StringVarP(&message, "message", "m", "", "Review message")
	cmd.Flags().IntVar(&codeReview, "code-review", 0, "Code-Review vote (-2 to +2)")
	cmd.Flags().IntVar(&verified, "verified", 0, "Verified vote (-1 to +1)")
	cmd.Flags().StringArrayVar(&rawLabels, "label", nil, "Label vote: --label Name=Value, --label Name:Value, or --label Name Value (repeatable)")
	cmd.Flags().BoolVar(&batch, "batch", false, "Read batch comments JSON from stdin")
	cmd.Flags().StringVar(&notifyRaw, "notify", "", "Notification level: none, owner, owner_reviewers, all")
	cmd.Flags().BoolVar(&ready, "ready", false, "Mark WIP change as ready for review")
	cmd.Flags().BoolVar(&wip, "wip", false, "Mark change as work-in-progress")
	cmd.Flags().StringVar(&tag, "tag", "", "Tag to attach to the review")
	cmd.Flags().StringVar(&draftsRaw, "drafts", "", "Draft handling: keep, publish, publish-all (all patchsets), or delete")
	cmd.Flags().BoolVar(&omitDuplicates, "omit-duplicates", false, "Omit comments identical to already-published ones")
	cmd.Flags().StringArrayVar(&addAttention, "add-attention", nil, "Add a user to the attention set (repeatable)")
	cmd.Flags().StringArrayVar(&removeAttention, "remove-attention", nil, "Remove a user from the attention set (repeatable)")
	cmd.Flags().BoolVar(&ignoreAttentionRules, "ignore-attention-rules", false, "Skip automatic attention set rules for this review")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "review_result")
	return cmd
}

func renderReviewOutput(
	env *Env,
	ch *gerrit.ChangeInfo,
	changeID string,
	msg string,
	labels map[string]int,
	commentCount int,
	ready, wip bool,
	notify, tag string,
	jsonOut, xmlOut bool,
) {
	labelNames := make([]string, 0, len(labels))
	for k := range labels {
		labelNames = append(labelNames, k)
	}
	sort.Strings(labelNames)

	switch {
	case jsonOut:
		res := map[string]any{
			"status":        "success",
			"change_id":     changeID,
			"change_number": ch.Number,
			"subject":       ch.Subject,
			"comment_count": commentCount,
		}
		if len(labels) > 0 {
			res["labels"] = labels
		}
		if msg != "" {
			res["message"] = msg
		}
		if ready {
			res["ready"] = true
		}
		if wip {
			res["wip"] = true
		}
		if notify != "" {
			res["notify"] = notify
		}
		if tag != "" {
			res["tag"] = tag
		}
		env.println(output.JSON(res))
	case xmlOut:
		env.println(output.XMLHeader)
		env.println("<review_result>")
		env.println("  <status>success</status>")
		env.printf("  <change_id>%s</change_id>\n", output.EscapeXML(changeID))
		env.printf("  <change_number>%d</change_number>\n", ch.Number)
		env.printf("  <subject>%s</subject>\n", output.CDATA(ch.Subject))
		env.printf("  <comment_count>%d</comment_count>\n", commentCount)
		if len(labelNames) > 0 {
			env.println("  <labels>")
			for _, k := range labelNames {
				env.printf(`    <label name="%s">%d</label>`+"\n", output.EscapeXML(k), labels[k])
			}
			env.println("  </labels>")
		}
		if msg != "" {
			env.printf("  <message>%s</message>\n", output.CDATA(msg))
		}
		if ready {
			env.println("  <ready>true</ready>")
		}
		if wip {
			env.println("  <wip>true</wip>")
		}
		if notify != "" {
			env.printf("  <notify>%s</notify>\n", output.EscapeXML(notify))
		}
		if tag != "" {
			env.printf("  <tag>%s</tag>\n", output.CDATA(tag))
		}
		env.println("</review_result>")
	default:
		env.printf("✓ Review posted on change %d: %s\n", ch.Number, ch.Subject)
		if len(labelNames) > 0 {
			parts := make([]string, 0, len(labelNames))
			for _, k := range labelNames {
				v := labels[k]
				sign := ""
				if v >= 0 {
					sign = "+"
				}
				parts = append(parts, k+" "+sign+strconv.Itoa(v))
			}
			env.printf("  Labels: %s\n", strings.Join(parts, ", "))
		}
		if commentCount > 0 {
			env.printf("  Comments: %d posted\n", commentCount)
		}
		if ready {
			env.println("  State: ready")
		} else if wip {
			env.println("  State: wip")
		}
		if notify != "" {
			env.printf("  Notify: %s\n", notify)
		}
		if tag != "" {
			env.printf("  Tag: %s\n", tag)
		}
		if msg != "" {
			env.printf("  Message: %s\n", msg)
		}
	}
}
