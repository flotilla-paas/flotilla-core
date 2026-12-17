#!/usr/bin/env bash
set -euo pipefail

if [ "$#" -ne 9 ]; then
  echo "usage: prepare.sh repoRoot baseRef branch worktreeDir artifactsDir ticketPath verifyScript gateScript scriptsDir" >&2
  exit 2
fi

REPO="$1"
BASE_REF="$2"
BRANCH="$3"
WORKTREE="$4"
ARTIFACTS="$5"
TICKET="$6"
VERIFY_SCRIPT="$7"
GATE="$8"
if [ ! -f "$GATE" ]; then
  echo "gate script not found: $GATE" >&2
  exit 2
fi

if [ ! -f "$TICKET" ]; then
  echo "ticket not found: $TICKET" >&2
  exit 2
fi
if ! git -C "$REPO" rev-parse --verify "$BASE_REF" >/dev/null 2>&1; then
  echo "base ref not found: $BASE_REF" >&2
  exit 2
fi
if [ -e "$WORKTREE" ]; then
  echo "worktree already exists: $WORKTREE" >&2
  exit 2
fi

mkdir -p "$ARTIFACTS" "$(dirname "$WORKTREE")"
cp "$TICKET" "$ARTIFACTS/ticket.md"
git -C "$REPO" worktree add -b "$BRANCH" "$WORKTREE" "$BASE_REF" >"$ARTIFACTS/prepare.log" 2>&1

BASE_SHA="$(git -C "$REPO" rev-parse "$BASE_REF")"
HEAD_SHA="$(git -C "$WORKTREE" rev-parse HEAD)"
cat >"$ARTIFACTS/prepare.json" <<EOF
{
  "repoRoot": "$REPO",
  "baseRef": "$BASE_REF",
  "baseSha": "$BASE_SHA",
  "branch": "$BRANCH",
  "worktreeDir": "$WORKTREE",
  "artifactsDir": "$ARTIFACTS",
  "ticketPath": "$TICKET",
  "ticketArtifact": "$ARTIFACTS/ticket.md",
  "headSha": "$HEAD_SHA",
  "createdAt": "$(date -u +%Y-%m-%dT%H:%M:%SZ)"
}
EOF

/usr/bin/python3 "$GATE" capture \
  "$WORKTREE" "$VERIFY_SCRIPT" "$ARTIFACTS/verify-baseline.json" "$ARTIFACTS/verify-baseline.log"
echo "prepared branch $BRANCH at $WORKTREE"
