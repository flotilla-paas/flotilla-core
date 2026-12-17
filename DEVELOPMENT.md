# Flotilla v0 — Development & Continuation Guide

This is the complete guide to building, running, operating, and **extending** Flotilla v0 on
a fresh machine. Read [`README.md`](./README.md) for the overview and [`API.md`](./API.md)
for the HTTP contract.

---

## 1. Prerequisites

| Tool | Version used | Notes |
|---|---|---|
| Go | 1.23.4 | pure-Go SQLite (`modernc.org/sqlite`) — **no cgo required** |
| Docker Engine | 24+ (tested 29.x) | the user running `flotillad` must access the Docker socket |
| nginx | 1.18+ (tested 1.31) | the VM's gateway on port 80 |
| git | any | used by the git-source builder |
| Nixpacks | 1.41.0 | `curl -fsSL https://nixpacks.com/install.sh \| sudo bash` — zero-config builds |

Install Go and Nixpacks on a new machine:

```bash
# Go
curl -fsSL https://go.dev/dl/go1.23.4.linux-amd64.tar.gz | sudo tar -C /usr/local -xz
echo 'export PATH=$PATH:/usr/local/go/bin' | sudo tee /etc/profile.d/go.sh
export PATH=$PATH:/usr/local/go/bin
# Nixpacks
curl -fsSL https://nixpacks.com/install.sh | sudo bash
```

---

## 2. Build

