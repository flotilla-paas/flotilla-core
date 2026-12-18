package api

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/flotilla-paas/flotilla-core/internal/auth"
	"github.com/flotilla-paas/flotilla-core/internal/crypto"
	"github.com/flotilla-paas/flotilla-core/internal/reconciler"
	"github.com/flotilla-paas/flotilla-core/internal/store"
)

func newWebhookTestServer(t *testing.T, cfg auth.Config) (*Server, http.Handler) {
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
	srv := New(ctrl, cfg)
	if _, err := srv.auth.Bootstrap(context.Background(), "admin", "test-password"); err != nil {
		t.Fatalf("bootstrap admin: %v", err)
	}
	_, raw, err := srv.auth.CreateAPIToken(context.Background(), "test", nil)
	if err != nil {
		t.Fatalf("create api token: %v", err)
	}
	return srv, bearerHandler{Handler: srv.Handler(), token: raw}
}

func createWebhookService(t *testing.T, h http.Handler, gitRef string) (string, string) {
	t.Helper()
	_, env := createProject(t, h, "Hooks")
	body := `{"name":"api","type":"web","source":"git","repo_url":"https://github.com/acme/api","git_ref":"` + gitRef + `"}`
	code, svc := doJSON(t, h, http.MethodPost, "/api/v1/environments/"+env+"/services", body)
	if code != http.StatusCreated {
		t.Fatalf("create service status = %d body = %v", code, svc)
	}
	sid, _ := svc["id"].(string)
	if sid == "" {
		t.Fatalf("service response missing id: %v", svc)
	}
	secret, _ := svc["webhook_secret"].(string)
	if secret == "" {
		t.Fatalf("service response missing webhook secret: %v", svc)
	}
	if _, ok := svc["webhook"]; ok {
		t.Fatalf("service response exposed webhook config: %v", svc)
	}
	return sid, secret
}

func signSHA256(secret, body string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(body))
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func sendWebhook(t *testing.T, h http.Handler, serviceRef, body string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/git/"+serviceRef, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func decodeRecorder(t *testing.T, rr *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	out := map[string]any{}
	if rr.Body.Len() == 0 {
		return out
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode response %q: %v", rr.Body.String(), err)
	}
	return out
}

func operationCount(t *testing.T, h http.Handler, serviceRef string) int {
	t.Helper()
	code, out := doJSON(t, h, http.MethodGet, "/api/v1/operations?service_id="+serviceRef, "")
	if code != http.StatusOK {
		t.Fatalf("list operations status = %d body = %v", code, out)
	}
	ops, _ := out["operations"].([]any)
	return len(ops)
}

