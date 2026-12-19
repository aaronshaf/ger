---
name: gerrit-workflow
description: Work with Gerrit through the ger CLI. Use when reviewing changes, posting comments or votes, managing patchsets, checking out or pushing code, reading or editing change content, administering projects, accounts, groups, plugins, or the server, or calling any Gerrit REST endpoint. Covers the full ger command surface, including ger api for raw REST calls.
allowed-tools: Bash, Read, Write, Edit, Grep, Glob
---

# Gerrit Workflow with ger CLI

Use the `ger` Go CLI to work with Gerrit. Run `ger <command> --help` for flags on any command.

## Prerequisites

```bash
go install github.com/aaronshaf/ger/cmd/ger@latest
ger setup                  # writes ~/.ger/config.json
ger status                 # verify the connection
ger doctor                 # auth, server version, git remote, commit-msg hook, HEAD Change-Id
```

You can also set `GERRIT_HOST`, `GERRIT_USERNAME`, and `GERRIT_PASSWORD` instead of the config file.

## Output formats

- `--json`: structured JSON for scripts.
- `--xml`: XML with CDATA-wrapped content, built for LLM input.
- (default): human-readable terminal output.

`--json` and `--xml` cannot be combined. Do not parse pretty output. Use `--json` or `--xml`.

When you omit `[change-id]`, most commands read the `Change-Id:` footer in `HEAD`. Change IDs can be numeric or `project~branch~Change-Id`.

Exit codes: `0` success, `1` error or build failure, `2` config or timeout, `3` auth, `4` network, `5` not found, `64` usage or validation, `70` internal, `74` I/O, `130` interrupted.

## Viewing changes

```bash
ger show [change-id] [--no-diff] [--patchset <n>]    # metadata, labels, submit requirements, diff, comments
ger diff [change-id] [--file <path>] [--files-only] [--patchset <n>] [--base <ps>]
ger files [change-id] [--patchset <n>] [--base <ps>]
ger cat [change-id] <file> [--patchset <n>] [--parent <n>]   # file contents without a checkout
ger revisions [change-id]                             # all patchsets
ger related [change-id]                               # relation chain and submitted-together stack
ger reviewers [change-id]
ger blame [change-id] <file> [--patchset <n>] [--base]
ger included-in [change-id]                           # branches and tags that contain the change
ger actions [change-id] [--patchset <n>]
ger description [change-id] [--patchset <n>] [--set <desc>]
```

## Comments and drafts

Comments span all patchsets by default and group replies under their thread.

```bash
ger comments [change-id]                  # threaded, all patchsets
ger comments [change-id] --unresolved     # thread-aware: unresolved if the latest reply says so
ger comments [change-id] --ported         # comments ported onto the target revision
ger comments [change-id] --patchset 2 | --current | --robot
ger comments [change-id] --json           # raw paths (/COMMIT_MSG, /PATCHSET_LEVEL) and IDs

ger drafts [change-id]
ger drafts add [change-id] --file a.go --line 10 -m "Draft note"
ger drafts delete <draft-id> [-c <change-id>]
ger drafts publish [change-id] [-m "Publishing drafts"]
```

## Posting comments and replies

```bash
ger comment [change-id] -m "Overall comment"
echo "Review notes" | ger comment [change-id]
ger comment [change-id] --file src/api/client.go --line 42 -m "Inline note" [--unresolved]

# Reply to any comment ID on any patchset. No --file or --line needed.
ger comment [change-id] --reply-to <comment-id> -m "Done"
ger comment [change-id] --reply-to <comment-id> --unresolved -m "Follow-up question"

# Batch replies and inline comments, as JSON on stdin
echo '[
  {"in_reply_to": "37935b71_9e79a76c", "message": "Done"},
  {"file": "src/main.go", "line": 42, "message": "Extract a helper", "unresolved": true}
]' | ger comment [change-id] --batch
```

`--reply-to` and `in_reply_to` fill in the file, line, range, side, and patchset from the parent comment. Batch input is checked before any POST is sent.

## Voting and atomic reviews

```bash
ger vote [change-id] --code-review 2
ger vote [change-id] --verified 1 -m "Looks good"
ger vote [change-id] --label API-Review=1

# One POST: votes, message, batch comments, drafts, attention, and state
ger review [change-id] --code-review 2 --verified 1 -m "LGTM" \
  [--drafts keep|publish|publish-all|delete] [--omit-duplicates] [--notify none]
echo '[{"in_reply_to":"37935b71_9e79a76c","message":"Done"}]' \
  | ger review [change-id] --batch --ready -m "Addressed feedback"

ger votes [change-id] <reviewer>                      # read individual votes
ger votes delete [change-id] <reviewer> <label>
```

`--add-attention` and `--remove-attention` take a user and repeat. `--ready` marks a WIP change ready in the same call.

## Listing and searching

