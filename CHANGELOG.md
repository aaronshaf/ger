# Changelog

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