func TestGitWebhookSignaturesAndPushCases(t *testing.T) {
	cases := []struct {
		name        string
		headers     func(secret, body string) map[string]string
		body        string
		wantStatus  int
		wantIgnored bool
	}{
		{
			name: "github",
			headers: func(secret, body string) map[string]string {
				return map[string]string{
					"X-Hub-Signature-256": signSHA256(secret, body),
					"X-GitHub-Event":      "push",
					"X-GitHub-Delivery":   "gh-delivery-1",
				}
			},
			body:       `{"ref":"refs/heads/main","after":"1111111111111111111111111111111111111111"}`,
			wantStatus: http.StatusAccepted,
		},
		{
			name: "gitlab",
			headers: func(secret, body string) map[string]string {
				return map[string]string{
					"X-Gitlab-Token": secret,
					"X-Gitlab-Event": "Push Hook",
				}
			},
			body:       `{"ref":"refs/heads/main","checkout_sha":"2222222222222222222222222222222222222222"}`,
			wantStatus: http.StatusAccepted,
		},
		{
			name: "generic",
			headers: func(secret, body string) map[string]string {
				return map[string]string{
					"X-Flotilla-Signature": signSHA256(secret, body),
					"X-Flotilla-Event":     "push",
					"X-Flotilla-Delivery":  "gen-delivery-1",
				}
			},
			body:       `{"ref":"main","commit":"3333333333333333333333333333333333333333"}`,
			wantStatus: http.StatusAccepted,
		},
		{
			name: "github ping",
			headers: func(secret, body string) map[string]string {
				return map[string]string{
					"X-Hub-Signature-256": signSHA256(secret, body),
					"X-GitHub-Event":      "ping",
					"X-GitHub-Delivery":   "gh-ping-1",
				}
			},
			body:        `{"zen":"keep it simple","hook_id":1}`,
			wantStatus:  http.StatusOK,
			wantIgnored: true,
		},
		{
			name: "generic ping",
			headers: func(secret, body string) map[string]string {
				return map[string]string{
					"X-Flotilla-Signature": signSHA256(secret, body),
				}
			},
			body:        `{"event":"ping"}`,
			wantStatus:  http.StatusOK,
			wantIgnored: true,
		},
		{
			name: "non push event",
			headers: func(secret, body string) map[string]string {
				return map[string]string{
					"X-Hub-Signature-256": signSHA256(secret, body),
					"X-GitHub-Event":      "issues",
					"X-GitHub-Delivery":   "gh-issues-1",
				}
			},
			body:        `{"action":"opened"}`,
			wantStatus:  http.StatusOK,
			wantIgnored: true,
		},
		{
			name: "non matching branch",
			headers: func(secret, body string) map[string]string {
				return map[string]string{
					"X-Hub-Signature-256": signSHA256(secret, body),
					"X-GitHub-Event":      "push",
					"X-GitHub-Delivery":   "gh-branch-1",
				}
			},
			body:        `{"ref":"refs/heads/feature","after":"4444444444444444444444444444444444444444"}`,
			wantStatus:  http.StatusOK,
			wantIgnored: true,
		},
		{
			name: "github branch delete",
			headers: func(secret, body string) map[string]string {
				return map[string]string{
					"X-Hub-Signature-256": signSHA256(secret, body),
					"X-GitHub-Event":      "push",
					"X-GitHub-Delivery":   "gh-delete-1",
				}
			},
			body:        `{"ref":"refs/heads/main","after":"0000000000000000000000000000000000000000","deleted":true}`,
			wantStatus:  http.StatusOK,
			wantIgnored: true,
		},
		{
			name: "tag push",
			headers: func(secret, body string) map[string]string {
				return map[string]string{
					"X-Hub-Signature-256": signSHA256(secret, body),
					"X-GitHub-Event":      "push",
					"X-GitHub-Delivery":   "gh-tag-1",
				}
			},
			body:        `{"ref":"refs/tags/v1.0.0","after":"5555555555555555555555555555555555555555"}`,
			wantStatus:  http.StatusOK,
			wantIgnored: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, h := newWebhookTestServer(t, auth.DefaultConfig())
			sid, secret := createWebhookService(t, h, "main")
			headers := tc.headers(secret, tc.body)
			rr := sendWebhook(t, h, sid, tc.body, headers)
			if rr.Code != tc.wantStatus {
				t.Fatalf("status = %d body = %s", rr.Code, rr.Body.String())
			}
			out := decodeRecorder(t, rr)
			if tc.wantIgnored {
				if out["status"] != "ignored" {
					t.Fatalf("ignored response = %v", out)
				}
				if count := operationCount(t, h, sid); count != 0 {
					t.Fatalf("ignored webhook created %d operations", count)
				}
				return
			}
			opID, _ := out["operation_id"].(string)
			if opID == "" || out["id"] != opID || out["kind"] != "deploy" || out["service_id"] != sid {
				t.Fatalf("deploy response = %v", out)
			}
			if count := operationCount(t, h, sid); count != 1 {
				t.Fatalf("operations = %d, want 1", count)
			}
		})
	}
}