```bash
ger mine [--attention] [--no-wip]
ger incoming [--attention] [--no-wip] [-f "project:my-repo"]
ger list [--status open|merged|abandoned] [-n 25] [--reviewer] [--attention] [--no-wip] [--detailed]
ger team
ger search "owner:self status:open" -n 10 --xml
```

## Changing change state

```bash
ger set-wip [change-id] [-m "WIP"]          ger set-ready [change-id] [-m "Ready"]
ger abandon [change-id] -m "No longer needed"
ger restore [change-id] [-m "reason"]
ger submit [change-id]
ger private [change-id] [--remove] [-m "reason"]
ger topic [change-id] [my-topic | --delete]
ger hashtags [change-id] [--add <tag>] [--remove <tag>]
ger rebase [change-id] [--base <ref>] [--allow-conflicts]
ger revert [change-id] [-m "reason"] [--topic <topic>]          # server-side revert
ger move [change-id] --branch <dest> [-m "reason"] [--keep-votes]
ger cherry-pick [change-id] --branch <dest> [--patchset <n>] [--keep-reviewers]
ger pure-revert [change-id]          ger revert-submission [change-id]
ger rebase-chain [change-id]         ger merge-list [change-id]
ger mark-reviewed [change-id] [--unreviewed]
ger ignore [change-id] [--unignore]
ger assignee [change-id] [--set <user> | --delete]
ger check [change-id] [--fix]        ger index [change-id]
ger archive [change-id] [--format tgz|tar|tbz2|txz|zip] [-o <file>]
```

Attention set:

```bash
ger attention [change-id]
ger attention add <user> [-c <change-id>] [-m "Please review"]
ger attention remove <user> [-c <change-id>] [-m "Done"]
```

## Creating and editing changes

```bash
ger create-change --project <p> --branch <b> --subject <s>
ger delete-change [change-id]
ger commit-msg [change-id] [--set <msg>]
ger messages [change-id] [get|delete] [msg-id]
```

`ger edit` works on the change's edit, a draft of the next patchset:

```bash
ger edit show [change-id]
ger edit put [change-id] <file> < new-content.txt    # or --data / --input
ger edit cat [change-id] <file>
ger edit delete-file [change-id] <file>
ger edit rename [change-id] <old> <new>
ger edit restore [change-id] <file>
ger edit message [change-id]
ger edit rebase [change-id]
ger edit publish [change-id]
ger edit delete [change-id]
```

## CI and build status

```bash
ger build-status [change-id] [--watch] [--interval 20] [--timeout 1800] [--exit-status]
ger failures [change-id]
ger extract-url "build-summary-report" [change-id] | tail -1
ger retrigger [change-id]
```

## Git workflows and worktrees

```bash
ger install-hook [--force]                             # add the Change-Id commit-msg hook
ger push [-b main] [-t my-feature] [-r alice@example.com] [--wip|--ready] [--dry-run]
ger checkout <change-id>[/<patchset>] [--detach]
ger cherry <change-id>[/<patchset>] [--no-commit] [--no-verify]
ger tree setup <change-id>[:<patchset>]                # worktree for a change
ger trees [--all]
ger tree rebase [--onto origin/main] [-i]
ger tree cleanup [change-id] [--force]
ger open [change-id]
```

Run `ger push --dry-run` first when you are unsure which ref ger will update.

## Reviewers, groups, and analytics

```bash
ger add-reviewer <user-or-group...> -c <change-id> [--cc] [--group] [--notify none|owner|owner_reviewers|all]
ger remove-reviewer <user...> -c <change-id>
ger groups-show <group-id>
ger groups-members <group-id>
ger analyze [--start-date YYYY-MM-DD] [--end-date YYYY-MM-DD] [--repo <proj>] \
  [--json|--xml|--markdown|--csv] [--output <file>]
```

`ger add-reviewer` reports each reviewer's result in JSON, XML, or pretty output. Check each result's status. The exit code alone does not show which reviewers failed.

## Projects admin

```bash
ger projects [--pattern "^app-.*"]
ger projects get|children|access|config|stats <project>
ger projects create <project> [--parent <p>] [--description <d>]
ger projects description|parent|head <project> [value]
ger projects gc|index <project>
ger projects ban <project> <commit>...
ger projects branches list|get|create|delete|reflog|cat|mergeable <project> ...
ger projects tags list|get|create|delete <project> ...
ger projects commits get|in|files|cat|cherry-pick <project> ...
ger projects dashboards|labels|submit-requirements <project> ...
```

Run `ger projects <subcommand> --help` for the arguments of each.

## Accounts admin

```bash
ger accounts search <query>
ger accounts get|create|name|status|active <id> ...
ger accounts emails|ssh-keys|gpg-keys|external-ids <id> ...
ger accounts prefs|diff-prefs|edit-prefs <id>
ger accounts watched|stars|capabilities|groups|http-password|index <id>
```

## Groups admin

