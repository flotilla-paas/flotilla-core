#!/usr/bin/env bash
set -euo pipefail

VERSION="${FLOTILLA_VERSION:-v1.1.0}"
PREFIX="${FLOTILLA_PREFIX:-/usr/local}"
SYSTEMD_DIR="${FLOTILLA_SYSTEMD_DIR:-/etc/systemd/system}"
CONFIG_DIR="${FLOTILLA_AGENT_CONFIG_DIR:-/etc/flotilla-agent}"
NO_SYSTEMD="${FLOTILLA_NO_SYSTEMD:-0}"
BASE_URL="${FLOTILLA_RELEASE_BASE_URL:-}"

usage() {
  cat <<'USAGE'
Usage: install-agent.sh [options]

Install the Flotilla worker agent from a pinned GitHub release tag.

Options:
  --version <tag>       Release tag to install (default: v1.1.0 or FLOTILLA_VERSION)
  --prefix <dir>        Install prefix for bin/ (default: /usr/local)
  --base-url <url>      Override release asset base URL (tests/staging only)
  --systemd-dir <dir>   Unit directory (default: /etc/systemd/system)
  --config-dir <dir>    Agent config directory (default: /etc/flotilla-agent)
  --no-systemd          Install binary only
  --help                Show this help

Environment: FLOTILLA_VERSION, FLOTILLA_PREFIX, FLOTILLA_RELEASE_BASE_URL
(staging/tests only), FLOTILLA_SYSTEMD_DIR, FLOTILLA_AGENT_CONFIG_DIR,
FLOTILLA_NO_SYSTEMD.
USAGE
}

while [ $# -gt 0 ]; do
  case "$1" in
    --version) [ $# -ge 2 ] || { echo "error: --version needs a value" >&2; exit 2; }; VERSION="$2"; shift 2 ;;
    --version=*) VERSION="${1#*=}"; shift ;;
    --prefix) [ $# -ge 2 ] || { echo "error: --prefix needs a value" >&2; exit 2; }; PREFIX="$2"; shift 2 ;;
    --prefix=*) PREFIX="${1#*=}"; shift ;;
    --base-url) [ $# -ge 2 ] || { echo "error: --base-url needs a value" >&2; exit 2; }; BASE_URL="$2"; shift 2 ;;
    --base-url=*) BASE_URL="${1#*=}"; shift ;;
    --systemd-dir) [ $# -ge 2 ] || { echo "error: --systemd-dir needs a value" >&2; exit 2; }; SYSTEMD_DIR="$2"; shift 2 ;;
    --systemd-dir=*) SYSTEMD_DIR="${1#*=}"; shift ;;
    --config-dir) [ $# -ge 2 ] || { echo "error: --config-dir needs a value" >&2; exit 2; }; CONFIG_DIR="$2"; shift 2 ;;
    --config-dir=*) CONFIG_DIR="${1#*=}"; shift ;;
    --no-systemd) NO_SYSTEMD=1; shift ;;
    --help|-h) usage; exit 0 ;;
    *) echo "error: unknown option: $1" >&2; usage >&2; exit 2 ;;
  esac
done

case "$VERSION" in
  ""|*[!A-Za-z0-9._-]*) echo "error: invalid release tag: $VERSION" >&2; exit 2 ;;
esac
case "$VERSION" in
  v*) ;;
  *) echo "error: release tag must start with v (got $VERSION)" >&2; exit 2 ;;
esac

if [ "$(uname -s)" != "Linux" ]; then
  echo "error: only Linux is supported (detected $(uname -s))" >&2
  exit 1
fi
ARCH_RAW="$(uname -m)"
case "$ARCH_RAW" in
  x86_64|amd64) ARCH="amd64" ;;
  aarch64|arm64) ARCH="arm64" ;;
  *) echo "error: unsupported architecture: $ARCH_RAW (supported: amd64, arm64)" >&2; exit 1 ;;
esac

if ! command -v docker >/dev/null 2>&1; then
  echo "error: Docker is required but was not found on PATH." >&2
  exit 1
fi
if ! docker info >/dev/null 2>&1; then
  echo "error: Docker is installed but the daemon is not accessible." >&2
  exit 1
fi

if [ -z "$BASE_URL" ]; then
  BASE_URL="https://github.com/flotilla-paas/flotilla-core/releases/download/$VERSION"
fi
BASE_URL="${BASE_URL%/}"

TMPDIR="$(mktemp -d)"
trap 'rm -rf "$TMPDIR"' EXIT

