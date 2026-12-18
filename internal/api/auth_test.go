package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/flotilla-paas/flotilla-core/internal/auth"
	"github.com/flotilla-paas/flotilla-core/internal/crypto"
	"github.com/flotilla-paas/flotilla-core/internal/reconciler"
	"github.com/flotilla-paas/flotilla-core/internal/store"
)

func newAuthTestServer(t *testing.T, cfg auth.Config) (*Server, *store.SQLiteStore) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "flotilla.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})
	sealer, err := crypto.LoadOrCreateSealer(filepath.Join(dir, "secret.key"))
	if err != nil {
		t.Fatalf("load sealer: %v", err)
	}
	ctrl := reconciler.NewController(st, stubBackend{}, nil, sealer, nil, nil, func(string, ...any) {})
	ctrl.SetPublicSuffix("example.com")
	return New(ctrl, cfg), st
}

func authTestConfig() auth.Config {
	cfg := auth.DefaultConfig()
	cfg.LegacyCookieDomains = []string{".example.test"}
	cfg.ConsoleOrigin = "https://console.example.test"
	cfg.AllowedOrigins = []string{"https://example.test", "https://console.example.test"}
	return cfg
}

func requestJSON(t *testing.T, h http.Handler, method, path, body string, header map[string]string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range header {
		req.Header.Set(k, v)
	}
	for _, cookie := range cookies {
		req.AddCookie(cookie)
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func decodeBody(t *testing.T, rr *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	out := map[string]any{}
	if rr.Body.Len() > 0 {
		if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode %q: %v", rr.Body.String(), err)
		}
	}
	return out
}

func mustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse url %q: %v", raw, err)
	}
	return u
}

func findCookie(rr *httptest.ResponseRecorder, name string) *http.Cookie {
	for _, cookie := range rr.Result().Cookies() {
		if cookie.Name == name {
			return cookie
		}
	}
	return nil
}

func loginCookie(t *testing.T, h http.Handler) (*http.Cookie, string) {
	t.Helper()
	rr := requestJSON(t, h, http.MethodPost, "/api/v1/auth/login", `{"username":"admin","password":"password123"}`, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("login status = %d body = %s", rr.Code, rr.Body.String())
	}
	cookie := findCookie(rr, "flotilla_session")
	if cookie == nil {
		t.Fatal("login did not set session cookie")
	}
	body := decodeBody(t, rr)
	csrf, _ := body["csrf_token"].(string)
	if csrf == "" {
		t.Fatalf("login response = %v", body)
	}
	return cookie, csrf
}

func TestSetupRemovesSetupTokenFileAfterSuccess(t *testing.T) {
	cfg := authTestConfig()
	fileDir := t.TempDir()
	cfg.SetupTokenPath = filepath.Join(fileDir, "setup-token")
	srv, _ := newAuthTestServer(t, cfg)
	h := srv.Handler()
	token, err := srv.auth.EnsureSetupToken(context.Background())
	if err != nil {
		t.Fatalf("ensure setup token: %v", err)
	}
	if err := os.WriteFile(cfg.SetupTokenPath, []byte(token+"\n"), 0o600); err != nil {
		t.Fatalf("write setup token file: %v", err)
	}
	rr := requestJSON(t, h, http.MethodPost, "/api/v1/setup", `{"token":"wrong","password":"password123"}`, nil)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("wrong token setup status = %d body = %s", rr.Code, rr.Body.String())
	}
	if _, err := os.Stat(cfg.SetupTokenPath); err != nil {
		t.Fatalf("setup token file removed by failed setup: %v", err)
	}
	rr = requestJSON(t, h, http.MethodPost, "/api/v1/setup", `{"token":"`+token+`","password":"password123"}`, nil)
	if rr.Code != http.StatusCreated {
		t.Fatalf("setup status = %d body = %s", rr.Code, rr.Body.String())
	}
	if _, err := os.Stat(cfg.SetupTokenPath); !os.IsNotExist(err) {
		t.Fatalf("setup token file remains after setup: %v", err)
	}
}

