// Package gerrit provides the Gerrit REST API client, data types, comment
// thread resolution, diff helpers, and change identifier normalization.
package gerrit

// AccountInfo represents a Gerrit user account.
type AccountInfo struct {
	AccountID   int      `json:"_account_id,omitempty"`
	Name        string   `json:"name,omitempty"`
	Email       string   `json:"email,omitempty"`
	Username    string   `json:"username,omitempty"`
	DisplayName string   `json:"display_name,omitempty"`
	Tags        []string `json:"tags,omitempty"`
	Inactive    bool     `json:"inactive,omitempty"`
	Status      string   `json:"status,omitempty"`
}

// Label returns the best human-readable label for the account.
func (a AccountInfo) Label() string {
	switch {
	case a.Name != "":
		return a.Name
	case a.Username != "":
		return a.Username
	case a.Email != "":
		return a.Email
	case a.AccountID != 0:
		return "#" + itoa(a.AccountID)
	default:
		return "Unknown"
	}
}

// ApprovalInfo represents a single user's vote on a label.
type ApprovalInfo struct {
	AccountInfo
	Value                int              `json:"value,omitempty"`
	PostSubmit           bool             `json:"post_submit,omitempty"`
	PermittedVotingRange *VotingRangeInfo `json:"permitted_voting_range,omitempty"`
	Date                 string           `json:"date,omitempty"`
	Tag                  string           `json:"tag,omitempty"`
}

// VotingRangeInfo describes min/max values for a label vote.
type VotingRangeInfo struct {
	Min int `json:"min"`
	Max int `json:"max"`
}

// LabelInfo describes a review label on a change.
type LabelInfo struct {
	Approved     *AccountInfo      `json:"approved,omitempty"`
	Rejected     *AccountInfo      `json:"rejected,omitempty"`
	Recommended  *AccountInfo      `json:"recommended,omitempty"`
	Disliked     *AccountInfo      `json:"disliked,omitempty"`
	Value        *int              `json:"value,omitempty"`
	DefaultValue int               `json:"default_value,omitempty"`
	Blocking     bool              `json:"blocking,omitempty"`
	Optional     bool              `json:"optional,omitempty"`
	Description  string            `json:"description,omitempty"`
	Values       map[string]string `json:"values,omitempty"`
	All          []ApprovalInfo    `json:"all,omitempty"`
}

// Score computes the effective numeric score for a label, preferring actual
// vote values from All (so +1-max labels like Verified report +1 rather than
// +2) and falling back to Gerrit's summary fields (rejected/approved/disliked/
// recommended/value).
func (l *LabelInfo) Score() (int, bool) {
	if l == nil {
		return 0, false
	}
	minNeg := 0
	maxPos := 0
	for _, a := range l.All {
		if a.Value < minNeg {
			minNeg = a.Value
		}
		if a.Value > maxPos {
			maxPos = a.Value
		}
	}
	if l.Rejected != nil {
		if minNeg < 0 {
			return minNeg, true
		}
		if l.Value != nil && *l.Value < 0 {
			return *l.Value, true
		}
		return -2, true
	}
	if l.Approved != nil {
		if maxPos > 0 {
			return maxPos, true
		}
		if l.Value != nil && *l.Value > 0 {
			return *l.Value, true
		}
		return 2, true
	}
	if l.Disliked != nil {
		if minNeg < 0 {
			return minNeg, true
		}
		if l.Value != nil && *l.Value < 0 {
			return *l.Value, true
		}
		return -1, true
	}
	if l.Recommended != nil {
		if maxPos > 0 {
			return maxPos, true
		}
		if l.Value != nil && *l.Value > 0 {
			return *l.Value, true
		}
		return 1, true
	}
	if minNeg < 0 {
		return minNeg, true
	}
	if maxPos > 0 {
		return maxPos, true
	}
	if l.Value != nil && *l.Value != 0 {
		return *l.Value, true
	}
	return 0, false
}

// FileInfo describes a changed file in a revision.
type FileInfo struct {
	Status        string `json:"status,omitempty"`
	LinesInserted int    `json:"lines_inserted,omitempty"`
	LinesDeleted  int    `json:"lines_deleted,omitempty"`
	SizeDelta     int    `json:"size_delta,omitempty"`
	Size          int    `json:"size,omitempty"`
	OldPath       string `json:"old_path,omitempty"`
	Binary        bool   `json:"binary,omitempty"`
}

