# Flotilla v0.0.0 — Single-VM PaaS control plane

Flotilla v0 is a single-binary, single-VM PaaS control plane: a Go API server, SQLite intent store, Docker execution backend, and nginx routing layer that together manage projects, services, releases, env/secrets, routing, and lifecycle operations.

This is the inaugural release. It provides the control-plane HTTP API; the Console UI and CLI are planned for v1 and are not included in v0.

## Highlights

- **Projects and services**: create projects with isolated Docker networks; add web or database services from prebuilt images or git repositories.
- **Builds and releases**: immutable releases from images or git (Dockerfile/BuildKit or Nixpacks); sealed env snapshots per release.
- **Rolling deploys**: zero-downtime container replacement that reuses healthy matching replicas, health-gates new replicas, swaps nginx upstreams atomically, and aborts safely while preserving the last-good release.
- **Transactional rollback**: rejects failed, pending, building, or snapshotless targets; converges the target release before atomically committing env vars, active/desired pointers, and release statuses. Failures leave the previous release and live env untouched.
- **Env vars and secrets**: AES-256-GCM envelope encryption at rest; masked list responses; live env changes apply on the next reconcile or immediately with `restart:true`.
- **Attachments**: dynamic connection-string env injection for database providers, with explicit list/detach endpoints that trigger a safe restart when deployed.
- **Scaling**: target replicas from the desired/active release intent; zero replicas are explicitly rejected in v0 (`replicas >= 1`).
- **Self-heal and recovery**: the reconciler loop covers web and database services, skips services locked by API work, promotes converged desired releases, and startup recovery fails interrupted `building`/`pending` releases.
- **Concurrency safety**: per-service serialization across API operations and reconciler ticks with state reloaded inside the lock; destroy retains intent when backend destruction fails.
- **Atomic nginx routing**: candidates are validated before replacement, vhosts are written atomically, and the previous configuration is restored if validation or reload fails. Generic public-hostname routing is the default; the platform hostname adapter is opt-in via `FLOTILLA_INGRESS_MODE=platform`.
- **REST + SSE API** under `/api/v0`: deploy, scale, rollback, env, attachments, releases, events, domains, metrics, service logs, metrics streams, and build logs, with validation errors returned as clean 4xx responses.
- **Generic installation**: `deploy/install.sh` builds the binary, renders the systemd unit for the checkout/state paths, links the nginx map, enables the service, and waits for a health check.
- **Tests and CI**: unit tests for crypto, store, controller lifecycle transitions, API handlers, log bus, nginx vhost generation/validation/rollback; Docker-gated integration tests for rolling deploy, health-gate abort, config restart, scale, rollback, and self-heal; GitHub Actions for gofmt, `go vet`, `go test -race`, `go build`, and shellcheck.

## Important behavior and boundaries

- **API-only in v0**: there is no web Console and no `flotilla` CLI binary. Use the HTTP API directly (see `API.md`).
- **TLS boundary**: nginx vhosts listen on HTTP port 80 behind an external TLS terminator. Flotilla does not manage certificates.
- **Default ingress**: `FLOTILLA_INGRESS_MODE=generic` allocates `<sub>.<FLOTILLA_PUBLIC_SUFFIX>` hostnames that you route yourself. `platform` mode enables the IMDS/hostname adapter for the Abacus platform.
- **Scale-to-zero**: rejected; use `replicas >= 1`.
- **Env/config model**: each deploy captures a sealed env snapshot; live env is current config for restarts and loop reconciles; rollback restores the target snapshot only after backend convergence. Attachments are dynamic and not snapshotted.
- **No API authentication**: the API binds to localhost by default. Add auth before exposing it.
- **Limitations**: git deploys are synchronous; health-gate timeout is 60s; nginx reload is global.

## Deferred to v1 / later

Multi-node scheduling and `K3sBackend`, Longhorn storage, HA Postgres, Cilium, preview environments, autoscaling, Console UI, CLI, blue-green/canary deploys, worker/cron/static/function service types, teams/RBAC/SSO/audit, and scale-to-zero support.

## Verification

- `./verify.sh` passes with zero golangci-lint issues and zero opinion violations; shellcheck runs in CI.
- `go test -race ./...` passes.
- Docker-gated integration test passes locally with `FLOTILLA_DOCKER_TESTS=1`; it skips cleanly when Docker or the env flag is unavailable.

## Getting started

See `README.md`, `DEVELOPMENT.md`, and `API.md`. The module path is `github.com/flotilla-paas/flotilla-core`; Go 1.26+ is required to build.
