package reconciler

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/flotilla-paas/flotilla-core/internal/backend"
	"github.com/flotilla-paas/flotilla-core/internal/build"
	"github.com/flotilla-paas/flotilla-core/internal/lifecycle"
	"github.com/flotilla-paas/flotilla-core/internal/persistence"
	"github.com/flotilla-paas/flotilla-core/internal/store"
)

type operationSpec struct {
	eventKind lifecycle.EventKind
	stages    []lifecycle.Stage
}

type OperationOptions struct {
	RequestMetadata        string
	IdempotencyKey         store.IdempotencyKey
	IdempotencyFingerprint string
	RollbackOf             store.ReleaseID
	WebhookDedupeKeys      []store.WebhookDedupeKey
}

func firstOperationOptions(opts []OperationOptions) OperationOptions {
	if len(opts) > 0 {
		return opts[0]
	}
	return OperationOptions{}
}

var operationSpecs = map[lifecycle.OperationKind]operationSpec{
	lifecycle.OperationDeploy:       {eventKind: lifecycle.EventDeploy, stages: []lifecycle.Stage{lifecycle.StageQueued, lifecycle.StageBuild, lifecycle.StageStartup, lifecycle.StageHealthGate, lifecycle.StageRouteSwap, lifecycle.StageDrain, lifecycle.StageCleanup}},
	lifecycle.OperationBuild:        {eventKind: lifecycle.EventBuild, stages: []lifecycle.Stage{lifecycle.StageQueued, lifecycle.StageBuild, lifecycle.StageStartup, lifecycle.StageHealthGate, lifecycle.StageRouteSwap, lifecycle.StageDrain, lifecycle.StageCleanup}},
	lifecycle.OperationRollback:     {eventKind: lifecycle.EventRollback, stages: []lifecycle.Stage{lifecycle.StageQueued, lifecycle.StageStartup, lifecycle.StageHealthGate, lifecycle.StageRouteSwap, lifecycle.StageDrain, lifecycle.StageCleanup}},
	lifecycle.OperationConfigChange: {eventKind: lifecycle.EventConfigChange, stages: []lifecycle.Stage{lifecycle.StageQueued, lifecycle.StageStartup, lifecycle.StageHealthGate, lifecycle.StageBackendCommit, lifecycle.StageDrain, lifecycle.StageCleanup}},
	lifecycle.OperationRestart:      {eventKind: lifecycle.EventRestart, stages: []lifecycle.Stage{lifecycle.StageQueued, lifecycle.StageStartup, lifecycle.StageHealthGate, lifecycle.StageBackendCommit, lifecycle.StageDrain, lifecycle.StageCleanup}},
	lifecycle.OperationScale:        {eventKind: lifecycle.EventScale, stages: []lifecycle.Stage{lifecycle.StageQueued, lifecycle.StageBackendCommit, lifecycle.StageCleanup}},
	lifecycle.OperationDestroy:      {eventKind: lifecycle.EventDestroy, stages: []lifecycle.Stage{lifecycle.StageQueued, lifecycle.StageDestroy, lifecycle.StageCleanup}},
	lifecycle.OperationRestore:      {eventKind: lifecycle.EventRestore, stages: []lifecycle.Stage{lifecycle.StageQueued, lifecycle.StageStartup, lifecycle.StageCleanup}},
}

func eventKindForAction(action lifecycle.OperationKind) lifecycle.EventKind {
	if spec, ok := operationSpecs[action]; ok {
		return spec.eventKind
	}
	return lifecycle.EventStage
}

func operationStages(action lifecycle.OperationKind) []lifecycle.Stage {
	spec, ok := operationSpecs[action]
	if !ok {
		return nil
	}
	return spec.stages
}

func operationStatusActive(status lifecycle.OperationStatus) bool {
	return status == lifecycle.OperationPending || status == lifecycle.OperationRunning
}

func toLifecycleOperation(op *store.Operation) *lifecycle.Operation {
	if op == nil {
		return nil
	}
	progress := op.Progress
	if progress.Stage == "" {
		progress.Stage = op.Stage
	}
	return &lifecycle.Operation{
		ID:              op.ID,
		BackupID:        lifecycle.BackupID(op.BackupID),
		Action:          op.Kind,
		Status:          op.Status,
		Progress:        progress,
		Failure:         op.Failure,
		Message:         op.Message,
		TargetRelease:   lifecycle.ReleaseID(op.TargetReleaseID),
		PreviousRelease: lifecycle.ReleaseID(op.PreviousReleaseID),
		PreviousHealthy: op.PreviousHealthy,
		TargetReplicas:  op.TargetReplicas,
		PurgeData:       op.PurgeData,
	}
}

func (c *Controller) deferredWebhookOperation(ctx context.Context, op *store.Operation) (bool, error) {
	if op.Status != lifecycle.OperationPending || op.TargetReleaseID != "" {
		return false, nil
	}
	_, err := c.st.GetPendingWebhookDeployByOperation(ctx, op.ID)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	return false, err
}

func (c *Controller) lifecycleState(ctx context.Context, sv *store.Service, current *store.Operation) (lifecycle.State, error) {
	ops, err := c.st.ListOperations(ctx, store.OperationFilter{ServiceID: sv.ID})
	if err != nil {
		return lifecycle.State{}, err
	}
	state := lifecycle.State{
		ServiceID:     lifecycle.ServiceID(sv.ID),
		ActiveRelease: lifecycle.ReleaseID(sv.ActiveReleaseID),
		Replicas:      sv.Replicas,
		Healthy:       sv.ActiveReleaseID != "",
	}
	if sv.DesiredReleaseID != "" && sv.DesiredReleaseID != sv.ActiveReleaseID {
		state.CandidateRelease = lifecycle.ReleaseID(sv.DesiredReleaseID)
	}
	var latest *store.Operation
	for _, op := range ops {
		deferred, derr := c.deferredWebhookOperation(ctx, op)
		if derr != nil {
			return lifecycle.State{}, derr
		}
		state.UsedOperationIDs = append(state.UsedOperationIDs, op.ID)
		if deferred {
			continue
		}
		if latest == nil {
			latest = op
		}
	}
	if current != nil {
		state.Operation = toLifecycleOperation(current)
	} else if latest != nil {
		state.Operation = toLifecycleOperation(latest)
	}
	return state, nil
}

func (c *Controller) persistOperation(base *store.Operation, op *lifecycle.Operation, now time.Time) *store.Operation {
	next := *base
	next.BackupID = store.BackupID(op.BackupID)
	next.Kind = op.Action
	next.Status = op.Status
	next.Stage = op.Progress.Stage
	next.Progress = op.Progress
	next.TargetReleaseID = store.ReleaseID(op.TargetRelease)
	next.PreviousReleaseID = store.ReleaseID(op.PreviousRelease)
	next.PreviousHealthy = op.PreviousHealthy
	next.TargetReplicas = op.TargetReplicas
	next.PurgeData = op.PurgeData
	next.Failure = op.Failure
	next.Message = op.Message
	if op.Failure != "" {
		next.ErrorCode = lifecycle.ErrorCode(op.Failure)
	}
	next.UpdatedAt = now
	if next.Status == lifecycle.OperationRunning && next.StartedAt == nil {
		t := now
		next.StartedAt = &t
	}
	if !operationStatusActive(next.Status) && next.FinishedAt == nil {
		t := now
		next.FinishedAt = &t
	}
	return &next
}

func operationEventFor(op *store.Operation, kind lifecycle.EventKind, message string) *store.OperationEvent {
	ev := &store.OperationEvent{
		OperationID: op.ID,
		Kind:        kind,
		Stage:       op.Progress.Stage,
		Status:      op.Status,
		Progress:    op.Progress,
		ReleaseID:   op.TargetReleaseID,
		Replicas:    op.TargetReplicas,
		PurgeData:   op.PurgeData,
		Failure:     op.Failure,
		Message:     message,
		CreatedAt:   time.Now().UTC(),
	}
	if ev.Stage == "" {
		ev.Stage = lifecycle.StageQueued
	}
	if ev.Progress.Stage == "" {
		ev.Progress.Stage = ev.Stage
	}
	return ev
}

