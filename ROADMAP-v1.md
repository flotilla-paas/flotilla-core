# v1 Roadmap — Multi-node fleet and operator experience

Status: planning. This is a directional "how" for
[`ROADMAP.md`](./ROADMAP.md); it depends on v0 being complete.

## Goal

Keep the v0 intent model, API, and service semantics while making the same
platform run across a fleet of machines and exposing a first-class operator
experience on top of the API.

## Workstreams (to be refined before v1 starts)

### 1. Multi-node execution

- Implement `K3sBackend` behind the existing `Backend` interface.
- Move scheduling, rollout, and service discovery onto Kubernetes while keeping
  controller/API intent semantics stable.
- Decide which v0 single-VM assumptions stay as the local development backend.

### 2. Explicit lifecycle state machine

- Replace scattered release/status transitions with an explicit lifecycle
  model covering deploy, config change, scale, rollback, destroy, and retries.
- Revisit the statechart direction in
  [`docs/future/0001-statechart-service-lifecycle.md`](./docs/future/0001-statechart-service-lifecycle.md).
- Keep the persisted intent store authoritative and external effects
  idempotent across restarts.

### 3. Operator experience

- Console UI.
- CLI (`flotilla`) over the same API.
- Async builds and long-running operations with live progress and cancellation.

### 4. Platform boundaries

- Revisit storage, HA database operation, ingress/TLS, autoscaling, preview
  environments, and RBAC/SSO only as separate scoped decisions.

## Not yet committed

Items in this roadmap are candidates, not a fixed release contract. Scope and
acceptance criteria should be finalized after v0 is complete.
