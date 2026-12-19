# Changelog

## 1.6.1

- Fixed a `golangci-lint` finding in the HTTP transport shutdown path and updated the live Gerrit integration test for the 13-tool MCP catalog. Binaries match 1.6.0 in behavior.

## 1.6.0

### MCP

- **Streamable HTTP transport:** `ger mcp --http <addr>` serves `POST /mcp` (JSON or `text/event-stream` responses). It checks `Host` and `Origin`, requires `GER_MCP_TOKEN` as a bearer token off loopback, and caps concurrent requests (`--max-concurrent`) and `events/stream` requests. `--allow-origin` adds trusted browser origins.
- **Extension tools:** `ger mcp --extensions <file>` registers REST-backed tools (for example Gerrit plugin endpoints) from JSON. Templates for the code-owners and tasks plugins are in `docs/mcp-extensions/`.
- **Structured search:** `gerrit_search` accepts `owner`, `reviewer`, `status`, `project`, `branch`, `topic`, `hashtag`, `after`, and `before`; `query` is optional when a filter is set.
- **New change actions:** `gerrit_change_action` supports `set-ready`, `set-wip`, and `revert-submission`.
- **New tools:** `gerrit_reviewers` (list reviewers or suggest them) and `gerrit_bugs`. The tool count is now 13, and 9 are read-only.

### CLI

- **`ger suggest-reviewers`:** suggests reviewers and groups through `GET /changes/{id}/suggest_reviewers` (pretty, `--json`, `--xml`).
- **`ger bugs`:** lists bug references from a change's commit message, with optional `--pattern` regular expressions.

### Packaging

- Added `gemini-extension.json`, `GEMINI.md`, the `gerrit-setup` skill, `docs/mcp-clients.md`, and ADR 0024.

## 1.5.2

### Generalized CI Failure Discovery

- **Generic `ger failures` command:** Removed hardcoded Jenkins host/bot matching in favor of matching any `Verified-1` CI message containing an HTTP(S) URL, with an optional `--author <substring>` filter for targeting specific CI bots.
- **Org-neutral defaults & docs:** Cleaned up example project names and CI test fixtures across docs and tests.

## 1.5.1

### Gerrit-Polite MCP Polling & Lint Cleanups

- **1-HTTP-request event & subscription polling:** Added `ger show --meta-only` (skips patch/comments/diffs; strictly 1 `GetChangeDetail` request) and `ger comments --no-context` (skips per-file `GetFileDiff` fetches), and switched `gerrit.change.updated`, `gerrit.comment.created`, and `resources/subscribe` watchers to use them—eliminating `1+N` diff fan-out on every poll cycle.
- **Server-protection guardrails:** Raised default `--poll-interval` to `30s`, enforced a `5s` CLI minimum floor, capped active `resources/subscribe` URIs (max 16) and concurrent `events/stream` requests (max 4), and added exponential backoff (up to `5m`) on consecutive transient poll errors in both `events/stream` and `resources/subscribe`.
- **Lint cleanups:** Resolved all `golangci-lint` `gosec`, `staticcheck`, and `unused` findings.

## 1.5.0

### MCP Code Mode, Resources, Prompts & Events

- **MCP Code Mode & `gerrit_profiles`:** Added `outputSchema` to all 11 MCP tools (including new read-only `gerrit_profiles` tool), `gerrit://schema/types.d.ts` (`declare namespace gerrit` TypeScript declarations), and `gerrit://schema/tools.json` (machine-readable tool and event schema catalog).
- **MCP Resources, Templates & Subscriptions:** Added static resources (`gerrit://mine`, `gerrit://incoming`, `gerrit://profiles`, `gerrit://schema/types.d.ts`, `gerrit://schema/tools.json`), change templates (`gerrit://changes/{change_id}`, `/diff`, `/comments`, `/files`, `/revisions`, `/file/{path}`, supporting `?profile=<name>`), and `resources/subscribe` / `resources/unsubscribe` polling with `notifications/resources/updated`.
- **MCP Workflow Prompts:** Added `prompts/list` and `prompts/get` for `review-change`, `address-comments`, `summarize-change`, and `triage-incoming`.
- **SEP-3415 MCP Events (`io.modelcontextprotocol/events`):** Advertised the `io.modelcontextprotocol/events` extension capability (`2026-07-28` and earlier negotiated versions `2025-11-25`, `2025-06-18`, `2025-03-26`, `2024-11-05`) and implemented `events/list`, cursor-resilient `events/poll`, and `events/stream` (`notifications/events/event`) for `gerrit.change.updated`, `gerrit.comment.created`, and `gerrit.incoming.updated`.
- **Async Concurrency, Cancellation, Progress & Logging:** Dispatched `tools/call`, `resources/read`, `events/poll`, and `events/stream` concurrently with `notifications/cancelled`, `_meta.progressToken` (`notifications/progress`), and `logging/setLevel` (`notifications/message`).
- **New `ger mcp` flags & live verification:** Added `--read-only` (hide and reject mutating tools) and `--poll-interval` (subscription and event stream cadence), upgraded live local Gerrit MCP integration tests (`integration_full_api_test.go`), and updated plugin metadata and documentation.