func TestSetupLoginSessionCookieAndCSRF(t *testing.T) {
	cfg := authTestConfig()
	srv, _ := newAuthTestServer(t, cfg)
	h := srv.Handler()
	ctx := context.Background()
	token, err := srv.auth.EnsureSetupToken(ctx)
	if err != nil {
		t.Fatalf("ensure setup token: %v", err)
	}
	rr := requestJSON(t, h, http.MethodPost, "/api/v1/setup", `{"token":"`+token+`","username":"admin","password":"password123"}`, nil)
	if rr.Code != http.StatusCreated {
		t.Fatalf("setup status = %d body = %s", rr.Code, rr.Body.String())
	}
	body := decodeBody(t, rr)
	if body["username"] != "admin" || body["password_hash"] != nil {
		t.Fatalf("setup body = %v", body)
	}
	rr = requestJSON(t, h, http.MethodPost, "/api/v1/setup", `{"token":"`+token+`","password":"password123"}`, nil)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("repeat unauthenticated setup status = %d body = %s", rr.Code, rr.Body.String())
	}

	cookie, csrf := loginCookie(t, h)
	rr = requestJSON(t, h, http.MethodPost, "/api/v1/setup", `{"token":"`+token+`","password":"password123"}`, map[string]string{
		"Origin": "https://console.example.test", "X-CSRF-Token": csrf,
	}, cookie)
	if rr.Code != http.StatusConflict {
		t.Fatalf("repeat authenticated setup status = %d body = %s", rr.Code, rr.Body.String())
	}
	if !cookie.HttpOnly || !cookie.Secure || cookie.SameSite != http.SameSiteLaxMode {
		t.Fatalf("cookie attributes = %+v", cookie)
	}
	if cookie.Domain != "" || cookie.Path != "/" {
		t.Fatalf("cookie scope = %+v", cookie)
	}
	rr = requestJSON(t, h, http.MethodGet, "/api/v1/auth/session", "", nil, cookie)
	if rr.Code != http.StatusOK {
		t.Fatalf("session status = %d body = %s", rr.Code, rr.Body.String())
	}
	body = decodeBody(t, rr)
	if body["csrf_token"] != csrf {
		t.Fatalf("session csrf = %v, want %q", body["csrf_token"], csrf)
	}
	admin := body["admin"].(map[string]any)
	if admin["username"] != "admin" || admin["password_hash"] != nil {
		t.Fatalf("session admin = %v", admin)
	}
	session := body["session"].(map[string]any)
	if session["token_hash"] != nil || session["csrf_token"] != nil {
		t.Fatalf("session leaked secret fields: %v", session)
	}

	rr = requestJSON(t, h, http.MethodPost, "/api/v1/projects", `{"name":"Demo"}`, nil, cookie)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("missing origin/csrf status = %d body = %s", rr.Code, rr.Body.String())
	}
	rr = requestJSON(t, h, http.MethodPost, "/api/v1/projects", `{"name":"Demo"}`, map[string]string{
		"Origin": "https://evil.example", "X-CSRF-Token": csrf,
	}, cookie)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("bad origin status = %d body = %s", rr.Code, rr.Body.String())
	}
	rr = requestJSON(t, h, http.MethodPost, "/api/v1/projects", `{"name":"Demo"}`, map[string]string{
		"Origin": "https://console.example.test", "X-CSRF-Token": "wrong",
	}, cookie)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("bad csrf status = %d body = %s", rr.Code, rr.Body.String())
	}
	rr = requestJSON(t, h, http.MethodPost, "/api/v1/projects", `{"name":"Demo"}`, map[string]string{
		"Origin": "https://console.example.test", "X-CSRF-Token": csrf,
	}, cookie)
	if rr.Code != http.StatusCreated {
		t.Fatalf("cookie mutation status = %d body = %s", rr.Code, rr.Body.String())
	}

	rr = requestJSON(t, h, http.MethodPost, "/api/v1/auth/logout", `{}`, map[string]string{
		"Origin": "https://console.example.test", "X-CSRF-Token": csrf,
	}, cookie)
	if rr.Code != http.StatusOK {
		t.Fatalf("logout status = %d body = %s", rr.Code, rr.Body.String())
	}
	cleared := findCookie(rr, "flotilla_session")
	if cleared == nil || cleared.MaxAge >= 0 {
		t.Fatalf("cleared cookie = %+v", cleared)
	}
	rr = requestJSON(t, h, http.MethodGet, "/api/v1/auth/session", "", nil, cookie)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("session after logout status = %d body = %s", rr.Code, rr.Body.String())
	}
}

func TestSetupRequiresToken(t *testing.T) {
	srv, _ := newAuthTestServer(t, authTestConfig())
	h := srv.Handler()
	for _, remote := range []string{"203.0.113.9:1234", "127.0.0.1:1234"} {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/setup", strings.NewReader(`{"password":"password123"}`))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = remote
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s setup status = %d body = %s", remote, rec.Code, rec.Body.String())
		}
	}
	token, err := srv.auth.EnsureSetupToken(context.Background())
	if err != nil {
		t.Fatalf("ensure setup token: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/setup", strings.NewReader(`{"token":"`+token+`","password":"password123"}`))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "127.0.0.1:1234"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("token setup status = %d body = %s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodPost, "/api/v1/setup", strings.NewReader(`{"password":"password123"}`))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "127.0.0.1:1234"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("setup after admin status = %d body = %s", rec.Code, rec.Body.String())
	}
}

func TestLoginCookieAlwaysSecure(t *testing.T) {
	srv, _ := newAuthTestServer(t, authTestConfig())
	h := srv.Handler()
	if _, err := srv.auth.Bootstrap(context.Background(), "admin", "password123"); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8099/api/v1/auth/login", strings.NewReader(`{"password":"password123"}`))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "127.0.0.1:1234"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("local test login status = %d body = %s", rec.Code, rec.Body.String())
	}
	cookie := findCookie(rec, "flotilla_session")
	if cookie == nil || cookie.Domain != "" || !cookie.Secure || !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode {
		t.Fatalf("login cookie = %+v", cookie)
	}
}

func TestCookiePolicyIgnoresRequestHost(t *testing.T) {
	srv, _ := newAuthTestServer(t, authTestConfig())
	h := srv.Handler()
	if _, err := srv.auth.Bootstrap(context.Background(), "admin", "password123"); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8099/api/v1/auth/login", strings.NewReader(`{"password":"password123"}`))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "127.0.0.1:1234"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("login status = %d body = %s", rec.Code, rec.Body.String())
	}
	cookie := findCookie(rec, "flotilla_session")
	if cookie == nil || cookie.Domain != "" || !cookie.Secure {
		t.Fatalf("loopback host cookie = %+v", cookie)
	}
}

func TestLoginRateLimitIgnoresForwardedHeaders(t *testing.T) {
	cfg := authTestConfig()
	cfg.RateLimitMax = 1
	srv, _ := newAuthTestServer(t, cfg)
	h := srv.Handler()
	if _, err := srv.auth.Bootstrap(context.Background(), "admin", "password123"); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	attempt := func(forwardedFor, realIP string) int {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"password":"wrong"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Forwarded-For", forwardedFor)
		req.Header.Set("X-Real-IP", realIP)
		req.RemoteAddr = "127.0.0.1:1234"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	if code := attempt("198.51.100.1", "198.51.100.1"); code != http.StatusUnauthorized {
		t.Fatalf("first attempt status = %d", code)
	}
	if code := attempt("198.51.100.2", "198.51.100.2"); code != http.StatusTooManyRequests {
		t.Fatalf("spoofed forwarded attempt status = %d", code)
	}
}

func TestLoginOriginChecks(t *testing.T) {
	srv, _ := newAuthTestServer(t, authTestConfig())
	h := srv.Handler()
	if _, err := srv.auth.Bootstrap(context.Background(), "admin", "password123"); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	rr := requestJSON(t, h, http.MethodPost, "/api/v1/auth/login", `{"password":"password123"}`, map[string]string{"Origin": "https://evil.example"})
	if rr.Code != http.StatusForbidden {
		t.Fatalf("cross-origin json login status = %d body = %s", rr.Code, rr.Body.String())
	}
	req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader("username=admin&password=password123"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "https://evil.example")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cross-origin form login status = %d body = %s", rec.Code, rec.Body.String())
	}
}