```bash
ger groups [--pattern "^team-.*"] [--owned] [--project my-proj]
ger groups create|rename|description|owner|options <group-id> ...
ger groups add-members|remove-members <group-id> <user...>
ger groups subgroups|add-subgroups|remove-subgroups <group-id> ...
ger groups audit-log|index <group-id>
```

## Server admin and plugins

```bash
ger access --project <name>...                  # access rights for one or more projects
ger config info|version|summary|caches|tasks|top-menus|capabilities
ger config check-consistency | reload | index-changes <change>...
ger plugins list|status|enable|disable|reload <name>
```

## Raw REST API

`ger api` calls any Gerrit or plugin endpoint with the configured auth, `/a/` prefix, XSSI stripping, and retries on transient GET errors. Write requests are never retried.

```bash
ger api /changes/12345/detail
ger api -X POST /changes/12345/topic -d '{"topic":"my-topic"}'
ger api -X PUT /projects/my-proj/description -d @desc.txt --content-type text/plain
ger api -q q=status:open -q n=5 /changes/
ger api --raw /config/server/version           # keep the XSSI prefix, skip pretty-printing
ger api --anonymous /config/server/version     # no auth and no /a/ prefix
```

- `-X`, `--method`: `GET` (default), `POST`, `PUT`, `DELETE`, `HEAD`, or `PATCH`.
- `-d`, `--data`: inline body, `@file`, or `@-` for stdin.
- `--content-type`: body media type. Defaults to `application/json`.
- `-q`, `--query`: `key=value` query parameter. Repeat for more.

Use a named command when one exists. Use `ger api` for endpoints without a wrapper.

## Multi-host profiles and MCP server

`ger` supports multiple named Gerrit hosts in `~/.ger/config.json` without breaking single-host configs:

```bash
ger setup --profile work --default         # save a named profile
ger profiles                               # list named profiles (passwords never printed)
ger profiles use work                      # set default profile
ger profiles delete old-host               # delete a named profile
ger --profile aosp mine                    # override per invocation (or set GER_PROFILE)
```

When `--profile` and `GER_PROFILE` are unset inside a git repo, `ger` automatically matches your git remote hostname against configured profiles.

For native MCP clients, `ger mcp [--read-only] [--poll-interval 30s] [--http 127.0.0.1:8787] [--extensions file.json]` runs a built-in JSON-RPC 2.0 MCP server (stdio, or Streamable HTTP with `--http`) (protocol versions `2024-11-05` through `2026-07-28`; minimum `--poll-interval 5s`, zero idle polling, lightweight 1-request polling with exponential backoff, max 16 subscriptions / 4 concurrent streams):

- **13 typed tools** (`gerrit_show`, `gerrit_diff`, `gerrit_cat`, `gerrit_comments`, `gerrit_search`, `gerrit_files`, `gerrit_review`, `gerrit_drafts`, `gerrit_change_action`, `gerrit_reviewers`, `gerrit_bugs`, `gerrit_api`, `gerrit_profiles`): each supports optional `profile` and `work_dir` arguments and provides `outputSchema` + `structuredContent`. Use `--read-only` to hide and block write tools.
- **Code Mode declarations:** Read `gerrit://schema/types.d.ts` for `declare namespace gerrit` TypeScript interfaces/functions or `gerrit://schema/tools.json` for the JSON tool and event catalog.
- **Resources & subscriptions:** Read `gerrit://mine`, `gerrit://incoming`, `gerrit://profiles`, and `gerrit://changes/{change_id}` (plus `/diff`, `/comments`, `/files`, `/revisions`, `/file/{path}`, with optional `?profile=<name>`), or subscribe via `resources/subscribe` (`notifications/resources/updated`).
- **Workflow prompts:** `review-change`, `address-comments`, `summarize-change`, and `triage-incoming`.
- **MCP Events (`io.modelcontextprotocol/events`, SEP-3415):** `events/list`, `events/poll`, and `events/stream` (`notifications/events/event`) for `gerrit.change.updated`, `gerrit.comment.created`, and `gerrit.incoming.updated` with cursor-resilient polling.

- **New CLI commands:** `ger suggest-reviewers [change-id] -q <text> [--limit n]` suggests reviewers and groups; `ger bugs [change-id] [--pattern <regex>]...` lists bug references (`Bug:`/`Fixes:`/`Closes:` footers and Jira-style keys) from the commit message.

Note: `ger add-reviewer` exits with code `1` when one or more reviewers fail to be added, while still emitting complete `--json`/`--xml`/pretty per-reviewer results.

## Safety notes for agents

- Read before you write. Run `ger show` or `ger comments` before you vote, reply, or change state.
- Confirm with the user before any command that changes server state: votes, submits, abandons, reverts, and every `projects`, `accounts`, `groups`, `plugins`, and `config reload` write.
- Confirm the target server and change before you run `ger api -X POST|PUT|DELETE`.
- Do not put credentials in command lines. Let `ger` read them from `~/.ger/config.json` or the `GERRIT_*` variables.
