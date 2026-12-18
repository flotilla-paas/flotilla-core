package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/flotilla-paas/flotilla-core/internal/lifecycle"
)

func TestOperationStoreEventsAndIdempotency(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	_, sv := seedService(t, st)
	now := time.Now().UTC()
	op := &Operation{
		ID:              lifecycle.OperationID("op_1"),
		ServiceID:       sv.ID,
		ProjectID:       sv.ProjectID,
		EnvironmentID:   sv.EnvironmentID,
		Kind:            lifecycle.OperationDeploy,
		Status:          lifecycle.OperationPending,
		Stage:           lifecycle.StageQueued,
		Progress:        lifecycle.Progress{Stage: lifecycle.StageQueued},
		TargetReleaseID: "rel_1",
		TargetReplicas:  2,
		RequestMetadata: "req_1",
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := st.CreateOperation(ctx, op); err != nil {
		t.Fatalf("create operation: %v", err)
	}
	if err := st.CreateOperation(ctx, op); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate operation error = %v, want conflict", err)
	}
	op.Status = lifecycle.OperationRunning
	op.Stage = lifecycle.StageBuild
	op.Progress = lifecycle.Progress{Stage: lifecycle.StageBuild, Current: 1, Total: 6}
	op.UpdatedAt = now.Add(time.Second)
	if err := st.UpdateOperation(ctx, op); err != nil {
		t.Fatalf("update operation: %v", err)
	}
	got, err := st.GetOperation(ctx, op.ID)
	if err != nil {
		t.Fatalf("get operation: %v", err)
	}
	if got.Status != lifecycle.OperationRunning || got.Progress.Stage != lifecycle.StageBuild || got.RequestMetadata != "req_1" {
		t.Fatalf("operation = %+v", got)
	}
	for i := 0; i < 3; i++ {
		ev := &OperationEvent{
			OperationID: op.ID,
			Kind:        lifecycle.EventStage,
			Stage:       lifecycle.StageBuild,
			Status:      lifecycle.OperationRunning,
			Progress:    op.Progress,
			CreatedAt:   now.Add(time.Duration(i) * time.Second),
		}
		if err := st.AppendOperationEvent(ctx, ev); err != nil {
			t.Fatalf("append event %d: %v", i, err)
		}
		if ev.ID == 0 {
			t.Fatalf("event %d missing id", i)
		}
	}
	events, err := st.ListOperationEvents(ctx, op.ID, 0)
	if err != nil || len(events) != 3 {
		t.Fatalf("list events = %+v err=%v", events, err)
	}
	for i := 1; i < len(events); i++ {
		if events[i].ID <= events[i-1].ID {
			t.Fatalf("event ids not monotonic: %+v", events)
		}
	}
	later, err := st.ListOperationEvents(ctx, op.ID, events[0].ID)
	if err != nil || len(later) != 2 {
		t.Fatalf("replay events = %+v err=%v", later, err)
	}
	ops, err := st.ListOperations(ctx, OperationFilter{ServiceID: sv.ID, EnvironmentID: sv.EnvironmentID, ProjectID: sv.ProjectID})
	if err != nil || len(ops) != 1 || ops[0].ID != op.ID {
		t.Fatalf("list operations = %+v err=%v", ops, err)
	}
	filtered, err := st.ListOperations(ctx, OperationFilter{Status: lifecycle.OperationRunning})
	if err != nil || len(filtered) != 1 {
		t.Fatalf("status filter = %+v err=%v", filtered, err)
	}
	rec := &IdempotencyRecord{
		Key:         "key_1",
		Fingerprint: "fp",
		OperationID: op.ID,
		CreatedAt:   now,
		ExpiresAt:   now.Add(24 * time.Hour),
	}
	if err := st.CreateIdempotencyRecord(ctx, rec); err != nil {
		t.Fatalf("create idempotency: %v", err)
	}
	gotRec, err := st.GetIdempotencyRecord(ctx, "key_1")
	if err != nil || gotRec.OperationID != op.ID || gotRec.Fingerprint != "fp" {
		t.Fatalf("idempotency record = %+v err=%v", gotRec, err)
	}
	if err := st.CreateIdempotencyRecord(ctx, rec); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate idempotency error = %v, want conflict", err)
	}
	if err := st.DeleteIdempotencyRecord(ctx, "key_1"); err != nil {
		t.Fatalf("delete idempotency: %v", err)
	}
	if _, err := st.GetIdempotencyRecord(ctx, "key_1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing idempotency error = %v, want not found", err)
	}
}

