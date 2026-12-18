package lifecycle

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
)

type ServiceID string
type ReleaseID string
type OperationID string
type BackupID string

func ValidOperationID(opID OperationID) bool {
	value := string(opID)
	if !strings.HasPrefix(value, "op_") || len(value) == len("op_") {
		return false
	}
	for _, r := range value {
		if unicode.IsSpace(r) {
			return false
		}
	}
	return true
}

type OperationStatus string

const (
	OperationPending   OperationStatus = "pending"
	OperationRunning   OperationStatus = "running"
	OperationSucceeded OperationStatus = "succeeded"
	OperationFailed    OperationStatus = "failed"
	OperationCancelled OperationStatus = "cancelled"
)

func (s OperationStatus) String() string { return string(s) }

type ServiceStatus string

const (
	ServiceLive        ServiceStatus = "Live"
	ServiceDeploying   ServiceStatus = "Deploying"
	ServiceRollingBack ServiceStatus = "Rolling back"
	ServiceRestarting  ServiceStatus = "Restarting"
	ServiceDegraded    ServiceStatus = "Degraded"
	ServiceFailed      ServiceStatus = "Failed"
	ServiceDestroying  ServiceStatus = "Destroying"
)

func (s ServiceStatus) String() string { return string(s) }

type OperationKind string

const (
	OperationDeploy       OperationKind = "deploy"
	OperationBuild        OperationKind = "build"
	OperationConfigChange OperationKind = "config_change"
	OperationRestart      OperationKind = "restart"
	OperationScale        OperationKind = "scale"
	OperationRollback     OperationKind = "rollback"
	OperationDestroy      OperationKind = "destroy"
	OperationRestore      OperationKind = "restore"
	OperationCancel       OperationKind = "cancel"
	OperationRetry        OperationKind = "retry"
)

func (k OperationKind) String() string { return string(k) }

type Stage string

const (
	StageQueued        Stage = "queued"
	StageBuild         Stage = "build"
	StageStartup       Stage = "startup"
	StageHealthGate    Stage = "health_gate"
	StageRouteSwap     Stage = "route_swap"
	StageBackendCommit Stage = "backend_commit"
	StageDrain         Stage = "drain"
	StageCleanup       Stage = "cleanup"
	StageDestroy       Stage = "destroy"
)

func (s Stage) String() string { return string(s) }

type FailureReason string

const (
	FailureInterrupted FailureReason = "interrupted"
	FailureBuild       FailureReason = "build_failed"
	FailureStartup     FailureReason = "startup_failed"
	FailureHealthGate  FailureReason = "health_check_failed"
	FailureRouteSwap   FailureReason = "route_swap_failed"
	FailureBackend     FailureReason = "backend_failed"
	FailureCleanup     FailureReason = "cleanup_failed"
	FailureDestroy     FailureReason = "destroy_failed"
	FailureRestore     FailureReason = "restore_failed"
	FailureCancelled   FailureReason = "cancelled"
	FailureUnknown     FailureReason = "unknown"
)

func (r FailureReason) String() string { return string(r) }

type EventKind string

const (
	EventDeploy       EventKind = "deploy"
	EventBuild        EventKind = "build"
	EventConfigChange EventKind = "config_change"
	EventRestart      EventKind = "restart"
	EventScale        EventKind = "scale"
	EventRollback     EventKind = "rollback"
	EventDestroy      EventKind = "destroy"
	EventRestore      EventKind = "restore"
	EventCancel       EventKind = "cancel"
	EventRetry        EventKind = "retry"
	EventStage        EventKind = "stage"
	EventSucceed      EventKind = "succeed"
	EventFail         EventKind = "fail"
	EventRecover      EventKind = "recover"
	EventHealthy      EventKind = "healthy"
	EventUnhealthy    EventKind = "unhealthy"
)

func (k EventKind) String() string { return string(k) }

type EffectKind string

