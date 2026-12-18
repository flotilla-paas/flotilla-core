#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
cd -- "$ROOT/console" || exit 1

if ! command -v node >/dev/null 2>&1; then
  echo "error: Node.js is required to verify the Console" >&2
  exit 1
fi
if ! command -v npm >/dev/null 2>&1; then
  echo "error: npm is required to verify the Console" >&2
  exit 1
fi

echo "==> console npm ci"
npm ci --no-audit --no-fund

echo "==> console lint"
npm run lint

echo "==> console typecheck"
npm run typecheck

echo "==> console tests"
npm test -- --run

echo "==> console build"
npm run build

echo "verify-console: ok"
