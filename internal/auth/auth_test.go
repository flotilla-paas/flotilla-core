package auth

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/flotilla-paas/flotilla-core/internal/store"
)

func newTestService(t *testing.T) (*Service, *store.SQLiteStore, *time.Time) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "flotilla.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	cfg := DefaultConfig()
	cfg.Now = func() time.Time { return now }
	cfg.RateLimitMax = 3
	cfg.RateLimitWindow = time.Minute
	return New(st, cfg), st, &now
}

func TestArgon2idPasswordHashAndVerify(t *testing.T) {
	first, err := HashPassword("correct horse battery staple")
	if err != nil {
		t.Fatalf("hash first: %v", err)
	}
	second, err := HashPassword("correct horse battery staple")
	if err != nil {
		t.Fatalf("hash second: %v", err)
	}
	if first == second {
		t.Fatal("hashes reused a salt")
	}
	if !strings.HasPrefix(first, "$argon2id$v=19$m=65536,t=3,p=2$") {
		t.Fatalf("unexpected encoding %q", first)
	}
	ok, err := VerifyPassword(first, "correct horse battery staple")
	if err != nil || !ok {
		t.Fatalf("verify correct = %v, %v", ok, err)
	}
	ok, err = VerifyPassword(first, "wrong")
	if err != nil || ok {
		t.Fatalf("verify wrong = %v, %v", ok, err)
	}
	if _, err := VerifyPassword("not-a-hash", "x"); !errors.Is(err, ErrInvalidHash) {
		t.Fatalf("invalid hash error = %v", err)
	}
}

func TestSetupTokenIsSingleUseAndExpires(t *testing.T) {
	ctx := context.Background()
	svc, _, _ := newTestService(t)
	token, err := svc.EnsureSetupToken(ctx)
	if err != nil {
		t.Fatalf("ensure setup token: %v", err)
	}
	if !strings.HasPrefix(token, "stp_") {
		t.Fatalf("setup token prefix = %q", token)
	}
	if _, err := svc.Setup(ctx, "stp_wrong", "admin", "password123"); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("wrong setup token error = %v", err)
	}
	admin, err := svc.Setup(ctx, token, "owner", "password123")
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	if admin.Username != "owner" || admin.ID == "" {
		t.Fatalf("admin = %+v", admin)
	}
	ok, err := VerifyPassword(admin.PasswordHash, "password123")
	if err != nil || !ok {
		t.Fatalf("stored password = %v, %v", ok, err)
	}
	if _, err := svc.Setup(ctx, token, "admin", "other-password"); err == nil {
		t.Fatal("reused setup token succeeded")
	}
	if _, err := svc.EnsureSetupToken(ctx); !errors.Is(err, ErrSetupComplete) {
		t.Fatalf("ensure token after setup = %v", err)
	}
	if exists, err := svc.HasAdmin(ctx); err != nil || !exists {
		t.Fatalf("has admin = %v, %v", exists, err)
	}

	svc2, _, now2 := newTestService(t)
	token2, err := svc2.EnsureSetupToken(ctx)
	if err != nil {
		t.Fatalf("ensure second setup token: %v", err)
	}
	*now2 = now2.Add(48 * time.Hour)
	if _, err := svc2.Setup(ctx, token2, "admin", "password123"); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("expired setup token error = %v", err)
	}
}

