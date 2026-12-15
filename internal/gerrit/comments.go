package gerrit

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/aaronshaf/ger/internal/apperr"
)

// FlattenComments flattens a Gerrit comments map (path -> []CommentInfo),
// populating CommentInfo.Path with the exact raw Gerrit path key (preserving
// /COMMIT_MSG, /PATCHSET_LEVEL, etc.).
func FlattenComments(byPath map[string][]CommentInfo) []CommentInfo {
	var all []CommentInfo
	for rawPath, list := range byPath {
		for _, c := range list {
			c.Path = rawPath
			all = append(all, c)
		}
	}
	SortCommentsByLocation(all)
	return all
}

// SortCommentsByLocation sorts comments deterministically by path, line,
// patch_set, updated timestamp, and ID.
func SortCommentsByLocation(comments []CommentInfo) {
	sort.SliceStable(comments, func(i, j int) bool {
		a, b := comments[i], comments[j]
		if a.Path != b.Path {
			return a.Path < b.Path
		}
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		if a.PatchSet != b.PatchSet {
			return a.PatchSet < b.PatchSet
		}
		if a.Updated != b.Updated {
			return a.Updated < b.Updated
		}
		return a.ID < b.ID
	})
}

// IndexCommentsByID returns a lookup map from comment ID to CommentInfo (with
// raw Gerrit Path populated from the map key).
func IndexCommentsByID(byPath map[string][]CommentInfo) map[string]CommentInfo {
	idx := make(map[string]CommentInfo)
	for rawPath, list := range byPath {
		for _, c := range list {
			c.Path = rawPath
			if c.ID != "" {
				idx[c.ID] = c
			}
		}
	}
	return idx
}

// CommentThread is a connected reply chain rooted at a top-level comment.
type CommentThread struct {
	Root       CommentInfo
	Comments   []CommentInfo
	Unresolved bool
}

// BuildCommentThreads walks in_reply_to chains across all patchsets and
// computes each thread's resolution state: a thread is unresolved iff the
// latest comment in that chain has unresolved == true.
func BuildCommentThreads(comments []CommentInfo) []CommentThread {
	if len(comments) == 0 {
		return nil
	}

	byID := make(map[string]CommentInfo, len(comments))
	children := make(map[string][]CommentInfo)
	for _, c := range comments {
		if c.ID != "" {
			byID[c.ID] = c
		}
	}

	var roots []CommentInfo
	for _, c := range comments {
		if c.InReplyTo == "" {
			roots = append(roots, c)
			continue
		}
		if _, exists := byID[c.InReplyTo]; exists {
			children[c.InReplyTo] = append(children[c.InReplyTo], c)
		} else {
			// Parent missing from fetched set; treat as its own root.
			roots = append(roots, c)
		}
	}

	// Deterministic ordering of roots and children.
	sortChronological := func(list []CommentInfo) {
		sort.SliceStable(list, func(i, j int) bool {
			if list[i].Updated != list[j].Updated {
				return list[i].Updated < list[j].Updated
			}
			if list[i].PatchSet != list[j].PatchSet {
				return list[i].PatchSet < list[j].PatchSet
			}
			return list[i].ID < list[j].ID
		})
	}
	sortChronological(roots)
	for k := range children {
		sortChronological(children[k])
	}

	visited := make(map[string]bool, len(comments))
	var threads []CommentThread

	var collect func(c CommentInfo, depth int, out *[]threadedComment)
	collect = func(c CommentInfo, depth int, out *[]threadedComment) {
		if c.ID != "" {
			if visited[c.ID] {
				return
			}
			visited[c.ID] = true
		}
		*out = append(*out, threadedComment{comment: c, depth: depth})
		if c.ID != "" {
			for _, child := range children[c.ID] {
				collect(child, depth+1, out)
			}
		}
	}

	for _, root := range roots {
		var collected []threadedComment
		collect(root, 0, &collected)
		if len(collected) == 0 {
			continue
		}
		threads = append(threads, finalizeThread(collected))
	}

	// Handle any cycle-only components not reachable from roots.
	for _, c := range comments {
		if c.ID != "" && visited[c.ID] {
			continue
		}
		var collected []threadedComment
		collect(c, 0, &collected)
		if len(collected) > 0 {
			threads = append(threads, finalizeThread(collected))
		}
	}

	return threads
}

