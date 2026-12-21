# Flotilla v1 — REST + SSE API Reference (`/api/v1`)

Base URL on the control plane: **`http://127.0.0.1:8099/api/v1`**. This document covers the
v1 foundation (projects, environments, services, persistence/backups, runtime operations,
and persisted operation streaming), plus single-admin auth, sessions, API tokens, and signed
git webhooks. Domains and observability follow in later tickets.

All request/response bodies are JSON unless noted; SSE endpoints stream
`text/event-stream` with `data: ` lines.

Conventions:

- IDs are opaque and prefixed: `prj_`, `env_`, `svc_`, `rel_`, `op_`, `dom_`, `att_`,
  `evt_`, `bkp_`, `adm_`, `ses_`, `tok_`, `nod_`, `nek_`.
- Timestamps are UTC RFC3339.
- Lists use cursor pagination: `?limit=N&cursor=...`. Default limit is 50, maximum 200.
  Responses include `limit` and, when more items exist, `next_cursor`.
- Errors use `{"error":{"code","message","details"},"request_id":"req_…"}`. Every response
  carries an `X-Request-Id` header. Validation errors are `400`, conflicts `409`, missing
  resources `404`, and deploy reconcile failures `502` with the failed release in
  `details.release`.
- Production environments cannot be deleted.

---

## Meta

| Method | Path | Description |
|---|---|---|
| GET | `/health` | `{"status":"ok","time":...}` |
| GET | `/version` | `{"name":"flotilla","api":"v1"}` |

## Auth

All `/api/v1` routes require authentication except `/health`, `/version`, `/auth/login`,
and first-run `/setup` while no admin exists.
Send either the host-only `flotilla_session` cookie from login or `Authorization: Bearer <token>`.
The session cookie is scoped only to the API host (`Domain` is omitted) and is never sent to
managed service hosts. Cookie-authenticated mutations also require an allowlisted exact
`Origin` plus `X-CSRF-Token` from the session endpoint; Bearer requests are exempt from CSRF.

On first start, when no admin exists, `flotillad` delivers the one-time setup token through
one of two paths. When stdout is an interactive terminal it prints the token once. In
non-interactive or service mode it writes the token to `$FLOTILLA_ROOT/data/setup-token`
with mode `0600` (`$FLOTILLA_ROOT/data` mode `0700`) and logs only that path; the raw token
is never written to stdout or systemd/journal logs in that mode. Operators retrieve it
locally, for example with `sudo cat $FLOTILLA_ROOT/data/setup-token`. Startup fails loudly if
the token cannot be printed or written so the setup flow is not left unreachable. The
token is stored hashed with an expiry and can be consumed once. The plaintext file is
removed after successful setup and on startup when an admin already exists. After an admin
exists, `/setup` is no longer public: unauthenticated requests return `401`, and
authenticated calls return `409`.

| Method | Path | Body | Description |
|---|---|---|---|
| POST | `/setup` | `{"token":"…","username":"admin","password":"…"}` | Create the single admin once; removes `$FLOTILLA_ROOT/data/setup-token` after success. → `201` Admin |
| POST | `/auth/login` | `{"username":"admin","password":"…"}` | Verify password; sets the host-only session cookie and expires any legacy domain-scoped session cookies (prior default domain and any configured `FLOTILLA_COOKIE_DOMAIN`). → `200` `{admin,session,csrf_token,console_handoff}` |
| POST | `/auth/logout` | — | Revoke the current session (if any) and clear the cookie |
| POST | `/auth/logout-all` | — | Revoke all sessions for the admin |
| GET | `/auth/session` | — | Current admin plus `csrf_token` for cookie mutations |
| POST | `/auth/console/handoff` | — | Mint a short-lived single-use Console handoff for the current cookie session; requires exact `Origin` + CSRF. → `201` `{handoff_token,complete_url}` |
| POST | `/auth/password` | `{"current_password":"…","new_password":"…"}` | Session-scoped password change; revokes every session and API token |
| POST | `/auth/tokens` | `{"name":"cli","expires_at":"2026-01-01T00:00:00Z"}` | Create a named full-admin token; `expires_at` optional (or `expires_in` seconds). Raw token is returned once. → `201` |
| GET | `/auth/tokens` | — | `{"tokens":[...]}` without token hashes or raw values |
| DELETE | `/auth/tokens/{id}` | — | Revoke a token |

API token responses expose metadata (`id`, `name`,
`scope`, `prefix`, `created_at`, optional `expires_at`, `last_used_at`) and the raw secret
only in the create response. Tokens are stored hashed, revocable, optionally expiring, and
track last use.

