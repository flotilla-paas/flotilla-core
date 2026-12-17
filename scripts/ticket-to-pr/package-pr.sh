#!/usr/bin/env bash
set -euo pipefail

if [ "$#" -ne 4 ]; then
  echo "usage: package-pr.sh worktree baseRef artifactsDir branch" >&2
  exit 2
fi

WORKTREE="$1"
BASE_REF="$2"
ARTIFACTS="$3"
BRANCH="$4"

if [ -n "$(git -C "$WORKTREE" status --porcelain)" ]; then
  echo "cannot package local PR: worktree is dirty" >&2
  exit 2
fi

python3 - "$WORKTREE" "$BASE_REF" "$ARTIFACTS" "$BRANCH" <<'PY'
import json
import os
import subprocess
import sys

worktree, base_ref, artifacts, branch = sys.argv[1:]
def git(*args):
    return subprocess.run(["git", "-C", worktree, *args], check=True, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True).stdout
head = git("rev-parse", "HEAD").strip()
with open(os.path.join(artifacts, "verify-report.json"), encoding="utf-8") as fh:
    verify = json.load(fh)
if not verify.get("pass"):
    raise SystemExit("cannot package local PR: verify gate did not pass")
if verify.get("testedHead") != head:
    raise SystemExit(f"cannot package local PR: verify tested {verify.get('testedHead')} but HEAD is {head}")
with open(os.path.join(artifacts, "review-report.json"), encoding="utf-8") as fh:
    review = json.load(fh)
if review.get("verdict") != "clean":
    raise SystemExit(f"cannot package local PR: review verdict is {review.get('verdict')}")
if review.get("testedHead") != head:
    raise SystemExit(f"cannot package local PR: review tested {review.get('testedHead')} but HEAD is {head}")
with open(os.path.join(artifacts, "ticket.md"), encoding="utf-8") as fh:
    ticket = fh.read()
title = branch
for line in ticket.splitlines():
    if line.startswith("# "):
        title = line[2:].strip()
        break
commits = git("log", "--oneline", f"{base_ref}..HEAD").strip().splitlines()
stat = git("diff", "--stat", f"{base_ref}...HEAD").strip()
diff = git("diff", f"{base_ref}...HEAD")
with open(os.path.join(artifacts, "diff.patch"), "w", encoding="utf-8") as fh:
    fh.write(diff)
pr = [
    f"# {title}",
    "",
    f"- Branch: `{branch}`",
    f"- Base: `{base_ref}`",
    f"- Head: `{head}`",
    f"- Worktree: `{worktree}`",
    "",
    "## Ticket",
    "",
    ticket.strip(),
    "",
    "## Commits",
    "",
    *[f"- `{line}`" for line in commits],
    "",
    "## Diff stat",
    "",
    "```text",
    stat,
    "```",
    "",
    "## Verification",
    "",
    f"- Gate: PASS (tested `{verify.get('testedHead')}`; golangci {verify['golangciTotal']}, opinions {verify['opinionsTotal']})",
    "",
    "## Review",
    "",
    f"- Verdict: {review['verdict']}",
    f"- Axes: {json.dumps(review.get('axes', {}), sort_keys=True)}",
    "",
    "Local PR only: branch and worktree are prepared; not pushed or merged.",
    "",
]
with open(os.path.join(artifacts, "PR.md"), "w", encoding="utf-8") as fh:
    fh.write("\n".join(pr))
manifest = {
    "branch": branch,
    "baseRef": base_ref,
    "headSha": head,
    "worktreeDir": worktree,
    "artifactsDir": artifacts,
    "branchPrepared": True,
    "pushed": False,
    "merged": False,
    "verifyTestedHead": verify.get("testedHead"),
    "reviewTestedHead": review.get("testedHead"),
    "reviewVerdict": review.get("verdict"),
    "prPath": os.path.join(artifacts, "PR.md"),
    "diffPath": os.path.join(artifacts, "diff.patch"),
}
with open(os.path.join(artifacts, "pr-manifest.json"), "w", encoding="utf-8") as fh:
    json.dump(manifest, fh, indent=2, sort_keys=True)
    fh.write("\n")
print(f"local PR ready: branch {branch}, head {head}, artifacts {artifacts}", file=sys.stderr)
PY
