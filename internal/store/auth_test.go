package store

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestCreateAdminEnforcesSingleAdmin(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	now := time.Now().UTC()
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			a := &Admin{
				ID:           AdminID("adm_" + string(rune('a'+i))),
				Username:     "admin" + string(rune('a'+i)),
				PasswordHash: "hash",
				CreatedAt:    now,
				UpdatedAt:    now,
			}
			errs <- st.CreateAdmin(ctx, a)
		}(i)
	}
	wg.Wait()
	close(errs)
	created := 0
	for err := range errs {
		if err == nil {
			created++
			continue
		}
		if !errors.Is(err, ErrConflict) {
			t.Fatalf("create admin error = %v", err)
		}
	}
	if created != 1 {
		t.Fatalf("created admins = %d, want 1", created)
	}
}

func TestTouchRevokedSessionAndTokenReturnsNotFound(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	now := time.Now().UTC()
	admin := &Admin{ID: "adm_1", Username: "admin", PasswordHash: "hash", CreatedAt: now, UpdatedAt: now}
	if err := st.CreateAdmin(ctx, admin); err != nil {
		t.Fatalf("create admin: %v", err)
	}
	session := &Session{
		ID:                "ses_1",
		AdminID:           admin.ID,
		TokenHash:         "session-hash",
		CSRFToken:         "csrf",
		CreatedAt:         now,
		LastSeenAt:        now,
		IdleExpiresAt:     now.Add(time.Hour),
		AbsoluteExpiresAt: now.Add(24 * time.Hour),
	}
	if err := st.CreateSession(ctx, session); err != nil {
		t.Fatalf("create session: %v", err)
	}
	if err := st.RevokeSession(ctx, session.ID, now); err != nil {
		t.Fatalf("revoke session: %v", err)
	}
	if err := st.TouchSession(ctx, session.ID, now, now.Add(time.Hour)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("touch revoked session error = %v", err)
	}
	token := &APIToken{
		ID:        "tok_1",
		Name:      "cli",
		Scope:     TokenScopeAdmin,
		TokenHash: "token-hash",
		Prefix:    "flt_123",
		CreatedAt: now,
	}
	if err := st.CreateAPIToken(ctx, token); err != nil {
		t.Fatalf("create token: %v", err)
	}
	if err := st.RevokeAPIToken(ctx, token.ID, now); err != nil {
		t.Fatalf("revoke token: %v", err)
	}
	if err := st.TouchAPIToken(ctx, token.ID, now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("touch revoked token error = %v", err)
	}
}

