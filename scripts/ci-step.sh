#!/usr/bin/env bash
set -uo pipefail

name="${1:-step}"
shift
if [ $# -lt 1 ]; then
  echo "usage: ci-step.sh <name> <command> [args...]" >&2
  exit 2
fi
log="$(mktemp)"
cleanup() { rm -f "$log"; }
trap cleanup EXIT

set +e
"$@" 2>&1 | tee "$log"
status="${PIPESTATUS[0]}"
set -e
if [ "$status" -ne 0 ]; then
  message="$(tail -n 30 "$log" | sed -e $'s/\x1b\\[[0-9;]*[A-Za-z]//g' | tr '\n' ' ' | sed -e 's/%/%25/g' | cut -c1-6000)"
  echo "::error title=${name} failed::${message}"
fi
exit "$status"
