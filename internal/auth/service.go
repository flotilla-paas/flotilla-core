package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/flotilla-paas/flotilla-core/internal/store"
)

var (
	ErrUnauthenticated    = errors.New("unauthenticated")
	ErrInvalidCredentials = errors.New("invalid credentials")
	ErrSetupComplete      = errors.New("setup already completed")
	ErrValidation         = errors.New("validation")
	ErrForbidden          = errors.New("forbidden")
	ErrRateLimited        = errors.New("rate limited")
)

type Config struct {
	CookieName          string
	LegacyCookieDomains []string
	ConsoleCookieName   string
	ConsoleOrigin       string
	AllowedOrigins      []string
	TrustedProxies      []string
	TrustedProxySecret  string
	SetupTokenPath      string
	SessionIdleTTL      time.Duration
	SessionAbsoluteTTL  time.Duration
	ConsoleHandoffTTL   time.Duration
	SetupTokenTTL       time.Duration
	RateLimitWindow     time.Duration
	RateLimitMax        int
	AdminUsername       string
	Now                 func() time.Time
}

func DefaultConfig() Config {
	return Config{
		CookieName:         "flotilla_session",
		ConsoleCookieName:  "flotilla_console_session",
		SessionIdleTTL:     7 * 24 * time.Hour,
		SessionAbsoluteTTL: 30 * 24 * time.Hour,
		ConsoleHandoffTTL:  60 * time.Second,
		SetupTokenTTL:      24 * time.Hour,
		RateLimitWindow:    time.Minute,
		RateLimitMax:       10,
		AdminUsername:      "admin",
	}
}

type Principal struct {
	Admin    *store.Admin
	Session  *store.Session
	APIToken *store.APIToken
}

type LoginResult struct {
	Admin          *store.Admin
	Session        *store.Session
	Token          string
	CSRFToken      string
	ConsoleHandoff string
}

type ConsoleLoginResult struct {
	Session        *store.Session
	ConsoleSession *store.ConsoleSession
	Token          string
}

type Service struct {
	st      store.Store
	cfg     Config
	now     func() time.Time
	limiter *rateLimiter
}

