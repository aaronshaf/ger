package cli

import (
	"context"
	"fmt"
	"strconv"
	"sync"

	"github.com/spf13/cobra"

	"github.com/aaronshaf/ger/internal/apperr"
	"github.com/aaronshaf/ger/internal/gerrit"
	"github.com/aaronshaf/ger/internal/output"
)

func commentTargetLine(c gerrit.CommentInfo) int {
	if c.Line > 0 {
		return c.Line
	}
	if c.Range != nil && c.Range.StartLine > 0 {
		return c.Range.StartLine
	}
	return 0
}

// fetchCommentsWithContext fetches diff context concurrently for comments that
// have a non-magic path and a positive line number (or range start line),
// deduplicating diffs per (revision, path).
func fetchCommentsWithContext(ctx context.Context, client *gerrit.Client, changeID string, comments []gerrit.CommentInfo) []output.CommentWithContext {
	return fetchCommentsWithContextAt(ctx, client, changeID, comments, "")
}

func fetchCommentsWithContextAt(ctx context.Context, client *gerrit.Client, changeID string, comments []gerrit.CommentInfo, forcedRev string) []output.CommentWithContext {
	type diffKey struct {
		rev  string
		path string
	}
	revFor := func(c gerrit.CommentInfo) string {
		if forcedRev != "" {
			return forcedRev
		}
		if c.PatchSet > 0 {
			return strconv.Itoa(c.PatchSet)
		}
		return "current"
	}

	needed := make(map[diffKey]struct{})
	for _, c := range comments {
		if commentTargetLine(c) <= 0 || c.Path == "" || gerrit.IsMagicFile(c.Path) {
			continue
		}
		needed[diffKey{rev: revFor(c), path: c.Path}] = struct{}{}
	}

	diffs := make(map[diffKey]*gerrit.FileDiffContent, len(needed))
	if len(needed) > 0 {
		var mu sync.Mutex
		var wg sync.WaitGroup
		sem := make(chan struct{}, 8)
		for key := range needed {
			wg.Add(1)
			go func(k diffKey) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				d, err := client.GetFileDiff(ctx, changeID, k.path, k.rev, "")
				if err != nil {
					return
				}
				mu.Lock()
				diffs[k] = d
				mu.Unlock()
			}(key)
		}
		wg.Wait()
	}

	res := make([]output.CommentWithContext, len(comments))
	for i, c := range comments {
		var diffCtx *gerrit.DiffContext
		targetLine := commentTargetLine(c)
		if targetLine > 0 && c.Path != "" && !gerrit.IsMagicFile(c.Path) {
			if d, ok := diffs[diffKey{rev: revFor(c), path: c.Path}]; ok {
				diffCtx = gerrit.ExtractDiffContext(d, targetLine, c.Side, 2)
			}
		}
		res[i] = output.CommentWithContext{Comment: c, Context: diffCtx}
	}
	return res
}

func robotCommentsToComments(byPath map[string][]gerrit.RobotCommentInfo) []gerrit.CommentInfo {
	var out []gerrit.CommentInfo
	for rawPath, list := range byPath {
		for _, rc := range list {
			c := rc.CommentInfo
			c.Path = rawPath
			if c.Author == nil {
				name := rc.RobotID
				if name == "" {
					name = "Robot"
				}
				c.Author = &gerrit.AccountInfo{Name: name}
			}
			if c.Tag == "" && rc.RobotID != "" {
				c.Tag = rc.RobotID
			}
			out = append(out, c)
		}
	}
	return out
}

func commentJSONEntry(item output.CommentWithContext) map[string]any {
	c := item.Comment
	entry := map[string]any{
		"id":      c.ID,
		"message": c.Message,
	}
	if c.Path != "" {
		entry["path"] = c.Path
	}
	if c.PatchSet > 0 {
		entry["patch_set"] = c.PatchSet
	}
	if c.Side != "" {
		entry["side"] = c.Side
	}
	if c.Line > 0 {
		entry["line"] = c.Line
	}
	if c.Range != nil {
		entry["range"] = c.Range
	}
	if c.Author != nil {
		author := map[string]any{}
		if c.Author.Name != "" {
			author["name"] = c.Author.Name
		}
		if c.Author.Email != "" {
			author["email"] = c.Author.Email
		}
		if c.Author.AccountID != 0 {
			author["account_id"] = c.Author.AccountID
		}
		if len(author) > 0 {
			entry["author"] = author
		}
	}
	if c.Updated != "" {
		entry["updated"] = c.Updated
	}
	if c.Unresolved != nil {
		entry["unresolved"] = *c.Unresolved
	}
	if c.InReplyTo != "" {
		entry["in_reply_to"] = c.InReplyTo
	}
	if c.Tag != "" {
		entry["tag"] = c.Tag
	}
	if item.Context.HasContent() {
		entry["diff_context"] = item.Context
	}
	return entry
}

