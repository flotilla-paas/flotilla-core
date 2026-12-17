# 0005 — Subsystem-by-subsystem statechart refactor after multi-VM

Status: future maintainability candidate (post-v1.1). Not planned for v1.0 or
v1.1; revisit after multi-VM execution is in use.

## Context

v1.0 already introduces the first statechart seam: persisted Operations,
explicit service lifecycle states, a pure transition function
`(persisted state, event) -> (next state, effects)`, idempotent effects, and
startup recovery as described in
[`0001-statechart-service-lifecycle.md`](./0001-statechart-service-lifecycle.md).
A big-bang statechart rewrite would be risky and would fight active feature
work.

Multi-VM execution is expected to add genuinely hierarchical and parallel
state: machine health, agent connectivity, placement ownership, service
instances, rollout progress, operation ownership, and asynchronous recovery.
That is the point where a richer statechart approach has enough evidence to
justify extending beyond the v1.0 pure transition function.

## Idea

After multi-VM lands, refactor one stateful subsystem at a time to explicit
states, events, guards, transitions, and idempotent effects, keeping public
API/CLI/Console behavior unchanged and preserving persisted intent as the
source of truth.

Candidate order, strongest first:

1. **Service lifecycle and operations** — reinforce the existing v1.0 seam so
   no scattered release/status logic remains.
2. **Node/agent connection and placement reconciliation** — agent
   online/offline/draining, placement assignment, operation ownership, lost
   nodes, and recovery.
3. **Rollout/health-gate/route-swap controller** — parallel replica and route
   states are a natural fit.
4. **Backup/restore and ACME issuance/renewal** — only if their state is
   genuinely complex; otherwise keep them as small explicit transitions or
   simple jobs.

## Narrow candidate / scope boundary

- Refactor one subsystem per change with behavior-preserving tests and
  migration notes for persisted statuses if needed.
- Keep transition functions pure; keep effects idempotent and explicit.
- Use table-driven transition tests, invariant tests, crash/recovery tests,
  and before/after API/CLI behavior checks.
- Preserve the persisted intent store as authoritative; observed Docker,
  nginx, and agent state remains observation rather than truth.
- Adopt a statechart runtime or DSL only if hierarchical/parallel complexity
  clearly justifies it. Pure Go states/events/effects remain the default.
- Keep the v1.0 status vocabulary stable for Console/CLI users unless a
  deliberate contract change is approved.

## What this should not become

Do not perform a whole-codebase rewrite, force simple CRUD/request-response
subsystems (projects, sessions, tokens, settings) into statecharts, add a
heavy runtime dependency for diagram aesthetics, or expose internal
statechart/backend vocabulary in the default UX. Do not model speculative
multi-VM states before that implementation exists.

## Open questions

- What concrete complexity threshold (parallel regions, crash races, multiple
  event sources) justifies a statechart interpreter/runtime beyond pure Go
  transition functions?
- Should operation events become a durable event log used for replay/audit, or
  remain operation-scoped SSE events?
- How should existing persisted operation/release statuses migrate when a
  subsystem's internal state model is refined?
- Which effects are owned by the controller versus the Backend/agent boundary
  for each refactored subsystem?

## Decision filter

1. **Core loop/dogfood:** Indirect—improves reliability and maintainability,
   not a new user-facing capability.
2. **Product surface:** No new product surface if behavior-preserving.
3. **Simpler mechanism:** Pure Go transition functions may remain sufficient;
   adopt heavier statechart machinery only where parallel/hierarchical state
   requires it.
4. **Optional/reversible:** Yes, each subsystem refactor is independently
   reversible and independently testable.
5. **Evidence:** Defer until multi-VM supplies real distributed-state and
   recovery complexity; avoid speculative refactoring.
6. **Guidepost violation:** None if persistence intent stays authoritative,
   secrets handling is unchanged, API/CLI parity holds, and internal
   vocabulary stays out of the default UX.

Verdict: defer to post-v1.1, then execute incrementally by subsystem after
reviewing evidence from the multi-VM implementation.