func (c *Controller) appendOperationEvent(ctx context.Context, op *store.Operation, kind lifecycle.EventKind, message string) error {
	return c.st.AppendOperationEvent(ctx, operationEventFor(op, kind, message))
}

func webhookDeliveries(serviceID store.ServiceID, opID lifecycle.OperationID, keys []store.WebhookDedupeKey, now time.Time) []*store.WebhookDelivery {
	deliveries := make([]*store.WebhookDelivery, 0, len(keys))
	for _, key := range keys {
		deliveries = append(deliveries, &store.WebhookDelivery{
			ServiceID:   serviceID,
			DedupeKey:   key,
			OperationID: opID,
			CreatedAt:   now,
		})
	}
	return deliveries
}

func (c *Controller) createOperationFromState(ctx context.Context, sv *store.Service, lc *lifecycle.Operation, opts OperationOptions, eventKind lifecycle.EventKind, message string) (*store.Operation, error) {
	now := time.Now().UTC()
	op := &store.Operation{
		ID:              lc.ID,
		ServiceID:       sv.ID,
		ProjectID:       sv.ProjectID,
		EnvironmentID:   sv.EnvironmentID,
		RollbackOf:      opts.RollbackOf,
		CreatedAt:       now,
		UpdatedAt:       now,
		RequestMetadata: opts.RequestMetadata,
	}
	op = c.persistOperation(op, lc, now)
	ev := operationEventFor(op, eventKind, message)
	var rec *store.IdempotencyRecord
	if opts.IdempotencyKey != "" {
		rec = &store.IdempotencyRecord{
			Key:         opts.IdempotencyKey,
			Fingerprint: opts.IdempotencyFingerprint,
			OperationID: op.ID,
			CreatedAt:   now,
			ExpiresAt:   now.Add(24 * time.Hour),
		}
	}
	deliveries := webhookDeliveries(sv.ID, op.ID, opts.WebhookDedupeKeys, now)
	type atomicOperationStore interface {
		CreateOperationWithEvent(context.Context, *store.Operation, *store.OperationEvent, *store.IdempotencyRecord) error
	}
	type atomicDeliveryStore interface {
		CreateOperationWithEventAndDeliveries(context.Context, *store.Operation, *store.OperationEvent, *store.IdempotencyRecord, []*store.WebhookDelivery) error
	}
	if len(deliveries) > 0 {
		if atomic, ok := c.st.(atomicDeliveryStore); ok {
			if err := atomic.CreateOperationWithEventAndDeliveries(ctx, op, ev, rec, deliveries); err != nil {
				return nil, err
			}
		} else {
			if err := c.st.CreateOperation(ctx, op); err != nil {
				return nil, err
			}
			if err := c.st.AppendOperationEvent(ctx, ev); err != nil {
				return nil, err
			}
			if rec != nil {
				if err := c.st.CreateIdempotencyRecord(ctx, rec); err != nil {
					return nil, err
				}
			}
			for _, d := range deliveries {
				if err := c.st.CreateWebhookDelivery(ctx, d); err != nil {
					return nil, err
				}
			}
		}
	} else if atomic, ok := c.st.(atomicOperationStore); ok {
		if err := atomic.CreateOperationWithEvent(ctx, op, ev, rec); err != nil {
			return nil, err
		}
	} else {
		if err := c.st.CreateOperation(ctx, op); err != nil {
			return nil, err
		}
		if err := c.st.AppendOperationEvent(ctx, ev); err != nil {
			return nil, err
		}
		if rec != nil {
			if err := c.st.CreateIdempotencyRecord(ctx, rec); err != nil {
				return nil, err
			}
		}
	}
	c.recordOperationLifecycle(ctx, op, store.EventStarted, message)
	return op, nil
}

func (c *Controller) StartDeploy(ctx context.Context, serviceID store.ServiceID, metadata string, opts ...OperationOptions) (*store.Operation, *store.Release, error) {
	options := firstOperationOptions(opts)
	if metadata != "" {
		options.RequestMetadata = metadata
	}
	unlock := c.lockService(serviceID)
	defer unlock()
	sv, err := c.st.GetService(ctx, serviceID)
	if err != nil {
		return nil, nil, err
	}
	return c.startDeployLocked(ctx, sv, options, lifecycle.OperationID(NewID("op")))
}

func (c *Controller) startDeployLocked(ctx context.Context, sv *store.Service, options OperationOptions, opID lifecycle.OperationID) (*store.Operation, *store.Release, error) {
	return c.startDeployWithOperationLocked(ctx, sv, options, opID, nil)
}

func promotionHistory(used []lifecycle.OperationID, promoted lifecycle.OperationID) []lifecycle.OperationID {
	out := make([]lifecycle.OperationID, 0, len(used))
	for _, opID := range used {
		if opID != promoted {
			out = append(out, opID)
		}
	}
	return out
}

func (c *Controller) startDeployWithOperationLocked(ctx context.Context, sv *store.Service, options OperationOptions, opID lifecycle.OperationID, queued *store.Operation) (*store.Operation, *store.Release, error) {
	relID := store.ReleaseID(NewID("rel"))
	rel := &store.Release{
		ID:        relID,
		ServiceID: sv.ID,
		Source:    sv.Source,
		Status:    store.ReleasePending,
		CreatedAt: time.Now().UTC(),
	}
	switch sv.Source {
	case store.SourceImage:
		rel.Image = sv.Image
		rel.Status = store.ReleaseBuilt
	case store.SourceGit:
		rel.Image = fmt.Sprintf("flotilla/%s:%s", sv.Slug, relID)
		rel.Status = store.ReleaseBuilding
	default:
		return nil, nil, fmt.Errorf("%w: unknown source %q", ErrValidation, sv.Source)
	}
	if err := c.captureReleaseSnapshot(ctx, sv, rel); err != nil {
		return nil, rel, err
	}
	state, err := c.lifecycleState(ctx, sv, nil)
	if err != nil {
		return nil, rel, err
	}
	if queued != nil {
		if queued.ID != opID || queued.ServiceID != sv.ID || queued.Status != lifecycle.OperationPending || queued.TargetReleaseID != "" {
			return nil, rel, fmt.Errorf("%w: queued operation cannot be promoted", store.ErrInvalidOperationID)
		}
		state.UsedOperationIDs = promotionHistory(state.UsedOperationIDs, opID)
	}
	event := lifecycle.Event{
		Kind:        lifecycle.EventDeploy,
		OperationID: opID,
		Stage:       lifecycle.StageQueued,
		Release:     lifecycle.ReleaseID(relID),
		Replicas:    sv.Replicas,
	}
	next, _, err := lifecycle.Transition(state, event)
	if err != nil {
		return nil, rel, err
	}
	if err := c.st.CreateRelease(ctx, rel); err != nil {
		return nil, rel, err
	}
	var op *store.Operation
	if queued != nil {
		base := *queued
		op = c.persistOperation(&base, next.Operation, time.Now().UTC())
		if err := c.st.UpdateOperation(ctx, op); err != nil {
			return nil, rel, err
		}
	} else {
		op, err = c.createOperationFromState(ctx, sv, next.Operation, options, lifecycle.EventDeploy, "deploy queued")
		if err != nil {
			return nil, rel, err
		}
	}
	if err := c.st.SetDesiredRelease(ctx, sv, rel); err != nil {
		c.Logf("set desired release %s failed: %v", rel.ID, err)
	}
	go c.executeOperation(op.ID)
	return op, rel, nil
}

