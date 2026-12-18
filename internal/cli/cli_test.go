package cli

import (
	"bytes"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func runCLI(t *testing.T, args []string, input string) (int, string, string) {
	t.Helper()
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	code := Main(args, strings.NewReader(input), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func writeBody(t *testing.T, w http.ResponseWriter, body string) {
	t.Helper()
	if _, err := io.WriteString(w, body); err != nil {
		t.Errorf("write response: %v", err)
	}
}

func writeServerCA(t *testing.T, srv *httptest.Server) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ca.pem")
	data := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write CA: %v", err)
	}
	return path
}

func TestAuthLoginConfigWhoamiLogout(t *testing.T) {
	var mu sync.Mutex
	tokenName := ""
	tokenOrigin := ""
	tokenCSRF := ""
	revoked := false
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/login":
			if r.Header.Get("Origin") == "" {
				t.Errorf("login missing origin")
			}
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode login: %v", err)
			}
			if body["username"] != "admin" || body["password"] != "password123" {
				t.Errorf("login body = %v", body)
			}
			http.SetCookie(w, &http.Cookie{Name: "flotilla_session", Value: "sess_1"})
			w.Header().Set("Content-Type", "application/json")
			writeBody(t, w, `{"admin":{"id":"adm_1","username":"admin"},"csrf_token":"csrf_1"}`)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/tokens":
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode token body: %v", err)
			}
			mu.Lock()
			tokenName = body["name"]
			tokenOrigin = r.Header.Get("Origin")
			tokenCSRF = r.Header.Get("X-CSRF-Token")
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			writeBody(t, w, `{"token":"flt_supersecret","api_token":{"id":"tok_1","name":"cli-test","scope":"admin","prefix":"flt_supersec"}}`)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/logout":
			w.Header().Set("Content-Type", "application/json")
			writeBody(t, w, `{"status":"logged_out"}`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/auth/session":
			if r.Header.Get("Authorization") != "Bearer flt_supersecret" {
				t.Errorf("session auth header = %q", r.Header.Get("Authorization"))
			}
			w.Header().Set("Content-Type", "application/json")
			writeBody(t, w, `{"admin":{"id":"adm_1","username":"admin"},"authenticated":true,"csrf_token":""}`)
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/auth/tokens/tok_1":
			if r.Header.Get("Authorization") != "Bearer flt_supersecret" {
				t.Errorf("revoke auth header = %q", r.Header.Get("Authorization"))
			}
			mu.Lock()
			revoked = true
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			writeBody(t, w, `{"status":"revoked","id":"tok_1"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	caPath := writeServerCA(t, srv)
	cfgPath := filepath.Join(t.TempDir(), "flotilla", "config.toml")

	code, stdout, stderr := runCLI(t, []string{
		"auth", "login",
		"--name", "cli-test",
		"--api-url", srv.URL,
		"--ca-file", caPath,
		"--config", cfgPath,
	}, "password123\n")
	if code != 0 {
		t.Fatalf("login exit = %d stderr = %s", code, stderr)
	}
	if strings.Contains(stdout, "flt_supersecret") || strings.Contains(stdout, "password123") || strings.Contains(stderr, "password123") {
		t.Fatalf("secret leaked: stdout=%q stderr=%q", stdout, stderr)
	}
	mu.Lock()
	if tokenName != "cli-test" || tokenOrigin == "" || tokenCSRF != "csrf_1" {
		t.Fatalf("token request name=%q origin=%q csrf=%q", tokenName, tokenOrigin, tokenCSRF)
	}
	mu.Unlock()
	info, err := os.Stat(cfgPath)
	if err != nil {
		t.Fatalf("stat config: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("config permissions = %o", info.Mode().Perm())
	}
	cfg, err := LoadConfig(cfgPath)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	if cfg.Token != "flt_supersecret" || cfg.TokenID != "tok_1" || cfg.TokenName != "cli-test" || cfg.CAFile != caPath {
		t.Fatalf("stored config = %+v", cfg)
	}

	code, stdout, stderr = runCLI(t, []string{"whoami", "--config", cfgPath}, "")
	if code != 0 {
		t.Fatalf("whoami exit = %d stderr = %s", code, stderr)
	}
	if !strings.Contains(stdout, "admin") || strings.Contains(stdout, "flt_supersecret") {
		t.Fatalf("whoami output = %q", stdout)
	}

	code, stdout, stderr = runCLI(t, []string{"auth", "logout", "--config", cfgPath}, "")
	if code != 0 {
		t.Fatalf("logout exit = %d stderr = %s", code, stderr)
	}
	mu.Lock()
	gotRevoked := revoked
	mu.Unlock()
	if !gotRevoked {
		t.Fatalf("logout did not revoke token")
	}
	if _, err := os.Stat(cfgPath); !os.IsNotExist(err) {
		t.Fatalf("config still exists after logout: %v", err)
	}
	if strings.Contains(stdout, "flt_supersecret") {
		t.Fatalf("logout leaked token: %q", stdout)
	}
}

func TestProjectCommandsPaginationJSONIdempotencyAndErrors(t *testing.T) {
	var mu sync.Mutex
	var createIdempotency string
	var deployIdempotency string
	var createBody map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer flt_abc" {
			t.Errorf("unexpected auth header = %q", r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/projects":
			if r.URL.Query().Get("cursor") == "next" {
				writeBody(t, w, `{"projects":[{"id":"prj_2","name":"beta","slug":"beta","created_at":"2026-01-02T00:00:00Z"}],"limit":1}`)
				return
			}
			writeBody(t, w, `{"projects":[{"id":"prj_1","name":"alpha","slug":"alpha","created_at":"2026-01-01T00:00:00Z"}],"limit":1,"next_cursor":"next"}`)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/projects":
			mu.Lock()
			createIdempotency = r.Header.Get("Idempotency-Key")
			if err := json.NewDecoder(r.Body).Decode(&createBody); err != nil {
				t.Errorf("decode create body: %v", err)
			}
			mu.Unlock()
			w.WriteHeader(http.StatusCreated)
			writeBody(t, w, `{"id":"prj_3","name":"gamma","slug":"gamma","created_at":"2026-01-03T00:00:00Z"}`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/projects/missing":
			w.WriteHeader(http.StatusNotFound)
			writeBody(t, w, `{"error":{"code":"not_found","message":"resource not found"},"request_id":"req_missing"}`)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/services/svc_1/deploy":
			mu.Lock()
			deployIdempotency = r.Header.Get("Idempotency-Key")
			mu.Unlock()
			w.WriteHeader(http.StatusAccepted)
			writeBody(t, w, `{"id":"op_1","operation_id":"op_1","service_id":"svc_1","kind":"deploy","status":"pending","stage":"queued"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	code, stdout, stderr := runCLI(t, []string{"projects", "list", "--json", "--api-url", srv.URL, "--token", "flt_abc"}, "")
	if code != 0 {
		t.Fatalf("projects list exit = %d stderr = %s", code, stderr)
	}
	var list struct {
		Projects []struct {
			ID   ProjectID `json:"id"`
			Name string    `json:"name"`
		} `json:"projects"`
	}
	if err := json.Unmarshal([]byte(stdout), &list); err != nil {
		t.Fatalf("decode list JSON: %v output=%q", err, stdout)
	}
	if len(list.Projects) != 2 || list.Projects[0].Name != "alpha" || list.Projects[1].Name != "beta" {
		t.Fatalf("paginated projects = %+v", list.Projects)
	}

	code, stdout, stderr = runCLI(t, []string{"projects", "create", "gamma", "--json", "--api-url", srv.URL, "--token", "flt_abc"}, "")
	if code != 0 {
		t.Fatalf("projects create exit = %d stderr = %s", code, stderr)
	}
	if !strings.Contains(stdout, "prj_3") {
		t.Fatalf("create output = %q", stdout)
	}
	mu.Lock()
	if createIdempotency == "" || createBody["name"] != "gamma" {
		t.Fatalf("create idempotency=%q body=%v", createIdempotency, createBody)
	}
	mu.Unlock()

	code, stdout, stderr = runCLI(t, []string{"projects", "get", "missing", "--api-url", srv.URL, "--token", "flt_abc"}, "")
	if code == 0 {
		t.Fatalf("missing project unexpectedly succeeded: %q", stdout)
	}
	for _, want := range []string{"resource not found", "not_found", "req_missing"} {
		if !strings.Contains(stderr, want) {
			t.Fatalf("error stderr missing %q: %q", want, stderr)
		}
	}

	code, stdout, stderr = runCLI(t, []string{"deploy", "svc_1", "--json", "--api-url", srv.URL, "--token", "flt_abc"}, "")
	if code != 0 {
		t.Fatalf("deploy exit = %d stderr = %s", code, stderr)
	}
	if !strings.Contains(stdout, "op_1") {
		t.Fatalf("deploy output = %q", stdout)
	}
	mu.Lock()
	if deployIdempotency == "" {
		t.Fatalf("deploy missing idempotency key")
	}
	mu.Unlock()
}

func TestOperationsWaitCancelAndFailureExit(t *testing.T) {
	var polls atomic.Int32
	var cancelCalled atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/operations/op_ok":
			n := polls.Add(1)
			if n < 2 {
				writeBody(t, w, `{"id":"op_ok","service_id":"svc_1","kind":"deploy","status":"running","stage":"build"}`)
				return
			}
			writeBody(t, w, `{"id":"op_ok","service_id":"svc_1","kind":"deploy","status":"succeeded","stage":"cleanup"}`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/operations/op_fail":
			writeBody(t, w, `{"id":"op_fail","service_id":"svc_1","kind":"deploy","status":"failed","stage":"cleanup","message":"boom","error_code":"build_failed"}`)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/operations/op_cancel/cancel":
			cancelCalled.Store(true)
			if r.Header.Get("Idempotency-Key") == "" {
				t.Errorf("cancel missing idempotency key")
			}
			writeBody(t, w, `{"id":"op_cancel","service_id":"svc_1","kind":"deploy","status":"cancelled","stage":"queued"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	code, stdout, stderr := runCLI(t, []string{"operations", "wait", "op_ok", "--poll", "1ms", "--api-url", srv.URL, "--token", "flt_abc"}, "")
	if code != 0 {
		t.Fatalf("wait success exit = %d stderr = %s", code, stderr)
	}
	if !strings.Contains(stdout, "succeeded") || polls.Load() < 2 {
		t.Fatalf("wait output=%q polls=%d", stdout, polls.Load())
	}

	code, stdout, stderr = runCLI(t, []string{"operations", "wait", "op_fail", "--api-url", srv.URL, "--token", "flt_abc"}, "")
	if code == 0 {
		t.Fatalf("wait failure exit = 0 stdout = %q", stdout)
	}
	if !strings.Contains(stderr, "boom") {
		t.Fatalf("wait failure stderr = %q", stderr)
	}

	code, stdout, stderr = runCLI(t, []string{"operations", "cancel", "op_cancel", "--json", "--api-url", srv.URL, "--token", "flt_abc"}, "")
	if code != 0 {
		t.Fatalf("cancel exit = %d stderr = %s", code, stderr)
	}
	if !cancelCalled.Load() || !strings.Contains(stdout, "cancelled") {
		t.Fatalf("cancel called=%v output=%q", cancelCalled.Load(), stdout)
	}
}

func TestLogsAndMetricsCommands(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/services/svc_1/logs":
			if r.URL.Query().Get("follow") != "false" || r.URL.Query().Get("tail") != "3" || r.URL.Query().Get("since") != "10m" || r.URL.Query().Get("filter") != "keep" {
				t.Errorf("log query = %q", r.URL.RawQuery)
			}
			w.Header().Set("Content-Type", "text/event-stream")
			writeBody(t, w, "event: log\ndata: keep one\n\nevent: log\ndata: drop two\n\nevent: log\ndata: keep three\n\n")
		case "/api/v1/services/svc_1/metrics":
			if r.URL.Query().Get("range") != "1h" {
				t.Errorf("metrics range = %q", r.URL.Query().Get("range"))
			}
			writeBody(t, w, `{"service_id":"svc_1","cpu_percent":12.5,"mem_used_bytes":1048576,"mem_limit_bytes":2097152,"replicas":[{"container_id":"c1","name":"svc-1","cpu_percent":12.5,"mem_used_bytes":1048576,"mem_limit_bytes":2097152}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	code, stdout, stderr := runCLI(t, []string{"logs", "svc_1", "--tail", "3", "--since", "10m", "--filter", "keep", "--api-url", srv.URL, "--token", "flt_abc"}, "")
	if code != 0 {
		t.Fatalf("logs exit = %d stderr = %s", code, stderr)
	}
	if strings.Contains(stdout, "drop two") || !strings.Contains(stdout, "keep one") || !strings.Contains(stdout, "keep three") {
		t.Fatalf("logs output = %q", stdout)
	}

	code, stdout, stderr = runCLI(t, []string{"metrics", "svc_1", "--range", "1h", "--api-url", srv.URL, "--token", "flt_abc"}, "")
	if code != 0 {
		t.Fatalf("metrics exit = %d stderr = %s", code, stderr)
	}
	if !strings.Contains(stdout, "svc-1") || !strings.Contains(stdout, "12.50") {
		t.Fatalf("metrics output = %q", stdout)
	}
}

func TestWaitTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		writeBody(t, w, `{"id":"op_slow","service_id":"svc_1","kind":"deploy","status":"running","stage":"build"}`)
	}))
	defer srv.Close()
	start := time.Now()
	code, _, stderr := runCLI(t, []string{"operations", "wait", "op_slow", "--timeout", "20ms", "--poll", "5ms", "--api-url", srv.URL, "--token", "flt_abc"}, "")
	if code == 0 {
		t.Fatalf("wait timeout exit = 0")
	}
	if !strings.Contains(stderr, "timed out") || time.Since(start) > 2*time.Second {
		t.Fatalf("timeout stderr=%q elapsed=%v", stderr, time.Since(start))
	}
}
