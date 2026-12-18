# Flotilla v0 — Architecture Decisions (the build contract)

v0 proves the core loop for real on a single VM, with every layer designed so the
multi-node K3s backend slots in later without touching the Console, CLI, API, or intent model.

## Stack
- **Control plane:** Go (single static binary, fast, great for daemons/reconcilers, trivial to ship later to every node).
- **Intent store:** SQLite for v0 via the control plane (file under the project dir, survives restarts). Interface written so Postgres (CloudNativePG) swaps in for HA later.
- **Execution backend:** pluggable `Backend` interface. v0 implements `DockerBackend` (Docker Engine API). Future: `K3sBackend` implementing the same interface. The reconciler only ever speaks to the interface.
- **Gateway / routing:** the VM's nginx. Control plane renders per-service vhosts, validates the candidate with `nginx -t -c`, atomically replaces the vhost, symlinks into `/etc/nginx/conf.d`, reloads nginx, and restores the previous config on reload failure. Default generic mode allocates `<sub>.<FLOTILLA_PUBLIC_SUFFIX>` hostnames served with the actual public hostname and `Host: $host`; the platform-specific Abacus hostname adapter is opt-in via `FLOTILLA_INGRESS_MODE=platform`. v0 vhosts listen on HTTP behind an external TLS terminator; Flotilla does not manage certificates.
- **Builds:** in-process build service. Dockerfile build via BuildKit if repo has one; else Nixpacks for zero-config Node/Python/Go/etc. Images tagged by immutable release id, kept locally.
- **Console:** Next.js (React) + Tailwind, dark, fast, keyboard-driven. Talks to the control-plane REST + SSE (log/metric streaming).
- **CLI:** Go (`flotilla`) — `up`, `deploy`, `logs -f`, `ps`, `scale`, `rollback`, `env`, `open`. Same API as the Console.

## The Backend interface (the K3s seam)
```
type Backend interface {
  Reconcile(ctx context.Context, intent Intent) (ServiceState, error)   // converge actual -> desired
  Scale(ctx context.Context, intent Intent) error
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
Volume persistence and backup/restore are also part of the `Backend` seam: services mount a
deterministic named volume, archives are streamed through `ArchiveVolume`/`RestoreVolume`, and
purge destroy removes the volume via `DeleteVolume`.
Docker backend: replicas = N containers on a user-defined bridge network, round-robin via nginx upstream. Rolling deploy reuses healthy matching containers, starts only missing replicas with config-hash-qualified names, health-gates them, swaps the upstream, then drains old containers. Rollback is transactional: validate the target release/snapshot, converge the target first, then atomically restore env + desired/active pointers. Controller operations and loop ticks serialize per service; startup recovery fails interrupted `building`/`pending` releases. This is genuinely zero-downtime on one host and the same choreography the K3s backend will express as a Deployment rollout.

## Core loop v0 must deliver (real, deployed, verifiable)
1. Create a web service from an image OR a git repo (buildpack/Dockerfile build).
2. Auto `<sub>.<public-suffix>` hostname live within seconds behind nginx (TLS at the edge).
3. Env vars / secrets (encrypted at rest, injected, never logged), apply on reconcile or safe immediate restart.
4. Live streamed logs aggregated across replicas; CPU/mem metrics.
5. Scale replicas (bin-packed as containers), load-balanced.
6. Zero-downtime rolling deploy with health gate + auto-abort to last-good.
7. Immutable releases + one-click rollback.
8. Self-heal: crashed container restarts automatically.

## Explicitly deferred (labeled, not faked): multi-node scheduling, Longhorn storage, HA Postgres operator, Cilium mesh, preview envs, autoscaling, RBAC/SSO. The interfaces anticipate them; v0 does not pretend to have them.
