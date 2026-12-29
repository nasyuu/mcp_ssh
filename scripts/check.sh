#!/usr/bin/env bash
# Unified local/CI quality gate (Q198). Tools that are not installed are
# reported as SKIP, never as PASS.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."
echo "== gofmt =="
unformatted="$(gofmt -l .)"
if [ -n "$unformatted" ]; then echo "$unformatted"; exit 1; fi
if command -v goimports >/dev/null 2>&1; then
  echo "== goimports =="
  imports="$(goimports -l .)"
  if [ -n "$imports" ]; then echo "$imports"; exit 1; fi
else
  echo "SKIP goimports (not installed)"
fi
echo "== go vet =="
go vet ./...
echo "== go test =="
go test ./...
if [ "${CHECK_RACE:-0}" = "1" ]; then
  echo "== go test -race =="
  go test -race ./...
else
  echo "SKIP go test -race (set CHECK_RACE=1 to enable)"
fi
if command -v staticcheck >/dev/null 2>&1; then
  echo "== staticcheck =="
  staticcheck ./...
else
  echo "SKIP staticcheck (not installed)"
fi
if command -v golangci-lint >/dev/null 2>&1; then
  echo "== golangci-lint =="
  golangci-lint run
else
  echo "SKIP golangci-lint (not installed)"
fi