const (
	EffectQueued          EffectKind = "queued"
	EffectBuild           EffectKind = "build"
	EffectStartContainers EffectKind = "start_containers"
	EffectHealthCheck     EffectKind = "health_check"
	EffectSwapRoutes      EffectKind = "swap_routes"
	EffectCommitBackend   EffectKind = "commit_backend"
	EffectDrainOld        EffectKind = "drain_old"
	EffectCleanup         EffectKind = "cleanup"
	EffectCleanupPartial  EffectKind = "cleanup_partial"
	EffectDestroy         EffectKind = "destroy"
	EffectReconcileActive EffectKind = "reconcile_active"
	EffectCompleted       EffectKind = "completed"
)

func (k EffectKind) String() string { return string(k) }

type Progress struct {
	Stage   Stage `json:"stage"`
	Current int   `json:"current"`
	Total   int   `json:"total"`
}

type Operation struct {
	ID              OperationID
	BackupID        BackupID
	Action          OperationKind
	Status          OperationStatus
	Progress        Progress
	Failure         FailureReason
	Message         string
	TargetRelease   ReleaseID
	PreviousRelease ReleaseID
	PreviousHealthy bool
	TargetReplicas  int
	PurgeData       bool
}

type State struct {
	ServiceID        ServiceID
	Service          ServiceStatus
	ActiveRelease    ReleaseID
	CandidateRelease ReleaseID
	Replicas         int
	Healthy          bool
	Deleted          bool
	LastFailure      FailureReason
	Operation        *Operation
	UsedOperationIDs []OperationID
}

type Event struct {
	Kind        EventKind
	OperationID OperationID
	Stage       Stage
	Current     int
	Total       int
	Release     ReleaseID
	Replicas    int
	PurgeData   bool
	BackupID    BackupID
	Failure     FailureReason
	Message     string
}

type Effect struct {
	Kind      EffectKind
	Release   ReleaseID
	Stage     Stage
	Replicas  int
	PurgeData bool
}

type ErrorCode string

const (
	ErrorIllegalTransition    ErrorCode = "illegal_transition"
	ErrorCancellationRejected ErrorCode = "cancellation_rejected"
	ErrorOperationInProgress  ErrorCode = "operation_in_progress"
	ErrorOperationNotActive   ErrorCode = "operation_not_active"
	ErrorNoRetryableOperation ErrorCode = "no_retryable_operation"
	ErrorInvalidScale         ErrorCode = "invalid_scale"
	ErrorServiceDestroyed     ErrorCode = "service_destroyed"
	ErrorIncompleteOperation  ErrorCode = "incomplete_operation"
	ErrorStaleOperation       ErrorCode = "stale_operation"
)

var (
	ErrIllegalTransition    = errors.New("lifecycle: illegal transition")
	ErrCancellationRejected = errors.New("lifecycle: cancellation rejected after commit point")
	ErrConflict             = errors.New("lifecycle: conflict")
	ErrOperationInProgress  = errors.New("lifecycle: operation already in progress")
	ErrOperationNotActive   = errors.New("lifecycle: no active operation")
	ErrNoRetryableOperation = errors.New("lifecycle: no failed operation to retry")
	ErrInvalidScale         = errors.New("lifecycle: replica count must be at least one")
	ErrServiceDestroyed     = errors.New("lifecycle: service is destroyed")
	ErrIncompleteOperation  = errors.New("lifecycle: operation has not reached its final stage")
	ErrStaleOperation       = errors.New("lifecycle: event does not match active operation")
)

type TransitionError struct {
	Code    ErrorCode
	From    OperationStatus
	Action  OperationKind
	Stage   Stage
	Event   EventKind
	Message string
}

func (e *TransitionError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("lifecycle: %s: %s", e.Code, e.Message)
	}
	return fmt.Sprintf("lifecycle: %s", e.Code)
}

func (e *TransitionError) Unwrap() error {
	switch e.Code {
	case ErrorIllegalTransition:
		return ErrIllegalTransition
	case ErrorCancellationRejected:
		return errors.Join(ErrCancellationRejected, ErrConflict)
	case ErrorOperationInProgress:
		return ErrOperationInProgress
	case ErrorOperationNotActive:
		return ErrOperationNotActive
	case ErrorNoRetryableOperation:
		return ErrNoRetryableOperation
	case ErrorInvalidScale:
		return ErrInvalidScale
	case ErrorServiceDestroyed:
		return ErrServiceDestroyed
	case ErrorIncompleteOperation:
		return ErrIncompleteOperation
	case ErrorStaleOperation:
		return ErrStaleOperation
	default:
		return nil
	}
}

