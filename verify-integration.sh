#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
cd -- "$ROOT" || exit 1

if ! command -v docker >/dev/null 2>&1; then
  echo "error: Docker is required for verify-integration.sh; install Docker and retry" >&2
  exit 1
fi
if ! docker info >/dev/null 2>&1; then
  echo "error: Docker daemon is unavailable; start Docker and retry" >&2
  exit 1
fi

echo "==> integration tests (FLOTILLA_DOCKER_TESTS=1)"
FLOTILLA_DOCKER_TESTS=1 go test -race -count=1 -timeout 20m -run '^Test(Docker|Pebble)' ./internal/backend ./internal/reconciler ./internal/certmanager ./internal/fleet

echo "verify-integration: ok"
