package api

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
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
		path := r.URL.Path
		if !strings.HasPrefix(path, "/api/v1") {
			next.ServeHTTP(w, r)
			return
		}
		if publicAPIPath(r.Method, path) {
			next.ServeHTTP(w, r)
			return
		}
		if path == "/api/v1/setup" {
			exists, err := s.auth.HasAdmin(r.Context())
			if err != nil {
				s.writeAuthError(w, r, err)
				return
			}
			if !exists {
				next.ServeHTTP(w, r)
				return
			}
		}
		sessionToken := ""
		if cookie, err := r.Cookie(s.auth.Config().CookieName); err == nil {
			sessionToken = cookie.Value
		}
		rawAuth := strings.TrimSpace(r.Header.Get("Authorization"))
		bearer := bearerToken(rawAuth)
		if rawAuth != "" && bearer == "" && sessionToken == "" {
			key := "token:" + s.clientKey(r)
			if err := s.reserveAttempt(key); err != nil {
				s.writeAuthError(w, r, err)
				return
			}
			writeErr(w, r, http.StatusUnauthorized, codeUnauthenticated, "authentication required", nil)
			return
		}
		if bearer != "" {
			key := "token:" + s.clientKey(r)
			p, err := s.auth.Authenticate(r.Context(), "", bearer, s.auth.Now())
			if err != nil {
				if errors.Is(err, auth.ErrUnauthenticated) || errors.Is(err, auth.ErrInvalidCredentials) {
					if limitErr := s.reserveAttempt(key); limitErr != nil {
						s.writeAuthError(w, r, limitErr)
						return
					}
				}
				s.writeAuthError(w, r, err)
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
			s.writeAuthError(w, r, err)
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
	if !s.auth.ConsumeAttempt(key) {
		return auth.ErrRateLimited
	}
	return nil
}

func (s *Server) corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := normalizeOrigin(r.Header.Get("Origin"))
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
	origin = normalizeOrigin(origin)
	if origin == "" {
		return false
	}
	_, ok := s.allowedOrigins[origin]
	return ok
}

func normalizeOrigin(origin string) string {
	return strings.TrimRight(strings.TrimSpace(origin), "/")
}

func publicAPIPath(method, path string) bool {
	switch path {
	case "/api/v1/health", "/api/v1/version", "/api/v1/auth/login":
		return true
	}
	return method == http.MethodPost && gitWebhookPath(path)
}