func TestGitWebhookRejectsMissingInvalidAndTamperedSignatures(t *testing.T) {
	_, h := newWebhookTestServer(t, auth.DefaultConfig())
	sid, secret := createWebhookService(t, h, "main")
	body := `{"ref":"refs/heads/main","after":"6666666666666666666666666666666666666666"}`
	if rr := sendWebhook(t, h, sid, body, map[string]string{"X-GitHub-Event": "push"}); rr.Code != http.StatusUnauthorized {
		t.Fatalf("missing signature status = %d body = %s", rr.Code, rr.Body.String())
	}
	var envelope apiErrorEnvelope
	rr := sendWebhook(t, h, sid, body, map[string]string{
		"X-Hub-Signature-256": signSHA256("wrong-secret", body),
		"X-GitHub-Event":      "push",
	})
	if rr.Code != http.StatusForbidden {
		t.Fatalf("invalid github status = %d body = %s", rr.Code, rr.Body.String())
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &envelope); err != nil || envelope.Error.Code == "" || envelope.Request == "" {
		t.Fatalf("error envelope = %q err = %v", rr.Body.String(), err)
	}
	if rr := sendWebhook(t, h, sid, body, map[string]string{
		"X-Gitlab-Token": "wrong-secret",
		"X-Gitlab-Event": "Push Hook",
	}); rr.Code != http.StatusForbidden {
		t.Fatalf("invalid gitlab status = %d body = %s", rr.Code, rr.Body.String())
	}
	if rr := sendWebhook(t, h, sid, body, map[string]string{
		"X-Flotilla-Signature": signSHA256("wrong-secret", body),
	}); rr.Code != http.StatusForbidden {
		t.Fatalf("invalid generic status = %d body = %s", rr.Code, rr.Body.String())
	}
	tampered := `{"ref":"refs/heads/main","after":"7777777777777777777777777777777777777777"}`
	if rr := sendWebhook(t, h, sid, tampered, map[string]string{
		"X-Hub-Signature-256": signSHA256(secret, body),
		"X-GitHub-Event":      "push",
	}); rr.Code != http.StatusForbidden {
		t.Fatalf("tampered body status = %d body = %s", rr.Code, rr.Body.String())
	}
	if rr := sendWebhook(t, h, sid, body, map[string]string{
		"X-Gitlab-Token": "",
	}); rr.Code != http.StatusUnauthorized {
		t.Fatalf("missing gitlab token status = %d body = %s", rr.Code, rr.Body.String())
	}
	if count := operationCount(t, h, sid); count != 0 {
		t.Fatalf("rejected webhooks created %d operations", count)
	}
}

func TestGitWebhookConfiguredRefFormsMatchConsistently(t *testing.T) {
	for _, configured := range []string{"main", "refs/heads/main"} {
		for _, pushed := range []string{"main", "refs/heads/main"} {
			t.Run(configured+"_"+pushed, func(t *testing.T) {
				_, h := newWebhookTestServer(t, auth.DefaultConfig())
				sid, secret := createWebhookService(t, h, configured)
				body := `{"ref":"` + pushed + `","after":"8888888888888888888888888888888888888888"}`
				rr := sendWebhook(t, h, sid, body, map[string]string{
					"X-Hub-Signature-256": signSHA256(secret, body),
					"X-GitHub-Event":      "push",
				})
				if rr.Code != http.StatusAccepted {
					t.Fatalf("status = %d body = %s", rr.Code, rr.Body.String())
				}
			})
		}
	}
}

func TestGitWebhookDeduplicatesReplays(t *testing.T) {
	_, h := newWebhookTestServer(t, auth.DefaultConfig())
	sid, secret := createWebhookService(t, h, "main")
	body := `{"ref":"refs/heads/main","after":"9999999999999999999999999999999999999999"}`
	headers := map[string]string{
		"X-Hub-Signature-256": signSHA256(secret, body),
		"X-GitHub-Event":      "push",
		"X-GitHub-Delivery":   "same-delivery",
	}
	first := decodeRecorder(t, sendWebhook(t, h, sid, body, headers))
	secondRR := sendWebhook(t, h, sid, body, headers)
	if secondRR.Code != http.StatusAccepted {
		t.Fatalf("replay status = %d body = %s", secondRR.Code, secondRR.Body.String())
	}
	second := decodeRecorder(t, secondRR)
	if first["operation_id"] == "" || first["operation_id"] != second["operation_id"] {
		t.Fatalf("replay operation ids = %v / %v", first["operation_id"], second["operation_id"])
	}
	headers["X-GitHub-Delivery"] = "different-delivery"
	different := decodeRecorder(t, sendWebhook(t, h, sid, body, headers))
	if different["operation_id"] != first["operation_id"] {
		t.Fatalf("commit replay operation id = %v, want %v", different["operation_id"], first["operation_id"])
	}
	if count := operationCount(t, h, sid); count != 1 {
		t.Fatalf("operations after replays = %d, want 1", count)
	}
}

