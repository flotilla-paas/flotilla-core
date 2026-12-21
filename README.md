# Flotilla v1.0

**A single-VM PaaS control plane that delivers a Heroku-like experience, built with a
swappable execution backend so the multi-node Kubernetes (K3s) backend can slot in later
without touching the API, intent model, Console, or CLI.**

This repository is the **v1.0 control plane**: a self-hostable platform with a
public `/api/v1`, `flotilla` CLI, static-exported Console, persisted async
operations, single-admin auth, signed webhooks, domains/ACME TLS, and persistent
database volumes with backups. It is exercised through automated tests and the
live HTTP API against real Docker containers.

> **Routing and TLS:** the default `generic` ingress mode allocates
> `<service>.<env>.<project>.<FLOTILLA_PUBLIC_SUFFIX>` hostnames that you route yourself and
> serves the actual public hostname with nginx. The platform-specific Abacus adapter is opt-in
> with `FLOTILLA_INGRESS_MODE=platform`. v1 nginx vhosts support built-in exact-hostname ACME
> HTTP-01 certificates with HTTP-to-HTTPS redirects, plus a local CA certificate mode for
> `.test` hostnames. Wildcard/DNS-01 certificates and external-terminator mode are deferred.
> The architecture contract is in [`docs/ARCHITECTURE-v1.md`](./docs/ARCHITECTURE-v1.md),
> [`docs/ARCHITECTURE-v0.md`](./docs/ARCHITECTURE-v0.md), and
> [`docs/V1-CONTRACT.md`](./docs/V1-CONTRACT.md). The local dogfood procedure is in
> [`docs/V1-DOGFOOD.md`](./docs/V1-DOGFOOD.md).

> **New here / continuing development on another machine?** Read
> **[`DEVELOPMENT.md`](./DEVELOPMENT.md)** — it is the complete build/run/extend guide,
> including how to add the `K3sBackend` and swap SQLite for Postgres. The full HTTP
> contract is in **[`API.md`](./API.md)**.

---

## Roadmap (high level)

Flotilla is currently at the shipped v0 single-VM control plane. The next phases
are loose and not date commitments; details live in
[`ROADMAP.md`](./ROADMAP.md), [`ROADMAP-v1.md`](./ROADMAP-v1.md), and
[`docs/V1-CONTRACT.md`](./docs/V1-CONTRACT.md).

| Phase | Headline |
|---|---|
| **v0.0.0 (shipped)** | Single-VM control plane API with Docker backend, releases, rolling deploys, secrets, and ingress. |
| **v1.0 (self-host release)** | Console + CLI, single-admin auth, async operations, push-to-deploy, domains/ACME TLS, persistent volumes/backups, and a self-host `v1.0.0` release. Internal dogfood on one VM; see [`docs/V1-RELEASE-CHECKLIST.md`](./docs/V1-RELEASE-CHECKLIST.md). |
| **v1.1 (RC: `v1.1.0-rc.3`)** | Multi-VM execution: one control plane with outbound mTLS worker agents, automatic placement with optional explicit `node_id`, one-line enrollment, node registry/access hints, and the Console Nodes view. See [`docs/V1.1-MULTI-VM.md`](./docs/V1.1-MULTI-VM.md) and [`docs/V1.1-RELEASE-CHECKLIST.md`](./docs/V1.1-RELEASE-CHECKLIST.md). First personal deployment target on Proxmox. |
| **Later** | Commercial launch; portable fleet state, richer observability, additional service types, and incremental subsystem statechart refactors. |

## Quickstart

Run every suite through the same containerized harness locally and in CI:

```bash
./scripts/test-harness.sh verify       # Go, backend, shell, opinion checks
./scripts/test-harness.sh console      # locked npm ci, lint, typecheck, tests, static build
./scripts/test-harness.sh integration  # real Docker integration suite
./scripts/test-harness.sh release      # release installer smoke
./scripts/test-harness.sh dogfood      # real Docker + nginx + TLS end-to-end stack
```

The harness uses Docker or rootless Podman and the same `harness/Dockerfile`
environment locally and remotely. See [`docs/TESTING.md`](./docs/TESTING.md).
The underlying scripts (`./verify.sh`, `./verify-console.sh`,
`./verify-integration.sh`) remain available for direct use on a machine that
already has the required tools.

- **API:** [`API.md`](./API.md) — `/api/v1` REST and SSE, auth, operations,
  releases, env, domains, attachments, backups, webhooks, logs, and metrics.
