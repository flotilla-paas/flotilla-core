package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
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
