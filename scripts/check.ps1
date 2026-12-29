# Unified Windows quality gate equivalent to scripts/check.sh (Q198).
$ErrorActionPreference = "Stop"
Set-Location (Split-Path $PSScriptRoot -Parent)

Write-Host "== gofmt =="
$unformatted = & gofmt -l .
if ($unformatted) { $unformatted; exit 1 }

if (Get-Command goimports -ErrorAction SilentlyContinue) {
  Write-Host "== goimports =="
  $imports = & goimports -l .
  if ($imports) { $imports; exit 1 }
} else { Write-Host "SKIP goimports (not installed)" }

Write-Host "== go vet =="
& go vet ./...
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

Write-Host "== go test =="
& go test ./...
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

if ($env:CHECK_RACE -eq "1") {
  Write-Host "== go test -race =="
  & go test -race ./...
  if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
} else { Write-Host "SKIP go test -race (set CHECK_RACE=1 to enable)" }

if (Get-Command staticcheck -ErrorAction SilentlyContinue) {
  Write-Host "== staticcheck =="
  & staticcheck ./...
  if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
} else { Write-Host "SKIP staticcheck (not installed)" }

if (Get-Command golangci-lint -ErrorAction SilentlyContinue) {
  Write-Host "== golangci-lint =="
  & golangci-lint run
  if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
} else { Write-Host "SKIP golangci-lint (not installed)" }
