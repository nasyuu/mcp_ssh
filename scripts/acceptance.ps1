# Phase 14 acceptance entry for Windows (equivalent to `make acceptance` and
# test-* targets). Produces Markdown, JSON and JUnit XML in the output folder.
param(
  [string]$Suite = "all",
  [string]$Out = "docs/reports/phase-14/acceptance"
)
$ErrorActionPreference = "Stop"
Set-Location (Split-Path -Parent $PSScriptRoot)
& go run ./cmd/mssh-acceptance -suite $Suite -out $Out
exit $LASTEXITCODE
