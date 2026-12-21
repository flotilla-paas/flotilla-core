#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
cd -- "$ROOT"

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
VERSION="v0.0.0-smoke"
OUT="$TMP/dist"
mkdir -p "$TMP/bin"

cat > "$TMP/bin/docker" <<'FAKE'
#!/usr/bin/env bash
if [ "${1:-}" = "info" ]; then
  echo "fake docker daemon for install smoke"
  exit 0
fi
echo "unexpected docker call: $*" >&2
exit 1
FAKE
chmod +x "$TMP/bin/docker"
export PATH="$TMP/bin:$PATH"

echo "==> staging release artifacts"
./scripts/release-build.sh "$VERSION" "$OUT" >/dev/null

PREFIX="$TMP/prefix"
STATE="$TMP/state"
UNITS="$TMP/units"
NGINX_CONF="$TMP/nginx-conf"
mkdir -p "$STATE/data" "$NGINX_CONF"
export FLOTILLA_NGINX_CONF_DIR="$NGINX_CONF"
SECRET_MARKER="smoke-secret-marker-value"
printf '%s' "$SECRET_MARKER" > "$STATE/data/setup-token"
chmod 0600 "$STATE/data/setup-token"

echo "==> release checksums verify"
(cd "$OUT" && sha256sum -c checksums.txt >/dev/null)

echo "==> curl HTTPS protocol allowlist works"
if command -v curl >/dev/null 2>&1; then
  if curl -fsSL --proto '=https,file' --max-time 2 https://127.0.0.1:1/ -o /dev/null 2>"$TMP/curl.err" || true; then :; fi
  if grep -q 'Protocol "https" is disabled' "$TMP/curl.err"; then
    echo "error: curl protocol allowlist disables HTTPS" >&2
    exit 1
  fi
fi

echo "==> clean-prefix install with checksum verification"
OUTPUT="$(FLOTILLA_NO_START=1 ./deploy/install.sh \
  --version "$VERSION" \
  --base-url "file://$OUT" \
  --prefix "$PREFIX" \
  --root "$STATE" \
  --systemd-dir "$UNITS" 2>&1)"
if grep -Fq "$SECRET_MARKER" <<< "$OUTPUT"; then
  echo "error: installer output leaked setup token contents" >&2
  exit 1
fi
if [ ! -x "$PREFIX/bin/flotillad" ] || [ ! -x "$PREFIX/bin/flotilla" ]; then
  echo "error: installed binaries missing" >&2
  exit 1
fi
if [ ! -f "$PREFIX/share/flotilla/console/index.html" ]; then
  echo "error: installed Console static assets missing" >&2
  exit 1
fi
if [ ! -x "$PREFIX/share/flotilla/deploy/uninstall.sh" ]; then
  echo "error: installed uninstall script missing" >&2
  exit 1
fi
if [ ! -f "$PREFIX/share/flotilla/deploy/install-agent.sh" ] || [ ! -f "$PREFIX/share/flotilla/deploy/install.sh" ]; then
  echo "error: installed installer scripts missing" >&2
  exit 1
fi
DEB_VERSION="${VERSION#v}"
DEB="$OUT/flotilla-agent_${DEB_VERSION}_amd64.deb"
if [ ! -f "$DEB" ]; then
  echo "error: agent deb package missing: $DEB" >&2
  exit 1
fi
if command -v dpkg-deb >/dev/null 2>&1; then
  dpkg-deb -I "$DEB" >/dev/null
  DEB_CONTROL_VERSION="$(dpkg-deb -f "$DEB" Version)"
  case "$VERSION" in
    *-*) EXPECTED_CONTROL_VERSION="$(printf '%s' "${VERSION#v}" | tr '-' '~')" ;;
    *) EXPECTED_CONTROL_VERSION="${VERSION#v}" ;;
  esac
  if [ "$DEB_CONTROL_VERSION" != "$EXPECTED_CONTROL_VERSION" ]; then
    echo "error: deb control version $DEB_CONTROL_VERSION, want $EXPECTED_CONTROL_VERSION" >&2
    exit 1
  fi
  mkdir -p "$TMP/deb-extract"
  dpkg-deb -x "$DEB" "$TMP/deb-extract"
  if [ ! -x "$TMP/deb-extract/usr/bin/flotilla-agent" ] || [ ! -f "$TMP/deb-extract/lib/systemd/system/flotilla-agent.service" ]; then
    echo "error: agent deb package contents missing" >&2
    exit 1
  fi
  if [ "$(stat -c %a "$TMP/deb-extract/etc/flotilla-agent")" != "700" ]; then
    echo "error: agent deb config directory mode is not 0700" >&2
    exit 1
  fi
fi
grep -Fq "$VERSION" <<< "$("$PREFIX/bin/flotillad" version)"
grep -Fq "$VERSION" <<< "$("$PREFIX/bin/flotilla" version)"
if [ ! -f "$UNITS/flotillad.service" ]; then
  echo "error: systemd unit not rendered" >&2
  exit 1
fi
grep -Fq "ExecStart=$PREFIX/bin/flotillad" "$UNITS/flotillad.service"
grep -Fq "FLOTILLA_ROOT=$STATE" "$UNITS/flotillad.service"
if grep -Fq "$SECRET_MARKER" "$UNITS/flotillad.service"; then
  echo "error: systemd unit contains secret" >&2
  exit 1
