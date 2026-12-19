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
SITE_HOST="${HOST}"
DOCS_HOST="docs.${HOST}"
STATUS_HOST="status.${HOST}"
DEMO_HOST="demo.${HOST}"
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
DNS.6=${SITE_HOST}
DNS.7=www.${HOST}
DNS.8=${DOCS_HOST}
DNS.9=${STATUS_HOST}
DNS.10=${DEMO_HOST}
DNS.11=website.production.flotilla-web.${HOST}
DNS.12=docs.production.flotilla-web.${HOST}
DNS.13=status.production.flotilla-web.${HOST}
DNS.14=console.production.flotilla-web.${HOST}
DNS.15=postgres.production.flotilla-demo.${HOST}
DNS.16=demo.production.flotilla-demo.${HOST}
SAN
openssl req -newkey rsa:2048 -nodes -keyout "$KEY" -out "$TMP/certs/server.csr" -config "$TMP/certs/san.cnf" >/dev/null 2>&1
openssl x509 -req -in "$TMP/certs/server.csr" -CA "$CA" -CAkey "$TMP/certs/ca.key" -CAcreateserial -out "$CERT" -days 2 -extensions req_ext -extfile "$TMP/certs/san.cnf" >/dev/null 2>&1

step "configure hosts and real nginx"
cat >> /etc/hosts <<HOSTS
127.0.0.1 ${HOST} www.${HOST} api.${HOST} console.${HOST} ${SERVICE_HOST} ${DOCS_HOST} ${STATUS_HOST} ${DEMO_HOST}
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
export FLOTILLA_PUBLIC_ADDRESS="127.0.0.1"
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
if ! grep -Fq "server_names_hash_bucket_size" "$NGINX_CONF/flotilla-http.conf"; then
  fail "daemon did not install conflict-safe nginx hash bucket tuning"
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
if grep -Fq "$SETUP_TOKEN" "$TMP/flotillad.log" || grep -Fq "$ADMIN_PASSWORD" "$TMP/flotillad.log"; then
  fail "daemon log leaked setup token or admin password"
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

create_service() {
  local env_id="$1" body="$2"
  api POST "/environments/$env_id/services" "$body" | jq -r '.id'
}

deploy_service() {
  local sid="$1" op
  op="$(api POST "/services/$sid/deploy" '{}' | jq -r '.operation_id')"
  wait_op "$op" 180 >/dev/null || return 1
}

add_verified_domain() {
  local sid="$1" host="$2" domain domain_id
  domain="$(api POST "/services/$sid/domains" "$(jq -n --arg host "$host" '{hostname:$host}')")"
  domain_id="$(printf '%s' "$domain" | jq -r '.id')"
  api POST "/services/$sid/domains/$domain_id/verify" '{}' >/dev/null
  printf '%s\n' "$domain_id"
}

wait_https_body() {
  local url="$1" needle="$2" out="$TMP/https-body.out" code=""
  for _ in $(seq 1 30); do
    code="$(curl -sS --cacert "$CA" -o "$out" -w '%{http_code}' "$url" 2>/dev/null || true)"
    if [ "$code" = "200" ] && grep -Fqi -- "$needle" "$out"; then
      return 0
    fi
    sleep 1
  done
  echo "wait_https_body failed for $url: HTTP $code" >&2
  return 1
}

step "create project, service, and deploy whoami with flag-only start_cmd"
PROJECT="$(api POST /projects '{"name":"Dogfood"}')"
PROJECT_ID="$(printf '%s' "$PROJECT" | jq -r '.id')"
[ "$(printf '%s' "$PROJECT" | jq -r '.slug')" = "dogfood" ] || fail "unexpected project slug"
ENV_ID="$(api GET "/projects/$PROJECT_ID/environments" | jq -r '.environments[0].id')"
SERVICE_BODY="$(jq -n '{name:"whoami",type:"web",source:"image",image:"traefik/whoami@sha256:80f8bb74f634d45d55967820a702c5fddf01cf92968bb29ed7a3573dd16b0e55",start_cmd:"--port=18080",container_port:18080,health_path:"/",replicas:1}')"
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
grep -Rq 'return 444;' "$NGINX_CONF" || fail "console gate is not configured to return 444"

step "verify write-only env and restart operation"
ENV_RESP="$(api PUT "/services/$SERVICE_ID/env" '{"key":"GREETING","value":"dogfood-secret-value","secret":true,"restart":true}')"
ENV_OP="$(printf '%s' "$ENV_RESP" | jq -r '.operation_id // empty')"
if [ -n "$ENV_OP" ]; then
  ENV_FINAL="$(wait_op "$ENV_OP" 120)" || fail "env restart operation failed"
  printf '%s' "$ENV_FINAL" | jq -e '.kind == "restart" and .status == "succeeded"' >/dev/null || fail "env change did not create a successful restart operation"