func pendingWebhookOperation(sv *store.Service, pending *store.PendingWebhookDeploy) *store.Operation {
	now := pending.CreatedAt
	if now.IsZero() {
		now = time.Now().UTC()
	}
	return &store.Operation{
		ID:              pending.OperationID,
		ServiceID:       sv.ID,
		ProjectID:       sv.ProjectID,
		EnvironmentID:   sv.EnvironmentID,
		Kind:            lifecycle.OperationDeploy,
		Status:          lifecycle.OperationPending,
		Stage:           lifecycle.StageQueued,
		Progress:        lifecycle.Progress{Stage: lifecycle.StageQueued},
		TargetReplicas:  sv.Replicas,
		RequestMetadata: pending.RequestMetadata,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
}

func (c *Controller) operationForDelivery(ctx context.Context, sv *store.Service, record *store.WebhookDelivery) (*store.Operation, error) {
	op, err := c.st.GetOperation(ctx, record.OperationID)
	if err == nil {
		if op.ServiceID != sv.ID {
			return nil, store.ErrNotFound
		}
		return op, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	pending, perr := c.st.GetPendingWebhookDeployByOperation(ctx, record.OperationID)
	if perr != nil {
		return nil, perr
	}
	if pending.ServiceID != sv.ID {
		return nil, store.ErrNotFound
	}
	return pendingWebhookOperation(sv, pending), nil
}

func (c *Controller) StartWebhookDeploy(ctx context.Context, serviceID store.ServiceID, metadata string, options OperationOptions) (*store.Operation, error) {
	if metadata != "" {
		options.RequestMetadata = metadata
	}
	unlock := c.lockService(serviceID)
	defer unlock()
	sv, err := c.st.GetService(ctx, serviceID)
	if err != nil {
		return nil, err
	}
	for _, key := range options.WebhookDedupeKeys {
		record, derr := c.st.GetWebhookDelivery(ctx, serviceID, key)
		if derr == nil {
			return c.operationForDelivery(ctx, sv, record)
		}
		if !errors.Is(derr, store.ErrNotFound) {
			return nil, derr
		}
	}
	opID := lifecycle.OperationID(NewID("op"))
	op, _, err := c.startDeployLocked(ctx, sv, options, opID)
	if err == nil {
		return op, nil
	}
	if !errors.Is(err, lifecycle.ErrOperationInProgress) {
		if errors.Is(err, store.ErrConflict) {
			for _, key := range options.WebhookDedupeKeys {
				record, derr := c.st.GetWebhookDelivery(ctx, serviceID, key)
				if derr == nil {
					return c.operationForDelivery(ctx, sv, record)
				}
				if !errors.Is(derr, store.ErrNotFound) {
					return nil, derr
				}
			}
		}
		return nil, err
	}
	now := time.Now().UTC()
	queued := &store.Operation{
		ID:              opID,
		ServiceID:       sv.ID,
		ProjectID:       sv.ProjectID,
		EnvironmentID:   sv.EnvironmentID,
		Kind:            lifecycle.OperationDeploy,
		Status:          lifecycle.OperationPending,
		Stage:           lifecycle.StageQueued,
		Progress:        lifecycle.Progress{Stage: lifecycle.StageQueued},
		TargetReplicas:  sv.Replicas,
		RequestMetadata: options.RequestMetadata,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	ev := operationEventFor(queued, lifecycle.EventDeploy, "deploy queued")
	pending := &store.PendingWebhookDeploy{
		ServiceID:       sv.ID,
		OperationID:     opID,
		Metadata:        metadata,
		RequestMetadata: options.RequestMetadata,
		CreatedAt:       now,
	}
	deliveries := webhookDeliveries(sv.ID, opID, options.WebhookDedupeKeys, now)
	if err := c.st.CreatePendingWebhookDeploy(ctx, queued, ev, pending, deliveries); err != nil {
		if errors.Is(err, store.ErrConflict) {
			for _, key := range options.WebhookDedupeKeys {
				record, derr := c.st.GetWebhookDelivery(ctx, serviceID, key)
				if derr == nil {
					return c.operationForDelivery(ctx, sv, record)
				}
				if !errors.Is(derr, store.ErrNotFound) {
					return nil, derr
				}
			}
		}
		return nil, err
	}
	c.recordOperationLifecycle(ctx, queued, store.EventStarted, "deploy queued")
	return queued, nil
}

func (c *Controller) promotePendingWebhook(ctx context.Context, serviceID store.ServiceID) {
	for {
		if _, err := c.st.GetPendingWebhookDeploy(ctx, serviceID); err != nil {
			if !errors.Is(err, store.ErrNotFound) {
				c.logf("get pending webhook %s: %v", serviceID, err)
			}
			return
		}
		unlock := c.lockService(serviceID)
		pending, err := c.st.GetPendingWebhookDeploy(ctx, serviceID)
		if err != nil {
			unlock()
			if !errors.Is(err, store.ErrNotFound) {
				c.logf("get pending webhook %s: %v", serviceID, err)
			}
			return
		}
		queued, oerr := c.st.GetOperation(ctx, pending.OperationID)
		if oerr != nil && !errors.Is(oerr, store.ErrNotFound) {
			unlock()
			c.logf("get pending webhook operation %s: %v", pending.OperationID, oerr)
			return
		}
		if oerr == nil && (queued.Status != lifecycle.OperationPending || queued.TargetReleaseID != "") {
			if derr := c.st.DeletePendingWebhookDeploy(ctx, serviceID, pending.OperationID); derr != nil {
				unlock()
				c.logf("delete promoted pending webhook %s: %v", pending.OperationID, derr)
				return
			}
			unlock()
			continue
		}
		sv, err := c.st.GetService(ctx, serviceID)
		if err != nil {
			unlock()
			if !errors.Is(err, store.ErrNotFound) {
				c.logf("get service for pending webhook %s: %v", serviceID, err)
			}
			return
		}
		options := OperationOptions{RequestMetadata: pending.RequestMetadata}
		if pending.Metadata != "" {
			options.RequestMetadata = pending.Metadata
		}
		if queued != nil {
			_, _, err = c.startDeployWithOperationLocked(ctx, sv, options, pending.OperationID, queued)
		} else {
			_, _, err = c.startDeployLocked(ctx, sv, options, pending.OperationID)
		}
		if err != nil {
			unlock()
			if !errors.Is(err, lifecycle.ErrOperationInProgress) {
				c.logf("start pending webhook deploy %s: %v", pending.OperationID, err)
			}
			return
		}
		if derr := c.st.DeletePendingWebhookDeploy(ctx, serviceID, pending.OperationID); derr != nil {
			unlock()
			c.logf("delete promoted pending webhook %s: %v", pending.OperationID, derr)
			return
		}
		unlock()
		return
	}
}

func (c *Controller) StartScale(ctx context.Context, serviceID store.ServiceID, replicas int, opts ...OperationOptions) (*store.Operation, error) {
	options := firstOperationOptions(opts)
	if replicas < 1 {
		return nil, fmt.Errorf("%w: replicas must be >= 1", ErrValidation)
	}
	unlock := c.lockService(serviceID)
	defer unlock()
	sv, err := c.st.GetService(ctx, serviceID)
	if err != nil {
		return nil, err
	}
	baseID := sv.ActiveReleaseID
	if baseID == "" {
		baseID = sv.DesiredReleaseID
	}
	if baseID == "" {
		return nil, fmt.Errorf("%w: service has no deployed release", ErrValidation)
	}
	base, err := c.st.GetRelease(ctx, baseID)
	if err != nil {
		return nil, err
	}
	if base.Status == store.ReleaseFailed || base.Status == store.ReleasePending || base.Status == store.ReleaseBuilding {
		return nil, fmt.Errorf("%w: release %s is not deployable", ErrValidation, base.ID)
	}
	target := c.copyRelease(base)
	target.Replicas = replicas
	state, err := c.lifecycleState(ctx, sv, nil)
	if err != nil {
		return nil, err
	}
	opID := lifecycle.OperationID(NewID("op"))
	event := lifecycle.Event{
		Kind:        lifecycle.EventScale,
		OperationID: opID,
		Stage:       lifecycle.StageQueued,
		Release:     lifecycle.ReleaseID(target.ID),
		Replicas:    replicas,
	}
	next, _, err := lifecycle.Transition(state, event)
	if err != nil {
		return nil, err
	}
	if err := c.st.CreateRelease(ctx, target); err != nil {
		return nil, err
	}
	op, err := c.createOperationFromState(ctx, sv, next.Operation, options, lifecycle.EventScale, fmt.Sprintf("scale to %d replicas", replicas))
	if err != nil {
		return nil, err
	}
	go c.executeOperation(op.ID)
	return op, nil
}

func (c *Controller) StartRollback(ctx context.Context, serviceID store.ServiceID, releaseID store.ReleaseID, opts ...OperationOptions) (*store.Operation, error) {
	options := firstOperationOptions(opts)
	unlock := c.lockService(serviceID)
	defer unlock()
	sv, err := c.st.GetService(ctx, serviceID)
	if err != nil {
		return nil, err
	}
	rel, err := c.st.GetRelease(ctx, releaseID)
	if err != nil {
		return nil, err
	}
	if rel.ServiceID != serviceID {
		return nil, fmt.Errorf("%w: release %s does not belong to service %s", ErrValidation, releaseID, serviceID)
	}
	switch rel.Status {
	case store.ReleaseFailed, store.ReleasePending, store.ReleaseBuilding:
		return nil, fmt.Errorf("%w: release %s is not deployable", ErrValidation, rel.ID)
	case store.ReleaseBuilt, store.ReleaseActive, store.ReleaseInactive:
	default:
		return nil, fmt.Errorf("%w: release %s has unknown status", ErrValidation, rel.ID)
	}
	if rel.EnvSnapshot == "" {
		return nil, fmt.Errorf("%w: release %s has no env snapshot", ErrValidation, rel.ID)
	}
	if _, err := c.envFromSnapshot(rel.EnvSnapshot); err != nil {
		return nil, fmt.Errorf("%w: release %s has unusable env snapshot: %v", ErrValidation, rel.ID, err)
	}
	if _, err := c.attachmentSnapshotList(rel); err != nil {
		return nil, fmt.Errorf("%w: release %s has unusable attachment snapshot: %v", ErrValidation, rel.ID, err)
	}
	target := c.copyRelease(rel)
	target.RollbackOf = rel.ID
	replicas := sv.Replicas
	if rel.Replicas > 0 {
		replicas = rel.Replicas
	}
	state, err := c.lifecycleState(ctx, sv, nil)
	if err != nil {
		return nil, err
	}
	opID := lifecycle.OperationID(NewID("op"))
	event := lifecycle.Event{
		Kind:        lifecycle.EventRollback,
		OperationID: opID,
		Stage:       lifecycle.StageQueued,
		Release:     lifecycle.ReleaseID(target.ID),
		Replicas:    replicas,
	}
	next, _, err := lifecycle.Transition(state, event)
	if err != nil {
		return nil, err
	}
	if err := c.st.CreateRelease(ctx, target); err != nil {
		return nil, err
	}
	options.RollbackOf = rel.ID
	op, err := c.createOperationFromState(ctx, sv, next.Operation, options, lifecycle.EventRollback, "rollback queued")
	if err != nil {
		return nil, err
	}
	if err := c.st.SetDesiredRelease(ctx, sv, target); err != nil {
		c.Logf("set desired release %s failed: %v", target.ID, err)
	}
	go c.executeOperation(op.ID)
	return op, nil
}

func (c *Controller) StartDestroy(ctx context.Context, serviceID store.ServiceID, purgeData bool, opts ...OperationOptions) (*store.Operation, error) {
	options := firstOperationOptions(opts)
	unlock := c.lockService(serviceID)
	defer unlock()
	sv, err := c.st.GetService(ctx, serviceID)
	if err != nil {
		return nil, err
	}
	if sv.Type == store.TypeDatabase && !purgeData {
		return nil, fmt.Errorf("%w: database destroy requires purge_data=true", ErrValidation)
	}
	state, err := c.lifecycleState(ctx, sv, nil)
	if err != nil {
		return nil, err
	}
	opID := lifecycle.OperationID(NewID("op"))
	event := lifecycle.Event{
		Kind:        lifecycle.EventDestroy,
		OperationID: opID,
		Stage:       lifecycle.StageQueued,
		Replicas:    sv.Replicas,
		PurgeData:   purgeData,
	}
	next, _, err := lifecycle.Transition(state, event)
	if err != nil {
		return nil, err
	}
	op, err := c.createOperationFromState(ctx, sv, next.Operation, options, lifecycle.EventDestroy, "destroy queued")
	if err != nil {
		return nil, err
	}
	go c.executeOperation(op.ID)
	return op, nil
}

func (c *Controller) RetryOperation(ctx context.Context, opID lifecycle.OperationID, opts ...OperationOptions) (*store.Operation, error) {
	options := firstOperationOptions(opts)
	initial, err := c.st.GetOperation(ctx, opID)
	if err != nil {
		return nil, err
	}
	unlock := c.lockService(initial.ServiceID)
	defer unlock()
	op, err := c.st.GetOperation(ctx, opID)
	if err != nil {
		return nil, err
	}
	sv, err := c.st.GetService(ctx, op.ServiceID)
	if err != nil {
		return nil, err
	}
	state, err := c.lifecycleState(ctx, sv, nil)
	if err != nil {
		return nil, err
	}
	if state.Operation == nil || state.Operation.ID != opID {
		if state.Operation != nil && operationStatusActive(state.Operation.Status) {
			return nil, lifecycle.ErrOperationInProgress
		}
		return nil, lifecycle.ErrNoRetryableOperation
	}
	newID := lifecycle.OperationID(NewID("op"))
	if options.RollbackOf == "" {
		options.RollbackOf = op.RollbackOf
	}
	next, _, err := lifecycle.Transition(state, lifecycle.Event{
		Kind:        lifecycle.EventRetry,
		OperationID: newID,
	})
	if err != nil {
		return nil, err
	}
	queued := next.Operation
	if queued.TargetRelease != "" && (op.Kind == lifecycle.OperationDeploy || op.Kind == lifecycle.OperationBuild || op.Kind == lifecycle.OperationScale || op.Kind == lifecycle.OperationConfigChange || op.Kind == lifecycle.OperationRestart || op.Kind == lifecycle.OperationRollback) {
		if rel, rerr := c.st.GetRelease(ctx, store.ReleaseID(queued.TargetRelease)); rerr == nil {
			if rel.Source == store.SourceGit && (op.Kind == lifecycle.OperationDeploy || op.Kind == lifecycle.OperationBuild) {
				rel.Status = store.ReleaseBuilding
			} else {
				rel.Status = store.ReleaseBuilt
			}
			rel.Message = ""
			if uerr := c.st.UpdateRelease(ctx, rel); uerr != nil {
				return nil, uerr
			}
		}
	}
	created, err := c.createOperationFromState(ctx, sv, queued, options, eventKindForAction(queued.Action), "retry queued")
	if err != nil {
		return nil, err
	}
	if created.Kind == lifecycle.OperationDeploy || created.Kind == lifecycle.OperationBuild || created.Kind == lifecycle.OperationScale || created.Kind == lifecycle.OperationConfigChange || created.Kind == lifecycle.OperationRestart || created.Kind == lifecycle.OperationRollback {
		if err := c.st.SetDesiredRelease(ctx, sv, &store.Release{ID: created.TargetReleaseID}); err != nil {
			c.Logf("set desired release %s failed: %v", created.TargetReleaseID, err)
		}
	}
	go c.executeOperation(created.ID)
	return created, nil
}

func (c *Controller) WaitOperation(ctx context.Context, opID lifecycle.OperationID) (*store.Operation, error) {
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		op, err := c.st.GetOperation(ctx, opID)
		if err != nil {
			return nil, err
		}
		if !operationStatusActive(op.Status) {
			if op.Status != lifecycle.OperationSucceeded {
				if op.Message != "" {
					return op, fmt.Errorf("%s: %s", op.Failure, op.Message)
				}
				return op, fmt.Errorf("%s", op.Failure)
			}
			return op, nil
		}
		select {
		case <-ctx.Done():
			return op, ctx.Err()
		case <-ticker.C:
		}
	}
}

func (c *Controller) CancelOperation(ctx context.Context, opID lifecycle.OperationID) (*store.Operation, error) {
	initial, err := c.st.GetOperation(ctx, opID)
	if err != nil {
		return nil, err
	}
	unlock := c.lockService(initial.ServiceID)
	defer unlock()
	op, err := c.st.GetOperation(ctx, opID)
	if err != nil {
		return nil, err
	}
	sv, err := c.st.GetService(ctx, op.ServiceID)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
		sv = &store.Service{ID: op.ServiceID, ProjectID: op.ProjectID, EnvironmentID: op.EnvironmentID}
	}
	state, err := c.lifecycleState(ctx, sv, op)
	if err != nil {
		return nil, err
	}
	next, _, err := lifecycle.Transition(state, lifecycle.Event{
		Kind:        lifecycle.EventCancel,
		OperationID: opID,
		Message:     "cancelled by user",
	})
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	updated := c.persistOperation(op, next.Operation, now)
	if updated.TargetReleaseID != "" && updated.TargetReleaseID != sv.ActiveReleaseID {
		if updated.Kind == lifecycle.OperationDeploy || updated.Kind == lifecycle.OperationBuild || updated.Kind == lifecycle.OperationScale {
			rel, rerr := c.st.GetRelease(ctx, updated.TargetReleaseID)
			if rerr != nil {
				c.logf("get cancelled release %s: %v", updated.TargetReleaseID, rerr)
			} else if rel.Status != store.ReleaseActive {
				rel.Message = "cancelled"
				if _, ferr := c.st.MarkReleaseFailed(ctx, rel); ferr != nil {
					c.logf("mark cancelled release %s failed: %v", rel.ID, ferr)
				} else {
					rel.Status = store.ReleaseFailed
				}
			}
		}
		if err := c.st.ClearFailedRelease(ctx, sv, &store.Release{ID: updated.TargetReleaseID}); err != nil {
			c.logf("clear cancelled release %s from service %s: %v", updated.TargetReleaseID, sv.ID, err)
		}
	}
	if err := c.appendOperationEvent(ctx, updated, lifecycle.EventCancel, "cancelled by user"); err != nil {
		return nil, err
	}
	if err := c.st.UpdateOperation(ctx, updated); err != nil {
		return nil, err
	}
	if derr := c.st.DeletePendingWebhookDeploy(ctx, updated.ServiceID, updated.ID); derr != nil {
		c.logf("delete cancelled pending webhook %s: %v", updated.ID, derr)
	}
	c.recordOperationLifecycle(ctx, updated, store.EventAborted, "cancelled by user")
	return updated, nil
}

func (c *Controller) advanceStage(ctx context.Context, opID lifecycle.OperationID, stage lifecycle.Stage) (*store.Operation, error) {
	initial, err := c.st.GetOperation(ctx, opID)
	if err != nil {
		return nil, err
	}
	unlock := c.lockService(initial.ServiceID)
	defer unlock()
	op, err := c.st.GetOperation(ctx, opID)
	if err != nil {
		return nil, err
	}
	if !operationStatusActive(op.Status) {
		return op, nil
	}
	sv, err := c.st.GetService(ctx, op.ServiceID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return op, fmt.Errorf("%w: service no longer exists", lifecycle.ErrIllegalTransition)
		}
		return nil, err
	}
	state, err := c.lifecycleState(ctx, sv, op)
	if err != nil {
		return nil, err
	}
	next, _, err := lifecycle.Transition(state, lifecycle.Event{
		Kind:        lifecycle.EventStage,
		OperationID: opID,
		Stage:       stage,
	})
	if err != nil {
		return op, err
	}
	now := time.Now().UTC()
	updated := c.persistOperation(op, next.Operation, now)
	if err := c.st.UpdateOperation(ctx, updated); err != nil {
		return nil, err
	}
	if err := c.appendOperationEvent(ctx, updated, lifecycle.EventStage, ""); err != nil {
		return nil, err
	}
	return updated, nil
}

