#!/usr/bin/env bash
set -euo pipefail

VERSION="${1:-${VERSION:-}}"
DIST="${2:-dist}"
if [ -z "$VERSION" ]; then
  echo "error: release tag is required" >&2
  exit 2
fi
if ! command -v gh >/dev/null 2>&1; then
  echo "error: gh CLI is required to publish a GitHub release" >&2
  exit 1
fi
case "$VERSION" in
  v*) ;;
  *) echo "error: release tag must start with v (got $VERSION)" >&2; exit 2 ;;
esac
if [ ! -f "$DIST/checksums.txt" ]; then
  echo "error: $DIST/checksums.txt is missing; run scripts/release-build.sh first" >&2
  exit 1
fi
if gh release view "$VERSION" >/dev/null 2>&1; then
  gh release upload "$VERSION" "$DIST"/* --clobber
else
  args=(release create "$VERSION" "$DIST"/* --title "Flotilla $VERSION" --generate-notes)
  case "$VERSION" in
    *-*) args+=(--prerelease) ;;
  esac
  gh "${args[@]}"
fi
echo "release-publish: $VERSION"
