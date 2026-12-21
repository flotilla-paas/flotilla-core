#!/usr/bin/env bash
set -euo pipefail

PREFIX="${FLOTILLA_PREFIX:-/usr/local}"
SYSTEMD_DIR="${FLOTILLA_SYSTEMD_DIR:-/etc/systemd/system}"
CONFIG_DIR="${FLOTILLA_AGENT_CONFIG_DIR:-/etc/flotilla-agent}"
PURGE_CONFIG=0

usage() {
  cat <<'USAGE'
Usage: uninstall-agent.sh [options]

Remove the Flotilla worker agent binary and systemd unit. Agent credentials in
the config directory are preserved unless --purge-config is set.

Options:
  --prefix <dir>        Install prefix (default: /usr/local)
  --systemd-dir <dir>   systemd unit directory (default: /etc/systemd/system)
  --config-dir <dir>    Agent config directory (default: /etc/flotilla-agent)
  --purge-config        Also delete the config directory (contains node key/certificate)
  --help                Show this help
USAGE
}

while [ $# -gt 0 ]; do
  case "$1" in
    --prefix) [ $# -ge 2 ] || { echo "error: --prefix needs a value" >&2; exit 2; }; PREFIX="$2"; shift 2 ;;
    --prefix=*) PREFIX="${1#*=}"; shift ;;
    --systemd-dir) [ $# -ge 2 ] || { echo "error: --systemd-dir needs a value" >&2; exit 2; }; SYSTEMD_DIR="$2"; shift 2 ;;
    --systemd-dir=*) SYSTEMD_DIR="${1#*=}"; shift ;;
    --config-dir) [ $# -ge 2 ] || { echo "error: --config-dir needs a value" >&2; exit 2; }; CONFIG_DIR="$2"; shift 2 ;;
    --config-dir=*) CONFIG_DIR="${1#*=}"; shift ;;
    --purge-config) PURGE_CONFIG=1; shift ;;
    --help|-h) usage; exit 0 ;;
    *) echo "error: unknown option: $1" >&2; usage >&2; exit 2 ;;
  esac
done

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

UNIT="$SYSTEMD_DIR/flotilla-agent.service"
if [ -f "$UNIT" ]; then
  if command -v systemctl >/dev/null 2>&1; then
    if [ "$(id -u)" -eq 0 ]; then
      systemctl disable --now flotilla-agent >/dev/null 2>&1 || true
    else
      sudo systemctl disable --now flotilla-agent >/dev/null 2>&1 || true
    fi
  fi
  remove_path "$UNIT"
  if command -v systemctl >/dev/null 2>&1; then
    if [ "$(id -u)" -eq 0 ]; then systemctl daemon-reload >/dev/null 2>&1 || true; else sudo systemctl daemon-reload >/dev/null 2>&1 || true; fi
  fi
  echo "==> removed systemd unit $UNIT"
fi

remove_path "$PREFIX/bin/flotilla-agent"
remove_path "$PREFIX/share/flotilla-agent"
if [ "$PURGE_CONFIG" = "1" ]; then
  remove_path "$CONFIG_DIR"
  echo "==> purged agent config $CONFIG_DIR"
else
  echo "==> retained agent config $CONFIG_DIR (use --purge-config to delete node credentials)"
fi
echo "Agent uninstall complete. Deployed service containers, volumes, and networks remain on this node."