func (c *Controller) executeOperation(opID lifecycle.OperationID) {
	ctx := context.Background()
	op, err := c.st.GetOperation(ctx, opID)
	if err != nil {
		return
	}
	if op.Status == lifecycle.OperationCancelled {
		c.cleanupCancelled(ctx, opID)
		return
	}
	if !operationStatusActive(op.Status) {
		return
	}
	stages := operationStages(op.Kind)
	for _, stage := range stages[1:] {
		current, gerr := c.st.GetOperation(ctx, opID)
		if gerr != nil {
			return
		}
		if !operationStatusActive(current.Status) {
			if current.Status == lifecycle.OperationCancelled {
				c.cleanupCancelled(ctx, opID)
			}
			return
		}
		updated, aerr := c.advanceStage(ctx, opID, stage)
		if aerr != nil {
			c.failOperation(ctx, opID, failureForOperationStage(stage), aerr.Error())
			return
		}
		if updated == nil || !operationStatusActive(updated.Status) {
			if updated != nil && updated.Status == lifecycle.OperationCancelled {
				c.cleanupCancelled(ctx, opID)
			}
			return
		}
		if err := c.runStageEffect(ctx, updated, stage); err != nil {
			if errors.Is(err, errOperationStopped) {
				cur, gerr := c.st.GetOperation(ctx, opID)
				if gerr == nil && cur.Status == lifecycle.OperationCancelled {
					c.cleanupCancelled(ctx, opID)
				}
				return
			}
			c.failOperation(ctx, opID, failureForOperationStage(stage), err.Error())
			return
		}
		current, gerr = c.st.GetOperation(ctx, opID)
		if gerr != nil {
			return
		}
		if !operationStatusActive(current.Status) {
			if current.Status == lifecycle.OperationCancelled {
				c.cleanupCancelled(ctx, opID)
			}
			return
		}
	}
	c.succeedOperation(ctx, opID)
}