func newCommentsCmd(env *Env) *cobra.Command {
	var (
		jsonOut    bool
		xmlOut     bool
		unresolved bool
		patchset   int
		current    bool
		robot      bool
		ported     bool
		noContext  bool
	)
	cmd := &cobra.Command{
		Use:   "comments [change-id]",
		Short: "Show comments on a change across all patchsets with diff context",
		Long: `Show inline comments on a change across all patchsets by default.

Supports thread-aware --unresolved filtering (walks in_reply_to chains across
patchsets so a thread is unresolved iff the latest comment in that chain has
unresolved: true), plus --patchset <n> and --current filters.

With --ported, shows comments Gerrit ported onto --patchset <n> (or the current
patchset when --patchset is omitted). Ported line numbers refer to that patchset.

Auto-detects Change-Id from HEAD commit when change-id is omitted.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			if patchset > 0 && current {
				return apperr.New(apperr.KindUsage, "--patchset and --current are mutually exclusive")
			}
			if cmd.Flags().Changed("patchset") && patchset <= 0 {
				return apperr.New(apperr.KindUsage, "--patchset must be a positive integer")
			}
			if ported && robot {
				return apperr.New(apperr.KindUsage, "--ported and --robot cannot be combined: robot comments are not ported")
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

			portedRev := "current"
			if patchset > 0 {
				portedRev = strconv.Itoa(patchset)
			}

			var byPath map[string][]gerrit.CommentInfo
			if ported {
				byPath, err = client.GetPortedComments(cmd.Context(), changeID, portedRev)
			} else {
				// Fetch all comments across all patchsets by default.
				byPath, err = client.GetAllComments(cmd.Context(), changeID)
			}
			if err != nil {
				return err
			}
			comments := gerrit.FlattenComments(byPath)

			if robot {
				robotByPath, robotErr := client.GetRobotComments(cmd.Context(), changeID)
				if robotErr != nil {
					return robotErr
				}
				comments = append(comments, robotCommentsToComments(robotByPath)...)
				gerrit.SortCommentsByLocation(comments)
			}

			// Compute cross-patchset thread resolution state before filtering so
			// filtered views (e.g. --patchset/--current) do not mislabel resolved roots.
			threads := gerrit.BuildCommentThreads(comments)
			threadUnresolved := make(map[string]bool, len(comments))
			var unresolvedComments []gerrit.CommentInfo
			for _, t := range threads {
				for _, tc := range t.Comments {
					if tc.ID != "" {
						threadUnresolved[tc.ID] = t.Unresolved
					}
				}
				if t.Unresolved {
					unresolvedComments = append(unresolvedComments, t.Comments...)
				}
			}

			// Thread-aware unresolved filtering walks in_reply_to across ALL patchsets.
			if unresolved {
				gerrit.SortCommentsByLocation(unresolvedComments)
				comments = unresolvedComments
			}

			if !ported && current {
				ch, chErr := client.GetChange(cmd.Context(), changeID)
				if chErr != nil {
					return chErr
				}
				currentPS := ch.CurrentPatchSetNumber()
				if currentPS > 0 {
					comments = gerrit.FilterCommentsByPatchSet(comments, currentPS)
				} else {
					// Fallback only when server response did not include current revision number.
					maxPS := 0
					for _, c := range comments {
						if c.PatchSet > maxPS {
							maxPS = c.PatchSet
						}
					}
					if maxPS > 0 {
						comments = gerrit.FilterCommentsByPatchSet(comments, maxPS)
					}
				}
			} else if !ported && patchset > 0 {
				comments = gerrit.FilterCommentsByPatchSet(comments, patchset)
			}

			forcedRev := ""
			if ported {
				forcedRev = portedRev
			}
			var withCtx []output.CommentWithContext
			if noContext {
				withCtx = make([]output.CommentWithContext, len(comments))
				for i, c := range comments {
					withCtx[i] = output.CommentWithContext{Comment: c}
				}
			} else {
				withCtx = fetchCommentsWithContextAt(cmd.Context(), client, changeID, comments, forcedRev)
			}
			for i := range withCtx {
				if id := withCtx[i].Comment.ID; id != "" {
					if u, ok := threadUnresolved[id]; ok {
						withCtx[i].ThreadUnresolved = gerrit.BoolPtr(u)
					}
				}
			}

			switch {
			case jsonOut:
				items := make([]map[string]any, 0, len(withCtx))
				for _, item := range withCtx {
					items = append(items, commentJSONEntry(item))
				}
				env.println(output.JSON(map[string]any{
					"status":        "success",
					"change_id":     changeID,
					"comment_count": len(items),
					"comments":      items,
				}))
			case xmlOut:
				env.println(output.FormatCommentsXML(changeID, withCtx))
			default:
				if len(withCtx) == 0 && unresolved {
					env.println("No unresolved comments found on this change")
				} else if len(withCtx) == 0 && patchset > 0 {
					env.println(fmt.Sprintf("No comments found on patchset %d", patchset))
				} else {
					env.println(output.FormatCommentsPretty(env.outStyle(), withCtx))
				}
			}
			return nil
		},
	}

	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	cmd.Flags().BoolVar(&unresolved, "unresolved", false, "Show only unresolved comment threads (thread-aware across patchsets)")
	cmd.Flags().BoolVar(&unresolved, "unresolved-only", false, "Alias for --unresolved")
	_ = cmd.Flags().MarkHidden("unresolved-only")
	cmd.Flags().IntVar(&patchset, "patchset", 0, "Filter comments to a specific patchset number")
	cmd.Flags().BoolVar(&current, "current", false, "Show only comments on the current patchset")
	cmd.Flags().BoolVar(&robot, "robot", false, "Include robot/CI comments")
	cmd.Flags().BoolVar(&ported, "ported", false, "Fetch comments ported to the target revision via Gerrit's ported_comments API")
	cmd.Flags().BoolVar(&noContext, "no-context", false, "Skip per-file diff context fetches (lightweight polling)")
	setXMLTag(cmd, "comments_result")
	return cmd
}