fi
ENV_LIST="$(api GET "/services/$SERVICE_ID/env")"
if grep -q 'dogfood-secret-value' <<<"$ENV_LIST"; then
  fail "env API leaked a secret value"
fi
printf '%s' "$ENV_LIST" | jq -e '.env[] | select(.key == "GREETING" and .secret == true)' >/dev/null || fail "env key metadata missing"

step "verify logs, metrics, and exact rollback"
LOGS="$(curl -fsS --cacert "$CA" -H "Authorization: Bearer $TOKEN" "$API/api/v1/services/$SERVICE_ID/logs?follow=false&tail=10")"
grep -q '^event:' <<<"$LOGS" || fail "logs did not return SSE events"
for metric_range in 5m 1h 24h; do
  METRICS="$(curl -fsS --cacert "$CA" -H "Authorization: Bearer $TOKEN" "$API/api/v1/services/$SERVICE_ID/metrics?range=$metric_range")"
  [ -n "$METRICS" ] || fail "metrics $metric_range response was empty"
done
DOMAINS_BEFORE="$(api GET "/services/$SERVICE_ID/domains" | jq -S '.domains | map({id,hostname,managed,status})')"
ROLLBACK="$(api POST "/services/$SERVICE_ID/rollback" "$(jq -n --arg id "$FIRST_RELEASE" '{release_id:$id}')")"
ROLLBACK_OP="$(printf '%s' "$ROLLBACK" | jq -r '.operation_id')"
ROLLBACK_FINAL="$(wait_op "$ROLLBACK_OP" 120)" || fail "rollback failed"
[ "$(printf '%s' "$ROLLBACK_FINAL" | jq -r '.status')" = "succeeded" ] || fail "rollback did not succeed"
DOMAINS_AFTER="$(api GET "/services/$SERVICE_ID/domains" | jq -S '.domains | map({id,hostname,managed,status})')"
[ "$DOMAINS_BEFORE" = "$DOMAINS_AFTER" ] || fail "rollback changed service domains"
api GET "/services/$SERVICE_ID/releases" | jq -e --arg id "$FIRST_RELEASE" '.releases[] | select(.rollback_of == $id)' >/dev/null || fail "rollback release history missing"

step "verify signed webhook push"
ROTATE="$(api POST "/services/$SERVICE_ID/webhook/rotate" '{"ref":"main"}')"
WEBHOOK_SECRET="$(printf '%s' "$ROTATE" | jq -r '.secret')"
[ -n "$WEBHOOK_SECRET" ] && [ "$WEBHOOK_SECRET" != "null" ] || fail "webhook secret not returned once"
WEBHOOK_BODY='{"ref":"refs/heads/main","after":"1111111111111111111111111111111111111111"}'
SIGNATURE="$(printf '%s' "$WEBHOOK_BODY" | openssl dgst -sha256 -hmac "$WEBHOOK_SECRET" | awk '{print $2}')"
DELIVERY="dogfood-$(openssl rand -hex 8)"
BAD_STATUS="$(curl -sS --cacert "$CA" -o /dev/null -w '%{http_code}' \
  -H 'Content-Type: application/json' \
  -H 'X-Hub-Signature-256: sha256=0000000000000000000000000000000000000000000000000000000000000000' \
  -H 'X-GitHub-Event: push' \
  -H "X-GitHub-Delivery: $DELIVERY" \
  -d "$WEBHOOK_BODY" \
  "$API/api/v1/webhooks/git/$SERVICE_ID")"
[ "$BAD_STATUS" = "403" ] || fail "invalid webhook signature returned HTTP $BAD_STATUS"
WEBHOOK_STATUS="$(curl -sS --cacert "$CA" -o "$TMP/webhook.json" -w '%{http_code}' \
  -H 'Content-Type: application/json' \
  -H "X-Hub-Signature-256: sha256=$SIGNATURE" \
  -H 'X-GitHub-Event: push' \
  -H "X-GitHub-Delivery: $DELIVERY" \
  -d "$WEBHOOK_BODY" \
  "$API/api/v1/webhooks/git/$SERVICE_ID")"
[ "$WEBHOOK_STATUS" = "202" ] || fail "signed webhook returned HTTP $WEBHOOK_STATUS"
WEBHOOK_OP="$(jq -r '.operation_id // empty' "$TMP/webhook.json")"
REPLAY_STATUS="$(curl -sS --cacert "$CA" -o "$TMP/webhook-replay.json" -w '%{http_code}' \
  -H 'Content-Type: application/json' \
  -H "X-Hub-Signature-256: sha256=$SIGNATURE" \
  -H 'X-GitHub-Event: push' \
  -H "X-GitHub-Delivery: $DELIVERY" \
  -d "$WEBHOOK_BODY" \
  "$API/api/v1/webhooks/git/$SERVICE_ID")"