## 1.4.0

### Features & reliability

- **Built-in stdio MCP server (`ger mcp`):** Zero-dependency JSON-RPC 2.0 MCP server (`2025-06-18` / `2025-03-26` / `2024-11-05`) exposing 10 typed tools (`gerrit_show`, `gerrit_diff`, `gerrit_cat`, `gerrit_comments`, `gerrit_search`, `gerrit_files`, `gerrit_review`, `gerrit_drafts`, `gerrit_change_action`, `gerrit_api`) with full MCP tool annotations, `structuredContent`, strict `stdout` isolation, panic recovery, and `.claude-plugin/plugin.json` wiring.
- **Multi-host named profiles:** Added backward-compatible `profiles` / `defaultProfile` support in `~/.ger/config.json`, global `--profile <name>` flag (`GER_PROFILE` env var), automatic profile selection matching git remote hostnames, `ger setup --profile <name> [--default]`, `ger profiles [list|use|delete]`, and active profile reporting in `ger doctor`.
- **Grouped `ger --help`:** Organized all top-level commands into five Cobra command groups (*Changes & Review*, *Git & Worktrees*, *CI & Analytics*, *Projects, Accounts & Groups*, *Server Admin, Setup & Raw API*) and updated the `AUTO-DETECTION` help list to cover all v1.3.0 commands.
- **Reliable `ger add-reviewer` & `ger remove-reviewer` exit codes:** Return silent exit code `1` whenever one or more reviewers fail while preserving structured `--json`, `--xml`, and pretty output.
- **Multi-version live Gerrit integration matrix:** Expanded CI and `Makefile` (`make integration-gerrit-matrix`) to run live integration tests against both Gerrit `3.6.8` and `3.11.2`, including live `projects submit-requirements` CRUD verification on Gerrit 3.8+ and live stdio `ger mcp` verification.
- **Zero-gap 100.0% coverage gate & updated docs:** `make cover` and CI enforce 100.0% statement coverage with `0` uncovered statements across all 8 production packages (including `cmd/ger` and `internal/mcp`), and [skills/gerrit-workflow/SKILL.md](skills/gerrit-workflow/SKILL.md) + [README.md](README.md) reflect the full command and MCP surface.

## 1.3.0

### Full Gerrit REST API coverage

- **Generic `ger api` escape hatch:** `ger api [method] <path>` (`-X`, `-d`/`@file`/`@-`, `-q`, `--content-type`, `--raw`, `--anonymous`, `--json`, `--xml`) for calling any Gerrit or plugin REST endpoint directly with automatic auth, XSSI stripping, and retries.
- **Access, Config & Plugins APIs:** Added `ger access`, `ger config` (`info`, `version`, `summary`, `caches`, `tasks`, `top-menus`, `capabilities`, `check-consistency`, `reload`, `index-changes`), and `ger plugins` (`list`, `status`, `enable`, `disable`, `reload`).
- **Accounts & Groups Admin APIs:** Added `ger accounts` (`search`, `get`, `create`, `name`, `status`, `emails`, `ssh-keys`, `gpg-keys`, `prefs`, `diff-prefs`, `edit-prefs`, `watched`, `stars`, `capabilities`, `groups`, `active`, `external-ids`, `http-password`, `index`) and full `ger groups` admin subcommands (`create`, `rename`, `description`, `owner`, `options`, `add-members`, `remove-members`, `subgroups`, `add-subgroups`, `remove-subgroups`, `audit-log`, `index`).
- **Full Projects API:** Expanded `ger projects` with `get`, `create`, `description`, `parent`, `head`, `config`, `children`, `access`, `gc`, `index`, `ban`, `stats`, `branches` (`list`/`get`/`create`/`delete`/`reflog`/`cat`/`mergeable`), `tags` (`list`/`get`/`create`/`delete`), `commits` (`get`/`in`/`files`/`cat`/`cherry-pick`), `dashboards`, `labels`, and `submit-requirements`.
- **Complete Changes & Edits API:** Added `ger create-change`, `ger delete-change`, `ger commit-msg`, `ger edit` (`show`, `put`, `cat`, `delete-file`, `rename`, `restore`, `message`, `publish`, `rebase`, `delete`), `ger blame`, `ger included-in`, `ger messages`, `ger votes`, `ger actions`, `ger description`, `ger ignore`, `ger mark-reviewed`, `ger assignee`, `ger check`, `ger index`, `ger pure-revert`, `ger revert-submission`, `ger rebase-chain`, `ger merge-list`, and `ger archive`.
- **Live local Gerrit/PolyGerrit integration suite:** Expanded `make integration-gerrit` (with optional `portless` HTTPS `.localhost` support) to exercise all 7 official Gerrit REST API namespaces end-to-end against a real local Gerrit 3.6.8 container while keeping unit coverage >96%.

