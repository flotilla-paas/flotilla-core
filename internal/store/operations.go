package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/flotilla-paas/flotilla-core/internal/lifecycle"
)

const operationCols = `id,backup_id,service_id,project_id,environment_id,kind,status,stage,progress_stage,progress_current,progress_total,target_release_id,previous_release_id,previous_healthy,target_replicas,purge_data,rollback_of,failure_reason,error_code,message,request_metadata,created_at,updated_at,started_at,finished_at`

type operationScanner interface {
	Scan(...any) error
}

func validateOperationIdentity(op *Operation) error {
	if op == nil {
		return fmt.Errorf("%w: operation is required", ErrInvalidOperationID)
	}
	if !lifecycle.ValidOperationID(op.ID) {
		return fmt.Errorf("%w: operation id must be a non-empty op_ value without whitespace", ErrInvalidOperationID)
	}
	return nil
}

func (s *SQLiteStore) validateOperationReference(ctx context.Context, opID lifecycle.OperationID, label string) (*Operation, error) {
	if !lifecycle.ValidOperationID(opID) {
		return nil, fmt.Errorf("%w: %s must be a valid op_ value", ErrInvalidOperationID, label)
	}
	op, err := s.GetOperation(ctx, opID)
	if errors.Is(err, ErrNotFound) {
		return nil, fmt.Errorf("%w: %s must reference an existing operation", ErrInvalidOperationID, label)
	}
	if err != nil {
		return nil, err
	}
	return op, nil
}

func validateRelatedOperationID(expected lifecycle.OperationID, actual lifecycle.OperationID, label string) error {
	if actual != expected {
		return fmt.Errorf("%w: %s must match operation id", ErrInvalidOperationID, label)
	}
	return nil
}

func validateOperationEvent(op *Operation, ev *OperationEvent) error {
	if ev == nil {
		return nil
	}
	return validateRelatedOperationID(op.ID, ev.OperationID, "event operation id")
}

func validateOperationDeliveries(op *Operation, deliveries []*WebhookDelivery) error {
	for _, delivery := range deliveries {
		if delivery == nil {
			return fmt.Errorf("%w: delivery is required", ErrInvalidOperationID)
		}
		if err := validateRelatedOperationID(op.ID, delivery.OperationID, "delivery operation id"); err != nil {
			return err
		}
		if delivery.ServiceID != op.ServiceID {
			return fmt.Errorf("%w: delivery service must match operation service", ErrInvalidOperationID)
		}
	}
	return nil
}

