# MSSH unified build and test entry (Phase 02 adds release/packaging targets).
GO ?= go
GOOS_LIST ?= darwin linux windows
GOARCH_LIST ?= amd64 arm64
LDFLAGS ?= -s -w
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)

export GOFLAGS=-mod=mod

.PHONY: all build test test-race test-integration coverage lint check fmt vet staticcheck tidy clean cross release check-local check-windows vendor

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
