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
- `ger doctor [--json|--xml]` — Run non-destructive diagnostics (config permissions, auth, server version, git repo/remote, commit-msg hook, HEAD Change-Id).

## Viewing Changes & Comments

- `ger show [change-id] [--no-diff] [--patchset <n>] [--json|--xml]` — Show metadata (labels, submit requirements, attention set, hashtags, patchsets), diff, cross-patchset comments, and review messages via `/detail`. Auto-detects `HEAD` Change-Id when omitted.
- `ger diff [change-id] [--file <path>] [--files-only] [--format unified|json|files] [--patchset <n>] [--base <ps>] [--json|--xml]` — Show change, file, or multi-file inter-patchset diff (`--base`).
- `ger cat [change-id] <file> [--patchset <n>] [--parent <n>] [--json|--xml]` — Fetch raw file content at a patchset or parent commit.
- `ger revisions [change-id] [--json|--xml]` — List all patchsets on a change.
- `ger related [change-id] [--patchset <n>] [--json|--xml]` — Show relation chain (with `[OUTDATED]` patchset warnings) and `submitted_together` stack.
- `ger comments [change-id] [--unresolved] [--ported] [--patchset <n>] [--current] [--robot] [--json|--xml]` — Show threaded comments across all patchsets by default with `patch_set`, raw Gerrit paths (`/COMMIT_MSG`, `/PATCHSET_LEVEL`), and diff context. `--unresolved` walks `in_reply_to` chains across patchsets so a thread is unresolved iff the latest comment in that chain has `unresolved: true`. `--ported` fetches Gerrit's ported comments onto the target revision.
- `ger drafts [change-id] [--json|--xml]` (`add`, `delete`, `publish`) — Manage unpublished draft comments across patchsets.
- `ger files [change-id] [--patchset <n>] [--base <ps>] [--json|--xml]` — List changed files (excluding magic Gerrit paths).
- `ger reviewers [change-id] [--json|--xml]` — List reviewers and label approvals on a change.

## Posting Comments, Reviews & Votes

- `ger comment [change-id] [-m <msg>] [--file <path>] [--line <n>] [--side PARENT|REVISION] [--reply-to <comment-id>] [--unresolved] [--batch] [--json|--xml]`
  - Overall comment: `-m "text"` or pipe stdin.
  - Inline comment: `--file <path> --line <n> -m "text" [--unresolved]`.
  - Smart reply: `--reply-to <comment-id> -m "Done"` looks up `<comment-id>` across all patchsets without requiring `--file`/`--line`, preserves `/COMMIT_MSG` and `/PATCHSET_LEVEL`, inherits `line`/`range`/`side`, defaults `unresolved: false`, and posts to `/revisions/<parent.patch_set>/review`.
  - Batch mode (`--batch`): reads JSON array `[...]` or `{"message": "...", "comments": [...]}` from stdin. Supports `in_reply_to` entries (auto-resolving coordinates and defaulting `unresolved: false`), pre-flight validates all IDs before any POST, and groups POSTs by target `patch_set`.
- `ger review [change-id] [-m <msg>] [--code-review <n>] [--verified <n>] [--label <name>=<val> | --label <name> <val>] [--batch] [--drafts keep|publish|publish-all|delete] [--omit-duplicates] [--add-attention <user>] [--remove-attention <user>] [--ignore-attention-rules] [--notify none|owner|owner_reviewers|all] [--ready|--wip] [--tag <tag>] [--json|--xml]` — Post an atomic review combining votes, message, state, drafts, attention updates, and batch comments.
- `ger vote [change-id] [--code-review <n>] [--verified <n>] [--label <name>=<val> | --label <name> <val>] [-m <msg>] [--json|--xml]` — Cast label votes.

## Listing & Searching

- `ger list [--status open|merged|abandoned] [-n <limit>] [--detailed] [--reviewer] [--attention] [--no-wip] [--json|--xml]`
- `ger mine [--status ...] [-n <limit>] [--detailed] [--attention] [--no-wip] [--json|--xml]`
- `ger incoming [--status ...] [-n <limit>] [--detailed] [--attention] [--no-wip] [-f <query>] [--json|--xml]`
- `ger team [--status ...] [-n <limit>] [--detailed] [--attention] [--no-wip] [-f <query>] [--json|--xml]`
- `ger search [query] [-n <limit>] [--json|--xml]`

## Change Lifecycle, Attention Set & Hashtags

- `ger abandon [change-id] [-m <msg>] [--json|--xml]`
- `ger restore [change-id] [-m <msg>] [--json|--xml]`
- `ger set-wip [change-id] [-m <msg>] [--json|--xml]`
- `ger set-ready [change-id] [-m <msg>] [--json|--xml]`
- `ger private [change-id] [--remove] [-m <msg>] [--json|--xml]`
- `ger rebase [change-id] [--base <ref>] [--allow-conflicts] [--json|--xml]`
- `ger revert [change-id] [-m <msg>] [--topic <topic>] [--notify ...] [--json|--xml]`
- `ger move [change-id] --branch <dest> [-m <msg>] [--keep-votes] [--json|--xml]`
- `ger cherry-pick [change-id] --branch <dest> [--patchset <n>] [--base <sha>] [--keep-reviewers] [--allow-conflicts] [--notify ...] [--json|--xml]`
- `ger submit [change-id] [--json|--xml]`
- `ger topic [change-id] [topic] [--delete] [--json|--xml]`
- `ger hashtags [change-id] [--add <tag>...] [--remove <tag>...] [--json|--xml]`
- `ger attention [change-id] [--json|--xml]`
- `ger attention add <user> [-c <change-id>] [-m <reason>] [--notify ...] [--json|--xml]`
- `ger attention remove <user> [-c <change-id>] [-m <reason>] [--notify ...] [--json|--xml]`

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