func TestGitWebhookSecretMetadataAndRotation(t *testing.T) {
	srv, h := newWebhookTestServer(t, auth.DefaultConfig())
	sid, secret := createWebhookService(t, h, "main")
	cfg, err := srv.ctrl.Store().GetWebhookConfig(context.Background(), store.ServiceID(sid))
	if err != nil {
		t.Fatalf("get webhook config: %v", err)
	}
	if cfg.SecretSealed == "" || cfg.SecretSealed == secret || strings.Contains(cfg.SecretSealed, secret) {
		t.Fatalf("webhook secret not encrypted at rest: %q", cfg.SecretSealed)
	}
	code, meta := doJSON(t, h, http.MethodGet, "/api/v1/services/"+sid+"/webhook", "")
	if code != http.StatusOK {
		t.Fatalf("get webhook status = %d body = %v", code, meta)
	}
	if meta["endpoint_url"] != "/api/v1/webhooks/git/"+sid || meta["ref"] != "main" {
		t.Fatalf("webhook metadata = %v", meta)
	}
	if _, ok := meta["secret"]; ok {
		t.Fatalf("GET webhook exposed secret: %v", meta)
	}
	code, rotated := doJSON(t, h, http.MethodPost, "/api/v1/services/"+sid+"/webhook/rotate", `{}`)
	if code != http.StatusOK {
		t.Fatalf("rotate webhook status = %d body = %v", code, rotated)
	}
	newSecret, _ := rotated["secret"].(string)
	if newSecret == "" || newSecret == secret {
		t.Fatalf("rotated secret = %q", newSecret)
	}
	body := `{"ref":"refs/heads/main","after":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`
	old := sendWebhook(t, h, sid, body, map[string]string{
		"X-Hub-Signature-256": signSHA256(secret, body),
		"X-GitHub-Event":      "push",
	})
	if old.Code != http.StatusForbidden {
		t.Fatalf("old secret status = %d body = %s", old.Code, old.Body.String())
	}
	current := sendWebhook(t, h, sid, body, map[string]string{
		"X-Hub-Signature-256": signSHA256(newSecret, body),
		"X-GitHub-Event":      "push",
	})
	if current.Code != http.StatusAccepted {
		t.Fatalf("new secret status = %d body = %s", current.Code, current.Body.String())
	}
	code, meta = doJSON(t, h, http.MethodGet, "/api/v1/services/"+sid+"/webhook", "")
	if code != http.StatusOK {
		t.Fatalf("get webhook after rotate status = %d body = %v", code, meta)
	}
	if _, ok := meta["secret"]; ok {
		t.Fatalf("GET webhook after rotate exposed secret: %v", meta)
	}
}