func New(st store.Store, cfg Config) *Service {
	if cfg.CookieName == "" {
		cfg.CookieName = "flotilla_session"
	}
	if cfg.ConsoleCookieName == "" {
		cfg.ConsoleCookieName = "flotilla_console_session"
	}
	if cfg.SessionIdleTTL <= 0 {
		cfg.SessionIdleTTL = 7 * 24 * time.Hour
	}
	if cfg.SessionAbsoluteTTL <= 0 {
		cfg.SessionAbsoluteTTL = 30 * 24 * time.Hour
	}
	if cfg.ConsoleHandoffTTL <= 0 {
		cfg.ConsoleHandoffTTL = 60 * time.Second
	}
	if cfg.SetupTokenTTL <= 0 {
		cfg.SetupTokenTTL = 24 * time.Hour
	}
	if cfg.RateLimitWindow <= 0 {
		cfg.RateLimitWindow = time.Minute
	}
	if cfg.RateLimitMax == 0 {
		cfg.RateLimitMax = 10
	}
	if cfg.AdminUsername == "" {
		cfg.AdminUsername = "admin"
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	return &Service{st: st, cfg: cfg, now: now, limiter: newRateLimiter(cfg.RateLimitMax, cfg.RateLimitWindow, now)}
}

func (s *Service) Config() Config {
	return s.cfg
}

const (
	minPasswordLen = 8
	maxPasswordLen = 1024
)

func validatePassword(password string) error {
	if len(password) < minPasswordLen || len(password) > maxPasswordLen {
		return ErrValidation
	}
	return nil
}

func (s *Service) Now() time.Time {
	return s.now().UTC()
}

func (s *Service) ConsumeAttempt(key string) bool {
	return s.limiter.attempt(key)
}

func (s *Service) AttemptBlocked(key string) bool {
	return s.limiter.blocked(key)
}

func (s *Service) ResetAttempts(key string) {
	s.limiter.reset(key)
}

func (s *Service) HasAdmin(ctx context.Context) (bool, error) {
	_, err := s.st.GetAdmin(ctx)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func (s *Service) EnsureSetupToken(ctx context.Context) (string, error) {
	admin, err := s.st.GetAdmin(ctx)
	if err == nil && admin != nil {
		return "", ErrSetupComplete
	}
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return "", err
	}
	now := s.Now()
	raw, err := randomToken("stp_")
	if err != nil {
		return "", err
	}
	token := &store.OneTimeToken{
		ID:        store.OneTimeTokenID(newID("stp_")),
		Purpose:   store.OneTimeTokenSetup,
		TokenHash: hashToken(raw),
		CreatedAt: now,
		ExpiresAt: now.Add(s.cfg.SetupTokenTTL),
	}
	if err := s.st.ReplaceOneTimeToken(ctx, token); err != nil {
		return "", err
	}
	return raw, nil
}

func (s *Service) Bootstrap(ctx context.Context, username, password string) (*store.Admin, error) {
	exists, err := s.HasAdmin(ctx)
	if err != nil {
		return nil, err
	}
	if exists {
		return nil, ErrSetupComplete
	}
	if err := validatePassword(password); err != nil {
		return nil, err
	}
	admin, err := s.newAdmin(ctx, username, password, s.Now())
	if err != nil {
		return nil, err
	}
	if err := s.st.CreateAdmin(ctx, admin); err != nil {
		if errors.Is(err, store.ErrConflict) {
			return nil, ErrSetupComplete
		}
		return nil, err
	}
	return admin, nil
}

func (s *Service) Setup(ctx context.Context, setupToken, username, password string) (*store.Admin, error) {
	if setupToken == "" {
		return nil, ErrValidation
	}
	if err := validatePassword(password); err != nil {
		return nil, err
	}
	now := s.Now()
	tokenHash := hashToken(setupToken)
	valid, err := s.st.ValidOneTimeToken(ctx, tokenHash, store.OneTimeTokenSetup, now)
	if err != nil {
		return nil, err
	}
	if !valid {
		return nil, ErrUnauthenticated
	}
	admin, err := s.newAdmin(ctx, username, password, now)
	if err != nil {
		return nil, err
	}
	if err := s.st.CreateAdminWithOneTimeToken(ctx, admin, tokenHash, store.OneTimeTokenSetup, now); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, ErrUnauthenticated
		}
		return nil, err
	}
	return admin, nil
}

func (s *Service) newAdmin(ctx context.Context, username, password string, now time.Time) (*store.Admin, error) {
	if strings.TrimSpace(username) == "" {
		username = s.cfg.AdminUsername
	}
	hash, err := HashPasswordContext(ctx, password)
	if err != nil {
		return nil, err
	}
	return &store.Admin{
		ID:           store.AdminID(newID("adm_")),
		Username:     strings.TrimSpace(username),
		PasswordHash: hash,
		CreatedAt:    now,
		UpdatedAt:    now,
	}, nil
}

func (s *Service) Login(ctx context.Context, username, password string) (*LoginResult, error) {
	admin, err := s.st.GetAdmin(ctx)
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrInvalidCredentials
	}
	if err != nil {
		return nil, err
	}
	username = strings.TrimSpace(username)
	ok, err := VerifyPasswordContext(ctx, admin.PasswordHash, password)
	if errors.Is(err, ErrPasswordBusy) {
		return nil, ErrRateLimited
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return nil, err
	}
	if err != nil || !ok {
		return nil, ErrInvalidCredentials
	}
	if username != "" && !strings.EqualFold(username, admin.Username) {
		return nil, ErrInvalidCredentials
	}
	return s.startSession(ctx, admin)
}

