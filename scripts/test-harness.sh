#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
cd -- "$ROOT"

usage() {
  cat <<'USAGE'
Usage: ./scripts/test-harness.sh <suite>

Runs a suite inside the pinned Flotilla test environment container.

Suites:
  verify       Go, backend, shell, and opinion checks
  console      Console lint, typecheck, tests, static build
  integration  Docker-gated Go integration suite
  release      Release build/installer smoke
  dogfood      Real end-to-end local dogfood stack (Docker + nginx + TLS)
  clean-host   Disposable Debian VM clean-host systemd install/upgrade/uninstall + v0 upgrade
  release-build <tag>
               Build release artifacts into ./dist using the same environment
  all          verify, console, integration, release, clean-host
  shell        Interactive shell inside the environment
  -- <cmd...>  Run an arbitrary command inside the environment

Environment:
  FLOTILLA_TEST_RUNTIME   docker or podman (auto-detected)
  FLOTILLA_REBUILD_HARNESS=1 to rebuild the test environment image
  FLOTILLA_HARNESS_CACHE=gha to use GitHub Actions buildx cache
USAGE
}

if [ $# -lt 1 ]; then
  usage >&2
  exit 2
fi

detect_runtime() {
  if [ -n "${FLOTILLA_TEST_RUNTIME:-}" ]; then
    if ! command -v "$FLOTILLA_TEST_RUNTIME" >/dev/null 2>&1; then
      echo "error: FLOTILLA_TEST_RUNTIME=$FLOTILLA_TEST_RUNTIME not found" >&2
      exit 1
    fi
    printf '%s\n' "$FLOTILLA_TEST_RUNTIME"
    return
  fi
  if command -v docker >/dev/null 2>&1 && docker info >/dev/null 2>&1; then
    printf 'docker\n'
    return
  fi
  if command -v podman >/dev/null 2>&1 && podman info >/dev/null 2>&1; then
    printf 'podman\n'
    return
  fi
  echo "error: neither a usable Docker daemon nor rootless Podman is available" >&2
  exit 1
}

RUNTIME="$(detect_runtime)"
HASH="$(sha256sum harness/Dockerfile harness/entrypoint.sh | sha256sum | cut -c1-12)"
IMAGE="${FLOTILLA_TEST_IMAGE:-flotilla-test-env:$HASH}"

build_image() {
  echo "==> building test environment $IMAGE with $RUNTIME" >&2
  if [ "${FLOTILLA_HARNESS_CACHE:-}" = "gha" ] && "$RUNTIME" buildx version >/dev/null 2>&1; then
    "$RUNTIME" buildx build --load \
      --cache-from type=gha \
      --cache-to type=gha,mode=max \
      --file harness/Dockerfile --tag "$IMAGE" "$ROOT"
    return
  fi
  "$RUNTIME" build --file harness/Dockerfile --tag "$IMAGE" "$ROOT"
}

if [ "${FLOTILLA_REBUILD_HARNESS:-0}" = "1" ] || ! "$RUNTIME" image inspect "$IMAGE" >/dev/null 2>&1; then
  build_image
fi

SUITE="$1"
shift
EXTRA_MOUNTS=()
case "$SUITE" in
  verify) CMD=(./verify.sh) ;;
  console) CMD=(./verify-console.sh) ;;
  integration) CMD=(./verify-integration.sh) ;;
  release) CMD=(./scripts/test-release-install.sh) ;;
  dogfood) CMD=(./scripts/test-dogfood.sh) ;;
  clean-host) CMD=(./scripts/test-clean-host.sh) ;;
  release-build)
    if [ $# -lt 1 ]; then
      echo "error: release-build requires a version tag" >&2
      exit 2
    fi
    VERSION_ARG="$1"
    shift
    mkdir -p "$ROOT/dist"
    EXTRA_MOUNTS=(-v "$ROOT/dist:/out")
    CMD=(./scripts/release-build.sh "$VERSION_ARG" /out)
    ;;
  all) CMD=(./scripts/test-harness-all.sh) ;;
  shell) CMD=(/bin/bash) ;;
  --)
    if [ $# -lt 1 ]; then
      echo "error: no command after --" >&2
      exit 2
    fi
    CMD=("$@")
    ;;
  -h|--help)
    usage
    exit 0
    ;;
  *)
    echo "error: unknown suite: $SUITE" >&2
    usage >&2
    exit 2
    ;;
esac

RUN_ARGS=(
  run --rm
  --privileged
  --security-opt seccomp=unconfined
  -e FLOTILLA_HARNESS=1
  -e CI="${CI:-}"
  -v "$ROOT:/src:ro"
  "${EXTRA_MOUNTS[@]}"
  "$IMAGE"
  "${CMD[@]}"
)
if [ -t 0 ] && [ -t 1 ]; then
  RUN_ARGS=("${RUN_ARGS[@]:0:1}" -it "${RUN_ARGS[@]:1}")
fi
exec "$RUNTIME" "${RUN_ARGS[@]}"
