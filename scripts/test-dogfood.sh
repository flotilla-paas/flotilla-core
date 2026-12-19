#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
cd -- "$ROOT"

if [ "${FLOTILLA_HARNESS:-0}" != "1" ] && [ "${FLOTILLA_DOGFOOD_ALLOW_HOST:-0}" != "1" ]; then
  echo "error: run this suite through ./scripts/test-harness.sh dogfood (or set FLOTILLA_DOGFOOD_ALLOW_HOST=1 on a disposable host)" >&2
  exit 2
fi

for tool in docker nginx openssl curl jq go node npm sha256sum; do
  if ! command -v "$tool" >/dev/null 2>&1; then
    echo "error: $tool is required for test-dogfood.sh" >&2
    exit 1
  fi
done
if ! docker info >/dev/null 2>&1; then
  echo "error: Docker daemon is unavailable" >&2
  exit 1
fi

TMP="$(mktemp -d /tmp/flotilla-dogfood.XXXXXX)"
FLOTILLAD_PID=""
CONSOLE_PID=""
NGINX_STARTED=0

cleanup() {
  set +e
  if [ -n "$FLOTILLAD_PID" ]; then kill "$FLOTILLAD_PID" 2>/dev/null; wait "$FLOTILLAD_PID" 2>/dev/null; fi
  if [ -n "$CONSOLE_PID" ]; then kill "$CONSOLE_PID" 2>/dev/null; wait "$CONSOLE_PID" 2>/dev/null; fi
  if [ "$NGINX_STARTED" = "1" ]; then nginx -s stop >/dev/null 2>&1; fi
  rm -rf "$TMP"
}
trap cleanup EXIT

fail() {
  echo "test-dogfood: failed: $1" >&2
  if [ -f "$TMP/flotillad.log" ]; then
    tail -80 "$TMP/flotillad.log" >&2 || true
  fi
  exit 1
}

step() { echo "==> $1"; }

HOST="flotilla.test"
API="https://api.${HOST}"
CONSOLE="https://console.${HOST}"
SERVICE_HOST="whoami.production.dogfood.${HOST}"
CA="$TMP/certs/ca.crt"
CERT="$TMP/certs/fullchain.pem"
KEY="$TMP/certs/privkey.pem"
STATE_ROOT="$TMP/state"
PREFIX="$TMP/prefix"
BIN="$PREFIX/bin"
NGINX_CONF="/etc/nginx/conf.d"
DOGFOOD_VERSION="v0.0.0-dogfood"

step "stage release artifacts and install into a clean prefix"
mkdir -p "$BIN" "$STATE_ROOT/data" "$STATE_ROOT/deploy" "$STATE_ROOT/backups" "$STATE_ROOT/certs" "$TMP/certs" "$TMP/console" "$TMP/dist" "$NGINX_CONF"
./scripts/release-build.sh "$DOGFOOD_VERSION" "$TMP/dist" >"$TMP/release-build.log" 2>&1 || {
  tail -80 "$TMP/release-build.log" >&2 || true
  fail "release build failed"
}
FLOTILLA_NO_START=1 FLOTILLA_NGINX_CONF_DIR="$NGINX_CONF" ./deploy/install.sh \
  --version "$DOGFOOD_VERSION" \
  --base-url "file://$TMP/dist" \
  --prefix "$PREFIX" \
  --root "$STATE_ROOT" \
  --systemd-dir "$TMP/units" >"$TMP/install.log" 2>&1 || {
  tail -80 "$TMP/install.log" >&2 || true
  fail "release installer failed"
}
FLOTILLAD_VERSION="$("$BIN/flotillad" version)"
grep -Fq "$DOGFOOD_VERSION" <<<"$FLOTILLAD_VERSION" || fail "installed flotillad version mismatch"
FLOTILLA_VERSION="$("$BIN/flotilla" version)"
grep -Fq "$DOGFOOD_VERSION" <<<"$FLOTILLA_VERSION" || fail "installed flotilla version mismatch"
cp -a "$PREFIX/share/flotilla/console/." "$TMP/console/"

