#!/usr/bin/env bash
# Runs every Phase 01 proof-of-concept test with the race detector and
# collects the "POC\t<id>\t<item>\t<status>\t<detail>" evidence lines into
# docs/reports/phase-01/poc-evidence.tsv. Test names carry the POC id as a
# fallback so that items without an explicit evidence line are still listed.
set -euo pipefail

cd "$(dirname "$0")/.."
out="${1:-docs/reports/phase-01/poc-evidence.tsv}"
mkdir -p "$(dirname "$out")"

log="${out%.tsv}.log"
{
  printf 'poc\titem\tstatus\tdetail\n'
  go test -race -count=1 -run 'POC' -v ./internal/... 2>&1 | tee "$log" |
    awk '
      /^=== RUN/ { test = $3 }
      /^[ \t][^ ]*_test\.go:[0-9]+: POC\t/ {
        sub(/^[^:]*:[0-9]+: POC\t/, "POC\t"); print; next
      }
      /^--- (PASS|FAIL): TestPOC/ {
        split($0, a, ": "); split(a[2], b, "(");
        id = b[1]; sub(/^Test/, "", id); sub(/_.*$/, "", id)
        printf "%s\t%s\t%s\ttest function\n", id, b[1], $2
      }
    '
} > "$out"

echo "evidence written to $out (full log: $log)"