func (s *SQLiteStore) CreateOperation(ctx context.Context, op *Operation) error {
	if err := validateOperationIdentity(op); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO operations (`+operationCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		op.ID, op.BackupID, op.ServiceID, op.ProjectID, op.EnvironmentID, op.Kind, op.Status, op.Stage, op.Progress.Stage,
		op.Progress.Current, op.Progress.Total, op.TargetReleaseID, op.PreviousReleaseID, boolToInt(op.PreviousHealthy),
		op.TargetReplicas, boolToInt(op.PurgeData), op.RollbackOf, op.Failure, op.ErrorCode, op.Message, op.RequestMetadata,
		op.CreatedAt, op.UpdatedAt, op.StartedAt, op.FinishedAt)
	return wrapConflict(err, "operation already exists")
}

func (s *SQLiteStore) CreateOperationWithEvent(ctx context.Context, op *Operation, ev *OperationEvent, rec *IdempotencyRecord) error {
	return s.createOperationWithEventAndDeliveries(ctx, op, ev, rec, nil)
}

func (s *SQLiteStore) CreateOperationWithEventAndDeliveries(ctx context.Context, op *Operation, ev *OperationEvent, rec *IdempotencyRecord, deliveries []*WebhookDelivery) error {
	return s.createOperationWithEventAndDeliveries(ctx, op, ev, rec, deliveries)
}

func (s *SQLiteStore) createOperationWithEventAndDeliveries(ctx context.Context, op *Operation, ev *OperationEvent, rec *IdempotencyRecord, deliveries []*WebhookDelivery) error {
	if err := validateOperationIdentity(op); err != nil {
		return err
	}
	if err := validateOperationEvent(op, ev); err != nil {
		return err
	}
	if rec != nil {
		if err := validateRelatedOperationID(op.ID, rec.OperationID, "idempotency operation id"); err != nil {
			return err
		}
	}
	if err := validateOperationDeliveries(op, deliveries); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
			return
		}
	}()
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO operations (`+operationCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		op.ID, op.BackupID, op.ServiceID, op.ProjectID, op.EnvironmentID, op.Kind, op.Status, op.Stage, op.Progress.Stage,
		op.Progress.Current, op.Progress.Total, op.TargetReleaseID, op.PreviousReleaseID, boolToInt(op.PreviousHealthy),
		op.TargetReplicas, boolToInt(op.PurgeData), op.RollbackOf, op.Failure, op.ErrorCode, op.Message, op.RequestMetadata,
		op.CreatedAt, op.UpdatedAt, op.StartedAt, op.FinishedAt); err != nil {
		return wrapConflict(err, "operation already exists")
	}
	if ev != nil {
		if ev.CreatedAt.IsZero() {
			ev.CreatedAt = time.Now().UTC()
		}
		res, err := tx.ExecContext(ctx,
			`INSERT INTO operation_events (operation_id,kind,stage,status,progress_stage,progress_current,progress_total,release_id,replicas,purge_data,failure_reason,message,created_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			ev.OperationID, ev.Kind, ev.Stage, ev.Status, ev.Progress.Stage, ev.Progress.Current, ev.Progress.Total,
			ev.ReleaseID, ev.Replicas, boolToInt(ev.PurgeData), ev.Failure, ev.Message, ev.CreatedAt)
		if err != nil {
			return err
		}
		id, err := res.LastInsertId()
		if err != nil {
			return err
		}
		ev.ID = OperationEventID(id)
	}
	if rec != nil {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO idempotency_keys (key,fingerprint,operation_id,created_at,expires_at) VALUES (?,?,?,?,?)`,
			rec.Key, rec.Fingerprint, rec.OperationID, rec.CreatedAt, rec.ExpiresAt); err != nil {
			return wrapConflict(err, "idempotency key already exists")
		}
	}
	for _, d := range deliveries {
		if d.CreatedAt.IsZero() {
			d.CreatedAt = time.Now().UTC()
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO webhook_deliveries (service_id,dedupe_key,operation_id,created_at) VALUES (?,?,?,?)`,
			d.ServiceID, d.DedupeKey, d.OperationID, d.CreatedAt); err != nil {
			return wrapConflict(err, "webhook delivery already exists")
		}
	}
	return tx.Commit()
}

func (s *SQLiteStore) UpdateOperation(ctx context.Context, op *Operation) error {
	if op == nil {
		return fmt.Errorf("%w: operation is required", ErrInvalidOperationID)
	}
	existing, err := s.GetOperation(ctx, op.ID)
	if err != nil {
		return err
	}
	if existing.ServiceID != op.ServiceID || existing.ProjectID != op.ProjectID || existing.EnvironmentID != op.EnvironmentID {
		return fmt.Errorf("%w: operation resource references cannot change", ErrInvalidOperationID)
	}
	res, err := s.db.ExecContext(ctx,
		`UPDATE operations SET backup_id=?,service_id=?,project_id=?,environment_id=?,kind=?,status=?,stage=?,progress_stage=?,progress_current=?,progress_total=?,target_release_id=?,previous_release_id=?,previous_healthy=?,target_replicas=?,purge_data=?,rollback_of=?,failure_reason=?,error_code=?,message=?,request_metadata=?,updated_at=?,started_at=?,finished_at=? WHERE id=?`,
		op.BackupID, op.ServiceID, op.ProjectID, op.EnvironmentID, op.Kind, op.Status, op.Stage, op.Progress.Stage,
		op.Progress.Current, op.Progress.Total, op.TargetReleaseID, op.PreviousReleaseID, boolToInt(op.PreviousHealthy),
		op.TargetReplicas, boolToInt(op.PurgeData), op.RollbackOf, op.Failure, op.ErrorCode, op.Message, op.RequestMetadata,
		op.UpdatedAt, op.StartedAt, op.FinishedAt, op.ID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func scanOperation(sc operationScanner) (*Operation, error) {
	var op Operation
	var prevHealthy, purge int
	var backupID, targetRel, prevRel, rollbackOf, failure, errCode, message, metadata, status, stage, progressStage sql.NullString
	var started, finished sql.NullTime
	err := sc.Scan(&op.ID, &backupID, &op.ServiceID, &op.ProjectID, &op.EnvironmentID, &op.Kind, &status, &stage,
		&progressStage, &op.Progress.Current, &op.Progress.Total, &targetRel, &prevRel, &prevHealthy,
		&op.TargetReplicas, &purge, &rollbackOf, &failure, &errCode, &message, &metadata, &op.CreatedAt, &op.UpdatedAt,
		&started, &finished)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	op.Status = lifecycle.OperationStatus(status.String)
	op.Stage = lifecycle.Stage(stage.String)
	if progressStage.String != "" {
		op.Progress.Stage = lifecycle.Stage(progressStage.String)
	} else {
		op.Progress.Stage = op.Stage
	}
	op.BackupID = BackupID(backupID.String)
	op.TargetReleaseID = ReleaseID(targetRel.String)
	op.PreviousReleaseID = ReleaseID(prevRel.String)
	op.RollbackOf = ReleaseID(rollbackOf.String)
	op.PreviousHealthy = prevHealthy != 0
	op.PurgeData = purge != 0
	op.Failure = lifecycle.FailureReason(failure.String)
	op.ErrorCode = lifecycle.ErrorCode(errCode.String)
	op.Message = message.String
	op.RequestMetadata = metadata.String
	if started.Valid {
		t := started.Time
		op.StartedAt = &t
	}
	if finished.Valid {
		t := finished.Time
		op.FinishedAt = &t
	}
	return &op, nil
}

func (s *SQLiteStore) GetOperation(ctx context.Context, id lifecycle.OperationID) (*Operation, error) {
	return scanOperation(s.db.QueryRowContext(ctx, `SELECT `+operationCols+` FROM operations WHERE id=?`, id))
}

func (s *SQLiteStore) ListOperations(ctx context.Context, filter OperationFilter) ([]*Operation, error) {
	query := `SELECT ` + operationCols + ` FROM operations`
	var clauses []string
	var args []any
	if filter.ServiceID != "" {
		clauses = append(clauses, `service_id=?`)
		args = append(args, filter.ServiceID)
	}
	if filter.EnvironmentID != "" {
		clauses = append(clauses, `environment_id=?`)
		args = append(args, filter.EnvironmentID)
	}
	if filter.ProjectID != "" {
		clauses = append(clauses, `project_id=?`)
		args = append(args, filter.ProjectID)
	}
	if filter.Status != "" {
		clauses = append(clauses, `status=?`)
		args = append(args, filter.Status)
	}
	if len(clauses) > 0 {
		query += ` WHERE ` + strings.Join(clauses, ` AND `)
	}
	query += ` ORDER BY created_at DESC,id DESC`
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer closeRows(rows)
	var out []*Operation
	for rows.Next() {
		op, err := scanOperation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, op)
	}
	return out, rows.Err()
}

func (s *SQLiteStore) AppendOperationEvent(ctx context.Context, ev *OperationEvent) error {
	if ev == nil {
		return fmt.Errorf("%w: operation event is required", ErrInvalidOperationID)
	}
	op, err := s.validateOperationReference(ctx, ev.OperationID, "event operation id")
	if err != nil {
		return err
	}
	if err := validateOperationEvent(op, ev); err != nil {
		return err
	}
	if ev.CreatedAt.IsZero() {
		ev.CreatedAt = time.Now().UTC()
	}
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO operation_events (operation_id,kind,stage,status,progress_stage,progress_current,progress_total,release_id,replicas,purge_data,failure_reason,message,created_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		ev.OperationID, ev.Kind, ev.Stage, ev.Status, ev.Progress.Stage, ev.Progress.Current, ev.Progress.Total,
		ev.ReleaseID, ev.Replicas, boolToInt(ev.PurgeData), ev.Failure, ev.Message, ev.CreatedAt)
	if err != nil {
		return err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return err
	}
	ev.ID = OperationEventID(id)
	return nil
}

func (s *SQLiteStore) ListOperationEvents(ctx context.Context, id lifecycle.OperationID, after OperationEventID) ([]*OperationEvent, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT seq,operation_id,kind,stage,status,progress_stage,progress_current,progress_total,release_id,replicas,purge_data,failure_reason,message,created_at FROM operation_events WHERE operation_id=? AND seq>? ORDER BY seq ASC`, id, after)
	if err != nil {
		return nil, err
	}
	defer closeRows(rows)
	var out []*OperationEvent
	for rows.Next() {
		var ev OperationEvent
		var status, progressStage, releaseID, failure, message sql.NullString
		var purge int
		if err := rows.Scan(&ev.ID, &ev.OperationID, &ev.Kind, &ev.Stage, &status, &progressStage,
			&ev.Progress.Current, &ev.Progress.Total, &releaseID, &ev.Replicas, &purge, &failure, &message, &ev.CreatedAt); err != nil {
			return nil, err
		}
		ev.Status = lifecycle.OperationStatus(status.String)
		ev.Progress.Stage = lifecycle.Stage(progressStage.String)
		ev.ReleaseID = ReleaseID(releaseID.String)
		ev.PurgeData = purge != 0
		ev.Failure = lifecycle.FailureReason(failure.String)
		ev.Message = message.String
		out = append(out, &ev)
	}
	return out, rows.Err()
}

func (s *SQLiteStore) GetIdempotencyRecord(ctx context.Context, key IdempotencyKey) (*IdempotencyRecord, error) {
	var rec IdempotencyRecord
	err := s.db.QueryRowContext(ctx,
		`SELECT key,fingerprint,operation_id,created_at,expires_at FROM idempotency_keys WHERE key=?`, key).
		Scan(&rec.Key, &rec.Fingerprint, &rec.OperationID, &rec.CreatedAt, &rec.ExpiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &rec, nil
}

func (s *SQLiteStore) CreateIdempotencyRecord(ctx context.Context, rec *IdempotencyRecord) error {
	if _, err := s.validateOperationReference(ctx, rec.OperationID, "idempotency operation id"); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO idempotency_keys (key,fingerprint,operation_id,created_at,expires_at) VALUES (?,?,?,?,?)`,
		rec.Key, rec.Fingerprint, rec.OperationID, rec.CreatedAt, rec.ExpiresAt)
	return wrapConflict(err, "idempotency key already exists")
}

func (s *SQLiteStore) DeleteIdempotencyRecord(ctx context.Context, key IdempotencyKey) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM idempotency_keys WHERE key=?`, key)
	return err
}
