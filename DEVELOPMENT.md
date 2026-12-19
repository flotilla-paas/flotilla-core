# Flotilla v1.0 — Development & Continuation Guide

This is the complete guide to building, running, operating, and **extending** Flotilla v0 on
a fresh machine. Read [`README.md`](./README.md) for the overview and [`API.md`](./API.md)
for the HTTP contract.

---

## 1. Prerequisites

| Tool | Version used | Notes |
|---|---|---|
| Go | 1.26+ (module declares 1.26.0) | pure-Go SQLite (`modernc.org/sqlite`) — **no cgo required** |
| Docker Engine | 24+ (tested 29.x) | the user running `flotillad` must access the Docker socket |
| nginx | 1.18+ (tested 1.31) | the VM's gateway on port 80 |
| git | any | used by the git-source builder |
| Nixpacks | 1.41.0 | `curl -fsSL https://nixpacks.com/install.sh \| sudo bash` — zero-config builds |
| golangci-lint | v2.16.0 | `go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.16.0` — lint gate |
| shellcheck | 0.9+ | `sudo apt-get install shellcheck` (or distro package) — shell gate |
| Node.js / npm | Node 20+ (tested 26), npm 10+ | Console lint/typecheck/test/static build (`console/package-lock.json`) |

Install Go and Nixpacks on a new machine:

```bash
# Go
curl -fsSL https://go.dev/dl/go1.26.0.linux-amd64.tar.gz | sudo tar -C /usr/local -xz
echo 'export PATH=$PATH:/usr/local/go/bin' | sudo tee /etc/profile.d/go.sh
export PATH=$PATH:/usr/local/go/bin
# Nixpacks
curl -fsSL https://nixpacks.com/install.sh | sudo bash
```

---

## 2. Build and test

The portable test environment runs the same suites locally and in CI, with real
Docker, real nginx, local TLS, Go, Node, Chromium, shellcheck, and
golangci-lint inside one container. The host needs only Docker or rootless
Podman:

```bash
./scripts/test-harness.sh verify
./scripts/test-harness.sh console
./scripts/test-harness.sh integration
./scripts/test-harness.sh release
./scripts/test-harness.sh dogfood
```

See [`docs/TESTING.md`](./docs/TESTING.md) for the suite matrix, environment
details, and test rules. `./scripts/test-harness.sh shell` opens an interactive
shell in the same environment.

For direct builds on a machine with the prerequisites already installed:

```bash
export PATH=$PATH:/usr/local/go/bin
go build -o bin/flotillad ./cmd/flotillad
go build -o bin/flotilla ./cmd/flotilla
./verify.sh
./verify-console.sh
./verify-integration.sh
```

### Dependency pinning gotchas (IMPORTANT — do not "upgrade" blindly)

- **`github.com/docker/go-connections` is pinned to `v0.5.0`.** `v0.8.x` breaks the build
  with `sockets.DialPipe undefined` against the Docker client version we use.
- **`github.com/docker/docker` is `v27.3.1+incompatible`.** At this version the API uses
  `types.Container` (not `container.Summary`) and `ImageInspectWithRaw` (3 return values).
  Bumping the Docker SDK will require code changes in `internal/backend/docker.go`.
- `go.mod` already captures these. If `go build` ever rewrites them, run
  `GOFLAGS=-mod=mod go build` and re-pin with
  `go get github.com/docker/go-connections@v0.5.0`.

---

## 3. Run and install

For a normal host, install a pinned release with `deploy/install.sh`:

```bash
curl -fsSL https://raw.githubusercontent.com/flotilla-paas/flotilla-core/v1.0.0/deploy/install.sh | sh
systemctl status flotillad
curl -s http://127.0.0.1:8099/api/v1/health
```

The installer downloads checksum-verified archives for Linux amd64/arm64, installs
`flotillad`, `flotilla`, and Console/deploy assets, and renders
`deploy/flotillad.service` into `/etc/systemd/system/flotillad.service`. See
[`docs/INSTALL.md`](./docs/INSTALL.md) for manual install, upgrades, v0->v1 migration,
uninstall via `deploy/uninstall.sh`, and the clean-host release smoke test (`./scripts/test-release-install.sh`).
For local development, run `go run ./cmd/flotillad` or build `bin/flotillad` directly.

- Runs as **root** — legitimately required: it manages Docker, writes nginx vhosts into
  `/etc/nginx/conf.d`, and runs `nginx -t && systemctl reload nginx`.
