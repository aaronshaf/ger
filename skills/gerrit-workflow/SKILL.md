---
name: gerrit-workflow
description: Work with Gerrit code reviews using the ger CLI tool. Use when reviewing changes, posting comments, managing patches, or interacting with Gerrit. Covers common workflows like fetching changes, viewing diffs, adding comments, smart thread replies, voting, managing change status, cherry-picking, and tree worktrees.
allowed-tools: Bash, Read, Write, Edit, Grep, Glob
---

# Gerrit Workflow with ger CLI

This skill helps you work effectively with Gerrit code reviews using the `ger` Go CLI tool.

## Prerequisites

The `ger` CLI tool must be installed and accessible in your `PATH` (`go install github.com/aaronshaf/ger/cmd/ger@latest`). Credentials live in `~/.ger/config.json` (`ger setup`).

## Output Formats

Most commands support `--json` and `--xml` flags:
- `--json` — Structured JSON for programmatic consumption
- `--xml` — XML with CDATA-wrapped content, optimized for LLM/AI consumption
- (default) — Plain text / colored terminal output for humans

`--json` and `--xml` are mutually exclusive.

## Core Commands

### Viewing Changes

**Show comprehensive change information:**
```bash
ger show [change-id] [--no-diff] [--patchset <n>]
```
Displays metadata (labels, submit requirements, attention set, hashtags, patchsets), diff, cross-patchset comments, and review activity via `/detail`. Auto-detects from `HEAD` commit if omitted.

**View diffs, file contents, revisions, and relation chains:**
```bash
ger diff [change-id]
ger diff [change-id] --base 2                 # inter-patchset diff across all files
ger diff [change-id] --file src/api/client.go --base 2
ger diff [change-id] --files-only [--base 2]
ger diff [change-id] --patchset 2
ger cat [change-id] src/api/client.go [--patchset 2] [--parent 1]
ger revisions [change-id]                     # list all patchsets
ger related [change-id]                       # relation chain & submitted_together
```

**View comments & drafts (cross-patchset & threaded by default):**
```bash
ger comments [change-id]                 # all patchsets, grouped by thread
ger comments [change-id] --unresolved    # thread-aware across patchsets (latest comment in in_reply_to chain has unresolved: true)
ger comments [change-id] --ported        # comments ported by Gerrit onto target revision
ger comments [change-id] --patchset 2    # filter to patchset 2
ger comments [change-id] --current       # filter to current patchset only
ger comments [change-id] --robot         # include robot/CI comments
ger comments [change-id] --json          # raw Gerrit paths (/COMMIT_MSG, /PATCHSET_LEVEL) + patch_set + id
ger comments [change-id] --xml
ger drafts [change-id]                   # list unpublished drafts across patchsets
ger drafts add [change-id] --file a.go --line 10 -m "Draft note"
ger drafts delete <draft-id> [-c <change-id>]
ger drafts publish [change-id] [-m "Publishing drafts"]
```

**List changed files / reviewers:**
```bash
ger files [change-id] [--patchset <n>] [--base <ps>] [--json|--xml]
ger reviewers [change-id] [--json|--xml]
```

### Posting Comments, Smart Replies, and Batch Reviews

**Overall or line comment:**
```bash
ger comment [change-id] -m "Your comment"
echo "Review feedback" | ger comment [change-id]
ger comment [change-id] --file src/api/client.go --line 42 -m "Inline comment" [--unresolved]
```

**Smart reply to any comment ID across any patchset (no `--file` or `--line` needed):**
```bash
ger comment [change-id] --reply-to <comment-id> -m "Done"
ger comment [change-id] --reply-to <comment-id> --unresolved -m "Follow-up question"
```
Automatically looks up `<comment-id>` across all patchsets, preserves raw Gerrit paths (`/COMMIT_MSG`, `/PATCHSET_LEVEL`), inherits `line`/`range`/`side`, defaults `unresolved: false`, and posts to `/revisions/<parent.patch_set>/review`.