func (s *Service) startSession(ctx context.Context, admin *store.Admin) (*LoginResult, error) {
	now := s.Now()
	raw, err := randomToken("fls_")
	if err != nil {
		return nil, err
	}
	csrf, err := randomToken("csrf_")
	if err != nil {
		return nil, err
	}
	session := &store.Session{
		ID:                store.SessionID(newID("ses_")),
		AdminID:           admin.ID,
		TokenHash:         hashToken(raw),
		CSRFToken:         csrf,
		CreatedAt:         now,
		LastSeenAt:        now,
		IdleExpiresAt:     now.Add(s.cfg.SessionIdleTTL),
		AbsoluteExpiresAt: now.Add(s.cfg.SessionAbsoluteTTL),
	}
	handoffRaw, err := randomToken("hnd_")
	if err != nil {
		return nil, err
	}
	handoff := &store.ConsoleHandoff{
		ID:        store.ConsoleHandoffID(newID("chf_")),
		SessionID: session.ID,
		TokenHash: hashToken(handoffRaw),
		CreatedAt: now,
		ExpiresAt: now.Add(s.cfg.ConsoleHandoffTTL),
	}
	if err := s.st.CreateSessionWithConsoleHandoffIfPasswordUnchanged(ctx, admin.ID, admin.PasswordHash, session, handoff); err != nil {
		if errors.Is(err, store.ErrConflict) {
			return nil, ErrInvalidCredentials
		}
		return nil, err
	}
	return &LoginResult{Admin: admin, Session: session, Token: raw, CSRFToken: csrf, ConsoleHandoff: handoffRaw}, nil
}

func (s *Service) CreateConsoleHandoff(ctx context.Context, session *store.Session) (string, error) {
	if session == nil {
		return "", ErrUnauthenticated
	}
	now := s.Now()
	raw, err := randomToken("hnd_")
	if err != nil {
		return "", err
	}
	h := &store.ConsoleHandoff{
		ID:        store.ConsoleHandoffID(newID("chf_")),
		SessionID: session.ID,
		TokenHash: hashToken(raw),
		CreatedAt: now,
		ExpiresAt: now.Add(s.cfg.ConsoleHandoffTTL),
	}
	if err := s.st.CreateConsoleHandoff(ctx, h); err != nil {
		return "", err
	}
	return raw, nil
}

func (s *Service) ExchangeConsoleHandoff(ctx context.Context, token string) (*ConsoleLoginResult, error) {
	if token == "" {
		return nil, ErrUnauthenticated
	}
	now := s.Now()
	raw, err := randomToken("flc_")
	if err != nil {
		return nil, err
	}
	consoleSession := &store.ConsoleSession{
		ID:        store.ConsoleSessionID(newID("cses_")),
		TokenHash: hashToken(raw),
		CreatedAt: now,
	}
	session, err := s.st.ExchangeConsoleHandoff(ctx, hashToken(token), now, consoleSession)
	if err != nil {
		return nil, authLookupError(err)
	}
	return &ConsoleLoginResult{Session: session, ConsoleSession: consoleSession, Token: raw}, nil
}

func (s *Service) AuthenticateConsoleSession(ctx context.Context, token string, now time.Time) (*Principal, error) {
	if token == "" {
		return nil, ErrUnauthenticated
	}
	consoleSession, session, err := s.st.GetConsoleSessionByTokenHash(ctx, hashToken(token))
	if err != nil {
		return nil, authLookupError(err)
	}
	if consoleSession.RevokedAt != nil || session.RevokedAt != nil || !now.Before(session.AbsoluteExpiresAt) || !now.Before(session.IdleExpiresAt) {
		return nil, ErrUnauthenticated
	}
	admin, err := s.st.GetAdmin(ctx)
	if err != nil {
		return nil, authLookupError(err)
	}
	idle := now.Add(s.cfg.SessionIdleTTL)
	if idle.After(session.AbsoluteExpiresAt) {
		idle = session.AbsoluteExpiresAt
	}
	session.LastSeenAt = now
	session.IdleExpiresAt = idle
	if err := s.st.TouchSession(ctx, session.ID, now, idle); err != nil {
		return nil, authLookupError(err)
	}
	return &Principal{Admin: admin, Session: session}, nil
}