- Listens on **`127.0.0.1:8099`** (localhost only — the API is not publicly exposed; the
  Console/CLI call it locally or over an SSH tunnel).
- `deploy/install.sh` renders `FLOTILLA_TRUSTED_PROXIES=127.0.0.1,::1` by default so the local
  nginx gateway is trusted for `X-Forwarded-For`/`X-Real-IP` while public peers are not, writes
  `/etc/nginx/conf.d/flotilla-proxy-headers.conf` with those proxy headers, validates nginx, and
  reloads it. The API uses the rightmost-untrusted entry in `X-Forwarded-For` (falling back to
  `X-Real-IP`), so client-supplied leftmost entries cannot spoof another client or evade limits.
  If an external TLS proxy/load balancer sits in front of nginx, also add its address or CIDR to
  `FLOTILLA_TRUSTED_PROXIES` (for example `FLOTILLA_TRUSTED_PROXIES=127.0.0.1,::1,10.0.0.5`) so
  the walk skips the edge and returns the real client instead of collapsing every client onto
  the balancer address. Set `FLOTILLA_TRUSTED_PROXIES=` explicitly for direct non-proxy
  installs; when unset or empty, rate-limit keys use `RemoteAddr`, forwarded headers are
  ignored, and the installer removes the nginx header file.
- Logs are appended to `data/flotillad.log` (the shipped unit does this because some
  environments have volatile journald).
- First-run bootstrap: when no admin exists, `flotillad` prints the one-time setup token
  once on an interactive terminal, or writes it to `$FLOTILLA_ROOT/data/setup-token`
  (`0600`, state directory `0700`) when stdout is not a terminal. In service mode only the
  file path is logged, never the raw token. Retrieve it locally with
  `sudo cat $FLOTILLA_ROOT/data/setup-token`. Startup fails loudly if the token cannot be
  printed or written. The plaintext file is removed after successful setup and on startup
  when an admin already exists.
- Local maintenance subcommands: `flotillad reset-password` (password from
  `FLOTILLA_RESET_PASSWORD` or stdin) and `flotillad help`.

Or run in the foreground for debugging:

```bash
sudo FLOTILLA_LISTEN=127.0.0.1:8099 ./bin/flotillad
```

### Configuration (environment overrides — see `internal/config/config.go`)

| Env var | Default | Meaning |
|---|---|---|
| `FLOTILLA_ROOT` | `/var/lib/flotilla` | base dir; DB/key/vhosts live under it |
| `FLOTILLA_LISTEN` | `127.0.0.1:8099` | REST/SSE bind address |
| `FLOTILLA_NGINX_CONF_DIR` | `/etc/nginx/conf.d` | where vhosts are symlinked |
| `FLOTILLA_PUBLIC_SUFFIX` | `flotilla.local` | public subdomain suffix (configure for your domain) |
| `FLOTILLA_INTERNAL_SUFFIX` | `vm.internal` | platform-mode nginx `server_name` suffix |
| `FLOTILLA_INGRESS_MODE` | `generic` | `generic` (self-managed DNS) or `platform` (explicit Abacus IMDS/hostname adapter) |
| `FLOTILLA_PUBLIC_DOMAIN` | `FLOTILLA_PUBLIC_SUFFIX` or `flotilla.local` | public apex domain used for auth/CORS defaults |
| `FLOTILLA_COOKIE_DOMAIN` | unset | never sets cookie scope; a configured prior value is expired along with the derived legacy domain |
| `FLOTILLA_CONSOLE_ORIGIN` | `https://console.<public-domain>` | post-login Console handoff redirect and CORS origin |
| `FLOTILLA_CORS_ORIGINS` | apex + Console origins | comma-separated exact-origin allowlist |
| `FLOTILLA_TRUSTED_PROXIES` | unset (`deploy/install.sh`: `127.0.0.1,::1`) | comma-separated proxy IPs/CIDRs trusted for `X-Real-IP`/`X-Forwarded-For` rate-limit keys; unset/empty ignores forwarded headers and uses `RemoteAddr` |
| `FLOTILLA_LOCAL_TEST` | unset | enable local `.test` topology mode (`1`/`true`/`yes`/`on`; alias `FLOTILLA_LOCAL_TEST_MODE`) |

The admin API session cookie is always host-only to the API host (`Domain` is never set and
`FLOTILLA_COOKIE_DOMAIN` never controls cookie scope). Responses expire legacy domain-scoped
session cookies for both the prior default `.<public-domain>` and any explicit
`FLOTILLA_COOKIE_DOMAIN` value. The Console gate uses a separate host-only
`flotilla_console_session` cookie minted by the single-use `/auth/console/complete` handoff
and validated by `/auth/console/verify`; see `API.md` and `docs/V1-CONTRACT.md` for the system
route contract.

