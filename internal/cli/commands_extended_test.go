package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExtendedCommands(t *testing.T) {
	var destroyBody map[string]any
	var envBody map[string]any
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/services/svc_1":
			if err := json.NewDecoder(r.Body).Decode(&destroyBody); err != nil {
				t.Errorf("decode destroy body: %v", err)
			}
			writeBody(t, w, `{"id":"op_1","operation_id":"op_1","status":"pending","kind":"destroy"}`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/services/svc_1/env":
			writeBody(t, w, `{"env":[{"key":"SECRET","secret":true,"updated_at":"2026-01-01T00:00:00Z"}]}`)
		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/services/svc_1/env":
			if err := json.NewDecoder(r.Body).Decode(&envBody); err != nil {
				t.Errorf("decode env body: %v", err)
			}
			writeBody(t, w, `{"status":"set","key":"API_KEY"}`)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/tokens":
			writeBody(t, w, `{"token":"flt_once","api_token":{"id":"tok_1","name":"ci","scope":"admin","prefix":"flt_once"}}`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/backups/bkp_1/download":
			if _, err := w.Write([]byte("archive-data")); err != nil {
				t.Errorf("write backup: %v", err)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	caPath := writeServerCA(t, srv)
	t.Setenv("FLOTILLA_API_URL", srv.URL)
	t.Setenv("FLOTILLA_TOKEN", "flt_test")
	t.Setenv("FLOTILLA_CA_FILE", caPath)

	code, stdout, stderr := runCLI(t, []string{"destroy", "svc_1", "--yes", "--purge-data"}, "")
	if code != 0 {
		t.Fatalf("destroy exit=%d stderr=%s", code, stderr)
	}
	if destroyBody["purge_data"] != true {
		t.Fatalf("destroy body = %v", destroyBody)
	}
	if !strings.Contains(stdout, "op_1") {
		t.Fatalf("destroy stdout = %q", stdout)
	}

	code, stdout, stderr = runCLI(t, []string{"env", "list", "svc_1"}, "")
	if code != 0 || !strings.Contains(stdout, "SECRET") || strings.Contains(stdout, "value") {
		t.Fatalf("env list exit=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	code, _, stderr = runCLI(t, []string{"env", "set", "svc_1", "API_KEY"}, "top-secret\n")
	if code != 0 {
		t.Fatalf("env set exit=%d stderr=%s", code, stderr)
	}
	if envBody["value"] != "top-secret" || envBody["key"] != "API_KEY" {
		t.Fatalf("env body = %v", envBody)
	}

	code, stdout, stderr = runCLI(t, []string{"tokens", "create", "--name", "ci"}, "")
	if code != 0 || !strings.Contains(stdout, "flt_once") {
		t.Fatalf("tokens create exit=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	dest := filepath.Join(t.TempDir(), "backup.tar")
	code, _, stderr = runCLI(t, []string{"backups", "download", "bkp_1", dest}, "")
	if code != 0 {
		t.Fatalf("backups download exit=%d stderr=%s", code, stderr)
	}
	data, err := os.ReadFile(dest)
	if err != nil || string(data) != "archive-data" {
		t.Fatalf("backup data = %q err=%v", data, err)
	}
	info, err := os.Stat(dest)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("backup permissions = %v err=%v", info, err)
	}
}