type threadedComment struct {
	comment CommentInfo
	depth   int
}

func finalizeThread(items []threadedComment) CommentThread {
	// Order chronologically; ties broken by reply depth, patch_set, and ID.
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if a.comment.Updated != b.comment.Updated {
			return a.comment.Updated < b.comment.Updated
		}
		if a.depth != b.depth {
			return a.depth < b.depth
		}
		if a.comment.PatchSet != b.comment.PatchSet {
			return a.comment.PatchSet < b.comment.PatchSet
		}
		return a.comment.ID < b.comment.ID
	})

	chain := make([]CommentInfo, len(items))
	for i, it := range items {
		chain[i] = it.comment
	}
	latest := chain[len(chain)-1]
	unresolved := latest.Unresolved != nil && *latest.Unresolved
	return CommentThread{
		Root:       chain[0],
		Comments:   chain,
		Unresolved: unresolved,
	}
}

// UnresolvedCommentIDs returns the set of comment IDs (and indices) belonging
// to threads whose latest comment has unresolved == true.
func FilterUnresolvedThreads(allComments []CommentInfo) []CommentInfo {
	threads := BuildCommentThreads(allComments)
	var out []CommentInfo
	for _, t := range threads {
		if t.Unresolved {
			out = append(out, t.Comments...)
		}
	}
	SortCommentsByLocation(out)
	return out
}

// FilterCommentsByPatchSet returns comments matching patchset.
func FilterCommentsByPatchSet(comments []CommentInfo, patchset int) []CommentInfo {
	if patchset <= 0 {
		return comments
	}
	var out []CommentInfo
	for _, c := range comments {
		if c.PatchSet == patchset {
			out = append(out, c)
		}
	}
	return out
}

// BoolPtr returns a pointer to b.
func BoolPtr(b bool) *bool { return &b }

// ResolvedReply holds the target revision, raw Gerrit path, and CommentInput
// resolved from a parent comment ID.
type ResolvedReply struct {
	Revision string // e.g. "2" or "current"
	PatchSet int    // parent's patch_set (0 if unknown -> "current")
	Path     string // raw Gerrit path (e.g. "/COMMIT_MSG", "/PATCHSET_LEVEL", "src/foo.go")
	Input    CommentInput
}

// ResolveReply builds a reply payload against a parent comment looked up by ID
// across all patchsets. It preserves raw Gerrit paths, inherits line/range/side,
// defaults unresolved to false unless overrideUnresolved is set, and targets
// parent.PatchSet (falling back to "current" if 0).
func ResolveReply(
	index map[string]CommentInfo,
	replyToID string,
	message string,
	overrideFile string,
	overrideLine int,
	overrideRange *CommentRange,
	overrideSide string,
	overrideUnresolved *bool,
) (*ResolvedReply, error) {
	id := strings.TrimSpace(replyToID)
	if id == "" {
		return nil, apperr.New(apperr.KindValidation, "reply comment ID cannot be empty")
	}
	parent, ok := index[id]
	if !ok {
		return nil, apperr.New(apperr.KindNotFound, "comment ID %q not found on this change", id)
	}

	path := parent.Path
	if overrideFile != "" {
		path = overrideFile
	}
	if path == "" {
		return nil, apperr.New(apperr.KindValidation, "could not determine file path for parent comment %q", id)
	}

	input := CommentInput{
		InReplyTo: id,
		Message:   message,
	}

	// Inherit range/line/side from parent unless explicitly overridden.
	if overrideRange != nil {
		input.Range = overrideRange.Clone()
	} else if overrideLine > 0 {
		input.Line = overrideLine
	} else {
		if parent.Range != nil {
			input.Range = parent.Range.Clone()
		}
		if parent.Line > 0 {
			input.Line = parent.Line
		}
	}

	if overrideSide != "" {
		input.Side = overrideSide
	} else if parent.Side != "" {
		input.Side = parent.Side
	}

	// Default unresolved: false when replying, unless caller explicitly specified.
	if overrideUnresolved != nil {
		input.Unresolved = BoolPtr(*overrideUnresolved)
	} else {
		input.Unresolved = BoolPtr(false)
	}

	rev := "current"
	if parent.PatchSet > 0 {
		rev = strconv.Itoa(parent.PatchSet)
	}

	return &ResolvedReply{
		Revision: rev,
		PatchSet: parent.PatchSet,
		Path:     path,
		Input:    input,
	}, nil
}