Sessions expire after 7 days idle and 30 days absolute. The `flotilla_session` cookie is
`HttpOnly; Secure; SameSite=Lax`, `Path=/`, and host-only to the API host (no `Domain`
attribute). Local password
reset is `flotillad reset-password` with the new password from `FLOTILLA_RESET_PASSWORD` or
stdin, and revokes all sessions and tokens. Admin passwords must be at least 8 characters. Login, setup, and failed Bearer-token attempts are rate-limited; the
limit returns `429` with the standard error envelope. Forwarded client-IP headers are used for
rate-limit keys only when the request peer is listed in `FLOTILLA_TRUSTED_PROXIES`. In that case
the key uses the rightmost untrusted `X-Forwarded-For` entry (falling back to `X-Real-IP`), so
client-supplied leftmost entries cannot spoof another client or evade limits. The documented
single-VM install writes `/etc/nginx/conf.d/flotilla-proxy-headers.conf` and reloads nginx so
the local proxy sets those headers by default; when an external TLS proxy/load balancer sits in front of nginx,
add its address or CIDR to `FLOTILLA_TRUSTED_PROXIES` so the key resolves the real client rather
than the balancer. Deployments with no trusted proxy configured use `RemoteAddr` and ignore
forwarded headers.

The API listener also serves a minimal public `GET /login` page. It posts to `POST /login`,
sets the host-only session cookie, and redirects to the Console handoff route at
`<console-origin>/auth/console/complete` with a one-time handoff token.

The control plane also serves Console system routes used only on the Console host:
`GET /auth/console/complete?token=…` consumes the one-time handoff and sets a host-only
`flotilla_console_session` cookie (`HttpOnly; Secure; SameSite=Lax`) before redirecting to `/`;
`GET /auth/console/verify` validates that cookie for nginx `auth_request` (`204` when valid,
`401` otherwise). The Console cookie is never accepted for `/api/v1` authentication, and both
cookies are host-only so managed service origin requests receive neither. Consumed/expired
handoffs and revoked or expired Console sessions are pruned as new auth artifacts are created.
CORS uses the exact origin allowlist from config with credentials enabled.

---

## Projects

| Method | Path | Body | Description |
|---|---|---|---|
| POST | `/projects` | `{"name":"demo"}` | Create project plus its `production` environment. → `201` Project |
| GET | `/projects` | — | `{"projects":[...], "limit":50}` |
| GET | `/projects/{project}` | — | Project (ID or slug) |
| PATCH | `/projects/{project}` | `{"name":"new name"}` | Update project name |
| DELETE | `/projects/{project}` | — | Delete project and all of its environments/services |
| GET | `/projects/{project}/environments` | — | `{"environments":[...]}` |
| POST | `/projects/{project}/environments` | `{"name":"staging"}` | Create environment. → `201` Environment |
| GET | `/environments/{env}` | — | Environment |
| PATCH | `/environments/{env}` | `{"name":"new name"}` | Update environment name |
| DELETE | `/environments/{env}` | — | Delete environment; rejected for `production` |
| GET | `/environments/{env}/services` | — | `{"services":[...]}` |
| POST | `/environments/{env}/services` | see below | Create a service. → `201` Service |

**Create service body** (fields optional unless noted):

```json
{
  "name": "api",                 // required
  "type": "web",                 // "web" (default) or "database"
  "source": "image",             // "image" or "git"
  "image": "traefik/whoami:latest",   // for source=image
  "repo_url": "https://github.com/you/app",  // for source=git
  "git_ref": "main",             // optional branch/ref
  "build_path": "",              // optional subdir within repo
  "start_cmd": "",               // optional (image: CMD override only, not ENTRYPOINT)
  "container_port": 80,          // port the app listens on
  "health_path": "/",            // HTTP health check path
  "replicas": 1,
  "engine": "redis",             // for type=database: postgres|postgresql|mysql|mariadb|redis
  "data_path": "/var/lib/redis"  // optional advanced volume mount override
}
```

Service responses include `id`, `project_id`, `environment_id`, `slug`, `name`, `type`,
`source`, `image`, `repo_url`, `git_ref`, `build_path`, `start_cmd`, `container_port`,
`health_path`, `replicas`, `engine`, and `data_path`. Project slugs are globally unique;
environment slugs are unique within a project; service slugs are unique within an environment.
All slugs are lowercase, DNS-safe, and at most 63 characters.

Persistence: PostgreSQL (`/var/lib/postgresql/data`), MySQL/MariaDB (`/var/lib/mysql`), and
Redis (`/data`) presets are applied automatically for database services (including detection
from standard images), while `data_path` overrides the mount path. Unknown images get no
volume unless `data_path` is configured. Each persistent service gets a deterministic named
Docker volume labeled with its owning service; container replacement, reconcile, and rolling
deploys preserve that volume.

