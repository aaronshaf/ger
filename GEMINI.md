# Gerrit with ger

Use the `ger` MCP tools for Gerrit Code Review. Omit `change_id` to use the Change-Id in `HEAD`.

- Read first: `gerrit_show`, `gerrit_comments`, `gerrit_diff`, `gerrit_files`.
- Find changes with `gerrit_search`. Use the structured fields (`owner`, `status`, `project`, `after`) before you write a raw query.
- Use `gerrit_reviewers` with `suggest` to find reviewers.
- Do not post, vote, or change a change's state until the user approves.
- Use `gerrit_api` for endpoints that have no dedicated tool.

Full command list: skills/gerrit-workflow/SKILL.md.
