package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/flotilla-paas/flotilla-core/internal/lifecycle"
)

func (s *SQLiteStore) CreateWebhookConfig(ctx context.Context, cfg *WebhookConfig) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO webhook_configs (service_id,ref,secret_sealed,created_at,updated_at,rotated_at) VALUES (?,?,?,?,?,?)`,
		cfg.ServiceID, cfg.Ref, cfg.SecretSealed, cfg.CreatedAt, cfg.UpdatedAt, cfg.RotatedAt)
	return wrapConflict(err, "webhook config already exists")
}

func (s *SQLiteStore) GetWebhookConfig(ctx context.Context, serviceID ServiceID) (*WebhookConfig, error) {
	var cfg WebhookConfig
	var rotated sql.NullTime
	err := s.db.QueryRowContext(ctx,
		`SELECT service_id,ref,secret_sealed,created_at,updated_at,rotated_at FROM webhook_configs WHERE service_id=?`, serviceID).
		Scan(&cfg.ServiceID, &cfg.Ref, &cfg.SecretSealed, &cfg.CreatedAt, &cfg.UpdatedAt, &rotated)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if rotated.Valid {
		t := rotated.Time
		cfg.RotatedAt = &t
	}
	return &cfg, nil
}

func (s *SQLiteStore) UpdateWebhookConfig(ctx context.Context, cfg *WebhookConfig) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE webhook_configs SET ref=?,secret_sealed=?,updated_at=?,rotated_at=? WHERE service_id=?`,
		cfg.Ref, cfg.SecretSealed, cfg.UpdatedAt, cfg.RotatedAt, cfg.ServiceID)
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

func (s *SQLiteStore) GetWebhookDelivery(ctx context.Context, serviceID ServiceID, key string) (*WebhookDelivery, error) {
	var d WebhookDelivery
	err := s.db.QueryRowContext(ctx,
		`SELECT service_id,dedupe_key,operation_id,created_at FROM webhook_deliveries WHERE service_id=? AND dedupe_key=?`, serviceID, key).
		Scan(&d.ServiceID, &d.DedupeKey, &d.OperationID, &d.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &d, nil
}

func (s *SQLiteStore) CreateWebhookDelivery(ctx context.Context, d *WebhookDelivery) error {
	if d.CreatedAt.IsZero() {
		d.CreatedAt = time.Now().UTC()
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO webhook_deliveries (service_id,dedupe_key,operation_id,created_at) VALUES (?,?,?,?)`,
		d.ServiceID, d.DedupeKey, d.OperationID, d.CreatedAt)
	return wrapConflict(err, "webhook delivery already exists")
}

func (s *SQLiteStore) CreatePendingWebhookDeploy(ctx context.Context, p *PendingWebhookDeploy, deliveries []*WebhookDelivery) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
			return
		}
	}()
	if p.CreatedAt.IsZero() {
		p.CreatedAt = time.Now().UTC()
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO webhook_pending_deploys (operation_id,service_id,metadata,request_metadata,created_at) VALUES (?,?,?,?,?)`,
		p.OperationID, p.ServiceID, p.Metadata, p.RequestMetadata, p.CreatedAt); err != nil {
		return wrapConflict(err, "pending webhook deploy already exists")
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

func (s *SQLiteStore) GetPendingWebhookDeploy(ctx context.Context, serviceID ServiceID) (*PendingWebhookDeploy, error) {
	var p PendingWebhookDeploy
	err := s.db.QueryRowContext(ctx,
		`SELECT service_id,operation_id,metadata,request_metadata,created_at FROM webhook_pending_deploys WHERE service_id=? ORDER BY created_at,operation_id LIMIT 1`, serviceID).
		Scan(&p.ServiceID, &p.OperationID, &p.Metadata, &p.RequestMetadata, &p.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

func (s *SQLiteStore) GetPendingWebhookDeployByOperation(ctx context.Context, opID lifecycle.OperationID) (*PendingWebhookDeploy, error) {
	var p PendingWebhookDeploy
	err := s.db.QueryRowContext(ctx,
		`SELECT service_id,operation_id,metadata,request_metadata,created_at FROM webhook_pending_deploys WHERE operation_id=?`, opID).
		Scan(&p.ServiceID, &p.OperationID, &p.Metadata, &p.RequestMetadata, &p.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

func (s *SQLiteStore) DeletePendingWebhookDeploy(ctx context.Context, serviceID ServiceID, opID lifecycle.OperationID) error {
	_, err := s.db.ExecContext(ctx,
		`DELETE FROM webhook_pending_deploys WHERE service_id=? AND operation_id=?`, serviceID, opID)
	return err
}