func TestGitWebhookRateLimited(t *testing.T) {
	cfg := auth.DefaultConfig()
	cfg.RateLimitMax = 2
	_, h := newWebhookTestServer(t, cfg)
	sid, secret := createWebhookService(t, h, "main")
	body := `{"ref":"refs/heads/main","after":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}`
	headers := map[string]string{
		"X-Hub-Signature-256": signSHA256("bad", body),
		"X-GitHub-Event":      "push",
	}
	for i := 0; i < 2; i++ {
		if rr := sendWebhook(t, h, sid, body, headers); rr.Code != http.StatusForbidden {
			t.Fatalf("attempt %d status = %d body = %s", i, rr.Code, rr.Body.String())
		}
	}
	rr := sendWebhook(t, h, sid, body, headers)
	if rr.Code != http.StatusTooManyRequests {
		t.Fatalf("rate limited status = %d body = %s", rr.Code, rr.Body.String())
	}
	var envelope apiErrorEnvelope
	if err := json.Unmarshal(rr.Body.Bytes(), &envelope); err != nil || envelope.Error.Code != codeRateLimited {
		t.Fatalf("rate limit envelope = %q err = %v", rr.Body.String(), err)
	}
	validBody := `{"ref":"refs/heads/main","after":"cccccccccccccccccccccccccccccccccccccccc"}`
	rr = sendWebhook(t, h, sid, validBody, map[string]string{
		"X-Hub-Signature-256": signSHA256(secret, validBody),
		"X-GitHub-Event":      "push",
	})
	if rr.Code != http.StatusTooManyRequests {
		t.Fatalf("valid delivery after limit status = %d body = %s", rr.Code, rr.Body.String())
	}

	cfg = auth.DefaultConfig()
	cfg.RateLimitMax = 2
	_, h = newWebhookTestServer(t, cfg)
	sid, secret = createWebhookService(t, h, "main")
	for i := 0; i < 2; i++ {
		validBody := fmt.Sprintf(`{"ref":"refs/heads/main","after":"%040d"}`, i+1)
		rr = sendWebhook(t, h, sid, validBody, map[string]string{
			"X-Hub-Signature-256": signSHA256(secret, validBody),
			"X-GitHub-Event":      "push",
		})
		if rr.Code != http.StatusAccepted {
			t.Fatalf("valid delivery %d status = %d body = %s", i, rr.Code, rr.Body.String())
		}
	}
	validBody = fmt.Sprintf(`{"ref":"refs/heads/main","after":"%040d"}`, 3)
	rr = sendWebhook(t, h, sid, validBody, map[string]string{
		"X-Hub-Signature-256": signSHA256(secret, validBody),
		"X-GitHub-Event":      "push",
	})
	if rr.Code != http.StatusTooManyRequests {
		t.Fatalf("third valid delivery status = %d body = %s", rr.Code, rr.Body.String())
	}
}

func TestGitWebhookRateLimitsMissingService(t *testing.T) {
	cfg := auth.DefaultConfig()
	cfg.RateLimitMax = 1
	_, h := newWebhookTestServer(t, cfg)
	body := `{"ref":"refs/heads/main"}`
	if rr := sendWebhook(t, h, "svc_missing", body, nil); rr.Code != http.StatusNotFound {
		t.Fatalf("missing service status = %d body = %s", rr.Code, rr.Body.String())
	}
	if rr := sendWebhook(t, h, "svc_missing", body, nil); rr.Code != http.StatusTooManyRequests {
		t.Fatalf("missing service rate limit status = %d body = %s", rr.Code, rr.Body.String())
	}
}

