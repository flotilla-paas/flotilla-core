#!/usr/bin/env bash
set -euo pipefail

if [ "$#" -ne 7 ]; then
  echo "usage: review.sh worktree baseRef artifactsDir round provider model scriptsDir" >&2
  exit 2
fi

WORKTREE="$1"
BASE_REF="$2"
ARTIFACTS="$3"
ROUND="$4"
PROVIDER="$5"
MODEL="$6"
CODE_REVIEW="$7"

mkdir -p "$ARTIFACTS"

BEFORE="$(git -C "$WORKTREE" rev-parse HEAD)"
if [ -n "$(git -C "$WORKTREE" status --porcelain)" ]; then
  echo "worktree is not clean before review" >&2
  exit 2
fi
if [ -z "$(git -C "$WORKTREE" diff "$BASE_REF"...HEAD --stat)" ]; then
  echo "review diff is empty" >&2
  exit 2
fi
REVIEW_DIR="$ARTIFACTS/review-worktree-$ROUND"
if [ -e "$REVIEW_DIR" ]; then
  git -C "$WORKTREE" worktree remove --force "$REVIEW_DIR" >/dev/null 2>&1 || rm -rf "$REVIEW_DIR"
fi
git -C "$WORKTREE" worktree add --detach "$REVIEW_DIR" "$BEFORE" >/dev/null 2>&1
cleanup() {
  git -C "$WORKTREE" worktree remove --force "$REVIEW_DIR" >/dev/null 2>&1 || rm -rf "$REVIEW_DIR"
}
trap cleanup EXIT

TOOLING="Verification gate job ran before review. See $ARTIFACTS/verify-report.json and $ARTIFACTS/verify.log for current results."
STANDARDS_FILES="$(cd "$WORKTREE" && for f in README.md DEVELOPMENT.md ROADMAP-v0.md .golangci.yml verify.sh; do [ -f "$f" ] && printf '%s\n' "$f"; done)"
SPEC_FILE="$ARTIFACTS/ticket.md"

python3 - "$WORKTREE" "$ARTIFACTS" "$ROUND" "$CODE_REVIEW" "$TOOLING" "$STANDARDS_FILES" "$SPEC_FILE" <<'PY'
import os
import sys
worktree, artifacts, round_no, review_dir, tooling, standards_files, spec_file = sys.argv[1:]
standards = "\n".join(f"- {line}" for line in standards_files.splitlines() if line.strip())
with open(spec_file, encoding="utf-8") as fh:
    spec = fh.read()
with open(os.path.join(review_dir, "references", "smell-baseline.md"), encoding="utf-8") as fh:
    smell = fh.read()
def write(template, name, replacements):
    with open(os.path.join(review_dir, "references", template), encoding="utf-8") as fh:
        text = fh.read()
    for key, value in replacements.items():
        text = text.replace(key, value)
    text += "\n\nEnd your report with a single line: `VERDICT: CLEAN` if you found no blocking issues, or `VERDICT: FINDINGS` otherwise.\n"
    with open(os.path.join(artifacts, f"{name}-brief-round-{round_no}.md"), "w", encoding="utf-8") as fh:
        fh.write(text)
write("standards-brief.md", "standards", {
    "{{TOOLING_RESULTS}}": tooling,
    "{{STANDARDS_SOURCES}}": standards or "- No documented standards files found",
    "{{SMELL_BASELINE}}": smell,
})
write("spec-brief.md", "spec", {
    "{{TOOLING_RESULTS}}": tooling,
    "{{SPEC}}": spec,
})
write("adversarial-brief.md", "adversarial", {
    "{{TOOLING_RESULTS}}": tooling,
})
PY

run_axis() {
  local axis="$1"
  local brief="$2"
  local out="$3"
  local rcfile="$ARTIFACTS/$axis-round-$ROUND.rc"
  set +e
  if command -v timeout >/dev/null 2>&1; then
    (cd "$REVIEW_DIR" && timeout "${PIPELINE_AXIS_TIMEOUT:-1800}" \
      env -u PI_MODEL -u PI_PROVIDER /usr/bin/pi \
      --print --no-session --no-skills --no-extensions --no-mcp --no-context-files --tools read,bash \
      --provider "$PROVIDER" --model "$MODEL" \
      -p "Read $brief and follow its instructions exactly.") >"$out" 2>&1
  else
    (cd "$REVIEW_DIR" && env -u PI_MODEL -u PI_PROVIDER /usr/bin/pi \
      --print --no-session --no-skills --no-extensions --no-mcp --no-context-files --tools read,bash \
      --provider "$PROVIDER" --model "$MODEL" \
      -p "Read $brief and follow its instructions exactly.") >"$out" 2>&1
  fi
  echo $? >"$rcfile"
  set -e
}

run_axis standards "$ARTIFACTS/standards-brief-round-$ROUND.md" "$ARTIFACTS/review-standards.md" &
p1=$!
run_axis spec "$ARTIFACTS/spec-brief-round-$ROUND.md" "$ARTIFACTS/review-spec.md" &
p2=$!
run_axis adversarial "$ARTIFACTS/adversarial-brief-round-$ROUND.md" "$ARTIFACTS/review-adversarial.md" &
p3=$!
wait "$p1" || true
wait "$p2" || true
wait "$p3" || true

for axis in standards spec adversarial; do
  rc="$(cat "$ARTIFACTS/$axis-round-$ROUND.rc")"
  if [ "$rc" -ne 0 ]; then
    echo "review axis $axis failed (pi exit $rc); see $ARTIFACTS/review-$axis.md" >&2
    exit 2
  fi
done
if [ -n "$(git -C "$WORKTREE" status --porcelain)" ] || [ "$(git -C "$WORKTREE" rev-parse HEAD)" != "$BEFORE" ]; then
  echo "review modified the worktree or HEAD" >&2
  exit 2
fi

python3 - "$WORKTREE" "$ARTIFACTS" "$ROUND" "$BEFORE" <<'PY'
import json
import os
import re
import sys
worktree, artifacts, round_no, head_sha = sys.argv[1:]
axes = {}
verdicts = []
combined = ["# Code review", "", f"Round: {round_no}", f"HEAD: {head_sha}", ""]
for axis, title in (("standards", "Standards"), ("spec", "Spec"), ("adversarial", "Adversarial Bugs")):
    with open(os.path.join(artifacts, f"review-{axis}.md"), encoding="utf-8") as fh:
        text = fh.read()
    matches = re.findall(r"VERDICT:\s*(CLEAN|FINDINGS)", text, flags=re.IGNORECASE)
    verdict = matches[-1].upper() if matches else "MISSING"
    axes[axis] = verdict
    verdicts.append(verdict)
    combined.extend([f"## {title}", "", text.strip(), ""])
with open(os.path.join(artifacts, "review.md"), "w", encoding="utf-8") as fh:
    fh.write("\n".join(combined) + "\n")
if "MISSING" in verdicts:
    overall = "error"
    code = 2
elif "FINDINGS" in verdicts:
    overall = "findings"
    code = 10
else:
    overall = "clean"
    code = 0
with open(os.path.join(artifacts, "review-report.json"), "w", encoding="utf-8") as fh:
    json.dump({"round": int(round_no), "testedHead": head_sha, "verdict": overall, "axes": axes}, fh, indent=2, sort_keys=True)
    fh.write("\n")
print(f"review gate: {overall}", file=sys.stderr)
sys.exit(code)
PY
