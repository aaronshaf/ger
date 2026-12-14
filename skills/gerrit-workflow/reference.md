# ger CLI Command Reference

Complete reference for the `ger` Go CLI.

## Global Flags

- `-h, --help` — Show help for a command
- `-v, --version` — Print installed version

## Output Formats

Most commands support:
- `--json` — Structured JSON output
- `--xml` — XML output with CDATA-wrapped content
- (default) — Human-readable terminal output

`--json` and `--xml` are mutually exclusive (exit code 64).

## Exit Codes

| Code | Meaning |
| --- | --- |
| 0 | Success |
| 1 | General / git error, or `build-status --exit-status` failure |
| 2 | Configuration error, or `build-status --watch` timeout |
| 3 | Authentication error, or `build-status` API/network error |
| 4 | Network error |
| 5 | Resource or comment ID not found |
| 64 | Usage or validation error |
| 70 | Internal error |
| 74 | Output write error |
| 130 | Interrupted (Ctrl-C) |

## Setup & Status

- `ger setup` (alias: `ger init`) — Interactive setup writing `~/.ger/config.json` (mode `0600`). Also supports `GERRIT_HOST`, `GERRIT_USERNAME`, `GERRIT_PASSWORD` env vars.
- `ger status [--json|--xml]` — Verify Gerrit credentials and connectivity.

## Viewing Changes & Comments

- `ger show [change-id] [--json|--xml]` — Show metadata, diff, cross-patchset comments, and review messages. Auto-detects `HEAD` Change-Id when omitted.
- `ger diff [change-id] [--file <path>] [--files-only] [--format unified|json|files] [--patchset <n>] [--base <ps>] [--json|--xml]` — Show change or file diff.
- `ger comments [change-id] [--unresolved] [--patchset <n>] [--current] [--json|--xml]` — Show comments across all patchsets by default with `patch_set`, raw Gerrit paths (`/COMMIT_MSG`, `/PATCHSET_LEVEL`), and diff context. `--unresolved` walks `in_reply_to` chains across patchsets so a thread is unresolved iff the latest comment in that chain has `unresolved: true`.
- `ger files [change-id] [--json|--xml]` — List changed files (excluding magic Gerrit paths).
- `ger reviewers [change-id] [--json|--xml]` — List reviewers on a change.

## Posting Comments & Votes

- `ger comment [change-id] [-m <msg>] [--file <path>] [--line <n>] [--side PARENT|REVISION] [--reply-to <comment-id>] [--unresolved] [--batch] [--json|--xml]`
  - Overall comment: `-m "text"` or pipe stdin.
  - Inline comment: `--file <path> --line <n> -m "text" [--unresolved]`.
  - Smart reply: `--reply-to <comment-id> -m "Done"` looks up `<comment-id>` across all patchsets without requiring `--file`/`--line`, preserves `/COMMIT_MSG` and `/PATCHSET_LEVEL`, inherits `line`/`range`/`side`, defaults `unresolved: false`, and posts to `/revisions/<parent.patch_set>/review`.
  - Batch mode (`--batch`): reads JSON array `[...]` or `{"message": "...", "comments": [...]}` from stdin. Supports `in_reply_to` entries (auto-resolving coordinates and defaulting `unresolved: false`), pre-flight validates all IDs before any POST, and groups POSTs by target `patch_set`.
- `ger vote [change-id] [--code-review <n>] [--verified <n>] [--label <name>=<val> | --label <name> <val>] [-m <msg>] [--json|--xml]` — Cast label votes.

## Listing & Searching

- `ger list [--status open|merged|abandoned] [-n <limit>] [--detailed] [--reviewer] [--json|--xml]`
- `ger mine [--status ...] [-n <limit>] [--detailed] [--json|--xml]`
- `ger incoming [--status ...] [-n <limit>] [--detailed] [--all-verified] [-f <query>] [--json|--xml]`
- `ger team [--status ...] [-n <limit>] [--detailed] [--all-verified] [-f <query>] [--json|--xml]`
- `ger search [query] [-n <limit>] [--json|--xml]`

## Change Lifecycle

- `ger abandon [change-id] [-m <msg>] [--json|--xml]`
- `ger restore [change-id] [-m <msg>] [--json|--xml]`
- `ger set-wip [change-id] [-m <msg>] [--json|--xml]`
- `ger set-ready [change-id] [-m <msg>] [--json|--xml]`
- `ger rebase [change-id] [--base <ref>] [--allow-conflicts] [--json|--xml]`
- `ger submit [change-id] [--json|--xml]`
- `ger topic [change-id] [topic] [--delete] [--json|--xml]`

## CI & Build Helpers

- `ger build-status [change-id] [--watch] [-i <sec>] [--timeout <sec>] [--exit-status]` — Emits `{"state":"pending|running|success|failure|not_found"}`.
- `ger extract-url <pattern> [change-id] [--include-comments] [--regex] [--json|--xml]`
- `ger failures [change-id] [--json|--xml]`
- `ger retrigger [change-id] [--json|--xml]`

## Git, Worktrees & Browser

- `ger install-hook [--force] [--json|--xml]`
- `ger push [-b <branch>] [-t <topic>] [-r <email>] [--cc <email>] [--wip|--draft|--ready] [--hashtag <tag>] [--private] [--dry-run]`
- `ger checkout <change-id>[/<patchset>] [--detach] [--remote <name>]`
- `ger cherry <change-id>[/<patchset>] [-n|--no-commit] [--no-verify] [--remote <name>]`
- `ger tree setup <change-id>[:<patchset>] [--json|--xml]`
- `ger trees [--all] [--json|--xml]`
- `ger tree rebase [--onto <ref>] [-i|--interactive] [--json|--xml]`
- `ger tree cleanup [change-id] [--force] [--json|--xml]`
- `ger workspace <change-id>[:<patchset>] [--json|--xml]` (deprecated alias for `ger tree setup`)
- `ger open [change-id]`

## Reviewers, Projects, Groups, Analytics & Maintenance

- `ger add-reviewer <reviewers...> [-c <change-id>] [--cc] [--group] [--notify none|owner|owner_reviewers|all] [--json|--xml]`
- `ger remove-reviewer <reviewers...> [-c <change-id>] [--notify ...] [--json|--xml]`
- `ger projects [--pattern <regex>] [--json|--xml]`
- `ger groups [--pattern <regex>] [--owned] [--project <name>] [--user <account>] [--limit <n>] [--json|--xml]`
- `ger groups-show <group-id> [--json|--xml]`
- `ger groups-members <group-id> [--json|--xml]`
- `ger analyze [--start-date YYYY-MM-DD] [--end-date YYYY-MM-DD] [--repo <project>] [--json|--xml|--markdown|--csv] [--output <file>]`
- `ger update [--skip-pull]`
- `ger completion bash|zsh|fish|powershell`
