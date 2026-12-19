# ADR 0024: MCP Streamable HTTP transport and extension tools

## Status

Accepted

## Context

`ger mcp` served only stdio, so each client started its own process. Several clients on one machine could not share a server, and Gerrit plugin endpoints needed `gerrit_api` calls that models had to construct by hand.

## Decision

1. Add `ger mcp --http <addr>`. The server accepts `POST /mcp` with one JSON-RPC message per request and keeps no session between requests. Each request runs on a fresh `Server` with the same options, so request state never leaks between clients.
2. Return a JSON body for a single response. Return `text/event-stream` when the exchange has more than one message, and for `events/stream`.
3. Require a loopback `Host`, reject foreign `Origin` values, and require a bearer token (`GER_MCP_TOKEN`) for any non-loopback address. The token comes from the environment so it never appears in process arguments.
4. Cap simultaneous requests and `events/stream` requests so the HTTP mode keeps the polite-polling limits that stdio has.
5. Add `ger mcp --extensions <file>`. The file defines REST-backed tools. Validation rejects name clashes, undeclared placeholders, `..` segments, and a request body on `GET`. Only `GET` tools stay visible in `--read-only` mode.

## Consequences

- `resources/subscribe` needs a long-lived connection, so it works only over stdio.
- Plugin tools stay opt-in and explicit. `ger` does not probe the server for plugins, because a probe adds a request and plugin REST paths differ between versions.
- The HTTP mode serves plain HTTP. TLS is the job of a reverse proxy.