func deployEventKindForOperation(kind lifecycle.OperationKind) (store.EventKind, bool) {
	switch kind {
	case lifecycle.OperationDeploy, lifecycle.OperationBuild:
		return store.EventDeploy, true
	case lifecycle.OperationScale:
		return store.EventScale, true
	case lifecycle.OperationRollback:
		return store.EventRollback, true
	case lifecycle.OperationDestroy:
		return store.EventDestroy, true
	case lifecycle.OperationRestore:
		return store.EventRestart, true
	case lifecycle.OperationConfigChange, lifecycle.OperationRestart:
		return store.EventRestart, true
	default:
		return "", false
	}
}

func operationSuccessMessage(op *store.Operation) string {
	switch op.Kind {
	case lifecycle.OperationDeploy, lifecycle.OperationBuild:
		return "reconciled"
	case lifecycle.OperationScale:
		return fmt.Sprintf("now %d replicas", op.TargetReplicas)
	case lifecycle.OperationRollback:
		return "rolled back"
	case lifecycle.OperationDestroy:
		return "destroyed"
	case lifecycle.OperationRestore:
		return "restored"
	case lifecycle.OperationConfigChange, lifecycle.OperationRestart:
		return "config applied"
	default:
		return "succeeded"
	}
}

func (c *Controller) recordOperationLifecycle(ctx context.Context, op *store.Operation, status store.EventStatus, message string) {
	kind, ok := deployEventKindForOperation(op.Kind)
	if !ok {
		return
	}
	if op.Kind == lifecycle.OperationDestroy && status == store.EventSucceeded {
		return
	}
	releaseID := op.TargetReleaseID
	if op.Kind == lifecycle.OperationDestroy {
		releaseID = ""
	}
	c.event(context.WithoutCancel(ctx), op.ServiceID, releaseID, kind, status, message)
}

