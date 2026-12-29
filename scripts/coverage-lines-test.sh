#!/usr/bin/env bash
set -euo pipefail
script="$(cd "$(dirname "$0")" && pwd)/coverage-lines.awk"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
cd "$tmp"
mkdir fixture
printf 'func f() {\n a()\n // comment\n\n if b() { c() }\n}\n' > fixture/f.go
actual=$(awk -f "$script" <<'PROFILE'
mode: atomic
mssh/fixture/f.go:1.10,5.10 2 1
mssh/fixture/f.go:5.10,5.15 1 0
mssh/fixture/f.go:5.15,6.1 0 0
PROFILE
)
[[ "$actual" == $'mssh/fixture 1/2 50.0%\ntotal 1/2 50.0%' ]] || { echo "$actual"; exit 1; }