fetch() {
  local url="$1" dest="$2"
  if command -v curl >/dev/null 2>&1; then
    curl -fsSL --proto '=https,=file' "$url" -o "$dest"
  elif command -v wget >/dev/null 2>&1; then
    wget -q -O "$dest" "$url"
  else
    echo "error: curl or wget is required to download release assets" >&2
    exit 1
  fi
}

sha256_of() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$1" | awk '{print $1}'
  else
    echo "error: sha256sum or shasum is required to verify release checksums" >&2
    exit 1
  fi
}

ARCHIVE="flotilla_${VERSION}_linux_${ARCH}.tar.gz"
echo "==> Flotilla agent $VERSION installer (linux/$ARCH)"
fetch "$BASE_URL/$ARCHIVE" "$TMPDIR/$ARCHIVE"
fetch "$BASE_URL/checksums.txt" "$TMPDIR/checksums.txt"

EXPECTED="$(awk -v f="$ARCHIVE" '$2 == f || $2 == "*" f { print $1; exit }' "$TMPDIR/checksums.txt")"
if [ -z "$EXPECTED" ]; then
  echo "error: $ARCHIVE is not listed in checksums.txt" >&2
  exit 1
fi
ACTUAL="$(sha256_of "$TMPDIR/$ARCHIVE")"
if [ "$ACTUAL" != "$EXPECTED" ]; then
  echo "error: checksum verification failed for $ARCHIVE" >&2
  exit 1
fi
echo "==> checksum verified"

mkdir -p "$TMPDIR/extract"
tar -xzf "$TMPDIR/$ARCHIVE" -C "$TMPDIR/extract"
for required in flotilla-agent deploy/flotilla-agent.service deploy/uninstall-agent.sh; do
  if [ ! -e "$TMPDIR/extract/$required" ]; then
    echo "error: release archive is missing $required" >&2
    exit 1
  fi
done

priv() {
  if [ "$(id -u)" -eq 0 ]; then
    "$@"
  else
    sudo "$@"
  fi
}

ensure_dir() {
  local dir="$1"
  if [ -d "$dir" ]; then
    return 0
  fi
  if ! mkdir -p "$dir" 2>/dev/null; then
    priv mkdir -p "$dir"
  fi
}

install_file() {
  local src="$1" dest="$2" mode="$3"
  local destdir
  destdir="$(dirname "$dest")"
  ensure_dir "$destdir"
  if [ -w "$destdir" ]; then
    install -m "$mode" "$src" "$dest"
  else
    priv install -m "$mode" "$src" "$dest"
  fi
}

ensure_dir "$PREFIX/bin"
install_file "$TMPDIR/extract/flotilla-agent" "$PREFIX/bin/flotilla-agent" 0755
ensure_dir "$PREFIX/share/flotilla-agent"
install_file "$TMPDIR/extract/deploy/uninstall-agent.sh" "$PREFIX/share/flotilla-agent/uninstall-agent.sh" 0755
ensure_dir "$CONFIG_DIR"
if [ -w "$CONFIG_DIR" ]; then chmod 0700 "$CONFIG_DIR"; else priv chmod 0700 "$CONFIG_DIR"; fi

if [ "$NO_SYSTEMD" != "1" ]; then
  ensure_dir "$SYSTEMD_DIR"
  UNIT_TMP="$TMPDIR/flotilla-agent.service"
  sed \
    -e "s|@BIN_DIR@|$(printf '%s' "$PREFIX/bin" | sed -e 's/[\\&|]/\\&/g')|g" \
    -e "s|@CONFIG_FILE@|$(printf '%s' "$CONFIG_DIR/config.json" | sed -e 's/[\\&|]/\\&/g')|g" \
    "$TMPDIR/extract/deploy/flotilla-agent.service" > "$UNIT_TMP"
  install_file "$UNIT_TMP" "$SYSTEMD_DIR/flotilla-agent.service" 0644
  echo "==> systemd unit installed at $SYSTEMD_DIR/flotilla-agent.service"
  if command -v systemctl >/dev/null 2>&1; then
    if [ "$(id -u)" -eq 0 ]; then systemctl daemon-reload; else sudo systemctl daemon-reload; fi
    if systemctl is-active --quiet flotilla-agent 2>/dev/null; then
      if [ "$(id -u)" -eq 0 ]; then systemctl restart flotilla-agent; else sudo systemctl restart flotilla-agent; fi
    fi
  fi
fi

echo "==> Installed Flotilla agent $VERSION at $PREFIX/bin/flotilla-agent"
if [ "$CONFIG_DIR" = "/etc/flotilla-agent" ]; then
  echo "    next: sudo flotilla-agent enroll <enrollment-key>"
else
  echo "    next: sudo flotilla-agent enroll --config $CONFIG_DIR/config.json <enrollment-key>"
fi
