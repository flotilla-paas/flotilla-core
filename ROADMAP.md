# Flotilla Roadmap

Flotilla turns a fleet of ordinary machines into a simple application platform:
one intent model, one API, and no Kubernetes YAML in the operator's face.

This file is the general direction: what we are building and why. Each released
version gets a separate roadmap for the concrete work and acceptance criteria:

- [`ROADMAP-v0.md`](./ROADMAP-v0.md) — single-VM control plane: make the current
  feature set reliable, portable, and tested.
- [`ROADMAP-v1.md`](./ROADMAP-v1.md) — multi-node execution and the first-class
  operator experience (planning stage).

Future ideas that are not yet assigned to a version live as numbered notes in
[`docs/future/`](./docs/future/). They are not commitments. The setup and
operator runbook catalog is in [`docs/RUNBOOKS.md`](./docs/RUNBOOKS.md).

## Direction

**v0 — prove the core loop on one machine.** A single Go control plane, SQLite
intent store, Docker execution backend, and nginx routing. The goal is a
genuinely usable single-VM PaaS: projects, web and database services, image and
git builds, rolling deploys with health gating, rollback, env/secrets,
attachments, logs and metrics.

**v1 — make the model self-hostable and ready for a fleet.** Keep the API,
intent store, and service model stable while shipping the Console and CLI,
single-admin auth, explicit lifecycle/operations, domains/TLS, persistent
database volumes/backups, and a single-VM self-host release. Multi-node
execution and overlay/edge connectivity remain future work tracked in v1.x
notes.

**Later — deepen the platform.** Preview environments, overlay/mesh and edge
connectivity, generic service volumes/object storage, workers/cron, managed
database/storage operations, autoscaling, teams/RBAC, and other items listed in
the architecture notes or future notes. These are deliberately not v0/v1.0
requirements.

## Principles

- **One service model, swappable execution.** The controller speaks to the
  `Backend` interface; Docker is the v0 implementation, not the product model.
- **Intent in the store, reality in the backend.** Desired state is persisted;
  reconcilers converge containers, routing, and health toward it.
- **Honest scope.** Deferred features stay visibly absent until they work; docs
  describe what the code actually does.
- **Failure paths are part of the feature.** A deploy, rollback, scale, or
  destroy is complete only when its failed transitions also leave the system in
  a coherent state.