func TestLoginRateLimitUsesTrustedProxyHeaders(t *testing.T) {
	cfg := authTestConfig()
	cfg.RateLimitMax = 1
	cfg.TrustedProxies = []string{"127.0.0.1"}
	srv, _ := newAuthTestServer(t, cfg)
	h := srv.Handler()
	if _, err := srv.auth.Bootstrap(context.Background(), "admin", "password123"); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	attempt := func(forwardedFor string) int {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"password":"wrong"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Forwarded-For", forwardedFor)
		req.RemoteAddr = "127.0.0.1:1234"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	if code := attempt("198.51.100.1"); code != http.StatusUnauthorized {
		t.Fatalf("first client status = %d", code)
	}
	if code := attempt("198.51.100.2"); code != http.StatusUnauthorized {
		t.Fatalf("second client status = %d", code)
	}
}

func TestDocumentedNginxProxyDeploymentRateLimitsPerClient(t *testing.T) {
	cfg := authTestConfig()
	cfg.RateLimitMax = 1
	cfg.TrustedProxies = []string{"127.0.0.1", "::1"}
	srv, _ := newAuthTestServer(t, cfg)
	h := srv.Handler()
	if _, err := srv.auth.Bootstrap(context.Background(), "admin", "password123"); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	attempt := func(forwardedFor, remote string) int {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"password":"wrong"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Forwarded-For", forwardedFor)
		req.RemoteAddr = remote
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	if code := attempt("203.0.113.5", "127.0.0.1:4321"); code != http.StatusUnauthorized {
		t.Fatalf("attacker first attempt status = %d", code)
	}
	if code := attempt("203.0.113.5", "127.0.0.1:4322"); code != http.StatusTooManyRequests {
		t.Fatalf("attacker second attempt status = %d", code)
	}
	if code := attempt("198.51.100.77", "127.0.0.1:4323"); code != http.StatusUnauthorized {
		t.Fatalf("victim attempt status = %d", code)
	}
	if code := attempt("198.51.100.77", "[::1]:4324"); code != http.StatusTooManyRequests {
		t.Fatalf("victim second attempt status = %d", code)
	}
}

func TestTrustedProxyIgnoresSpoofedLeftmostForwardedFor(t *testing.T) {
	cfg := authTestConfig()
	cfg.RateLimitMax = 1
	cfg.TrustedProxies = []string{"127.0.0.1", "::1"}
	srv, _ := newAuthTestServer(t, cfg)
	h := srv.Handler()
	if _, err := srv.auth.Bootstrap(context.Background(), "admin", "password123"); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	attempt := func(forwardedFor string) int {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"password":"wrong"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Forwarded-For", forwardedFor)
		req.RemoteAddr = "127.0.0.1:1234"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	if code := attempt("198.51.100.10, 203.0.113.5"); code != http.StatusUnauthorized {
		t.Fatalf("first spoofed attempt status = %d", code)
	}
	if code := attempt("198.51.100.20, 203.0.113.5"); code != http.StatusTooManyRequests {
		t.Fatalf("rotated leftmost spoof status = %d", code)
	}
	if code := attempt("198.51.100.10"); code != http.StatusUnauthorized {
		t.Fatalf("spoof target client blocked status = %d", code)
	}
}

func TestUntrustedPeerCannotForgeRateLimitKeys(t *testing.T) {
	cfg := authTestConfig()
	cfg.RateLimitMax = 1
	cfg.TrustedProxies = []string{"127.0.0.1", "::1"}
	srv, _ := newAuthTestServer(t, cfg)
	h := srv.Handler()
	if _, err := srv.auth.Bootstrap(context.Background(), "admin", "password123"); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	attempt := func(remote, forwardedFor string) int {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"password":"wrong"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Forwarded-For", forwardedFor)
		req.RemoteAddr = remote
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	if code := attempt("203.0.113.5:1234", "198.51.100.10"); code != http.StatusUnauthorized {
		t.Fatalf("untrusted first attempt status = %d", code)
	}
	if code := attempt("203.0.113.5:5678", "198.51.100.77"); code != http.StatusTooManyRequests {
		t.Fatalf("untrusted rotated XFF status = %d", code)
	}
	if code := attempt("198.51.100.77:1234", "203.0.113.5"); code != http.StatusUnauthorized {
		t.Fatalf("different untrusted peer status = %d", code)
	}
}

func TestTrustedEdgeLoadBalancerResolvesClientBehindNginx(t *testing.T) {
	cfg := authTestConfig()
	cfg.RateLimitMax = 1
	cfg.TrustedProxies = []string{"127.0.0.1", "::1", "10.0.0.5"}
	srv, _ := newAuthTestServer(t, cfg)
	h := srv.Handler()
	if _, err := srv.auth.Bootstrap(context.Background(), "admin", "password123"); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	attempt := func(forwardedFor string) int {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"password":"wrong"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Forwarded-For", forwardedFor)
		req.RemoteAddr = "127.0.0.1:4321"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	if code := attempt("203.0.113.5, 10.0.0.5"); code != http.StatusUnauthorized {
		t.Fatalf("edge client first attempt status = %d", code)
	}
	if code := attempt("198.51.100.20, 203.0.113.5, 10.0.0.5"); code != http.StatusTooManyRequests {
		t.Fatalf("edge client rotated leftmost status = %d", code)
	}
	if code := attempt("198.51.100.77, 10.0.0.5"); code != http.StatusUnauthorized {
		t.Fatalf("other edge client status = %d", code)
	}
}

func TestDirectClientsCannotBypassRateLimitsWithForwardedHeaders(t *testing.T) {
	cfg := authTestConfig()
	cfg.RateLimitMax = 1
	srv, _ := newAuthTestServer(t, cfg)
	h := srv.Handler()
	if _, err := srv.auth.Bootstrap(context.Background(), "admin", "password123"); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	attempt := func(remote, forwardedFor, realIP string) int {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"password":"wrong"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Forwarded-For", forwardedFor)
		req.Header.Set("X-Real-IP", realIP)
		req.RemoteAddr = remote
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	if code := attempt("203.0.113.5:1234", "198.51.100.10", "198.51.100.10"); code != http.StatusUnauthorized {
		t.Fatalf("direct first attempt status = %d", code)
	}
	if code := attempt("203.0.113.5:5678", "198.51.100.20", "198.51.100.20"); code != http.StatusTooManyRequests {
		t.Fatalf("direct spoofed second attempt status = %d", code)
	}
	if code := attempt("198.51.100.77:1234", "203.0.113.5", "203.0.113.5"); code != http.StatusUnauthorized {
		t.Fatalf("different direct client status = %d", code)
	}
}

func TestCORSAllowlistAndPreflight(t *testing.T) {
	srv, _ := newAuthTestServer(t, authTestConfig())
	h := srv.Handler()
	rr := requestJSON(t, h, http.MethodOptions, "/api/v1/projects", "", map[string]string{
		"Origin":                        "https://console.example.test",
		"Access-Control-Request-Method": "POST",
	})
	if rr.Code != http.StatusNoContent {
		t.Fatalf("preflight status = %d body = %s", rr.Code, rr.Body.String())
	}
	if rr.Header().Get("Access-Control-Allow-Origin") != "https://console.example.test" {
		t.Fatalf("preflight origin = %q", rr.Header().Get("Access-Control-Allow-Origin"))
	}
	if rr.Header().Get("Access-Control-Allow-Credentials") != "true" {
		t.Fatalf("preflight credentials = %q", rr.Header().Get("Access-Control-Allow-Credentials"))
	}
	rr = requestJSON(t, h, http.MethodOptions, "/api/v1/projects", "", map[string]string{
		"Origin":                        "https://evil.example",
		"Access-Control-Request-Method": "POST",
	})
	if rr.Code != http.StatusForbidden || rr.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("disallowed preflight = %d %q", rr.Code, rr.Header().Get("Access-Control-Allow-Origin"))
	}
	rr = requestJSON(t, h, http.MethodGet, "/api/v1/health", "", map[string]string{"Origin": "https://example.test"})
	if rr.Code != http.StatusOK || rr.Header().Get("Access-Control-Allow-Origin") != "https://example.test" {
		t.Fatalf("health cors = %d %q", rr.Code, rr.Header().Get("Access-Control-Allow-Origin"))
	}
}

func TestTokenEndpointsShowOnceHashAtRestAndRevoke(t *testing.T) {
	srv, _ := newAuthTestServer(t, authTestConfig())
	h := srv.Handler()
	if _, err := srv.auth.Bootstrap(context.Background(), "admin", "password123"); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	cookie, csrf := loginCookie(t, h)
	rr := requestJSON(t, h, http.MethodPost, "/api/v1/auth/tokens", `{"name":"cli","expires_in":3600}`, map[string]string{
		"Origin": "https://console.example.test", "X-CSRF-Token": csrf,
	}, cookie)
	if rr.Code != http.StatusCreated {
		t.Fatalf("create token status = %d body = %s", rr.Code, rr.Body.String())
	}
	body := decodeBody(t, rr)
	raw, _ := body["token"].(string)
	if !strings.HasPrefix(raw, "flt_") {
		t.Fatalf("raw token = %q", raw)
	}
	token := body["api_token"].(map[string]any)
	if token["token_hash"] != nil || token["name"] != "cli" || token["expires_at"] == nil {
		t.Fatalf("token response = %v", token)
	}
	tokenID, _ := token["id"].(string)
	if !strings.HasPrefix(tokenID, "tok_") {
		t.Fatalf("token id = %q", tokenID)
	}

	rr = requestJSON(t, h, http.MethodPost, "/api/v1/auth/tokens", `{"name":"huge","expires_in":18446744074}`, map[string]string{
		"Origin": "https://console.example.test", "X-CSRF-Token": csrf,
	}, cookie)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("overflowing expiry status = %d body = %s", rr.Code, rr.Body.String())
	}
	for _, body := range []string{`{"name":"negative","expires_in":-1}`, `{"name":"zero","expires_in":0}`} {
		rr = requestJSON(t, h, http.MethodPost, "/api/v1/auth/tokens", body, map[string]string{
			"Origin": "https://console.example.test", "X-CSRF-Token": csrf,
		}, cookie)
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("invalid expiry %s status = %d body = %s", body, rr.Code, rr.Body.String())
		}
	}

	rr = requestJSON(t, h, http.MethodGet, "/api/v1/auth/tokens", "", map[string]string{"Authorization": "Bearer " + raw})
	if rr.Code != http.StatusOK {
		t.Fatalf("list tokens status = %d body = %s", rr.Code, rr.Body.String())
	}
	body = decodeBody(t, rr)
	tokens := body["tokens"].([]any)
	if len(tokens) != 1 {
		t.Fatalf("tokens = %v", tokens)
	}
	listed := tokens[0].(map[string]any)
	if listed["token_hash"] != nil || listed["token"] != nil || listed["name"] != "cli" {
		t.Fatalf("listed token = %v", listed)
	}
	rr = requestJSON(t, h, http.MethodGet, "/api/v1/projects", "", map[string]string{"Authorization": "Bearer " + raw})
	if rr.Code != http.StatusOK {
		t.Fatalf("bearer protected status = %d body = %s", rr.Code, rr.Body.String())
	}
	rr = requestJSON(t, h, http.MethodDelete, "/api/v1/auth/tokens/"+tokenID, "", map[string]string{"Authorization": "Bearer " + raw})
	if rr.Code != http.StatusOK {
		t.Fatalf("revoke status = %d body = %s", rr.Code, rr.Body.String())
	}
	rr = requestJSON(t, h, http.MethodGet, "/api/v1/projects", "", map[string]string{"Authorization": "Bearer " + raw})
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("revoked bearer status = %d body = %s", rr.Code, rr.Body.String())
	}
}

func TestPasswordChangeRevokesSessionAndTokens(t *testing.T) {
	srv, _ := newAuthTestServer(t, authTestConfig())
	h := srv.Handler()
	if _, err := srv.auth.Bootstrap(context.Background(), "admin", "password123"); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	cookie, csrf := loginCookie(t, h)
	rr := requestJSON(t, h, http.MethodPost, "/api/v1/auth/tokens", `{"name":"cli"}`, map[string]string{
		"Origin": "https://console.example.test", "X-CSRF-Token": csrf,
	}, cookie)
	body := decodeBody(t, rr)
	raw := body["token"].(string)
	rr = requestJSON(t, h, http.MethodPost, "/api/v1/auth/password", `{"current_password":"password123","new_password":"new-password"}`, map[string]string{
		"Origin": "https://console.example.test", "X-CSRF-Token": csrf,
	}, cookie)
	if rr.Code != http.StatusOK {
		t.Fatalf("password change status = %d body = %s", rr.Code, rr.Body.String())
	}
	rr = requestJSON(t, h, http.MethodGet, "/api/v1/auth/session", "", nil, cookie)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("session after password change = %d body = %s", rr.Code, rr.Body.String())
	}
	rr = requestJSON(t, h, http.MethodGet, "/api/v1/projects", "", map[string]string{"Authorization": "Bearer " + raw})
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("token after password change = %d body = %s", rr.Code, rr.Body.String())
	}
	rr = requestJSON(t, h, http.MethodPost, "/api/v1/auth/login", `{"password":"password123"}`, nil)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("old password login = %d body = %s", rr.Code, rr.Body.String())
	}
	rr = requestJSON(t, h, http.MethodPost, "/api/v1/auth/login", `{"password":"new-password"}`, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("new password login = %d body = %s", rr.Code, rr.Body.String())
	}
}