// GitPersonInfo describes an author or committer in a git commit.
type GitPersonInfo struct {
	Name  string `json:"name,omitempty"`
	Email string `json:"email,omitempty"`
	Date  string `json:"date,omitempty"`
}

// CommitParentInfo describes a parent commit.
type CommitParentInfo struct {
	Commit  string `json:"commit,omitempty"`
	Subject string `json:"subject,omitempty"`
}

// CommitInfo describes a git commit returned by Gerrit.
type CommitInfo struct {
	Commit    string             `json:"commit,omitempty"`
	Parents   []CommitParentInfo `json:"parents,omitempty"`
	Author    *GitPersonInfo     `json:"author,omitempty"`
	Committer *GitPersonInfo     `json:"committer,omitempty"`
	Subject   string             `json:"subject,omitempty"`
	Message   string             `json:"message,omitempty"`
}

// RevisionInfo describes a patchset revision of a change.
type RevisionInfo struct {
	Kind        string              `json:"kind,omitempty"`
	Number      int                 `json:"_number"`
	Created     string              `json:"created,omitempty"`
	Uploader    *AccountInfo        `json:"uploader,omitempty"`
	Ref         string              `json:"ref,omitempty"`
	Description string              `json:"description,omitempty"`
	Commit      *CommitInfo         `json:"commit,omitempty"`
	Files       map[string]FileInfo `json:"files,omitempty"`
}

// MessageInfo describes a change-level review message.
type MessageInfo struct {
	ID             string       `json:"id"`
	Message        string       `json:"message"`
	Author         *AccountInfo `json:"author,omitempty"`
	RealAuthor     *AccountInfo `json:"real_author,omitempty"`
	Date           string       `json:"date"`
	RevisionNumber int          `json:"_revision_number,omitempty"`
	Tag            string       `json:"tag,omitempty"`
}

// AttentionSetEntry describes a user currently in a change's attention set.
type AttentionSetEntry struct {
	Account       AccountInfo  `json:"account"`
	LastUpdate    string       `json:"last_update,omitempty"`
	Reason        string       `json:"reason,omitempty"`
	ReasonAccount *AccountInfo `json:"reason_account,omitempty"`
}

// SubmitRequirementExpressionResult describes the evaluation of a submit
// requirement expression on a change.
type SubmitRequirementExpressionResult struct {
	Expression   string   `json:"expression,omitempty"`
	Fulfilled    bool     `json:"fulfilled"`
	Status       string   `json:"status,omitempty"`
	PassingAtoms []string `json:"passing_atoms,omitempty"`
	FailingAtoms []string `json:"failing_atoms,omitempty"`
	ErrorMessage string   `json:"error_message,omitempty"`
}

// SubmitRequirementResultInfo describes a Gerrit submit requirement result.
type SubmitRequirementResultInfo struct {
	Name                           string                             `json:"name"`
	Description                    string                             `json:"description,omitempty"`
	Status                         string                             `json:"status"`
	IsLegacy                       bool                               `json:"is_legacy,omitempty"`
	SubmittabilityExpressionResult *SubmitRequirementExpressionResult `json:"submittability_expression_result,omitempty"`
}