State under `FLOTILLA_ROOT/data`: `flotilla.db` (SQLite, WAL), `secret.key` (0600 master
key — **back this up; losing it makes sealed secrets unrecoverable**), `flotillad.log`.
Manual backup archives live under `FLOTILLA_ROOT/backups` (directory `0700`, `bkp_*.tar`
files `0600`).

---

## 4. Module map (where everything lives)

| Package | Responsibility |
|---|---|
| `cmd/flotillad` | `main`: load config → open store → create sealer → build DockerBackend → wire Controller → start reconcile Loop + HTTP server; graceful shutdown; `reset-password`/`help` subcommands and first-run setup-token handling |
| `internal/config` | `Config` + `Default()` + `FLOTILLA_*` env overrides |
| `internal/crypto` | Envelope encryption: `LoadOrCreateSealer(path)`, `Seal`/`Open`. AES-256-GCM, per-secret DEK wrapped by a KEK stored in `secret.key` |
| `internal/store` | `models.go` (Project/Service/Release/EnvVar/Domain/Attachment/Backup/DeployEvent/Operation/OperationEvent/IdempotencyRecord/Admin/Session/ConsoleHandoff/ConsoleSession/APIToken/OneTimeToken), `store.go` (`Store` repository interface), `sqlite.go`/`operations.go`/`backups.go`/`auth.go` (`SQLiteStore`) |
| `internal/backend` | `backend.go` (the `Backend` interface — **the K3s seam** — plus `Intent`/`ServiceState`/`ResourceStats`/`VolumeSpec`), `docker.go` (`DockerBackend`) |
| `internal/persistence` | Engine/data-path presets and normalization, deterministic volume naming, safe backup archive names/paths |
| `internal/build` | `Builder.Build()`: git clone → Dockerfile/BuildKit or Nixpacks → release-tagged image |
| `internal/router` | `ingress.go` (optional explicit platform adapter: IMDSv2 metadata, `AllocateHostname`), `nginx.go` (`NginxManager`: render, validate candidate, atomic replace, restore on reload failure) |
| `internal/reconciler` | `controller.go` (orchestration, per-service serialization, startup recovery, reconcile `Loop`), `operations.go` (persisted operation execution, cancellation, retry, failure compensation), `backups.go` (backup/restore lifecycle), `logbus.go` (build-log SSE fan-out) |
| `internal/lifecycle` | Pure lifecycle state machine: typed statuses, operation kinds, stages, failure reasons, effects, commit points, cancellation, startup recovery, and Console status projection |
| `internal/cli` / `cmd/flotilla` | `flotilla` CLI over the public v1 API: auth, projects/environments/services, actions, operations, logs/metrics, env, domains, attachments, tokens, backups, webhooks |
| `internal/certmanager` | ACME HTTP-01 issuance/renewal, DNS checks, local TLS validation, and certificate storage under `FLOTILLA_ROOT/certs` |
| `internal/persistence` | Database presets, data-path resolution, named volume naming, and backup naming |
| `console/` | Static-exported Next.js + Tailwind Console SPA (`npm run build` → `console/out/`); API/session client, service tabs, operation progress |
| `examples/dogfood/` | Dogfood static sites and `DATABASE_URL` demo service; see `docs/V1-DOGFOOD.md` |
| `internal/auth` | Argon2id password hashing, setup/reset tokens, sessions, API tokens, rate limiting |
| `internal/api` | `api.go` (routes + handlers, Go 1.22 pattern mux), `operations.go` (operation API, idempotency, operation event SSE), `backups.go` (backup creation, listing, download, deletion, and restore handlers), `auth.go` (auth/CSRF/CORS middleware and login), `login_page.go` (minimal public login form), `sse.go` (log/metric/build-log SSE), `json.go` |

---

## 5. How the core loop works

1. **Create project** → row in `projects`, a dedicated docker bridge network `flotilla_<slug>`.
2. **Create service** → row in `services` (web/database, image/git source).
3. **Set env** → sealed rows in `env_vars` (secret values AES-256-GCM encrypted).
4. **Deploy** (`Controller.Deploy`, wrapped by persisted deploy operations):
   - Create a persisted deploy Operation, then create an immutable `Release` (status `built` for image; `building`→`built` for git).
   - For git: `Builder.Build` clones, builds (Dockerfile→BuildKit else Nixpacks), tags
     `flotilla/<slug>:<releaseID>`. Build output streams to the log bus (SSE).
   - Snapshot the sealed env into the release (config immutability for rollback).
   - Set `DesiredReleaseID` and call `reconcileService` → `DockerBackend.Reconcile(intent)`.
