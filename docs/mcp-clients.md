# Use `ger mcp` from AI clients

`ger mcp` runs a Model Context Protocol server. It reads `~/.ger/config.json`, so run `ger setup` first.

## Claude Code

```sh
claude mcp add --scope user ger -- ger mcp
```

Or install the plugin in this repository (`.claude-plugin/plugin.json`).

## Gemini CLI

Install this repository as an extension. `gemini-extension.json` starts `ger mcp`:

```sh
gemini extensions install https://github.com/aaronshaf/ger
```

Or add the server to `~/.gemini/settings.json`:

```json
{ "mcpServers": { "ger": { "command": "ger", "args": ["mcp"] } } }
```

## Codex

Add this to `~/.codex/config.toml`:

```toml
[mcp_servers.ger]
command = "ger"
args = ["mcp"]
```

## Read-only mode

Add `--read-only` to the arguments. Write tools disappear from `tools/list` and `tools/call` rejects them.

## Streamable HTTP

Run one server for several clients:

```sh
ger mcp --http 127.0.0.1:8787
```

Clients send JSON-RPC messages with `POST http://127.0.0.1:8787/mcp`.

- A request gets a JSON response. A request that sends progress notifications, and `events/stream`, get a `text/event-stream` response.
- The server keeps no session between requests. `resources/subscribe` needs a long-lived connection, so use stdio for subscriptions.
- The server rejects requests whose `Host` is not loopback, and requests whose `Origin` is neither loopback nor listed with `--allow-origin`.
- Set `GER_MCP_TOKEN` to require `Authorization: Bearer <token>`. A non-loopback address requires the token.
- `--max-concurrent` caps simultaneous requests (default 8). At most 4 `events/stream` requests run at once.
- The server uses plain HTTP. Put a TLS proxy in front of it for any non-local use.

## Extra tools

`ger mcp --extensions plugins.json` adds REST-backed tools. See [mcp-extensions](mcp-extensions/README.md).