func CommitPoint(action OperationKind) (Stage, bool) {
	switch action {
	case OperationDeploy, OperationBuild, OperationRollback:
		return StageRouteSwap, true
	case OperationConfigChange, OperationRestart, OperationScale:
		return StageBackendCommit, true
	case OperationDestroy:
		return StageDestroy, true
	case OperationRestore:
		return StageStartup, true
	default:
		return "", false
	}
}

func Committed(op Operation) bool {
	point, ok := CommitPoint(op.Action)
	if !ok {
		return false
	}
	plan, ok := stagePlan(op.Action)
	if !ok {
		return false
	}
	current, ok := stageIndex(plan, op.Progress.Stage)
	if !ok {
		return false
	}
	commit, ok := stageIndex(plan, point)
	if !ok {
		return false
	}
	return current >= commit
}

func ProjectServiceStatus(state State) ServiceStatus {
	if state.Deleted {
		return ServiceDestroying
	}
	if op := state.Operation; op != nil {
		switch op.Status {
		case OperationPending, OperationRunning:
			return statusForAction(op.Action)
		case OperationFailed:
			return ServiceFailed
		case OperationCancelled:
			if state.ActiveRelease != "" {
				if state.Healthy {
					return ServiceLive
				}
				return ServiceDegraded
			}
			return ServiceFailed
		case OperationSucceeded:
			if op.Action == OperationDestroy {
				return ServiceDestroying
			}
			if state.ActiveRelease != "" {
				if state.Healthy {
					return ServiceLive
				}
				return ServiceDegraded
			}
			return ServiceFailed
		default:
		}
	}
	if state.ActiveRelease != "" {
		if state.Healthy {
			return ServiceLive
		}
		return ServiceDegraded
	}
	if state.LastFailure != "" {
		return ServiceFailed
	}
	if state.Service != "" {
		return state.Service
	}
	return ServiceFailed
}

func Transition(state State, event Event) (State, []Effect, error) {
	next := cloneState(state)
	var effects []Effect
	if err := apply(&next, event, &effects); err != nil {
		return state, nil, err
	}
	next.Service = ProjectServiceStatus(next)
	return next, effects, nil
}

func apply(state *State, event Event, effects *[]Effect) error {
	switch event.Kind {
	case EventDeploy:
		return startOperation(state, OperationDeploy, event, effects)
	case EventBuild:
		return startOperation(state, OperationBuild, event, effects)
	case EventConfigChange:
		return startOperation(state, OperationConfigChange, event, effects)
	case EventRestart:
		return startOperation(state, OperationRestart, event, effects)
	case EventScale:
		return startOperation(state, OperationScale, event, effects)
	case EventRollback:
		return startOperation(state, OperationRollback, event, effects)
	case EventDestroy:
		return startOperation(state, OperationDestroy, event, effects)
	case EventRestore:
		return startOperation(state, OperationRestore, event, effects)
	case EventCancel:
		return cancelOperation(state, event, effects)
	case EventRetry:
		return retryOperation(state, event, effects)
	case EventStage:
		return advanceStage(state, event, effects)
	case EventSucceed:
		return succeedOperation(state, event, effects)
	case EventFail:
		return failOperation(state, event, effects)
	case EventRecover:
		return recoverInterrupted(state, event, effects)
	case EventHealthy:
		return setHealth(state, true, event)
	case EventUnhealthy:
		return setHealth(state, false, event)
	default:
		return transitionError(state, event, ErrorIllegalTransition, "unknown event")
	}
}