5. **`DockerBackend.Reconcile`** (zero-downtime rolling deploy):
   - Reuse healthy existing containers matching release+confighash; create only missing
     replicas with names containing the config hash (`flotilla_<slug>_<release>_<hash>_<idx>`).
   - **Health-gate**: poll `http://<ip>:<port><healthPath>` until all new replicas healthy (60s timeout).
   - On success: atomically swap nginx upstream, then drain/remove old or surplus containers.
   - **On failure: ABORT** — remove only the partial new replicas; leave last-good containers +
     upstream serving. `Controller.Deploy` marks the release failed and clears/restores
     `DesiredReleaseID` without overwriting newer intent.
6. **Reconcile `Loop`** (every 30s): re-asserts routing/containers for every service type
   (web and database) with desired/active intent to correct drift, promotes a converged
   desired release to active, and skips services currently locked by API work.
7. **Rollback** validates the target (reject failed/pending/building or missing/unusable env
   snapshot), converges the target image+snapshot on the backend first, then atomically
   commits env vars, active/desired pointers, and release statuses. A failed reconcile leaves
   the previous release and live configuration untouched.
8. **Serialization and recovery**: controller operations and loop ticks use per-service
   locks; the loop reloads state inside the lock and uses non-blocking try-lock. On startup,
   `pending`/`building` releases are marked failed and stale failed desired pointers cleared.
   `Destroy` retains the service row when backend destruction fails.
   Commit order: rollback/scale/destroy perform backend effects before committing store state
   (with best-effort compensation on store failure); deploy persists the release and desired
   pointer before reconciling and marks/clears it on failure. Critical store errors are
   returned and logged rather than ignored.

---

## 6. The K3s seam — how to add `K3sBackend`

The reconciler **only ever calls the `backend.Backend` interface** (`internal/backend/backend.go`):

```go
type Backend interface {
    Reconcile(ctx context.Context, intent Intent) (ServiceState, error) // converge actual -> desired
    Scale(ctx context.Context, intent Intent) error                     // converge desired replicas from intent
    Logs(ctx context.Context, serviceID store.ServiceID, follow bool) (io.ReadCloser, error)
    Metrics(ctx context.Context, serviceID store.ServiceID) (ResourceStats, error)
    Rollback(ctx context.Context, serviceID store.ServiceID, releaseID store.ReleaseID) error
    Destroy(ctx context.Context, serviceID store.ServiceID) error
    RemoveNetwork(ctx context.Context, name string) error
    ArchiveVolume(ctx context.Context, spec VolumeSpec, dst io.Writer) error
    RestoreVolume(ctx context.Context, spec VolumeSpec, src io.Reader) error
    DeleteVolume(ctx context.Context, spec VolumeSpec) error
}
```

Persistence uses the same seam: `ArchiveVolume`, `RestoreVolume`, and `DeleteVolume` are part
of `Backend` rather than optional type-asserted extensions. `DockerBackend` backs them with a
pinned helper container (`alpine:3.20` digest) mounted on the service's deterministic named volume; restore
clears the volume before extracting the archive. A `K3sBackend` would map these to volume
snapshot/restore and PVC deletion operations.

To go multi-node:

1. Create `internal/backend/k3s.go` with `type K3sBackend struct { ... }` implementing the
   interface. Map the `Intent` to Kubernetes objects:
   - `Intent.Replicas` → Deployment `.spec.replicas`
   - `Intent.Image` → container image
   - `Intent.Env` → container env (from a Secret for sealed values)
   - `Intent.ContainerPort` + `Intent.HealthPath` → Service port + readiness probe
   - `Intent.Hostnames` → Ingress rules (replace nginx with the cluster gateway)
   - `Reconcile` becomes a Deployment rollout (health gate = readiness; auto-abort =
     `progressDeadlineSeconds` + rollout undo); `Rollback` = `rollout undo` to a revision.
2. In `cmd/flotillad/main.go`, choose the backend by config (e.g. `FLOTILLA_BACKEND=k3s`).
   Nothing in `reconciler`, `api`, `store`, or the intent model needs to change.
