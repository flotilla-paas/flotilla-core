package reconciler

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/flotilla-paas/flotilla-core/internal/lifecycle"
	"github.com/flotilla-paas/flotilla-core/internal/store"
)

func waitChannel(t *testing.T, ch <-chan struct{}, name string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %s", name)
	}
}

func TestCancelOperationBeforeCommitPreservesActiveRelease(t *testing.T) {
	ctx := context.Background()
	ctrl, be := newTestController(t)
	sv := newTestService(t, ctrl)
	first, err := ctrl.Deploy(ctx, sv.ID)
	if err != nil {
		t.Fatalf("first deploy: %v", err)
	}
	started := make(chan struct{})
	release := make(chan struct{})
	cleanup := make(chan struct{})
	var startOnce sync.Once
	be.onReconcile = func() {
		startOnce.Do(func() {
			close(started)
			<-release
		})
	}
	op, rel, err := ctrl.StartDeploy(ctx, sv.ID, "req-cancel")
	if err != nil {
		t.Fatalf("start deploy: %v", err)
	}
	waitChannel(t, started, "reconcile start")
	be.onReconcile = func() {
		select {
		case <-cleanup:
		default:
			close(cleanup)
		}
	}
	cancelled, err := ctrl.CancelOperation(ctx, op.ID)
	if err != nil {
		t.Fatalf("cancel operation: %v", err)
	}
	if cancelled.Status != lifecycle.OperationCancelled {
		t.Fatalf("cancelled status = %q, want cancelled", cancelled.Status)
	}
	close(release)
	waitChannel(t, cleanup, "cleanup reconcile")
	gotSvc, err := ctrl.Store().GetService(ctx, sv.ID)
	if err != nil {
		t.Fatalf("get service: %v", err)
	}
	if gotSvc.ActiveReleaseID != first.ID {
		t.Fatalf("active release = %q, want %q", gotSvc.ActiveReleaseID, first.ID)
	}
	if gotSvc.DesiredReleaseID != first.ID {
		t.Fatalf("desired release = %q, want %q", gotSvc.DesiredReleaseID, first.ID)
	}
	gotRel, err := ctrl.Store().GetRelease(ctx, rel.ID)
	if err != nil {
		t.Fatalf("get target release: %v", err)
	}
	if gotRel.Status == store.ReleaseActive {
		t.Fatalf("cancelled target became active")
	}
}

func TestCancelOperationAfterCommitRejected(t *testing.T) {
	ctx := context.Background()
	ctrl, be := newTestController(t)
	sv := newTestService(t, ctrl)
	if _, err := ctrl.Deploy(ctx, sv.ID); err != nil {
		t.Fatalf("deploy: %v", err)
	}
	started := make(chan struct{})
	release := make(chan struct{})
	be.onScale = func() {
		close(started)
		<-release
	}
	op, err := ctrl.StartScale(ctx, sv.ID, 3)
	if err != nil {
		t.Fatalf("start scale: %v", err)
	}
	waitChannel(t, started, "scale start")
	if _, err := ctrl.CancelOperation(ctx, op.ID); err == nil || (!errors.Is(err, lifecycle.ErrCancellationRejected) && !errors.Is(err, lifecycle.ErrConflict)) {
		t.Fatalf("cancel after commit error = %v, want cancellation rejected", err)
	}
	close(release)
	final, err := ctrl.WaitOperation(context.Background(), op.ID)
	if err != nil {
		t.Fatalf("wait scale: %v", err)
	}
	if final.Status != lifecycle.OperationSucceeded {
		t.Fatalf("scale status = %q, want succeeded", final.Status)
	}
	gotSvc, err := ctrl.Store().GetService(ctx, sv.ID)
	if err != nil {
		t.Fatalf("get service: %v", err)
	}
	if gotSvc.Replicas != 3 {
		t.Fatalf("replicas = %d, want 3", gotSvc.Replicas)
	}
}