- **CLI:** build `go build -o bin/flotilla ./cmd/flotilla`, then
  `flotilla auth login --api-url https://api.<domain> --ca-file <pem>`.
- **Console:** static Next.js + Tailwind app in [`console/`](./console/);
  `npm ci && npm run build` emits `console/out/`, configurable with
  `NEXT_PUBLIC_API_URL` (defaults to `api.<current-console-domain>`).
- **Dogfood:** [`docs/V1-DOGFOOD.md`](./docs/V1-DOGFOOD.md),
  [`examples/dogfood/`](./examples/dogfood/), and
  [`docs/V1-RELEASE-CHECKLIST.md`](./docs/V1-RELEASE-CHECKLIST.md).
- **Runbooks:** [`docs/RUNBOOKS.md`](./docs/RUNBOOKS.md) — setup-family and
  operator runbook catalog, with v1.0 fit and gap labels.
- **Future network model:** [`docs/future/0006-environment-overlay-network.md`](./docs/future/0006-environment-overlay-network.md)
  — overlay/mesh/edge networking planning note.
- **Node ingress/firewall boundary:** [`docs/future/0007-node-ingress-and-firewall-policy.md`](./docs/future/0007-node-ingress-and-firewall-policy.md)
  — optional node ingress profile and firewall-layer ownership note.
- **Release notes:** [`docs/release-notes-v1.0.0.md`](./docs/release-notes-v1.0.0.md).

---

---

## What it does

Flotilla turns a single Linux VM with Docker + nginx into a mini platform-as-a-service:

- Create a **project** (an isolated namespace with its own Docker bridge network).
- Add a **web service** from either a prebuilt **image** or a **git repo** (Dockerfile build,
  or zero-config **Nixpacks** build for Node/Python/Go/… when there is no Dockerfile).
- Get an automatic **`<service>.<env>.<project>.<your-domain>` URL** within seconds
  (with built-in exact-hostname ACME TLS or local `.test` CA TLS; see the ingress note above).
- **Scale** to N replicas, load-balanced across containers by nginx.
- **Zero-downtime rolling deploys** with a health gate that **auto-aborts to the last-good
  release** if the new one is unhealthy.
- **Immutable releases** and **transactional rollback** that reconciles the target snapshot
  first, then atomically restores env and active/desired pointers.
- **Env vars / secrets**, encrypted at rest; changes are applied on reconcile or trigger an
  immediate safe rolling restart with `restart:true`; values are never returned in list
  responses or written to logs.
- **Attach** one service to another (e.g. a database) to auto-populate a connection-string
  env var; services reach each other by name over the project network.
- **Self-heal**: a crashed/killed container is brought back automatically across web and
  database services.
- **Serialized operations** per service across API calls and reconciler ticks, with startup
  recovery for interrupted builds.
- **Live logs** (SSE, aggregated across replicas) and **CPU/memory metrics** (SSE + REST).

The control plane is a **single Go binary** running as a **systemd service**, with its
SQLite intent store and encryption key kept under `$FLOTILLA_ROOT/data`
(default `/var/lib/flotilla`, configurable via `FLOTILLA_ROOT`).

---

## Architecture at a glance

```
          REST + SSE  (/api/v1, 127.0.0.1:8099)
                    │
          ┌─────────▼───────────────────────────────────┐
          │  Control plane (single Go binary, systemd)   │
          │                                              │
          │  api ──► reconciler/Controller ──► Backend   │  ← the K3s seam
          │            │          │             (iface)  │
          │   intent store      router          │        │
          │   (SQLite, repo     (nginx +        │        │
          │    interface)        ingress adapter)▼       │
          │                               DockerBackend  │
          └──────────────────────────────────┬──────────┘
                                              │ Docker Engine API
                    ┌─────────────────────────▼─────────────────────┐
                    │  per-project bridge network                    │
                    │  flotilla_<svc>_<release>_<hash>_<idx>         │
                    └────────────────────────────────────────────────┘
                                              ▲
             nginx (:80/:443) ──upstream──────┘   Flotilla manages exact-hostname
             *.<your-domain> vhosts              ACME/local CA TLS and redirects
```

- **Intent store** (desired state) is SQLite behind a `store.Store` repository interface, so
  Postgres can replace it for HA.
