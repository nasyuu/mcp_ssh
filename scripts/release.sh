#!/usr/bin/env bash
# Build the six platform release packages plus manifest, checksums, optional
# Ed25519 signature and SBOM. Usage: VERSION=1.0.0 [SIGNING_KEY=key] scripts/release.sh
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"
VERSION="${VERSION:-}"
if [ -z "$VERSION" ]; then
  VERSION="$(git describe --tags --always 2>/dev/null || true)"
fi
VERSION="${VERSION#v}"
if ! [[ "$VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]]; then
  echo "VERSION must be semantic version such as 1.0.0 (got '${VERSION}')" >&2
  exit 2
fi
COMMIT="${COMMIT:-$(git rev-parse --short HEAD 2>/dev/null || echo unknown)}"
DIST="${DIST:-dist}"
PLATFORMS="${PLATFORMS:-darwin/amd64 darwin/arm64 linux/amd64 linux/arm64 windows/amd64 windows/arm64}"
SIGNING_KEY="${SIGNING_KEY:-}"
LDFLAGS="-s -w -X mssh/internal/cli.Version=${VERSION}"
rm -rf "$DIST"
mkdir -p "$DIST"
go run ./cmd/mssh-release sbom --version "$VERSION" --out "$DIST/sbom.cdx.json"
for platform in $PLATFORMS; do
  os="${platform%/*}"
  arch="${platform#*/}"
  stage="$DIST/.stage/${os}_${arch}"
  mkdir -p "$stage/examples/mcp" "$stage/docs/release" "$stage/docs/protocol" "$stage/internal/skills"
  ext=""
  if [ "$os" = "windows" ]; then ext=".exe"; fi
  echo "building ${os}/${arch}"
  CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -trimpath -ldflags "$LDFLAGS" -o "$stage/mssh${ext}" ./cmd/mssh
  CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -trimpath -ldflags "$LDFLAGS" -o "$stage/mcp-ssh${ext}" ./cmd/mcp-ssh
  cp README.md CHANGELOG.md SECURITY.md "$stage/"
  cp docs/usage.md "$stage/docs/"
  for skill_dir in internal/skills/*/; do
    skill_name="$(basename "$skill_dir")"
    if [ -f "${skill_dir}SKILL.md" ]; then
      mkdir -p "$stage/internal/skills/$skill_name"
      cp "${skill_dir}SKILL.md" "$stage/internal/skills/$skill_name/"
    fi
  done
  cp docs/release/upgrade.md "$stage/docs/release/"
  cp docs/protocol/{mcp-tools,events,error-codes}.md "$stage/docs/protocol/"
  cp examples/mcp/* "$stage/examples/mcp/"
  name="mssh_${VERSION}_${os}_${arch}"
  if [ "$os" = "windows" ]; then
    (cd "$stage" && zip -qr "$ROOT/$DIST/${name}.zip" .)
  else
    (cd "$stage" && tar -czf "$ROOT/$DIST/${name}.tar.gz" .)
  fi
done
rm -rf "$DIST/.stage"
args=(manifest --dir "$DIST" --version "$VERSION" --commit "$COMMIT")
if [ -n "$SIGNING_KEY" ]; then args+=(--sign-key "$SIGNING_KEY"); fi
go run ./cmd/mssh-release "${args[@]}"
echo "release artifacts written to $DIST"
