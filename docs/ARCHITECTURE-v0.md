# Flotilla v0 — Architecture Decisions (the build contract)

v0 proves the core loop for real on a single VM, with every layer designed so the
multi-node K3s backend slots in later without touching the Console, CLI, API, or intent model.

## Stack
- **Control plane:** Go (single static binary, fast, great for daemons/reconcilers, trivial to ship later to every node).
- **Intent store:** SQLite for v0 via the control plane (file under the project dir, survives restarts). Interface written so Postgres (CloudNativePG) swaps in for HA later.
- **Execution backend:** pluggable `Backend` interface. v0 implements `DockerBackend` (Docker Engine API). Future: `K3sBackend` implementing the same interface. The reconciler only ever speaks to the interface.
- **Gateway / routing:** the VM's nginx. Control plane writes per-service vhosts into the project `deploy/` dir and symlinks into `/etc/nginx/conf.d`, reloads nginx. Each Flotilla web service gets a `<sub>.<public-suffix>` subdomain allocated through the ingress adapter. The v0 adapter is platform-specific; a generic self-managed DNS adapter is future work.
- **Builds:** in-process build service. Dockerfile build via BuildKit if repo has one; else Nixpacks for zero-config Node/Python/Go/etc. Images tagged by immutable release id, kept locally.
- **Console:** Next.js (React) + Tailwind, dark, fast, keyboard-driven. Talks to the control-plane REST + SSE (log/metric streaming).
- **CLI:** Go (`flotilla`) — `up`, `deploy`, `logs -f`, `ps`, `scale`, `rollback`, `env`, `open`. Same API as the Console.

## The Backend interface (the K3s seam)
```
type Backend interface {
  Reconcile(ctx, service Intent) (ServiceState, error)   // converge actual -> desired
  Scale(ctx, serviceID string, replicas int) error
  Logs(ctx, serviceID string) (stream, error)
  Metrics(ctx, serviceID string) (ResourceStats, error)
  Rollback(ctx, serviceID, releaseID string) error
  Destroy(ctx, serviceID string) error
}
```
Docker backend: replicas = N containers on a user-defined bridge network, round-robin via nginx upstream. Rolling deploy = start new containers, health-check, swap upstream, drain old. Rollback = re-point to a prior release's (already-built) image. This is genuinely zero-downtime on one host and the same choreography the K3s backend will express as a Deployment rollout.

## Core loop v0 must deliver (real, deployed, verifiable)
1. Create a web service from an image OR a git repo (buildpack/Dockerfile build).
2. Auto HTTPS URL live within seconds.
3. Env vars / secrets (encrypted at rest, injected, never logged), safe restart on change.
4. Live streamed logs aggregated across replicas; CPU/mem metrics.
5. Scale replicas (bin-packed as containers), load-balanced.
6. Zero-downtime rolling deploy with health gate + auto-abort to last-good.
7. Immutable releases + one-click rollback.
8. Self-heal: crashed container restarts automatically.

## Explicitly deferred (labeled, not faked): multi-node scheduling, Longhorn storage, HA Postgres operator, Cilium mesh, preview envs, autoscaling, RBAC/SSO. The interfaces anticipate them; v0 does not pretend to have them.
```