func failureForOperationStage(stage lifecycle.Stage) lifecycle.FailureReason {
	switch stage {
	case lifecycle.StageBuild:
		return lifecycle.FailureBuild
	case lifecycle.StageStartup:
		return lifecycle.FailureStartup
	case lifecycle.StageHealthGate:
		return lifecycle.FailureHealthGate
	case lifecycle.StageRouteSwap:
		return lifecycle.FailureRouteSwap
	case lifecycle.StageBackendCommit:
		return lifecycle.FailureBackend
	case lifecycle.StageDestroy:
		return lifecycle.FailureDestroy
	case lifecycle.StageCleanup:
		return lifecycle.FailureCleanup
	default:
		return lifecycle.FailureUnknown
	}
}

var errOperationStopped = errors.New("operation stopped")

func (c *Controller) runStageEffect(ctx context.Context, op *store.Operation, stage lifecycle.Stage) error {
	switch stage {
	case lifecycle.StageBuild:
		return c.performBuild(ctx, op)
	case lifecycle.StageStartup:
		if op.Kind == lifecycle.OperationRestore {
			return c.performRestore(ctx, op)
		}
		return nil
	case lifecycle.StageHealthGate:
		return c.performConverge(ctx, op)
	case lifecycle.StageRouteSwap:
		return c.commitRouteSwap(ctx, op)
	case lifecycle.StageBackendCommit:
		return c.commitBackend(ctx, op)
	case lifecycle.StageDestroy:
		return c.performDestroy(ctx, op)
	case lifecycle.StageDrain, lifecycle.StageCleanup:
		return nil
	default:
		return nil
	}
}

func (c *Controller) performBuild(ctx context.Context, op *store.Operation) error {
	if op.Kind != lifecycle.OperationDeploy && op.Kind != lifecycle.OperationBuild {
		return nil
	}
	rel, err := c.st.GetRelease(ctx, op.TargetReleaseID)
	if err != nil {
		return err
	}
	if rel.Source != store.SourceGit {
		return nil
	}
	if c.bld == nil {
		return fmt.Errorf("builder unavailable")
	}
	sv, serr := c.st.GetService(ctx, op.ServiceID)
	if serr != nil {
		return serr
	}
	logw := c.buildLogs.Writer(string(rel.ID))
	res, berr := c.bld.Build(ctx, build.Request{
		RepoURL:   sv.RepoURL,
		GitRef:    sv.GitRef,
		BuildPath: sv.BuildPath,
		Image:     rel.Image,
		StartCmd:  sv.StartCmd,
	}, logw)
	if berr != nil {
		rel.Status = store.ReleaseFailed
		rel.Message = berr.Error()
		if uerr := c.st.UpdateRelease(context.WithoutCancel(ctx), rel); uerr != nil {
			c.logf("mark build failure %s: %v", rel.ID, uerr)
		}
		c.buildLogs.Close(string(rel.ID))
		return berr
	}
	rel.GitCommit = res.GitCommit
	if res.ImageDigest != "" {
		rel.ImageDigest = res.ImageDigest
	}
	rel.Status = store.ReleaseBuilt
	if uerr := c.st.UpdateRelease(context.WithoutCancel(ctx), rel); uerr != nil {
		c.buildLogs.Close(string(rel.ID))
		return uerr
	}
	c.buildLogs.Close(string(rel.ID))
	return nil
}

func (c *Controller) performConverge(ctx context.Context, op *store.Operation) error {
	sv, err := c.st.GetService(ctx, op.ServiceID)
	if err != nil {
		return err
	}
	rel, rerr := c.st.GetRelease(ctx, op.TargetReleaseID)
	if rerr != nil {
		return rerr
	}
	switch op.Kind {
	case lifecycle.OperationDeploy, lifecycle.OperationBuild:
		if rel.Status == store.ReleaseFailed {
			return fmt.Errorf("release %s is not deployable", rel.ID)
		}
		if rel.EnvSnapshot == "" {
			if serr := c.captureReleaseSnapshot(ctx, sv, rel); serr != nil {
				return serr
			}
		}
		if rel.Status != store.ReleaseBuilt {
			rel.Status = store.ReleaseBuilt
		}
		if uerr := c.st.UpdateRelease(ctx, rel); uerr != nil {
			return uerr
		}
	case lifecycle.OperationRollback:
	case lifecycle.OperationConfigChange, lifecycle.OperationRestart:
	default:
		return nil
	}
	env, eerr := c.envFromSnapshot(rel.EnvSnapshot)
	if eerr != nil {
		return eerr
	}
	if rel.EnvSnapshot == "" {
		env, eerr = c.envMap(ctx, sv.ID)
		if eerr != nil {
			return eerr
		}
	}
	state, cerr := c.convergeRelease(ctx, sv, rel, env)
	if cerr != nil {
		return cerr
	}
	if state.ImageDigest != "" && rel.ImageDigest == "" && rel.Status != store.ReleaseActive {
		rel.ImageDigest = state.ImageDigest
		if uerr := c.st.UpdateRelease(ctx, rel); uerr != nil {
			return uerr
		}
	}
	return nil
}

func (c *Controller) commitRouteSwap(ctx context.Context, op *store.Operation) error {
	sv, err := c.st.GetService(ctx, op.ServiceID)
	if err != nil {
		return err
	}
	current, err := c.st.GetOperation(ctx, op.ID)
	if err != nil {
		return err
	}
	if !operationStatusActive(current.Status) {
		return errOperationStopped
	}
	switch op.Kind {
	case lifecycle.OperationDeploy, lifecycle.OperationBuild, lifecycle.OperationConfigChange, lifecycle.OperationRestart:
		rel, rerr := c.st.GetRelease(ctx, op.TargetReleaseID)
		if rerr != nil {
			return rerr
		}
		return c.promoteRelease(ctx, sv, rel)
	case lifecycle.OperationRollback:
		rel, rerr := c.st.GetRelease(ctx, op.TargetReleaseID)
		if rerr != nil {
			return rerr
		}
		return c.commitReleaseSnapshot(ctx, sv, rel)
	default:
		return nil
	}
}

func (c *Controller) commitBackend(ctx context.Context, op *store.Operation) error {
	current, err := c.st.GetOperation(ctx, op.ID)
	if err != nil {
		return err
	}
	if !operationStatusActive(current.Status) {
		return errOperationStopped
	}
	if op.Kind != lifecycle.OperationScale {
		return nil
	}
	sv, err := c.st.GetService(ctx, op.ServiceID)
	if err != nil {
		return err
	}
	relID := op.TargetReleaseID
	if relID == "" {
		relID = op.PreviousReleaseID
	}
	rel, err := c.st.GetRelease(ctx, relID)
	if err != nil {
		return err
	}
	if sv.Type == store.TypeWeb {
		if _, derr := c.EnsureDomain(ctx, sv); derr != nil {
			return derr
		}
	}
	env, err := c.envFromSnapshot(rel.EnvSnapshot)
	if err != nil {
		return err
	}
	if rel.EnvSnapshot == "" {
		env, err = c.envMap(ctx, sv.ID)
		if err != nil {
			return err
		}
	}
	if err := c.applySnapshotAttachments(ctx, sv, rel, env); err != nil {
		return err
	}
	intent, err := c.buildIntent(ctx, sv, rel, env)
	if err != nil {
		return err
	}
	intent.Replicas = op.TargetReplicas
	if err := c.be.Scale(ctx, intent); err != nil {
		return err
	}
	current, err = c.st.GetOperation(ctx, op.ID)
	if err != nil {
		return err
	}
	if !operationStatusActive(current.Status) {
		return errOperationStopped
	}
	return nil
}