3. Routing: on K3s the cluster ingress replaces `internal/router/nginx.go`. Keep the
   hostname-allocation in `internal/router/ingress.go`; swap vhost generation for Ingress
   objects. Guard the nginx calls behind an interface if you want both backends to coexist.

The `Intent`, `ServiceState`, `ResourceStats`, and `ReplicaState` structs are deliberately
backend-neutral (ip:port upstreams, health booleans, usage numbers) so they describe either
containers or pods.

---

## 7. Swapping SQLite for Postgres (HA intent store)

The store is behind the `store.Store` interface (`internal/store/store.go`). To add Postgres:

1. Create `internal/store/postgres.go` with `type PostgresStore struct { db *sql.DB }`
   implementing every `Store` method (the SQLite schema in `sqlite.go` is the reference —
   the DDL is standard SQL; main changes are placeholder style `$1` vs `?` and
   `CreatedAt` defaults).
2. Wire selection in `main.go` (e.g. `FLOTILLA_DB_URL` present → Postgres else SQLite).
3. Keep the same `Release.EnvSnapshot` sealed-blob and `EnvVar.Sealed` columns — encryption
   is independent of the store.

All callers use the interface, so no reconciler/api changes are needed.

---

## 8. Routing, hostnames, and TLS

- **Default (`FLOTILLA_INGRESS_MODE=generic`)**: managed hostnames are
  `<service>.<env>.<project>.<FLOTILLA_PUBLIC_SUFFIX>`, allocated directly in the intent store
  with no metadata or external API calls. Route that DNS suffix to the VM yourself. nginx
  serves the actual public hostname (`server_name <host>`), sets `Host $host`, and sets
  `X-Forwarded-Proto $scheme`.
- **Explicit platform mode (`FLOTILLA_INGRESS_MODE=platform`)**: uses the Abacus IMDSv2
  metadata and `addPersonalAgentComputerHostname` adapter (`internal/router/ingress.go`) and
  maps public hostnames to `<first-label>.<FLOTILLA_INTERNAL_SUFFIX>` with
  `Host $http_x_original_host` / `X-Forwarded-Proto $http_x_forwarded_proto` for that
  platform's front proxy. Startup logs a warning and falls back to the configured public
  suffix if metadata is unavailable.
- **TLS boundary**: v1 nginx vhosts serve built-in exact-hostname TLS. `api.`/`console.` system
  routes and service domains use ACME HTTP-01 certificates renewed around 30 days before
  expiry, rendering `/.well-known/acme-challenge/`, an HTTP-to-HTTPS redirect, and the vhost
  certificate references atomically through the nginx manager. Let's Encrypt production is the
  default and an explicit directory override selects staging/non-production. ACME account and
  certificate material live under `$FLOTILLA_ROOT/certs` with restrictive permissions. Local
  `.test` hostnames use a configured CA-issued certificate/key covering the local hostnames;
  wildcard/DNS-01 certificates and external-terminator mode are deferred.
- WebSocket upgrades use the shared `deploy/flotilla-maps.conf` (`$connection_upgrade` map).
- Vhosts are rendered to `deploy/flotilla-svc-<id>.conf`, validated as a candidate with
  `nginx -t -c` before replacement, atomically replaced, symlinked into
  `/etc/nginx/conf.d/`, reloaded via `systemctl reload nginx` (fallback `nginx -s reload`),
  and restored to the previous file if validation/reload fails.

## 8.1 Env/config and release model

- Each successful deploy captures a sealed env snapshot on the release.
- Live env vars are the current configuration for restarts and loop reconciles; the
  reconciler applies live env changes on the next reconcile/restart. `PUT /env` with
  `restart:true`, `DELETE /env/{key}?restart=true`, and attach/detach trigger an immediate
  safe rolling restart.
- Rollback restores the target release's sealed snapshot into live env and commits it with
  the active/desired pointers only after the backend converges.
- Attachments are dynamic: connection-string env vars are derived at reconcile time from
  the provider's current config and are not baked into release snapshots.
- Scale-to-zero is explicitly rejected in v0 (`replicas >= 1` in controller, API validation,
  and Docker backend).

---

## 9. Verify a fresh deployment works (smoke test)

See [`API.md` §"End-to-end walkthrough"](./API.md) for the full scripted test. Minimum:

