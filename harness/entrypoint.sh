#!/bin/sh
set -eu

mkdir -p /workspace
if [ -d /src ]; then
  tar -C /src \
    --exclude='./console/node_modules' \
    --exclude='./console/.next' \
    --exclude='./console/out' \
    --exclude='./console/tsconfig.tsbuildinfo' \
    --exclude='./dist' \
    --exclude='./bin' \
    -cf - . | tar -C /workspace -xf -
fi
cd /workspace
if [ -d /workspace/.git ]; then
  git config --system --add safe.directory /workspace
fi

if [ "${FLOTILLA_HARNESS_NO_DOCKER:-0}" != "1" ]; then
  export DOCKER_HOST=unix:///var/run/docker.sock
  rm -f /var/run/docker.sock
  dockerd --host=unix:///var/run/docker.sock --storage-driver=vfs >/var/log/flotilla-dockerd.log 2>&1 &
  ready=0
  for _ in $(seq 1 60); do
    if docker info >/dev/null 2>&1; then
      ready=1
      break
    fi
    sleep 1
  done
  if [ "$ready" != "1" ]; then
    cat /var/log/flotilla-dockerd.log >&2
    echo "error: nested Docker daemon failed to start" >&2
    exit 1
  fi
fi

exec "$@"
