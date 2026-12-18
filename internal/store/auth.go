package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

func (s *SQLiteStore) execAffected(ctx context.Context, query string, args ...any) error {
	res, err := s.db.ExecContext(ctx, query, args...)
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

func (s *SQLiteStore) GetAdmin(ctx context.Context) (*Admin, error) {
	var a Admin
	err := s.db.QueryRowContext(ctx,
		`SELECT id,username,password_hash,created_at,updated_at FROM admins ORDER BY created_at,id LIMIT 1`).
		Scan(&a.ID, &a.Username, &a.PasswordHash, &a.CreatedAt, &a.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}

func (s *SQLiteStore) CreateAdmin(ctx context.Context, a *Admin) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO admins (id,username,password_hash,created_at,updated_at) VALUES (?,?,?,?,?)`,
		a.ID, a.Username, a.PasswordHash, a.CreatedAt, a.UpdatedAt)
	return wrapConflict(err, "admin already exists")
}

func (s *SQLiteStore) CreateAdminWithOneTimeToken(ctx context.Context, a *Admin, tokenHash string, purpose OneTimeTokenPurpose, now time.Time) error {
	return s.withTx(ctx, func(tx *sql.Tx) error {
		var admins int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM admins`).Scan(&admins); err != nil {
			return err
		}
		if admins > 0 {
			return fmt.Errorf("%w: setup already completed", ErrConflict)
		}
		res, err := tx.ExecContext(ctx,
			`UPDATE one_time_tokens SET used_at=? WHERE token_hash=? AND purpose=? AND used_at IS NULL AND expires_at>?`,
			now, tokenHash, purpose, now)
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
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO admins (id,username,password_hash,created_at,updated_at) VALUES (?,?,?,?,?)`,
			a.ID, a.Username, a.PasswordHash, a.CreatedAt, a.UpdatedAt); err != nil {
			return wrapConflict(err, "admin already exists")
		}
		return nil
	})
}

func (s *SQLiteStore) SetAdminPasswordAndRevokeAll(ctx context.Context, adminID AdminID, oldHash, newHash string, now time.Time) error {
	return s.withTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`UPDATE admins SET password_hash=?,updated_at=? WHERE id=? AND password_hash=?`, newHash, now, adminID, oldHash)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrConflict
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE sessions SET revoked_at=? WHERE admin_id=? AND revoked_at IS NULL`, now, adminID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE api_tokens SET revoked_at=? WHERE revoked_at IS NULL`, now); err != nil {
			return err
		}
		return nil
	})
}

func (s *SQLiteStore) ReplaceOneTimeToken(ctx context.Context, t *OneTimeToken) error {
	return s.withTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM one_time_tokens WHERE purpose=? AND used_at IS NULL`, t.Purpose); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO one_time_tokens (id,purpose,token_hash,created_at,expires_at) VALUES (?,?,?,?,?)`,
			t.ID, t.Purpose, t.TokenHash, t.CreatedAt, t.ExpiresAt); err != nil {
			return err
		}
		return nil
	})
}

func (s *SQLiteStore) ValidOneTimeToken(ctx context.Context, tokenHash string, purpose OneTimeTokenPurpose, now time.Time) (bool, error) {
	var count int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM one_time_tokens WHERE token_hash=? AND purpose=? AND used_at IS NULL AND expires_at>?`,
		tokenHash, purpose, now).Scan(&count); err != nil {
		return false, err
	}
	return count > 0, nil
}