func startOperation(state *State, action OperationKind, event Event, effects *[]Effect) error {
	if state.Deleted {
		return transitionError(state, event, ErrorServiceDestroyed, "service has been destroyed")
	}
	if state.Operation != nil && isActive(state.Operation.Status) {
		return transitionError(state, event, ErrorOperationInProgress, "another operation is active")
	}
	if !ValidOperationID(event.OperationID) {
		return transitionError(state, event, ErrorIllegalTransition, "operation id must be a non-empty op_ value")
	}
	if operationIDUsed(state, event.OperationID) {
		return transitionError(state, event, ErrorIllegalTransition, "operation id must be distinct from previous operations")
	}
	if action == OperationScale && event.Replicas < 1 {
		return transitionError(state, event, ErrorInvalidScale, "replicas must be at least one")
	}
	if event.PurgeData && action != OperationDestroy {
		return transitionError(state, event, ErrorIllegalTransition, "purge_data is only valid for destroy")
	}
	if requiresActiveRelease(action) && state.ActiveRelease == "" {
		return transitionError(state, event, ErrorIllegalTransition, "operation requires an active release")
	}
	target := event.Release
	switch action {
	case OperationDeploy, OperationBuild:
		if target == "" {
			target = state.CandidateRelease
		}
	case OperationConfigChange, OperationRestart, OperationScale:
		if target == "" || target == state.ActiveRelease {
			return transitionError(state, event, ErrorIllegalTransition, "operation requires a new target release")
		}
	case OperationDestroy:
		if target != "" && target != state.ActiveRelease {
			return transitionError(state, event, ErrorIllegalTransition, "destroy must target the active release")
		}
		target = state.ActiveRelease
	case OperationRestore:
		if target != "" && target != state.ActiveRelease {
			return transitionError(state, event, ErrorIllegalTransition, "restore must target the active release")
		}
		target = state.ActiveRelease
	default:
	}
	if requiresTarget(action) && target == "" {
		return transitionError(state, event, ErrorIllegalTransition, "operation requires a target release")
	}
	replicas := event.Replicas
	if replicas < 1 {
		replicas = state.Replicas
	}
	if action != OperationDestroy && replicas < 1 {
		return transitionError(state, event, ErrorInvalidScale, "replicas must be at least one")
	}
	queueOperation(state, event, action, target, replicas, event.PurgeData && action == OperationDestroy, effects)
	return nil
}

func queueOperation(state *State, event Event, action OperationKind, target ReleaseID, replicas int, purgeData bool, effects *[]Effect) {
	op := &Operation{
		ID:             event.OperationID,
		Action:         action,
		Status:         OperationPending,
		Progress:       Progress{Stage: StageQueued},
		TargetRelease:  target,
		TargetReplicas: replicas,
		PurgeData:      purgeData,
		BackupID:       event.BackupID,
	}
	state.Operation = op
	state.LastFailure = ""
	state.UsedOperationIDs = append(state.UsedOperationIDs, event.OperationID)
	if action == OperationDestroy {
		state.CandidateRelease = ""
	} else if action != OperationRestore && target != "" {
		state.CandidateRelease = target
	}
	*effects = append(*effects, Effect{
		Kind:      EffectQueued,
		Release:   target,
		Stage:     StageQueued,
		Replicas:  replicas,
		PurgeData: purgeData,
	})
}

func requiresTarget(action OperationKind) bool {
	return action == OperationDeploy || action == OperationBuild || action == OperationRollback
}

func requiresActiveRelease(action OperationKind) bool {
	return action == OperationConfigChange || action == OperationRestart || action == OperationScale || action == OperationRestore
}

func operationIDUsed(state *State, id OperationID) bool {
	if id == "" {
		return true
	}
	for _, used := range state.UsedOperationIDs {
		if used == id {
			return true
		}
	}
	return false
}

func checkOperationMatch(op *Operation, event Event, state *State) error {
	if !ValidOperationID(op.ID) || !ValidOperationID(event.OperationID) || op.ID != event.OperationID {
		return transitionError(state, event, ErrorStaleOperation, "event does not match the target operation")
	}
	return nil
}

