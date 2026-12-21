#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
cd -- "$ROOT"

if [ "${FLOTILLA_HARNESS:-0}" != "1" ] && [ "${FLOTILLA_CLEAN_HOST_ALLOW_HOST:-0}" != "1" ]; then
  echo "error: run this suite through ./scripts/test-harness.sh clean-host" >&2
  exit 2
fi

for tool in qemu-system-x86_64 qemu-img xorriso ssh scp ssh-keygen curl go node npm sha512sum; do
  if ! command -v "$tool" >/dev/null 2>&1; then
    echo "error: $tool is required for test-clean-host.sh" >&2
    exit 1
  fi
done

VM_IMAGE="${FLOTILLA_CLEAN_VM_IMAGE:-/opt/flotilla/debian-12-genericcloud-amd64.qcow2}"
VM_IMAGE_SHA512="13fdbdd402156a8ba32e985c5fdf25288d6be4e0adb24a99ae3201335d0ccc960cdb484dcb9378ed7706cf56f3294bba74a4e81e2def278f3e7881abbd16d368"
if [ ! -f "$VM_IMAGE" ]; then
  echo "error: clean VM base image is missing: $VM_IMAGE" >&2
  exit 1
fi
ACTUAL_SHA512="$(sha512sum "$VM_IMAGE" | awk '{print $1}')"
if [ "$ACTUAL_SHA512" != "$VM_IMAGE_SHA512" ]; then
  echo "error: clean VM image checksum mismatch" >&2
  exit 1
fi

TMP="$(mktemp -d /tmp/flotilla-clean-host.XXXXXX)"
QEMU_PID=""
cleanup() {
  set +e
  if [ -n "$QEMU_PID" ]; then
    kill "$QEMU_PID" 2>/dev/null || true
    wait "$QEMU_PID" 2>/dev/null || true
  fi
  rm -rf "$TMP"
}
trap cleanup EXIT

fail() {
  echo "test-clean-host: failed: $1" >&2
  if [ -f "$TMP/serial.log" ]; then
    echo "--- vm serial log ---" >&2
    tail -80 "$TMP/serial.log" >&2 || true
  fi
  exit 1
}

step() { echo "==> $1"; }

V1="v0.0.0-clean-host-1"
V2="v0.0.0-clean-host-2"

step "stage two release tags for clean-host install and upgrade"
./scripts/release-build.sh "$V1" "$TMP/dist1" >"$TMP/release1.log" 2>&1 || {
  tail -80 "$TMP/release1.log" >&2 || true
  fail "release build $V1 failed"
}
./scripts/release-build.sh "$V2" "$TMP/dist2" >"$TMP/release2.log" 2>&1 || {
  tail -80 "$TMP/release2.log" >&2 || true
  fail "release build $V2 failed"
}

step "generate cloud-init seed and overlay disk"
ssh-keygen -t ed25519 -N "" -q -f "$TMP/vm_key"
SSH_PORT="$(node -e 'const net=require("net"); const s=net.createServer(); s.listen(0,"127.0.0.1",()=>{console.log(s.address().port); s.close();});')"
SSH_OPTS=(
  -o StrictHostKeyChecking=no
  -o UserKnownHostsFile=/dev/null
  -o LogLevel=ERROR
  -o ConnectTimeout=3
  -o IdentitiesOnly=yes
  -o BatchMode=yes
  -i "$TMP/vm_key"
)
mkdir -p "$TMP/seed"
cat > "$TMP/seed/user-data" <<VM_USER_DATA
#cloud-config
users:
  - default
  - name: flotilla
    gecos: Flotilla Clean Host
    shell: /bin/bash
    sudo: ALL=(ALL) NOPASSWD:ALL
    ssh_authorized_keys:
      - $(cat "$TMP/vm_key.pub")
ssh_pwauth: false
disable_root: true
package_update: true
packages:
  - sudo
  - docker.io
  - nginx
  - curl
  - ca-certificates
  - sqlite3
runcmd:
  - [ systemctl, enable, --now, docker ]
  - [ systemctl, enable, --now, nginx ]
VM_USER_DATA
cat > "$TMP/seed/meta-data" <<VM_META_DATA
instance-id: flotilla-clean-host
local-hostname: flotilla-clean-host
VM_META_DATA
xorriso -as mkisofs -quiet -output "$TMP/seed.iso" -volid cidata -joliet -rock "$TMP/seed"
qemu-img create -f qcow2 -F qcow2 -b "$VM_IMAGE" "$TMP/overlay.qcow2" 10G >/dev/null