Validation (`400`): service `name` must slugify to a non-empty value (max 63 chars); `type`
must be `web` or `database`; `source` must be `image` (requires `image`) or `git` (requires
`repo_url`); `container_port` is 1–65535 (default 80); `health_path` must start with `/`
(default `/`); `replicas` must be >= 1 (default 1; negative rejected); `engine` must be empty
or one of `postgres`, `postgresql`, `mysql`, `mariadb`, `redis`; `data_path` must be an
absolute normalized path other than `/` without `..` traversal. `PATCH` applies the same
validation to the resulting service.

## Services

| Method | Path | Body | Description |
|---|---|---|---|
| GET | `/services/{id}` | — | Service (includes `desired_release_id`, `active_release_id`) |
| PATCH | `/services/{id}` | partial spec | Update image/repo/port/health/start_cmd (pointers; only sent fields change); validated |
| DELETE | `/services/{id}` | `{"purge_data":true}` (required for databases) | Destroy: create a destroy Operation. → `202` Operation; remove all containers + routing, delete any named volume (including explicit `data_path` volumes), retain backup archives and metadata, and delete the service on success. Database destroy without `purge_data=true` is rejected with `400`; `?purge_data=true` is also accepted |
| POST | `/services/{id}/deploy` | — | Create a deploy Operation to build and roll out a new release. → `202` Operation |
| POST | `/services/{id}/scale` | `{"replicas":3}` | Create a scale Operation from the desired/active release intent (`replicas >= 1`; zero rejected). → `202` Operation |
| POST | `/services/{id}/rollback` | `{"release_id":"rel_…"}` | Create a new Release and rollback Operation with `rollback_of` pointing at the target release; restores its exact runtime snapshot (image/config/env/attachments/replicas) while leaving domains unchanged. Rejects failed/pending/building or snapshotless targets. → `202` Operation |
| GET | `/services/{id}/releases` | — | `{"releases":[...]}` newest first |
| GET | `/services/{id}/events` | `?limit=N` | `{"events":[...]}` deploy/scale/rollback/restart lifecycle |
| GET | `/services/{id}/domains` | — | `{"domains":[{"hostname","managed",...}]}` |
| GET | `/services/{id}/metrics` | `?range=5m\|1h\|24h` | Downsampled `{"service_id","range","samples":[...]}` with CPU%, memory used/limit, network RX/TX, and restart count (default `5m`) |

## Backups

| Method | Path | Body | Description |
|---|---|---|---|
| POST | `/services/{id}/backups` | — | Create a volume backup archive for a deployed persistent service. → `201` Backup |
| GET | `/services/{id}/backups` | — | Cursor-paginated backups for one service |
| POST | `/backups` | `{"service_id":"svc_…"}` | Create a volume backup archive. → `201` Backup |
| GET | `/backups` | `?service_id=svc_…` | Cursor-paginated backups (optionally filtered by service) |
| GET | `/backups/{id}` | — | Backup metadata |
| GET | `/backups/{id}/download` | — | Download the `application/x-tar` archive |
| DELETE | `/backups/{id}` | — | Delete backup metadata and archive |
| POST | `/backups/{id}/restore` | — | Create a single offline restore Operation. → `202` Operation |

Backup archives are stored as `bkp_<suffix>.tar` under `$FLOTILLA_ROOT/backups` with directory
mode `0700` and file mode `0600`. Creation stops the service containers while archiving and
restarts them afterward. Restore stops the service, archives the current volume as a safety
copy, clears and restores the volume from the backup, then restarts the service; a failed
restore attempts to reopen the safety copy and restart the last-good service, and the Operation
reports failure. An interrupted restore recovers the persisted safety archive before restarting
the service. Destroy retains backup archives and metadata as the manual keep-data path. Backup
contents are never included in logs or JSON responses.

## Operations

All mutating asynchronous service actions (`deploy`, `scale`, `rollback`, `destroy`, `restore`,
and operation retry) create a persisted Operation and return `202` with the Operation body,
including both `id` and `operation_id`. Operations record kind, status (`pending`, `running`,
`succeeded`, `failed`, `cancelled`), stage/progress, service/project/environment references,
target and previous releases, timestamps, failure reason/error code/message, and request
metadata.

Mutating action endpoints accept `Idempotency-Key`. The key and request fingerprint are stored
for 24 hours: replaying the same key with the same request returns the original Operation with
`202`, while the same key with a different request returns `409 Conflict`.

