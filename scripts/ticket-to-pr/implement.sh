#!/usr/bin/env bash
set -euo pipefail

if [ "$#" -ne 7 ]; then
  echo "usage: implement.sh worktree artifactsDir ticketPath round mode provider model" >&2
  exit 2
fi

WORKTREE="$1"
ARTIFACTS="$2"
TICKET="$3"
ROUND="$4"
MODE="$5"
PROVIDER="$6"
MODEL="$7"

mkdir -p "$ARTIFACTS"
PROMPT="$ARTIFACTS/implement-prompt-round-$ROUND.md"
LOG="$ARTIFACTS/implement-round-$ROUND.log"
BEFORE="$(git -C "$WORKTREE" rev-parse HEAD)"

if [ -n "$(git -C "$WORKTREE" status --porcelain)" ]; then
  echo "worktree is not clean before implementation round $ROUND" >&2
  exit 2
fi

{
  if [ "$MODE" = "fix" ]; then
    echo "# Implementation task: fix review and verification findings (round $ROUND)"
  else
    echo "# Implementation task (round $ROUND)"
  fi
  echo
  echo "Repository worktree: $WORKTREE"
  echo "Ticket file: $TICKET"
  echo "Artifacts directory: $ARTIFACTS"
  echo
  echo "Read the ticket first and make the requested change directly in this worktree."
  if [ "$MODE" = "fix" ]; then
    echo
    echo "This is a fix round. Read the previous verification report and review findings:"
    echo "- $ARTIFACTS/verify-report.json"
    echo "- $ARTIFACTS/verify.log"
    echo "- $ARTIFACTS/review.md"
    echo "Fix the cited failures or findings without expanding scope."
  fi
  echo
  echo "Constraints:"
  echo "- Work only in this worktree; do not switch branches, push, or merge."
  echo "- Follow repository conventions and existing architecture."
  echo "- Do not modify verify.sh, .golangci.yml, tools/checkopinions, or CI to hide failures."
  echo "- New Go code must contain no comments (compiler directives and generated markers excepted)."
  echo "- Do not add struct fields or parameters named id/ID/Id, Status, Kind, Type, Source, Mode, State, or Engine as plain string."
  echo "- Run focused tests and ./verify.sh. This repository has a known red baseline; your change must not introduce new failures or new opinion violations."
  echo "- Commit your changes in logical commits on the current branch and leave the working tree clean."
  echo "- Finish with a short summary of what changed and evidence you ran."
} >"$PROMPT"

set +e
if command -v timeout >/dev/null 2>&1; then
  timeout "${PIPELINE_AGENT_TIMEOUT:-1800}" \
    env -u PI_MODEL -u PI_PROVIDER /usr/bin/pi \
    --print --no-session --no-extensions --no-mcp --no-skills --approve \
    --provider "$PROVIDER" --model "$MODEL" \
    -p "$(cat "$PROMPT")" >"$LOG" 2>&1
else
  env -u PI_MODEL -u PI_PROVIDER /usr/bin/pi \
    --print --no-session --no-extensions --no-mcp --no-skills --approve \
    --provider "$PROVIDER" --model "$MODEL" \
    -p "$(cat "$PROMPT")" >"$LOG" 2>&1
fi
RC=$?
set -e

if [ "$RC" -ne 0 ]; then
  echo "implementation round $ROUND failed (pi exit $RC); see $LOG" >&2
  exit 1
fi
if [ -n "$(git -C "$WORKTREE" status --porcelain)" ]; then
  echo "implementation round $ROUND left uncommitted changes" >&2
  git -C "$WORKTREE" status --short >&2
  exit 1
fi
AFTER="$(git -C "$WORKTREE" rev-parse HEAD)"
if [ "$AFTER" = "$BEFORE" ]; then
  echo "implementation round $ROUND made no commits" >&2
  exit 1
fi
echo "implementation round $ROUND committed $AFTER"
