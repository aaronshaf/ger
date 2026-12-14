# Changelog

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