[ "$REPLAY_STATUS" = "202" ] || fail "webhook replay returned HTTP $REPLAY_STATUS"
REPLAY_OP="$(jq -r '.operation_id // empty' "$TMP/webhook-replay.json")"
[ "$REPLAY_OP" = "$WEBHOOK_OP" ] || fail "webhook replay returned a different operation"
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

step "build and deploy the dogfood web and demo stacks"
docker build -q -t flotilla-dogfood-website:latest examples/dogfood/website >/dev/null
docker build -q -t flotilla-dogfood-docs:latest examples/dogfood/docs >/dev/null
docker build -q -t flotilla-dogfood-status:latest examples/dogfood/status >/dev/null
docker build -q -t flotilla-dogfood-demo:latest examples/dogfood/demo >/dev/null
mkdir -p "$TMP/console-image"
cp -a console/out "$TMP/console-image/out"
cp console/nginx.conf "$TMP/console-image/nginx.conf"
cp console/Dockerfile "$TMP/console-image/Dockerfile"
docker build -q -t flotilla-dogfood-console:latest "$TMP/console-image" >/dev/null
WEB_PROJECT="$(api POST /projects '{"name":"flotilla-web"}')"
WEB_PROJECT_ID="$(printf '%s' "$WEB_PROJECT" | jq -r '.id')"
[ "$(printf '%s' "$WEB_PROJECT" | jq -r '.slug')" = "flotilla-web" ] || fail "unexpected flotilla-web slug"
WEB_ENV_ID="$(api GET "/projects/$WEB_PROJECT_ID/environments" | jq -r '.environments[0].id')"
WEBSITE_ID="$(create_service "$WEB_ENV_ID" "$(jq -n '{name:"website",type:"web",source:"image",image:"flotilla-dogfood-website:latest",container_port:80,health_path:"/",replicas:1}')")"
DOCS_ID="$(create_service "$WEB_ENV_ID" "$(jq -n '{name:"docs",type:"web",source:"image",image:"flotilla-dogfood-docs:latest",container_port:80,health_path:"/",replicas:1}')")"
STATUS_ID="$(create_service "$WEB_ENV_ID" "$(jq -n '{name:"status",type:"web",source:"image",image:"flotilla-dogfood-status:latest",container_port:80,health_path:"/",replicas:1}')")"
CONSOLE_ID="$(create_service "$WEB_ENV_ID" "$(jq -n '{name:"console",type:"web",source:"image",image:"flotilla-dogfood-console:latest",container_port:80,health_path:"/",replicas:1}')")"
deploy_service "$WEBSITE_ID" || fail "website deploy failed"
deploy_service "$DOCS_ID" || fail "docs deploy failed"
deploy_service "$STATUS_ID" || fail "status deploy failed"
deploy_service "$CONSOLE_ID" || fail "console service deploy failed"
demo_project="$(api POST /projects '{"name":"flotilla-demo"}')"
DEMO_PROJECT_ID="$(printf '%s' "$demo_project" | jq -r '.id')"
[ "$(printf '%s' "$demo_project" | jq -r '.slug')" = "flotilla-demo" ] || fail "unexpected flotilla-demo slug"
DEMO_ENV_ID="$(api GET "/projects/$DEMO_PROJECT_ID/environments" | jq -r '.environments[0].id')"
POSTGRES_ID="$(create_service "$DEMO_ENV_ID" "$(jq -n '{name:"postgres",type:"database",source:"image",image:"postgres:16-alpine@sha256:e7642ac3e515e24afb33f63eb6a21f3326e4c0ae6110129f5ef206ee48502c93",container_port:5432,health_path:"/",replicas:1,engine:"postgres"}')")"
DEMO_ID="$(create_service "$DEMO_ENV_ID" "$(jq -n '{name:"demo",type:"web",source:"image",image:"flotilla-dogfood-demo:latest",container_port:8080,health_path:"/health",replicas:1}')")"
api PUT "/services/$POSTGRES_ID/env" '{"key":"POSTGRES_PASSWORD","value":"dogfood-db-password","secret":true,"restart":false}' >/dev/null
deploy_service "$POSTGRES_ID" || fail "postgres deploy failed"
api POST "/services/$DEMO_ID/attach" "$(jq -n --arg provider "$POSTGRES_ID" '{provider_id:$provider,env_key:"DATABASE_URL"}')" >/dev/null
deploy_service "$DEMO_ID" || fail "demo deploy failed"