func TestRecoverInterruptedOperationsPreservesCommittedReleaseAndRetryCreatesNew(t *testing.T) {
	ctx := context.Background()
	ctrl, be := newTestController(t)
	sv := newTestService(t, ctrl)
	first, err := ctrl.Deploy(ctx, sv.ID)
	if err != nil {
		t.Fatalf("first deploy: %v", err)
	}
	target := &store.Release{
		ID:        store.ReleaseID(NewID("rel")),
		ServiceID: sv.ID,
		Image:     "busybox:latest",
		Source:    store.SourceImage,
		Status:    store.ReleaseBuilt,
		CreatedAt: time.Now().UTC(),
	}
	if err := ctrl.Store().CreateRelease(ctx, target); err != nil {
		t.Fatalf("create target release: %v", err)
	}
	cur, err := ctrl.Store().GetService(ctx, sv.ID)
	if err != nil {
		t.Fatalf("get service: %v", err)
	}
	cur.DesiredReleaseID = target.ID
	if err := ctrl.Store().UpdateService(ctx, cur); err != nil {
		t.Fatalf("set desired: %v", err)
	}
	now := time.Now().UTC()
	started := now
	op := &store.Operation{
		ID:              lifecycle.OperationID(NewID("op")),
		ServiceID:       sv.ID,
		ProjectID:       sv.ProjectID,
		EnvironmentID:   sv.EnvironmentID,
		Kind:            lifecycle.OperationDeploy,
		Status:          lifecycle.OperationRunning,
		Stage:           lifecycle.StageHealthGate,
		Progress:        lifecycle.Progress{Stage: lifecycle.StageHealthGate, Current: 3, Total: 6},
		TargetReleaseID: target.ID,
		TargetReplicas:  sv.Replicas,
		CreatedAt:       now,
		UpdatedAt:       now,
		StartedAt:       &started,
	}
	if err := ctrl.Store().CreateOperation(ctx, op); err != nil {
		t.Fatalf("create operation: %v", err)
	}
	calls := be.reconcileCalls
	if err := ctrl.RecoverInterrupted(ctx); err != nil {
		t.Fatalf("recover: %v", err)
	}
	gotOp, err := ctrl.Store().GetOperation(ctx, op.ID)
	if err != nil {
		t.Fatalf("get operation: %v", err)
	}
	if gotOp.Status != lifecycle.OperationFailed || gotOp.Failure != lifecycle.FailureInterrupted || gotOp.ErrorCode != lifecycle.ErrorCode(lifecycle.FailureInterrupted) {
		t.Fatalf("recovered operation = %+v", gotOp)
	}
	if gotOp.Message == "" {
		t.Fatal("recovered operation missing message")
	}
	events, err := ctrl.Store().ListOperationEvents(ctx, op.ID, 0)
	if err != nil || len(events) == 0 || events[len(events)-1].Kind != lifecycle.EventRecover {
		t.Fatalf("recovery events = %+v err=%v", events, err)
	}
	gotSvc, err := ctrl.Store().GetService(ctx, sv.ID)
	if err != nil {
		t.Fatalf("get service: %v", err)
	}
	if gotSvc.ActiveReleaseID != first.ID {
		t.Fatalf("active release = %q, want %q", gotSvc.ActiveReleaseID, first.ID)
	}
	if gotSvc.DesiredReleaseID != first.ID {
		t.Fatalf("desired release = %q, want %q", gotSvc.DesiredReleaseID, first.ID)
	}
	gotTarget, err := ctrl.Store().GetRelease(ctx, target.ID)
	if err != nil {
		t.Fatalf("get target release: %v", err)
	}
	if gotTarget.Status == store.ReleaseActive {
		t.Fatalf("uncommitted target became active")
	}
	if be.reconcileCalls <= calls || be.reconcileIntent.ReleaseID != first.ID {
		t.Fatalf("recovery did not reconcile committed release: calls=%d intent=%s", be.reconcileCalls, be.reconcileIntent.ReleaseID)
	}
	retryOp, err := ctrl.RetryOperation(ctx, op.ID)
	if err != nil {
		t.Fatalf("retry operation: %v", err)
	}
	if retryOp.ID == op.ID {
		t.Fatal("retry reused operation id")
	}
	final, err := ctrl.WaitOperation(context.Background(), retryOp.ID)
	if err != nil {
		t.Fatalf("wait retry: %v", err)
	}
	if final.Status != lifecycle.OperationSucceeded {
		t.Fatalf("retry status = %q, want succeeded", final.Status)
	}
	gotSvc, err = ctrl.Store().GetService(ctx, sv.ID)
	if err != nil {
		t.Fatalf("get service after retry: %v", err)
	}
	if gotSvc.ActiveReleaseID != target.ID {
		t.Fatalf("active release after retry = %q, want %q", gotSvc.ActiveReleaseID, target.ID)
	}
}