| Method | Path | Body | Description |
|---|---|---|---|
| GET | `/operations` | — | Cursor-paginated list; filter by `service_id`, `environment_id`, `project_id` |
| GET | `/operations/{id}` | — | Operation detail |
| POST | `/operations/{id}/cancel` | — | Cancel before the commit point. → `200` Operation; after commit returns `409 Conflict` |
| POST | `/operations/{id}/retry` | — | Create a new Operation from a failed one. → `202` Operation |
| GET | `/operations/{id}/events` | — | SSE stream of persisted operation events with monotonic `id` values |

The operation event stream honors `Last-Event-ID` for replay, emits heartbeat events, and closes
cleanly after the terminal event. On daemon start, persisted `pending`/`running` operations are
marked failed with `interrupted`, uncommitted target releases are not activated, and runtime is
reconciled from the last committed release.

---

## Nodes and placement

v1.1 adds a node registry and worker-agent placement. The local control-plane
node is `node_local`; workers enroll with a single-use enrollment key and
connect outbound over mTLS to the control-plane agent listener (default TCP
`9443`).

| Method | Path | Body | Description |
|---|---|---|---|
| GET | `/nodes` | — | Cursor-paginated list of registered nodes with status, draining, address, proxy port, agent/OS/arch, connection hint, and `is_local` |
| GET | `/nodes/{id}` | — | Node detail |
| PATCH | `/nodes/{id}` | `{"draining":true}` or `{"connection_hint":"user@host[:port]"}` | Drain/undrain for automatic placement, or store a non-secret SSH connection hint. The local node cannot be drained. |
| DELETE | `/nodes/{id}` | — | Remove a worker node after its services are destroyed; disconnects its agent and rejects future connections. The local node cannot be removed. |
| POST | `/nodes/enroll-keys` | `{"ttl_seconds":3600}` (optional) | Create a single-use enrollment key valid for up to the requested TTL. Returns `key`, `command` (`flotilla-agent enroll <key>`), and `expires_at`. The key embeds the control-plane endpoint and CA; only its hash is stored. |

Service create/update accepts optional `node_id`. When omitted, Flotilla
automatically places the service on an online, non-draining node with the
fewest assigned services (workers preferred on ties). Explicit placement is
allowed before the service has an active release, or to move an active service
off a node that is offline. Git-source services are restricted to the
control-plane node in v1.1. Attachments require both services on the same node
and a placement change is rejected if it would separate an attached pair. Worker-hosted services are routed by the
control-plane nginx to the owning worker's local proxy; volumes remain local to
the node and backup/restore streams cross the authenticated agent channel.
See [`docs/V1.1-MULTI-VM.md`](./docs/V1.1-MULTI-VM.md) for enrollment and
local-network setup.

## Env vars / secrets

| Method | Path | Body | Description |
|---|---|---|---|
| GET | `/services/{id}/env` | — | `{"env":[{"key","secret","updated_at"}]}` — **keys and metadata only; values are never returned** |
| PUT | `/services/{id}/env` | `{"key":"K","value":"V","secret":true,"restart":false}` | Upsert one encrypted var; before the first deploy it stays draft config, after a live release it persists the change and creates a new Release snapshot plus restart Operation |
| POST | `/services/{id}/env/import` | `{"dotenv":"A=1\nB=2","secret":false,"restart":false}` | Bulk import `.env`, overwriting keys; creates one Release snapshot and restart Operation after live |
| DELETE | `/services/{id}/env/{key}` | `?restart=true` | Remove a var by key; after live creates a new Release snapshot and restart Operation |

Env values are write-only after saving and encrypted at rest. Each deploy and runtime config
change captures an immutable Release snapshot with encrypted env and attachments, image
digest when available, build/command/port/health settings, and replicas. Domains are excluded.
Failed config/restart Operations keep the previous Release active, leave the new Release
recorded but inactive, and can be retried through the operation retry endpoint.

## Attachments

| Method | Path | Body | Description |
|---|---|---|---|
| POST | `/services/{id}/attach` | `{"provider_id":"svc_…","env_key":"DATABASE_URL"}` | Link consumer→provider; both services must be in the same environment. Connection values are injected at runtime from encrypted data and captured in encrypted Release attachment snapshots; responses never expose secret values. `env_key` defaults to `DATABASE_URL`. Connection host = provider slug over the environment network |
| GET | `/services/{id}/attachments` | — | `{"attachments":[...]}` |
| DELETE | `/services/{id}/attach/{attachment_id}` | — | Remove attachment; restarts the consumer if deployed |

Connection-string formats by provider `engine`:
`postgres://user:pass@<slug>:<port>/db?sslmode=disable`, `redis://<slug>:<port>`,
`mysql://user:pass@<slug>:<port>/db`.

