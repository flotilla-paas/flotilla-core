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
			if !s.auth.AllowAttempt(key) {
				writeErr(w, r, http.StatusTooManyRequests, codeRateLimited, "too many attempts", nil)
				return
			}
			s.auth.RecordFailure(key)
			writeErr(w, r, http.StatusUnauthorized, codeUnauthenticated, "authentication required", nil)
			return
		}
		if bearer != "" {
			key := "token:" + clientKey(r)
			if !s.auth.AllowAttempt(key) {
				writeErr(w, r, http.StatusTooManyRequests, codeRateLimited, "too many attempts", nil)
				return
			}
			p, err := s.auth.Authenticate(r.Context(), "", bearer, s.auth.Now())
			if err != nil {
				if errors.Is(err, auth.ErrUnauthenticated) || errors.Is(err, auth.ErrInvalidCredentials) {
					s.auth.RecordFailure(key)
				}
				s.failAuth(w, r, err)
				return
			}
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
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	host = strings.TrimSpace(host)
	if host == "" {
		return "unknown"
	}
	return host
}

func isLoopback(remote string) bool {
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		host = remote
	}
	ip := net.ParseIP(strings.TrimSpace(host))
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

func (s *Server) setSessionCookie(w http.ResponseWriter, token string) {
	cfg := s.auth.Config()
	cookie := &http.Cookie{
		Name:     cfg.CookieName,
		Value:    token,
		Path:     "/",
		Domain:   cfg.CookieDomain,
		HttpOnly: true,
		Secure:   cfg.SecureCookies,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(cfg.SessionAbsoluteTTL.Seconds()),
		Expires:  s.auth.Now().Add(cfg.SessionAbsoluteTTL),
	}
	http.SetCookie(w, cookie)
}

func (s *Server) clearSessionCookie(w http.ResponseWriter) {
	cfg := s.auth.Config()
	cookie := &http.Cookie{
		Name:     cfg.CookieName,
		Value:    "",
		Path:     "/",
		Domain:   cfg.CookieDomain,
		HttpOnly: true,
		Secure:   cfg.SecureCookies,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
		Expires:  time.Unix(1, 0).UTC(),
	}
	http.SetCookie(w, cookie)
}

func (s *Server) setup(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Token      string `json:"token"`
		SetupToken string `json:"setup_token"`
		Password   string `json:"password"`
		Username   string `json:"username"`
		Email      string `json:"email"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, r, http.StatusBadRequest, codeInvalid, "invalid body", nil)
		return
	}
	if body.Token == "" {
		body.Token = body.SetupToken
	}
	if body.Username == "" {
		body.Username = body.Email
	}
	key := "setup:" + clientKey(r)
	if !s.auth.AllowAttempt(key) {
		writeErr(w, r, http.StatusTooManyRequests, codeRateLimited, "too many attempts", nil)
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
	if body.Token == "" && !isLoopback(r.RemoteAddr) {
		s.auth.RecordFailure(key)
		writeErr(w, r, http.StatusUnauthorized, codeUnauthenticated, "valid setup token required", nil)
		return
	}
	var admin *store.Admin
	if body.Token == "" {
		admin, err = s.auth.Bootstrap(r.Context(), body.Username, body.Password)
	} else {
		admin, err = s.auth.Setup(r.Context(), body.Token, body.Username, body.Password)
	}
	if err != nil {
		if errors.Is(err, auth.ErrUnauthenticated) {
			s.auth.RecordFailure(key)
		}
		s.failAuth(w, r, err)
		return
	}
	s.auth.ResetAttempts(key)
	writeJSON(w, http.StatusCreated, admin)
}

func (s *Server) loginAttempt(r *http.Request, username, password string) (*auth.LoginResult, error) {
	key := "login:" + clientKey(r)
	if !s.auth.AllowAttempt(key) {
		return nil, auth.ErrRateLimited
	}
	result, err := s.auth.Login(r.Context(), username, password)
	if err != nil {
		if errors.Is(err, auth.ErrInvalidCredentials) {
			s.auth.RecordFailure(key)
		}
		return nil, err
	}
	s.auth.ResetAttempts(key)
	return result, nil
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Username string `json:"username"`
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := decode(r, &body); err != nil || body.Password == "" {
		writeErr(w, r, http.StatusBadRequest, codeInvalid, "password is required", nil)
		return
	}
	if body.Username == "" {
		body.Username = body.Email
	}
	result, err := s.loginAttempt(r, body.Username, body.Password)
	if err != nil {
		s.failAuth(w, r, err)
		return
	}
	s.setSessionCookie(w, result.Token)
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
	s.clearSessionCookie(w)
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
	s.clearSessionCookie(w)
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
		OldPassword     string `json:"old_password"`
		NewPassword     string `json:"new_password"`
		Password        string `json:"password"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, r, http.StatusBadRequest, codeInvalid, "invalid body", nil)
		return
	}
	if body.CurrentPassword == "" {
		body.CurrentPassword = body.OldPassword
	}
	if body.CurrentPassword == "" {
		body.CurrentPassword = body.Password
	}
	if err := s.auth.ChangePassword(r.Context(), principalFrom(r), body.CurrentPassword, body.NewPassword); err != nil {
		s.failAuth(w, r, err)
		return
	}
	s.clearSessionCookie(w)
	writeJSON(w, http.StatusOK, map[string]string{"status": "password_changed"})
}

func (s *Server) createToken(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name             string     `json:"name"`
		ExpiresAt        *time.Time `json:"expires_at"`
		ExpiresIn        *int       `json:"expires_in"`
		ExpiresInSeconds *int       `json:"expires_in_seconds"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, r, http.StatusBadRequest, codeInvalid, "invalid body", nil)
		return
	}
	expiresAt := body.ExpiresAt
	if expiresAt == nil {
		seconds := body.ExpiresIn
		if seconds == nil {
			seconds = body.ExpiresInSeconds
		}
		if seconds != nil && *seconds > 0 {
			t := s.auth.Now().Add(time.Duration(*seconds) * time.Second)
			expiresAt = &t
		}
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

const loginPageHTML = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Flotilla Login</title>
<style>
body{margin:0;min-height:100vh;display:grid;place-items:center;background:#0f172a;color:#e2e8f0;font-family:system-ui,sans-serif}
main{width:min(22rem,90vw);padding:2rem;border:1px solid #334155;border-radius:1rem;background:#111827}
h1{margin:0 0 1.5rem;font-size:1.5rem}
label{display:block;margin-bottom:1rem;font-size:.875rem}
input{box-sizing:border-box;width:100%;margin-top:.35rem;padding:.65rem;border:1px solid #475569;border-radius:.5rem;background:#0f172a;color:#e2e8f0}
button{width:100%;padding:.7rem;border:0;border-radius:.5rem;background:#38bdf8;color:#082f49;font-weight:700;cursor:pointer}
</style>
</head>
<body>
<main>
<h1>Flotilla</h1>
<form method="post" action="/login">
<label>Username<input name="username" autocomplete="username" value="{{username}}" required></label>
<label>Password<input name="password" type="password" autocomplete="current-password" required></label>
<button type="submit">Sign in</button>
</form>
</main>
</body>
</html>
`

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
	s.setSessionCookie(w, result.Token)
	target := strings.TrimSpace(s.auth.Config().ConsoleOrigin)
	if target == "" {
		target = "/"
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}
