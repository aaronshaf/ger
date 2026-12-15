.PHONY: build install test test-race cover fuzz lint verify clean

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X github.com/aaronshaf/ger/internal/cli.Version=$(VERSION)
PROD_PKGS := ./internal/apperr ./internal/cli ./internal/config ./internal/gerrit ./internal/git ./internal/output
MIN_COV ?= 90.0

build:
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o ger ./cmd/ger

install:
	CGO_ENABLED=0 go install -trimpath -ldflags "$(LDFLAGS)" ./cmd/ger

test:
	go test -count=1 ./...

test-race:
	go test -race -count=1 ./...

cover:
	@trap 'rm -f coverage.out' EXIT; \
	go test -count=1 -coverprofile=coverage.out $(PROD_PKGS) && \
	total=$$(go tool cover -func=coverage.out | awk '/^total:/ {gsub(/%/,"",$$3); print $$3}') && \
	echo "Total statement coverage: $${total}% (minimum: $(MIN_COV)%)" && \
	awk -v t="$$total" -v m="$(MIN_COV)" 'BEGIN { if (t+0 < m+0) { printf "FAIL: coverage %.1f%% < %.1f%%\n", t, m; exit 1 } }'

fuzz:
	go test -run='^$$' -fuzz=FuzzParseChangeInput -fuzztime=2s ./internal/gerrit
	go test -run='^$$' -fuzz=FuzzNormalizeChangeIdentifier -fuzztime=2s ./internal/gerrit
	go test -run='^$$' -fuzz=FuzzBuildCommentThreads -fuzztime=2s ./internal/gerrit
	go test -run='^$$' -fuzz=FuzzConvertToUnifiedDiff -fuzztime=2s ./internal/gerrit
	go test -run='^$$' -fuzz=FuzzBuildPushRefspec -fuzztime=2s ./internal/git
	go test -run='^$$' -fuzz=FuzzExtractRemoteHostname -fuzztime=2s ./internal/git
	go test -run='^$$' -fuzz=FuzzParseWorktreeList -fuzztime=2s ./internal/git
	go test -run='^$$' -fuzz=FuzzSanitizeXMLAndCDATA -fuzztime=2s ./internal/output
	go test -run='^$$' -fuzz=FuzzFormatCommentsXML -fuzztime=2s ./internal/output

lint:
	@test -z "$$(gofmt -l .)" || (gofmt -l . && exit 1)
	go mod tidy -diff
	go vet ./...

verify: lint test-race cover
	for target in darwin/arm64 linux/arm64 windows/amd64; do \
		GOOS=$${target%/*} GOARCH=$${target#*/} CGO_ENABLED=0 go build -o /dev/null ./cmd/ger; \
	done

clean:
	rm -f ger coverage.out
