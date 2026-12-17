# 0001 — Statechart-driven service lifecycle

Status: future idea, candidate for v1. Not required for v0 completion.

## Context

Flotilla's controller already has an implicit state machine: release statuses,
`DesiredReleaseID` vs `ActiveReleaseID`, replica count, and backend rollout
phases. The transitions are spread across controller methods, store updates,
and backend side effects.

A TLA+ statechart model of the v0 release lifecycle exposed failure paths that
are easy to miss in imperative code, including failed first deploys leaving a
failed release desired and failed rollbacks leaving env and desired mutated.

## Idea

Make lifecycle transitions explicit so illegal states and failed transitions
are visible and testable:

- Model service lifecycle as states and events: created, building, rolling
  out, live, failed attempt, rolling back, destroying, plus reconciler retries.
- Model backend rollout phases separately: preparing, starting replacements,
  health-checking, swapping routing, draining old replicas, aborting.
- Define guarded transitions and effects before implementing the next version
  of the controller.
- Use the model as the source for diagrams, invariant tests, and regression
  cases. Keep the TLA+ model as a design/verification artifact.

## Implementation direction

Start with a small pure Go transition function:

`(persisted state, event) -> (next state, effects)`

Events would include deploy/build/reconcile/rollback/env/scale/destroy/loop
events. The controller persists the next state, then executes effects
idempotently. Adopt a statechart runtime only if hierarchical or parallel
state complexity later justifies it.

Constraints:

- The persisted intent store stays authoritative; external Docker/nginx state
  is observed, not assumed.
- Startup recovery must reconstruct or reconcile state after a crash.
- Effects must be idempotent and safe to retry.

## Open questions

- Whether lifecycle state is persisted explicitly or derived from existing
  release/service rows.
- How operations are serialized per service alongside the reconciler loop.
- Which parts of the statechart belong in the controller versus the backend
  interface.
