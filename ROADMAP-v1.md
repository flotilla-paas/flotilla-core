# v1 Roadmap — Self-hosted operator experience and fleet

Status: v1.0 scope and implementation contract settled in
[`docs/V1-CONTRACT.md`](./docs/V1-CONTRACT.md); v1.x candidates tracked below.
This is the concrete "how" for [`ROADMAP.md`](./ROADMAP.md); it depends on
v0.0.0.

## Goal

Keep the v0 intent model, API, and service semantics stable while making
Flotilla dogfoodable end to end: a first-class Console and CLI on top of the
same API, explicit lifecycle coordination for asynchronous work, and the
platform boundaries needed to host Flotilla's own website and supporting
infrastructure.

## Guideposts

- Keep the original product principles: the Service is the unit of thought;
  Kubernetes stays an implementation detail and never appears as default UI
  vocabulary; opinionated defaults with explicit escape hatches; UI-first,
  never UI-only; exact prior-state rollback; secrets never leak; portable,
  self-hostable intent.
- Everything the Console can do goes through the public API; no Console-only
  backend paths.
- Model the future fleet, environments, and service types without exposing
  unavailable controls.

## v1.0 — dogfood release

Flotilla runs its own public web presence and Console on Flotilla itself,
operated through the Console and CLI.

### 1. Operator experience

- **Console MVP** (Next.js + Tailwind, dark, fast, keyboard-driven):
  - Authentication and first-run bootstrap: single admin account plus API
    tokens; HttpOnly secure session for Console; login entry point on the
    public site; unauthenticated Console hostname does not render a 404 page
    or application shell.
  - Core screens: project overview; environment switcher; service overview;
    releases/deploy timeline with live build progress, cancellation, and
    one-click rollback; logs; metrics; env/secrets; domains/TLS states;
    attachments; settings/destroy.
  - Core information at a glance: live/deploying/rolling back/restarting/
    degraded/failed/destroying states, active vs desired release, healthy vs
    desired replicas, public URL and certificate state, recent events, and
    pending config restarts.
  - Complete empty/loading/error/offline-reconnect states; deep-linkable URLs.
- **CLI (`flotilla`)** over the same API: token login/config, deploy, logs -f,
  ps, scale, rollback, env, open; async operation waiting and cancellation.
- **Push-to-deploy**: generic git webhook with HMAC secret and branch filter
  for v1.0, with GitHub/GitLab documented; a GitHub App/connect-repo flow can
  follow.
- **Async operations and observability**:
  - Persisted operations for build/deploy/restart/rollback/scale/destroy with
    progress, cancellation, failure reason, and resumable event streams.
  - Live logs plus bounded local log retention/search; current metrics plus
    short retention windows for charts. Full log/metrics aggregation is a
    v1.x migration.
- **Console/API origin topology**:
  - Public site (apex/www) carries the Login entry point.
  - Console hostname is gated on a valid admin session; unauthenticated
    requests receive no application response (e.g. nginx 444 via auth_request)
    rather than a 404. This is concealment/UX, not the security boundary:
    authentication is enforced independently on every API/token/webhook route.
  - Console and API share the same backing API; local development uses
    `/etc/hosts`-mapped reserved names (e.g. `.test`) until a production domain
    is selected.
  - Production subdomain layout (domain TBD): apex/www marketing,
    `docs.<domain>`, `console.<domain>`, `api.<domain>`, `status.<domain>`.

### 2. Explicit lifecycle state machine

- Replace scattered release/status transitions with an explicit model for
  deploy/build, config change/restart, scale, rollback, cancel, destroy, and
  retries, covering both service/release intent and backend rollout phases.
- Start with a pure Go transition function
  `(persisted state, event) -> (next state, effects)` as described in
  [`docs/future/0001-statechart-service-lifecycle.md`](./docs/future/0001-statechart-service-lifecycle.md).
- Persisted intent remains authoritative; external effects are idempotent and
  safe to retry; startup recovery reconstructs/reconciles interrupted work.
- Console and CLI operation views are projections of this persisted state.

### 3. Platform boundaries

- **Environments from day one**: model `Project → Environment → Service`.
  Production is auto-created; releases, env/secrets, domains, attachments,
  replicas, and operations are environment-scoped. v1.0 may expose one
  environment while keeping the schema, API, and URL structure ready for
  staging/preview environments.
- **Custom domains and automatic TLS** (ACME or a clearly documented edge
  arrangement) with DNS verification, certificate issuance/renewal states, and
  HTTP→HTTPS redirect.