func TestProtectedRoutesAndPublicRoutes(t *testing.T) {
	cfg := authTestConfig()
	cfg.RateLimitMax = 2
	srv, _ := newAuthTestServer(t, cfg)
	h := srv.Handler()
	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPost, "/api/v1/auth/logout", ""},
		{http.MethodPost, "/api/v1/auth/logout-all", ""},
		{http.MethodGet, "/api/v1/auth/session", ""},
		{http.MethodPost, "/api/v1/auth/password", `{"current_password":"a","new_password":"b"}`},
		{http.MethodPost, "/api/v1/auth/tokens", `{"name":"x"}`},
		{http.MethodGet, "/api/v1/auth/tokens", ""},
		{http.MethodDelete, "/api/v1/auth/tokens/tok_missing", ""},
		{http.MethodPost, "/api/v1/projects", `{"name":"Demo"}`},
		{http.MethodGet, "/api/v1/projects", ""},
		{http.MethodGet, "/api/v1/projects/prj_missing", ""},
		{http.MethodPatch, "/api/v1/projects/prj_missing", `{"name":"Demo"}`},
		{http.MethodDelete, "/api/v1/projects/prj_missing", ""},
		{http.MethodGet, "/api/v1/projects/prj_missing/environments", ""},
		{http.MethodPost, "/api/v1/projects/prj_missing/environments", `{"name":"Staging"}`},
		{http.MethodGet, "/api/v1/environments/env_missing", ""},
		{http.MethodPatch, "/api/v1/environments/env_missing", `{"name":"Staging"}`},
		{http.MethodDelete, "/api/v1/environments/env_missing", ""},
		{http.MethodGet, "/api/v1/environments/env_missing/services", ""},
		{http.MethodPost, "/api/v1/environments/env_missing/services", `{}`},
		{http.MethodGet, "/api/v1/services/svc_missing", ""},
		{http.MethodPatch, "/api/v1/services/svc_missing", `{}`},
		{http.MethodDelete, "/api/v1/services/svc_missing", ""},
		{http.MethodPost, "/api/v1/services/svc_missing/deploy", ""},
		{http.MethodPost, "/api/v1/services/svc_missing/scale", ""},
		{http.MethodPost, "/api/v1/services/svc_missing/rollback", ""},
		{http.MethodGet, "/api/v1/services/svc_missing/releases", ""},
		{http.MethodGet, "/api/v1/services/svc_missing/events", ""},
		{http.MethodGet, "/api/v1/services/svc_missing/domains", ""},
		{http.MethodGet, "/api/v1/services/svc_missing/metrics", ""},
		{http.MethodGet, "/api/v1/services/svc_missing/logs", ""},
		{http.MethodGet, "/api/v1/services/svc_missing/metrics/stream", ""},
		{http.MethodGet, "/api/v1/services/svc_missing/env", ""},
		{http.MethodPut, "/api/v1/services/svc_missing/env", `{}`},
		{http.MethodPost, "/api/v1/services/svc_missing/env/import", `{}`},
		{http.MethodDelete, "/api/v1/services/svc_missing/env/KEY", ""},
		{http.MethodPost, "/api/v1/services/svc_missing/attach", `{}`},
		{http.MethodGet, "/api/v1/services/svc_missing/attachments", ""},
		{http.MethodDelete, "/api/v1/services/svc_missing/attach/att_missing", ""},
		{http.MethodGet, "/api/v1/releases/rel_missing/buildlog", ""},
	} {
		rr := requestJSON(t, h, tc.method, tc.path, tc.body, nil)
		if rr.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s status = %d body = %s", tc.method, tc.path, rr.Code, rr.Body.String())
		}
		var envelope apiErrorEnvelope
		if err := json.Unmarshal(rr.Body.Bytes(), &envelope); err != nil {
			t.Fatalf("decode envelope: %v", err)
		}
		if envelope.Error.Code != codeUnauthenticated || envelope.Request == "" {
			t.Fatalf("%s %s envelope = %+v", tc.method, tc.path, envelope)
		}
	}
	for _, path := range []string{"/api/v1/health", "/api/v1/version", "/login"} {
		rr := requestJSON(t, h, http.MethodGet, path, "", nil)
		if rr.Code != http.StatusOK {
			t.Fatalf("%s status = %d body = %s", path, rr.Code, rr.Body.String())
		}
	}
	rr := requestJSON(t, h, http.MethodGet, "/login", "", nil)
	if !strings.HasPrefix(rr.Header().Get("Content-Type"), "text/html") || !strings.Contains(rr.Body.String(), "action=\"/login\"") {
		t.Fatalf("login page = %q %q", rr.Header().Get("Content-Type"), rr.Body.String())
	}
	rr = requestJSON(t, h, http.MethodGet, "/api/v1/projects", "", map[string]string{"Authorization": "Bearer not-a-token"})
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("invalid bearer status = %d body = %s", rr.Code, rr.Body.String())
	}
	rr = requestJSON(t, h, http.MethodGet, "/api/v1/projects", "", map[string]string{"Authorization": "Bearer still-invalid"})
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("second invalid bearer status = %d body = %s", rr.Code, rr.Body.String())
	}
	rr = requestJSON(t, h, http.MethodGet, "/api/v1/projects", "", map[string]string{"Authorization": "Bearer third-invalid"})
	if rr.Code != http.StatusTooManyRequests {
		t.Fatalf("rate limited bearer status = %d body = %s", rr.Code, rr.Body.String())
	}
}