// BatchEntry represents one item in `ger comment --batch` JSON input.
type BatchEntry struct {
	File       string        `json:"file,omitempty"`
	Path       string        `json:"path,omitempty"`
	Line       int           `json:"line,omitempty"`
	Range      *CommentRange `json:"range,omitempty"`
	Message    string        `json:"message"`
	Side       string        `json:"side,omitempty"`
	Unresolved *bool         `json:"unresolved,omitempty"`
	InReplyTo  string        `json:"in_reply_to,omitempty"`
	PatchSet   int           `json:"patch_set,omitempty"`
}

// ResolvedBatchComment records a fully resolved batch comment for posting & reporting.
type ResolvedBatchComment struct {
	Revision string
	PatchSet int
	Path     string
	Input    CommentInput
}

// RevisionBatch groups comments targeting the same Gerrit revision.
type RevisionBatch struct {
	Revision string
	PatchSet int
	Review   ReviewInput
	Entries  []ResolvedBatchComment
}

// ResolveBatchEntries validates ALL batch entries pre-flight (including all
// in_reply_to IDs against parentIndex) and groups them into deterministic
// per-revision ReviewInput batches. If currentPatchSet > 0, entries targeting
// "current" are coalesced with replies targeting currentPatchSet so only one
// review POST is sent for that patchset. If any entry is invalid or any
// in_reply_to ID is missing, an error is returned and nothing should be posted.
func ResolveBatchEntries(entries []BatchEntry, parentIndex map[string]CommentInfo, topMessage string, currentPatchSet int) ([]RevisionBatch, error) {
	if len(entries) == 0 {
		return nil, apperr.New(apperr.KindValidation, "batch input contains no comments")
	}

	var missingIDs []string
	var resolved []ResolvedBatchComment

	defaultRev := "current"
	if currentPatchSet > 0 {
		defaultRev = strconv.Itoa(currentPatchSet)
	}

	for i, e := range entries {
		idx := i + 1
		if strings.TrimSpace(e.Message) == "" {
			return nil, apperr.New(apperr.KindValidation, "batch entry %d: message is required", idx)
		}
		if e.Side != "" && e.Side != "PARENT" && e.Side != "REVISION" {
			return nil, apperr.New(apperr.KindValidation, "batch entry %d: invalid side %q (must be PARENT or REVISION)", idx, e.Side)
		}
		if e.Line < 0 {
			return nil, apperr.New(apperr.KindValidation, "batch entry %d: line must be a positive integer", idx)
		}
		if e.PatchSet < 0 {
			return nil, apperr.New(apperr.KindValidation, "batch entry %d: patch_set must be a positive integer", idx)
		}

		filePath := e.File
		if filePath == "" {
			filePath = e.Path
		}

		if strings.TrimSpace(e.InReplyTo) != "" {
			replyID := strings.TrimSpace(e.InReplyTo)
			if _, ok := parentIndex[replyID]; !ok {
				missingIDs = append(missingIDs, replyID)
				continue
			}
			r, err := ResolveReply(parentIndex, replyID, e.Message, filePath, e.Line, e.Range, e.Side, e.Unresolved)
			if err != nil {
				return nil, apperr.Wrap(apperr.KindValidation, err, "batch entry %d: %v", idx, err)
			}
			if e.PatchSet > 0 {
				r.PatchSet = e.PatchSet
				r.Revision = strconv.Itoa(e.PatchSet)
			} else if r.Revision == "current" && currentPatchSet > 0 {
				r.PatchSet = currentPatchSet
				r.Revision = defaultRev
			}
			resolved = append(resolved, ResolvedBatchComment{
				Revision: r.Revision,
				PatchSet: r.PatchSet,
				Path:     r.Path,
				Input:    r.Input,
			})
			continue
		}

		if filePath == "" {
			return nil, apperr.New(apperr.KindValidation, "batch entry %d: file (or in_reply_to) is required", idx)
		}

		input := CommentInput{
			Message:    e.Message,
			Side:       e.Side,
			Unresolved: e.Unresolved,
		}
		if e.Range != nil {
			input.Range = e.Range.Clone()
		} else if e.Line > 0 {
			input.Line = e.Line
		}

		rev := defaultRev
		ps := currentPatchSet
		if e.PatchSet > 0 {
			ps = e.PatchSet
			rev = strconv.Itoa(e.PatchSet)
		}

		resolved = append(resolved, ResolvedBatchComment{
			Revision: rev,
			PatchSet: ps,
			Path:     filePath,
			Input:    input,
		})
	}

	if len(missingIDs) > 0 {
		return nil, apperr.New(
			apperr.KindNotFound,
			"batch pre-flight validation failed: comment ID(s) not found on this change: %s",
			strings.Join(missingIDs, ", "),
		)
	}

	byRev := make(map[string]*RevisionBatch)
	var revKeys []string
	for _, rc := range resolved {
		b, ok := byRev[rc.Revision]
		if !ok {
			b = &RevisionBatch{
				Revision: rc.Revision,
				PatchSet: rc.PatchSet,
				Review: ReviewInput{
					Comments: make(map[string][]CommentInput),
				},
			}
			byRev[rc.Revision] = b
			revKeys = append(revKeys, rc.Revision)
		}
		b.Review.Comments[rc.Path] = append(b.Review.Comments[rc.Path], rc.Input)
		b.Entries = append(b.Entries, rc)
	}

	// Deterministic ordering: numeric patchsets ascending, "current" last.
	sort.Slice(revKeys, func(i, j int) bool {
		a, b := revKeys[i], revKeys[j]
		if a == "current" {
			return false
		}
		if b == "current" {
			return true
		}
		an, aErr := strconv.Atoi(a)
		bn, bErr := strconv.Atoi(b)
		if aErr == nil && bErr == nil {
			return an < bn
		}
		return a < b
	})

	batches := make([]RevisionBatch, 0, len(revKeys))
	for _, k := range revKeys {
		batches = append(batches, *byRev[k])
	}

	if strings.TrimSpace(topMessage) != "" && len(batches) > 0 {
		// Attach overall review message to current revision batch if present, otherwise last batch.
		attached := false
		for i := range batches {
			if batches[i].Revision == defaultRev {
				batches[i].Review.Message = strings.TrimSpace(topMessage)
				attached = true
				break
			}
		}
		if !attached {
			batches[len(batches)-1].Review.Message = strings.TrimSpace(topMessage)
		}
	}

	return batches, nil
}

// DescribeBatchError formats a concise summary of comments that failed to post.
func DescribeBatchError(review ReviewInput) string {
	var parts []string
	files := make([]string, 0, len(review.Comments))
	for f := range review.Comments {
		files = append(files, f)
	}
	sort.Strings(files)
	for _, f := range files {
		for _, c := range review.Comments[f] {
			loc := "range"
			if c.Line > 0 {
				loc = strconv.Itoa(c.Line)
			}
			msg := c.Message
			if runes := []rune(msg); len(runes) > 50 {
				msg = string(runes[:50]) + "..."
			}
			parts = append(parts, fmt.Sprintf("%s:%s %q", f, loc, msg))
		}
	}
	return strings.Join(parts, ", ")
}
