---
name: gerrit-setup
description: Create or repair the ger configuration (~/.ger/config.json), check the connection, and register ger as an MCP server. Use when ger reports missing credentials, an auth or host error, or when a user wants to set up Gerrit access for the first time.
allowed-tools: Bash, Read
---

# ger setup

Follow these steps in order. Stop at the first step that fails and report the error.

1. Run `ger --version`. If the command is missing, tell the user to install it with `go install github.com/aaronshaf/ger/cmd/ger@latest`.
2. Run `ger profiles`. It lists configured profiles without printing credentials.
3. If no profile exists or the user wants a new one, tell the user to run `ger setup` in their own terminal. It asks for the host, username, and HTTP password. Do not ask for the password in chat. Do not read `~/.ger/config.json`.
4. Run `ger doctor` to check the host, authentication, and the current repository. Run `ger status` for a short connection check.
5. For an auth error, tell the user to create a new HTTP password in Gerrit under Settings, then HTTP Credentials, and run `ger setup` again.
6. To register the MCP server, tell the user to run `claude mcp add --scope user ger -- ger mcp`. See docs/mcp-clients.md for Gemini CLI and Codex.

Use `--profile <name>` to check one profile.
