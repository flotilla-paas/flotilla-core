#!/usr/bin/env bash
set -uo pipefail

name="${1:-step}"
shift
if [ $# -lt 1 ]; then
  echo "usage: ci-step.sh <name> <command> [args...]" >&2
  exit 2
fi

log="$(mktemp)"
log_dir="${CI_STEP_LOG_DIR:-${RUNNER_TEMP:-/tmp}/flotilla-ci-logs}"
safe_name="$(printf '%s' "$name" | tr -c 'A-Za-z0-9._-' '_')"
summary="${GITHUB_STEP_SUMMARY:-}"

set +e
"$@" 2>&1 | tee "$log"
status="${PIPESTATUS[0]}"
set -e

if [ "$status" -ne 0 ]; then
  mkdir -p "$log_dir"
  cp "$log" "$log_dir/${safe_name}.log"
  message="$(tail -n 30 "$log" | sed -e $'s/\x1b\\[[0-9;]*[A-Za-z]//g' | tr '\n' ' ' | sed -e 's/%/%25/g' | cut -c1-6000)"
  echo "::error title=${name} failed::${message}"
  if [ -n "$summary" ]; then
    {
      printf '### %s failed\n\n' "$name"
      printf '```text\n'
      tail -n 60 "$log" | sed -e $'s/\x1b\\[[0-9;]*[A-Za-z]//g'
      printf '\n```\n\n'
      printf 'Full log artifact: %s.log\n' "$safe_name"
    } >> "$summary"
  fi
fi

rm -f "$log"
exit "$status"