func (s *SQLiteStore) CreateSession(ctx context.Context, sess *Session) error {
	var revoked any
	if sess.RevokedAt != nil {
		revoked = *sess.RevokedAt
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO sessions (id,admin_id,token_hash,csrf_token,created_at,last_seen_at,idle_expires_at,absolute_expires_at,revoked_at)
		 VALUES (?,?,?,?,?,?,?,?,?)`,
		sess.ID, sess.AdminID, sess.TokenHash, sess.CSRFToken, sess.CreatedAt, sess.LastSeenAt,
		sess.IdleExpiresAt, sess.AbsoluteExpiresAt, revoked)
	return err
}

func insertSessionTx(ctx context.Context, tx *sql.Tx, sess *Session) error {
	var revoked any
	if sess.RevokedAt != nil {
		revoked = *sess.RevokedAt
	}
	_, err := tx.ExecContext(ctx,
		`INSERT INTO sessions (id,admin_id,token_hash,csrf_token,created_at,last_seen_at,idle_expires_at,absolute_expires_at,revoked_at)
		 VALUES (?,?,?,?,?,?,?,?,?)`,
		sess.ID, sess.AdminID, sess.TokenHash, sess.CSRFToken, sess.CreatedAt, sess.LastSeenAt,
		sess.IdleExpiresAt, sess.AbsoluteExpiresAt, revoked)
	return err
}

func checkAdminPasswordTx(ctx context.Context, tx *sql.Tx, adminID AdminID, passwordHash string) error {
	var current string
	if err := tx.QueryRowContext(ctx, `SELECT password_hash FROM admins WHERE id=?`, adminID).Scan(&current); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if current != passwordHash {
		return ErrConflict
	}
	return nil
}

func pruneConsoleAuthTx(ctx context.Context, tx *sql.Tx, now time.Time) error {
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM console_handoffs WHERE used_at IS NOT NULL OR expires_at<=?`, now); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx,
		`DELETE FROM console_sessions WHERE revoked_at IS NOT NULL OR session_id IN (
			SELECT id FROM sessions WHERE revoked_at IS NOT NULL OR idle_expires_at<=? OR absolute_expires_at<=?
		)`, now, now)
	return err
}

func insertConsoleHandoffTx(ctx context.Context, tx *sql.Tx, h *ConsoleHandoff) error {
	var used any
	if h.UsedAt != nil {
		used = *h.UsedAt
	}
	_, err := tx.ExecContext(ctx,
		`INSERT INTO console_handoffs (id,session_id,token_hash,created_at,expires_at,used_at) VALUES (?,?,?,?,?,?)`,
		h.ID, h.SessionID, h.TokenHash, h.CreatedAt, h.ExpiresAt, used)
	return err
}

func (s *SQLiteStore) CreateSessionIfPasswordUnchanged(ctx context.Context, adminID AdminID, passwordHash string, sess *Session) error {
	return s.withTx(ctx, func(tx *sql.Tx) error {
		if err := checkAdminPasswordTx(ctx, tx, adminID, passwordHash); err != nil {
			return err
		}
		return insertSessionTx(ctx, tx, sess)
	})
}

func (s *SQLiteStore) CreateSessionWithConsoleHandoffIfPasswordUnchanged(ctx context.Context, adminID AdminID, passwordHash string, sess *Session, h *ConsoleHandoff) error {
	return s.withTx(ctx, func(tx *sql.Tx) error {
		if err := checkAdminPasswordTx(ctx, tx, adminID, passwordHash); err != nil {
			return err
		}
		if err := pruneConsoleAuthTx(ctx, tx, sess.CreatedAt); err != nil {
			return err
		}
		if err := insertSessionTx(ctx, tx, sess); err != nil {
			return err
		}
		return insertConsoleHandoffTx(ctx, tx, h)
	})
}

const sessionColumns = `id,admin_id,token_hash,csrf_token,created_at,last_seen_at,idle_expires_at,absolute_expires_at,revoked_at`

const qualifiedSessionColumns = `s.id,s.admin_id,s.token_hash,s.csrf_token,s.created_at,s.last_seen_at,s.idle_expires_at,s.absolute_expires_at,s.revoked_at`

func scanSession(row *sql.Row) (*Session, error) {
	var sess Session
	var revoked sql.NullTime
	err := row.Scan(&sess.ID, &sess.AdminID, &sess.TokenHash, &sess.CSRFToken, &sess.CreatedAt, &sess.LastSeenAt,
		&sess.IdleExpiresAt, &sess.AbsoluteExpiresAt, &revoked)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if revoked.Valid {
		t := revoked.Time
		sess.RevokedAt = &t
	}
	return &sess, nil
}

func (s *SQLiteStore) GetSessionByTokenHash(ctx context.Context, tokenHash string) (*Session, error) {
	return scanSession(s.db.QueryRowContext(ctx,
		`SELECT `+sessionColumns+` FROM sessions WHERE token_hash=?`, tokenHash))
}

func (s *SQLiteStore) TouchSession(ctx context.Context, sessionID SessionID, lastSeen, idleExpires time.Time) error {
	return s.execAffected(ctx,
		`UPDATE sessions SET last_seen_at=?,idle_expires_at=? WHERE id=? AND revoked_at IS NULL`,
		lastSeen, idleExpires, sessionID)
}

func (s *SQLiteStore) RevokeSession(ctx context.Context, sessionID SessionID, now time.Time) error {
	return s.execAffected(ctx, `UPDATE sessions SET revoked_at=? WHERE id=? AND revoked_at IS NULL`, now, sessionID)
}