func TestValidBearerRequestsAreNotRateLimitedConcurrently(t *testing.T) {
	cfg := authTestConfig()
	cfg.RateLimitMax = 1
	srv, _ := newAuthTestServer(t, cfg)
	if _, err := srv.auth.Bootstrap(context.Background(), "admin", "password123"); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	_, raw, err := srv.auth.CreateAPIToken(context.Background(), "parallel", nil)
	if err != nil {
		t.Fatalf("create token: %v", err)
	}
	h := srv.Handler()
	const total = 12
	statuses := make(chan int, total)
	var wg sync.WaitGroup
	for i := 0; i < total; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodGet, "/api/v1/projects", nil)
			req.Header.Set("Authorization", "Bearer "+raw)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			statuses <- rec.Code
		}()
	}
	wg.Wait()
	close(statuses)
	for status := range statuses {
		if status != http.StatusOK {
			t.Fatalf("parallel bearer status = %d", status)
		}
	}
}

func TestBearerLogoutDoesNotRevokeToken(t *testing.T) {
	srv, _ := newAuthTestServer(t, authTestConfig())
	h := srv.Handler()
	if _, err := srv.auth.Bootstrap(context.Background(), "admin", "password123"); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	_, raw, err := srv.auth.CreateAPIToken(context.Background(), "cli", nil)
	if err != nil {
		t.Fatalf("create token: %v", err)
	}
	rr := requestJSON(t, h, http.MethodPost, "/api/v1/auth/logout", "", map[string]string{"Authorization": "Bearer " + raw})
	if rr.Code != http.StatusOK {
		t.Fatalf("bearer logout status = %d body = %s", rr.Code, rr.Body.String())
	}
	rr = requestJSON(t, h, http.MethodGet, "/api/v1/projects", "", map[string]string{"Authorization": "Bearer " + raw})
	if rr.Code != http.StatusOK {
		t.Fatalf("token after bearer logout status = %d body = %s", rr.Code, rr.Body.String())
	}
}

