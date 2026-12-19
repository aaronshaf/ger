# MCP extension tools

`ger mcp --extensions <file>` adds tools that call Gerrit REST endpoints, such as endpoints served by plugins. The file is JSON: `{"tools": [...]}`.

Each tool has these fields:

| Field | Meaning |
|---|---|
| `name` | Tool name. Must match `gerrit_[a-z0-9_]+` and must not match a built-in tool. |
| `description` | Text shown to the model. |
| `method` | `GET` (default), `POST`, `PUT`, or `DELETE`. Only `GET` tools show up in `--read-only` mode. |
| `path` | REST path that starts with `/`. Use `{name}` for one escaped segment or `{name*}` for a path with slashes. |
| `params` | Arguments. `in` is `path` or `query` (default `query`). `type` is `string` (default), `integer`, or `boolean`. Optional `enum`, `required`, `description`. |
| `body` | `true` adds a `body` string argument. Not allowed for `GET`. |

Every `{placeholder}` must match a required `in: path` param. `ger mcp` rejects a bad file at startup.

Examples:

- [code-owners.json](code-owners.json): code-owners plugin.
- [tasks.json](tasks.json): tasks plugin.

These two files follow the plugin REST documentation, but nobody has run them against a live plugin yet. Check each path against your server's plugin documentation, and call it once with `gerrit_api` before you rely on it. Plugins differ between Gerrit versions.

Run against a disposable Gerrit, or use `internal/fakegerrit`, when you test new definitions.