- **Reconciler** converges actual state → desired intent and only ever talks to the
  `backend.Backend` interface — the single seam the future `K3sBackend` plugs into, including
  persistent volume archive/restore/delete operations.
- **DockerBackend** is the v0 implementation: replicas as containers on a per-project bridge
  network; nginx upstream load-balances; rolling deploy with a health gate.
- **Router** allocates `<service>.<env>.<project>.<public-suffix>` hostnames, renders system
  routes (`api.`/`console.`), and atomically validates, replaces, and reloads nginx vhosts
  (restoring the previous config on reload failure).

See [`DEVELOPMENT.md`](./DEVELOPMENT.md) for the full module map and the exact `Backend`
interface contract.

---

## Quickstart

Install a pinned release (requires Docker Engine already installed; see
[`docs/INSTALL.md`](./docs/INSTALL.md) for manual install, upgrade, v0->v1
migration, and the installed `deploy/uninstall.sh`):

```bash
curl -fsSL https://raw.githubusercontent.com/flotilla-paas/flotilla-core/v1.0.0/deploy/install.sh | sh
curl -s http://127.0.0.1:8099/api/v1/health
```

For local development, build and run from source instead of the release
installer:

```bash
export PATH=$PATH:/usr/local/go/bin
go build -o bin/flotillad ./cmd/flotillad
go build -o bin/flotilla ./cmd/flotilla
go run ./cmd/flotillad
```

Deploy a public image and get a routable hostname:

```bash
# Cookie auth uses a host-only API-host session cookie over HTTPS (local `.test` uses a local CA).
API=https://api.flotilla.test/api/v1
# First run only: use the setup token printed once on an interactive terminal, or in
# non-interactive/service mode read it locally from $FLOTILLA_ROOT/data/setup-token (0600).
# Service mode logs only the path, never the raw token; the file is removed after setup.
sudo cat /var/lib/flotilla/data/setup-token
# Then log in and mint an API token.
# Local maintenance: `flotillad help` lists subcommands; reset the admin password via FLOTILLA_RESET_PASSWORD or stdin.
# Set Origin to the configured Console origin (default shown).
curl -s -XPOST $API/setup -d '{"token":"stp_...","password":"change-me"}'
COOKIES=$(mktemp)
curl -s -c "$COOKIES" -XPOST $API/auth/login -d '{"password":"change-me"}'
CSRF=$(curl -s -b "$COOKIES" $API/auth/session | jq -r .csrf_token)
TOKEN=$(curl -s -b "$COOKIES" -H "Origin: https://console.flotilla.local" -H "X-CSRF-Token: $CSRF" \
  -XPOST $API/auth/tokens -d '{"name":"quickstart"}' | jq -r .token)
AUTH=(-H "Authorization: Bearer $TOKEN")

PID=$(curl -s "${AUTH[@]}" -XPOST $API/projects -d '{"name":"demo"}' | jq -r .id)
EID=$(curl -s "${AUTH[@]}" $API/projects/$PID/environments | jq -r '.environments[0].id')
SID=$(curl -s "${AUTH[@]}" -XPOST $API/environments/$EID/services \
  -d '{"name":"whoami","type":"web","source":"image","image":"traefik/whoami:latest","container_port":80,"health_path":"/","replicas":1}' | jq -r .id)
curl -s "${AUTH[@]}" -XPOST $API/services/$SID/deploy
curl -s "${AUTH[@]}" $API/services/$SID/domains        # -> hostname; route it to nginx and point DNS at the platform
```

The release installer downloads checksum-verified Linux amd64/arm64 archives and renders
`deploy/flotillad.service` from the configured prefix, `FLOTILLA_ROOT`, and `FLOTILLA_LISTEN`.

Full curl walkthrough (git/Nixpacks build, scale, env, rollback, attach) is in
[`API.md`](./API.md).

---

## What works (verified end-to-end on the live API)

