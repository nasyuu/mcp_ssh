# MSSH unified build and test entry (Phase 02 adds release/packaging targets).
GO ?= go
GOOS_LIST ?= darwin linux windows
GOARCH_LIST ?= amd64 arm64
LDFLAGS ?= -s -w
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)

GOFLAGS ?= -mod=mod
export GOFLAGS

.PHONY: all build test test-race test-integration coverage lint check fmt vet staticcheck tidy clean cross release check-local check-windows vendor acceptance test-ssh test-session test-transfer test-log test-container test-k8s test-mcp test-security test-performance coverage-report

all: build

build:
	$(GO) build -ldflags "$(LDFLAGS)" ./...

test:
	$(GO) test ./...

test-race:
	$(GO) test -race ./...

test-integration:
	$(GO) test -tags integration ./...

coverage:
	$(GO) test -coverprofile=coverage.out -covermode=atomic ./...
	$(GO) tool cover -func=coverage.out | tail -1

fmt:
	goimports -w .
	gofmt -s -w .

vet:
	$(GO) vet ./...

staticcheck:
	staticcheck ./...

lint:
	golangci-lint run

tidy:
	$(GO) mod tidy

check: fmt vet staticcheck lint test

# Phase 14 acceptance entrypoints (Q199/Q201/Q223). Reports are written as
# Markdown, JSON and JUnit XML and list environment-limited checks as unverified.
ACCEPTANCE_OUT ?= docs/reports/phase-14/acceptance
acceptance:
	$(GO) run ./cmd/mssh-acceptance -suite all -out $(ACCEPTANCE_OUT)
test-ssh:
	$(GO) run ./cmd/mssh-acceptance -suite ssh -out $(ACCEPTANCE_OUT)/ssh
test-session:
	$(GO) run ./cmd/mssh-acceptance -suite session -out $(ACCEPTANCE_OUT)/session
test-transfer:
	$(GO) run ./cmd/mssh-acceptance -suite transfer -out $(ACCEPTANCE_OUT)/transfer
test-log:
	$(GO) run ./cmd/mssh-acceptance -suite log -out $(ACCEPTANCE_OUT)/log
test-container:
	$(GO) run ./cmd/mssh-acceptance -suite container -out $(ACCEPTANCE_OUT)/container
test-k8s:
	$(GO) run ./cmd/mssh-acceptance -suite k8s -out $(ACCEPTANCE_OUT)/k8s
test-mcp:
	$(GO) run ./cmd/mssh-acceptance -suite mcp -out $(ACCEPTANCE_OUT)/mcp
test-security:
	$(GO) run ./cmd/mssh-acceptance -suite security -out $(ACCEPTANCE_OUT)/security
test-performance:
	$(GO) run ./cmd/mssh-acceptance -suite performance -out $(ACCEPTANCE_OUT)/performance
coverage-report:
	./scripts/coverage.sh

cross:
	@for os in $(GOOS_LIST); do for arch in $(GOARCH_LIST); do \
		echo "building $$os/$$arch"; \
		GOOS=$$os GOARCH=$$arch $(GO) build -o /dev/null ./... || exit 1; \
	done; done

clean:
	$(GO) clean
	rm -rf bin dist coverage.out coverage.html

release:
	VERSION="$(VERSION)" ./scripts/release.sh

check-local:
	./scripts/check.sh

check-windows:
	powershell -NoProfile -File scripts/check.ps1

vendor:
	$(GO) mod vendor