func (s *SQLiteStore) RevokeAllSessions(ctx context.Context, adminID AdminID, now time.Time) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE sessions SET revoked_at=? WHERE admin_id=? AND revoked_at IS NULL`, now, adminID)
	return err
}

func (s *SQLiteStore) CreateConsoleHandoff(ctx context.Context, h *ConsoleHandoff) error {
	return s.withTx(ctx, func(tx *sql.Tx) error {
		if err := pruneConsoleAuthTx(ctx, tx, h.CreatedAt); err != nil {
			return err
		}
		return insertConsoleHandoffTx(ctx, tx, h)
	})
}

func consumeConsoleHandoffTx(ctx context.Context, tx *sql.Tx, tokenHash string, now time.Time) (*Session, error) {
	res, err := tx.ExecContext(ctx,
		`UPDATE console_handoffs SET used_at=? WHERE token_hash=? AND used_at IS NULL AND expires_at>?`,
		now, tokenHash, now)
	if err != nil {
		return nil, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, ErrNotFound
	}
	sess, err := scanSession(tx.QueryRowContext(ctx,
		`SELECT `+qualifiedSessionColumns+`
		 FROM console_handoffs h JOIN sessions s ON s.id=h.session_id
		 WHERE h.token_hash=? AND s.revoked_at IS NULL AND s.idle_expires_at>? AND s.absolute_expires_at>?`,
		tokenHash, now, now))
	if err != nil {
		return nil, err
	}
	if err := pruneConsoleAuthTx(ctx, tx, now); err != nil {
		return nil, err
	}
	return sess, nil
}

func (s *SQLiteStore) ConsumeConsoleHandoff(ctx context.Context, tokenHash string, now time.Time) (*Session, error) {
	var sess *Session
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		var err error
		sess, err = consumeConsoleHandoffTx(ctx, tx, tokenHash, now)
		return err
	})
	if err != nil {
		return nil, err
	}
	return sess, nil
}

func (s *SQLiteStore) ExchangeConsoleHandoff(ctx context.Context, tokenHash string, now time.Time, cs *ConsoleSession) (*Session, error) {
	var sess *Session
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		var err error
		sess, err = consumeConsoleHandoffTx(ctx, tx, tokenHash, now)
		if err != nil {
			return err
		}
		cs.SessionID = sess.ID
		var revoked any
		if cs.RevokedAt != nil {
			revoked = *cs.RevokedAt
		}
		_, err = tx.ExecContext(ctx,
			`INSERT INTO console_sessions (id,session_id,token_hash,created_at,revoked_at) VALUES (?,?,?,?,?)`,
			cs.ID, cs.SessionID, cs.TokenHash, cs.CreatedAt, revoked)
		return err
	})
	if err != nil {
		return nil, err
	}
	return sess, nil
}

func (s *SQLiteStore) CreateConsoleSession(ctx context.Context, cs *ConsoleSession) error {
	return s.withTx(ctx, func(tx *sql.Tx) error {
		if err := pruneConsoleAuthTx(ctx, tx, cs.CreatedAt); err != nil {
			return err
		}
		var revoked any
		if cs.RevokedAt != nil {
			revoked = *cs.RevokedAt
		}
		_, err := tx.ExecContext(ctx,
			`INSERT INTO console_sessions (id,session_id,token_hash,created_at,revoked_at) VALUES (?,?,?,?,?)`,
			cs.ID, cs.SessionID, cs.TokenHash, cs.CreatedAt, revoked)
		return err
	})
}

func (s *SQLiteStore) GetConsoleSessionByTokenHash(ctx context.Context, tokenHash string) (*ConsoleSession, *Session, error) {
	var cs ConsoleSession
	var sess Session
	var csRevoked, sessRevoked sql.NullTime
	err := s.db.QueryRowContext(ctx,
		`SELECT c.id,c.session_id,c.token_hash,c.created_at,c.revoked_at,`+qualifiedSessionColumns+`
		 FROM console_sessions c JOIN sessions s ON s.id=c.session_id
		 WHERE c.token_hash=?`, tokenHash).
		Scan(&cs.ID, &cs.SessionID, &cs.TokenHash, &cs.CreatedAt, &csRevoked,
			&sess.ID, &sess.AdminID, &sess.TokenHash, &sess.CSRFToken, &sess.CreatedAt, &sess.LastSeenAt,
			&sess.IdleExpiresAt, &sess.AbsoluteExpiresAt, &sessRevoked)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, ErrNotFound
	}
	if err != nil {
		return nil, nil, err
	}
	if csRevoked.Valid {
		t := csRevoked.Time
		cs.RevokedAt = &t
	}
	if sessRevoked.Valid {
		t := sessRevoked.Time
		sess.RevokedAt = &t
	}
	return &cs, &sess, nil
}

func (s *SQLiteStore) CreateAPIToken(ctx context.Context, t *APIToken) error {
	var expires, revoked any
	if t.ExpiresAt != nil {
		expires = *t.ExpiresAt
	}
	if t.RevokedAt != nil {
		revoked = *t.RevokedAt
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO api_tokens (id,name,scope,token_hash,prefix,created_at,expires_at,last_used_at,revoked_at)
		 VALUES (?,?,?,?,?,?,?,?,?)`,
		t.ID, t.Name, t.Scope, t.TokenHash, t.Prefix, t.CreatedAt, expires, t.LastUsedAt, revoked)
	return err
}

