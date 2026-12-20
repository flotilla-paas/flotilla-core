#!/usr/bin/env bash
set -euo pipefail

VERSION="${1:-${VERSION:-}}"
DIST="${2:-dist}"
MODE="${3:-publish}"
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
case "$MODE" in
  draft|publish) ;;
  *) echo "error: release publish mode must be draft or publish (got $MODE)" >&2; exit 2 ;;
esac
if [ ! -f "$DIST/checksums.txt" ]; then
  echo "error: $DIST/checksums.txt is missing; run scripts/release-build.sh first" >&2
  exit 1
fi

prerelease=false
case "$VERSION" in
  *-*) prerelease=true ;;
esac

exists=0
is_draft=false
if current_draft="$(gh release view "$VERSION" --json isDraft --jq '.isDraft' 2>/dev/null)"; then
  exists=1
  is_draft="$current_draft"
fi

upload_assets() {
  gh release upload "$VERSION" "$DIST"/* --clobber
}

create_release() {
  local mode="$1"
  local args=(release create "$VERSION" --title "Flotilla $VERSION" --generate-notes)
  if [ "$mode" = "draft" ]; then
    args+=(--draft)
  fi
  if [ "$prerelease" = "true" ]; then
    args+=(--prerelease)
  fi
  gh "${args[@]}"
}

if [ "$MODE" = "draft" ]; then
  if [ "$exists" -eq 0 ]; then
    create_release draft
  elif [ "$is_draft" != "true" ]; then
    echo "release-publish: $VERSION already published; refreshing draftable assets" >&2
  fi
  upload_assets
  echo "release-publish: $VERSION (draft)"
  exit 0
fi

if [ "$exists" -eq 0 ]; then
  create_release publish
  upload_assets
  echo "release-publish: $VERSION"
  exit 0
fi

upload_assets
if [ "$is_draft" != "true" ]; then
  echo "release-publish: $VERSION already published"
  exit 0
fi

edit_args=(release edit "$VERSION" --draft=false)
if [ "$prerelease" = "true" ]; then
  edit_args+=(--prerelease=true)
else
  edit_args+=(--prerelease=false --latest=true)
fi
gh "${edit_args[@]}"
echo "release-publish: $VERSION"