| Capability | Status | How it was verified |
|---|---|---|
| Project / service / release CRUD | ✅ | REST calls, SQLite persistence |
| Deploy from prebuilt image | ✅ | `traefik/whoami` live through nginx; built-in TLS |
| Deploy from git repo — Dockerfile | ✅ | BuildKit path in builder (Dockerfile detected) |
| Deploy from git repo — **Nixpacks (no Dockerfile)** | ✅ | Node app built via Nixpacks, served through nginx |
| Auto subdomain + generic nginx routing | ✅ | actual public hostname routed via nginx |
| Scale to N + nginx load-balancing | ✅ | 3 replicas, 9 requests split across 3 backends |
| Zero-downtime rolling deploy | ✅ | upstream swapped atomically, old drained |
| Health gate + auto-abort to last-good | ✅ | bad port → health fails → aborts, last-good kept |
| Immutable releases + transactional rollback (code **and** config) | ✅ | target converged first, then env snapshot + pointers committed atomically |
| Env vars / secrets, masked in list responses | ✅ | values show `••••••`; change → rolling restart |
| `.env` import | ✅ | bulk import endpoint |
| Attach/detach → dynamic connection-string injection | ✅ | `REDIS_URL` injected; detach restarts; reachable by slug (`+PONG`) |
| Self-heal (restart policy + reconcile, all service types) | ✅ | `docker kill` → replica recreated by reconcile loop |
| Serialized per-service operations + recovery | ✅ | locks span API/reconciler; interrupted building/pending releases fail on startup |
| Atomic nginx vhost updates | ✅ | validate candidate, atomic replace, restore previous on reload failure |
| Live logs (SSE, multi-replica) | ✅ | streamed app stdout |
| CPU/mem metrics (REST + SSE) | ✅ | `docker stats` one-shot + 2s stream |
| Secrets encrypted at rest (envelope AES-256-GCM) | ✅ | key file `0600`, never logged/returned |
| Runs as systemd unit, survives restarts | ✅ | `systemctl enable --now`, persistent log |

## What is explicitly deferred (NOT faked — simply absent)

Per the architecture contract, these are out of scope for v0. The interfaces anticipate
them; nothing pretends they exist:

- Multi-node scheduling / the `K3sBackend` (the `Backend` interface is the seam for it)
- Cross-host overlay/mesh networking and edge-device agents; see
  [`docs/future/0006-environment-overlay-network.md`](./docs/future/0006-environment-overlay-network.md)
- Longhorn distributed storage, HA Postgres operator, Cilium service mesh
- Generic persistent volumes for non-database services, object storage
- Non-HTTP ingress (raw TCP/UDP protocols, cameras, game servers)
- Preview environments, autoscaling (HPA/KEDA), scale-to-zero (rejected, not supported)
- RBAC / SSO / audit log / teams
- The **Console** (web UI) and **CLI** — next subtasks; the API is built to serve them
- Blue-green / canary deploy strategies (only rolling is implemented)
- Worker / Cron / Static / Function service types (only `web` and `database` in v0)

See [`DEVELOPMENT.md` §"Known limitations & deferred work"](./DEVELOPMENT.md) for details
and the intended path to each.

---

## Repository layout

```
flotilla-core/
├── cmd/flotillad/        # main: wires config, store, backend, reconciler, API; graceful shutdown
├── internal/
│   ├── config/           # Config + env overrides (FLOTILLA_*)
│   ├── crypto/           # envelope encryption (AES-256-GCM, per-secret DEK wrapped by KEK)
│   ├── store/            # models, Store repository interface, SQLiteStore
│   ├── backend/          # Backend interface + DockerBackend (the K3s seam)
│   ├── build/            # git clone → Dockerfile/BuildKit or Nixpacks → release-tagged image
│   ├── router/           # ingress (hostname allocation) + nginx vhost manager
│   ├── reconciler/       # Controller (orchestration) + reconcile Loop + log bus
│   ├── lifecycle/        # pure service lifecycle state machine + status projection
│   └── api/              # REST + SSE HTTP surface (/api/v1)
├── deploy/               # install.sh, flotillad.service, shared nginx map
│                         # (generated per-service vhosts land under $FLOTILLA_ROOT/deploy)
├── data/                 # SQLite DB, secret.key (0600), flotillad.log   (runtime, git-ignored)
├── docs/
│   ├── ARCHITECTURE-v0.md # architecture contract for v0 (K3s seam, deferred items)
│   └── future/            # numbered future idea notes
├── ROADMAP.md            # general direction and version links
├── ROADMAP-v0.md         # v0 completion workstreams
├── ROADMAP-v1.md         # v1 planning direction
├── README.md             # this file
├── DEVELOPMENT.md        # full build/run/extend guide — start here to continue dev
├── API.md                # complete REST + SSE reference with curl examples
└── testrepo/             # small Node demo app used to verify Nixpacks builds
```

## License

Apache License 2.0. See [`LICENSE`](./LICENSE).