## Webhooks

| Method | Path | Body | Description |
|---|---|---|---|
| GET | `/services/{id}/webhook` | — | Webhook endpoint URL, configured ref, and metadata; secret is never returned |
| POST | `/services/{id}/webhook/rotate` | `{"ref":"main"}` (optional) | Rotate the secret and optionally ref; returns the new secret once |
| POST | `/webhooks/git/{service}` | provider payload | Public signature-authenticated git webhook; no session required |

Webhook configuration is created per service (a secret is generated on creation and can be
rotated). Supported signatures are GitHub `X-Hub-Signature-256`, GitLab `X-Gitlab-Token`, and
generic `X-Flotilla-Signature` (`sha256=<hex>` HMAC over the raw body). Only pushes matching the
configured ref/branch create deploy Operations (`202` with Operation ID); ping and ignored
events return `200`. Deliveries are deduplicated by provider delivery ID/commit and the endpoint
is rate-limited per service/IP.

## Streaming (SSE — `text/event-stream`)

| Method | Path | Description |
|---|---|---|
| GET | `/services/{id}/logs` | Merged stdout/stderr across replicas, prefixed `[container] line`; supports `tail` (default 200, capped 1000), `since` (RFC3339 or duration), `filter`, and `follow` (default true; `false` returns the bounded latest query) |
| GET | `/services/{id}/metrics/stream` | CPU/mem snapshots every 2s |
| GET | `/releases/{id}/buildlog` | Live build output for a git release (BuildKit/Nixpacks) |
| GET | `/operations/{id}/events` | Persisted operation lifecycle events with replay and heartbeat |

Consume with `curl -N`:

```bash
curl -s -N http://127.0.0.1:8099/api/v1/services/$SID/logs
```

---

## End-to-end walkthrough (copy-paste)

Set `TOKEN` from `POST /auth/tokens` (or the setup/login flow) and add
`-H "Authorization: Bearer $TOKEN"` to each request below.

```bash
API=http://127.0.0.1:8099/api/v1

# 1. Project + environment + image service, deploy, route hostname
PID=$(curl -s -XPOST $API/projects -d '{"name":"demo"}' | jq -r .id)
EID=$(curl -s $API/projects/$PID/environments | jq -r '.environments[0].id')
SID=$(curl -s -XPOST $API/environments/$EID/services -d '{"name":"whoami","type":"web","source":"image","image":"traefik/whoami:latest","container_port":80,"health_path":"/","replicas":1}' | jq -r .id)
OP=$(curl -s -XPOST $API/services/$SID/deploy | jq -r .operation_id)
curl -s $API/operations/$OP
H=$(curl -s $API/services/$SID/domains | jq -r '.domains[0].hostname')
curl -sI http://$H/                  # route $H to nginx and point DNS at the platform; vhosts redirect to HTTPS

# 2. Scale to 3 + confirm load-balancing
curl -s -XPOST $API/services/$SID/scale -d '{"replicas":3}'
for i in $(seq 1 9); do curl -s http://$H/ | grep -i hostname; done   # 3 distinct

# 3. Change an env var (immediate safe rolling restart)
curl -s -XPUT $API/services/$SID/env -d '{"key":"GREETING","value":"hi","secret":false,"restart":true}'
curl -s $API/services/$SID/env       # value masked ••••••

# 4. Roll back to the previous release
PREV=$(curl -s $API/services/$SID/releases | jq -r '.releases[1].id')
curl -s -XPOST $API/services/$SID/rollback -d "{\"release_id\":\"$PREV\"}"

# 5. Git (Nixpacks, no Dockerfile) service
GSID=$(curl -s -XPOST $API/environments/$EID/services -d '{"name":"web","type":"web","source":"git","repo_url":"https://github.com/you/node-app","container_port":3000,"health_path":"/","replicas":1}' | jq -r .id)
curl -s -XPOST $API/services/$GSID/deploy      # blocks during build; watch buildlog:
# curl -s -N $API/releases/<rel_id>/buildlog

# 6. Attach a database
RSID=$(curl -s -XPOST $API/environments/$EID/services -d '{"name":"cache","type":"database","engine":"redis","source":"image","image":"redis:7-alpine","container_port":6379,"replicas":1}' | jq -r .id)
curl -s -XPOST $API/services/$RSID/deploy
curl -s -XPOST $API/services/$GSID/attach -d "{\"provider_id\":\"$RSID\",\"env_key\":\"REDIS_URL\"}"
# -> REDIS_URL=redis://cache:6379 injected; reachable by slug over the environment network
```