step "assign and verify custom domains for the dogfood stack"
WEBSITE_DOMAIN_ID="$(add_verified_domain "$WEBSITE_ID" "$SITE_HOST")"
WEBSITE_WWW_DOMAIN_ID="$(add_verified_domain "$WEBSITE_ID" "www.${HOST}")"
DOCS_DOMAIN_ID="$(add_verified_domain "$DOCS_ID" "$DOCS_HOST")"
STATUS_DOMAIN_ID="$(add_verified_domain "$STATUS_ID" "$STATUS_HOST")"
DEMO_DOMAIN_ID="$(add_verified_domain "$DEMO_ID" "$DEMO_HOST")"
wait_https_body "https://${SITE_HOST}/" "Flotilla" || fail "apex custom domain failed"
wait_https_body "https://www.${HOST}/" "Flotilla" || fail "www custom domain failed"
wait_https_body "https://${DOCS_HOST}/" "Flotilla Documentation" || fail "docs custom domain failed"
wait_https_body "https://${STATUS_HOST}/" "Flotilla Status" || fail "status custom domain failed"
wait_https_body "https://${DEMO_HOST}/" "database=connected" || fail "demo custom domain and database attachment failed"
[ -n "$WEBSITE_DOMAIN_ID" ] && [ -n "$WEBSITE_WWW_DOMAIN_ID" ] && [ -n "$DOCS_DOMAIN_ID" ] && [ -n "$STATUS_DOMAIN_ID" ] && [ -n "$DEMO_DOMAIN_ID" ] || fail "custom domain ids missing"
REDIRECT_CODE="$(curl -sS -o /dev/null -w '%{http_code}' "http://${SITE_HOST}/" 2>/dev/null || true)"
[ "$REDIRECT_CODE" = "301" ] || fail "custom domain HTTP redirect returned $REDIRECT_CODE"
CONSOLE_GATE="$(curl -s --cacert "$CA" -o /dev/null -w '%{http_code}' "$CONSOLE/" || true)"
[ "$CONSOLE_GATE" != "200" ] || fail "console gate allowed unauthenticated access"
grep -Rq 'return 444;' "$NGINX_CONF" || fail "console gate is not configured to return 444"

step "backup, download, restore, and purge-destroy the dogfood database"
BACKUP="$(api POST "/services/$POSTGRES_ID/backups" '{}')"
BACKUP_ID="$(printf '%s' "$BACKUP" | jq -r '.id')"
BACKUP_FILENAME="$(printf '%s' "$BACKUP" | jq -r '.filename')"
[ -n "$BACKUP_ID" ] && [ "$BACKUP_ID" != "null" ] || fail "backup creation failed"
curl -fsS --cacert "$CA" -H "Authorization: Bearer $TOKEN" -o "$TMP/backup.tar" "$API/api/v1/backups/$BACKUP_ID/download"
[ -s "$TMP/backup.tar" ] || fail "backup download was empty"
[ "$(stat -c '%a' "$STATE_ROOT/backups/$BACKUP_FILENAME")" = "600" ] || fail "backup archive permissions are not 0600"
RESTORE="$(api POST "/backups/$BACKUP_ID/restore" '{}')"
RESTORE_OP="$(printf '%s' "$RESTORE" | jq -r '.operation_id')"
wait_op "$RESTORE_OP" 120 >/dev/null || fail "restore operation failed"
wait_https_body "https://${DEMO_HOST}/health" "ok" || fail "demo unhealthy after restore"

step "destroy services and verify cleanup"
destroy_service() {
  local sid="$1" body="$2" result op
  result="$(api DELETE "/services/$sid" "$body")"
  op="$(printf '%s' "$result" | jq -r '.operation_id // empty')"
  if [ -n "$op" ]; then
    wait_op "$op" 120 >/dev/null || return 1
  fi
}
destroy_service "$DEMO_ID" '{}' || fail "destroy demo failed"
destroy_service "$POSTGRES_ID" '{"purge_data":true}' || fail "destroy postgres failed"
destroy_service "$WEBSITE_ID" '{}' || fail "destroy website failed"
destroy_service "$DOCS_ID" '{}' || fail "destroy docs failed"
destroy_service "$STATUS_ID" '{}' || fail "destroy status failed"
destroy_service "$CONSOLE_ID" '{}' || fail "destroy console service failed"
destroy_service "$SERVICE_ID" '{}' || fail "destroy service failed"
GET_CODE="$(curl -sS --cacert "$CA" -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $TOKEN" "$API/api/v1/services/$SERVICE_ID")"
[ "$GET_CODE" = "404" ] || fail "destroyed service still returned HTTP $GET_CODE"
[ -f "$STATE_ROOT/backups/$BACKUP_FILENAME" ] || fail "backup archive was not retained after purge destroy"
if grep -q '^flotilla_' <<<"$(docker ps -a --format '{{.Names}}')"; then
  fail "flotilla container remained after destroy"
fi

echo "test-dogfood: ok"