**Batch comments and/or replies (JSON on stdin):**
```bash
echo '[
  {"in_reply_to": "37935b71_9e79a76c", "message": "Done"},
  {"in_reply_to": "a1b2c3d4_12345678", "message": "Still investigating", "unresolved": true},
  {"file": "src/main.go", "line": 42, "message": "Consider extracting helper", "unresolved": true}
]' | ger comment [change-id] --batch
```
Pre-flight validates all `in_reply_to` IDs before sending any POSTs and groups review POSTs by target `patch_set`.

**Atomic combined review (votes + message + batch comments + drafts + attention + state):**
```bash
ger review [change-id] --code-review 2 --verified 1 -m "LGTM" [--drafts keep|publish|publish-all|delete] [--omit-duplicates] [--notify none]
echo '[{"in_reply_to":"37935b71_9e79a76c","message":"Done"}]' | ger review [change-id] --batch --ready -m "Addressed feedback"
```

**Vote on a change:**
```bash
ger vote [change-id] --code-review 2
ger vote [change-id] --verified 1 -m "Looks good"
ger vote [change-id] --label API-Review=1
ger vote [change-id] --label API-Review -1
```

### Listing & Searching Changes

```bash
ger mine [--attention] [--no-wip]
ger list [--status open|merged|abandoned] [-n 25] [--reviewer] [--attention] [--no-wip] [--detailed]
ger incoming [--attention] [--no-wip] [-f "project:my-repo"]
ger team
ger search "owner:self is:wip" -n 10 --xml
```

### Managing Changes, Attention Set, Hashtags & CI

```bash
ger attention [change-id]
ger attention add user@example.com [-c <change-id>] [-m "Please review"]
ger attention remove user@example.com [-c <change-id>] [-m "Done"]
ger hashtags [change-id] [--add tag] [--remove tag]
ger abandon [change-id] -m "No longer needed"
ger restore [change-id]
ger submit [change-id]
ger set-wip [change-id] [-m "WIP"]
ger set-ready [change-id] [-m "Ready for review"]
ger private [change-id] [--remove] [-m "reason"]
ger topic [change-id] [my-topic | --delete]
ger rebase [change-id] [--base <ref>] [--allow-conflicts]
ger revert [change-id] [-m "reason"] [--topic <topic>]
ger move [change-id] --branch <dest> [-m "reason"] [--keep-votes]
ger cherry-pick [change-id] --branch <dest> [--patchset <n>] [--keep-reviewers]
ger retrigger [change-id]
ger build-status [change-id] [--watch] [--interval 20] [--timeout 1800] [--exit-status]
ger extract-url "build-summary-report" [change-id] | tail -1
ger failures [change-id]
ger doctor [--json|--xml]
```

### Git Workflows & Worktrees

```bash
ger install-hook [--force]
ger push [-b main] [-t my-feature] [-r alice@example.com] [--wip|--ready] [--dry-run]
ger checkout <change-id>[/<patchset>] [--detach]
ger cherry <change-id>[/<patchset>] [--no-commit] [--no-verify]
ger tree setup <change-id>[:<patchset>]
ger trees [--all]
ger tree rebase [--onto origin/main] [-i]
ger tree cleanup [change-id] [--force]
ger open [change-id]
```

### Groups, Projects & Analytics

```bash
ger add-reviewer user@example.com -c 12345 [--cc] [--group] [--notify none]
ger remove-reviewer user@example.com -c 12345
ger projects [--pattern "^canvas-.*"]
ger groups [--pattern "^team-.*"] [--owned] [--project my-proj]
ger groups-show <group-id>
ger groups-members <group-id>
ger analyze [--start-date YYYY-MM-DD] [--end-date YYYY-MM-DD] [--repo proj] [--json|--xml|--markdown|--csv] [--output file]
```