fi
if [ "$(cat "$STATE/data/setup-token")" != "$SECRET_MARKER" ]; then
  echo "error: installer modified state setup token" >&2
  exit 1
fi

echo "==> agent install"
AGENT_CONFIG_DIR="$TMP/agent-config"
./deploy/install-agent.sh \
  --version "$VERSION" \
  --base-url "file://$OUT" \
  --prefix "$PREFIX" \
  --systemd-dir "$UNITS" \
  --config-dir "$AGENT_CONFIG_DIR" >/dev/null
if [ ! -x "$PREFIX/bin/flotilla-agent" ]; then
  echo "error: installed agent binary missing" >&2
  exit 1
fi
grep -Fq "$VERSION" <<< "$("$PREFIX/bin/flotilla-agent" version)"
if [ ! -f "$UNITS/flotilla-agent.service" ]; then
  echo "error: agent systemd unit not rendered" >&2
  exit 1
fi
grep -Fq "ExecStart=$PREFIX/bin/flotilla-agent run --config $AGENT_CONFIG_DIR/config.json" "$UNITS/flotilla-agent.service"
if [ ! -x "$PREFIX/share/flotilla-agent/uninstall-agent.sh" ]; then
  echo "error: agent uninstall script missing" >&2
  exit 1
fi
if [ "$(stat -c %a "$AGENT_CONFIG_DIR")" != "700" ]; then
  echo "error: agent config directory mode is not 0700" >&2
  exit 1
fi

echo "==> idempotent reinstall"
FLOTILLA_NO_START=1 ./deploy/install.sh \
  --version "$VERSION" \
  --base-url "file://$OUT" \
  --prefix "$PREFIX" \
  --root "$STATE" \
  --systemd-dir "$UNITS" >/dev/null
grep -Fq "$VERSION" <<< "$("$PREFIX/bin/flotillad" version)"

echo "==> tampered archive is rejected"
cp -a "$OUT" "$TMP/tampered"
printf 'tampered' >> "$TMP/tampered/flotilla_${VERSION}_linux_amd64.tar.gz"
if FLOTILLA_NO_START=1 ./deploy/install.sh \
  --version "$VERSION" \
  --base-url "file://$TMP/tampered" \
  --prefix "$TMP/tampered-prefix" \
  --root "$STATE" \
  --systemd-dir "$UNITS" >/dev/null 2>&1; then
  echo "error: installer accepted tampered archive" >&2
  exit 1
fi

echo "==> missing Docker guidance"
NO_DOCKER="$TMP/no-docker"
mkdir -p "$NO_DOCKER"
for dir in /bin /usr/bin /usr/local/bin; do
  [ -d "$dir" ] || continue
  for file in "$dir"/*; do
    name="$(basename "$file")"
    [ "$name" = "docker" ] && continue
    [ -e "$NO_DOCKER/$name" ] || ln -s "$file" "$NO_DOCKER/$name"
  done
done
NO_DOCKER_OUTPUT=""
if NO_DOCKER_OUTPUT="$(PATH="$NO_DOCKER" ./deploy/install.sh --version "$VERSION" --base-url "file://$OUT" --prefix "$TMP/nodocker-prefix" --root "$STATE" --no-systemd 2>&1)"; then
  echo "error: installer should fail without Docker" >&2
  exit 1
fi
if ! grep -Fq "Docker is required" <<< "$NO_DOCKER_OUTPUT"; then
  echo "error: missing-Docker failure did not mention Docker: $NO_DOCKER_OUTPUT" >&2
  exit 1
fi

echo "==> uninstall preserves state and removes installed files"
"$PREFIX/share/flotilla/deploy/uninstall.sh" \
  --prefix "$PREFIX" \
  --root "$STATE" \
  --systemd-dir "$UNITS" \
  --nginx-conf-dir "$NGINX_CONF" >/dev/null
if [ -e "$PREFIX/bin/flotillad" ] || [ -e "$PREFIX/bin/flotilla" ] || [ -e "$PREFIX/bin/flotilla-agent" ] || [ -e "$PREFIX/share/flotilla" ]; then
  echo "error: uninstall left installed files behind" >&2
  exit 1
fi
if [ -e "$UNITS/flotillad.service" ] || [ -e "$UNITS/flotilla-agent.service" ]; then
  echo "error: uninstall left systemd unit behind" >&2
  exit 1
fi
if [ -e "$NGINX_CONF/flotilla-maps.conf" ]; then
  echo "error: uninstall left nginx map behind" >&2
  exit 1
fi
if [ "$(cat "$STATE/data/setup-token")" != "$SECRET_MARKER" ]; then
  echo "error: uninstall without --purge-state modified or removed state" >&2
  exit 1
fi

echo "==> reinstall then uninstall with state purge"
FLOTILLA_NO_START=1 ./deploy/install.sh \
  --version "$VERSION" \
  --base-url "file://$OUT" \
  --prefix "$PREFIX" \
  --root "$STATE" \
  --systemd-dir "$UNITS" >/dev/null
"$PREFIX/share/flotilla/deploy/uninstall.sh" \
  --prefix "$PREFIX" \
  --root "$STATE" \
  --systemd-dir "$UNITS" \
  --nginx-conf-dir "$NGINX_CONF" \
  --purge-state >/dev/null
if [ -e "$STATE" ]; then
  echo "error: uninstall --purge-state left state root behind" >&2
  exit 1
fi

echo "test-release-install: ok"