func TestLoginSessionIdleAbsoluteAndLogout(t *testing.T) {
	ctx := context.Background()
	svc, _, now := newTestService(t)
	if _, err := svc.Bootstrap(ctx, "admin", "password123"); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	if _, err := svc.Login(ctx, "admin", "wrong"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("wrong password error = %v", err)
	}
	result, err := svc.Login(ctx, "", "password123")
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	if result.Token == "" || result.CSRFToken == "" {
		t.Fatalf("login result = %+v", result)
	}
	if strings.Contains(result.Token, result.Session.TokenHash) {
		t.Fatal("raw session token matched stored hash")
	}
	start := *now
	*now = start.Add(8 * 24 * time.Hour)
	if _, err := svc.AuthenticateSession(ctx, result.Token, *now); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("idle expiry error = %v", err)
	}

	*now = start
	result, err = svc.Login(ctx, "admin", "password123")
	if err != nil {
		t.Fatalf("login second: %v", err)
	}
	if _, err := svc.AuthenticateSession(ctx, result.Token, start.Add(6*24*time.Hour)); err != nil {
		t.Fatalf("touch session: %v", err)
	}
	if _, err := svc.AuthenticateSession(ctx, result.Token, start.Add(31*24*time.Hour)); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("absolute expiry error = %v", err)
	}

	*now = start
	result, err = svc.Login(ctx, "admin", "password123")
	if err != nil {
		t.Fatalf("login third: %v", err)
	}
	if err := svc.Logout(ctx, result.Session); err != nil {
		t.Fatalf("logout: %v", err)
	}
	if _, err := svc.AuthenticateSession(ctx, result.Token, start); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("revoked session error = %v", err)
	}
	if err := svc.Logout(ctx, nil); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("nil logout error = %v", err)
	}
}

func TestConsoleHandoffIsSingleUseExpiringAndRevokedWithSession(t *testing.T) {
	ctx := context.Background()
	svc, _, now := newTestService(t)
	if _, err := svc.Bootstrap(ctx, "admin", "password123"); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	login, err := svc.Login(ctx, "admin", "password123")
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	if !strings.HasPrefix(login.ConsoleHandoff, "hnd_") {
		t.Fatalf("handoff = %q", login.ConsoleHandoff)
	}
	exchanged, err := svc.ExchangeConsoleHandoff(ctx, login.ConsoleHandoff)
	if err != nil {
		t.Fatalf("exchange handoff: %v", err)
	}
	if !strings.HasPrefix(exchanged.Token, "flc_") || exchanged.ConsoleSession.SessionID != login.Session.ID {
		t.Fatalf("console login = %+v", exchanged)
	}
	if _, err := svc.ExchangeConsoleHandoff(ctx, login.ConsoleHandoff); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("reused handoff error = %v", err)
	}
	p, err := svc.AuthenticateConsoleSession(ctx, exchanged.Token, *now)
	if err != nil || p.Session == nil || p.Session.ID != login.Session.ID {
		t.Fatalf("authenticate console session = %+v, %v", p, err)
	}
	if err := svc.Logout(ctx, login.Session); err != nil {
		t.Fatalf("logout: %v", err)
	}
	if _, err := svc.AuthenticateConsoleSession(ctx, exchanged.Token, *now); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("console session after logout error = %v", err)
	}
	login2, err := svc.Login(ctx, "admin", "password123")
	if err != nil {
		t.Fatalf("login second: %v", err)
	}
	*now = now.Add(2 * time.Minute)
	if _, err := svc.ExchangeConsoleHandoff(ctx, login2.ConsoleHandoff); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("expired handoff error = %v", err)
	}
}

