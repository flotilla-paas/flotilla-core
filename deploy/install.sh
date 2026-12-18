#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

LISTEN="${FLOTILLA_LISTEN:-127.0.0.1:8099}"
STATE_ROOT="${FLOTILLA_ROOT:-/var/lib/flotilla}"
PUBLIC_SUFFIX="${FLOTILLA_PUBLIC_SUFFIX:-flotilla.local}"
INGRESS_MODE="${FLOTILLA_INGRESS_MODE:-generic}"
TRUSTED_PROXIES="${FLOTILLA_TRUSTED_PROXIES-127.0.0.1,::1}"
TRUSTED_PROXY_SECRET="${FLOTILLA_TRUSTED_PROXY_SECRET-}"
NGINX_CONF_DIR="${FLOTILLA_NGINX_CONF_DIR:-/etc/nginx/conf.d}"
UNIT_PATH="/etc/systemd/system/flotillad.service"
PROXY_ENV_PATH="$STATE_ROOT/data/trusted-proxy.env"
PROXY_SECRET_PATH="$STATE_ROOT/data/trusted-proxy-secret"
PROXY_NGINX_PATH="$STATE_ROOT/data/trusted-proxy-nginx.conf"

run_root() {
  if [ "$(id -u)" -eq 0 ]; then
    "$@"
  else
    sudo "$@"
  fi
}

require_single_line() {
  case "$2" in
    *$'\n'*|*$'\r'*) printf '!! %s must not contain newlines\n' "$1" >&2; exit 1 ;;
  esac
}

systemd_env_value() {
  local value="$1"
  value="${value//\\/\\\\}"
  value="${value//\"/\\\"}"
  printf '%s' "$value"
}

sed_replacement() {
  printf '%s' "$1" | sed -e 's/[\\&|]/\\&/g'
}

nginx_value() {
  require_single_line FLOTILLA_TRUSTED_PROXY_SECRET "$1"
  printf '%s' "$1" | sed -e 's/[\\"$]/\\&/g'
}

echo "==> Flotilla install from $ROOT"
echo "    root=$STATE_ROOT listen=$LISTEN suffix=$PUBLIC_SUFFIX ingress=$INGRESS_MODE trusted_proxies=$TRUSTED_PROXIES"

require_single_line ROOT "$ROOT"
require_single_line FLOTILLA_ROOT "$STATE_ROOT"
require_single_line FLOTILLA_LISTEN "$LISTEN"
require_single_line FLOTILLA_PUBLIC_SUFFIX "$PUBLIC_SUFFIX"
require_single_line FLOTILLA_INGRESS_MODE "$INGRESS_MODE"
require_single_line FLOTILLA_TRUSTED_PROXIES "$TRUSTED_PROXIES"
require_single_line FLOTILLA_TRUSTED_PROXY_SECRET "$TRUSTED_PROXY_SECRET"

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
tmp_proxy_env="$(mktemp)"
tmp_proxy_secret="$(mktemp)"
tmp_proxy_nginx="$(mktemp)"
trap 'rm -f "$tmp_unit" "$tmp_proxy_env" "$tmp_proxy_secret" "$tmp_proxy_nginx"' EXIT
if [ -n "$TRUSTED_PROXIES" ]; then
  if [ -z "$TRUSTED_PROXY_SECRET" ]; then
    if run_root test -s "$PROXY_SECRET_PATH"; then
      TRUSTED_PROXY_SECRET="$(run_root cat "$PROXY_SECRET_PATH")"
    else
      TRUSTED_PROXY_SECRET="$(od -An -N32 -tx1 /dev/urandom | tr -d ' \n')"
    fi
  fi
  require_single_line FLOTILLA_TRUSTED_PROXY_SECRET "$TRUSTED_PROXY_SECRET"
  printf '%s\n' "$TRUSTED_PROXY_SECRET" > "$tmp_proxy_secret"
  run_root install -m 0600 "$tmp_proxy_secret" "$PROXY_SECRET_PATH"
  printf 'FLOTILLA_TRUSTED_PROXY_SECRET="%s"\n' "$(systemd_env_value "$TRUSTED_PROXY_SECRET")" > "$tmp_proxy_env"
  run_root install -m 0600 "$tmp_proxy_env" "$PROXY_ENV_PATH"
  {
    printf "proxy_set_header X-Real-IP \$remote_addr;\n"
    printf "proxy_set_header X-Forwarded-For \$proxy_add_x_forwarded_for;\n"
    printf 'proxy_set_header X-Flotilla-Proxy-Secret "%s";\n' "$(nginx_value "$TRUSTED_PROXY_SECRET")"
  } > "$tmp_proxy_nginx"
  run_root install -m 0600 "$tmp_proxy_nginx" "$PROXY_NGINX_PATH"
else
  run_root rm -f "$PROXY_ENV_PATH" "$PROXY_NGINX_PATH"
fi
ROOT_SED="$(sed_replacement "$ROOT")"
STATE_ROOT_SED="$(sed_replacement "$STATE_ROOT")"
LISTEN_SED="$(sed_replacement "$LISTEN")"
PUBLIC_SUFFIX_SED="$(sed_replacement "$PUBLIC_SUFFIX")"
INGRESS_MODE_SED="$(sed_replacement "$INGRESS_MODE")"
TRUSTED_PROXIES_SED="$(sed_replacement "$(systemd_env_value "$TRUSTED_PROXIES")")"
PROXY_ENV_SED="$(sed_replacement "$PROXY_ENV_PATH")"
sed \
  -e "s|@ROOT@|$ROOT_SED|g" \
  -e "s|@STATE_ROOT@|$STATE_ROOT_SED|g" \
  -e "s|@LISTEN@|$LISTEN_SED|g" \
  -e "s|@PUBLIC_SUFFIX@|$PUBLIC_SUFFIX_SED|g" \
  -e "s|@INGRESS_MODE@|$INGRESS_MODE_SED|g" \
  -e "s|@TRUSTED_PROXIES@|$TRUSTED_PROXIES_SED|g" \
  -e "s|@PROXY_ENV@|$PROXY_ENV_SED|g" \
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
