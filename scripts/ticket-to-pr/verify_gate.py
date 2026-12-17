#!/usr/bin/python3
import collections
import json
import os
import re
import subprocess
import sys
import time

ALLOWED_FAILURES = {"golangci-lint", "opinion checks"}


def parse_output(text, exit_code):
    failures = []
    summary_found = False
    for line in text.splitlines():
        m = re.match(r"^verify: FAILED \((.*)\)\s*$", line)
        if m:
            summary_found = True
            failures = [x.strip() for x in m.group(1).split(",") if x.strip()]
    golangci = collections.Counter()
    opinions = collections.Counter()
    for line in text.splitlines():
        m = re.match(r"^(.+?):\d+:\d+: (.+) \(([A-Za-z0-9_-]+)\)\s*$", line)
        if m:
            path, message, linter = m.group(1), m.group(2), m.group(3)
            golangci[f"{path}|{linter}|{message}"] += 1
            continue
        m = re.match(r"^(.+?):\d+: (comment|stringly): (.+)\s*$", line)
        if m:
            path, kind, message = m.group(1), m.group(2), m.group(3)
            opinions[f"{path}|{kind}|{message}"] += 1
    hard = []
    if exit_code != 0:
        if not summary_found:
            hard.append(f"verify exited {exit_code} without a summary")
        else:
            hard.extend(f for f in failures if f not in ALLOWED_FAILURES)
            if "golangci-lint" in failures and sum(golangci.values()) == 0:
                hard.append("golangci-lint failed without parsed issues")
            if "opinion checks" in failures and sum(opinions.values()) == 0:
                hard.append("opinion checks failed without parsed violations")
    return {
        "exitCode": exit_code,
        "failures": failures,
        "hardFailures": hard,
        "golangci": dict(golangci),
        "opinions": dict(opinions),
        "golangciTotal": sum(golangci.values()),
        "opinionsTotal": sum(opinions.values()),
    }


def run_verify(repo, verify_script, log_path):
    if os.path.isabs(verify_script):
        script = verify_script
    else:
        script = os.path.join(repo, verify_script)
    if not os.path.isfile(script):
        raise RuntimeError(f"verify script not found: {script}")
    timeout = int(os.environ.get("PIPELINE_VERIFY_TIMEOUT", "1800"))
    started = time.time()
    env = os.environ.copy()
    go_bin = os.path.join(os.path.expanduser("~"), "go", "bin")
    env["PATH"] = go_bin + ":" + env.get("PATH", "")
    try:
        proc = subprocess.run(
            ["/bin/bash", script],
            cwd=repo,
            env=env,
            stdout=subprocess.PIPE,
            stderr=subprocess.STDOUT,
            text=True,
            timeout=timeout,
        )
        exit_code = proc.returncode
        output = proc.stdout
    except subprocess.TimeoutExpired as exc:
        exit_code = 124
        output = (exc.stdout or "") if isinstance(exc.stdout, str) else ""
        output += f"\nverify timed out after {timeout}s\n"
    with open(log_path, "w", encoding="utf-8") as fh:
        fh.write(output)
    parsed = parse_output(output, exit_code)
    parsed["durationSeconds"] = round(time.time() - started, 3)
    return parsed


def git_info(repo):
    head = subprocess.run(
        ["git", "-C", repo, "rev-parse", "HEAD"],
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
    )
    status = subprocess.run(
        ["git", "-C", repo, "status", "--porcelain"],
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
    )
    return {
        "testedHead": head.stdout.strip() if head.returncode == 0 else None,
        "worktreeClean": status.returncode == 0 and status.stdout.strip() == "",
    }


def write_json(path, payload):
    os.makedirs(os.path.dirname(path), exist_ok=True)
    with open(path, "w", encoding="utf-8") as fh:
        json.dump(payload, fh, indent=2, sort_keys=True)
        fh.write("\n")


def main():
    if len(sys.argv) < 2:
        print("usage: verify_gate.py capture repo verify_script out_baseline log | check repo verify_script baseline out_report log", file=sys.stderr)
        return 2
    mode = sys.argv[1]
    if mode == "capture" and len(sys.argv) == 6:
        _, _, repo, verify_script, out_baseline, log = sys.argv
        try:
            parsed = run_verify(repo, verify_script, log)
        except Exception as exc:
            print(f"verify_gate capture error: {exc}", file=sys.stderr)
            return 2
        info = git_info(repo)
        payload = {
            "mode": "capture",
            "capturedAt": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
            "repo": repo,
            "verifyScript": verify_script,
            **info,
            **parsed,
        }
        write_json(out_baseline, payload)
        print(
            f"baseline captured: exit={parsed['exitCode']} golangci={parsed['golangciTotal']} opinions={parsed['opinionsTotal']} hard={len(parsed['hardFailures'])}",
            file=sys.stderr,
        )
        return 0 if not parsed["hardFailures"] else 1
    if mode == "check" and len(sys.argv) == 7:
        _, _, repo, verify_script, baseline_path, out_report, log = sys.argv
        try:
            with open(baseline_path, encoding="utf-8") as fh:
                baseline = json.load(fh)
        except Exception as exc:
            print(f"verify_gate baseline error: {exc}", file=sys.stderr)
            return 2
        try:
            parsed = run_verify(repo, verify_script, log)
        except Exception as exc:
            print(f"verify_gate check error: {exc}", file=sys.stderr)
            return 2
        info = git_info(repo)
        new_or_increased = []
        if parsed["exitCode"] != 0:
            base_golangci = baseline.get("golangci", {})
            base_opinions = baseline.get("opinions", {})
            for current, base in ((parsed["golangci"], base_golangci), (parsed["opinions"], base_opinions)):
                for key in sorted(set(current) | set(base)):
                    if current.get(key, 0) > base.get(key, 0):
                        new_or_increased.append(
                            {
                                "key": key,
                                "baseline": base.get(key, 0),
                                "current": current.get(key, 0),
                            }
                        )
        hard = parsed["hardFailures"]
        passed = parsed["exitCode"] == 0 or (not hard and not new_or_increased)
        report = {
            "mode": "check",
            "checkedAt": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
            "repo": repo,
            **info,
            **parsed,
            "baseline": {
                "golangciTotal": baseline.get("golangciTotal", 0),
                "opinionsTotal": baseline.get("opinionsTotal", 0),
                "testedHead": baseline.get("testedHead"),
            },
            "newOrIncreased": new_or_increased,
            "pass": passed,
        }
        write_json(out_report, report)
        if passed:
            print(
                f"verify gate: PASS exit={parsed['exitCode']} golangci={parsed['golangciTotal']} opinions={parsed['opinionsTotal']}",
                file=sys.stderr,
            )
            return 0
        print(
            f"verify gate: FAIL hard={hard} newOrIncreased={len(new_or_increased)} golangci={parsed['golangciTotal']} opinions={parsed['opinionsTotal']}",
            file=sys.stderr,
        )
        return 1
    print("verify_gate: invalid arguments", file=sys.stderr)
    return 2


if __name__ == "__main__":
    sys.exit(main())
