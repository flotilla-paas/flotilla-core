#!/usr/bin/env bash
set -euo pipefail

VERSION="${FLOTILLA_VERSION:-v1.1.0}"
PREFIX="${FLOTILLA_PREFIX:-/usr/local}"
STATE_ROOT="${FLOTILLA_ROOT:-/var/lib/flotilla}"
LISTEN="${FLOTILLA_LISTEN:-127.0.0.1:8099}"
PUBLIC_SUFFIX="${FLOTILLA_PUBLIC_SUFFIX:-flotilla.local}"
INGRESS_MODE="${FLOTILLA_INGRESS_MODE:-generic}"
TRUSTED_PROXIES="${FLOTILLA_TRUSTED_PROXIES-127.0.0.1,::1}"
NGINX_CONF_DIR="${FLOTILLA_NGINX_CONF_DIR:-/etc/nginx/conf.d}"
AGENT_LISTEN="${FLOTILLA_AGENT_LISTEN:-0.0.0.0:9443}"
AGENT_ADVERTISE="${FLOTILLA_AGENT_ADVERTISE:-}"
SYSTEMD_DIR="${FLOTILLA_SYSTEMD_DIR:-/etc/systemd/system}"
NO_SYSTEMD="${FLOTILLA_NO_SYSTEMD:-0}"
NO_START="${FLOTILLA_NO_START:-0}"
BASE_URL="${FLOTILLA_RELEASE_BASE_URL:-}"

usage() {
  cat <<'USAGE'
Usage: install.sh [options]

Install Flotilla from a pinned GitHub release tag (default v1.1.0).

Options:
  --version <tag>       Release tag to install (default: v1.1.0 or FLOTILLA_VERSION)
  --prefix <dir>        Install prefix for bin/ and share/ (default: /usr/local)
  --base-url <url>      Override release asset base URL (tests/staging only)
  --no-systemd          Skip systemd unit installation
  --no-start            Render/install unit but do not enable/start/restart systemd
  --systemd-dir <dir>   Unit directory (default: /etc/systemd/system)
  --root <dir>          State root (default: /var/lib/flotilla)
  --help                Show this help

Environment: FLOTILLA_VERSION, FLOTILLA_PREFIX, FLOTILLA_RELEASE_BASE_URL
(staging/tests only), FLOTILLA_ROOT, FLOTILLA_LISTEN, FLOTILLA_PUBLIC_SUFFIX,
FLOTILLA_INGRESS_MODE, FLOTILLA_TRUSTED_PROXIES, FLOTILLA_NGINX_CONF_DIR,
FLOTILLA_AGENT_LISTEN, FLOTILLA_AGENT_ADVERTISE,
FLOTILLA_SYSTEMD_DIR, FLOTILLA_NO_SYSTEMD, FLOTILLA_NO_START.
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
    --root) [ $# -ge 2 ] || { echo "error: --root needs a value" >&2; exit 2; }; STATE_ROOT="$2"; shift 2 ;;
    --root=*) STATE_ROOT="${1#*=}"; shift ;;
    --no-systemd) NO_SYSTEMD=1; shift ;;
    --no-start) NO_START=1; shift ;;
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
  echo "Install Docker Engine (see https://docs.docker.com/engine/install/) and ensure the daemon is running, then re-run this installer." >&2
  exit 1
fi
if ! docker info >/dev/null 2>&1; then
  echo "error: Docker is installed but the daemon is not accessible." >&2
  echo "Start Docker (systemctl start docker), grant the user Docker socket access, and re-run this installer." >&2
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
echo "==> Flotilla $VERSION installer (linux/$ARCH)"
echo "    downloading $BASE_URL/$ARCHIVE"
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
  echo "  expected: $EXPECTED" >&2
  echo "  actual:   $ACTUAL" >&2
  exit 1
fi
echo "==> checksum verified"

mkdir -p "$TMPDIR/extract"
tar -xzf "$TMPDIR/$ARCHIVE" -C "$TMPDIR/extract"
for required in flotillad flotilla flotilla-agent deploy/flotillad.service deploy/flotilla-agent.service deploy/flotilla-maps.conf deploy/install.sh deploy/install-agent.sh deploy/uninstall.sh deploy/uninstall-agent.sh console/index.html; do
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
install_file "$TMPDIR/extract/flotillad" "$PREFIX/bin/flotillad" 0755
install_file "$TMPDIR/extract/flotilla" "$PREFIX/bin/flotilla" 0755
install_file "$TMPDIR/extract/flotilla-agent" "$PREFIX/bin/flotilla-agent" 0755
ensure_dir "$PREFIX/share/flotilla"
rm -rf "$PREFIX/share/flotilla/console" "$PREFIX/share/flotilla/deploy"
cp -a "$TMPDIR/extract/console" "$PREFIX/share/flotilla/console"
cp -a "$TMPDIR/extract/deploy" "$PREFIX/share/flotilla/deploy"
ensure_dir "$STATE_ROOT"
ensure_dir "$STATE_ROOT/data"
if [ -d "$STATE_ROOT" ] && [ -w "$STATE_ROOT" ]; then
  chmod 0700 "$STATE_ROOT/data" 2>/dev/null || true
else
  priv chmod 0700 "$STATE_ROOT/data" 2>/dev/null || true
fi

if [ -d "$NGINX_CONF_DIR" ] && [ -d "$TMPDIR/extract/deploy" ]; then
  MAPS_SRC="$TMPDIR/extract/deploy/flotilla-maps.conf"
  if [ -w "$NGINX_CONF_DIR" ]; then
    install -m 0644 "$MAPS_SRC" "$NGINX_CONF_DIR/flotilla-maps.conf"
    if [ -n "$TRUSTED_PROXIES" ]; then
      cat > "$NGINX_CONF_DIR/flotilla-proxy-headers.conf" <<'HEADERS'
