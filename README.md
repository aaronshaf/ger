# ger

Fast, API-driven Gerrit Code Review CLI. A single static Go binary with human-readable, `--json`, and LLM-friendly `--xml` output modes.

## Quick Start

```bash
# 1. Install ger (requires Go 1.23+; ensure $(go env GOPATH)/bin is on PATH)
go install github.com/aaronshaf/ger/cmd/ger@latest

# 2. Configure Gerrit credentials (~/.ger/config.json)
ger setup

# 3. Verify connection
ger status

# 4. Inspect changes
ger mine
ger incoming
ger show 12345
```

## Installation

```bash
go install github.com/aaronshaf/ger/cmd/ger@latest
ger --version
```

Prebuilt static binaries for macOS, Linux, and Windows are also available on the [Releases](https://github.com/aaronshaf/ger/releases) page.

### Configuration

Credentials are stored in `~/.ger/config.json` (mode `0600`). Create the file with `ger setup`, manage multiple Gerrit hosts with named profiles (`ger setup --profile <name> [--default]`, `ger profiles [list|use|delete]`, global `--profile <name>` / `GER_PROFILE`, or automatic matching by git remote hostname), or supply credentials through environment variables:

- `GERRIT_HOST`
- `GERRIT_USERNAME`
- `GERRIT_PASSWORD`

Run `ger status` to confirm the connection and `ger doctor` to check auth, active profile, server version, the git remote, the `commit-msg` hook, and the `HEAD` Change-Id.

### Built-in MCP Server (`ger mcp`)

`ger` includes a zero-dependency Model Context Protocol (MCP) server (stdio, or Streamable HTTP with `--http`) (supporting protocol versions `2024-11-05` through `2026-07-28`) for AI coding clients (Claude Code, Cursor, T3 Code, Codex, etc.):

```json
{
  "mcpServers": {
    "ger": {
      "command": "ger",
      "args": ["mcp"]
    }
  }
}
```

Flags:
- `--read-only`: expose only read-only tools in `tools/list` and reject mutating `tools/call` requests (pass `"args": ["mcp", "--read-only"]` for read-only agents).
- `--http <addr>`: serve Streamable HTTP (`POST /mcp`) instead of stdio, for example `ger mcp --http 127.0.0.1:8787`. Requests must come from a loopback `Host`; set `GER_MCP_TOKEN` to require a bearer token (mandatory off loopback). `--allow-origin <origin>` adds a browser origin and `--max-concurrent <n>` caps simultaneous requests (default 8). See [docs/mcp-clients.md](docs/mcp-clients.md).
- `--extensions <file>`: add REST-backed tools, such as Gerrit plugin endpoints, from a JSON file. See [docs/mcp-extensions](docs/mcp-extensions/README.md).
- `--poll-interval <duration>`: polling interval for resource subscriptions (`resources/subscribe`) and `events/stream` (default `30s`, minimum `5s`). Idle `ger mcp` performs zero background polling; active subscriptions (max 16) and streams (max 4) use 1-HTTP-request lightweight checks (`--meta-only` / `--no-context`) with exponential backoff up to `5m` on errors.

Capabilities:
- **13 typed, Code Mode–ready tools:** `gerrit_show`, `gerrit_diff`, `gerrit_cat`, `gerrit_comments`, `gerrit_search` (raw query or structured `owner`/`status`/`project`/`after` filters), `gerrit_files` (files, revisions, and related changes), `gerrit_review`, `gerrit_drafts`, `gerrit_change_action` (including `set-ready`, `set-wip`, and `revert-submission`), `gerrit_reviewers` (list or suggest), `gerrit_bugs`, `gerrit_api`, and `gerrit_profiles`. Every tool includes MCP tool annotations, a JSON `outputSchema`, and `structuredContent`.
- **Code Mode schema & TypeScript declarations:** Read `gerrit://schema/types.d.ts` for generated `declare namespace gerrit` TypeScript definitions or `gerrit://schema/tools.json` for the machine-readable catalog of tool schemas and event types.
- **MCP Resources & Subscriptions:** Static resources (`gerrit://mine`, `gerrit://incoming`, `gerrit://profiles`, `gerrit://schema/types.d.ts`, `gerrit://schema/tools.json`) and change templates (`gerrit://changes/{change_id}`, `/diff`, `/comments`, `/files`, `/revisions`, `/file/{path}`; all supporting `?profile=<name>`), plus `resources/subscribe` / `resources/unsubscribe` emitting `notifications/resources/updated`.
- **MCP Workflow Prompts:** `review-change`, `address-comments`, `summarize-change`, and `triage-incoming`.
- **MCP Events (`io.modelcontextprotocol/events`, SEP-3415):** `events/list`, `events/poll`, and `events/stream` (`notifications/events/event`) for `gerrit.change.updated`, `gerrit.comment.created`, and `gerrit.incoming.updated` with cursor-resilient incremental polling.
- **Concurrency, Cancellation, Progress & Logging:** `tools/call`, `resources/read`, `events/poll`, and `events/stream` execute concurrently; supports `notifications/cancelled`, `_meta.progressToken` (`notifications/progress`), and `logging/setLevel` (`notifications/message`).

## Key Features

- **Cross-patchset threaded comments by default:** `ger comments` queries `GET /a/changes/{id}/comments` across all patchsets, groups replies visually under their root comment, exposes `patch_set` in pretty/JSON/XML output, and supports `--patchset <n>`, `--current`, `--robot`, and thread-aware `--unresolved`.
- **Smart `--reply-to <comment-id>`:** `ger comment --reply-to <id> -m "Done"` looks up the parent comment across all patchsets without requiring `--file` or `--line`, preserves raw Gerrit paths (`/COMMIT_MSG`, `/PATCHSET_LEVEL`), inherits `line`/`range`/`side`, defaults `unresolved: false`, and posts to the parent's patchset revision.
- **Batch comments & atomic reviews:** `ger comment --batch` and `ger review` combine votes, overall message, ready/WIP state, notification control, and `in_reply_to`/inline batch comments with pre-flight ID validation and per-patchset POST grouping.
- **Rich Gerrit metadata & stacks:** `/detail`-backed `ger show` (with submit requirements, labels, attention set, `--no-diff`, `--patchset`), multi-file inter-patchset `ger diff --base <ps>`, `ger revisions`, `ger related`, `ger attention`, `ger hashtags`, and `ger doctor`.
- **Change-Id auto-detection:** Omit `<change-id>` to auto-detect from the `Change-Id:` footer in `HEAD`.
- **Full Gerrit REST API coverage:** Commands for changes, edits, projects, accounts, groups, access, server config, and plugins. `ger api [method] <path>` calls any other Gerrit or plugin endpoint with the configured auth, retries, and XSSI handling. See the [bundled skill](skills/gerrit-workflow/SKILL.md) for the full command list.
- **Output formats:** Default pretty terminal output, `--json`, and `--xml` (CDATA-wrapped for LLMs).

## Common Commands

```bash
# View change details, diffs, files, file contents, revisions, stacks, reviewers
ger show [change-id] [--no-diff] [--patchset <n>] [--json|--xml]
ger diff [change-id] [--file <path>] [--files-only] [--patchset <n>] [--base <ps>] [--json|--xml]
ger cat [change-id] <file> [--patchset <n>] [--parent <n>] [--json|--xml]
ger revisions [change-id] [--json|--xml]
ger related [change-id] [--patchset <n>] [--json|--xml]
ger files [change-id] [--patchset <n>] [--base <ps>] [--json|--xml]
ger reviewers [change-id] [--json|--xml]

# View comments & drafts across all patchsets
ger comments [change-id]                       # all patchsets, threaded
ger comments [change-id] --unresolved          # thread-aware across patchsets
ger comments [change-id] --ported              # comments ported onto target revision
ger comments [change-id] --patchset 2          # specific patchset
ger comments [change-id] --current             # current patchset only
ger comments [change-id] --robot               # include robot/CI comments
ger drafts [change-id]                         # list unpublished drafts
ger drafts add [change-id] --file a.go --line 10 -m "Draft note"
ger drafts delete <draft-id> [-c <change-id>]
ger drafts publish [change-id] [-m "Publishing drafts"]

# Post comments, replies, batch reviews, and atomic reviews
ger comment [change-id] -m "LGTM"
echo "Review notes" | ger comment [change-id]
ger comment [change-id] --file src/main.go --line 42 -m "Consider renaming"
ger comment [change-id] --reply-to <comment-id> -m "Done"
ger comment [change-id] --reply-to <comment-id> --unresolved -m "Follow-up?"
echo '[{"in_reply_to":"<id>","message":"Done"},{"file":"a.go","line":10,"message":"Nit"}]' | ger comment [change-id] --batch
ger review [change-id] --code-review 2 --verified 1 -m "LGTM" [--batch] [--drafts keep|publish|publish-all|delete] [--omit-duplicates] [--notify none] [--ready|--wip]

# Vote and manage change state, attention set, and hashtags
ger vote [change-id] --code-review 2 --verified 1 -m "LGTM"
ger vote [change-id] --label API-Review=1
ger attention [change-id]
ger attention add <user> [-c <change-id>] [-m "Please review"]
ger attention remove <user> [-c <change-id>] [-m "Done"]
ger hashtags [change-id] [--add <tag>] [--remove <tag>]
ger set-wip [change-id] [-m "WIP"]
ger set-ready [change-id] [-m "Ready"]
ger private [change-id] [--remove] [-m "reason"]
ger rebase [change-id] [--base <ref>] [--allow-conflicts]
ger revert [change-id] [-m "reason"] [--topic <topic>]
ger move [change-id] --branch <dest> [-m "reason"] [--keep-votes]
ger cherry-pick [change-id] --branch <dest> [--patchset <n>] [--keep-reviewers]
ger submit [change-id]
ger abandon [change-id] [-m "reason"]
ger restore [change-id] [-m "reason"]
ger topic [change-id] [topic | --delete]

# List & search
ger list [--status open|merged|abandoned] [-n 25] [--reviewer] [--attention] [--no-wip] [--detailed]
ger mine [--attention] [--no-wip]
ger incoming [--attention] [--no-wip] [-f "project:my-repo"]
ger team
ger search "owner:self status:open" -n 10

# Diagnostics & status
ger status [--json|--xml]
ger doctor [--json|--xml]

# CI & build status
ger build-status [change-id] [--watch] [--interval 10] [--timeout 1800] [--exit-status]
ger extract-url "build-summary-report" [change-id] [--include-comments] [--regex]
ger failures [change-id]
ger retrigger [change-id]

# Git workflows & worktrees
ger install-hook [--force]
ger push [-b <branch>] [-t <topic>] [-r <email>] [--cc <email>] [--wip|--ready] [--dry-run]
ger checkout <change-id>[/<patchset>] [--detach] [--remote <name>]
ger cherry <change-id>[/<patchset>] [-n|--no-commit] [--no-verify]
ger tree setup <change-id>[:<patchset>]
ger trees [--all]
ger tree rebase [--onto <ref>] [-i]
ger tree cleanup [change-id] [--force]
ger open [change-id]

# Projects, groups, accounts, admin & raw API
ger projects [get|create|description|parent|head|config|children|access|gc|index|ban|stats]
ger projects branches [list|get|create|delete|reflog|cat|mergeable]
ger projects tags [list|get|create|delete]
ger projects commits [get|in|files|cat|cherry-pick]
ger projects [dashboards|labels|submit-requirements] ...
ger groups [create|rename|description|owner|options|add-members|remove-members|subgroups|audit-log|index]
ger accounts [search|get|create|name|status|emails|ssh-keys|gpg-keys|prefs|diff-prefs|edit-prefs|watched|stars|capabilities|groups|active|external-ids|http-password|index]
ger access --project <name>...
ger config [info|version|summary|caches|tasks|top-menus|capabilities|check-consistency|reload|index-changes]
ger plugins [list|status|enable|disable|reload]
ger api [METHOD] <path> [-d <data|@file|@->] [-q key=val] [--raw] [--anonymous]

# Extended change & edit operations
ger create-change --project <p> --branch <b> --subject <s>
ger delete-change [change-id]
ger commit-msg [change-id] [--set <msg>]
ger edit [show|put|cat|delete-file|rename|restore|message|publish|rebase|delete]
ger blame [change-id] <file> [--patchset <n>] [--base]
ger included-in [change-id]
ger messages [change-id] [get|delete]
ger votes [change-id] <reviewer> | ger votes delete [change-id] <reviewer> <label>
ger actions [change-id] [--patchset <n>]
ger description [change-id] [--patchset <n>] [--set <desc>]
ger ignore [change-id] [--unignore]
ger mark-reviewed [change-id] [--unreviewed]
ger assignee [change-id] [--set <user>|--delete]
ger check [change-id] [--fix] | ger index [change-id]
ger pure-revert [change-id] | ger revert-submission [change-id] | ger rebase-chain [change-id]
ger merge-list [change-id] | ger archive [change-id] [--format tgz|tar|zip] [-o <file>]

# Reviewers & analytics
ger groups-show <group-id>
ger groups-members <group-id>
ger add-reviewer <reviewers...> [-c <change-id>] [--cc] [--group] [--notify <level>]
ger remove-reviewer <reviewers...> [-c <change-id>] [--notify <level>]
ger analyze [--start-date YYYY-MM-DD] [--end-date YYYY-MM-DD] [--repo <proj>] [--json|--xml|--markdown|--csv] [--output <file>]

# Shell completions
ger completion zsh > "${fpath[1]}/_ger"
```

## Testing

```bash
make cover                     # unit tests; fails on any uncovered statement (100.0% gate)
make integration-gerrit        # boot a disposable local Gerrit 3.6.8 container and run live tests
make integration-gerrit-latest # run live tests against local Gerrit 3.11.2
make integration-gerrit-matrix # run live tests against both Gerrit 3.6.8 and 3.11.2
```

`make integration-gerrit` uses a local container only. It never contacts a remote Gerrit server.

## Documentation

- [Development Guide](DEVELOPMENT.md)
- [Bundled agent skill](skills/gerrit-workflow/SKILL.md)
- [Changelog](CHANGELOG.md)
- [Agent Instructions](CLAUDE.md)

## License

MIT
