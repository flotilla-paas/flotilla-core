package store

import (
	"context"
	"errors"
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
