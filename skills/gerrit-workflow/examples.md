# ger CLI Examples

## Inspecting Changes and Comments

```bash
# Inspect full change info (auto-detects Change-Id from HEAD)
ger show --xml

# Extract subject and status with jq
ger show 12345 --json | jq -r '.change | "\(.number): \(.subject) (\(.status))"'

# List your open change numbers
ger mine --json | jq -r '.changes[].number'

# Show all comments across every patchset (includes patch_set)
ger comments 12345 --json

# Show only unresolved threads (thread-aware across patchsets)
ger comments 12345 --unresolved

# Filter comments to a specific patchset or only the current patchset
ger comments 12345 --patchset 2
ger comments 12345 --current
```

## Smart Replies and Batch Comments

```bash
# Reply to any comment ID across any patchset without --file or --line (resolves thread)
ger comment 12345 --reply-to 37935b71_9e79a76c -m "Fixed in PS3"

# Reply while keeping the thread unresolved
ger comment 12345 --reply-to 37935b71_9e79a76c --unresolved -m "Could we keep this helper?"

# Batch resolve multiple threads across patchsets + add a new inline comment
echo '[
  {"in_reply_to": "c_commit_ps1", "message": "Clarified commit message"},
  {"in_reply_to": "c_ps_level_ps2", "message": "Added retry bounds"},
  {"file": "src/cache.go", "line": 42, "message": "Consider adding a timeout", "unresolved": true}
]' | ger comment 12345 --batch
```

## Voting & CI Workflows

```bash
# Cast votes
ger vote 12345 --code-review 2 --verified 1 -m "LGTM"
ger vote 12345 --label API-Review=1

# Wait for CI and inspect latest Jenkins failure report
ger build-status --watch --interval 20 --timeout 1800 && \
  ger extract-url "build-summary-report" | tail -1 | jk failures --smart --xml
```

## Worktree Review Flow

```bash
ger tree setup 12345
cd .ger/12345
ger tree rebase
ger tree cleanup 12345
```
