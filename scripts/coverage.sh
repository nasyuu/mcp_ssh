#!/usr/bin/env bash
# Phase 14 coverage evidence (Q201). Writes per-package statement coverage and
# the overall total to docs/reports/phase-14/coverage.txt.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."
out="docs/reports/phase-14"
mkdir -p "$out"
profile="${COVERAGE_PROFILE:-/tmp/mssh-coverage.out}"
raw="${COVERAGE_RAW:-/tmp/mssh-coverage-packages.txt}"
go test -count=1 -coverprofile="$profile" -covermode=atomic ./... >"$raw" 2>&1 || { cat "$raw"; exit 1; }
{
  echo "# MSSH Phase 14 coverage evidence (Q201)"
  echo "# generated: $(date -u +%Y-%m-%dT%H:%M:%SZ)"
  echo "# command: go test -count=1 -coverprofile=... -covermode=atomic ./..."
  echo
  echo "## per-package statement coverage"
  grep "coverage:" "$raw" | sort
  echo
  echo "## total"
  go tool cover -func="$profile" | tail -1
  echo
  echo "## estimated covered lines (all overlapping blocks must execute)"
  LC_ALL=C awk -f scripts/coverage-lines.awk "$profile" | LC_ALL=C sort
} > "$out/coverage.txt"
cat "$out/coverage.txt" | tail -8

if [[ "${CHECK_THRESHOLDS:-1}" == "1" ]]; then
  total_pct="$(go tool cover -func="$profile" | awk '/^total:/ {gsub(/%/, "", $3); print $3}')"
  awk -v t="$total_pct" 'BEGIN { if (t + 0 < 85.0) { printf("FAIL: total statement coverage %.1f%% < 85.0%%\n", t); exit 1 } else { printf("PASS: total statement coverage %.1f%% >= 85.0%%\n", t) } }'
fi