proxy_set_header X-Real-IP $remote_addr;
proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
HEADERS
      chmod 0644 "$NGINX_CONF_DIR/flotilla-proxy-headers.conf"
    else
      rm -f "$NGINX_CONF_DIR/flotilla-proxy-headers.conf"
    fi
  else
    priv install -m 0644 "$MAPS_SRC" "$NGINX_CONF_DIR/flotilla-maps.conf"
    if [ -n "$TRUSTED_PROXIES" ]; then
      cat > "$TMPDIR/proxy-headers.conf" <<'HEADERS'
proxy_set_header X-Real-IP $remote_addr;
proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
HEADERS
      priv install -m 0644 "$TMPDIR/proxy-headers.conf" "$NGINX_CONF_DIR/flotilla-proxy-headers.conf"
    else
      priv rm -f "$NGINX_CONF_DIR/flotilla-proxy-headers.conf"
    fi
  fi
fi

if [ "$NO_SYSTEMD" != "1" ]; then
  ensure_dir "$SYSTEMD_DIR"
  UNIT_TMP="$TMPDIR/flotillad.service"
  sed \
    -e "s|@BIN_DIR@|$(printf '%s' "$PREFIX/bin" | sed -e 's/[\\&|]/\\&/g')|g" \
    -e "s|@STATE_ROOT@|$(printf '%s' "$STATE_ROOT" | sed -e 's/[\\&|]/\\&/g')|g" \
    -e "s|@LISTEN@|$(printf '%s' "$LISTEN" | sed -e 's/[\\&|]/\\&/g')|g" \
    -e "s|@PUBLIC_SUFFIX@|$(printf '%s' "$PUBLIC_SUFFIX" | sed -e 's/[\\&|]/\\&/g')|g" \
    -e "s|@INGRESS_MODE@|$(printf '%s' "$INGRESS_MODE" | sed -e 's/[\\&|]/\\&/g')|g" \
    -e "s|@NGINX_CONF_DIR@|$(printf '%s' "$NGINX_CONF_DIR" | sed -e 's/[\\&|]/\\&/g')|g" \
    -e "s|@TRUSTED_PROXIES@|$(printf '%s' "$TRUSTED_PROXIES" | sed -e 's/[\\&|]/\\&/g' -e 's/"/\\"/g')|g" \
    -e "s|@AGENT_LISTEN@|$(printf '%s' "$AGENT_LISTEN" | sed -e 's/[\\&|]/\\&/g')|g" \
    -e "s|@AGENT_ADVERTISE@|$(printf '%s' "$AGENT_ADVERTISE" | sed -e 's/[\\&|]/\\&/g')|g" \
    "$TMPDIR/extract/deploy/flotillad.service" > "$UNIT_TMP"
  install_file "$UNIT_TMP" "$SYSTEMD_DIR/flotillad.service" 0644
  echo "==> systemd unit installed at $SYSTEMD_DIR/flotillad.service"

  if [ "$NO_START" != "1" ]; then
    if command -v systemctl >/dev/null 2>&1; then
      if [ "$(id -u)" -eq 0 ]; then
        systemctl daemon-reload
        systemctl enable flotillad
        systemctl restart flotillad
      else
        sudo systemctl daemon-reload
        sudo systemctl enable flotillad
        sudo systemctl restart flotillad
      fi
      if command -v nginx >/dev/null 2>&1; then
        if nginx -t >/dev/null 2>&1; then
          if command -v systemctl >/dev/null 2>&1; then
            if [ "$(id -u)" -eq 0 ]; then systemctl reload nginx; else sudo systemctl reload nginx; fi
          fi
        fi
      fi
      HEALTH_ADDR="$LISTEN"
      case "$HEALTH_ADDR" in
        :*) HEALTH_ADDR="127.0.0.1$HEALTH_ADDR" ;;
        0.0.0.0:*) HEALTH_ADDR="127.0.0.1:${HEALTH_ADDR#0.0.0.0:}" ;;
      esac
      healthy=0
      for _ in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15; do
        if command -v curl >/dev/null 2>&1; then
          if curl -fsS "http://$HEALTH_ADDR/api/v1/health" >/dev/null 2>&1; then
            healthy=1
            break
          fi
        elif command -v wget >/dev/null 2>&1; then
          if wget -q -O /dev/null "http://$HEALTH_ADDR/api/v1/health" 2>/dev/null; then
            healthy=1
            break
          fi
        fi
        sleep 1
      done
      if [ "$healthy" -ne 1 ]; then
        echo "!! installed, but health check failed at http://$HEALTH_ADDR/api/v1/health (check systemctl status flotillad)" >&2
        exit 1
      fi
    else
      echo "warning: systemctl not found; unit installed but service not started" >&2
    fi
  fi
fi

echo "==> Installed Flotilla $VERSION"
echo "    binaries: $PREFIX/bin/flotillad and $PREFIX/bin/flotilla"
echo "    Console assets: $PREFIX/share/flotilla/console"
echo "    state: $STATE_ROOT"
echo "Next steps:"
echo "  1. Configure TLS/nginx for api.<domain> and console.<domain>."
echo "  2. Start flotillad. On first start the admin setup token is written to $STATE_ROOT/data/setup-token (mode 0600)."
echo "  3. Complete setup via POST /api/v1/setup using the token, then log in with: $PREFIX/bin/flotilla auth login --api-url https://api.<domain>"
echo "  4. Never share the setup token or admin password in logs or chat."
echo "  5. Uninstall with: $PREFIX/share/flotilla/deploy/uninstall.sh (state is retained unless --purge-state)."
