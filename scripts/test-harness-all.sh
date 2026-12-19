#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
cd -- "$ROOT"

./verify.sh
./verify-console.sh
./verify-integration.sh
./scripts/test-release-install.sh
echo "test-harness-all: ok"
