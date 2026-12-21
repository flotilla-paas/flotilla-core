package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

func ignoreErr(error) {}

func (s *SQLiteStore) CreateNode(ctx context.Context, n *Node) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO nodes (id,name,status,draining,is_local,address,proxy_port,agent_version,os,arch,connection_hint,last_seen_at,created_at,updated_at)
		 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		n.ID, n.Name, n.Status, boolInt(n.Draining), boolInt(n.IsLocal), n.Address, n.ProxyPort, n.AgentVersion, n.OS, n.Arch, n.ConnectionHint, nullableTime(n.LastSeenAt), n.CreatedAt, n.UpdatedAt)
	return wrapConflict(err, "node already exists")
}

func (s *SQLiteStore) GetNode(ctx context.Context, id NodeID) (*Node, error) {
	return s.scanNode(s.db.QueryRowContext(ctx,
		`SELECT id,name,status,draining,is_local,address,proxy_port,agent_version,os,arch,connection_hint,last_seen_at,created_at,updated_at FROM nodes WHERE id=?`, id))
}

func (s *SQLiteStore) ListNodes(ctx context.Context) ([]*Node, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id,name,status,draining,is_local,address,proxy_port,agent_version,os,arch,connection_hint,last_seen_at,created_at,updated_at FROM nodes ORDER BY created_at,id`)
	if err != nil {
		return nil, err
	}
	defer closeRows(rows)
	var out []*Node
	for rows.Next() {
		n, err := scanNodeRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func (s *SQLiteStore) UpdateNode(ctx context.Context, n *Node) error {
	n.UpdatedAt = time.Now().UTC()
	res, err := s.db.ExecContext(ctx,
		`UPDATE nodes SET name=?,status=?,draining=?,is_local=?,address=?,proxy_port=?,agent_version=?,os=?,arch=?,connection_hint=?,last_seen_at=?,updated_at=? WHERE id=?`,
		n.Name, n.Status, boolInt(n.Draining), boolInt(n.IsLocal), n.Address, n.ProxyPort, n.AgentVersion, n.OS, n.Arch, n.ConnectionHint, nullableTime(n.LastSeenAt), n.UpdatedAt, n.ID)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *SQLiteStore) SetNodeOnline(ctx context.Context, id NodeID, address string, proxyPort int, agentVersion, osName, arch string, lastSeen time.Time) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE nodes SET status=?,address=CASE WHEN ?<>'' THEN ? ELSE address END,proxy_port=CASE WHEN ?>0 THEN ? ELSE proxy_port END,agent_version=CASE WHEN ?<>'' THEN ? ELSE agent_version END,os=CASE WHEN ?<>'' THEN ? ELSE os END,arch=CASE WHEN ?<>'' THEN ? ELSE arch END,last_seen_at=?,updated_at=? WHERE id=?`,
		NodeStatusOnline, address, address, proxyPort, proxyPort, agentVersion, agentVersion, osName, osName, arch, arch, lastSeen, time.Now().UTC(), id)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *SQLiteStore) SetNodeOffline(ctx context.Context, id NodeID) error {
	res, err := s.db.ExecContext(ctx, `UPDATE nodes SET status=?,last_seen_at=NULL,updated_at=? WHERE id=?`, NodeStatusOffline, time.Now().UTC(), id)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *SQLiteStore) UpdateNodeSettings(ctx context.Context, id NodeID, draining bool, connectionHint string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE nodes SET draining=?,connection_hint=?,updated_at=? WHERE id=?`, boolInt(draining), connectionHint, time.Now().UTC(), id)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *SQLiteStore) DeleteNode(ctx context.Context, id NodeID) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM nodes WHERE id=?`, id)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *SQLiteStore) CreateNodeEnrollmentKey(ctx context.Context, k *NodeEnrollmentKey) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO node_enrollment_keys (id,token_hash,prefix,created_at,expires_at,used_at) VALUES (?,?,?,?,?,?)`,
		k.ID, k.TokenHash, k.Prefix, k.CreatedAt, k.ExpiresAt, nullableTime(k.UsedAt))
	return wrapConflict(err, "enrollment key already exists")
}

func (s *SQLiteStore) ConsumeNodeEnrollmentKey(ctx context.Context, tokenHash string, now time.Time) (*NodeEnrollmentKey, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() {
		ignoreErr(tx.Rollback())
	}()
	var k NodeEnrollmentKey
	var used sql.NullTime
	err = tx.QueryRowContext(ctx,
		`SELECT id,token_hash,prefix,created_at,expires_at,used_at FROM node_enrollment_keys WHERE token_hash=?`, tokenHash).
		Scan(&k.ID, &k.TokenHash, &k.Prefix, &k.CreatedAt, &k.ExpiresAt, &used)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if used.Valid {
		return nil, ErrConflict
	}
	if !k.ExpiresAt.After(now) {
		return nil, ErrConflict
	}
	if _, err := tx.ExecContext(ctx, `UPDATE node_enrollment_keys SET used_at=? WHERE id=? AND used_at IS NULL`, now, k.ID); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	k.UsedAt = &now
	return &k, nil
}

func (s *SQLiteStore) DeleteNodeEnrollmentKey(ctx context.Context, id NodeEnrollmentKeyID) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM node_enrollment_keys WHERE id=?`, id)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *SQLiteStore) scanNode(row *sql.Row) (*Node, error) {
	var n Node
	var draining, local int
	var lastSeen sql.NullTime
	err := row.Scan(&n.ID, &n.Name, &n.Status, &draining, &local, &n.Address, &n.ProxyPort, &n.AgentVersion, &n.OS, &n.Arch, &n.ConnectionHint, &lastSeen, &n.CreatedAt, &n.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	n.Draining = draining != 0
	n.IsLocal = local != 0
	if lastSeen.Valid {
		t := lastSeen.Time
		n.LastSeenAt = &t
	}
	return &n, nil
}

func scanNodeRow(rows *sql.Rows) (*Node, error) {
	var n Node
	var draining, local int
	var lastSeen sql.NullTime
	err := rows.Scan(&n.ID, &n.Name, &n.Status, &draining, &local, &n.Address, &n.ProxyPort, &n.AgentVersion, &n.OS, &n.Arch, &n.ConnectionHint, &lastSeen, &n.CreatedAt, &n.UpdatedAt)
	if err != nil {
		return nil, err
	}
	n.Draining = draining != 0
	n.IsLocal = local != 0
	if lastSeen.Valid {
		t := lastSeen.Time
		n.LastSeenAt = &t
	}
	return &n, nil
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func nullableTime(t *time.Time) any {
	if t == nil {
		return nil
	}
	return *t
}