func (s *Service) Authenticate(ctx context.Context, sessionToken, bearerToken string, now time.Time) (*Principal, error) {
	if bearerToken != "" {
		return s.authenticateAPIToken(ctx, bearerToken, now)
	}
	if sessionToken != "" {
		return s.AuthenticateSession(ctx, sessionToken, now)
	}
	return nil, ErrUnauthenticated
}

func authLookupError(err error) error {
	if errors.Is(err, store.ErrNotFound) {
		return ErrUnauthenticated
	}
	return err
}

func (s *Service) AuthenticateSession(ctx context.Context, token string, now time.Time) (*Principal, error) {
	if token == "" {
		return nil, ErrUnauthenticated
	}
	session, err := s.st.GetSessionByTokenHash(ctx, hashToken(token))
	if err != nil {
		return nil, authLookupError(err)
	}
	if session.RevokedAt != nil || !now.Before(session.AbsoluteExpiresAt) || !now.Before(session.IdleExpiresAt) {
		return nil, ErrUnauthenticated
	}
	admin, err := s.st.GetAdmin(ctx)
	if err != nil {
		return nil, authLookupError(err)
	}
	idle := now.Add(s.cfg.SessionIdleTTL)
	if idle.After(session.AbsoluteExpiresAt) {
		idle = session.AbsoluteExpiresAt
	}
	session.LastSeenAt = now
	session.IdleExpiresAt = idle
	if err := s.st.TouchSession(ctx, session.ID, now, idle); err != nil {
		return nil, authLookupError(err)
	}
	return &Principal{Admin: admin, Session: session}, nil
}

func (s *Service) authenticateAPIToken(ctx context.Context, token string, now time.Time) (*Principal, error) {
	if token == "" {
		return nil, ErrUnauthenticated
	}
	apiToken, err := s.st.GetAPITokenByTokenHash(ctx, hashToken(token))
	if err != nil {
		return nil, authLookupError(err)
	}
	if apiToken.RevokedAt != nil || (apiToken.ExpiresAt != nil && !now.Before(*apiToken.ExpiresAt)) {
		return nil, ErrUnauthenticated
	}
	admin, err := s.st.GetAdmin(ctx)
	if err != nil {
		return nil, authLookupError(err)
	}
	if err := s.st.TouchAPIToken(ctx, apiToken.ID, now); err != nil {
		return nil, authLookupError(err)
	}
	apiToken.LastUsedAt = &now
	return &Principal{Admin: admin, APIToken: apiToken}, nil
}

func (s *Service) Logout(ctx context.Context, session *store.Session) error {
	if session == nil {
		return ErrUnauthenticated
	}
	err := s.st.RevokeSession(ctx, session.ID, s.Now())
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	return err
}

func (s *Service) LogoutAll(ctx context.Context, adminID store.AdminID) error {
	return s.st.RevokeAllSessions(ctx, adminID, s.Now())
}

func (s *Service) ChangePassword(ctx context.Context, principal *Principal, currentPassword, newPassword string) error {
	if principal == nil || principal.Session == nil || principal.Admin == nil {
		return ErrForbidden
	}
	if err := validatePassword(newPassword); err != nil {
		return err
	}
	if currentPassword == "" {
		return ErrValidation
	}
	ok, err := VerifyPasswordContext(ctx, principal.Admin.PasswordHash, currentPassword)
	if errors.Is(err, ErrPasswordBusy) {
		return ErrRateLimited
	}
	if err != nil || !ok {
		return ErrInvalidCredentials
	}
	hash, err := HashPasswordContext(ctx, newPassword)
	if errors.Is(err, ErrPasswordBusy) {
		return ErrRateLimited
	}
	if err != nil {
		return err
	}
	if err := s.st.SetAdminPasswordAndRevokeAll(ctx, principal.Admin.ID, principal.Admin.PasswordHash, hash, s.Now()); err != nil {
		if errors.Is(err, store.ErrConflict) {
			return ErrInvalidCredentials
		}
		return err
	}
	return nil
}