func TestConcurrentOperationStartsRejected(t *testing.T) {
	ctx := context.Background()
	ctrl, be := newTestController(t)
	sv := newTestService(t, ctrl)
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	be.onReconcile = func() {
		once.Do(func() {
			close(started)
			<-release
		})
	}
	op, _, err := ctrl.StartDeploy(ctx, sv.ID, "")
	if err != nil {
		t.Fatalf("start first deploy: %v", err)
	}
	waitChannel(t, started, "first deploy start")
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, err := ctrl.StartDeploy(ctx, sv.ID, "")
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if !errors.Is(err, lifecycle.ErrOperationInProgress) {
			t.Fatalf("concurrent start error = %v, want operation in progress", err)
		}
	}
	close(release)
	if _, err := ctrl.WaitOperation(context.Background(), op.ID); err != nil {
		t.Fatalf("wait first deploy: %v", err)
	}
}

func TestRecoverInterruptedCommittedDeployRestoresPreviousRelease(t *testing.T) {
	ctx := context.Background()
	ctrl, be := newTestController(t)
	sv := newTestService(t, ctrl)
	first, err := ctrl.Deploy(ctx, sv.ID)
	if err != nil {
		t.Fatalf("first deploy: %v", err)
	}
	target := &store.Release{
		ID:        store.ReleaseID(NewID("rel")),
		ServiceID: sv.ID,
		Image:     "busybox:latest",
		Source:    store.SourceImage,
		Status:    store.ReleaseActive,
		CreatedAt: time.Now().UTC(),
	}
	if err := ctrl.Store().CreateRelease(ctx, target); err != nil {
		t.Fatalf("create target release: %v", err)
	}
	firstRel, err := ctrl.Store().GetRelease(ctx, first.ID)
	if err != nil {
		t.Fatalf("get first release: %v", err)
	}
	firstRel.Status = store.ReleaseInactive
	if err := ctrl.Store().UpdateRelease(ctx, firstRel); err != nil {
		t.Fatalf("deactivate first release: %v", err)
	}
	cur, err := ctrl.Store().GetService(ctx, sv.ID)
	if err != nil {
		t.Fatalf("get service: %v", err)
	}
	cur.ActiveReleaseID = target.ID
	cur.DesiredReleaseID = target.ID
	if err := ctrl.Store().UpdateService(ctx, cur); err != nil {
		t.Fatalf("promote target service: %v", err)
	}
	now := time.Now().UTC()
	op := &store.Operation{
		ID:                lifecycle.OperationID(NewID("op")),
		ServiceID:         sv.ID,
		ProjectID:         sv.ProjectID,
		EnvironmentID:     sv.EnvironmentID,
		Kind:              lifecycle.OperationDeploy,
		Status:            lifecycle.OperationRunning,
		Stage:             lifecycle.StageDrain,
		Progress:          lifecycle.Progress{Stage: lifecycle.StageDrain, Current: 4, Total: 6},
		TargetReleaseID:   target.ID,
		PreviousReleaseID: first.ID,
		TargetReplicas:    cur.Replicas,
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	if err := ctrl.Store().CreateOperation(ctx, op); err != nil {
		t.Fatalf("create operation: %v", err)
	}
	calls := be.reconcileCalls
	if err := ctrl.RecoverInterrupted(ctx); err != nil {
		t.Fatalf("recover: %v", err)
	}
	gotOp, err := ctrl.Store().GetOperation(ctx, op.ID)
	if err != nil {
		t.Fatalf("get operation: %v", err)
	}
	if gotOp.Status != lifecycle.OperationFailed || gotOp.Failure != lifecycle.FailureInterrupted {
		t.Fatalf("recovered operation = %+v", gotOp)
	}
	gotSvc, err := ctrl.Store().GetService(ctx, sv.ID)
	if err != nil {
		t.Fatalf("get service: %v", err)
	}
	if gotSvc.ActiveReleaseID != first.ID || gotSvc.DesiredReleaseID != first.ID {
		t.Fatalf("recovered service = %+v, want release %s", gotSvc, first.ID)
	}
	gotTarget, err := ctrl.Store().GetRelease(ctx, target.ID)
	if err != nil {
		t.Fatalf("get target release: %v", err)
	}
	if gotTarget.Status != store.ReleaseFailed {
		t.Fatalf("target release status = %q, want failed", gotTarget.Status)
	}
	gotFirst, err := ctrl.Store().GetRelease(ctx, first.ID)
	if err != nil {
		t.Fatalf("get first release: %v", err)
	}
	if gotFirst.Status != store.ReleaseActive {
		t.Fatalf("first release status = %q, want active", gotFirst.Status)
	}
	if be.reconcileCalls <= calls || be.reconcileIntent.ReleaseID != first.ID {
		t.Fatalf("recovery did not reconcile previous release: calls=%d intent=%s", be.reconcileCalls, be.reconcileIntent.ReleaseID)
	}
}

func TestRetryOlderFailedOperationRejectedWhileNewerActive(t *testing.T) {
	ctx := context.Background()
	ctrl, be := newTestController(t)
	sv := newTestService(t, ctrl)
	first, err := ctrl.Deploy(ctx, sv.ID)
	if err != nil {
		t.Fatalf("first deploy: %v", err)
	}
	now := time.Now().UTC()
	old := &store.Operation{
		ID:              lifecycle.OperationID(NewID("op")),
		ServiceID:       sv.ID,
		ProjectID:       sv.ProjectID,
		EnvironmentID:   sv.EnvironmentID,
		Kind:            lifecycle.OperationDeploy,
		Status:          lifecycle.OperationFailed,
		Stage:           lifecycle.StageCleanup,
		Progress:        lifecycle.Progress{Stage: lifecycle.StageCleanup},
		TargetReleaseID: first.ID,
		TargetReplicas:  sv.Replicas,
		CreatedAt:       now.Add(-time.Minute),
		UpdatedAt:       now.Add(-time.Minute),
	}
	if err := ctrl.Store().CreateOperation(ctx, old); err != nil {
		t.Fatalf("create old failed operation: %v", err)
	}
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	be.onReconcile = func() {
		once.Do(func() {
			close(started)
			<-release
		})
	}
	running, _, err := ctrl.StartDeploy(ctx, sv.ID, "")
	if err != nil {
		t.Fatalf("start active deploy: %v", err)
	}
	waitChannel(t, started, "active deploy start")
	before, err := ctrl.Store().ListOperations(ctx, store.OperationFilter{ServiceID: sv.ID})
	if err != nil {
		t.Fatalf("list operations before retry: %v", err)
	}
	if _, err := ctrl.RetryOperation(ctx, old.ID); !errors.Is(err, lifecycle.ErrOperationInProgress) {
		t.Fatalf("retry old operation error = %v, want operation in progress", err)
	}
	after, err := ctrl.Store().ListOperations(ctx, store.OperationFilter{ServiceID: sv.ID})
	if err != nil {
		t.Fatalf("list operations after retry: %v", err)
	}
	if len(after) != len(before) {
		t.Fatalf("operations after rejected retry = %d, want %d", len(after), len(before))
	}
	close(release)
	if _, err := ctrl.WaitOperation(context.Background(), running.ID); err != nil {
		t.Fatalf("wait active deploy: %v", err)
	}
}

func TestDestroyOperationPersistsPurgeData(t *testing.T) {
	ctx := context.Background()
	ctrl, be := newTestController(t)
	sv := newTestService(t, ctrl)
	op, err := ctrl.StartDestroy(ctx, sv.ID, true)
	if err != nil {
		t.Fatalf("start destroy: %v", err)
	}
	final, err := ctrl.WaitOperation(context.Background(), op.ID)
	if err != nil {
		t.Fatalf("wait destroy: %v", err)
	}
	if final.Status != lifecycle.OperationSucceeded {
		t.Fatalf("destroy status = %q, want succeeded", final.Status)
	}
	if !final.PurgeData {
		t.Fatalf("destroy purge data = %v, want true", final.PurgeData)
	}
	if be.destroyCalls != 1 {
		t.Fatalf("destroy calls = %d, want 1", be.destroyCalls)
	}
}

func TestDeployOperationRecordsDeployEvents(t *testing.T) {
	ctx := context.Background()
	ctrl, _ := newTestController(t)
	sv := newTestService(t, ctrl)
	if _, err := ctrl.Deploy(ctx, sv.ID); err != nil {
		t.Fatalf("deploy: %v", err)
	}
	events, err := ctrl.Store().ListEventsPage(ctx, sv.ID, time.Time{}, "", 10)
	if err != nil {
		t.Fatalf("list deploy events: %v", err)
	}
	var started, succeeded bool
	for _, ev := range events {
		if ev.Kind != store.EventDeploy {
			continue
		}
		if ev.Status == store.EventStarted {
			started = true
		}
		if ev.Status == store.EventSucceeded {
			succeeded = true
		}
	}
	if !started || !succeeded {
		t.Fatalf("deploy events = %+v", events)
	}
}

func TestWaitOperationCancelledReturnsError(t *testing.T) {
	ctx := context.Background()
	ctrl, _ := newTestController(t)
	sv := newTestService(t, ctrl)
	now := time.Now().UTC()
	op := &store.Operation{
		ID:             lifecycle.OperationID(NewID("op")),
		ServiceID:      sv.ID,
		ProjectID:      sv.ProjectID,
		EnvironmentID:  sv.EnvironmentID,
		Kind:           lifecycle.OperationDestroy,
		Status:         lifecycle.OperationCancelled,
		Stage:          lifecycle.StageQueued,
		Progress:       lifecycle.Progress{Stage: lifecycle.StageQueued},
		Failure:        lifecycle.FailureCancelled,
		Message:        "cancelled by user",
		TargetReplicas: sv.Replicas,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if err := ctrl.Store().CreateOperation(ctx, op); err != nil {
		t.Fatalf("create cancelled operation: %v", err)
	}
	if _, err := ctrl.WaitOperation(ctx, op.ID); err == nil {
		t.Fatal("wait cancelled operation returned nil error")
	}
}

func TestWebhookDeployQueuesBehindActiveOperation(t *testing.T) {
	ctx := context.Background()
	ctrl, be := newTestController(t)
	sv := newTestService(t, ctrl)
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	be.onReconcile = func() {
		once.Do(func() {
			close(started)
			<-release
		})
	}
	first, _, err := ctrl.StartDeploy(ctx, sv.ID, "")
	if err != nil {
		t.Fatalf("start first deploy: %v", err)
	}
	waitChannel(t, started, "first deploy start")
	options := OperationOptions{WebhookDedupeKeys: []store.WebhookDedupeKey{"commit:main:abc"}}
	second, err := ctrl.StartWebhookDeploy(ctx, sv.ID, "git-webhook:abc", options)
	if err != nil {
		t.Fatalf("queue webhook deploy: %v", err)
	}
	if second.ID == first.ID || second.Status != lifecycle.OperationPending || second.Kind != lifecycle.OperationDeploy {
		t.Fatalf("pending webhook operation = %+v", second)
	}
	stored, err := ctrl.Store().GetOperation(ctx, second.ID)
	if err != nil {
		t.Fatalf("get queued webhook operation: %v", err)
	}
	if stored.Status != lifecycle.OperationPending || stored.TargetReleaseID != "" {
		t.Fatalf("stored queued webhook operation = %+v", stored)
	}
	events, err := ctrl.Store().ListOperationEvents(ctx, second.ID, 0)
	if err != nil || len(events) == 0 {
		t.Fatalf("queued webhook operation events = %d err = %v", len(events), err)
	}
	replay, err := ctrl.StartWebhookDeploy(ctx, sv.ID, "git-webhook:abc", options)
	if err != nil {
		t.Fatalf("replay pending webhook deploy: %v", err)
	}
	if replay.ID != second.ID {
		t.Fatalf("replay operation id = %q, want %q", replay.ID, second.ID)
	}
	close(release)
	if _, err := ctrl.WaitOperation(context.Background(), first.ID); err != nil {
		t.Fatalf("wait first deploy: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, gerr := ctrl.Store().GetOperation(context.Background(), second.ID)
		if gerr == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("pending deploy was not promoted: %v", gerr)
		}
		time.Sleep(5 * time.Millisecond)
	}
	final, err := ctrl.WaitOperation(context.Background(), second.ID)
	if err != nil {
		t.Fatalf("wait promoted deploy: %v", err)
	}
	if final.Status != lifecycle.OperationSucceeded {
		t.Fatalf("promoted deploy status = %q", final.Status)
	}
	ops, err := ctrl.Store().ListOperations(context.Background(), store.OperationFilter{ServiceID: sv.ID})
	if err != nil {
		t.Fatalf("list operations: %v", err)
	}
	if len(ops) != 2 {
		t.Fatalf("operations = %d, want 2", len(ops))
	}
	if _, err := ctrl.Store().GetPendingWebhookDeploy(context.Background(), sv.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("pending deploy remains: %v", err)
	}
}

func TestUpdateServiceSpecUpdatesWebhookRef(t *testing.T) {
	ctx := context.Background()
	ctrl, _ := newTestController(t)
	sv := newTestService(t, ctrl)
	ref := "refs/heads/release"
	updated, err := ctrl.UpdateServiceSpec(ctx, sv.ID, UpdateSpecInput{GitRef: &ref})
	if err != nil {
		t.Fatalf("update service spec: %v", err)
	}
	if updated.GitRef != ref {
		t.Fatalf("service git ref = %q, want %q", updated.GitRef, ref)
	}
	cfg, err := ctrl.Store().GetWebhookConfig(ctx, sv.ID)
	if err != nil {
		t.Fatalf("get webhook config: %v", err)
	}
	if cfg.Ref != ref {
		t.Fatalf("webhook ref = %q, want %q", cfg.Ref, ref)
	}
}