func (c *Controller) performDestroy(ctx context.Context, op *store.Operation) error {
	current, err := c.st.GetOperation(ctx, op.ID)
	if err != nil {
		return err
	}
	if !operationStatusActive(current.Status) {
		return errOperationStopped
	}
	return c.be.Destroy(ctx, op.ServiceID)
}

func (c *Controller) failOperation(ctx context.Context, opID lifecycle.OperationID, reason lifecycle.FailureReason, message string) {
	initial, err := c.st.GetOperation(ctx, opID)
	if err != nil {
		return
	}
	unlock := c.lockService(initial.ServiceID)
	op, err := c.st.GetOperation(ctx, opID)
	if err != nil || !operationStatusActive(op.Status) {
		unlock()
		return
	}
	sv, err := c.st.GetService(ctx, op.ServiceID)
	var state lifecycle.State
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			unlock()
			return
		}
		used, uerr := c.st.ListOperations(ctx, store.OperationFilter{ServiceID: op.ServiceID})
		if uerr != nil {
			unlock()
			return
		}
		state = lifecycle.State{
			ServiceID:        lifecycle.ServiceID(op.ServiceID),
			Replicas:         op.TargetReplicas,
			Operation:        toLifecycleOperation(op),
			UsedOperationIDs: operationIDs(used),
		}
	} else {
		state, err = c.lifecycleState(ctx, sv, op)
		if err != nil {
			unlock()
			return
		}
	}
	committed := lifecycle.Committed(*toLifecycleOperation(op))
	next, _, err := lifecycle.Transition(state, lifecycle.Event{
		Kind:        lifecycle.EventFail,
		OperationID: opID,
		Failure:     reason,
		Message:     message,
	})
	if err != nil {
		unlock()
		return
	}
	now := time.Now().UTC()
	updated := c.persistOperation(op, next.Operation, now)
	if sv != nil {
		c.compensateFailedLocked(ctx, sv, updated, committed, message)
	}
	if err := c.appendOperationEvent(ctx, updated, lifecycle.EventFail, message); err != nil {
		c.logf("append fail event %s: %v", opID, err)
	}
	if err := c.st.UpdateOperation(ctx, updated); err != nil {
		c.logf("persist failed operation %s: %v", opID, err)
	}
	c.recordOperationLifecycle(ctx, updated, store.EventFailed, message)
	if sv != nil && committed && updated.PreviousReleaseID != "" {
		c.reconcileActiveRelease(ctx, updated.ServiceID, updated.PreviousReleaseID)
	}
	unlock()
	c.promotePendingWebhook(ctx, initial.ServiceID)
}

func (c *Controller) compensateFailedLocked(ctx context.Context, sv *store.Service, updated *store.Operation, committed bool, message string) {
	switch updated.Kind {
	case lifecycle.OperationDeploy, lifecycle.OperationBuild:
		if committed {
			c.restoreServiceReleaseLocked(ctx, sv, updated.PreviousReleaseID, updated.TargetReleaseID, true)
		} else {
			rel, rerr := c.st.GetRelease(ctx, updated.TargetReleaseID)
			if rerr != nil {
				c.logf("get failed release %s: %v", updated.TargetReleaseID, rerr)
			} else {
				rel.Message = message
				failed, ferr := c.st.MarkReleaseFailed(ctx, rel)
				if ferr != nil {
					c.logf("mark failed release %s: %v", rel.ID, ferr)
				} else if failed {
					rel.Status = store.ReleaseFailed
					c.clearFailedRelease(ctx, sv, rel)
				}
			}
		}
	case lifecycle.OperationRollback:
		if committed && updated.PreviousReleaseID != "" {
			if prev, perr := c.st.GetRelease(ctx, updated.PreviousReleaseID); perr == nil {
				if cerr := c.commitReleaseSnapshot(ctx, sv, prev); cerr != nil {
					c.logf("restore rollback release %s: %v", prev.ID, cerr)
				}
			}
		}
		if updated.TargetReleaseID != "" && updated.TargetReleaseID != updated.PreviousReleaseID {
			if target, terr := c.st.GetRelease(ctx, updated.TargetReleaseID); terr == nil && target.Status != store.ReleaseActive {
				target.Status = store.ReleaseFailed
				target.Message = message
				if uerr := c.st.UpdateRelease(ctx, target); uerr != nil {
					c.logf("mark rollback target %s failed: %v", target.ID, uerr)
				} else {
					target.Status = store.ReleaseFailed
					c.clearFailedRelease(ctx, sv, target)
				}
			}
		}
		if committed && updated.PreviousReleaseID != "" {
			if prev, perr := c.st.GetRelease(ctx, updated.PreviousReleaseID); perr == nil && prev.Status != store.ReleaseActive {
				prev.Status = store.ReleaseActive
				prev.Message = ""
				if uerr := c.st.UpdateRelease(ctx, prev); uerr != nil {
					c.logf("restore previous release %s: %v", prev.ID, uerr)
				}
			}
		}
	case lifecycle.OperationScale:
		if committed {
			c.restoreServiceReleaseLocked(ctx, sv, updated.PreviousReleaseID, updated.TargetReleaseID, false)
		}
		if updated.TargetReleaseID != "" && updated.TargetReleaseID != updated.PreviousReleaseID {
			c.markReleaseInactive(ctx, updated.TargetReleaseID, message)
		}
	case lifecycle.OperationConfigChange, lifecycle.OperationRestart:
		if committed {
			c.restoreServiceReleaseLocked(ctx, sv, updated.PreviousReleaseID, updated.TargetReleaseID, false)
		}
		if updated.TargetReleaseID != "" && updated.TargetReleaseID != updated.PreviousReleaseID {
			c.markReleaseInactive(ctx, updated.TargetReleaseID, message)
		}
		if rel, rerr := c.st.GetRelease(ctx, updated.TargetReleaseID); rerr == nil {
			c.clearFailedRelease(ctx, sv, rel)
		}
	case lifecycle.OperationRestore:
		c.recoverInterruptedRestore(ctx, sv, updated)
	case lifecycle.OperationDestroy, lifecycle.OperationCancel, lifecycle.OperationRetry:
	}
}

func (c *Controller) restoreServiceReleaseLocked(ctx context.Context, sv *store.Service, previousID, targetID store.ReleaseID, failTarget bool) {
	cur, err := c.st.GetService(ctx, sv.ID)
	if err != nil {
		return
	}
	cur.ActiveReleaseID = previousID
	cur.DesiredReleaseID = previousID
	if err := c.st.UpdateService(ctx, cur); err != nil {
		c.logf("restore service release %s: %v", sv.ID, err)
	}
	if previousID != "" {
		if prev, perr := c.st.GetRelease(ctx, previousID); perr == nil {
			if prev.Status != store.ReleaseActive {
				prev.Status = store.ReleaseActive
				prev.Message = ""
				if uerr := c.st.UpdateRelease(ctx, prev); uerr != nil {
					c.logf("restore previous release %s: %v", prev.ID, uerr)
				}
			}
		}
	}
	if failTarget && targetID != "" && targetID != previousID {
		if target, terr := c.st.GetRelease(ctx, targetID); terr == nil && target.Status != store.ReleaseFailed {
			target.Status = store.ReleaseFailed
			target.Message = "operation failed after commit"
			if uerr := c.st.UpdateRelease(ctx, target); uerr != nil {
				c.logf("mark target release %s failed: %v", target.ID, uerr)
			}
		}
	}
}