func TestAuthSingletonIndexMigratesExistingDatabase(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "flotilla.db")
	st, err := Open(path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if _, err := st.db.ExecContext(ctx, `DROP INDEX idx_admins_singleton`); err != nil {
		t.Fatalf("drop index: %v", err)
	}
	if _, err := st.db.ExecContext(ctx, `DELETE FROM schema_migrations WHERE version=4`); err != nil {
		t.Fatalf("remove migration version: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	st, err = Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer func() {
		if err := st.Close(); err != nil {
			t.Errorf("close reopened: %v", err)
		}
	}()
	now := time.Now().UTC()
	if _, err := st.db.ExecContext(ctx,
		`INSERT INTO admins (id,username,password_hash,created_at,updated_at) VALUES (?,?,?,?,?)`,
		"adm_1", "admin", "hash", now, now); err != nil {
		t.Fatalf("insert first admin: %v", err)
	}
	if _, err := st.db.ExecContext(ctx,
		`INSERT INTO admins (id,username,password_hash,created_at,updated_at) VALUES (?,?,?,?,?)`,
		"adm_2", "other", "hash", now, now); err == nil {
		t.Fatal("second admin insert succeeded after singleton index migration")
	}
}

func TestCreateSessionWithHandoffRollsBackOnHandoffFailure(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	now := time.Now().UTC()
	admin := &Admin{ID: "adm_1", Username: "admin", PasswordHash: "hash", CreatedAt: now, UpdatedAt: now}
	if err := st.CreateAdmin(ctx, admin); err != nil {
		t.Fatalf("create admin: %v", err)
	}
	base := &Session{
		ID:                "ses_base",
		AdminID:           admin.ID,
		TokenHash:         "base-hash",
		CSRFToken:         "csrf",
		CreatedAt:         now,
		LastSeenAt:        now,
		IdleExpiresAt:     now.Add(time.Hour),
		AbsoluteExpiresAt: now.Add(24 * time.Hour),
	}
	if err := st.CreateSession(ctx, base); err != nil {
		t.Fatalf("create base session: %v", err)
	}
	if err := st.CreateConsoleHandoff(ctx, &ConsoleHandoff{ID: "chf_base", SessionID: base.ID, TokenHash: "dup-token-hash", CreatedAt: now, ExpiresAt: now.Add(time.Minute)}); err != nil {
		t.Fatalf("create base handoff: %v", err)
	}
	orphan := &Session{
		ID:                "ses_orphan",
		AdminID:           admin.ID,
		TokenHash:         "orphan-hash",
		CSRFToken:         "csrf2",
		CreatedAt:         now,
		LastSeenAt:        now,
		IdleExpiresAt:     now.Add(time.Hour),
		AbsoluteExpiresAt: now.Add(24 * time.Hour),
	}
	badHandoff := &ConsoleHandoff{ID: "chf_dup", SessionID: orphan.ID, TokenHash: "dup-token-hash", CreatedAt: now, ExpiresAt: now.Add(time.Minute)}
	if err := st.CreateSessionWithConsoleHandoffIfPasswordUnchanged(ctx, admin.ID, admin.PasswordHash, orphan, badHandoff); err == nil {
		t.Fatal("duplicate handoff insert succeeded")
	}
	if _, err := st.GetSessionByTokenHash(ctx, "orphan-hash"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("orphan session lookup error = %v", err)
	}
}

func TestConsoleHandoffAndConsoleSessionPruning(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	now := time.Now().UTC()
	admin := &Admin{ID: "adm_1", Username: "admin", PasswordHash: "hash", CreatedAt: now, UpdatedAt: now}
	if err := st.CreateAdmin(ctx, admin); err != nil {
		t.Fatalf("create admin: %v", err)
	}
	session := &Session{
		ID:                "ses_1",
		AdminID:           admin.ID,
		TokenHash:         "session-hash",
		CSRFToken:         "csrf",
		CreatedAt:         now,
		LastSeenAt:        now,
		IdleExpiresAt:     now.Add(24 * time.Hour),
		AbsoluteExpiresAt: now.Add(48 * time.Hour),
	}
	if err := st.CreateSession(ctx, session); err != nil {
		t.Fatalf("create session: %v", err)
	}
	if err := st.CreateConsoleHandoff(ctx, &ConsoleHandoff{ID: "chf_expired", SessionID: session.ID, TokenHash: "expired-hash", CreatedAt: now, ExpiresAt: now.Add(time.Minute)}); err != nil {
		t.Fatalf("create expired handoff: %v", err)
	}
	later := now.Add(2 * time.Minute)
	if err := st.CreateConsoleHandoff(ctx, &ConsoleHandoff{ID: "chf_live", SessionID: session.ID, TokenHash: "live-hash", CreatedAt: later, ExpiresAt: later.Add(time.Minute)}); err != nil {
		t.Fatalf("create live handoff: %v", err)
	}
	var count int
	if err := st.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM console_handoffs WHERE token_hash='expired-hash'`).Scan(&count); err != nil {
		t.Fatalf("count expired handoff: %v", err)
	}
	if count != 0 {
		t.Fatalf("expired handoff retained: %d", count)
	}
	if _, err := st.ExchangeConsoleHandoff(ctx, "live-hash", later, &ConsoleSession{ID: "cses_1", TokenHash: "console-hash", CreatedAt: later}); err != nil {
		t.Fatalf("exchange handoff: %v", err)
	}
	if err := st.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM console_handoffs WHERE token_hash='live-hash'`).Scan(&count); err != nil {
		t.Fatalf("count consumed handoff: %v", err)
	}
	if count != 0 {
		t.Fatalf("consumed handoff retained: %d", count)
	}
	if err := st.RevokeSession(ctx, session.ID, later); err != nil {
		t.Fatalf("revoke session: %v", err)
	}
	if err := st.CreateConsoleHandoff(ctx, &ConsoleHandoff{ID: "chf_after", SessionID: session.ID, TokenHash: "after-hash", CreatedAt: later, ExpiresAt: later.Add(time.Minute)}); err != nil {
		t.Fatalf("create cleanup handoff: %v", err)
	}
	if err := st.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM console_sessions WHERE token_hash='console-hash'`).Scan(&count); err != nil {
		t.Fatalf("count console sessions: %v", err)
	}
	if count != 0 {
		t.Fatalf("revoked console session retained: %d", count)
	}
}

func TestExchangeConsoleHandoffIsAtomic(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	now := time.Now().UTC()
	admin := &Admin{ID: "adm_1", Username: "admin", PasswordHash: "hash", CreatedAt: now, UpdatedAt: now}
	if err := st.CreateAdmin(ctx, admin); err != nil {
		t.Fatalf("create admin: %v", err)
	}
	session := &Session{
		ID:                "ses_1",
		AdminID:           admin.ID,
		TokenHash:         "session-hash",
		CSRFToken:         "csrf",
		CreatedAt:         now,
		LastSeenAt:        now,
		IdleExpiresAt:     now.Add(time.Hour),
		AbsoluteExpiresAt: now.Add(24 * time.Hour),
	}
	if err := st.CreateSession(ctx, session); err != nil {
		t.Fatalf("create session: %v", err)
	}
	handoff := &ConsoleHandoff{ID: "chf_1", SessionID: session.ID, TokenHash: "handoff-hash", CreatedAt: now, ExpiresAt: now.Add(time.Minute)}
	if err := st.CreateConsoleHandoff(ctx, handoff); err != nil {
		t.Fatalf("create handoff: %v", err)
	}
	if _, err := st.db.ExecContext(ctx,
		`INSERT INTO console_sessions (id,session_id,token_hash,created_at,revoked_at) VALUES (?,?,?,?,?)`,
		"cses_dup", session.ID, "existing-hash", now, nil); err != nil {
		t.Fatalf("create existing console session: %v", err)
	}
	dup := &ConsoleSession{ID: "cses_dup", TokenHash: "dup-hash", CreatedAt: now}
	if _, err := st.ExchangeConsoleHandoff(ctx, "handoff-hash", now, dup); err == nil {
		t.Fatal("exchange with duplicate console session succeeded")
	}
	fresh := &ConsoleSession{ID: "cses_fresh", TokenHash: "fresh-hash", CreatedAt: now}
	sess, err := st.ExchangeConsoleHandoff(ctx, "handoff-hash", now, fresh)
	if err != nil || sess.ID != session.ID || fresh.SessionID != session.ID {
		t.Fatalf("retry exchange = %+v, %+v, %v", sess, fresh, err)
	}
	if _, err := st.ExchangeConsoleHandoff(ctx, "handoff-hash", now, &ConsoleSession{ID: "cses_late", TokenHash: "late-hash", CreatedAt: now}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("reused handoff error = %v", err)
	}
}