// ChangeInfo represents a Gerrit change.
type ChangeInfo struct {
	ID                     string                        `json:"id"`
	Project                string                        `json:"project"`
	Branch                 string                        `json:"branch"`
	ChangeID               string                        `json:"change_id"`
	Subject                string                        `json:"subject"`
	Status                 string                        `json:"status"`
	Created                string                        `json:"created,omitempty"`
	Updated                string                        `json:"updated,omitempty"`
	Submitted              string                        `json:"submitted,omitempty"`
	Insertions             int                           `json:"insertions,omitempty"`
	Deletions              int                           `json:"deletions,omitempty"`
	Number                 int                           `json:"_number"`
	Owner                  *AccountInfo                  `json:"owner,omitempty"`
	Labels                 map[string]*LabelInfo         `json:"labels,omitempty"`
	Submittable            *bool                         `json:"submittable,omitempty"`
	WorkInProgress         bool                          `json:"work_in_progress,omitempty"`
	IsPrivate              bool                          `json:"is_private,omitempty"`
	CurrentRevision        string                        `json:"current_revision,omitempty"`
	Revisions              map[string]*RevisionInfo      `json:"revisions,omitempty"`
	Topic                  string                        `json:"topic,omitempty"`
	Hashtags               []string                      `json:"hashtags,omitempty"`
	Reviewers              map[string][]AccountInfo      `json:"reviewers,omitempty"`
	AttentionSet           map[string]AttentionSetEntry  `json:"attention_set,omitempty"`
	SubmitRequirements     []SubmitRequirementResultInfo `json:"submit_requirements,omitempty"`
	Mergeable              *bool                         `json:"mergeable,omitempty"`
	UnresolvedCommentCount *int                          `json:"unresolved_comment_count,omitempty"`
	TotalCommentCount      *int                          `json:"total_comment_count,omitempty"`
	SubmitType             string                        `json:"submit_type,omitempty"`
	Messages               []MessageInfo                 `json:"messages,omitempty"`
	MoreChanges            bool                          `json:"_more_changes,omitempty"`
}

// CurrentPatchSetNumber returns the current patchset number if known, or 0.
func (c *ChangeInfo) CurrentPatchSetNumber() int {
	if c == nil || c.CurrentRevision == "" || c.Revisions == nil {
		return 0
	}
	if rev, ok := c.Revisions[c.CurrentRevision]; ok && rev != nil {
		return rev.Number
	}
	return 0
}

// CommentRange specifies a multi-line or intra-line character range on a comment.
type CommentRange struct {
	StartLine      int  `json:"start_line"`
	EndLine        int  `json:"end_line"`
	StartCharacter *int `json:"start_character,omitempty"`
	EndCharacter   *int `json:"end_character,omitempty"`
}

// Clone returns a deep copy of r.
func (r *CommentRange) Clone() *CommentRange {
	if r == nil {
		return nil
	}
	cp := *r
	if r.StartCharacter != nil {
		v := *r.StartCharacter
		cp.StartCharacter = &v
	}
	if r.EndCharacter != nil {
		v := *r.EndCharacter
		cp.EndCharacter = &v
	}
	return &cp
}

// CommentInfo represents an inline or patchset-level comment returned by Gerrit.
type CommentInfo struct {
	ID              string        `json:"id"`
	Path            string        `json:"path,omitempty"`
	PatchSet        int           `json:"patch_set,omitempty"`
	Side            string        `json:"side,omitempty"`
	Line            int           `json:"line,omitempty"`
	Range           *CommentRange `json:"range,omitempty"`
	Message         string        `json:"message"`
	Author          *AccountInfo  `json:"author,omitempty"`
	Updated         string        `json:"updated,omitempty"`
	Unresolved      *bool         `json:"unresolved,omitempty"`
	InReplyTo       string        `json:"in_reply_to,omitempty"`
	Tag             string        `json:"tag,omitempty"`
	ChangeMessageID string        `json:"change_message_id,omitempty"`
	CommitID        string        `json:"commit_id,omitempty"`
}

// CommentInput is an inline comment payload sent to Gerrit's Set Review API.
type CommentInput struct {
	Line       int           `json:"line,omitempty"`
	Range      *CommentRange `json:"range,omitempty"`
	Message    string        `json:"message"`
	Side       string        `json:"side,omitempty"`
	Unresolved *bool         `json:"unresolved,omitempty"`
	InReplyTo  string        `json:"in_reply_to,omitempty"`
}

// ReviewInput is the payload for POST /a/changes/{id}/revisions/{rev}/review.
type ReviewInput struct {
	Message                          string                    `json:"message,omitempty"`
	Tag                              string                    `json:"tag,omitempty"`
	Labels                           map[string]int            `json:"labels,omitempty"`
	Comments                         map[string][]CommentInput `json:"comments,omitempty"`
	Drafts                           string                    `json:"drafts,omitempty"`
	Notify                           string                    `json:"notify,omitempty"`
	OmitDuplicateComments            bool                      `json:"omit_duplicate_comments,omitempty"`
	Ready                            bool                      `json:"ready,omitempty"`
	WorkInProgress                   bool                      `json:"work_in_progress,omitempty"`
	AddToAttentionSet                []AttentionInput          `json:"add_to_attention_set,omitempty"`
	RemoveFromAttentionSet           []AttentionInput          `json:"remove_from_attention_set,omitempty"`
	IgnoreAutomaticAttentionSetRules bool                      `json:"ignore_automatic_attention_set_rules,omitempty"`
}

