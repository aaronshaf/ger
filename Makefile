.PHONY: build install test test-race cover fuzz pressure gerrit-up gerrit-down integration-gerrit integration-gerrit-latest integration-gerrit-matrix lint validate verify clean

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X github.com/aaronshaf/ger/internal/cli.Version=$(VERSION)
PROD_PKGS := ./cmd/ger ./internal/apperr ./internal/cli ./internal/config ./internal/gerrit ./internal/git ./internal/mcp ./internal/output
ALL_TEST_PKGS := $(PROD_PKGS)
MIN_COV ?= 100.0
FUZZ_TIME ?= 2s
GERRIT_IMAGE ?= gerritcodereview/gerrit:3.6.8
GERRIT_LATEST_IMAGE ?= gerritcodereview/gerrit:3.11.2
GERRIT_PORT ?= 18080
GERRIT_PORTLESS ?= auto

build:
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o ger ./cmd/ger

install:
	CGO_ENABLED=0 go install -trimpath -ldflags "$(LDFLAGS)" ./cmd/ger

test:
	go test -count=1 ./...

test-race:
	go test -race -count=1 ./...

cover:
	@set -eu; \
	trap 'rm -f coverage.out' EXIT; \
	prod_pkgs=$$(go list ./... | grep -v -E '/internal/fakegerrit$$'); \
	go test -count=1 -coverprofile=coverage.out $$prod_pkgs; \
	missing=0; \
	for pkg in $$prod_pkgs; do \
		if ! awk -v p="$${pkg}/" 'index($$0, p)==1 {f=1; exit} END {exit !f}' coverage.out; then \
			echo "FAIL: package $${pkg} has no coverage data"; \
			missing=1; \
		fi; \
	done; \
	if [ "$$missing" -ne 0 ]; then exit 1; fi; \
	total=$$(go tool cover -func=coverage.out | awk '/^total:/ {gsub(/%/,"",$$3); print $$3}'); \
	uncovered=$$(awk 'NR>1 && $$3==0 {u+=$$2} END {print u+0}' coverage.out); \
	echo "Total statement coverage: $${total}% (minimum: $(MIN_COV)%, uncovered statements: $${uncovered})"; \
	if awk -v t="$$total" -v m="$(MIN_COV)" -v u="$$uncovered" 'BEGIN { exit !(t+0 < m+0 || (m+0 >= 100.0 && u+0 > 0)) }'; then \
		echo "FAIL: coverage $${total}% with $${uncovered} uncovered statement(s) fails $(MIN_COV)% gate"; \
		awk 'NR>1 && $$3==0 {print "  " $$1 " (" $$2 " stmt)"}' coverage.out; \
		exit 1; \
	fi

fuzz:
	go test -run='^$$' -fuzz=FuzzValidateHost -fuzztime=$(FUZZ_TIME) ./internal/config
	go test -run='^$$' -fuzz=FuzzNormalizeHost -fuzztime=$(FUZZ_TIME) ./internal/config
	go test -run='^$$' -fuzz=FuzzParseChangeInput -fuzztime=$(FUZZ_TIME) ./internal/gerrit
	go test -run='^$$' -fuzz=FuzzNormalizeChangeIdentifier -fuzztime=$(FUZZ_TIME) ./internal/gerrit
	go test -run='^$$' -fuzz=FuzzBuildCommentThreads -fuzztime=$(FUZZ_TIME) ./internal/gerrit
	go test -run='^$$' -fuzz=FuzzConvertToUnifiedDiff -fuzztime=$(FUZZ_TIME) ./internal/gerrit
	go test -run='^$$' -fuzz=FuzzBuildPushRefspec -fuzztime=$(FUZZ_TIME) ./internal/git
	go test -run='^$$' -fuzz=FuzzExtractRemoteHostname -fuzztime=$(FUZZ_TIME) ./internal/git
	go test -run='^$$' -fuzz=FuzzParseWorktreeList -fuzztime=$(FUZZ_TIME) ./internal/git
	go test -run='^$$' -fuzz=FuzzSanitizeXMLAndCDATA -fuzztime=$(FUZZ_TIME) ./internal/output
	go test -run='^$$' -fuzz=FuzzFormatCommentsXML -fuzztime=$(FUZZ_TIME) ./internal/output

pressure:
	go test -race -count=1 -v -run='Pressure' ./internal/gerrit
	go test -race -count=1 -v -run='Pressure|Adversarial|Credential|Concurrent|Contract|StrictXML|StrictJSON|ExitCode' ./internal/cli
	go test -race -count=1 -v ./cmd/ger

gerrit-up:
	GERRIT_IMAGE="$(GERRIT_IMAGE)" GERRIT_PORT="$(GERRIT_PORT)" GERRIT_PORTLESS="$(GERRIT_PORTLESS)" ./scripts/local-gerrit.sh up

gerrit-down:
	GERRIT_PORT="$(GERRIT_PORT)" ./scripts/local-gerrit.sh down

integration-gerrit:
	@trap 'GERRIT_PORT="$(GERRIT_PORT)" ./scripts/local-gerrit.sh down' EXIT; \
	trap 'exit 130' INT; \
	trap 'exit 143' TERM; \
	GERRIT_IMAGE="$(GERRIT_IMAGE)" GERRIT_PORT="$(GERRIT_PORT)" GERRIT_PORTLESS="$(GERRIT_PORTLESS)" ./scripts/local-gerrit.sh up && \
	eval "$$(GERRIT_PORT="$(GERRIT_PORT)" ./scripts/local-gerrit.sh env)" && \
	go test -tags=integration -race -count=1 -v -run='TestLocalGerrit' ./internal/cli

integration-gerrit-latest:
	$(MAKE) integration-gerrit GERRIT_IMAGE="$(GERRIT_LATEST_IMAGE)"

integration-gerrit-matrix: integration-gerrit integration-gerrit-latest

lint:
	@test -z "$$(gofmt -l .)" || (gofmt -l . && exit 1)
	go mod tidy -diff
	go vet ./...
	go vet -tags=integration ./...
	go test -tags=integration -c -o /dev/null ./internal/cli

validate: verify

verify: lint test-race cover fuzz
	for target in darwin/arm64 linux/arm64 windows/amd64; do \
		GOOS=$${target%/*} GOARCH=$${target#*/} CGO_ENABLED=0 go build -o /dev/null ./cmd/ger || exit 1; \
	done
	for pkg in $(ALL_TEST_PKGS); do \
		GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go test -c -o /dev/null "$$pkg" || exit 1; \
	done

clean:
	rm -f ger coverage.out
