#!/usr/bin/env bash
# Baseline verification for Flotilla. Runs every check so failures are visible
# together, then exits non-zero if any check failed.
set -uo pipefail

ROOT="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
cd -- "$ROOT" || exit 1

if [ -x "$HOME/go/bin/golangci-lint" ]; then
  export PATH="$HOME/go/bin:$PATH"
fi

failures=()
fail() {
  failures+=("$1")
}

step() {
  printf '\n==> %s\n' "$1"
}

step "gofmt"
mapfile -t go_files < <(find . -type f -name '*.go' -not -path './.git/*' | sort)
if ((${#go_files[@]})); then
  unformatted="$(gofmt -l "${go_files[@]}")"
  if [[ -n "$unformatted" ]]; then
    printf 'gofmt needed:\n%s\n' "$unformatted" >&2
    fail "gofmt"
  fi
fi

step "go vet"
go vet ./... || fail "go vet"

step "go test -race"
go test -race ./... || fail "go test -race"

step "go build"
go build ./... || fail "go build"

step "golangci-lint"
if command -v golangci-lint >/dev/null 2>&1; then
  golangci-lint run ./... || fail "golangci-lint"
else
  printf 'error: golangci-lint not installed\n' >&2
  fail "golangci-lint"
fi

step "opinion checks"
go run ./tools/checkopinions . || fail "opinion checks"

step "actionlint"
if command -v actionlint >/dev/null 2>&1; then
  actionlint .github/workflows/*.yml || fail "actionlint"
else
  printf 'error: actionlint not installed\n' >&2
  fail "actionlint"
fi

step "shell syntax"
mapfile -t shell_files < <(find . -type f \( -name '*.sh' -o -name '*.bash' \) -not -path './.git/*' | sort)
if ((${#shell_files[@]})); then
  for file in "${shell_files[@]}"; do
    bash -n "$file" || fail "shell syntax"
  done
fi

step "shellcheck"
if ((${#shell_files[@]})); then
  if command -v shellcheck >/dev/null 2>&1; then
    shellcheck "${shell_files[@]}" || fail "shellcheck"
  else
    printf 'error: shellcheck not installed\n' >&2
    fail "shellcheck"
  fi
fi

if ((${#failures[@]})); then
  printf '\nverify: FAILED (%s)\n' "$(IFS=', '; printf '%s' "${failures[*]}")" >&2
  exit 1
fi
printf '\nverify: ok\n'