func gitWebhookPath(path string) bool {
	const prefix = "/api/v1/webhooks/git/"
	if !strings.HasPrefix(path, prefix) {
		return false
	}
	service := strings.TrimPrefix(path, prefix)
	if service == "" {
		return false
	}
	for _, ch := range service {
		switch {
		case ch >= 'a' && ch <= 'z':
		case ch >= 'A' && ch <= 'Z':
		case ch >= '0' && ch <= '9':
		case ch == '_', ch == '-':
		default:
			return false
		}
	}
	return true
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

func (s *Server) clientKey(r *http.Request) string {
	remote := hostOnly(r.RemoteAddr)
	proxies := s.auth.Config().TrustedProxies
	if !trustedProxy(remote, proxies) {
		return remote
	}
	chain := strings.Split(r.Header.Get("X-Forwarded-For"), ",")
	for i := len(chain) - 1; i >= 0; i-- {
		host := clientIP(chain[i])
		if host == "" || trustedProxy(host, proxies) {
			continue
		}
		return host
	}
	if host := clientIP(r.Header.Get("X-Real-IP")); host != "" && !trustedProxy(host, proxies) {
		return host
	}
	return remote
}

func clientIP(raw string) string {
	host := hostOnly(strings.TrimSpace(raw))
	ip := net.ParseIP(host)
	if ip == nil {
		return ""
	}
	return ip.String()
}

func trustedProxy(host string, proxies []string) bool {
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	for _, raw := range proxies {
		proxy := strings.TrimSpace(raw)
		if proxy == "" {
			continue
		}
		if strings.Contains(proxy, "/") {
			_, network, err := net.ParseCIDR(proxy)
			if err == nil && network.Contains(ip) {
				return true
			}
			continue
		}
		if other := net.ParseIP(proxy); other != nil && other.Equal(ip) {
			return true
		}
	}
	return false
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

type authErrorResponse struct {
	status  int
	code    string
	message string
}

func authErrorFor(err error) authErrorResponse {
	switch {
	case errors.Is(err, auth.ErrInvalidCredentials):
		return authErrorResponse{http.StatusUnauthorized, codeInvalidCredentials, "invalid credentials"}
	case errors.Is(err, auth.ErrUnauthenticated):
		return authErrorResponse{http.StatusUnauthorized, codeUnauthenticated, "authentication required"}
	case errors.Is(err, auth.ErrForbidden):
		return authErrorResponse{http.StatusForbidden, codeForbidden, "forbidden"}
	case errors.Is(err, auth.ErrRateLimited), errors.Is(err, auth.ErrPasswordBusy):
		return authErrorResponse{http.StatusTooManyRequests, codeRateLimited, "too many attempts"}
	case errors.Is(err, auth.ErrValidation):
		return authErrorResponse{http.StatusBadRequest, codeValidation, "invalid request"}
	case errors.Is(err, auth.ErrSetupComplete):
		return authErrorResponse{http.StatusConflict, codeConflict, "setup already completed"}
	case errors.Is(err, store.ErrConflict):
		return authErrorResponse{http.StatusConflict, codeConflict, "conflict"}
	case errors.Is(err, store.ErrNotFound):
		return authErrorResponse{http.StatusNotFound, codeNotFound, "resource not found"}
	default:
		return authErrorResponse{http.StatusInternalServerError, codeInternal, "internal server error"}
	}
}

func (s *Server) writeAuthError(w http.ResponseWriter, r *http.Request, err error) {
	response := authErrorFor(err)
	writeErr(w, r, response.status, response.code, response.message, nil)
}

func (s *Server) sessionCookie(value string, maxAge int, expires time.Time) *http.Cookie {
	return s.hostOnlyCookie(s.auth.Config().CookieName, value, maxAge, expires)
}

func (s *Server) hostOnlyCookie(name, value string, maxAge int, expires time.Time) *http.Cookie {
	return &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     "/",
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   maxAge,
		Expires:  expires,
	}
}

func (s *Server) setConsoleCookie(w http.ResponseWriter, value string, session *store.Session) {
	cfg := s.auth.Config()
	expires := s.auth.Now().Add(cfg.SessionAbsoluteTTL)
	maxAge := int(cfg.SessionAbsoluteTTL.Seconds())
	if session != nil && !session.AbsoluteExpiresAt.IsZero() {
		expires = session.AbsoluteExpiresAt
		maxAge = int(session.AbsoluteExpiresAt.Sub(s.auth.Now()).Seconds())
		if maxAge < 1 {
			maxAge = 1
		}
	}
	http.SetCookie(w, s.hostOnlyCookie(cfg.ConsoleCookieName, value, maxAge, expires))
}

func (s *Server) clearLegacySessionCookie(w http.ResponseWriter) {
	cfg := s.auth.Config()
	for _, domain := range legacyCookieDomains(cfg.CookieDomain, cfg.LegacyCookieDomains) {
		http.SetCookie(w, &http.Cookie{
			Name:     cfg.CookieName,
			Value:    "",
			Path:     "/",
			Domain:   domain,
			HttpOnly: true,
			Secure:   true,
			SameSite: http.SameSiteLaxMode,
			MaxAge:   -1,
			Expires:  time.Unix(1, 0).UTC(),
		})
	}
}

func legacyCookieDomains(single string, multiple []string) []string {
	var out []string
	seen := map[string]struct{}{}
	all := append([]string{single}, multiple...)
	for _, raw := range all {
		domain := strings.TrimSpace(raw)
		if domain == "" {
			continue
		}
		domain = "." + strings.TrimPrefix(domain, ".")
		key := strings.ToLower(domain)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, domain)
	}
	return out
}

func (s *Server) setSessionCookie(w http.ResponseWriter, token string) {
	cfg := s.auth.Config()
	http.SetCookie(w, s.sessionCookie(token, int(cfg.SessionAbsoluteTTL.Seconds()), s.auth.Now().Add(cfg.SessionAbsoluteTTL)))
}

func (s *Server) clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, s.sessionCookie("", -1, time.Unix(1, 0).UTC()))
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
	key := "setup:" + s.clientKey(r)
	if err := s.reserveAttempt(key); err != nil {
		s.writeAuthError(w, r, err)
		return
	}
	exists, err := s.auth.HasAdmin(r.Context())
	if err != nil {
		s.writeAuthError(w, r, err)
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
		s.writeAuthError(w, r, err)
		return
	}
	s.auth.ResetAttempts(key)
	if path := s.auth.Config().SetupTokenPath; path != "" {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			s.ctrl.Logf("remove setup token file: %v", err)
		}
	}
	writeJSON(w, http.StatusCreated, admin)
}

func (s *Server) loginAttempt(r *http.Request, username, password string) (*auth.LoginResult, error) {
	key := "login:" + s.clientKey(r)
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
	if origin := normalizeOrigin(r.Header.Get("Origin")); origin != "" && !s.originAllowed(origin) && !sameOriginRequest(r, origin) {
		writeErr(w, r, http.StatusForbidden, codeForbidden, "origin not allowed", nil)
		return
	}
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
		s.writeAuthError(w, r, err)
		return
	}
	s.setSessionCookie(w, result.Token)
	writeJSON(w, http.StatusOK, map[string]any{
		"admin":           result.Admin,
		"session":         result.Session,
		"csrf_token":      result.CSRFToken,
		"console_handoff": result.ConsoleHandoff,
	})
}