func (s *Service) ResetPassword(ctx context.Context, newPassword string) error {
	if err := validatePassword(newPassword); err != nil {
		return err
	}
	admin, err := s.st.GetAdmin(ctx)
	if err != nil {
		return err
	}
	hash, err := HashPasswordContext(ctx, newPassword)
	if err != nil {
		return err
	}
	return s.st.SetAdminPasswordAndRevokeAll(ctx, admin.ID, admin.PasswordHash, hash, s.Now())
}

func (s *Service) newAPIToken(name string, expiresAt *time.Time) (*store.APIToken, string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, "", ErrValidation
	}
	now := s.Now()
	if expiresAt != nil {
		expiry := expiresAt.UTC()
		if !expiry.After(now) {
			return nil, "", ErrValidation
		}
		expiresAt = &expiry
	}
	raw, err := randomToken("flt_")
	if err != nil {
		return nil, "", err
	}
	prefix := raw
	if len(prefix) > 12 {
		prefix = prefix[:12]
	}
	token := &store.APIToken{
		ID:        store.APITokenID(newID("tok_")),
		Name:      name,
		Scope:     store.TokenScopeAdmin,
		TokenHash: hashToken(raw),
		Prefix:    prefix,
		CreatedAt: now,
		ExpiresAt: expiresAt,
	}
	return token, raw, nil
}

func (s *Service) CreateAPIToken(ctx context.Context, name string, expiresAt *time.Time) (*store.APIToken, string, error) {
	token, raw, err := s.newAPIToken(name, expiresAt)
	if err != nil {
		return nil, "", err
	}
	if err := s.st.CreateAPIToken(ctx, token); err != nil {
		return nil, "", err
	}
	return token, raw, nil
}

func (s *Service) CreateAPITokenForPrincipal(ctx context.Context, p *Principal, name string, expiresAt *time.Time) (*store.APIToken, string, error) {
	if p == nil || p.Admin == nil {
		return nil, "", ErrForbidden
	}
	token, raw, err := s.newAPIToken(name, expiresAt)
	if err != nil {
		return nil, "", err
	}
	var sessionID store.SessionID
	var tokenID store.APITokenID
	if p.Session != nil {
		sessionID = p.Session.ID
	} else if p.APIToken != nil {
		tokenID = p.APIToken.ID
	}
	if err := s.st.CreateAPITokenIfCredentialValid(ctx, p.Admin.ID, p.Admin.PasswordHash, sessionID, tokenID, s.Now(), token); err != nil {
		if errors.Is(err, store.ErrConflict) || errors.Is(err, store.ErrNotFound) {
			return nil, "", ErrUnauthenticated
		}
		return nil, "", err
	}
	return token, raw, nil
}

func (s *Service) ListAPITokens(ctx context.Context) ([]*store.APIToken, error) {
	return s.st.ListAPITokens(ctx)
}

func (s *Service) RevokeAPIToken(ctx context.Context, tokenID store.APITokenID) error {
	return s.st.RevokeAPIToken(ctx, tokenID, s.Now())
}

func hashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func randomToken(prefix string) (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return prefix + base64.RawURLEncoding.EncodeToString(b), nil
}

func newID(prefix string) string {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return prefix + timestampFallback()
	}
	return prefix + hex.EncodeToString(b)
}

func timestampFallback() string {
	return hex.EncodeToString([]byte(time.Now().UTC().Format(time.RFC3339Nano)))
}
