package mcp

import (
	"encoding/json"
	"fmt"
	"strings"
)

type promptArgument struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Required    bool   `json:"required"`
}

type promptSpec struct {
	Name        string           `json:"name"`
	Description string           `json:"description"`
	Arguments   []promptArgument `json:"arguments,omitempty"`
}

type promptsListResult struct {
	Prompts []promptSpec `json:"prompts"`
}

type promptsGetParams struct {
	Name      string            `json:"name"`
	Arguments map[string]string `json:"arguments"`
}

type promptContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type promptMessage struct {
	Role    string        `json:"role"`
	Content promptContent `json:"content"`
}

type promptResult struct {
	Description string          `json:"description"`
	Messages    []promptMessage `json:"messages"`
}

type workflowPrompt struct {
	spec  promptSpec
	build func(args map[string]string) string
}

var changeIDArg = promptArgument{Name: "change_id", Description: "Change number, Change-Id, or URL. Omit to use the change for HEAD."}
var profileArg = promptArgument{Name: "profile", Description: "Optional ger config profile name"}

var workflowPrompts = []workflowPrompt{
	{
		spec: promptSpec{
			Name:        "review-change",
			Description: "Review a Gerrit change and report findings",
			Arguments: []promptArgument{changeIDArg,
				{Name: "focus", Description: "Optional area to focus the review on"},
				profileArg,
			},
		},
		build: buildReviewChange,
	},
	{
		spec: promptSpec{
			Name:        "address-comments",
			Description: "Work through unresolved review comments on a Gerrit change",
			Arguments:   []promptArgument{changeIDArg, profileArg},
		},
		build: buildAddressComments,
	},
	{
		spec: promptSpec{
			Name:        "summarize-change",
			Description: "Summarize a Gerrit change for a reviewer",
			Arguments:   []promptArgument{changeIDArg, profileArg},
		},
		build: buildSummarizeChange,
	},
	{
		spec: promptSpec{
			Name:        "triage-incoming",
			Description: "Rank the Gerrit changes waiting for your review",
			Arguments:   []promptArgument{profileArg},
		},
		build: buildTriageIncoming,
	},
}

func promptSpecs() []promptSpec {
	specs := make([]promptSpec, 0, len(workflowPrompts))
	for _, wp := range workflowPrompts {
		specs = append(specs, wp.spec)
	}
	return specs
}

func (s *Server) handlePromptsGet(id, rawParams json.RawMessage) *rpcResponse {
	var p promptsGetParams
	if err := json.Unmarshal(rawParams, &p); err != nil {
		return errorResponse(id, codeInvalidParams, "Invalid params: "+err.Error())
	}
	for _, wp := range workflowPrompts {
		if wp.spec.Name != p.Name {
			continue
		}
		return resultResponse(id, promptResult{
			Description: wp.spec.Description,
			Messages: []promptMessage{{
				Role:    "user",
				Content: promptContent{Type: "text", Text: wp.build(p.Arguments)},
			}},
		})
	}
	return errorResponse(id, codeInvalidParams, "Unknown prompt: "+p.Name)
}

func changeRef(changeID string) string {
	if cid := strings.TrimSpace(changeID); cid != "" {
		return "Gerrit change " + cid
	}
	return "the change for the current HEAD (omit change_id so the tool detects it from the Change-Id footer in work_dir)"
}

func joinPrompt(lines []string, args map[string]string) string {
	if profile := strings.TrimSpace(args["profile"]); profile != "" {
		lines = append(lines, fmt.Sprintf("Pass profile %q to every gerrit_ tool call, and add ?profile=%s to every gerrit:// resource URI.", profile, profile))
	}
	return strings.Join(lines, "\n")
}

func buildReviewChange(args map[string]string) string {
	lines := []string{
		fmt.Sprintf("Review %s.", changeRef(args["change_id"])),
		"Read the change with gerrit_show, the diff with gerrit_diff, and existing threads with gerrit_comments.",
		"Read full file contents with gerrit_cat or the gerrit://changes/{change_id}/file/{path} resource when the diff needs more context.",
	}
	if focus := strings.TrimSpace(args["focus"]); focus != "" {
		lines = append(lines, "Focus the review on: "+focus+".")
	}
	lines = append(lines,
		"Report findings ordered by severity, and give the file and line for each one.",
		"Do not post comments or votes unless the user asks you to.",
	)
	return joinPrompt(lines, args)
}

func buildAddressComments(args map[string]string) string {
	lines := []string{
		fmt.Sprintf("Address the unresolved review comments on %s.", changeRef(args["change_id"])),
		"List unresolved threads with gerrit_comments and unresolved set to true.",
		"For each thread, read the referenced file with gerrit_cat and decide whether the code or the reply should change.",
		"Make code changes in the local checkout. Do not push them unless the user asks you to.",
		"Draft each reply with gerrit_drafts, using action add and reply_to set to the parent comment id.",
		"Show the drafts to the user. Publish them with gerrit_drafts action publish only after the user approves.",
	}
	return joinPrompt(lines, args)
}

func buildSummarizeChange(args map[string]string) string {
	lines := []string{
		fmt.Sprintf("Summarize %s for a reviewer who has not read it.", changeRef(args["change_id"])),
		"Read the change with gerrit_show, the changed files with gerrit_files, and unresolved threads with gerrit_comments.",
		"Cover the goal of the change, the main files it touches, open review threads, and current votes.",
		"Keep the summary under 200 words.",
	}
	return joinPrompt(lines, args)
}

func buildTriageIncoming(args map[string]string) string {
	lines := []string{
		"Triage the changes waiting for your review.",
		"Read gerrit://incoming for the open changes that await your review.",
		"For each change, check its votes and age with gerrit_show and no_diff set to true.",
		"Rank the changes by urgency, and give one reason for each rank.",
	}
	return joinPrompt(lines, args)
}