func (s *SQLiteStore) CreateAPITokenIfCredentialValid(ctx context.Context, adminID AdminID, passwordHash string, sessionID SessionID, tokenID APITokenID, now time.Time, t *APIToken) error {
	return s.withTx(ctx, func(tx *sql.Tx) error {
		var current string
		if err := tx.QueryRowContext(ctx, `SELECT password_hash FROM admins WHERE id=?`, adminID).Scan(&current); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if current != passwordHash {
			return ErrConflict
		}
		switch {
		case sessionID != "":
			var count int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM sessions WHERE id=? AND admin_id=? AND revoked_at IS NULL AND idle_expires_at>? AND absolute_expires_at>?`, sessionID, adminID, now, now).Scan(&count); err != nil {
				return err
			}
			if count == 0 {
				return ErrConflict
			}
		case tokenID != "":
			var count int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM api_tokens WHERE id=? AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at>?)`, tokenID, now).Scan(&count); err != nil {
				return err
			}
			if count == 0 {
				return ErrConflict
			}
		default:
			return ErrConflict
		}
		var expires, revoked any
		if t.ExpiresAt != nil {
			expires = *t.ExpiresAt
		}
		if t.RevokedAt != nil {
			revoked = *t.RevokedAt
		}
		_, err := tx.ExecContext(ctx,
			`INSERT INTO api_tokens (id,name,scope,token_hash,prefix,created_at,expires_at,last_used_at,revoked_at)
			 VALUES (?,?,?,?,?,?,?,?,?)`,
			t.ID, t.Name, t.Scope, t.TokenHash, t.Prefix, t.CreatedAt, expires, t.LastUsedAt, revoked)
		return err
	})
}

func (s *SQLiteStore) ListAPITokens(ctx context.Context) ([]*APIToken, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id,name,scope,token_hash,prefix,created_at,expires_at,last_used_at,revoked_at
		 FROM api_tokens ORDER BY created_at DESC,id DESC`)
	if err != nil {
		return nil, err
	}
	defer closeRows(rows)
	var out []*APIToken
	for rows.Next() {
		t, err := scanAPIToken(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *SQLiteStore) GetAPITokenByTokenHash(ctx context.Context, tokenHash string) (*APIToken, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT id,name,scope,token_hash,prefix,created_at,expires_at,last_used_at,revoked_at
		 FROM api_tokens WHERE token_hash=?`, tokenHash)
	t, err := scanAPIToken(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return t, err
}

func scanAPIToken(sc interface{ Scan(...any) error }) (*APIToken, error) {
	var t APIToken
	var expires, used, revoked sql.NullTime
	err := sc.Scan(&t.ID, &t.Name, &t.Scope, &t.TokenHash, &t.Prefix, &t.CreatedAt, &expires, &used, &revoked)
	if err != nil {
		return nil, err
	}
	if expires.Valid {
		v := expires.Time
		t.ExpiresAt = &v
	}
	if used.Valid {
		v := used.Time
		t.LastUsedAt = &v
	}
	if revoked.Valid {
		v := revoked.Time
		t.RevokedAt = &v
	}
	return &t, nil
}

func (s *SQLiteStore) TouchAPIToken(ctx context.Context, tokenID APITokenID, now time.Time) error {
	return s.execAffected(ctx, `UPDATE api_tokens SET last_used_at=? WHERE id=? AND revoked_at IS NULL`, now, tokenID)
}

func (s *SQLiteStore) RevokeAPIToken(ctx context.Context, tokenID APITokenID, now time.Time) error {
	return s.execAffected(ctx, `UPDATE api_tokens SET revoked_at=? WHERE id=? AND revoked_at IS NULL`, now, tokenID)
}
