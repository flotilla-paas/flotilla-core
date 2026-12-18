package api

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"html"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/flotilla-paas/flotilla-core/internal/auth"
	"github.com/flotilla-paas/flotilla-core/internal/store"
)

const (
	codeUnauthenticated    = "unauthenticated"
	codeInvalidCredentials = "invalid_credentials"
	codeForbidden          = "forbidden"
	codeRateLimited        = "rate_limited"

	maxTokenExpirySeconds = 10 * 365 * 24 * 60 * 60
)

type principalContextKey struct{}

func principalFrom(r *http.Request) *auth.Principal {
	p, _ := r.Context().Value(principalContextKey{}).(*auth.Principal)
	return p
}

func withPrincipal(r *http.Request, p *auth.Principal) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), principalContextKey{}, p))
}

func (s *Server) authMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/v1") || publicAPIPath(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		sessionToken := ""
		if cookie, err := r.Cookie(s.auth.Config().CookieName); err == nil {
			sessionToken = cookie.Value
		}
		rawAuth := strings.TrimSpace(r.Header.Get("Authorization"))
		bearer := bearerToken(rawAuth)
		if rawAuth != "" && bearer == "" {
			key := "token:" + clientKey(r)
			if err := s.reserveAttempt(key); err != nil {
				s.failAuth(w, r, err)
				return
			}
			writeErr(w, r, http.StatusUnauthorized, codeUnauthenticated, "authentication required", nil)
			return
		}
		if bearer != "" {
			key := "token:" + clientKey(r)
			if err := s.reserveAttempt(key); err != nil {
				s.failAuth(w, r, err)
				return
			}
			p, err := s.auth.Authenticate(r.Context(), "", bearer, s.auth.Now())
			if err != nil {
				s.failAuth(w, r, err)
				return
			}
			s.auth.ResetAttempts(key)
			next.ServeHTTP(w, withPrincipal(r, p))
			return
		}
		if sessionToken == "" {
			writeErr(w, r, http.StatusUnauthorized, codeUnauthenticated, "authentication required", nil)
			return
		}
		p, err := s.auth.AuthenticateSession(r.Context(), sessionToken, s.auth.Now())
		if err != nil {
			s.failAuth(w, r, err)
			return
		}
		if mutation(r.Method) {
			if !s.originAllowed(r.Header.Get("Origin")) {
				writeErr(w, r, http.StatusForbidden, codeForbidden, "origin not allowed", nil)
				return
			}
			if !csrfMatches(r.Header.Get("X-CSRF-Token"), p.Session.CSRFToken) {
				writeErr(w, r, http.StatusForbidden, codeForbidden, "invalid csrf token", nil)
				return
			}
		}
		next.ServeHTTP(w, withPrincipal(r, p))
	})
}

func (s *Server) reserveAttempt(key string) error {
	if !s.auth.BeginAttempt(key) {
		return auth.ErrRateLimited
	}
	return nil
}

func (s *Server) corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := strings.TrimRight(strings.TrimSpace(r.Header.Get("Origin")), "/")
		allowed := origin != "" && s.originAllowed(origin)
		if allowed {
			h := w.Header()
			h.Set("Access-Control-Allow-Origin", origin)
			h.Set("Access-Control-Allow-Credentials", "true")
			h.Set("Vary", "Origin")
			h.Set("Access-Control-Expose-Headers", "X-Request-Id")
			if r.Method == http.MethodOptions {
				h.Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
				h.Set("Access-Control-Allow-Headers", "Authorization, Content-Type, X-CSRF-Token, X-Request-Id")
				h.Set("Access-Control-Max-Age", "600")
				w.WriteHeader(http.StatusNoContent)
				return
			}
		} else if r.Method == http.MethodOptions && strings.HasPrefix(r.URL.Path, "/api/v1") {
			writeErr(w, r, http.StatusForbidden, codeForbidden, "origin not allowed", nil)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) originAllowed(origin string) bool {
	origin = strings.TrimRight(strings.TrimSpace(origin), "/")
	if origin == "" {
		return false
	}
	_, ok := s.allowedOrigins[origin]
	return ok
}

func publicAPIPath(path string) bool {
	switch path {
	case "/api/v1/health", "/api/v1/version", "/api/v1/setup", "/api/v1/auth/login":
		return true
	}
	return strings.HasPrefix(path, "/api/v1/webhooks/git/")
}