- **Persistent volumes for database services** with basic backup/restore;
  v0's ephemeral database containers are not suitable for supporting data.
- **Single admin auth + API tokens**, bootstrap flow, session management,
  CSRF/CORS policy, webhook signatures, and safe secret handling.
- **Dogfood deployment**: Flotilla marketing site, docs, Console, and needed
  supporting services run on Flotilla, with a verified deploy/build-log/
  rollback/domain/TLS/env/attach/destroy loop. Local hosts file until domain
  selected.

### v1.0 out of scope

Teams/RBAC/SSO/audit enterprise controls, billing/usage metering, marketplace,
autoscaling, preview environments, HA databases, object storage, multi-region
routing, alerting, full traces, multi-node K3s execution, cross-host
overlay/mesh networking, edge-device management, and non-HTTP protocol
ingress.

### Release path

1. **Internal dogfood pass**: local `.test` stack and the full verification and
   dogfood checklist from [`docs/V1-CONTRACT.md`](./docs/V1-CONTRACT.md).
   Engineering verification on a development machine; no external promise.
2. **v1.0.0 self-host release**: after `v1.0.0-rc.1`, publish a tagged GitHub
   release with Linux `amd64`/`arm64` binaries, checksums, a pinned
   `curl | sh` installer, Console OCI image plus static assets,
   upgrade/uninstall docs, and a clean-host install smoke test. Intended for
   personal use and early self-hosters; production TLD and commercial launch
   are not required. Personal daily-use dogfooding is expected to begin with
   the v1.1 multi-VM release on a Proxmox host plus a few VMs.
3. **Commercial launch**: separate later gate covering production TLD, expanded
   marketing site (pricing/trust/legal/changelog), real public DNS + Let's
   Encrypt issuance + live GitHub webhook delivery, and support/announcement
   planning. Not required to tag `v1.0.0`.

## v1.x — fleet and platform expansion

Candidates, ordered after v1.0 unless pulled forward:

- **Containerized control-plane launch (target v1.2)**: run Flotilla itself as
  a pinned Docker image/Compose service with a persistent state volume,
  documented Docker-socket/provider access, router/port placement, and TLS
  modes. Keep one shared configuration path with the host installer. See
  [`docs/future/0008-containerized-control-plane-launch.md`](./docs/future/0008-containerized-control-plane-launch.md).
- **Runbook catalog and recipes**: expand [`docs/RUNBOOKS.md`](./docs/RUNBOOKS.md)
  from catalog into executable harness recipes for baseline setups (website,
  web+DB, git monorepo, staging/production, operator install/upgrade/restore),
  then expected-gap setups (forum, edge ingestion, game control plane, home
  cloud, Vercel-style previews). Each failing recipe becomes evidence for a
  platform gap rather than an undocumented workaround.
- **Environment overlay network and edge connectivity**: design spike for a
  network-provider abstraction, private-only service routes, stable internal
  service DNS, host/gateway subnet routers, device enrollment, and optional
  external overlay integration. Start with external overlay support; do not
  build a CNI/service mesh or per-container agents. See
  [`docs/future/0006-environment-overlay-network.md`](./docs/future/0006-environment-overlay-network.md).
- **Node ingress and firewall policy boundary**: clarify that cloud perimeter
  firewalls, host firewall/node ingress profiles, overlay packet filtering, and
  privileged-access audit are separate layers. Start with preflight checks and
  recommended node rules; consider an optional node ingress/bootstrap profile
  at install/join. See
  [`docs/future/0007-node-ingress-and-firewall-policy.md`](./docs/future/0007-node-ingress-and-firewall-policy.md).
- **Multi-VM execution (v1.1)**: single control plane plus outbound-connecting
  worker agents driving local Docker on registered VMs; automatic placement by
  default with optional explicit node placement, single-VM remains the default;
  no HA control plane, live stateful migration, or bundled overlay networking.
  Enrollment stays one-line simple (curl or apt package, then
  `flotilla-agent enroll <enrollment-key>`). Includes node listing/inventory
  and copyable non-secret connection hints/`flotilla ssh <node>` convenience;
  no stored SSH keys or browser terminal. First personal deployment target is
  a Proxmox host plus a few VMs. See
  [`docs/future/0004-multi-vm-execution.md`](./docs/future/0004-multi-vm-execution.md).
  `K3sBackend` remains a later backend option behind the same seam. Control-plane
  succession is deferred; see `0009`.