func TestGitWebhookCreatesConfigForExistingService(t *testing.T) {
	srv, h := newWebhookTestServer(t, auth.DefaultConfig())
	pid, env := createProject(t, h, "Legacy")
	now := time.Now().UTC()
	sv := &store.Service{
		ID:            store.ServiceID(reconciler.NewID("svc")),
		ProjectID:     store.ProjectID(pid),
		EnvironmentID: store.EnvironmentID(env),
		Name:          "legacy",
		Slug:          "legacy",
		Type:          store.TypeWeb,
		Source:        store.SourceGit,
		RepoURL:       "https://github.com/acme/legacy",
		GitRef:        "refs/heads/main",
		ContainerPort: 80,
		HealthPath:    "/",
		Replicas:      1,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := srv.ctrl.Store().CreateService(context.Background(), sv); err != nil {
		t.Fatalf("create legacy service: %v", err)
	}
	code, meta := doJSON(t, h, http.MethodGet, "/api/v1/services/"+string(sv.ID)+"/webhook", "")
	if code != http.StatusOK {
		t.Fatalf("get existing webhook status = %d body = %v", code, meta)
	}
	if meta["ref"] != "refs/heads/main" || meta["secret_configured"] != true {
		t.Fatalf("existing webhook metadata = %v", meta)
	}
	code, rotated := doJSON(t, h, http.MethodPost, "/api/v1/services/"+string(sv.ID)+"/webhook/rotate", `{}`)
	if code != http.StatusOK {
		t.Fatalf("rotate existing webhook status = %d body = %v", code, rotated)
	}
	secret, _ := rotated["secret"].(string)
	body := `{"ref":"refs/heads/main","after":"ffffffffffffffffffffffffffffffffffffffff"}`
	rr := sendWebhook(t, h, string(sv.ID), body, map[string]string{
		"X-Hub-Signature-256": signSHA256(secret, body),
		"X-GitHub-Event":      "push",
	})
	if rr.Code != http.StatusAccepted {
		t.Fatalf("existing service webhook status = %d body = %s", rr.Code, rr.Body.String())
	}
}

func TestGitWebhookRejectsMixedValidAndInvalidSignatures(t *testing.T) {
	_, h := newWebhookTestServer(t, auth.DefaultConfig())
	sid, secret := createWebhookService(t, h, "main")
	body := `{"ref":"refs/heads/main","after":"dddddddddddddddddddddddddddddddddddddddd"}`
	rr := sendWebhook(t, h, sid, body, map[string]string{
		"X-Hub-Signature-256": signSHA256(secret, body),
		"X-Gitlab-Token":      "wrong-secret",
		"X-GitHub-Event":      "push",
	})
	if rr.Code != http.StatusForbidden {
		t.Fatalf("mixed signature status = %d body = %s", rr.Code, rr.Body.String())
	}
}

func TestGitWebhookRefOnlyDoesNotDedupeIndefinitely(t *testing.T) {
	_, h := newWebhookTestServer(t, auth.DefaultConfig())
	sid, secret := createWebhookService(t, h, "main")
	body := `{"ref":"refs/heads/main"}`
	headers := map[string]string{
		"X-Flotilla-Signature": signSHA256(secret, body),
	}
	first := decodeRecorder(t, sendWebhook(t, h, sid, body, headers))
	second := decodeRecorder(t, sendWebhook(t, h, sid, body, headers))
	if first["operation_id"] == "" || second["operation_id"] == "" {
		t.Fatalf("missing operation ids: %v / %v", first, second)
	}
	if first["operation_id"] == second["operation_id"] {
		t.Fatalf("ref-only deliveries deduped: %v", first["operation_id"])
	}
	if count := operationCount(t, h, sid); count != 2 {
		t.Fatalf("operations after ref-only pushes = %d, want 2", count)
	}
}

func TestGitWebhookDoesNotCreateConfigPreAuth(t *testing.T) {
	srv, h := newWebhookTestServer(t, auth.DefaultConfig())
	pid, env := createProject(t, h, "Legacy")
	now := time.Now().UTC()
	sv := &store.Service{
		ID:            store.ServiceID(reconciler.NewID("svc")),
		ProjectID:     store.ProjectID(pid),
		EnvironmentID: store.EnvironmentID(env),
		Name:          "legacy",
		Slug:          "legacy",
		Type:          store.TypeWeb,
		Source:        store.SourceGit,
		RepoURL:       "https://github.com/acme/legacy",
		GitRef:        "refs/heads/main",
		ContainerPort: 80,
		HealthPath:    "/",
		Replicas:      1,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := srv.ctrl.Store().CreateService(context.Background(), sv); err != nil {
		t.Fatalf("create legacy service: %v", err)
	}
	rr := sendWebhook(t, h, string(sv.ID), `{"ref":"refs/heads/main"}`, nil)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("unconfigured webhook status = %d body = %s", rr.Code, rr.Body.String())
	}
	if _, err := srv.ctrl.Store().GetWebhookConfig(context.Background(), sv.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unauthenticated webhook created config: %v", err)
	}
}