QEMU_ACCEL=()
if [ -r /dev/kvm ] && [ -w /dev/kvm ]; then
  QEMU_ACCEL=(-enable-kvm -cpu host)
else
  QEMU_ACCEL=(-accel "tcg,thread=multi" -cpu max)
fi

step "boot disposable Debian 12 VM"
qemu-system-x86_64 \
  "${QEMU_ACCEL[@]}" \
  -m 2048 -smp 2 \
  -drive "file=$TMP/overlay.qcow2,if=virtio,format=qcow2" \
  -drive "file=$TMP/seed.iso,media=cdrom,format=raw" \
  -nic "user,model=virtio-net-pci,hostfwd=tcp:127.0.0.1:${SSH_PORT}-:22" \
  -display none -monitor none -serial "file:$TMP/serial.log" \
  >"$TMP/qemu.log" 2>&1 &
QEMU_PID=$!

ssh_vm() { ssh "${SSH_OPTS[@]}" -p "$SSH_PORT" flotilla@127.0.0.1 "$@"; }
scp_vm() { scp -q "${SSH_OPTS[@]}" -P "$SSH_PORT" "$@"; }

SSH_READY=0
for _ in $(seq 1 300); do
  if ! kill -0 "$QEMU_PID" 2>/dev/null; then
    if [ -f "$TMP/qemu.log" ]; then cat "$TMP/qemu.log" >&2; fi
    fail "qemu exited before SSH was ready"
  fi
  if ssh_vm true >/dev/null 2>&1; then
    SSH_READY=1
    break
  fi
  sleep 1
done
if [ "$SSH_READY" != "1" ]; then
  fail "VM SSH did not become ready"
fi

step "wait for cloud-init packages and services"
ssh_vm "cloud-init status --wait" >/dev/null 2>&1 || true
SERVICES_READY=0
for _ in $(seq 1 240); do
  if ssh_vm "systemctl is-active --quiet docker && systemctl is-active --quiet nginx && sudo docker info >/dev/null 2>&1" >/dev/null 2>&1; then
    SERVICES_READY=1
    break
  fi
  sleep 1
done
if [ "$SERVICES_READY" != "1" ]; then
  ssh_vm "cloud-init status --long; systemctl status docker nginx --no-pager" >&2 || true
  fail "cloud-init services did not become ready"
fi

step "copy release artifacts and test scripts into the VM"
ssh_vm "mkdir -p /home/flotilla/dist1 /home/flotilla/dist2"
scp_vm deploy/install.sh flotilla@127.0.0.1:/home/flotilla/install.sh
scp_vm deploy/install-agent.sh flotilla@127.0.0.1:/home/flotilla/install-agent.sh
scp_vm scripts/fixtures/v0-legacy.sql flotilla@127.0.0.1:/home/flotilla/v0-legacy.sql
scp_vm "$TMP/dist1/flotilla_${V1}_linux_amd64.tar.gz" "$TMP/dist1/checksums.txt" flotilla@127.0.0.1:/home/flotilla/dist1/
scp_vm "$TMP/dist2/flotilla_${V2}_linux_amd64.tar.gz" "$TMP/dist2/checksums.txt" flotilla@127.0.0.1:/home/flotilla/dist2/

cat > "$TMP/clean-host-test.sh" <<'REMOTE_SCRIPT'
#!/usr/bin/env bash
set -euo pipefail
V1="$1"
V2="$2"
ADMIN_PASSWORD="CleanHostTestPass123"
SECRET_KEY_HASH=""

