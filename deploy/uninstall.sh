#!/usr/bin/env bash
set -euo pipefail

PREFIX="${FLOTILLA_PREFIX:-/usr/local}"
STATE_ROOT="${FLOTILLA_ROOT:-/var/lib/flotilla}"
SYSTEMD_DIR="${FLOTILLA_SYSTEMD_DIR:-/etc/systemd/system}"
NGINX_CONF_DIR="${FLOTILLA_NGINX_CONF_DIR:-/etc/nginx/conf.d}"
PURGE_STATE=0

usage() {
  cat <<'USAGE'
Usage: uninstall.sh [options]

Remove a Flotilla host install. State is preserved unless --purge-state is set.

Options:
  --prefix <dir>         Install prefix (default: /usr/local)
  --root <dir>           State root (default: /var/lib/flotilla)
  --systemd-dir <dir>    systemd unit directory (default: /etc/systemd/system)
  --nginx-conf-dir <dir> nginx drop-in directory (default: /etc/nginx/conf.d)
  --purge-state          Also delete the state root, database, secrets, certificates, and backups
  --help                 Show this help

Environment: FLOTILLA_PREFIX, FLOTILLA_ROOT, FLOTILLA_SYSTEMD_DIR,
FLOTILLA_NGINX_CONF_DIR.
USAGE
}

while [ $# -gt 0 ]; do
  case "$1" in
    --prefix) [ $# -ge 2 ] || { echo "error: --prefix needs a value" >&2; exit 2; }; PREFIX="$2"; shift 2 ;;
    --prefix=*) PREFIX="${1#*=}"; shift ;;
    --root) [ $# -ge 2 ] || { echo "error: --root needs a value" >&2; exit 2; }; STATE_ROOT="$2"; shift 2 ;;
    --root=*) STATE_ROOT="${1#*=}"; shift ;;
    --systemd-dir) [ $# -ge 2 ] || { echo "error: --systemd-dir needs a value" >&2; exit 2; }; SYSTEMD_DIR="$2"; shift 2 ;;
    --systemd-dir=*) SYSTEMD_DIR="${1#*=}"; shift ;;
    --nginx-conf-dir) [ $# -ge 2 ] || { echo "error: --nginx-conf-dir needs a value" >&2; exit 2; }; NGINX_CONF_DIR="$2"; shift 2 ;;
    --nginx-conf-dir=*) NGINX_CONF_DIR="${1#*=}"; shift ;;
    --purge-state) PURGE_STATE=1; shift ;;
    --help|-h) usage; exit 0 ;;
    *) echo "error: unknown option: $1" >&2; usage >&2; exit 2 ;;
  esac
done

if [ "$PURGE_STATE" = "1" ]; then
  case "$STATE_ROOT" in
    ""|"/"|"."|"..") echo "error: refusing to purge unsafe state root: $STATE_ROOT" >&2; exit 2 ;;
  esac
fi

priv() {
  if [ "$(id -u)" -eq 0 ]; then
    "$@"
  else
    sudo "$@"
  fi
}

remove_path() {
  local path="$1"
  if [ -e "$path" ] || [ -L "$path" ]; then
    if [ -w "$(dirname "$path")" ]; then
      rm -rf -- "$path"
    else
      priv rm -rf -- "$path"
    fi
  fi
}

UNIT="$SYSTEMD_DIR/flotillad.service"
AGENT_UNIT="$SYSTEMD_DIR/flotilla-agent.service"
if [ -f "$AGENT_UNIT" ]; then
  if command -v systemctl >/dev/null 2>&1; then
    if [ "$(id -u)" -eq 0 ]; then
      systemctl disable --now flotilla-agent >/dev/null 2>&1 || true
    else
      sudo systemctl disable --now flotilla-agent >/dev/null 2>&1 || true
    fi
  fi
  remove_path "$AGENT_UNIT"
  echo "==> removed systemd unit $AGENT_UNIT"
fi
if [ -f "$UNIT" ]; then
  if command -v systemctl >/dev/null 2>&1; then
    if [ "$(id -u)" -eq 0 ]; then
      systemctl disable --now flotillad >/dev/null 2>&1 || true
    else
      sudo systemctl disable --now flotillad >/dev/null 2>&1 || true
    fi
  fi
  remove_path "$UNIT"
  if command -v systemctl >/dev/null 2>&1; then
    if [ "$(id -u)" -eq 0 ]; then
      systemctl daemon-reload >/dev/null 2>&1 || true
    else
      sudo systemctl daemon-reload >/dev/null 2>&1 || true
    fi
  fi
  echo "==> removed systemd unit $UNIT"
fi

if [ -d "$NGINX_CONF_DIR" ]; then
  for pattern in flotilla-maps.conf flotilla-proxy-headers.conf flotilla-http.conf flotilla-system.conf 'flotilla-svc-*.conf'; do
    for path in "$NGINX_CONF_DIR"/$pattern; do
      [ -e "$path" ] || [ -L "$path" ] || continue
      remove_path "$path"
    done
  done
  if command -v nginx >/dev/null 2>&1 && nginx -t >/dev/null 2>&1; then
    if command -v systemctl >/dev/null 2>&1; then
      if [ "$(id -u)" -eq 0 ]; then systemctl reload nginx >/dev/null 2>&1 || true; else sudo systemctl reload nginx >/dev/null 2>&1 || true; fi
    fi
  fi
  echo "==> removed Flotilla nginx drop-ins from $NGINX_CONF_DIR"
fi

remove_path "$PREFIX/bin/flotillad"
remove_path "$PREFIX/bin/flotilla"
remove_path "$PREFIX/bin/flotilla-agent"
remove_path "$PREFIX/share/flotilla"
remove_path "$PREFIX/share/flotilla-agent"
echo "==> removed Flotilla binaries and assets from $PREFIX"

if [ "$PURGE_STATE" = "1" ]; then
  remove_path "$STATE_ROOT"
  echo "==> purged state root $STATE_ROOT"
else
  echo "==> retained state root $STATE_ROOT (use --purge-state to delete it)"
fi

echo "Uninstall complete. Deployed service containers, volumes, networks, and the Docker daemon were not changed."
