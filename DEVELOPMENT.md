# Development

`ger` is a Go CLI (`module github.com/aaronshaf/ger`). It replaced the v4.x TypeScript/Bun implementation; the prior TypeScript sources remain in git history.

## Layout

```
cmd/ger/                main: signal handling, exit code
internal/apperr/        structured error kinds and exit codes
internal/config/        ~/.ger/config.json (plus legacy nested migration & env var fallback)
internal/gerrit/        Gerrit REST API client, types, comment thread resolution, diff context
internal/git/           git subprocess helpers (HEAD Change-Id, remotes, hooks, worktrees)
internal/output/        ANSI styler, JSON/XML/CDATA renderers, diff & comment formatters
internal/cli/           Cobra commands and Env dependency injection
internal/fakegerrit/    in-memory Gerrit HTTP test server (synthetic data only)
```

## Common tasks

```bash
make build              # static binary ./ger
make test-race          # full race-enabled unit, contract, pressure, and binary E2E suite
make cover              # enforce 100.0% statement coverage (0 uncovered statements) on production packages
make fuzz               # run all 11 native Go fuzz targets
make pressure           # run concurrency, credential non-leakage, adversarial validation, and E2E tests
make integration-gerrit # boot disposable local Gerrit/PolyGerrit container on 127.0.0.1 and run live E2E tests
make verify             # lint + test-race + cover + fuzz + cross-compile (alias: make validate)
golangci-lint run
```

For manual debugging against a real local PolyGerrit UI and REST API (without ever touching `~/.ger/config.json` or any remote Gerrit server):

```bash
make gerrit-up
eval "$(./scripts/local-gerrit.sh env)"
# PolyGerrit UI is at https://ger-gerrit.localhost (via portless when active) or http://127.0.0.1:18080
# Run the Go integration suite against GER_INTEGRATION_*:
go test -tags=integration -race -count=1 -v ./internal/cli
# Or invoke ./ger manually with an empty isolated GER_CONFIG_DIR so ~/.ger/config.json is never read:
GER_CONFIG_DIR="$(mktemp -d)" GERRIT_HOST="$GER_INTEGRATION_HOST" GERRIT_USERNAME="$GER_INTEGRATION_USERNAME" GERRIT_PASSWORD="$GER_INTEGRATION_PASSWORD" ./ger status
make gerrit-down
```

Build with explicit version:

```bash
go build -ldflags "-X github.com/aaronshaf/ger/internal/cli.Version=v1.0.0" -o ger ./cmd/ger
```

## Rules of thumb

- Return `*apperr.Error` with the appropriate `Kind`; only `cmd/ger/main.go` calls `os.Exit`.
- Write all output to `Env.Stdout` and `Env.Stderr` so commands remain fully testable.
- Never rewrite raw Gerrit file paths (`/COMMIT_MSG`, `/PATCHSET_LEVEL`) in API payloads or structured `--json`/`--xml` output.
- Tests and fixtures use synthetic data only.

## Releasing

Push a tag like `v1.0.0` on `main`. `.github/workflows/release.yml` runs tests and GoReleaser builds static `CGO_ENABLED=0` archives for darwin, linux, and windows (`amd64` and `arm64`) with `checksums.txt`.