func advanceStage(state *State, event Event, effects *[]Effect) error {
	op := state.Operation
	if op == nil {
		return transitionError(state, event, ErrorOperationNotActive, "no operation to advance")
	}
	if err := checkOperationMatch(op, event, state); err != nil {
		return err
	}
	if !isActive(op.Status) {
		return transitionError(state, event, ErrorIllegalTransition, "operation is not active")
	}
	plan, ok := stagePlan(op.Action)
	if !ok {
		return transitionError(state, event, ErrorIllegalTransition, "operation has no stage plan")
	}
	current, ok := stageIndex(plan, op.Progress.Stage)
	if !ok {
		return transitionError(state, event, ErrorIllegalTransition, "current stage is not in the operation plan")
	}
	next := current + 1
	if next >= len(plan) || event.Stage != plan[next] {
		return transitionError(state, event, ErrorIllegalTransition, "stage is not the next legal stage")
	}
	op.Status = OperationRunning
	op.Progress.Stage = event.Stage
	if event.Current > 0 {
		op.Progress.Current = event.Current
	} else {
		op.Progress.Current = next
	}
	if event.Total > 0 {
		op.Progress.Total = event.Total
	} else {
		op.Progress.Total = len(plan) - 1
	}
	if point, ok := CommitPoint(op.Action); ok && event.Stage == point && op.Action != OperationDestroy {
		op.PreviousRelease = state.ActiveRelease
		op.PreviousHealthy = state.Healthy
		if op.TargetRelease != "" {
			state.ActiveRelease = op.TargetRelease
		}
		state.Healthy = true
		state.LastFailure = ""
	}
	*effects = append(*effects, stageEffect(op, event.Stage))
	return nil
}

func succeedOperation(state *State, event Event, effects *[]Effect) error {
	op := state.Operation
	if op == nil {
		return transitionError(state, event, ErrorOperationNotActive, "no operation to complete")
	}
	if err := checkOperationMatch(op, event, state); err != nil {
		return err
	}
	if !isActive(op.Status) {
		return transitionError(state, event, ErrorIllegalTransition, "operation is not active")
	}
	plan, ok := stagePlan(op.Action)
	if !ok {
		return transitionError(state, event, ErrorIllegalTransition, "operation has no stage plan")
	}
	if event.Stage != "" && event.Stage != op.Progress.Stage {
		return transitionError(state, event, ErrorIllegalTransition, "completion stage does not match operation stage")
	}
	if op.Progress.Stage != plan[len(plan)-1] {
		return transitionError(state, event, ErrorIncompleteOperation, "operation has not reached its final stage")
	}
	op.Status = OperationSucceeded
	op.Failure = ""
	op.Message = ""
	state.LastFailure = ""
	if op.Action == OperationDestroy {
		state.Deleted = true
		state.ActiveRelease = ""
		state.CandidateRelease = ""
		state.Replicas = 0
		state.Healthy = false
	} else {
		if op.TargetRelease != "" {
			state.ActiveRelease = op.TargetRelease
		}
		if op.TargetReplicas > 0 {
			state.Replicas = op.TargetReplicas
		}
		state.CandidateRelease = ""
		state.Healthy = true
	}
	*effects = append(*effects, Effect{
		Kind:    EffectCompleted,
		Release: op.TargetRelease,
		Stage:   op.Progress.Stage,
	})
	return nil
}

func failOperation(state *State, event Event, effects *[]Effect) error {
	op := state.Operation
	if op == nil {
		return transitionError(state, event, ErrorOperationNotActive, "no operation to fail")
	}
	if err := checkOperationMatch(op, event, state); err != nil {
		return err
	}
	if !isActive(op.Status) {
		return transitionError(state, event, ErrorIllegalTransition, "operation is not active")
	}
	reason := event.Failure
	if reason == "" {
		reason = failureForStage(op.Progress.Stage)
	}
	op.Status = OperationFailed
	op.Failure = reason
	op.Message = event.Message
	state.LastFailure = reason
	committed := Committed(*op)
	if op.Action != OperationDestroy && committed {
		state.ActiveRelease = op.PreviousRelease
		state.Healthy = op.PreviousHealthy
	}
	effect := Effect{
		Kind:     EffectCleanupPartial,
		Release:  op.TargetRelease,
		Stage:    op.Progress.Stage,
		Replicas: op.TargetReplicas,
	}
	*effects = append(*effects, effect)
	if committed && state.ActiveRelease != "" {
		*effects = append(*effects, Effect{
			Kind:    EffectReconcileActive,
			Release: state.ActiveRelease,
		})
	}
	return nil
}

