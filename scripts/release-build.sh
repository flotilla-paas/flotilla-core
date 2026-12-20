#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
cd -- "$ROOT"

VERSION="${1:-${VERSION:-v0.0.0-dev}}"
OUT="${2:-${RELEASE_OUT:-$ROOT/dist}}"
COMMIT="${GIT_COMMIT:-}"
if [ -z "$COMMIT" ]; then
  COMMIT="$(git rev-parse --short=12 HEAD 2>/dev/null || echo unknown)"
fi

case "$VERSION" in
  v*) ;;
  *) echo "error: release version must start with v (got $VERSION)" >&2; exit 2 ;;
esac

if ! command -v go >/dev/null 2>&1; then
  echo "error: Go is required to build release artifacts" >&2
  exit 1
fi
if ! command -v node >/dev/null 2>&1 || ! command -v npm >/dev/null 2>&1; then
  echo "error: Node.js and npm are required to build Console assets" >&2
  exit 1
fi

echo "==> building Console static export"
(
  cd console
  npm ci --no-audit --no-fund
  npm run build
)

mkdir -p "$OUT"
find "$OUT" -mindepth 1 -maxdepth 1 -exec rm -rf -- {} +
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

LDFLAGS="-s -w -X github.com/flotilla-paas/flotilla-core/internal/version.Version=$VERSION -X github.com/flotilla-paas/flotilla-core/internal/version.Commit=$COMMIT"

for arch in amd64 arm64; do
  echo "==> building linux/$arch"
  staging="$TMP/flotilla_${VERSION}_linux_${arch}"
  mkdir -p "$staging/console" "$staging/deploy"
  CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -trimpath -ldflags "$LDFLAGS" -o "$staging/flotillad" ./cmd/flotillad
  CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -trimpath -ldflags "$LDFLAGS" -o "$staging/flotilla" ./cmd/flotilla
  CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -trimpath -ldflags "$LDFLAGS" -o "$staging/flotilla-agent" ./cmd/flotilla-agent
  cp -a console/out/. "$staging/console/"
  cp -a deploy/flotillad.service deploy/flotilla-agent.service deploy/flotilla-maps.conf deploy/uninstall.sh "$staging/deploy/"
  cp README.md API.md LICENSE "$staging/"
  archive="flotilla_${VERSION}_linux_${arch}.tar.gz"
  tar -C "$staging" -czf "$OUT/$archive" .
done

echo "==> writing checksums.txt"
(
  cd "$OUT"
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum flotilla_*.tar.gz > checksums.txt
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 flotilla_*.tar.gz > checksums.txt
  else
    echo "error: sha256sum or shasum required" >&2
    exit 1
  fi
)
ls -lh "$OUT"
echo "release-build: $VERSION artifacts in $OUT"
