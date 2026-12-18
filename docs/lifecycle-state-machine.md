# Lifecycle State Machine

The pure lifecycle model lives in `internal/lifecycle`. It defines persisted
state, events, typed statuses, stages, failure reasons, effects, and typed
errors. `lifecycle.Transition(state, event) (State, []Effect, error)` is pure:
it clones the operation before changing it, returns the input unchanged on an
error, and emits idempotent effects for the controller to execute.

Operation IDs are required, non-empty, typed `op_...` values generated through
the store/API path. An operation ID must have the `op_` prefix, a non-empty
suffix, and no whitespace; the lifecycle and store reject missing, malformed,
or mismatched IDs. Every operation-creating transition must use an ID distinct
from all persisted operations for the service, including terminal operations;
the controller passes the full persisted operation history into `State`, with
no bounded in-memory cap, and the store rejects duplicate persisted IDs and
records whose operation IDs do not agree. New operations from deploy, build,
config change, restart, scale, rollback, destroy, and retry are rejected with
`illegal_transition` when their operation ID is missing, malformed, or already
used.

The only reuse of an existing persisted operation ID is promotion of a queued
webhook placeholder. The promoted operation must belong to the same service,
remain pending with no target release, and keep its own ID; its placeholder
row is excluded from the distinct-history check while all other persisted
operation IDs remain protected.

## Model

Operation statuses are `pending`, `running`, `succeeded`, `failed`, and
`cancelled`. User-facing service states are `Live`, `Deploying`,
`Rolling back`, `Restarting`, `Degraded`, `Failed`, and `Destroying`.

Operation action flows are deploy, build, config change, restart, scale,
rollback, destroy, cancel, and retry. Cancel and retry are events against the
persisted operation rather than new runtime work. Retry creates a new
operation with a new ID and the failed operation's action, target release,
replica target, and purge flag.

Progress stages are queued, build, startup, health gate, route swap, backend
commit, drain, cleanup, and destroy.

## Legal transitions

Starting an action from idle, live, degraded, or a terminal operation creates
a pending operation in `queued` and emits `queued`. A second pending or running
operation is rejected with `operation_in_progress`. Deploy, build, rollback,
config change, restart, scale, and destroy each follow a strict stage order:

- Deploy/build: `queued -> build -> startup -> health_gate -> route_swap ->
  drain -> cleanup`
- Rollback: `queued -> startup -> health_gate -> route_swap -> drain ->
  cleanup`
- Config change/restart: `queued -> startup -> health_gate -> backend_commit ->
  drain -> cleanup`
- Scale: `queued -> backend_commit -> cleanup`
- Destroy: `queued -> destroy -> cleanup`

Advancing a stage moves a pending operation to `running`, emits the stage
effect, and requires the exact next stage in the plan. Success is accepted
only at the final stage and emits `completed`. Destroy success marks the
service deleted and removes its active release and replicas.

Health events move a service with an active release between `Live` and
`Degraded` when no operation is active.

Failure is legal for any active operation at any stage. An explicit failure
reason is used when supplied; otherwise the stage determines the reason
(`build_failed`, `startup_failed`, `health_check_failed`, `route_swap_failed`,
`backend_failed`, `cleanup_failed`, or `destroy_failed`). A failed operation
restores the active release that was serving before commit (or leaves it
unchanged before commit), keeps the target release inactive as the candidate,
and emits partial cleanup.

`EventRecover` transitions a persisted `pending` or `running` operation to
`failed` with `interrupted`, emits partial cleanup and active-release
reconciliation, and never promotes an uncommitted candidate release. Recovery
with a matching operation ID on terminal states is a no-op. Recovery on an
idle state with no operation is rejected as stale, as are missing, malformed,
or mismatched recovery IDs.

## Commit points and cancellation

Each active action has one explicit commit point:

- Deploy, build, and rollback: `route_swap`
- Config change, restart, and scale: `backend_commit`
- Destroy: `destroy`

`lifecycle.CommitPoint(action)` exposes the commit stage and
`lifecycle.Committed(operation)` reports whether the persisted stage has
reached it. Entering the commit point of a non-destroy action records the
previous active release on the operation, activates its target release, and
records it healthy. If the operation later fails, the previous active release
is restored and the target remains the inactive candidate release.

Cancellation is accepted only for an active operation before its commit point:
queued, building, starting, health-checking, or before backend commit or
destroy effects. It marks the operation `cancelled`, clears the candidate
release, keeps the last-good active release serving, and emits partial cleanup
for artifacts and partial replicas. Cancellation at or after the commit point
is rejected with `cancellation_rejected` (wrapping both
`ErrCancellationRejected` and `ErrConflict`), leaves state unchanged, and emits
no effects.

## Illegal transitions and typed errors

Every error returned by `Transition` is a `*TransitionError` carrying an
`ErrorCode`, the relevant operation status/action/stage, event kind, and
message. Sentinel errors support `errors.Is` and `errors.As`:

- `ErrIllegalTransition` (`illegal_transition`): unknown event, out-of-order or
  repeated stage, missing operation on terminal advancement/failure/success,
  missing, malformed, or reused operation ID when starting or retrying an
  operation, health
  event during an active operation, health event without an active release, a
  config change, restart, or scale without an active release, or a deploy,
  build, or rollback without a target release.
- `ErrCancellationRejected` / `ErrConflict` (`cancellation_rejected`):
  cancellation at or after the commit point.
- `ErrOperationInProgress` (`operation_in_progress`): starting an action while
  another operation is pending or running.
- `ErrOperationNotActive` (`operation_not_active`): cancelling, failing,
  advancing, or completing without a pending/running operation.
- `ErrNoRetryableOperation` (`no_retryable_operation`): retry without a failed
  operation.
- `ErrInvalidScale` (`invalid_scale`): scale below one replica or a
  non-destroy operation with no replica target and no existing replicas,
  preserving the v1 no-scale-to-zero rule.
- `ErrServiceDestroyed` (`service_destroyed`): starting, retrying, or changing
  health after destroy success.
- `ErrIncompleteOperation` (`incomplete_operation`): success before the final
  stage.
- `ErrStaleOperation` (`stale_operation`): stage, success, failure,
  cancellation, or recovery event with a missing or mismatched operation ID,
  including events targeting a terminal operation. Empty IDs are never treated
  as wildcards.

## Projection

`lifecycle.ProjectServiceStatus(state)` deterministically maps persisted state
to the Console service vocabulary. Deleted services project as `Destroying`.
Active pending/running operations project by action: deploy, build, and scale
are `Deploying`; rollback is `Rolling back`; config change and restart are
`Restarting`; destroy is `Destroying`. Failed operations project as `Failed`.
Cancelled and succeeded operations project as `Live` or `Degraded` based on
the active release's health, or `Failed` when no active release exists. Idle
services project as `Live` or `Degraded` from the active release and health,
falling back to `Failed` when no release or prior status is persisted.