```bash
API=http://127.0.0.1:8099/api/v1
# Mint a bearer token through POST /auth/tokens after setup/login (see API.md).
TOKEN=flt_...
AUTH=(-H "Authorization: Bearer $TOKEN")
PID=$(curl -s "${AUTH[@]}" -XPOST $API/projects -d '{"name":"smoke"}' | jq -r .id)
EID=$(curl -s "${AUTH[@]}" $API/projects/$PID/environments | jq -r '.environments[0].id')
SID=$(curl -s "${AUTH[@]}" -XPOST $API/environments/$EID/services -d '{"name":"whoami","type":"web","source":"image","image":"traefik/whoami:latest","container_port":80,"health_path":"/","replicas":1}' | jq -r .id)
curl -s "${AUTH[@]}" -XPOST $API/services/$SID/deploy
H=$(curl -s "${AUTH[@]}" $API/services/$SID/domains | jq -r '.domains[0].hostname')
curl -s http://$H/     # route $H to nginx and point DNS at the platform; vhosts redirect to HTTPS
```

Release installation is handled by `deploy/install.sh` as documented in
[`docs/INSTALL.md`](./docs/INSTALL.md). Local release staging uses
`scripts/release-build.sh`; the clean-host smoke test is
`./scripts/test-release-install.sh`.

---

## 10. Known limitations & deferred work

**Deferred beyond v1.0 (absent, not faked):** multi-node scheduling / `K3sBackend`,
Longhorn storage, HA Postgres operator, Cilium mesh, preview environments, autoscaling,
scale-to-zero (rejected, not supported), RBAC/SSO/audit/teams, blue-green/canary strategies, and the Worker/Cron/Static/Function service types (only
`web` and `database`).

**Implementation notes / smaller limitations to be aware of:**

- **Git deploy is synchronous**: `POST /deploy` blocks for the whole build (can be minutes
  for a first Nixpacks build, which downloads Node/Python via nix). Fine for local callers;
  for the Console/CLI, consider making it async (return the release id immediately, stream
  `releases/{id}/buildlog`). The build already streams to the log bus, so the plumbing
  exists.
- **`start_cmd` for image sources** overrides CMD only (`sh -c <cmd>`), not ENTRYPOINT —
  images with an ENTRYPOINT ignore it (documented; `traefik/whoami` did).
- **Env list masks ALL values** (secret and non-secret) with `••••••` — deliberate, to avoid
  any plaintext leak. A detail/reveal endpoint could be added behind auth if needed.
- **Single-admin auth is required** for every `/api/v1` route except health, version, login,
  and first-run setup while no admin exists. Once an admin exists, `/setup` is no longer
  public: unauthenticated calls receive `401` and authenticated calls return `409`. Future
  webhook routes must be added explicitly to the public route list when implemented. Use the
  one-time setup token printed once on an interactive terminal or read from
  `$FLOTILLA_ROOT/data/setup-token` (mode `0600`) in non-interactive/service mode on first
  start, then a session cookie or Bearer API token. The plaintext file is removed after
  successful setup and on startup when an admin already exists. Startup fails if the token
  cannot be printed or written. The default listener still binds
  to localhost; put TLS in front before exposing it publicly.
- **Health gate timeout is 60s** — a genuinely bad deploy takes ~60s to abort.
- `nginx` reload is global; concurrent deploys to many services serialize on the reload.
- **Attachments are dynamic** rather than release-snapshotted; detach triggers a restart if
  the consumer is deployed.
- **Scale-to-zero is rejected** in v0; use `replicas >= 1`.
- **Dogfood workflow** — follow [`docs/V1-DOGFOOD.md`](./docs/V1-DOGFOOD.md), record
  evidence in [`docs/V1-RELEASE-CHECKLIST.md`](./docs/V1-RELEASE-CHECKLIST.md), and use
  `examples/dogfood/README.md` for exact build paths and attachment keys.
- **Docker integration tests** are gated by `FLOTILLA_DOCKER_TESTS=1` and skip cleanly when
  Docker is unavailable.

---

## 11. Operational cheatsheet

```bash
# status / logs
systemctl status flotillad
tail -f "$FLOTILLA_ROOT"/data/flotillad.log   # default root: /var/lib/flotilla

# rebuild + restart after code changes
cd /path/to/flotilla && export PATH=$PATH:/usr/local/go/bin
go build -o bin/flotillad ./cmd/flotillad && sudo systemctl restart flotillad

# inspect state
sqlite3 data/flotilla.db '.tables'
docker ps --format '{{.Names}}\t{{.Image}}\t{{.Status}}' | grep flotilla_
ls /etc/nginx/conf.d/ | grep flotilla

# tear down a service's containers by hand (normally use DELETE /services/{id})
docker ps -q --filter name=flotilla_<slug>_ | xargs -r docker rm -f
```