## 1.2.1

### Fixes & verification

- **Broken stdout pipe (`SIGPIPE`) handling:** Ignore `syscall.SIGPIPE` in `cmd/ger/main.go` so piping output to short-lived readers (e.g. `ger cat ... | head`) surfaces `syscall.EPIPE` and exits `0` cleanly instead of terminating with signal 13.
- **95%+ coverage & pressure verification suite:** Raised statement coverage to >95% across every production package (`apperr`, `output`, `git`, `gerrit`, `config`, `cli`), added concurrency/hostile-HTTP/algorithmic pressure tests, credential non-leakage and adversarial CLI validation audits, compiled-binary E2E tests (signals, `SIGPIPE`, real stdin pipes, exit codes, concurrent processes), 2 new config fuzz targets (11 total), and a 95% coverage + fuzz smoke + Windows test-compile gate in CI and `Makefile`.

## 1.2.0

### New commands

- `ger drafts [change-id]` (`add`, `delete`, `publish`): List unpublished drafts across all patchsets, create inline or smart `--reply-to` drafts, delete drafts (with auto-resolved `patch_set`), and publish all drafts across all revisions via `PUBLISH_ALL_REVISIONS`.
- `ger cat [change-id] <file>`: Fetch and print raw file contents at any patchset or parent commit (`--patchset`, `--parent`) without a local checkout.
- `ger revert [change-id]`: Server-side revert of a merged change (`POST /a/changes/{id}/revert`).
- `ger move [change-id] --branch <dest>`: Server-side move of an open change to another destination branch (`POST /a/changes/{id}/move`, with `--keep-votes`).
- `ger cherry-pick [change-id] --branch <dest>`: Server-side Gerrit cherry-pick to another branch (`POST /a/changes/{id}/revisions/{rev}/cherrypick`, distinct from local `ger cherry`).
- `ger private [change-id]` (`--remove`): Mark or unmark a change as private.

### Improvements & fixes

- **`ger comments --ported`:** Fetch comments ported by Gerrit onto the target revision (`GET /revisions/{rev}/ported_comments`) with diff context extracted from that revision.
- **Expanded `ger review` controls:** Added `--drafts keep|publish|publish-all|delete`, `--omit-duplicates`, `--add-attention`, `--remove-attention`, and `--ignore-attention-rules`.
- **Mergeability detection:** `ger show` renders `mergeable` status and `ger submit` inspects `GetMergeable` to report merge conflicts (including conflicting file paths).
- **Bug fixes:** Fixed `ger cherry --no-verify` (using `-c core.hooksPath=<devnull>` instead of unsupported `git cherry-pick --no-verify`), fixed `ger files --json` emitting `null` instead of `[]` on empty changes, and wrapped `os.Stat` errors in `git.HasCommitMsgHook` with `KindGit` (exit code 1).
- **Verification suite:** Added strict `encoding/xml` well-formedness & JSON contract tests across all CLI commands (including adversarial CDATA/control-char/UTF-8 payloads), 9 native Go `Fuzz*` targets, `Makefile` verification targets, and a 90% coverage gate in CI (total coverage >92%).

## 1.1.0

### New commands

