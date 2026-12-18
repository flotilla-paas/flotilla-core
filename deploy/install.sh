#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

LISTEN="${FLOTILLA_LISTEN:-127.0.0.1:8099}"
STATE_ROOT="${FLOTILLA_ROOT:-/var/lib/flotilla}"
PUBLIC_SUFFIX="${FLOTILLA_PUBLIC_SUFFIX:-flotilla.local}"
INGRESS_MODE="${FLOTILLA_INGRESS_MODE:-generic}"
TRUSTED_PROXIES="${FLOTILLA_TRUSTED_PROXIES-127.0.0.1,::1}"
NGINX_CONF_DIR="${FLOTILLA_NGINX_CONF_DIR:-/etc/nginx/conf.d}"
UNIT_PATH="/etc/systemd/system/flotillad.service"

run_root() {
  if [ "$(id -u)" -eq 0 ]; then
    "$@"
  else
    sudo "$@"
  fi
}

echo "==> Flotilla install from $ROOT"
echo "    root=$STATE_ROOT listen=$LISTEN suffix=$PUBLIC_SUFFIX ingress=$INGRESS_MODE trusted_proxies=$TRUSTED_PROXIES"

if ! command -v go >/dev/null 2>&1; then
  export PATH="$PATH:/usr/local/go/bin"
fi
command -v go >/dev/null 2>&1 || { echo "!! Go not found. Install Go 1.26+ and re-run."; exit 1; }
command -v docker >/dev/null 2>&1 || { echo "!! Docker not found."; exit 1; }
command -v nginx >/dev/null 2>&1 || { echo "!! nginx not found."; exit 1; }

if ! command -v nixpacks >/dev/null 2>&1; then
  echo "==> Installing Nixpacks"
  curl -fsSL https://nixpacks.com/install.sh | run_root bash
fi

echo "==> Building bin/flotillad"
mkdir -p "$ROOT/bin"
run_root mkdir -p "$STATE_ROOT/data"
go build -o "$ROOT/bin/flotillad" ./cmd/flotillad

if [ ! -f "$ROOT/deploy/flotilla-maps.conf" ]; then
  printf "map \$http_upgrade \$connection_upgrade { default upgrade; '' close; }\n" > "$ROOT/deploy/flotilla-maps.conf"
fi
run_root mkdir -p "$NGINX_CONF_DIR"
run_root ln -sf "$ROOT/deploy/flotilla-maps.conf" "$NGINX_CONF_DIR/flotilla-maps.conf"

tmp_unit="$(mktemp)"
trap 'rm -f "$tmp_unit"' EXIT
sed \
  -e "s|@ROOT@|$ROOT|g" \
  -e "s|@STATE_ROOT@|$STATE_ROOT|g" \
  -e "s|@LISTEN@|$LISTEN|g" \
  -e "s|@PUBLIC_SUFFIX@|$PUBLIC_SUFFIX|g" \
  -e "s|@INGRESS_MODE@|$INGRESS_MODE|g" \
  -e "s|@TRUSTED_PROXIES@|$TRUSTED_PROXIES|g" \
  "$ROOT/deploy/flotillad.service" > "$tmp_unit"
run_root install -m 0644 "$tmp_unit" "$UNIT_PATH"
run_root systemctl daemon-reload
run_root systemctl enable --now flotillad
run_root systemctl restart flotillad

HEALTH_ADDR="$LISTEN"
case "$HEALTH_ADDR" in
  :*) HEALTH_ADDR="127.0.0.1$HEALTH_ADDR" ;;
  0.0.0.0:*) HEALTH_ADDR="127.0.0.1:${HEALTH_ADDR#0.0.0.0:}" ;;
esac
healthy=0
for ((i = 1; i <= 30; i++)); do
  if curl -fsS "http://$HEALTH_ADDR/api/v1/health" >/dev/null 2>&1; then
    healthy=1
    break
  fi
  sleep 1
done
if [ "$healthy" -ne 1 ]; then
  echo "!! health check failed at http://$HEALTH_ADDR/api/v1/health" >&2
  exit 1
fi
curl -fsS "http://$HEALTH_ADDR/api/v1/health" && echo
echo "==> Flotilla is running (systemctl status flotillad)"
