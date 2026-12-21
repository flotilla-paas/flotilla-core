package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestNodeCommandsAndServicePlacementFlag(t *testing.T) {
	var mu sync.Mutex
	var serviceBody map[string]any
	var drained any
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer flt_nodes" {
			t.Errorf("auth = %q", r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/nodes":
			writeBody(t, w, `{"nodes":[{"id":"node_local","name":"control-plane","status":"online","draining":false,"is_local":true,"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"},{"id":"nod_1","name":"worker","status":"online","draining":false,"is_local":false,"address":"10.0.0.5","proxy_port":18080,"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}],"limit":50}`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/nodes/nod_1":
			writeBody(t, w, `{"id":"nod_1","name":"worker","status":"online","draining":false,"is_local":false,"address":"10.0.0.5","proxy_port":18080,"connection_hint":"root@10.0.0.5","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}`)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/nodes/enroll-keys":
			w.WriteHeader(http.StatusCreated)
			writeBody(t, w, `{"command":"flotilla-agent enroll fne_test","expires_at":"2026-01-01T01:00:00Z"}`)
		case r.Method == http.MethodPatch && r.URL.Path == "/api/v1/nodes/nod_1":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode patch: %v", err)
			}
			mu.Lock()
			drained = body["draining"]
			mu.Unlock()
			writeBody(t, w, `{"id":"nod_1","name":"worker","status":"online","draining":true,"is_local":false}`)
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/nodes/nod_1":
			writeBody(t, w, `{"status":"deleted"}`)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/environments/env_1/services":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode service: %v", err)
			}
			mu.Lock()
			serviceBody = body
			mu.Unlock()
			w.WriteHeader(http.StatusCreated)
			writeBody(t, w, `{"id":"svc_1","project_id":"prj_1","environment_id":"env_1","name":"web","slug":"web","type":"web","source":"image","image":"nginx","container_port":80,"health_path":"/","replicas":1,"node_id":"nod_1","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	caPath := writeServerCA(t, srv)
	base := []string{"--api-url", srv.URL, "--token", "flt_nodes", "--ca-file", caPath}

	code, stdout, stderr := runCLI(t, append([]string{"nodes", "list"}, base...), "")
	if code != 0 || !strings.Contains(stdout, "nod_1") || !strings.Contains(stdout, "worker") {
		t.Fatalf("nodes list code=%d out=%q err=%q", code, stdout, stderr)
	}
	code, stdout, stderr = runCLI(t, append([]string{"nodes", "enroll-key"}, base...), "")
	if code != 0 || !strings.Contains(stdout, "flotilla-agent enroll fne_test") {
		t.Fatalf("enroll-key code=%d out=%q err=%q", code, stdout, stderr)
	}
	code, _, stderr = runCLI(t, append([]string{"nodes", "drain", "nod_1"}, base...), "")
	if code != 0 {
		t.Fatalf("drain code=%d err=%q", code, stderr)
	}
	mu.Lock()
	gotDrain := drained
	mu.Unlock()
	if gotDrain != true {
		t.Fatalf("draining = %#v", gotDrain)
	}
	code, _, stderr = runCLI(t, append([]string{"nodes", "hint", "nod_1", "root@10.0.0.5"}, base...), "")
	if code != 0 {
		t.Fatalf("hint code=%d err=%q", code, stderr)
	}
	code, _, stderr = runCLI(t, append([]string{"nodes", "remove", "nod_1"}, base...), "")
	if code != 0 {
		t.Fatalf("remove code=%d err=%q", code, stderr)
	}
	code, _, stderr = runCLI(t, append([]string{"services", "create", "env_1", "web", "--image", "nginx", "--node", "nod_1"}, base...), "")
	if code != 0 {
		t.Fatalf("service create code=%d err=%q", code, stderr)
	}
	mu.Lock()
	gotNode := serviceBody["node_id"]
	mu.Unlock()
	if gotNode != "nod_1" {
		t.Fatalf("service body node_id = %#v", gotNode)
	}
}

func TestNodesSSHParsesPortAndRejectsUnsafeHint(t *testing.T) {
	var gotArgs string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "nod_bad") {
			writeBody(t, w, `{"id":"nod_bad","name":"bad","status":"online","draining":false,"is_local":false,"connection_hint":"-oProxyCommand=evil@host","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}`)
			return
		}
		writeBody(t, w, `{"id":"nod_1","name":"worker","status":"online","draining":false,"is_local":false,"connection_hint":"root@10.0.0.5:2222","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}`)
	}))
	defer srv.Close()
	caPath := writeServerCA(t, srv)
	binDir := t.TempDir()
	fakeSSH := filepath.Join(binDir, "ssh")
	if err := os.WriteFile(fakeSSH, []byte("#!/bin/sh\nprintf '%s' \"$*\" > \"$SSH_LOG\"\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("write fake ssh: %v", err)
	}
	logPath := filepath.Join(t.TempDir(), "ssh.log")
	t.Setenv("PATH", binDir+":"+os.Getenv("PATH"))
	t.Setenv("SSH_LOG", logPath)
	base := []string{"--api-url", srv.URL, "--token", "flt_nodes", "--ca-file", caPath}
	code, _, stderr := runCLI(t, append([]string{"nodes", "ssh", "nod_1", "echo", "hi"}, base...), "")
	if code != 0 {
		t.Fatalf("ssh exit=%d stderr=%q", code, stderr)
	}
	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read ssh log: %v", err)
	}
	gotArgs = string(raw)
	if gotArgs != "-p 2222 root@10.0.0.5 echo hi" {
		t.Fatalf("ssh args = %q", gotArgs)
	}
	code, _, stderr = runCLI(t, append([]string{"nodes", "ssh", "nod_bad"}, base...), "")
	if code == 0 || !strings.Contains(stderr, "unsafe connection hint") {
		t.Fatalf("unsafe hint code=%d stderr=%q", code, stderr)
	}
}