func TestOperationIdentityRequiresNonEmptyAndUniqueIDs(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	_, sv := seedService(t, st)
	now := time.Now().UTC()
	base := func(opID lifecycle.OperationID) *Operation {
		return &Operation{
			ID:            opID,
			ServiceID:     sv.ID,
			ProjectID:     sv.ProjectID,
			EnvironmentID: sv.EnvironmentID,
			Kind:          lifecycle.OperationDeploy,
			Status:        lifecycle.OperationPending,
			Stage:         lifecycle.StageQueued,
			Progress:      lifecycle.Progress{Stage: lifecycle.StageQueued},
			CreatedAt:     now,
			UpdatedAt:     now,
		}
	}
	if err := st.CreateOperation(ctx, base("")); !errors.Is(err, ErrInvalidOperationID) {
		t.Fatalf("empty operation id error = %v, want invalid operation id", err)
	}
	ev := &OperationEvent{
		OperationID: "op_atomic_empty",
		Kind:        lifecycle.EventDeploy,
		Stage:       lifecycle.StageQueued,
		Status:      lifecycle.OperationPending,
		Progress:    lifecycle.Progress{Stage: lifecycle.StageQueued},
		CreatedAt:   now,
	}
	if err := st.CreateOperationWithEvent(ctx, base(""), ev, nil); !errors.Is(err, ErrInvalidOperationID) {
		t.Fatalf("atomic empty operation id error = %v, want invalid operation id", err)
	}
	op := base("op_terminal")
	if err := st.CreateOperation(ctx, op); err != nil {
		t.Fatalf("create operation: %v", err)
	}
	op.Status = lifecycle.OperationSucceeded
	op.Stage = lifecycle.StageCleanup
	op.Progress.Stage = lifecycle.StageCleanup
	op.UpdatedAt = now.Add(time.Second)
	if err := st.UpdateOperation(ctx, op); err != nil {
		t.Fatalf("finalize operation: %v", err)
	}
	if err := st.CreateOperation(ctx, base("op_terminal")); !errors.Is(err, ErrConflict) {
		t.Fatalf("terminal operation id reuse error = %v, want conflict", err)
	}
	atomic := base("op_terminal")
	ev.OperationID = atomic.ID
	if err := st.CreateOperationWithEventAndDeliveries(ctx, atomic, ev, nil, nil); !errors.Is(err, ErrConflict) {
		t.Fatalf("atomic terminal operation id reuse error = %v, want conflict", err)
	}
}