func cancelOperation(state *State, event Event, effects *[]Effect) error {
	op := state.Operation
	if op == nil {
		return transitionError(state, event, ErrorOperationNotActive, "no operation to cancel")
	}
	if err := checkOperationMatch(op, event, state); err != nil {
		return err
	}
	if !isActive(op.Status) {
		return transitionError(state, event, ErrorOperationNotActive, "operation is not active")
	}
	if Committed(*op) {
		return transitionError(state, event, ErrorCancellationRejected, "operation has reached its commit point")
	}
	op.Status = OperationCancelled
	op.Failure = FailureCancelled
	op.Message = event.Message
	state.CandidateRelease = ""
	state.LastFailure = ""
	*effects = append(*effects, Effect{
		Kind:     EffectCleanupPartial,
		Release:  op.TargetRelease,
		Stage:    op.Progress.Stage,
		Replicas: op.TargetReplicas,
	})
	return nil
}

func retryOperation(state *State, event Event, effects *[]Effect) error {
	if state.Deleted {
		return transitionError(state, event, ErrorServiceDestroyed, "service has been destroyed")
	}
	op := state.Operation
	if op == nil || op.Status != OperationFailed {
		return transitionError(state, event, ErrorNoRetryableOperation, "no failed operation to retry")
	}
	if op.Action == OperationCancel || op.Action == OperationRetry {
		return transitionError(state, event, ErrorIllegalTransition, "operation cannot be retried")
	}
	event.BackupID = op.BackupID
	if !ValidOperationID(event.OperationID) || event.OperationID == op.ID || operationIDUsed(state, event.OperationID) {
		return transitionError(state, event, ErrorIllegalTransition, "retry requires a distinct new operation id")
	}
	target := op.TargetRelease
	if target == "" {
		target = state.CandidateRelease
	}
	if requiresTarget(op.Action) && target == "" {
		return transitionError(state, event, ErrorIllegalTransition, "operation requires a target release")
	}
	if requiresActiveRelease(op.Action) && state.ActiveRelease == "" {
		return transitionError(state, event, ErrorIllegalTransition, "operation requires an active release")
	}
	replicas := op.TargetReplicas
	if replicas < 1 {
		replicas = state.Replicas
	}
	if op.Action != OperationDestroy && replicas < 1 {
		return transitionError(state, event, ErrorInvalidScale, "replicas must be at least one")
	}
	queueOperation(state, event, op.Action, target, replicas, op.PurgeData && op.Action == OperationDestroy, effects)
	return nil
}

func recoverInterrupted(state *State, event Event, effects *[]Effect) error {
	op := state.Operation
	if op == nil {
		return transitionError(state, event, ErrorStaleOperation, "event does not match the target operation")
	}
	if err := checkOperationMatch(op, event, state); err != nil {
		return err
	}
	if !isActive(op.Status) {
		return nil
	}
	op.Status = OperationFailed
	op.Failure = FailureInterrupted
	if event.Message != "" {
		op.Message = event.Message
	} else {
		op.Message = "interrupted by control plane restart"
	}
	state.LastFailure = FailureInterrupted
	*effects = append(*effects, Effect{
		Kind:     EffectCleanupPartial,
		Release:  op.TargetRelease,
		Stage:    op.Progress.Stage,
		Replicas: op.TargetReplicas,
	})
	if state.ActiveRelease != "" {
		*effects = append(*effects, Effect{
			Kind:    EffectReconcileActive,
			Release: state.ActiveRelease,
		})
	}
	return nil
}

func setHealth(state *State, healthy bool, event Event) error {
	if state.Deleted {
		return transitionError(state, event, ErrorServiceDestroyed, "service has been destroyed")
	}
	if state.Operation != nil && isActive(state.Operation.Status) {
		return transitionError(state, event, ErrorIllegalTransition, "health changes during an active operation use failure events")
	}
	if state.ActiveRelease == "" {
		return transitionError(state, event, ErrorIllegalTransition, "health requires an active release")
	}
	state.Healthy = healthy
	return nil
}

func cloneState(state State) State {
	next := state
	if state.Operation != nil {
		op := *state.Operation
		next.Operation = &op
	}
	if state.UsedOperationIDs != nil {
		next.UsedOperationIDs = append([]OperationID(nil), state.UsedOperationIDs...)
	}
	return next
}