- `ger review [change-id]`: Atomic combined review posting votes (`--code-review`, `--verified`, `--label`), message (`-m` or stdin), `--batch` comments/replies, `--ready`/`--wip`, `--notify`, and `--tag` in one Gerrit POST (coalescing current-patchset batch comments with votes).
- `ger attention [change-id]` (`add` / `remove`): Inspect and manage a change's Gerrit attention set.
- `ger revisions [change-id]`: List all patchsets on a change with kind, commit SHA, uploader, timestamp, ref, and description.
- `ger related [change-id]`: Inspect the relation chain (with `[OUTDATED]` patchset warnings) and `submitted_together` stack.
- `ger hashtags [change-id]`: List, add (`--add`), and remove (`--remove`) hashtags on a change.
- `ger doctor`: Non-destructive diagnostic health check covering config permissions, Gerrit auth, server version, git repo/remote, `commit-msg` hook, and `HEAD` `Change-Id`.

### Improvements & fixes

- **Rich `ger show` via `/detail`:** Eliminates redundant `/messages` and `/changes/` round-trips; adds `--no-diff` and `--patchset <n>`; displays patchset counts, WIP/private/submittable status, unresolved comment count, hashtags, labels with votes, submit requirements, attention set, and XML `<diff_context>`.
- **Accurate `ger submit` blockers:** Reads Gerrit's `submit_requirements` (with fallback to legacy label checks) so custom submit requirements (e.g. `QA-Review`, `Lint-Review`) are reported accurately.
- **Full inter-patchset diffs:** `ger diff --base <ps>` now works across all changed files (not just with `--file`), `ConvertToUnifiedDiff` emits proper `@@` hunk headers with 3-line context, and `ger files` adds `--patchset` and `--base`.
- **Threaded `ger comments`:** Visually groups replies under their root comment (`↳`), fixes false `[UNRESOLVED]` tags on already-resolved thread roots, extracts diff context for range-only comments, and adds `--robot` to include robot/CI comments.
- **List triage upgrades:** `ger list`/`mine`/`incoming`/`team` pass `--limit` server-side (`n=`), add `--attention` and `--no-wip`, render inline `[WIP]`/`★`/`💬N` badges, and expose rich metadata in JSON/XML.
- **Rich `ger reviewers`:** Displays non-zero label approvals in pretty output and includes approvals in JSON/XML.
- **Bug fixes:** `LabelInfo.Score()` uses actual vote values from `All` (so `Verified+1` reports `+1` instead of `+2`); rune-safe truncation across comment, git, and analytics formatters.

## 1.0.0

Full rewrite of `ger` in Go as a single static binary (`go install github.com/aaronshaf/ger/cmd/ger@latest`).
The prior npm/Bun v4.x package is retired and remains in git history.
Existing `~/.ger/config.json` configuration (including automatic migration of legacy nested configs and `GERRIT_HOST`/`GERRIT_USERNAME`/`GERRIT_PASSWORD` env vars), CLI commands, flags, Change-Id auto-detection from `HEAD`, and pretty / `--json` / `--xml` output modes are preserved.

### Comment resolution improvements

- **Cross-patchset comments by default:** `ger comments` now queries `GET /a/changes/{id}/comments` across all patchsets instead of only `/revisions/current/comments`, exposes `patch_set` in pretty, `--json`, and `--xml` output, and adds `--patchset <n>` and `--current` filters.
- **Smart `--reply-to <comment-id>`:** `ger comment --reply-to <id>` looks up `<id>` across all patchsets automatically, so `--file` and `--line` are no longer required. Preserves raw Gerrit paths (`/COMMIT_MSG`, `/PATCHSET_LEVEL`), inherits `line`, `range`, and `side`, defaults `unresolved: false`, and posts to `/revisions/<parent.patch_set>/review`.
- **Batch `in_reply_to` in `--batch`:** Batch entries can specify `in_reply_to` to auto-resolve file/line/range/side/`patch_set` (defaulting `unresolved: false`), validates all comment IDs pre-flight before sending any POSTs, and groups review POSTs by target `patch_set`.
- **Thread-aware `ger comments --unresolved`:** Walks `in_reply_to` chains across all patchsets so a thread is treated as unresolved iff the latest comment in that chain has `unresolved: true`.

### Other improvements

- Single static binary with zero runtime dependencies (replaces Bun/TypeScript).
- Bounded concurrent diff context fetching with per-(revision, path) deduplication.
- Retries transient GET errors (429/502/503/504, connection resets) while never retrying write requests.
- Built-in shell completion via `ger completion bash|zsh|fish|powershell`.
- Structured exit codes (`0` OK, `1` error/build failure, `2` config/timeout, `3` auth, `4` network, `5` not found, `64` usage/validation, `70` internal, `74` I/O, `130` interrupted).