func TestAPITokenLifecycleAndPasswordChangeRevocation(t *testing.T) {
	ctx := context.Background()
	svc, _, now := newTestService(t)
	if _, err := svc.Bootstrap(ctx, "admin", "password123"); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	login, err := svc.Login(ctx, "admin", "password123")
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	if _, _, err := svc.CreateAPIToken(ctx, "", nil); !errors.Is(err, ErrValidation) {
		t.Fatalf("empty token name error = %v", err)
	}
	expired := now.Add(-time.Hour)
	if _, _, err := svc.CreateAPIToken(ctx, "expired", &expired); !errors.Is(err, ErrValidation) {
		t.Fatalf("past expiry error = %v", err)
	}
	token, raw, err := svc.CreateAPIToken(ctx, "cli", nil)
	if err != nil {
		t.Fatalf("create token: %v", err)
	}
	if !strings.HasPrefix(raw, "flt_") || token.TokenHash == raw || len(token.TokenHash) != 64 {
		t.Fatalf("token = %+v raw=%q", token, raw)
	}
	if token.Scope != store.TokenScopeAdmin || token.Prefix == "" {
		t.Fatalf("token metadata = %+v", token)
	}
	p, err := svc.Authenticate(ctx, "", raw, *now)
	if err != nil || p.APIToken == nil || p.Session != nil {
		t.Fatalf("authenticate token = %+v, %v", p, err)
	}
	tokens, err := svc.ListAPITokens(ctx)
	if err != nil || len(tokens) != 1 || tokens[0].LastUsedAt == nil {
		t.Fatalf("list tokens = %+v, %v", tokens, err)
	}
	future := now.Add(time.Hour)
	if _, shortRaw, err := svc.CreateAPIToken(ctx, "short", &future); err != nil {
		t.Fatalf("create expiring token: %v", err)
	} else if _, err := svc.Authenticate(ctx, "", shortRaw, now.Add(2*time.Hour)); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("expired token error = %v", err)
	}
	if err := svc.RevokeAPIToken(ctx, token.ID); err != nil {
		t.Fatalf("revoke token: %v", err)
	}
	if _, err := svc.Authenticate(ctx, "", raw, *now); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("revoked token error = %v", err)
	}

	token2, raw2, err := svc.CreateAPIToken(ctx, "cli2", nil)
	if err != nil {
		t.Fatalf("create token2: %v", err)
	}
	if err := svc.ChangePassword(ctx, &Principal{Session: login.Session, Admin: login.Admin, APIToken: nil}, "wrong", "new-password"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("wrong current password error = %v", err)
	}
	if err := svc.ChangePassword(ctx, &Principal{Session: login.Session, Admin: login.Admin}, "password123", "new-password"); err != nil {
		t.Fatalf("change password: %v", err)
	}
	if _, err := svc.AuthenticateSession(ctx, login.Token, *now); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("session survived password change: %v", err)
	}
	if _, err := svc.Authenticate(ctx, "", raw2, *now); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("token survived password change: %v", err)
	}
	if _, err := svc.Login(ctx, "admin", "password123"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("old password login error = %v", err)
	}
	if _, err := svc.Login(ctx, "admin", "new-password"); err != nil {
		t.Fatalf("new password login: %v", err)
	}
	if err := svc.ChangePassword(ctx, &Principal{APIToken: token2, Admin: login.Admin}, "new-password", "x"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("bearer password change error = %v", err)
	}
}

func TestCreateAPITokenForPrincipalRejectsStalePassword(t *testing.T) {
	ctx := context.Background()
	svc, _, _ := newTestService(t)
	if _, err := svc.Bootstrap(ctx, "admin", "password123"); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	login, err := svc.Login(ctx, "admin", "password123")
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	principal := &Principal{Admin: login.Admin, Session: login.Session}
	if err := svc.ChangePassword(ctx, principal, "password123", "new-password"); err != nil {
		t.Fatalf("change password: %v", err)
	}
	if _, _, err := svc.CreateAPITokenForPrincipal(ctx, principal, "stale", nil); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("stale token creation error = %v, want unauthenticated", err)
	}
}

func TestRateLimiterWindow(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	limiter := newRateLimiter(2, time.Minute, func() time.Time { return now })
	if !limiter.attempt("a") {
		t.Fatal("initial attempt blocked")
	}
	if !limiter.attempt("a") {
		t.Fatal("second attempt blocked")
	}
	if limiter.attempt("a") {
		t.Fatal("third attempt allowed")
	}
	if !limiter.attempt("b") {
		t.Fatal("independent key blocked")
	}
	now = now.Add(2 * time.Minute)
	if !limiter.attempt("a") {
		t.Fatal("window did not reset")
	}
	limiter.reset("a")
	if !limiter.attempt("a") {
		t.Fatal("reset did not clear key")
	}
}

func TestRateLimiterEvictsExpiredEntries(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	limiter := newRateLimiter(1, time.Minute, func() time.Time { return now })
	for i := 0; i < 20; i++ {
		if !limiter.attempt(strings.Repeat("k", i+1)) {
			t.Fatalf("attempt %d blocked", i)
		}
	}
	now = now.Add(2 * time.Minute)
	if !limiter.attempt("fresh") {
		t.Fatal("fresh attempt blocked")
	}
	if len(limiter.entries) != 1 {
		t.Fatalf("entries = %d, want 1", len(limiter.entries))
	}
}
