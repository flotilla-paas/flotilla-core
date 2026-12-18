package store

import (
	"context"
	"database/sql"
	"errors"
)

const backupCols = `id,service_id,filename,size_bytes,created_at`

func (s *SQLiteStore) CreateBackup(ctx context.Context, b *Backup) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO backups (`+backupCols+`) VALUES (?,?,?,?,?)`,
		b.ID, b.ServiceID, b.Filename, b.SizeBytes, b.CreatedAt)
	return wrapConflict(err, "backup already exists")
}

func scanBackup(sc interface{ Scan(...any) error }) (*Backup, error) {
	var b Backup
	err := sc.Scan(&b.ID, &b.ServiceID, &b.Filename, &b.SizeBytes, &b.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &b, nil
}

func (s *SQLiteStore) GetBackup(ctx context.Context, id BackupID) (*Backup, error) {
	return scanBackup(s.db.QueryRowContext(ctx, `SELECT `+backupCols+` FROM backups WHERE id=?`, id))
}

func (s *SQLiteStore) ListBackups(ctx context.Context, serviceID ServiceID) ([]*Backup, error) {
	query := `SELECT ` + backupCols + ` FROM backups`
	var args []any
	if serviceID != "" {
		query += ` WHERE service_id=?`
		args = append(args, serviceID)
	}
	query += ` ORDER BY created_at DESC,id DESC`
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer closeRows(rows)
	var out []*Backup
	for rows.Next() {
		b, err := scanBackup(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (s *SQLiteStore) DeleteBackup(ctx context.Context, id BackupID) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM backups WHERE id=?`, id)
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