func (c *Controller) succeedOperation(ctx context.Context, opID lifecycle.OperationID) {
	initial, err := c.st.GetOperation(ctx, opID)
	if err != nil {
		return
	}
	unlock := c.lockService(initial.ServiceID)
	op, err := c.st.GetOperation(ctx, opID)
	if err != nil || !operationStatusActive(op.Status) {
		unlock()
		return
	}
	sv, err := c.st.GetService(ctx, op.ServiceID)
	if err != nil {
		unlock()
		return
	}
	state, err := c.lifecycleState(ctx, sv, op)
	if err != nil {
		unlock()
		return
	}
	next, _, err := lifecycle.Transition(state, lifecycle.Event{
		Kind:        lifecycle.EventSucceed,
		OperationID: opID,
		Stage:       op.Progress.Stage,
	})
	if err != nil {
		unlock()
		c.failOperation(ctx, opID, failureForOperationStage(op.Progress.Stage), err.Error())
		return
	}
	now := time.Now().UTC()
	updated := c.persistOperation(op, next.Operation, now)
	if ferr := c.finalizeSucceededLocked(ctx, sv, updated); ferr != nil {
		unlock()
		c.failOperation(ctx, opID, failureForOperationStage(op.Progress.Stage), ferr.Error())
		return
	}
	if err := c.appendOperationEvent(ctx, updated, lifecycle.EventSucceed, ""); err != nil {
		c.logf("append succeed event %s: %v", opID, err)
	}
	if err := c.st.UpdateOperation(ctx, updated); err != nil {
		unlock()
		c.logf("persist succeeded operation %s: %v", opID, err)
		return
	}
	c.recordOperationLifecycle(ctx, updated, store.EventSucceeded, operationSuccessMessage(updated))
	unlock()
	c.promotePendingWebhook(ctx, initial.ServiceID)
}

func (c *Controller) finalizeSucceededLocked(ctx context.Context, sv *store.Service, updated *store.Operation) error {
	switch updated.Kind {
	case lifecycle.OperationDeploy, lifecycle.OperationBuild:
		rel, rerr := c.st.GetRelease(ctx, updated.TargetReleaseID)
		if rerr != nil {
			return rerr
		}
		if rel.Status != store.ReleaseActive {
			if perr := c.promoteRelease(ctx, sv, rel); perr != nil {
				return perr
			}
		}
	case lifecycle.OperationScale:
		return c.finalizeScaleLocked(ctx, sv, updated)
	case lifecycle.OperationDestroy:
		deleteVolume := updated.PurgeData
		if !deleteVolume {
			if _, err := c.backupSpec(ctx, sv); err == nil {
				deleteVolume = true
			} else if !errors.Is(err, ErrValidation) {
				return err
			}
		}
		if deleteVolume {
			if err := c.be.DeleteVolume(ctx, backend.VolumeSpec{
				ServiceID: updated.ServiceID,
				Name:      persistence.VolumeName(updated.ServiceID),
			}); err != nil {
				return fmt.Errorf("delete destroyed service volume %s: %w", updated.ServiceID, err)
			}
		}
		if err := c.st.DeleteService(ctx, updated.ServiceID); err != nil {
			return fmt.Errorf("delete destroyed service %s: %w", updated.ServiceID, err)
		}
	case lifecycle.OperationRestore:
	case lifecycle.OperationRollback, lifecycle.OperationConfigChange, lifecycle.OperationRestart:
		if updated.TargetReleaseID != "" {
			rel, rerr := c.st.GetRelease(ctx, updated.TargetReleaseID)
			if rerr != nil {
				return rerr
			}
			if rel.Status != store.ReleaseActive {
				if perr := c.promoteRelease(ctx, sv, rel); perr != nil {
					return perr
				}
			}
		}
	case lifecycle.OperationCancel, lifecycle.OperationRetry:
	}
	return nil
}

func (c *Controller) finalizeScaleLocked(ctx context.Context, sv *store.Service, op *store.Operation) error {
	cur, err := c.st.GetService(ctx, sv.ID)
	if err != nil {
		return err
	}
	if op.PreviousReleaseID != "" && op.PreviousReleaseID != op.TargetReleaseID {
		if prev, perr := c.st.GetRelease(ctx, op.PreviousReleaseID); perr != nil {
			return perr
		} else if prev.Status != store.ReleaseInactive {
			prev.Status = store.ReleaseInactive
			if uerr := c.st.UpdateRelease(ctx, prev); uerr != nil {
				return uerr
			}
		}
	}
	if op.TargetReleaseID != "" {
		target, terr := c.st.GetRelease(ctx, op.TargetReleaseID)
		if terr != nil {
			return terr
		}
		target.Status = store.ReleaseActive
		target.Message = ""
		if uerr := c.st.UpdateRelease(ctx, target); uerr != nil {
			return uerr
		}
		cur.ActiveReleaseID = op.TargetReleaseID
		cur.DesiredReleaseID = op.TargetReleaseID
	}
	if op.TargetReplicas > 0 {
		cur.Replicas = op.TargetReplicas
	}
	if err := c.st.UpdateService(ctx, cur); err != nil {
		return err
	}
	return nil
}

func (c *Controller) cleanupCancelled(ctx context.Context, opID lifecycle.OperationID) {
	initial, err := c.st.GetOperation(ctx, opID)
	if err != nil {
		return
	}
	unlock := c.lockService(initial.ServiceID)
	op, err := c.st.GetOperation(ctx, opID)
	if err != nil || op.Status != lifecycle.OperationCancelled {
		unlock()
		return
	}
	ops, err := c.st.ListOperations(ctx, store.OperationFilter{ServiceID: op.ServiceID})
	if err != nil {
		unlock()
		return
	}
	for _, other := range ops {
		if other.ID == opID || !operationStatusActive(other.Status) {
			continue
		}
		deferred, derr := c.deferredWebhookOperation(ctx, other)
		if derr == nil && deferred {
			continue
		}
		unlock()
		return
	}
	sv, err := c.st.GetService(ctx, op.ServiceID)
	if err != nil {
		unlock()
		return
	}
	if op.Kind == lifecycle.OperationDeploy || op.Kind == lifecycle.OperationBuild || op.Kind == lifecycle.OperationScale {
		if op.TargetReleaseID != "" && op.TargetReleaseID != sv.ActiveReleaseID {
			if rel, rerr := c.st.GetRelease(ctx, op.TargetReleaseID); rerr == nil && rel.Status != store.ReleaseActive {
				rel.Status = store.ReleaseFailed
				rel.Message = "cancelled"
				if uerr := c.st.UpdateRelease(ctx, rel); uerr != nil {
					c.logf("mark cancelled release %s: %v", rel.ID, uerr)
				}
			}
		}
	}
	if sv.ActiveReleaseID != "" {
		c.reconcileActiveRelease(ctx, sv.ID, sv.ActiveReleaseID)
	} else if op.Kind == lifecycle.OperationDeploy || op.Kind == lifecycle.OperationBuild {
		if derr := c.be.Destroy(ctx, sv.ID); derr != nil {
			c.logf("cleanup cancelled deploy %s: %v", sv.ID, derr)
		}
	}
	unlock()
	c.promotePendingWebhook(ctx, initial.ServiceID)
}

func (c *Controller) reconcileActiveRelease(ctx context.Context, serviceID store.ServiceID, releaseID store.ReleaseID) {
	sv, err := c.st.GetService(ctx, serviceID)
	if err != nil {
		return
	}
	rel, err := c.st.GetRelease(ctx, releaseID)
	if err != nil {
		return
	}
	env, err := c.envFromSnapshot(rel.EnvSnapshot)
	if err != nil || len(env) == 0 {
		env, err = c.envMap(ctx, serviceID)
		if err != nil {
			c.logf("reconcile active %s env: %v", serviceID, err)
			return
		}
	}
	if _, err := c.convergeRelease(ctx, sv, rel, env); err != nil {
		c.logf("reconcile active release %s: %v", releaseID, err)
	}
}

func (c *Controller) LatestOperation(ctx context.Context, serviceID store.ServiceID) (*store.Operation, error) {
	ops, err := c.st.ListOperations(ctx, store.OperationFilter{ServiceID: serviceID})
	if err != nil {
		return nil, err
	}
	if len(ops) == 0 {
		return nil, store.ErrNotFound
	}
	return ops[0], nil
}