func isActive(status OperationStatus) bool {
	return status == OperationPending || status == OperationRunning
}

func stagePlan(action OperationKind) ([]Stage, bool) {
	switch action {
	case OperationDeploy, OperationBuild:
		return []Stage{StageQueued, StageBuild, StageStartup, StageHealthGate, StageRouteSwap, StageDrain, StageCleanup}, true
	case OperationRollback:
		return []Stage{StageQueued, StageStartup, StageHealthGate, StageRouteSwap, StageDrain, StageCleanup}, true
	case OperationConfigChange, OperationRestart:
		return []Stage{StageQueued, StageStartup, StageHealthGate, StageBackendCommit, StageDrain, StageCleanup}, true
	case OperationScale:
		return []Stage{StageQueued, StageBackendCommit, StageCleanup}, true
	case OperationDestroy:
		return []Stage{StageQueued, StageDestroy, StageCleanup}, true
	case OperationRestore:
		return []Stage{StageQueued, StageStartup, StageCleanup}, true
	default:
		return nil, false
	}
}

func stageIndex(plan []Stage, stage Stage) (int, bool) {
	for i, candidate := range plan {
		if candidate == stage {
			return i, true
		}
	}
	return 0, false
}

func stageEffect(op *Operation, stage Stage) Effect {
	effect := Effect{
		Kind:      EffectCleanup,
		Release:   op.TargetRelease,
		Stage:     stage,
		Replicas:  op.TargetReplicas,
		PurgeData: op.Action == OperationDestroy && op.PurgeData,
	}
	switch stage {
	case StageBuild:
		effect.Kind = EffectBuild
	case StageStartup:
		effect.Kind = EffectStartContainers
	case StageHealthGate:
		effect.Kind = EffectHealthCheck
	case StageRouteSwap:
		effect.Kind = EffectSwapRoutes
	case StageBackendCommit:
		effect.Kind = EffectCommitBackend
	case StageDrain:
		effect.Kind = EffectDrainOld
	case StageCleanup:
		effect.Kind = EffectCleanup
	case StageDestroy:
		effect.Kind = EffectDestroy
	default:
	}
	return effect
}

func statusForAction(action OperationKind) ServiceStatus {
	switch action {
	case OperationRollback:
		return ServiceRollingBack
	case OperationConfigChange, OperationRestart:
		return ServiceRestarting
	case OperationDestroy:
		return ServiceDestroying
	case OperationRestore:
		return ServiceRestarting
	case OperationDeploy, OperationBuild, OperationScale:
		return ServiceDeploying
	default:
		return ServiceDeploying
	}
}

func failureForStage(stage Stage) FailureReason {
	switch stage {
	case StageBuild:
		return FailureBuild
	case StageStartup:
		return FailureStartup
	case StageHealthGate:
		return FailureHealthGate
	case StageRouteSwap:
		return FailureRouteSwap
	case StageBackendCommit:
		return FailureBackend
	case StageCleanup:
		return FailureCleanup
	case StageDestroy:
		return FailureDestroy
	default:
		return FailureUnknown
	}
}

func transitionError(state *State, event Event, code ErrorCode, message string) error {
	err := &TransitionError{
		Code:    code,
		Action:  eventAction(event.Kind),
		Stage:   event.Stage,
		Event:   event.Kind,
		Message: message,
	}
	if state.Operation != nil {
		err.From = state.Operation.Status
		err.Action = state.Operation.Action
		err.Stage = state.Operation.Progress.Stage
	}
	return err
}

func eventAction(kind EventKind) OperationKind {
	switch kind {
	case EventDeploy:
		return OperationDeploy
	case EventBuild:
		return OperationBuild
	case EventConfigChange:
		return OperationConfigChange
	case EventRestart:
		return OperationRestart
	case EventScale:
		return OperationScale
	case EventRollback:
		return OperationRollback
	case EventDestroy:
		return OperationDestroy
	case EventRestore:
		return OperationRestore
	case EventCancel:
		return OperationCancel
	case EventRetry:
		return OperationRetry
	default:
		return ""
	}
}