// DraftInput is the payload for PUT /a/changes/{id}/revisions/{rev}/drafts.
type DraftInput struct {
	Path       string        `json:"path"`
	Side       string        `json:"side,omitempty"`
	Line       int           `json:"line,omitempty"`
	Range      *CommentRange `json:"range,omitempty"`
	InReplyTo  string        `json:"in_reply_to,omitempty"`
	Message    string        `json:"message"`
	Unresolved *bool         `json:"unresolved,omitempty"`
}

// MergeableInfo is the response from GET /a/changes/{id}/revisions/{rev}/mergeable.
type MergeableInfo struct {
	SubmitType    string   `json:"submit_type,omitempty"`
	Strategy      string   `json:"strategy,omitempty"`
	Mergeable     bool     `json:"mergeable"`
	CommitMerged  bool     `json:"commit_merged,omitempty"`
	ContentMerged bool     `json:"content_merged,omitempty"`
	Conflicts     []string `json:"conflicts,omitempty"`
}

// RevertInput is the payload for POST /a/changes/{id}/revert.
type RevertInput struct {
	Message string `json:"message,omitempty"`
	Topic   string `json:"topic,omitempty"`
	Notify  string `json:"notify,omitempty"`
}

// MoveInput is the payload for POST /a/changes/{id}/move.
type MoveInput struct {
	DestinationBranch string `json:"destination_branch"`
	Message           string `json:"message,omitempty"`
	KeepAllVotes      bool   `json:"keep_all_votes,omitempty"`
}

// CherryPickInput is the payload for POST /a/changes/{id}/revisions/{rev}/cherrypick.
type CherryPickInput struct {
	Message        string `json:"message,omitempty"`
	Destination    string `json:"destination"`
	Base           string `json:"base,omitempty"`
	KeepReviewers  bool   `json:"keep_reviewers,omitempty"`
	AllowConflicts bool   `json:"allow_conflicts,omitempty"`
	Notify         string `json:"notify,omitempty"`
}

// PrivateInput is the payload for POST/DELETE /a/changes/{id}/private.
type PrivateInput struct {
	Message string `json:"message,omitempty"`
}

// RobotCommentInfo represents a robot/CI comment returned by Gerrit.
type RobotCommentInfo struct {
	CommentInfo
	RobotID    string `json:"robot_id,omitempty"`
	RobotRunID string `json:"robot_run_id,omitempty"`
	URL        string `json:"url,omitempty"`
}

// AttentionInput is the payload for POST /a/changes/{id}/attention.
type AttentionInput struct {
	User   string `json:"user"`
	Reason string `json:"reason"`
	Notify string `json:"notify,omitempty"`
}

// AttentionRemoveInput is the payload for DELETE /a/changes/{id}/attention/{id}.
type AttentionRemoveInput struct {
	Reason string `json:"reason"`
	Notify string `json:"notify,omitempty"`
}

// RelatedChangeAndCommitInfo represents one change in a relation chain.
type RelatedChangeAndCommitInfo struct {
	Project               string      `json:"project,omitempty"`
	ChangeID              string      `json:"change_id,omitempty"`
	Commit                *CommitInfo `json:"commit,omitempty"`
	ChangeNumber          int         `json:"_change_number,omitempty"`
	RevisionNumber        int         `json:"_revision_number,omitempty"`
	CurrentRevisionNumber int         `json:"_current_revision_number,omitempty"`
	Status                string      `json:"status,omitempty"`
}

// RelatedChangesInfo is the response from GET /a/changes/{id}/revisions/{rev}/related.
type RelatedChangesInfo struct {
	Changes []RelatedChangeAndCommitInfo `json:"changes"`
}

// SubmittedTogetherInfo is the response from GET /a/changes/{id}/submitted_together.
type SubmittedTogetherInfo struct {
	Changes           []ChangeInfo `json:"changes"`
	NonVisibleChanges int          `json:"non_visible_changes,omitempty"`
}

// HashtagsInput is the payload for POST /a/changes/{id}/hashtags.
type HashtagsInput struct {
	Add    []string `json:"add,omitempty"`
	Remove []string `json:"remove,omitempty"`
}