- **Control-plane succession / regicide (future HA)**: pre-elect N standby
  control-plane candidates so one can take over when the active node dies;
  requires replicated state, fencing/terms, stable endpoint, and operation
  recovery. Not v1.1. See
  [`docs/future/0009-control-plane-succession-regicide.md`](./docs/future/0009-control-plane-succession-regicide.md).
- **Subsystem-by-subsystem statechart refactors (post-v1.1)**: extend the v1.0
  pure transition-function model one stateful subsystem at a time after
  multi-VM supplies real hierarchical/parallel state complexity. See
  [`docs/future/0005-statechart-refactor-per-subsystem.md`](./docs/future/0005-statechart-refactor-per-subsystem.md).
- **Portable fleet state**: encrypted backup/bootstrap bundle and restore
  workflow for cold-starting a platform or rehoming services onto new
  machines; see [`docs/future/0002-portable-fleet-state.md`](./docs/future/0002-portable-fleet-state.md).
  Not part of v1.0.
- **Observability migration**: full log aggregation/search and time-series
  metrics/retention (e.g. Loki/Vector/Prometheus), alerting, and longer
  retention replacing v1.0 local bounded buffers.
- **Additional service types**: worker, cron, static, and function, plus the
  schema/API/CLI/Console/backend changes each requires.
- **Deploy-only git remote (discussion)**: evaluate a narrow `git push`
  deploy transport against the v1.0 provider-webhook path; explicitly not a
  general code host. See
  [`docs/future/0003-deploy-only-git-remote.md`](./docs/future/0003-deploy-only-git-remote.md).
- **Environment promotion/preview**: cloned environments, database branch/
  seed flows, PR previews.
- **Platform boundaries**: HA Postgres/operators, object storage/CDN,
  autoscaling, blue-green/canary strategies, teams/RBAC/SSO/SCIM,
  approvals, billing/usage/cost visibility, marketplace.

## Migration ledger

Future additions that change persisted schemas, API shapes, CLI/Console
surfaces, or backend translation are earmarked here so they are handled as
explicit migrations rather than ad hoc changes:

| Future change | Target | Compatibility/migration seam to preserve now |
|---|---|---|
| `Project → Environment → Service` scoping | v1.0 | Environments in schema/API/URLs from day one |
| Single admin + API tokens → teams/RBAC/SSO | v1.x | Actor/token model and authorization checks behind controller/API |
| Persistent volumes + backup/restore | v1.0 | Service/release model not tied to ephemeral container IDs |
| Portable fleet backup/restore bootstrap | v1.x | Versioned, self-describing export format; no machine-specific state in intent |
| Observability backend migration | v1.x | API history/stream interfaces separate from local storage |
| Additional service types (worker/cron/static/function) | v1.x | Service type enum and backend intent boundaries kept extensible |
| Multi-VM agents and placement | v1.1 | Keep machine-specific IDs out of intent; backend seam owns placement/execution; automatic placement default, optional explicit node constraint; single-VM default |
| External overlay / environment networking | v1.x+ | Keep environment network boundary, service naming, and host/gateway seams independent of any chosen mesh provider |
| Node registry, connection hints, and node listing | v1.1 | Opaque node IDs and non-secret connection hints separate from agent facts; one-key `flotilla-agent enroll <key>` enrollment; no SSH keys/web terminal; keep single-host UI free of fake node controls |
| Node ingress/firewall profile | v1.x+ | Keep host-firewall backends/narrow ingress profile separate from overlay ACLs and provider firewalls; preflight/drift reporting first |
| Runbook recipes and expected-gap suites | v1.x | Keep runbooks executable through the same harness/API/CLI; do not encode provider-specific networking in baseline recipes |
| Docker single-VM → K3s fleet backend | v1.x+ | Backend interface + intent model remain the only execution boundary |
| Deploy-only git remote / embedded git server | v1.x+ discussion | Keep build/deploy pipeline independent of source trigger; no code-host features |
| Containerized control-plane launch | v1.x candidate | Keep state-root/config paths, system-route rendering, and Docker backend boundaries independent of systemd/host packaging |
| Control-plane succession (regicide) | v1.x+ future HA | Store interface and versioned backups/export; operation idempotency ready for term/fencing; stable control-plane endpoint; no leader-specific assumptions in agents or intent |
| HA Postgres, object storage, preview environments, autoscaling, billing | v1.x+ | Explicit versioned schema migrations and capability flags |

Scope and acceptance criteria should be refined per milestone before
implementation.