func mutation(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

func bearerToken(raw string) string {
	parts := strings.Fields(raw)
	if len(parts) == 2 && strings.EqualFold(parts[0], "Bearer") {
		return parts[1]
	}
	return ""
}

func csrfMatches(got, want string) bool {
	if got == "" || want == "" || len(got) != len(want) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

func clientKey(r *http.Request) string {
	remote := hostOnly(r.RemoteAddr)
	if !isLoopbackHost(remote) {
		return remote
	}
	for _, raw := range []string{r.Header.Get("X-Real-IP"), r.Header.Get("X-Forwarded-For")} {
		if host := clientIP(raw); host != "" {
			return host
		}
	}
	return remote
}

func hostOnly(addr string) string {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	host = strings.Trim(strings.TrimSpace(host), "[]")
	if host == "" {
		return "unknown"
	}
	return host
}

func clientIP(raw string) string {
	parts := strings.Split(raw, ",")
	for i := len(parts) - 1; i >= 0; i-- {
		host := strings.TrimSpace(parts[i])
		if net.ParseIP(host) != nil {
			return host
		}
	}
	return ""
}

func isLoopbackHost(host string) bool {
	ip := net.ParseIP(strings.Trim(strings.TrimSpace(host), "[]"))
	return ip != nil && ip.IsLoopback()
}

func (s *Server) failAuth(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, auth.ErrInvalidCredentials):
		writeErr(w, r, http.StatusUnauthorized, codeInvalidCredentials, "invalid credentials", nil)
	case errors.Is(err, auth.ErrUnauthenticated):
		writeErr(w, r, http.StatusUnauthorized, codeUnauthenticated, "authentication required", nil)
	case errors.Is(err, auth.ErrForbidden):
		writeErr(w, r, http.StatusForbidden, codeForbidden, "forbidden", nil)
	case errors.Is(err, auth.ErrRateLimited):
		writeErr(w, r, http.StatusTooManyRequests, codeRateLimited, "too many attempts", nil)
	case errors.Is(err, auth.ErrValidation):
		writeErr(w, r, http.StatusBadRequest, codeValidation, "invalid request", nil)
	case errors.Is(err, auth.ErrSetupComplete):
		writeErr(w, r, http.StatusConflict, codeConflict, "setup already completed", nil)
	case errors.Is(err, store.ErrConflict):
		writeErr(w, r, http.StatusConflict, codeConflict, "conflict", nil)
	case errors.Is(err, store.ErrNotFound):
		writeErr(w, r, http.StatusNotFound, codeNotFound, "resource not found", nil)
	default:
		writeErr(w, r, http.StatusInternalServerError, codeInternal, "internal server error", nil)
	}
}

func (s *Server) cookieSettings(r *http.Request) (string, bool) {
	cfg := s.auth.Config()
	domain := cfg.CookieDomain
	secure := cfg.SecureCookies
	if isLoopbackHost(hostOnly(r.Host)) {
		domain = ""
		if cfg.AllowInsecureCookies {
			secure = false
		}
	}
	return domain, secure
}

func (s *Server) setSessionCookie(w http.ResponseWriter, r *http.Request, token string) {
	cfg := s.auth.Config()
	domain, secure := s.cookieSettings(r)
	cookie := &http.Cookie{
		Name:     cfg.CookieName,
		Value:    token,
		Path:     "/",
		Domain:   domain,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(cfg.SessionAbsoluteTTL.Seconds()),
		Expires:  s.auth.Now().Add(cfg.SessionAbsoluteTTL),
	}
	http.SetCookie(w, cookie)
}

func (s *Server) clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	cfg := s.auth.Config()
	domain, secure := s.cookieSettings(r)
	cookie := &http.Cookie{
		Name:     cfg.CookieName,
		Value:    "",
		Path:     "/",
		Domain:   domain,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
		Expires:  time.Unix(1, 0).UTC(),
	}
	http.SetCookie(w, cookie)
}