```bash
export PATH=$PATH:/usr/local/go/bin
cd /path/to/flotilla                        # or wherever you cloned the repo
go build -o bin/flotillad ./cmd/flotillad    # ~19MB static binary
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

## 3. Run (systemd, the supported way)

The unit lives in the project (`deploy/flotillad.service`) and is symlinked into
`/etc/systemd/system/`.

```bash
sudo ln -sf "$(pwd)/deploy/flotillad.service" /etc/systemd/system/flotillad.service
sudo systemctl daemon-reload
sudo systemctl enable --now flotillad
systemctl status flotillad
curl -s http://127.0.0.1:8099/api/v0/health
```

- Runs as **root** — legitimately required: it manages Docker, writes nginx vhosts into
  `/etc/nginx/conf.d`, and runs `nginx -t && systemctl reload nginx`.
- Listens on **`127.0.0.1:8099`** (localhost only — the API is not publicly exposed; the
  Console/CLI call it locally or over an SSH tunnel).
- Logs are appended to `data/flotillad.log` (the shipped unit does this because some
  environments have volatile journald).

Or run in the foreground for debugging:

```bash
sudo FLOTILLA_LISTEN=127.0.0.1:8099 ./bin/flotillad
```

### Configuration (environment overrides — see `internal/config/config.go`)

| Env var | Default | Meaning |
|---|---|---|
| `FLOTILLA_ROOT` | `/home/ubuntu/flotilla` | base dir; DB/key/vhosts live under it |
| `FLOTILLA_LISTEN` | `127.0.0.1:8080` | REST/SSE bind address (unit sets `:8099`) |
| `FLOTILLA_NGINX_CONF_DIR` | `/etc/nginx/conf.d` | where vhosts are symlinked |
| `FLOTILLA_PUBLIC_SUFFIX` | `abacusai.cloud` | public subdomain suffix |
| `FLOTILLA_INTERNAL_SUFFIX` | `vm.internal` | nginx `server_name` suffix (native host convention) |

State under `FLOTILLA_ROOT/data`: `flotilla.db` (SQLite, WAL), `secret.key` (0600 master
key — **back this up; losing it makes sealed secrets unrecoverable**), `flotillad.log`.

---

## 4. Module map (where everything lives)

| Package | Responsibility |
|---|---|
| `cmd/flotillad` | `main`: load config → open store → create sealer → build DockerBackend → wire Controller → start reconcile Loop + HTTP server; graceful shutdown |
| `internal/config` | `Config` + `Default()` + `FLOTILLA_*` env overrides |
| `internal/crypto` | Envelope encryption: `LoadOrCreateSealer(path)`, `Seal`/`Open`. AES-256-GCM, per-secret DEK wrapped by a KEK stored in `secret.key` |
| `internal/store` | `models.go` (Project/Service/Release/EnvVar/Domain/Attachment/DeployEvent), `store.go` (`Store` repository interface), `sqlite.go` (`SQLiteStore`) |
| `internal/backend` | `backend.go` (the `Backend` interface — **the K3s seam** — plus `Intent`/`ServiceState`/`ResourceStats`), `docker.go` (`DockerBackend`) |
| `internal/build` | `Builder.Build()`: git clone → Dockerfile/BuildKit or Nixpacks → release-tagged image |
| `internal/router` | `ingress.go` (IMDSv2 metadata, `AllocateHostname` via `addPersonalAgentComputerHostname`), `nginx.go` (`NginxManager`: vhost gen, symlink, `nginx -t` + reload) |
| `internal/reconciler` | `controller.go` (orchestration + reconcile `Loop`), `logbus.go` (build-log SSE fan-out) |
| `internal/api` | `api.go` (routes + handlers, Go 1.22 pattern mux), `sse.go` (log/metric/build-log SSE), `json.go` |

---

## 5. How the core loop works

1. **Create project** → row in `projects`, a dedicated docker bridge network `flotilla_<slug>`.
2. **Create service** → row in `services` (web/database, image/git source).
3. **Set env** → sealed rows in `env_vars` (secret values AES-256-GCM encrypted).
4. **Deploy** (`Controller.Deploy`):
   - Create an immutable `Release` (status `built` for image; `building`→`built` for git).
   - For git: `Builder.Build` clones, builds (Dockerfile→BuildKit else Nixpacks), tags
     `flotilla/<slug>:<releaseID>`. Build output streams to the log bus (SSE).
   - Snapshot the sealed env into the release (config immutability for rollback).
   - Set `DesiredReleaseID` and call `reconcileService` → `DockerBackend.Reconcile(intent)`.
5. **`DockerBackend.Reconcile`** (zero-downtime rolling deploy):
   - Start the new release's N containers on the project network (restart policy
     `unless-stopped`, labels carrying service/release/port/health/hostnames/confighash).
   - **Health-gate**: poll `http://<ip>:<port><healthPath>` until all healthy (60s timeout).
   - On success: atomically swap the nginx upstream to the new containers, drain + remove old.
   - **On failure: ABORT** — leave the last-good containers + upstream serving, record a
     failed deploy event. (`Controller.Deploy` then marks the release failed and resets
     `DesiredReleaseID` back to the active release, or clears it when the service has no
     active release, so the self-heal loop doesn't retry the broken one.)
6. **Reconcile `Loop`** (every 30s): re-asserts routing/containers for every web service to
   correct drift (e.g. a container IP changed, nginx config lost after an image update), and
   promotes a successfully-converged desired release to active (finalizes an interrupted
   deploy). This is the self-heal path.
7. **Rollback** re-points `DesiredReleaseID` at a prior release's already-built image and
   restores that release's env snapshot — same choreography, seconds, zero downtime.

---

## 6. The K3s seam — how to add `K3sBackend`

The reconciler **only ever calls the `backend.Backend` interface** (`internal/backend/backend.go`):

```go
type Backend interface {
    Reconcile(ctx, intent Intent) (ServiceState, error) // converge actual -> desired
    Scale(ctx, serviceID string, replicas int) error
    Logs(ctx, serviceID string, follow bool) (io.ReadCloser, error)
    Metrics(ctx, serviceID string) (ResourceStats, error)
    Rollback(ctx, serviceID, releaseID string) error
    Destroy(ctx, serviceID string) error
}
```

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

## 8. Routing & hostnames (this VM's conventions)

- A native hostname `<sub>.<public-suffix>` (e.g. `svc-proj-xxx.example.com`) is allocated
  via the platform hostname API (see `internal/router/ingress.go`; uses IMDSv2 to read
  `personal_agent_computer_id`, `api_base_url`, apiKey). Outside the originating platform
  this allocation is unavailable and hostnames fall back to
  `<sub>.<FLOTILLA_PUBLIC_SUFFIX>`, which you must route yourself.
- nginx `server_name` is the first label + `.vm.internal` (native) — the vhost sets
  `Host` from `X-Original-Host` and forwards `X-Forwarded-Proto`. Custom domains use the full
  name and `$host`.
- WebSocket upgrades use the shared `deploy/flotilla-maps.conf` (`$connection_upgrade` map).
- Vhosts are written to `deploy/flotilla-svc-<id>.conf` and symlinked into
  `/etc/nginx/conf.d/`, validated with `nginx -t`, then `systemctl reload nginx`.

---

## 9. Verify a fresh deployment works (smoke test)

See [`API.md` §"End-to-end walkthrough"](./API.md) for the full scripted test. Minimum:

```bash
API=http://127.0.0.1:8099/api/v0
PID=$(curl -s -XPOST $API/projects -d '{"name":"smoke"}' | jq -r .id)
SID=$(curl -s -XPOST $API/projects/$PID/services -d '{"name":"whoami","type":"web","source":"image","image":"traefik/whoami:latest","container_port":80,"health_path":"/","replicas":1}' | jq -r .id)
curl -s -XPOST $API/services/$SID/deploy
H=$(curl -s $API/services/$SID/domains | jq -r '.domains[0].hostname')
curl -sI https://$H/     # expect HTTP/2 200
```

Also install from scratch with `deploy/install.sh` (idempotent): builds the binary, installs
Nixpacks if missing, symlinks the unit + maps config, enables the service.

---

## 10. Known limitations & deferred work

**Deferred by the v0 contract (absent, not faked):** multi-node scheduling / `K3sBackend`,
Longhorn storage, HA Postgres operator, Cilium mesh, preview environments, autoscaling,
scale-to-zero, RBAC/SSO/audit/teams, the Console (web UI), the CLI, blue-green/canary
strategies, and the Worker/Cron/Static/Function service types (only `web` and `database`).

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
- **API has no authentication** — it binds to localhost only. Before exposing it (or putting
  the Console in front over the network), add auth (token/session) and do not bind publicly.
- **Health gate timeout is 60s** — a genuinely bad deploy takes ~60s to abort.
- `nginx` reload is global; concurrent deploys to many services serialize on the reload.

---

## 11. Operational cheatsheet

```bash
# status / logs
systemctl status flotillad
tail -f "$FLOTILLA_ROOT"/data/flotillad.log   # default root: /home/ubuntu/flotilla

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