func TestLoginRateLimitAndLoginForm(t *testing.T) {
	cfg := authTestConfig()
	cfg.RateLimitMax = 2
	srv, _ := newAuthTestServer(t, cfg)
	h := srv.Handler()
	if _, err := srv.auth.Bootstrap(context.Background(), "admin", "password123"); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	for i := 0; i < 2; i++ {
		rr := requestJSON(t, h, http.MethodPost, "/api/v1/auth/login", `{"password":"wrong"}`, nil)
		if rr.Code != http.StatusUnauthorized {
			t.Fatalf("failed login %d status = %d body = %s", i, rr.Code, rr.Body.String())
		}
	}
	rr := requestJSON(t, h, http.MethodPost, "/api/v1/auth/login", `{"password":"wrong"}`, nil)
	if rr.Code != http.StatusTooManyRequests {
		t.Fatalf("rate limited login status = %d body = %s", rr.Code, rr.Body.String())
	}

	srv2, _ := newAuthTestServer(t, authTestConfig())
	h2 := srv2.Handler()
	if _, err := srv2.auth.Bootstrap(context.Background(), "admin", "password123"); err != nil {
		t.Fatalf("bootstrap second: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader("username=admin&password=password123"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	h2.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("login form status = %d body = %s", rec.Code, rec.Body.String())
	}
	location := rec.Header().Get("Location")
	if !strings.HasPrefix(location, "https://console.example.test/auth/console/complete?token=hnd_") {
		t.Fatalf("login form redirect = %q", location)
	}
	cookie := findCookie(rec, "flotilla_session")
	if cookie == nil || cookie.Domain != "" {
		t.Fatalf("login form cookie = %+v", cookie)
	}
}

func TestSessionCookieScopeIsHostOnly(t *testing.T) {
	srv, _ := newAuthTestServer(t, authTestConfig())
	h := srv.Handler()
	if _, err := srv.auth.Bootstrap(context.Background(), "admin", "password123"); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	apiURL := mustURL(t, "https://api.example.test/api/v1/auth/login")
	req := httptest.NewRequest(http.MethodPost, apiURL.String(), strings.NewReader(`{"password":"password123"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("login status = %d body = %s", rec.Code, rec.Body.String())
	}
	cookies := rec.Result().Cookies()
	var session *http.Cookie
	for _, c := range cookies {
		if c.Name == "flotilla_session" && c.Domain == "" {
			session = c
		}
	}
	if session == nil {
		t.Fatalf("session cookie = %+v", cookies)
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookie jar: %v", err)
	}
	jar.SetCookies(apiURL, cookies)
	serviceURL := mustURL(t, "https://app-demo.example.test/")
	if got := jar.Cookies(serviceURL); len(got) != 0 {
		t.Fatalf("service host received cookies: %+v", got)
	}
	consoleURL := mustURL(t, "https://console.example.test/")
	if got := jar.Cookies(consoleURL); len(got) != 0 {
		t.Fatalf("console host received api cookies: %+v", got)
	}
	apiCookies := jar.Cookies(apiURL)
	found := false
	for _, c := range apiCookies {
		if c.Name == "flotilla_session" && c.Value == session.Value {
			found = true
		}
	}
	if !found {
		t.Fatalf("api host cookies = %+v", apiCookies)
	}
}

func TestConsoleHandoffAndGateAreHostIsolated(t *testing.T) {
	srv, _ := newAuthTestServer(t, authTestConfig())
	h := srv.Handler()
	if _, err := srv.auth.Bootstrap(context.Background(), "admin", "password123"); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	formReq := httptest.NewRequest(http.MethodPost, "https://api.example.test/login", strings.NewReader("username=admin&password=password123"))
	formReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	formRec := httptest.NewRecorder()
	h.ServeHTTP(formRec, formReq)
	if formRec.Code != http.StatusSeeOther {
		t.Fatalf("form login status = %d body = %s", formRec.Code, formRec.Body.String())
	}
	apiCookie := findCookie(formRec, "flotilla_session")
	if apiCookie == nil || apiCookie.Domain != "" {
		t.Fatalf("api cookie = %+v", apiCookie)
	}
	location, err := url.Parse(formRec.Header().Get("Location"))
	if err != nil {
		t.Fatalf("parse location: %v", err)
	}
	token := location.Query().Get("token")
	if !strings.HasPrefix(token, "hnd_") {
		t.Fatalf("handoff token = %q", token)
	}
	rr := requestJSON(t, h, http.MethodGet, "/api/v1/auth/session", "", nil, apiCookie)
	if rr.Code != http.StatusOK {
		t.Fatalf("session status = %d body = %s", rr.Code, rr.Body.String())
	}
	csrf, _ := decodeBody(t, rr)["csrf_token"].(string)
	completeURL := "https://console.example.test/auth/console/complete?token=" + url.QueryEscape(token)
	completeReq := httptest.NewRequest(http.MethodGet, completeURL, nil)
	completeRec := httptest.NewRecorder()
	h.ServeHTTP(completeRec, completeReq)
	if completeRec.Code != http.StatusSeeOther || completeRec.Header().Get("Location") != "/" {
		t.Fatalf("complete status = %d location = %q body = %s", completeRec.Code, completeRec.Header().Get("Location"), completeRec.Body.String())
	}
	consoleCookie := findCookie(completeRec, "flotilla_console_session")
	if consoleCookie == nil || consoleCookie.Domain != "" || !consoleCookie.HttpOnly || !consoleCookie.Secure || consoleCookie.SameSite != http.SameSiteLaxMode || consoleCookie.Path != "/" {
		t.Fatalf("console cookie = %+v", consoleCookie)
	}
	replayRec := httptest.NewRecorder()
	h.ServeHTTP(replayRec, httptest.NewRequest(http.MethodGet, completeURL, nil))
	if replayRec.Code != http.StatusUnauthorized {
		t.Fatalf("replayed handoff status = %d", replayRec.Code)
	}
	verifyURL := httptest.NewRequest(http.MethodGet, "https://console.example.test/auth/console/verify", nil)
	verifyRec := httptest.NewRecorder()
	h.ServeHTTP(verifyRec, verifyURL)
	if verifyRec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated gate status = %d", verifyRec.Code)
	}
	verifyReq := httptest.NewRequest(http.MethodGet, "https://console.example.test/auth/console/verify", nil)
	verifyReq.AddCookie(consoleCookie)
	verifyRec = httptest.NewRecorder()
	h.ServeHTTP(verifyRec, verifyReq)
	if verifyRec.Code != http.StatusNoContent {
		t.Fatalf("authenticated gate status = %d body = %s", verifyRec.Code, verifyRec.Body.String())
	}
	verifyReq = httptest.NewRequest(http.MethodGet, "https://console.example.test/auth/console/verify", nil)
	verifyReq.AddCookie(apiCookie)
	verifyRec = httptest.NewRecorder()
	h.ServeHTTP(verifyRec, verifyReq)
	if verifyRec.Code != http.StatusUnauthorized {
		t.Fatalf("api cookie satisfied console gate: %d", verifyRec.Code)
	}
	rr = requestJSON(t, h, http.MethodGet, "/api/v1/projects", "", nil, consoleCookie)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("console cookie authenticated api: %d body = %s", rr.Code, rr.Body.String())
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookie jar: %v", err)
	}
	consoleURL := mustURL(t, "https://console.example.test/")
	jar.SetCookies(consoleURL, completeRec.Result().Cookies())
	serviceURL := mustURL(t, "https://app-demo.example.test/")
	if got := jar.Cookies(serviceURL); len(got) != 0 {
		t.Fatalf("service host received console cookies: %+v", got)
	}
	apiHostURL := mustURL(t, "https://api.example.test/")
	if got := jar.Cookies(apiHostURL); len(got) != 0 {
		t.Fatalf("api host received console cookies: %+v", got)
	}
	rr = requestJSON(t, h, http.MethodPost, "/api/v1/auth/logout", `{}`, map[string]string{
		"Origin": "https://console.example.test", "X-CSRF-Token": csrf,
	}, apiCookie)
	if rr.Code != http.StatusOK {
		t.Fatalf("logout status = %d body = %s", rr.Code, rr.Body.String())
	}
	verifyReq = httptest.NewRequest(http.MethodGet, "https://console.example.test/auth/console/verify", nil)
	verifyReq.AddCookie(consoleCookie)
	verifyRec = httptest.NewRecorder()
	h.ServeHTTP(verifyRec, verifyReq)
	if verifyRec.Code != http.StatusUnauthorized {
		t.Fatalf("console gate after logout = %d body = %s", verifyRec.Code, verifyRec.Body.String())
	}
}

func TestConsoleHandoffEndpointRequiresCookieCSRFAndSession(t *testing.T) {
	srv, _ := newAuthTestServer(t, authTestConfig())
	h := srv.Handler()
	if _, err := srv.auth.Bootstrap(context.Background(), "admin", "password123"); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	cookie, csrf := loginCookie(t, h)
	rr := requestJSON(t, h, http.MethodPost, "/api/v1/auth/console/handoff", `{}`, map[string]string{
		"Origin": "https://console.example.test",
	}, cookie)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("handoff without csrf status = %d body = %s", rr.Code, rr.Body.String())
	}
	rr = requestJSON(t, h, http.MethodPost, "/api/v1/auth/console/handoff", `{}`, map[string]string{
		"Origin": "https://console.example.test", "X-CSRF-Token": csrf,
	}, cookie)
	if rr.Code != http.StatusCreated {
		t.Fatalf("handoff status = %d body = %s", rr.Code, rr.Body.String())
	}
	body := decodeBody(t, rr)
	if !strings.HasPrefix(strings.TrimSpace(body["handoff_token"].(string)), "hnd_") {
		t.Fatalf("handoff body = %v", body)
	}
	if !strings.Contains(body["complete_url"].(string), "/auth/console/complete?token=hnd_") {
		t.Fatalf("complete url = %v", body["complete_url"])
	}
	_, raw, err := srv.auth.CreateAPIToken(context.Background(), "cli", nil)
	if err != nil {
		t.Fatalf("create token: %v", err)
	}
	rr = requestJSON(t, h, http.MethodPost, "/api/v1/auth/console/handoff", `{}`, map[string]string{
		"Authorization": "Bearer " + raw,
	})
	if rr.Code != http.StatusForbidden {
		t.Fatalf("bearer handoff status = %d body = %s", rr.Code, rr.Body.String())
	}
}

func TestLegacyDomainSessionCookieIsExpired(t *testing.T) {
	srv, _ := newAuthTestServer(t, authTestConfig())
	h := srv.Handler()
	if _, err := srv.auth.Bootstrap(context.Background(), "admin", "password123"); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	apiURL := mustURL(t, "https://api.example.test/")
	serviceURL := mustURL(t, "https://app-demo.example.test/")
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookie jar: %v", err)
	}
	jar.SetCookies(apiURL, []*http.Cookie{{Name: "flotilla_session", Value: "legacy", Path: "/", Domain: ".example.test", Secure: true, HttpOnly: true}})
	if got := jar.Cookies(serviceURL); len(got) != 1 {
		t.Fatalf("legacy service cookies = %+v", got)
	}
	healthReq := httptest.NewRequest(http.MethodGet, apiURL.String()+"api/v1/health", nil)
	healthReq.AddCookie(&http.Cookie{Name: "flotilla_session", Value: "legacy"})
	healthRec := httptest.NewRecorder()
	h.ServeHTTP(healthRec, healthReq)
	if healthRec.Code != http.StatusOK {
		t.Fatalf("health status = %d body = %s", healthRec.Code, healthRec.Body.String())
	}
	var healthLegacy *http.Cookie
	for _, c := range healthRec.Result().Cookies() {
		if c.Name == "flotilla_session" && c.Domain == "example.test" {
			healthLegacy = c
		}
	}
	if healthLegacy == nil || healthLegacy.MaxAge >= 0 {
		t.Fatalf("health legacy cookie clear = %+v", healthLegacy)
	}
	jar.SetCookies(apiURL, healthRec.Result().Cookies())
	if got := jar.Cookies(serviceURL); len(got) != 0 {
		t.Fatalf("service host retained cookies after health: %+v", got)
	}
	jar.SetCookies(apiURL, []*http.Cookie{{Name: "flotilla_session", Value: "legacy", Path: "/", Domain: ".example.test", Secure: true, HttpOnly: true}})
	req := httptest.NewRequest(http.MethodPost, apiURL.String()+"api/v1/auth/login", strings.NewReader(`{"password":"password123"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("login status = %d body = %s", rec.Code, rec.Body.String())
	}
	var hostOnly *http.Cookie
	var legacy *http.Cookie
	for _, cookie := range rec.Result().Cookies() {
		if cookie.Name != "flotilla_session" {
			continue
		}
		switch cookie.Domain {
		case "":
			hostOnly = cookie
		case "example.test":
			legacy = cookie
		}
	}
	if hostOnly == nil || hostOnly.MaxAge <= 0 {
		t.Fatalf("host-only cookie = %+v", hostOnly)
	}
	if legacy == nil || legacy.MaxAge >= 0 || !legacy.Expires.Before(time.Unix(2, 0)) {
		t.Fatalf("legacy cookie clear = %+v", legacy)
	}
	jar.SetCookies(apiURL, rec.Result().Cookies())
	if got := jar.Cookies(serviceURL); len(got) != 0 {
		t.Fatalf("service host retained cookies: %+v", got)
	}
	if got := jar.Cookies(apiURL); len(got) != 1 || got[0].Value != hostOnly.Value {
		t.Fatalf("api host cookies = %+v", got)
	}
}

func TestAuthRejectionExpiresAllLegacyDomainSessionCookies(t *testing.T) {
	cfg := authTestConfig()
	cfg.LegacyCookieDomains = []string{".example.test", ".legacy.test"}
	srv, _ := newAuthTestServer(t, cfg)
	if _, err := srv.auth.Bootstrap(context.Background(), "admin", "password123"); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	rr := requestJSON(t, srv.Handler(), http.MethodGet, "/api/v1/projects", "", nil)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d body = %s", rr.Code, rr.Body.String())
	}
	cleared := map[string]bool{}
	for _, c := range rr.Result().Cookies() {
		if c.Name == "flotilla_session" && c.MaxAge < 0 {
			cleared[c.Domain] = true
		}
	}
	for _, domain := range []string{"example.test", "legacy.test"} {
		if !cleared[domain] {
			t.Fatalf("legacy domain %q not cleared: %+v", domain, rr.Result().Cookies())
		}
	}
}

func TestLogoutExpiresLegacyDomainSessionCookie(t *testing.T) {
	srv, _ := newAuthTestServer(t, authTestConfig())
	h := srv.Handler()
	if _, err := srv.auth.Bootstrap(context.Background(), "admin", "password123"); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	cookie, csrf := loginCookie(t, h)
	rr := requestJSON(t, h, http.MethodPost, "/api/v1/auth/logout", `{}`, map[string]string{
		"Origin": "https://console.example.test", "X-CSRF-Token": csrf,
	}, cookie)
	if rr.Code != http.StatusOK {
		t.Fatalf("logout status = %d body = %s", rr.Code, rr.Body.String())
	}
	var legacy *http.Cookie
	for _, c := range rr.Result().Cookies() {
		if c.Name == "flotilla_session" && c.Domain == "example.test" {
			legacy = c
		}
	}
	if legacy == nil || legacy.MaxAge >= 0 {
		t.Fatalf("legacy logout cookie = %+v", legacy)
	}
}
