# Instructions for ger

`ger` is a Go CLI for Gerrit Code Review (`module github.com/aaronshaf/ger`). Read
[DEVELOPMENT.md](DEVELOPMENT.md) for layout and test commands and [CHANGELOG.md](CHANGELOG.md)
for behavior changes.

- Go code lives in `cmd/` and `internal/`. The old TypeScript/Bun implementation is in git history.
- Config lives at `~/.ger/config.json` (with fallback to `GERRIT_HOST`, `GERRIT_USERNAME`, `GERRIT_PASSWORD`).
- Output for `--json`, `--xml`, and human mode is a public contract. Change it deliberately and note changes in `CHANGELOG.md`.
- Return `*apperr.Error` with the right `Kind`; only `cmd/ger/main.go` calls `os.Exit`.
- Write to `Env.Stdout` and `Env.Stderr`, never directly to `os.Stdout` or `os.Stderr`.
- Run `gofmt`, `go vet ./...`, and `go test -race ./...` before committing.
- Tests and fixtures use synthetic data only.
- **Never use `~/.ger/config.json` or live credentials to hit a remote Gerrit server during development, debugging, or testing** (even read-only). Use `internal/fakegerrit` for unit/contract tests and `make integration-gerrit` (a disposable local Gerrit/PolyGerrit container on `127.0.0.1`) for real Gerrit API testing. Only hit a live remote Gerrit server if the user explicitly asks.