func (s *Server) createConsoleHandoff(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	if p == nil || p.Session == nil {
		writeErr(w, r, http.StatusForbidden, codeForbidden, "session authentication required", nil)
		return
	}
	token, err := s.auth.CreateConsoleHandoff(r.Context(), p.Session)
	if err != nil {
		s.writeAuthError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"handoff_token": token,
		"complete_url":  s.consoleCompleteURL(token),
	})
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	if p == nil {
		writeErr(w, r, http.StatusUnauthorized, codeUnauthenticated, "authentication required", nil)
		return
	}
	if p.Session != nil {
		if err := s.auth.Logout(r.Context(), p.Session); err != nil {
			s.writeAuthError(w, r, err)
			return
		}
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
		s.writeAuthError(w, r, err)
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
		NewPassword     string `json:"new_password"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, r, http.StatusBadRequest, codeInvalid, "invalid body", nil)
		return
	}
	if err := s.auth.ChangePassword(r.Context(), principalFrom(r), body.CurrentPassword, body.NewPassword); err != nil {
		s.writeAuthError(w, r, err)
		return
	}
	s.clearSessionCookie(w)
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
	if body.ExpiresAt != nil && body.ExpiresIn != nil {
		writeErr(w, r, http.StatusBadRequest, codeValidation, "specify expires_at or expires_in, not both", nil)
		return
	}
	expiresAt := body.ExpiresAt
	if expiresAt == nil && body.ExpiresIn != nil {
		if *body.ExpiresIn <= 0 || *body.ExpiresIn > maxTokenExpirySeconds {
			writeErr(w, r, http.StatusBadRequest, codeValidation, "expires_in out of range", nil)
			return
		}
		t := s.auth.Now().Add(time.Duration(*body.ExpiresIn) * time.Second)
		expiresAt = &t
	}
	token, raw, err := s.auth.CreateAPITokenForPrincipal(r.Context(), principalFrom(r), body.Name, expiresAt)
	if err != nil {
		s.writeAuthError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"token":     raw,
		"api_token": token,
	})
}

func (s *Server) listTokens(w http.ResponseWriter, r *http.Request) {
	tokens, err := s.auth.ListAPITokens(r.Context())
	if err != nil {
		s.writeAuthError(w, r, err)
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
		s.writeAuthError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "revoked", "id": string(tokenID)})
}

func sameOriginRequest(r *http.Request, origin string) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	host := r.Host
	if forwarded := strings.TrimSpace(r.Header.Get("X-Forwarded-Host")); forwarded != "" {
		host = forwarded
	}
	return strings.EqualFold(u.Host, host)
}

func (s *Server) loginPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'unsafe-inline'; frame-ancestors 'none'")
	w.WriteHeader(http.StatusOK)
	if _, err := fmt.Fprint(w, loginPageHTML); err != nil {
		return
	}
}

func (s *Server) loginForm(w http.ResponseWriter, r *http.Request) {
	if origin := normalizeOrigin(r.Header.Get("Origin")); origin != "" && !s.originAllowed(origin) && !sameOriginRequest(r, origin) {
		writeErr(w, r, http.StatusForbidden, codeForbidden, "origin not allowed", nil)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := r.ParseForm(); err != nil {
		writeErr(w, r, http.StatusBadRequest, codeInvalid, "invalid form", nil)
		return
	}
	result, err := s.loginAttempt(r, r.PostFormValue("username"), r.PostFormValue("password"))
	if err != nil {
		response := authErrorFor(err)
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(response.status)
		if _, err := fmt.Fprintln(w, response.message); err != nil {
			return
		}
		return
	}
	s.setSessionCookie(w, result.Token)
	http.Redirect(w, r, s.consoleCompleteURL(result.ConsoleHandoff), http.StatusSeeOther)
}

func (s *Server) consoleCompleteURL(token string) string {
	target := strings.TrimSpace(s.auth.Config().ConsoleOrigin)
	if target == "" {
		if token == "" {
			return "/"
		}
		return "/auth/console/complete?token=" + url.QueryEscape(token)
	}
	u, err := url.Parse(target)
	if err != nil {
		if token == "" {
			return "/"
		}
		return "/auth/console/complete?token=" + url.QueryEscape(token)
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/auth/console/complete"
	u.RawQuery = ""
	u.Fragment = ""
	if token != "" {
		q := url.Values{}
		q.Set("token", token)
		u.RawQuery = q.Encode()
	}
	return u.String()
}

func (s *Server) consoleComplete(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	result, err := s.auth.ExchangeConsoleHandoff(r.Context(), strings.TrimSpace(r.URL.Query().Get("token")))
	if err != nil {
		if errors.Is(err, auth.ErrUnauthenticated) || errors.Is(err, auth.ErrInvalidCredentials) {
			http.Error(w, "invalid handoff", http.StatusUnauthorized)
			return
		}
		s.writeAuthError(w, r, err)
		return
	}
	s.setConsoleCookie(w, result.Token, result.Session)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) consoleVerify(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	cookie, err := r.Cookie(s.auth.Config().ConsoleCookieName)
	if err != nil {
		http.Error(w, "authentication required", http.StatusUnauthorized)
		return
	}
	if _, err := s.auth.AuthenticateConsoleSession(r.Context(), cookie.Value, s.auth.Now()); err != nil {
		http.Error(w, "authentication required", http.StatusUnauthorized)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