// ProjectInfo describes a Gerrit project.
type ProjectInfo struct {
	ID          string `json:"id"`
	Name        string `json:"name,omitempty"`
	Parent      string `json:"parent,omitempty"`
	Description string `json:"description,omitempty"`
	State       string `json:"state,omitempty"`
}

// DiffFileMeta describes file metadata in a Gerrit file diff.
type DiffFileMeta struct {
	Name        string `json:"name"`
	ContentType string `json:"content_type"`
	Lines       int    `json:"lines,omitempty"`
}

// DiffContentSection represents one chunk in a Gerrit file diff.
type DiffContentSection struct {
	A           []string `json:"a,omitempty"`
	B           []string `json:"b,omitempty"`
	AB          []string `json:"ab,omitempty"`
	DueToRebase bool     `json:"due_to_rebase,omitempty"`
	Skip        int      `json:"skip,omitempty"`
}

// FileDiffContent is the response from GET .../files/{file}/diff.
type FileDiffContent struct {
	MetaA           *DiffFileMeta        `json:"meta_a,omitempty"`
	MetaB           *DiffFileMeta        `json:"meta_b,omitempty"`
	Binary          bool                 `json:"binary,omitempty"`
	ChangeType      string               `json:"change_type,omitempty"`
	DiffHeader      []string             `json:"diff_header,omitempty"`
	IntralineStatus string               `json:"intraline_status,omitempty"`
	Content         []DiffContentSection `json:"content"`
}

// ReviewerListItem represents an item returned by GET /a/changes/{id}/reviewers.
type ReviewerListItem struct {
	AccountID int               `json:"_account_id,omitempty"`
	Name      string            `json:"name,omitempty"`
	Email     string            `json:"email,omitempty"`
	Username  string            `json:"username,omitempty"`
	Approvals map[string]string `json:"approvals,omitempty"`
}

// ReviewerInput is the payload for POST /a/changes/{id}/reviewers.
type ReviewerInput struct {
	Reviewer  string `json:"reviewer"`
	State     string `json:"state,omitempty"`
	Confirmed bool   `json:"confirmed,omitempty"`
	Notify    string `json:"notify,omitempty"`
}

// ReviewerResult is the response from POST /a/changes/{id}/reviewers.
type ReviewerResult struct {
	Input     string        `json:"input"`
	Reviewers []AccountInfo `json:"reviewers,omitempty"`
	CCs       []AccountInfo `json:"ccs,omitempty"`
	Error     string        `json:"error,omitempty"`
	Confirm   bool          `json:"confirm,omitempty"`
}

// SubmitInfo is the response from POST /a/changes/{id}/submit.
type SubmitInfo struct {
	Status   string `json:"status"`
	ChangeID string `json:"change_id,omitempty"`
}

// GroupOptions holds group visibility options.
type GroupOptions struct {
	VisibleToAll *bool `json:"visible_to_all,omitempty"`
}

// GroupInfo describes a Gerrit group.
type GroupInfo struct {
	ID          string        `json:"id"`
	Name        string        `json:"name,omitempty"`
	URL         string        `json:"url,omitempty"`
	Options     *GroupOptions `json:"options,omitempty"`
	Description string        `json:"description,omitempty"`
	GroupID     *int          `json:"group_id,omitempty"`
	Owner       string        `json:"owner,omitempty"`
	OwnerID     string        `json:"owner_id,omitempty"`
	CreatedOn   string        `json:"created_on,omitempty"`
}

// GroupDetailInfo describes detailed Gerrit group information including members and subgroups.
type GroupDetailInfo struct {
	GroupInfo
	Members  []AccountInfo `json:"members,omitempty"`
	Includes []GroupInfo   `json:"includes,omitempty"`
}

// ListGroupsOptions configures GET /a/groups/.
type ListGroupsOptions struct {
	Owned   bool
	Project string
	User    string
	Pattern string
	Limit   int
	Skip    int
}

// RebaseOptions configures POST /a/changes/{id}/revisions/current/rebase.
type RebaseOptions struct {
	Base           string
	AllowConflicts bool
}

// MergedChangesOptions configures pagination for contribution analytics.
type MergedChangesOptions struct {
	After      string
	Before     string
	Repo       string
	MaxResults int
}
