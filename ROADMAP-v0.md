# v0 Roadmap — Single-VM control plane

Status: current. This is the concrete "how" for
[`ROADMAP.md`](./ROADMAP.md).

## Definition of done

v0 is complete when the core loop described in
[`docs/ARCHITECTURE-v0.md`](./docs/ARCHITECTURE-v0.md) works on a generic Linux
VM with Docker and nginx, under failed operations and concurrent API/reconciler
activity, with automated tests and CI proving the claimed behavior.

In scope: projects, services, image and git builds, releases, rolling deploys
with health gating, rollback, env/secrets, attachments, scale, logs, metrics,
routing, self-heal, and installation.

## Workstreams

### 1. Correct release and rollback transitions

- [x] A failed deploy never leaves `DesiredReleaseID` pointing at a failed
      release. Clear desired when there is no active release, or make retry an
      explicit action.
- [x] Rollback is transactional: reconcile the target snapshot first, and only
      on success restore env and update desired/active. Failure leaves the
      previous release and configuration untouched.
- [x] Reject rollback targets that are failed, pending, building, or lack a
      usable env snapshot.
- [x] Decide and document the env/config model: what live env changes do to the
      active release, when the reconciler applies them, and how release
      snapshots relate to rollback.
- [x] Make release status transitions consistent with the above.

### 2. Zero-downtime Docker execution and nginx routing

- [x] Fix replacement container naming so same-release config changes do not
      force-remove live containers before replacements are healthy.
- [x] Reuse healthy matching containers when scaling or repairing; remove old
      containers only after the new set is healthy and routed.
- [x] Make scale use the desired intent/active release rather than an arbitrary
      existing container and fragile replica indices.
- [x] Make nginx vhost updates atomic, validate before replacing, and restore
      the previous configuration on reload failure.
- [x] Make the reconciler loop cover every service that needs self-heal, not
      only web services.
- [x] Decide scale-to-zero explicitly. For v0, reject zero replicas consistently
      or fully support it; do not let `Scale` accept it while `Reconcile`
      silently coerces it to one.

### 3. Concurrency and failure recovery

- [x] Serialize operations per service across API calls and reconciler ticks;
      reload state inside the lock so stale service rows cannot overwrite newer
      intent.
- [x] Define commit order between backend effects and store updates, and handle
      critical store errors rather than ignoring them.
- [x] Make `Destroy` retain the service intent if backend destruction fails.
- [x] Define startup recovery for releases left in `building`/`pending`.
- [x] Fix the build-log bus subscriber close race and cover it with a test.

### 4. Generic installation and ingress

- [x] Remove the hardcoded platform dependency from the default path: make
      ingress optional/explicit, use the configured public suffix for fallback
      hostnames, and avoid blocking startup on an unavailable metadata service.
- [x] Make generic nginx routing serve the actual public hostname; keep the
      platform hostname adapter behind an explicit mode.
- [x] Document the TLS boundary clearly: v0 vhosts listen on HTTP behind an
      external TLS terminator unless certificate handling is added.
- [x] Make `deploy/install.sh` and the systemd unit work from a generic install
      path, with consistent port/root defaults and a working health check.
- [x] Align `go.mod` module path and Go version with the repository and docs;
      correct stale port and path references in README/DEVELOPMENT/API docs.

### 5. API and smaller behavior gaps

- [x] Add or explicitly document attachment removal; decide snapshot vs dynamic
      behavior for attachment-derived env vars.
- [x] Validate service names, source/type, image/repo fields, ports, and
      replicas with clean 4xx responses.
- [x] Make env update/restart behavior consistent across API, controller, loop,
      and documentation.
- [x] Review destroy cleanup and lifecycle events.

### 6. Tests, CI, and documentation

- [x] Unit tests for crypto, store, controller transitions, API handlers,
      log bus, and nginx vhost generation.
- [x] Convert the lifecycle failure paths into regression tests.
- [x] Docker-gated integration tests for rolling deploy, health-gate abort,
      config restart, scale, rollback, and self-heal.
- [x] CI for `go vet`, `go test -race`, `go build`, and shellcheck; integration
      tests skip cleanly where Docker is unavailable.
- [x] README, DEVELOPMENT, API, and architecture docs match the implementation.

## Explicitly out of v0

Multi-node scheduling / `K3sBackend`, Longhorn storage, HA Postgres, Cilium,
preview environments, autoscaling, RBAC/SSO/teams, Console UI, CLI,
blue-green/canary deploys, and worker/cron/static/function service types.

See [`ROADMAP-v1.md`](./ROADMAP-v1.md) for the next version direction.
