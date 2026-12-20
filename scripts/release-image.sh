#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
cd -- "$ROOT"

IMAGE="${1:-ghcr.io/flotilla-paas/flotilla-console}"
VERSION="${2:-${VERSION:-}}"
if [ -z "$VERSION" ]; then
  echo "error: image version/tag is required" >&2
  exit 2
fi
if [ ! -f console/out/index.html ]; then
  echo "error: console/out is missing; run scripts/release-build.sh or npm run build first" >&2
  exit 1
fi
retry() {
  local attempt=1
  until "$@"; do
    if [ "$attempt" -ge 3 ]; then
      return 1
    fi
    attempt=$((attempt + 1))
    sleep 5
  done
}

retry docker build -t "$IMAGE:$VERSION" -f console/Dockerfile console
if [ "${PUSH_IMAGE:-0}" = "1" ]; then
  retry docker push "$IMAGE:$VERSION"
fi
echo "release-image: $IMAGE:$VERSION"