func TestCreateOperationWithEventRollsBackOnIdempotencyConflict(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	_, sv := seedService(t, st)
	now := time.Now().UTC()
	existing := &IdempotencyRecord{
		Key:         "key_conflict",
		Fingerprint: "fp_old",
		OperationID: lifecycle.OperationID("op_existing"),
		CreatedAt:   now,
		ExpiresAt:   now.Add(24 * time.Hour),
	}
	existingOp := &Operation{
		ID:            existing.OperationID,
		ServiceID:     sv.ID,
		ProjectID:     sv.ProjectID,
		EnvironmentID: sv.EnvironmentID,
		Kind:          lifecycle.OperationDeploy,
		Status:        lifecycle.OperationPending,
		Stage:         lifecycle.StageQueued,
		Progress:      lifecycle.Progress{Stage: lifecycle.StageQueued},
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := st.CreateOperation(ctx, existingOp); err != nil {
		t.Fatalf("create existing operation: %v", err)
	}
	if err := st.CreateIdempotencyRecord(ctx, existing); err != nil {
		t.Fatalf("create existing idempotency: %v", err)
	}
	op := &Operation{
		ID:            lifecycle.OperationID("op_rolled_back"),
		ServiceID:     sv.ID,
		ProjectID:     sv.ProjectID,
		EnvironmentID: sv.EnvironmentID,
		Kind:          lifecycle.OperationDeploy,
		Status:        lifecycle.OperationPending,
		Stage:         lifecycle.StageQueued,
		Progress:      lifecycle.Progress{Stage: lifecycle.StageQueued},
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	ev := &OperationEvent{
		OperationID: op.ID,
		Kind:        lifecycle.EventDeploy,
		Stage:       lifecycle.StageQueued,
		Status:      lifecycle.OperationPending,
		Progress:    op.Progress,
		CreatedAt:   now,
	}
	rec := &IdempotencyRecord{
		Key:         "key_conflict",
		Fingerprint: "fp_new",
		OperationID: op.ID,
		CreatedAt:   now,
		ExpiresAt:   now.Add(24 * time.Hour),
	}
	if err := st.CreateOperationWithEvent(ctx, op, ev, rec); !errors.Is(err, ErrConflict) {
		t.Fatalf("create atomic operation error = %v, want conflict", err)
	}
	if _, err := st.GetOperation(ctx, op.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("rolled back operation lookup error = %v, want not found", err)
	}
	events, err := st.ListOperationEvents(ctx, op.ID, 0)
	if err != nil || len(events) != 0 {
		t.Fatalf("rolled back events = %+v err=%v", events, err)
	}
}

func TestCreateOperationWithDeliveriesRollsBackOnDeliveryConflict(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	_, sv := seedService(t, st)
	now := time.Now().UTC()
	existing := &Operation{
		ID:            lifecycle.OperationID("op_existing_delivery"),
		ServiceID:     sv.ID,
		ProjectID:     sv.ProjectID,
		EnvironmentID: sv.EnvironmentID,
		Kind:          lifecycle.OperationDeploy,
		Status:        lifecycle.OperationPending,
		Stage:         lifecycle.StageQueued,
		Progress:      lifecycle.Progress{Stage: lifecycle.StageQueued},
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := st.CreateOperation(ctx, existing); err != nil {
		t.Fatalf("create existing operation: %v", err)
	}
	if err := st.CreateWebhookDelivery(ctx, &WebhookDelivery{ServiceID: sv.ID, DedupeKey: "delivery:1", OperationID: existing.ID, CreatedAt: now}); err != nil {
		t.Fatalf("create existing delivery: %v", err)
	}
	op := &Operation{
		ID:            lifecycle.OperationID("op_delivery_rolled_back"),
		ServiceID:     sv.ID,
		ProjectID:     sv.ProjectID,
		EnvironmentID: sv.EnvironmentID,
		Kind:          lifecycle.OperationDeploy,
		Status:        lifecycle.OperationPending,
		Stage:         lifecycle.StageQueued,
		Progress:      lifecycle.Progress{Stage: lifecycle.StageQueued},
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	ev := &OperationEvent{
		OperationID: op.ID,
		Kind:        lifecycle.EventDeploy,
		Stage:       lifecycle.StageQueued,
		Status:      lifecycle.OperationPending,
		Progress:    op.Progress,
		CreatedAt:   now,
	}
	deliveries := []*WebhookDelivery{{ServiceID: sv.ID, DedupeKey: "delivery:2", OperationID: op.ID, CreatedAt: now}, {ServiceID: sv.ID, DedupeKey: "delivery:1", OperationID: op.ID, CreatedAt: now}}
	if err := st.CreateOperationWithEventAndDeliveries(ctx, op, ev, nil, deliveries); !errors.Is(err, ErrConflict) {
		t.Fatalf("create atomic operation with deliveries error = %v, want conflict", err)
	}
	if _, err := st.GetOperation(ctx, op.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("rolled back operation lookup error = %v, want not found", err)
	}
	if _, err := st.GetWebhookDelivery(ctx, sv.ID, "delivery:2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("rolled back delivery lookup error = %v, want not found", err)
	}
}

func TestOperationIdentityRejectsMalformedAndMismatchedRecords(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	_, sv := seedService(t, st)
	now := time.Now().UTC()
	base := func(opID lifecycle.OperationID) *Operation {
		return &Operation{
			ID:            opID,
			ServiceID:     sv.ID,
			ProjectID:     sv.ProjectID,
			EnvironmentID: sv.EnvironmentID,
			Kind:          lifecycle.OperationDeploy,
			Status:        lifecycle.OperationPending,
			Stage:         lifecycle.StageQueued,
			Progress:      lifecycle.Progress{Stage: lifecycle.StageQueued},
			CreatedAt:     now,
			UpdatedAt:     now,
		}
	}
	for _, opID := range []lifecycle.OperationID{" ", "not-an-op", "op_", "op_bad id", "op_a\v", "op_a\f", "op_a\u00a0"} {
		if err := st.CreateOperation(ctx, base(opID)); !errors.Is(err, ErrInvalidOperationID) {
			t.Fatalf("malformed operation id %q error = %v, want invalid operation id", opID, err)
		}
	}
	eventFor := func(opID lifecycle.OperationID) *OperationEvent {
		return &OperationEvent{
			OperationID: opID,
			Kind:        lifecycle.EventDeploy,
			Stage:       lifecycle.StageQueued,
			Status:      lifecycle.OperationPending,
			Progress:    lifecycle.Progress{Stage: lifecycle.StageQueued},
			CreatedAt:   now,
		}
	}
	op := base("op_valid")
	if err := st.CreateOperationWithEvent(ctx, op, eventFor("op_other"), nil); !errors.Is(err, ErrInvalidOperationID) {
		t.Fatalf("mismatched event error = %v, want invalid operation id", err)
	}
	if _, err := st.GetOperation(ctx, op.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("mismatched event persisted operation: %v", err)
	}
	rec := &IdempotencyRecord{Key: "key_mismatch", Fingerprint: "fp", OperationID: "op_other", CreatedAt: now, ExpiresAt: now.Add(time.Hour)}
	if err := st.CreateOperationWithEvent(ctx, op, eventFor(op.ID), rec); !errors.Is(err, ErrInvalidOperationID) {
		t.Fatalf("mismatched idempotency error = %v, want invalid operation id", err)
	}
	deliveries := []*WebhookDelivery{{ServiceID: sv.ID, DedupeKey: "mismatch", OperationID: "op_other", CreatedAt: now}}
	if err := st.CreateOperationWithEventAndDeliveries(ctx, op, eventFor(op.ID), nil, deliveries); !errors.Is(err, ErrInvalidOperationID) {
		t.Fatalf("mismatched delivery error = %v, want invalid operation id", err)
	}
	pending := &PendingWebhookDeploy{ServiceID: sv.ID, OperationID: "op_other", CreatedAt: now}
	if err := st.CreatePendingWebhookDeploy(ctx, op, eventFor(op.ID), pending, nil); !errors.Is(err, ErrInvalidOperationID) {
		t.Fatalf("mismatched pending operation error = %v, want invalid operation id", err)
	}
	other := *sv
	other.ID = "svc_2"
	other.Slug = "other"
	if err := st.CreateService(ctx, &other); err != nil {
		t.Fatalf("create other service: %v", err)
	}
	pending = &PendingWebhookDeploy{ServiceID: other.ID, OperationID: op.ID, CreatedAt: now}
	if err := st.CreatePendingWebhookDeploy(ctx, op, eventFor(op.ID), pending, nil); !errors.Is(err, ErrInvalidOperationID) {
		t.Fatalf("mismatched pending service error = %v, want invalid operation id", err)
	}
	if err := st.CreatePendingWebhookDeploy(ctx, op, eventFor("op_other"), &PendingWebhookDeploy{ServiceID: sv.ID, OperationID: op.ID, CreatedAt: now}, nil); !errors.Is(err, ErrInvalidOperationID) {
		t.Fatalf("mismatched pending event error = %v, want invalid operation id", err)
	}
	validOp := base("op_record_ref")
	if err := st.CreateOperation(ctx, validOp); err != nil {
		t.Fatalf("create referenced operation: %v", err)
	}
	for _, badID := range []lifecycle.OperationID{"", "op_", "op_bad id", "op_a\v", "op_missing"} {
		badRec := &IdempotencyRecord{Key: IdempotencyKey("key_" + string(badID)), Fingerprint: "fp", OperationID: badID, CreatedAt: now, ExpiresAt: now.Add(time.Hour)}
		if err := st.CreateIdempotencyRecord(ctx, badRec); !errors.Is(err, ErrInvalidOperationID) {
			t.Fatalf("standalone idempotency id %q error = %v, want invalid operation id", badID, err)
		}
		badDelivery := &WebhookDelivery{ServiceID: sv.ID, DedupeKey: WebhookDedupeKey("bad_" + string(badID)), OperationID: badID, CreatedAt: now}
		if err := st.CreateWebhookDelivery(ctx, badDelivery); !errors.Is(err, ErrInvalidOperationID) {
			t.Fatalf("standalone delivery id %q error = %v, want invalid operation id", badID, err)
		}
		badEvent := eventFor(badID)
		if err := st.AppendOperationEvent(ctx, badEvent); !errors.Is(err, ErrInvalidOperationID) {
			t.Fatalf("appended event id %q error = %v, want invalid operation id", badID, err)
		}
		if badEvent.ID != 0 {
			t.Fatalf("rejected appended event %q got id %d", badID, badEvent.ID)
		}
	}
	crossDelivery := &WebhookDelivery{ServiceID: other.ID, DedupeKey: "cross", OperationID: validOp.ID, CreatedAt: now}
	if err := st.CreateWebhookDelivery(ctx, crossDelivery); !errors.Is(err, ErrInvalidOperationID) {
		t.Fatalf("cross-service delivery error = %v, want invalid operation id", err)
	}
	validRec := &IdempotencyRecord{Key: "key_valid_ref", Fingerprint: "fp", OperationID: validOp.ID, CreatedAt: now, ExpiresAt: now.Add(time.Hour)}
	if err := st.CreateIdempotencyRecord(ctx, validRec); err != nil {
		t.Fatalf("valid standalone idempotency: %v", err)
	}
	validDelivery := &WebhookDelivery{ServiceID: sv.ID, DedupeKey: "valid_ref", OperationID: validOp.ID, CreatedAt: now}
	if err := st.CreateWebhookDelivery(ctx, validDelivery); err != nil {
		t.Fatalf("valid standalone delivery: %v", err)
	}
	validEvent := eventFor(validOp.ID)
	if err := st.AppendOperationEvent(ctx, validEvent); err != nil {
		t.Fatalf("valid appended event: %v", err)
	}
	if validEvent.ID == 0 {
		t.Fatalf("valid appended event missing id")
	}
}