step() { echo "==> [vm] $1"; }
fail() { echo "clean-host[vm]: failed: $1" >&2; exit 1; }
wait_health() {
  local i
  for i in $(seq 1 90); do
    if curl -fsS http://127.0.0.1:8099/api/v1/health >/dev/null 2>&1; then
      return 0
    fi
    sleep 1
  done
  sudo journalctl -u flotillad --no-pager -n 80 >&2 || true
  fail "flotillad did not become healthy"
}
install_release() {
  local version="$1" base="$2" log="$3"
  if ! sudo env FLOTILLA_AGENT_ADVERTISE=127.0.0.1:9443 /home/flotilla/install.sh --version "$version" --base-url "file://$base" >"$log" 2>&1; then
    cat "$log" >&2
    fail "install $version failed"
  fi
}
api_call() {
  local method="$1" path="$2" data="${3:-}"
  if [ -n "$data" ]; then
    curl -sS -H "Authorization: Bearer $API_TOKEN" -H 'Content-Type: application/json' -X "$method" -d "$data" "http://127.0.0.1:8099/api/v1$path"
  else
    curl -sS -H "Authorization: Bearer $API_TOKEN" -X "$method" "http://127.0.0.1:8099/api/v1$path"
  fi
}
json_id() { grep -o '"id":"[^"]*"' | head -1 | cut -d'"' -f4; }
json_field() { grep -o "\"$1\":\"[^\"]*\"" | head -1 | cut -d'"' -f4; }
wait_operation() {
  local op="$1" i body status
  for i in $(seq 1 120); do
    body="$(api_call GET "/operations/$op")"
    status="$(printf '%s' "$body" | json_field status)"
    if [ "$status" = "succeeded" ]; then
      return 0
    fi
    if [ "$status" = "failed" ] || [ "$status" = "cancelled" ]; then
      printf '%s\n' "$body" >&2
      fail "operation $op ended with status $status"
    fi
    sleep 1
  done
  fail "operation $op did not finish"
}
login_ok() {
  local code
  code="$(curl -sS -o /home/flotilla/login.out -w '%{http_code}' -H 'Content-Type: application/json' -d "{\"username\":\"admin\",\"password\":\"$ADMIN_PASSWORD\"}" http://127.0.0.1:8099/api/v1/auth/login)"
  [ "$code" = "200" ] || fail "admin login failed with HTTP $code"
}
secret_key_hash() { sudo sha256sum /var/lib/flotilla/data/secret.key | awk '{print $1}'; }
check_sql() {
  local sql="$1" want="$2" got
  got="$(sudo sqlite3 /var/lib/flotilla/data/flotilla.db "$sql")"
  [ "$got" = "$want" ] || fail "sqlite check failed: $sql => [$got], want [$want]"
}

step "confirm fresh VM state"
[ ! -e /usr/local/bin/flotillad ] || fail "flotillad preinstalled"
[ ! -e /etc/systemd/system/flotillad.service ] || fail "unit preinstalled"
[ ! -e /var/lib/flotilla ] || fail "state root preexists"
if systemctl is-active --quiet flotillad; then fail "flotillad already active"; fi

step "clean install $V1"
install_release "$V1" /home/flotilla/dist1 /home/flotilla/install1.log
wait_health
systemctl is-active --quiet flotillad || fail "flotillad not active after install"
systemctl is-enabled --quiet flotillad || fail "flotillad not enabled"
grep -Fq "$V1" <<< "$(/usr/local/bin/flotillad version)" || fail "flotillad version mismatch after install"
grep -Fq "$V1" <<< "$(/usr/local/bin/flotilla version)" || fail "flotilla version mismatch after install"
[ "$(sudo stat -c '%a' /var/lib/flotilla/data/setup-token)" = "600" ] || fail "setup token mode is not 0600"
TOKEN1="$(sudo cat /var/lib/flotilla/data/setup-token)"
if grep -Fq "$TOKEN1" /home/flotilla/install1.log; then fail "installer output leaked setup token"; fi
if sudo grep -Fq "$TOKEN1" /var/lib/flotilla/data/flotillad.log; then fail "daemon log leaked setup token"; fi
SETUP_BODY="{\"token\":\"$TOKEN1\",\"username\":\"admin\",\"password\":\"$ADMIN_PASSWORD\"}"
SETUP_CODE="$(curl -sS -o /home/flotilla/setup.out -w '%{http_code}' -H 'Content-Type: application/json' -d "$SETUP_BODY" http://127.0.0.1:8099/api/v1/setup)"
[ "$SETUP_CODE" = "201" ] || { cat /home/flotilla/setup.out >&2; fail "setup returned HTTP $SETUP_CODE"; }
sudo test ! -e /var/lib/flotilla/data/setup-token || fail "setup did not remove setup token file"
login_ok
SECRET_KEY_HASH="$(secret_key_hash)"

step "restart service preserves state"
sudo systemctl restart flotillad
wait_health
systemctl is-active --quiet flotillad || fail "flotillad not active after restart"
[ "$(secret_key_hash)" = "$SECRET_KEY_HASH" ] || fail "restart changed secret key"
sudo test ! -e /var/lib/flotilla/data/setup-token || fail "restart recreated setup token after admin setup"
login_ok

step "upgrade to $V2"
install_release "$V2" /home/flotilla/dist2 /home/flotilla/install2.log
wait_health
systemctl is-active --quiet flotillad || fail "flotillad not active after upgrade"
grep -Fq "$V2" <<< "$(/usr/local/bin/flotillad version)" || fail "flotillad version mismatch after upgrade"
grep -Fq "$V2" <<< "$(/usr/local/bin/flotilla version)" || fail "flotilla version mismatch after upgrade"
[ "$(secret_key_hash)" = "$SECRET_KEY_HASH" ] || fail "upgrade changed secret key"
sudo test ! -e /var/lib/flotilla/data/setup-token || fail "upgrade recreated setup token after admin setup"
login_ok

step "worker agent install, enroll, placement, and remote lifecycle"
sudo bash /home/flotilla/install-agent.sh --version "$V2" --base-url "file:///home/flotilla/dist2" >/home/flotilla/install-agent.log 2>&1 || {
  cat /home/flotilla/install-agent.log >&2
  fail "install-agent failed"
}
[ -f /etc/systemd/system/flotilla-agent.service ] || fail "flotilla-agent unit missing"
grep -Fq "$V2" <<< "$(/usr/local/bin/flotilla-agent version)" || fail "flotilla-agent version mismatch"
LOGIN_BODY="$(curl -sS -c /home/flotilla/cookies -H 'Content-Type: application/json' -d "{\"username\":\"admin\",\"password\":\"$ADMIN_PASSWORD\"}" http://127.0.0.1:8099/api/v1/auth/login)"
CSRF_TOKEN="$(printf '%s' "$LOGIN_BODY" | json_field csrf_token)"
[ -n "$CSRF_TOKEN" ] || fail "login did not return csrf token"
TOKEN_BODY="$(curl -sS -b /home/flotilla/cookies -H 'Content-Type: application/json' -H 'Origin: https://console.flotilla.local' -H "X-CSRF-Token: $CSRF_TOKEN" -d '{"name":"worker-smoke"}' http://127.0.0.1:8099/api/v1/auth/tokens)"
API_TOKEN="$(printf '%s' "$TOKEN_BODY" | json_field token)"
[ -n "$API_TOKEN" ] || fail "api token creation failed"
ENROLL_BODY="$(api_call POST /nodes/enroll-keys '{}')"
ENROLL_KEY="$(printf '%s' "$ENROLL_BODY" | json_field key)"
[ -n "$ENROLL_KEY" ] || fail "enrollment key missing"
sudo /usr/local/bin/flotilla-agent enroll "$ENROLL_KEY" --address 127.0.0.1 --proxy-listen 127.0.0.1:18080 >/home/flotilla/agent-enroll.log 2>&1 || {
  cat /home/flotilla/agent-enroll.log >&2
  fail "agent enroll failed"
}
systemctl is-active --quiet flotilla-agent || fail "flotilla-agent not active after enroll"
systemctl is-enabled --quiet flotilla-agent || fail "flotilla-agent not enabled after enroll"
if grep -Fq "$ENROLL_KEY" /home/flotilla/agent-enroll.log; then fail "agent enroll output leaked enrollment key"; fi
if sudo grep -Fq "$ENROLL_KEY" /var/lib/flotilla/data/flotillad.log; then fail "daemon log leaked enrollment key"; fi
[ "$(sudo stat -c '%a' /etc/flotilla-agent/config.json)" = "600" ] || fail "agent config mode is not 0600"
NODE_ID=""
for _ in $(seq 1 30); do
  NODE_ID="$(sudo sqlite3 /var/lib/flotilla/data/flotilla.db "SELECT id FROM nodes WHERE is_local=0 AND status='online' LIMIT 1;")"
  [ -n "$NODE_ID" ] && break
  sleep 1
done
[ -n "$NODE_ID" ] || fail "worker node did not come online"
PROJECT_ID="$(api_call POST /projects '{"name":"agent-demo"}' | json_id)"
ENV_ID="$(api_call GET "/projects/$PROJECT_ID/environments" | grep -o '"id":"env_[^"]*"' | head -1 | cut -d'"' -f4)"
[ -n "$ENV_ID" ] || fail "environment id missing"
SERVICE_BODY="$(api_call POST "/environments/$ENV_ID/services" '{"name":"agentweb","type":"web","source":"image","image":"traefik/whoami@sha256:80f8bb74f634d45d55967820a702c5fddf01cf92968bb29ed7a3573dd16b0e55","container_port":80,"health_path":"/","replicas":1}')"
SERVICE_ID="$(printf '%s' "$SERVICE_BODY" | grep -o '"id":"svc_[^"]*"' | head -1 | cut -d'"' -f4)"
PLACED_NODE="$(printf '%s' "$SERVICE_BODY" | json_field node_id)"
[ -n "$SERVICE_ID" ] || fail "service create failed: $SERVICE_BODY"
[ "$PLACED_NODE" = "$NODE_ID" ] || fail "auto placement chose $PLACED_NODE instead of worker $NODE_ID"
DEPLOY_OP="$(api_call POST "/services/$SERVICE_ID/deploy" '{}' | json_id)"
wait_operation "$DEPLOY_OP"
HOSTNAME="$(api_call GET "/services/$SERVICE_ID/domains" | json_field hostname)"
[ -n "$HOSTNAME" ] || fail "service hostname missing"
BODY=""
for _ in $(seq 1 30); do
  BODY="$(curl -sS -H "Host: $HOSTNAME" http://127.0.0.1/ 2>/dev/null || true)"
  grep -Fq "Hostname" <<< "$BODY" && break
  sleep 1
done
grep -Fq "Hostname" <<< "$BODY" || fail "worker service did not answer through control-plane ingress"
sudo docker ps --filter "label=flotilla.service=$SERVICE_ID" --format '{{.ID}}' | grep -q . || fail "worker container missing"
api_call PATCH "/nodes/$NODE_ID" '{"draining":true}' >/dev/null
REMOVE_CODE="$(curl -sS -o /dev/null -w '%{http_code}' -X DELETE -H "Authorization: Bearer $API_TOKEN" "http://127.0.0.1:8099/api/v1/nodes/$NODE_ID")"
[ "$REMOVE_CODE" = "409" ] || fail "node delete with assigned service returned $REMOVE_CODE"
DESTROY_OP="$(api_call DELETE "/services/$SERVICE_ID" '{"purge_data":false}' | json_id)"
wait_operation "$DESTROY_OP"
if sudo docker ps -a --filter "label=flotilla.service=$SERVICE_ID" --format '{{.ID}}' | grep -q .; then
  fail "worker container remained after destroy"
fi
api_call DELETE "/nodes/$NODE_ID" >/dev/null
[ -z "$(sudo sqlite3 /var/lib/flotilla/data/flotilla.db "SELECT id FROM nodes WHERE id='$NODE_ID';")" ] || fail "node remained after delete"
REKEY_BODY="$(api_call POST /nodes/enroll-keys '{}')"
REKEY="$(printf '%s' "$REKEY_BODY" | json_field key)"
sudo /usr/local/bin/flotilla-agent enroll "$REKEY" --address 127.0.0.1 --proxy-listen 127.0.0.1:18080 >/home/flotilla/agent-reenroll.log 2>&1 || {
  cat /home/flotilla/agent-reenroll.log >&2
  fail "agent re-enroll failed"
}
NEW_NODE_ID=""
for _ in $(seq 1 30); do
  NEW_NODE_ID="$(sudo sqlite3 /var/lib/flotilla/data/flotilla.db "SELECT id FROM nodes WHERE is_local=0 AND status='online' LIMIT 1;")"
  [ -n "$NEW_NODE_ID" ] && break
  sleep 1
done
[ -n "$NEW_NODE_ID" ] || fail "re-enrolled worker did not come online"
[ "$NEW_NODE_ID" != "$NODE_ID" ] || fail "re-enroll did not create a new node identity"
api_call DELETE "/nodes/$NEW_NODE_ID" >/dev/null
sudo /usr/local/share/flotilla-agent/uninstall-agent.sh --purge-config >/home/flotilla/uninstall-agent.log 2>&1
if systemctl is-active --quiet flotilla-agent; then fail "flotilla-agent active after uninstall"; fi
[ ! -e /etc/systemd/system/flotilla-agent.service ] || fail "agent unit remained after uninstall"
[ ! -e /usr/local/bin/flotilla-agent ] || fail "agent binary remained after uninstall"
[ ! -e /usr/local/share/flotilla-agent ] || fail "agent share remained after uninstall"
[ ! -e /etc/flotilla-agent ] || fail "agent config remained after purge-config"

step "uninstall preserves state"
sudo /usr/local/share/flotilla/deploy/uninstall.sh >/home/flotilla/uninstall1.log 2>&1
if systemctl is-active --quiet flotillad; then fail "flotillad active after uninstall"; fi
[ ! -e /etc/systemd/system/flotillad.service ] || fail "systemd unit remained"
[ ! -e /usr/local/bin/flotillad ] || fail "flotillad binary remained"
[ ! -e /usr/local/bin/flotilla ] || fail "flotilla binary remained"
[ ! -e /usr/local/share/flotilla ] || fail "share assets remained"
[ ! -e /etc/nginx/conf.d/flotilla-maps.conf ] || fail "nginx maps drop-in remained"
[ ! -e /etc/nginx/conf.d/flotilla-http.conf ] || fail "nginx tuning drop-in remained"
sudo test -f /var/lib/flotilla/data/flotilla.db || fail "uninstall removed state database"
sudo test -f /var/lib/flotilla/data/secret.key || fail "uninstall removed secret key"

step "reinstall on retained state and purge"
install_release "$V2" /home/flotilla/dist2 /home/flotilla/install3.log
wait_health
[ "$(secret_key_hash)" = "$SECRET_KEY_HASH" ] || fail "reinstall changed retained secret key"
login_ok
sudo /usr/local/share/flotilla/deploy/uninstall.sh --purge-state >/home/flotilla/uninstall2.log 2>&1
[ ! -e /var/lib/flotilla ] || fail "purge-state left state root"

step "installer-driven v0 SQLite upgrade"
sudo mkdir -p /var/lib/flotilla/data
sudo chmod 0700 /var/lib/flotilla/data
sudo sqlite3 /var/lib/flotilla/data/flotilla.db </home/flotilla/v0-legacy.sql
sudo chmod 0600 /var/lib/flotilla/data/flotilla.db
install_release "$V2" /home/flotilla/dist2 /home/flotilla/install4.log
wait_health
systemctl is-active --quiet flotillad || fail "flotillad not active after v0 migration"
grep -Fq "$V2" <<< "$(/usr/local/bin/flotillad version)" || fail "flotillad version mismatch after v0 migration"
[ "$(sudo stat -c '%a' /var/lib/flotilla/data/setup-token)" = "600" ] || fail "setup token mode after v0 migration is not 0600"
check_sql "SELECT COUNT(*) FROM environments WHERE slug='production';" "1"
check_sql "SELECT CASE WHEN environment_id != '' AND project_id='prj_legacy' THEN 'ok' ELSE 'bad' END FROM services WHERE id='svc_legacy';" "ok"
check_sql "SELECT container_port||'|'||health_path||'|'||replicas||'|'||start_cmd FROM services WHERE id='svc_legacy';" "8080|/ready|2|--port=8080"
check_sql "SELECT container_port||'|'||health_path||'|'||replicas||'|'||start_cmd||'|'||env_snapshot||'|'||repo_url||'|'||git_ref FROM releases WHERE id='rel_legacy';" "8080|/ready|2|--port=8080|sealed-snapshot-value|https://example.com/legacy.git|main"
check_sql "SELECT id||'|'||provider_id||'|'||env_key FROM attachments WHERE id='att_legacy';" "att_legacy|svc_db|DATABASE_URL"
check_sql "SELECT key FROM env_vars WHERE service_id='svc_legacy';" "LEGACY_KEY"
check_sql "SELECT hostname FROM domains WHERE service_id='svc_legacy';" "legacy.example.com"
check_sql "SELECT COUNT(*) FROM deploy_events WHERE id='evt_legacy';" "1"
sudo /usr/local/share/flotilla/deploy/uninstall.sh --purge-state >/home/flotilla/uninstall3.log 2>&1
[ ! -e /var/lib/flotilla ] || fail "final purge-state left state root"
echo "==> [vm] clean-host lifecycle: ok"
REMOTE_SCRIPT
chmod +x "$TMP/clean-host-test.sh"
scp_vm "$TMP/clean-host-test.sh" flotilla@127.0.0.1:/home/flotilla/clean-host-test.sh

step "run clean-host lifecycle assertions in the VM"
ssh_vm "bash /home/flotilla/clean-host-test.sh '$V1' '$V2'"

echo "test-clean-host: ok"
