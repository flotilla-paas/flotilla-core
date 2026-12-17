package router

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testManager(t *testing.T, platform bool) *NginxManager {
	t.Helper()
	dir := t.TempDir()
	return &NginxManager{
		deployDir:   filepath.Join(dir, "deploy"),
		confDir:     filepath.Join(dir, "conf"),
		publicSfx:   "example.com",
		internalSfx: "vm.internal",
		platform:    platform,
	}
}

func TestRenderVhostGenericUsesPublicHostname(t *testing.T) {
	n := testManager(t, false)
	out := n.renderVhost("svc_1", []string{"app-demo.example.com"}, []string{"10.0.0.2:8080"})
	for _, want := range []string{
		"upstream flotilla_svc_1",
		"server 10.0.0.2:8080",
		"server_name app-demo.example.com;",
		"proxy_set_header Host $host;",
		"proxy_set_header X-Forwarded-Proto $scheme;",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("vhost missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "vm.internal") || strings.Contains(out, "$http_x_original_host") {
		t.Fatalf("generic vhost leaked platform adapter:\n%s", out)
	}
}

func TestRenderVhostPlatformAdapterUsesInternalHostname(t *testing.T) {
	n := testManager(t, true)
	out := n.renderVhost("svc_1", []string{"app-demo.example.com"}, []string{"10.0.0.2:8080"})
	for _, want := range []string{
		"server_name app-demo.vm.internal;",
		"proxy_set_header Host $http_x_original_host;",
		"proxy_set_header X-Forwarded-Proto $http_x_forwarded_proto;",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("platform vhost missing %q:\n%s", want, out)
		}
	}
}

func writeFakeCommands(t *testing.T, dir string) {
	t.Helper()
	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatalf("mkdir bin: %v", err)
	}
	nginx := `#!/bin/sh
if [ "$1" = "-t" ]; then
  if [ "$2" = "-c" ] && [ -n "${FAIL_NGINX_TEST:-}" ]; then
    echo "candidate failed" >&2
    exit 1
  fi
  exit 0
fi
if [ "$1" = "-s" ]; then
  if [ -n "${FAIL_RELOAD:-}" ]; then
    exit 1
  fi
  exit 0
fi
exit 0
`
	systemctl := `#!/bin/sh
if [ -n "${FAIL_RELOAD:-}" ]; then
  exit 1
fi
exit 0
`
	if err := os.WriteFile(filepath.Join(bin, "nginx"), []byte(nginx), 0o755); err != nil {
		t.Fatalf("write nginx: %v", err)
	}
	if err := os.WriteFile(filepath.Join(bin, "systemctl"), []byte(systemctl), 0o755); err != nil {
		t.Fatalf("write systemctl: %v", err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
}

func TestUpdateServiceValidatesBeforeReplacing(t *testing.T) {
	dir := t.TempDir()
	writeFakeCommands(t, dir)
	n, err := NewNginxManager(filepath.Join(dir, "deploy"), filepath.Join(dir, "conf"), "example.com", "vm.internal", false)
	if err != nil {
		t.Fatalf("new nginx manager: %v", err)
	}
	if err := n.UpdateService("svc_1", []string{"app.example.com"}, []string{"10.0.0.2:8080"}); err != nil {
		t.Fatalf("initial update: %v", err)
	}
	vhost := filepath.Join(dir, "deploy", "flotilla-svc-svc_1.conf")
	before, err := os.ReadFile(vhost)
	if err != nil {
		t.Fatalf("read vhost: %v", err)
	}
	t.Setenv("FAIL_NGINX_TEST", "1")
	if err := n.UpdateService("svc_1", []string{"app.example.com"}, []string{"10.0.0.3:8080"}); err == nil {
		t.Fatal("expected candidate validation failure")
	}
	after, err := os.ReadFile(vhost)
	if err != nil {
		t.Fatalf("read vhost after failure: %v", err)
	}
	if string(after) != string(before) {
		t.Fatalf("vhost changed after validation failure")
	}
}

func TestUpdateServiceRestoresPreviousOnReloadFailure(t *testing.T) {
	dir := t.TempDir()
	writeFakeCommands(t, dir)
	n, err := NewNginxManager(filepath.Join(dir, "deploy"), filepath.Join(dir, "conf"), "example.com", "vm.internal", false)
	if err != nil {
		t.Fatalf("new nginx manager: %v", err)
	}
	if err := n.UpdateService("svc_1", []string{"app.example.com"}, []string{"10.0.0.2:8080"}); err != nil {
		t.Fatalf("initial update: %v", err)
	}
	vhost := filepath.Join(dir, "deploy", "flotilla-svc-svc_1.conf")
	before, err := os.ReadFile(vhost)
	if err != nil {
		t.Fatalf("read vhost: %v", err)
	}
	t.Setenv("FAIL_RELOAD", "1")
	if err := n.UpdateService("svc_1", []string{"app.example.com"}, []string{"10.0.0.3:8080"}); err == nil {
		t.Fatal("expected reload failure")
	}
	after, err := os.ReadFile(vhost)
	if err != nil {
		t.Fatalf("read vhost after reload failure: %v", err)
	}
	if string(after) != string(before) {
		t.Fatalf("vhost not restored after reload failure")
	}
}

func TestRemoveServiceRemovesVhost(t *testing.T) {
	dir := t.TempDir()
	writeFakeCommands(t, dir)
	n, err := NewNginxManager(filepath.Join(dir, "deploy"), filepath.Join(dir, "conf"), "example.com", "vm.internal", false)
	if err != nil {
		t.Fatalf("new nginx manager: %v", err)
	}
	if err := n.UpdateService("svc_1", []string{"app.example.com"}, []string{"10.0.0.2:8080"}); err != nil {
		t.Fatalf("update: %v", err)
	}
	if err := n.RemoveService("svc_1"); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "deploy", "flotilla-svc-svc_1.conf")); !os.IsNotExist(err) {
		t.Fatalf("vhost file still exists: %v", err)
	}
	if err := n.RemoveService("svc_1"); err != nil {
		t.Fatalf("idempotent remove: %v", err)
	}
}
