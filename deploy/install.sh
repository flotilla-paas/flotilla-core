#!/usr/bin/env bash
# Idempotent bootstrap for the Flotilla v0 control plane on a fresh VM.
# Builds the binary, installs Nixpacks if missing, symlinks the systemd unit and
# the shared nginx map, and enables the service. Safe to re-run.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

echo "==> Flotilla install from $ROOT"

# 1. Go toolchain
if ! command -v go >/dev/null 2>&1; then
  export PATH=$PATH:/usr/local/go/bin
fi
command -v go >/dev/null 2>&1 || { echo "!! Go not found. Install Go 1.23+ and re-run."; exit 1; }

# 2. Nixpacks (zero-config git builds)
if ! command -v nixpacks >/dev/null 2>&1; then
  echo "==> Installing Nixpacks"
  curl -fsSL https://nixpacks.com/install.sh | sudo bash
fi

# 3. Build
echo "==> Building bin/flotillad"
GOFLAGS=-mod=mod go build -o bin/flotillad ./cmd/flotillad

# 4. State dir
mkdir -p data

# 5. Shared nginx map (WebSocket upgrade) + conf dir symlink
NGINX_CONF_DIR="${FLOTILLA_NGINX_CONF_DIR:-/etc/nginx/conf.d}"
if [ ! -f deploy/flotilla-maps.conf ]; then
  printf 'map $http_upgrade $connection_upgrade { default upgrade; %s close; }\n' "''" > deploy/flotilla-maps.conf
fi
sudo ln -sf "$ROOT/deploy/flotilla-maps.conf" "$NGINX_CONF_DIR/flotilla-maps.conf"

# 6. systemd unit
sudo ln -sf "$ROOT/deploy/flotillad.service" /etc/systemd/system/flotillad.service
sudo systemctl daemon-reload
sudo systemctl enable --now flotillad

sleep 2
echo "==> Health check"
curl -fsS http://127.0.0.1:8099/api/v0/health && echo
echo "==> Flotilla is running (systemctl status flotillad)"