step "create local CA and exact-hostname certificate"
openssl req -x509 -newkey rsa:2048 -nodes -keyout "$TMP/certs/ca.key" -out "$CA" -days 2 -subj "/CN=Flotilla Dogfood CA" >/dev/null 2>&1
cat > "$TMP/certs/san.cnf" <<SAN
[req]
distinguished_name=dn
req_extensions=req_ext
prompt=no
[dn]
CN=${HOST}
[req_ext]
subjectAltName=@alt
[alt]
DNS.1=${HOST}
DNS.2=www.${HOST}
DNS.3=api.${HOST}
DNS.4=console.${HOST}
DNS.5=${SERVICE_HOST}
SAN
openssl req -newkey rsa:2048 -nodes -keyout "$KEY" -out "$TMP/certs/server.csr" -config "$TMP/certs/san.cnf" >/dev/null 2>&1
openssl x509 -req -in "$TMP/certs/server.csr" -CA "$CA" -CAkey "$TMP/certs/ca.key" -CAcreateserial -out "$CERT" -days 2 -extensions req_ext -extfile "$TMP/certs/san.cnf" >/dev/null 2>&1

step "configure hosts and real nginx"
cat >> /etc/hosts <<HOSTS
127.0.0.1 ${HOST} www.${HOST} api.${HOST} console.${HOST} ${SERVICE_HOST}
HOSTS
rm -rf "${NGINX_CONF:?}"/*
mkdir -p "$NGINX_CONF" /var/log/nginx /var/run /var/lib/nginx/tmp/client_body /var/lib/nginx/tmp/proxy /var/lib/nginx/tmp/fastcgi /var/lib/nginx/tmp/uwsgi /var/lib/nginx/tmp/scgi
cat > /etc/nginx/nginx.conf <<'NGINX'
worker_processes 1;
error_log /var/log/nginx/error.log notice;
pid /var/run/nginx.pid;
events { worker_connections 1024; }
http {
    include /etc/nginx/mime.types;
    default_type application/octet-stream;
    access_log /var/log/nginx/access.log;
    client_body_temp_path /var/lib/nginx/tmp/client_body;
    proxy_temp_path /var/lib/nginx/tmp/proxy;
    fastcgi_temp_path /var/lib/nginx/tmp/fastcgi;
    uwsgi_temp_path /var/lib/nginx/tmp/uwsgi;
    scgi_temp_path /var/lib/nginx/tmp/scgi;
    include /etc/nginx/conf.d/*.conf;
}
NGINX
nginx -t >/dev/null
nginx
NGINX_STARTED=1
node console/scripts/static-server.mjs "$TMP/console" 127.0.0.1 8098 >"$TMP/console-httpd.log" 2>&1 &
CONSOLE_PID=$!

export FLOTILLA_ROOT="$STATE_ROOT"
export FLOTILLA_LISTEN="127.0.0.1:8099"
export FLOTILLA_PUBLIC_SUFFIX="$HOST"
export FLOTILLA_PUBLIC_DOMAIN="$HOST"
export FLOTILLA_CONSOLE_ORIGIN="$CONSOLE"
export FLOTILLA_CORS_ORIGINS="https://${HOST},https://www.${HOST},${CONSOLE}"
export FLOTILLA_LOCAL_TEST=1
export FLOTILLA_LOCAL_TLS_CERT="$CERT"
export FLOTILLA_LOCAL_TLS_KEY="$KEY"
export FLOTILLA_NGINX_CONF_DIR="$NGINX_CONF"
export FLOTILLA_CONSOLE_UPSTREAM="127.0.0.1:8098"
export FLOTILLA_TRUSTED_PROXIES="127.0.0.1,::1"
export DOCKER_HOST="${DOCKER_HOST:-unix:///var/run/docker.sock}"

step "start flotillad and wait for health through nginx"
"$BIN/flotillad" >"$TMP/flotillad.log" 2>&1 &
FLOTILLAD_PID=$!
healthy=0
for _ in $(seq 1 60); do
  if curl -fsS --cacert "$CA" "$API/api/v1/health" >/dev/null 2>&1; then
    healthy=1
    break
  fi
  if ! kill -0 "$FLOTILLAD_PID" 2>/dev/null; then
    fail "flotillad exited during startup"
  fi
  sleep 1
done
if [ "$healthy" != "1" ]; then
  fail "API did not become healthy through nginx"
fi

if [ "$(stat -c '%a' "$STATE_ROOT/data/setup-token" 2>/dev/null || true)" != "600" ]; then
  fail "setup-token permissions are not 0600"
fi
SETUP_TOKEN="$(cat "$STATE_ROOT/data/setup-token")"
ADMIN_PASSWORD="$(openssl rand -hex 16)"
SETUP_BODY="$(jq -n --arg token "$SETUP_TOKEN" --arg password "$ADMIN_PASSWORD" '{token:$token,password:$password}')"
SETUP_STATUS="$(curl -sS --cacert "$CA" -o "$TMP/setup.json" -w '%{http_code}' -H 'Content-Type: application/json' -d "$SETUP_BODY" "$API/api/v1/setup")"
if [ "$SETUP_STATUS" != "201" ]; then
  fail "setup failed with HTTP $SETUP_STATUS"
fi
if [ -e "$STATE_ROOT/data/setup-token" ]; then
  fail "setup token file was not removed after setup"
fi

step "CLI login and whoami"
printf '%s\n' "$ADMIN_PASSWORD" | FLOTILLA_CONFIG="$TMP/cli.json" "$BIN/flotilla" auth login --api-url "$API" --ca-file "$CA" --name dogfood-cli >"$TMP/cli-login.out"
FLOTILLA_CONFIG="$TMP/cli.json" "$BIN/flotilla" whoami >"$TMP/cli-whoami.out"
grep -q "admin" "$TMP/cli-whoami.out" || fail "CLI whoami did not report admin"
TOKEN="$(awk -F'"' '/^token = "/ {print $2}' "$TMP/cli.json")"
if [ -z "$TOKEN" ] || [ "$TOKEN" = "null" ]; then
  fail "CLI config did not contain an API token"
fi

api() {
  local method="$1" path="$2" body="${3:-}"
  if [ -n "$body" ]; then
    curl -fsS --cacert "$CA" -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' -X "$method" -d "$body" "$API/api/v1$path"
  else
    curl -fsS --cacert "$CA" -H "Authorization: Bearer $TOKEN" -X "$method" "$API/api/v1$path"
  fi
}

wait_op() {
  local id="$1" timeout="${2:-180}" status=""
  for _ in $(seq 1 "$timeout"); do
    body="$(api GET "/operations/$id")"
    status="$(printf '%s' "$body" | jq -r '.status')"
    case "$status" in
      succeeded) printf '%s\n' "$body"; return 0 ;;
      failed|cancelled) printf '%s\n' "$body" >&2; return 1 ;;
    esac
    sleep 1
  done
  echo "operation $id timed out" >&2
  return 1
}

step "create project, service, and deploy whoami with flag-only start_cmd"
PROJECT="$(api POST /projects '{"name":"Dogfood"}')"
PROJECT_ID="$(printf '%s' "$PROJECT" | jq -r '.id')"
[ "$(printf '%s' "$PROJECT" | jq -r '.slug')" = "dogfood" ] || fail "unexpected project slug"
ENV_ID="$(api GET "/projects/$PROJECT_ID/environments" | jq -r '.environments[0].id')"
SERVICE_BODY="$(jq -n '{name:"whoami",type:"web",source:"image",image:"traefik/whoami:latest",start_cmd:"--port=18080",container_port:18080,health_path:"/",replicas:1}')"
SERVICE="$(api POST "/environments/$ENV_ID/services" "$SERVICE_BODY")"
SERVICE_ID="$(printf '%s' "$SERVICE" | jq -r '.id')"
[ "$(printf '%s' "$SERVICE" | jq -r '.slug')" = "whoami" ] || fail "unexpected service slug"
DEPLOY="$(api POST "/services/$SERVICE_ID/deploy" '{}')"
DEPLOY_OP="$(printf '%s' "$DEPLOY" | jq -r '.operation_id')"
FIRST_RELEASE="$(printf '%s' "$DEPLOY" | jq -r '.target_release_id')"
DEPLOY_FINAL="$(wait_op "$DEPLOY_OP" 180)" || fail "initial deploy failed"
[ "$(printf '%s' "$DEPLOY_FINAL" | jq -r '.status')" = "succeeded" ] || fail "initial deploy did not succeed"

step "verify HTTPS routing, redirect, and Console gate"
ROUTE_OK=0
HTTP_CODE=""
for _ in $(seq 1 30); do
  HTTP_CODE="$(curl -sS --cacert "$CA" -o "$TMP/whoami.html" -w '%{http_code}' "https://${SERVICE_HOST}/" 2>/dev/null || true)"
  if [ "$HTTP_CODE" = "200" ] && grep -qi "hostname" "$TMP/whoami.html"; then
    ROUTE_OK=1
    break
  fi
  sleep 1
done
if [ "$ROUTE_OK" != "1" ]; then
  echo "--- nginx conf.d" >&2
  ls -la /etc/nginx/conf.d >&2 || true
  for vhost in "$STATE_ROOT"/deploy/flotilla-svc-*.conf; do
    [ -f "$vhost" ] && sed -n '1,80p' "$vhost" >&2
  done
  echo "--- nginx error.log" >&2
  tail -40 /var/log/nginx/error.log >&2 || true
  echo "--- service hostname resolution" >&2
  getent hosts "$SERVICE_HOST" >&2 || true
  fail "service route returned HTTP $HTTP_CODE"
fi
REDIRECT_OK=0
REDIRECT_CODE=""
for _ in $(seq 1 15); do
  REDIRECT_CODE="$(curl -sS -o /dev/null -w '%{http_code}' "http://${SERVICE_HOST}/" 2>/dev/null || true)"
  if [ "$REDIRECT_CODE" = "301" ]; then
    REDIRECT_OK=1
    break
  fi
  sleep 1
done
[ "$REDIRECT_OK" = "1" ] || fail "HTTP route did not redirect (got $REDIRECT_CODE)"
CONSOLE_GATE="$(curl -s --cacert "$CA" -o /dev/null -w '%{http_code}' "$CONSOLE/" || true)"
[ "$CONSOLE_GATE" != "200" ] || fail "console gate allowed unauthenticated access"

step "verify write-only env and restart operation"
ENV_RESP="$(api PUT "/services/$SERVICE_ID/env" '{"key":"GREETING","value":"dogfood-secret-value","secret":true,"restart":true}')"
ENV_OP="$(printf '%s' "$ENV_RESP" | jq -r '.operation_id // empty')"
if [ -n "$ENV_OP" ]; then
  wait_op "$ENV_OP" 120 >/dev/null || fail "env restart operation failed"
fi
ENV_LIST="$(api GET "/services/$SERVICE_ID/env")"
if grep -q 'dogfood-secret-value' <<<"$ENV_LIST"; then
  fail "env API leaked a secret value"
fi
printf '%s' "$ENV_LIST" | jq -e '.env[] | select(.key == "GREETING" and .secret == true)' >/dev/null || fail "env key metadata missing"

step "verify logs, metrics, and exact rollback"
LOGS="$(curl -fsS --cacert "$CA" -H "Authorization: Bearer $TOKEN" "$API/api/v1/services/$SERVICE_ID/logs?follow=false&tail=10")"
grep -q '^event:' <<<"$LOGS" || fail "logs did not return SSE events"
METRICS="$(curl -fsS --cacert "$CA" -H "Authorization: Bearer $TOKEN" "$API/api/v1/services/$SERVICE_ID/metrics?range=5m")"
[ -n "$METRICS" ] || fail "metrics response was empty"
ROLLBACK="$(api POST "/services/$SERVICE_ID/rollback" "$(jq -n --arg id "$FIRST_RELEASE" '{release_id:$id}')")"
ROLLBACK_OP="$(printf '%s' "$ROLLBACK" | jq -r '.operation_id')"
ROLLBACK_FINAL="$(wait_op "$ROLLBACK_OP" 120)" || fail "rollback failed"
[ "$(printf '%s' "$ROLLBACK_FINAL" | jq -r '.status')" = "succeeded" ] || fail "rollback did not succeed"
api GET "/services/$SERVICE_ID/releases" | jq -e --arg id "$FIRST_RELEASE" '.releases[] | select(.rollback_of == $id)' >/dev/null || fail "rollback release history missing"

step "verify signed webhook push"
ROTATE="$(api POST "/services/$SERVICE_ID/webhook/rotate" '{"ref":"main"}')"
WEBHOOK_SECRET="$(printf '%s' "$ROTATE" | jq -r '.secret')"
[ -n "$WEBHOOK_SECRET" ] && [ "$WEBHOOK_SECRET" != "null" ] || fail "webhook secret not returned once"
WEBHOOK_BODY='{"ref":"refs/heads/main","after":"1111111111111111111111111111111111111111"}'
SIGNATURE="$(printf '%s' "$WEBHOOK_BODY" | openssl dgst -sha256 -hmac "$WEBHOOK_SECRET" | awk '{print $2}')"
DELIVERY="dogfood-$(openssl rand -hex 8)"
WEBHOOK_STATUS="$(curl -sS --cacert "$CA" -o "$TMP/webhook.json" -w '%{http_code}' \
  -H 'Content-Type: application/json' \
  -H "X-Hub-Signature-256: sha256=$SIGNATURE" \
  -H 'X-GitHub-Event: push' \
  -H "X-GitHub-Delivery: $DELIVERY" \
  -d "$WEBHOOK_BODY" \
  "$API/api/v1/webhooks/git/$SERVICE_ID")"
[ "$WEBHOOK_STATUS" = "202" ] || fail "signed webhook returned HTTP $WEBHOOK_STATUS"
WEBHOOK_OP="$(jq -r '.operation_id // empty' "$TMP/webhook.json")"
if [ -n "$WEBHOOK_OP" ]; then
  wait_op "$WEBHOOK_OP" 120 >/dev/null || fail "webhook deploy failed"
fi

step "run browser smoke against real TLS Console"
(
  cd console
  FLOTILLA_CONSOLE_URL="$CONSOLE" \
  FLOTILLA_API_URL="$API" \
  FLOTILLA_ADMIN_PASSWORD="$ADMIN_PASSWORD" \
  FLOTILLA_SERVICE_NAME="whoami" \
  FLOTILLA_LOCAL_CA_INSECURE=1 \
  FLOTILLA_CHROMIUM_EXECUTABLE="/usr/bin/chromium" \
  FLOTILLA_CHROMIUM_NO_SANDBOX=1 \
  node scripts/browser-smoke.mjs
)

step "destroy service and verify cleanup"
DESTROY="$(api DELETE "/services/$SERVICE_ID")"
DESTROY_OP="$(printf '%s' "$DESTROY" | jq -r '.operation_id // empty')"
if [ -n "$DESTROY_OP" ]; then
  wait_op "$DESTROY_OP" 120 >/dev/null || fail "destroy operation failed"
fi
GET_CODE="$(curl -sS --cacert "$CA" -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $TOKEN" "$API/api/v1/services/$SERVICE_ID")"
[ "$GET_CODE" = "404" ] || fail "destroyed service still returned HTTP $GET_CODE"
if grep -q '^flotilla_' <<<"$(docker ps -a --format '{{.Names}}')"; then
  fail "flotilla container remained after destroy"
fi

echo "test-dogfood: ok"