func (s *Server) setup(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Token    string `json:"token"`
		Password string `json:"password"`
		Username string `json:"username"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, r, http.StatusBadRequest, codeInvalid, "invalid body", nil)
		return
	}
	key := "setup:" + clientKey(r)
	if err := s.reserveAttempt(key); err != nil {
		s.failAuth(w, r, err)
		return
	}
	exists, err := s.auth.HasAdmin(r.Context())
	if err != nil {
		s.failAuth(w, r, err)
		return
	}
	if exists {
		writeErr(w, r, http.StatusConflict, codeConflict, "setup already completed", nil)
		return
	}
	if body.Token == "" {
		writeErr(w, r, http.StatusUnauthorized, codeUnauthenticated, "valid setup token required", nil)
		return
	}
	admin, err := s.auth.Setup(r.Context(), body.Token, body.Username, body.Password)
	if err != nil {
		s.failAuth(w, r, err)
		return
	}
	s.auth.ResetAttempts(key)
	writeJSON(w, http.StatusCreated, admin)
}

func (s *Server) loginAttempt(r *http.Request, username, password string) (*auth.LoginResult, error) {
	key := "login:" + clientKey(r)
	if err := s.reserveAttempt(key); err != nil {
		return nil, err
	}
	result, err := s.auth.Login(r.Context(), username, password)
	if err != nil {
		return nil, err
	}
	s.auth.ResetAttempts(key)
	return result, nil
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := decode(r, &body); err != nil || body.Password == "" {
		writeErr(w, r, http.StatusBadRequest, codeInvalid, "password is required", nil)
		return
	}
	result, err := s.loginAttempt(r, body.Username, body.Password)
	if err != nil {
		s.failAuth(w, r, err)
		return
	}
	s.setSessionCookie(w, r, result.Token)
	writeJSON(w, http.StatusOK, map[string]any{
		"admin":      result.Admin,
		"session":    result.Session,
		"csrf_token": result.CSRFToken,
	})
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	if p == nil {
		writeErr(w, r, http.StatusUnauthorized, codeUnauthenticated, "authentication required", nil)
		return
	}
	var err error
	if p.Session != nil {
		err = s.auth.Logout(r.Context(), p.Session)
	} else if p.APIToken != nil {
		err = s.auth.RevokeAPIToken(r.Context(), p.APIToken.ID)
	}
	if err != nil {
		s.failAuth(w, r, err)
		return
	}
	s.clearSessionCookie(w, r)
	writeJSON(w, http.StatusOK, map[string]string{"status": "logged_out"})
}

func (s *Server) logoutAll(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	if p == nil || p.Admin == nil {
		writeErr(w, r, http.StatusUnauthorized, codeUnauthenticated, "authentication required", nil)
		return
	}
	if err := s.auth.LogoutAll(r.Context(), p.Admin.ID); err != nil {
		s.failAuth(w, r, err)
		return
	}
	s.clearSessionCookie(w, r)
	writeJSON(w, http.StatusOK, map[string]string{"status": "logged_out_all"})
}

func (s *Server) sessionInfo(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	if p == nil || p.Admin == nil {
		writeErr(w, r, http.StatusUnauthorized, codeUnauthenticated, "authentication required", nil)
		return
	}
	out := map[string]any{"admin": p.Admin, "authenticated": true, "csrf_token": ""}
	if p.Session != nil {
		out["session"] = p.Session
		out["csrf_token"] = p.Session.CSRFToken
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) changePassword(w http.ResponseWriter, r *http.Request) {
	var body struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, r, http.StatusBadRequest, codeInvalid, "invalid body", nil)
		return
	}
	if err := s.auth.ChangePassword(r.Context(), principalFrom(r), body.CurrentPassword, body.NewPassword); err != nil {
		s.failAuth(w, r, err)
		return
	}
	s.clearSessionCookie(w, r)
	writeJSON(w, http.StatusOK, map[string]string{"status": "password_changed"})
}

func (s *Server) createToken(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name      string     `json:"name"`
		ExpiresAt *time.Time `json:"expires_at"`
		ExpiresIn *int       `json:"expires_in"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, r, http.StatusBadRequest, codeInvalid, "invalid body", nil)
		return
	}
	expiresAt := body.ExpiresAt
	if expiresAt == nil && body.ExpiresIn != nil && *body.ExpiresIn > 0 {
		if *body.ExpiresIn > maxTokenExpirySeconds {
			writeErr(w, r, http.StatusBadRequest, codeValidation, "expires_in out of range", nil)
			return
		}
		t := s.auth.Now().Add(time.Duration(*body.ExpiresIn) * time.Second)
		expiresAt = &t
	}
	token, raw, err := s.auth.CreateAPIToken(r.Context(), body.Name, expiresAt)
	if err != nil {
		s.failAuth(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"token":      raw,
		"api_token":  token,
		"id":         token.ID,
		"name":       token.Name,
		"scope":      token.Scope,
		"prefix":     token.Prefix,
		"created_at": token.CreatedAt,
		"expires_at": token.ExpiresAt,
	})
}

func (s *Server) listTokens(w http.ResponseWriter, r *http.Request) {
	tokens, err := s.auth.ListAPITokens(r.Context())
	if err != nil {
		s.failAuth(w, r, err)
		return
	}
	if tokens == nil {
		tokens = []*store.APIToken{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"tokens": tokens})
}

func (s *Server) revokeToken(w http.ResponseWriter, r *http.Request) {
	tokenID := store.APITokenID(r.PathValue("id"))
	if err := s.auth.RevokeAPIToken(r.Context(), tokenID); err != nil {
		s.failAuth(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "revoked", "id": string(tokenID)})
}

func (s *Server) loginPage(w http.ResponseWriter, r *http.Request) {
	username := s.auth.Config().AdminUsername
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'unsafe-inline'; frame-ancestors 'none'")
	w.WriteHeader(http.StatusOK)
	if _, err := fmt.Fprint(w, strings.ReplaceAll(loginPageHTML, "{{username}}", html.EscapeString(username))); err != nil {
		return
	}
}

func (s *Server) loginForm(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := r.ParseForm(); err != nil {
		writeErr(w, r, http.StatusBadRequest, codeInvalid, "invalid form", nil)
		return
	}
	result, err := s.loginAttempt(r, r.PostFormValue("username"), r.PostFormValue("password"))
	if err != nil {
		status := http.StatusUnauthorized
		message := "invalid credentials"
		if errors.Is(err, auth.ErrRateLimited) {
			status = http.StatusTooManyRequests
			message = "too many attempts"
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(status)
		if _, writeErr := fmt.Fprintln(w, message); writeErr != nil {
			return
		}
		return
	}
	s.setSessionCookie(w, r, result.Token)
	target := strings.TrimSpace(s.auth.Config().ConsoleOrigin)
	if target == "" {
		target = "/"
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}
