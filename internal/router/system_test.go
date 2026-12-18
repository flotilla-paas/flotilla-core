package router

import (
	"os"
	"strings"
	"testing"
)

func TestRenderSystemVhostsAuthGateAndAPI(t *testing.T) {
	n := testManager(t, false)
	out := n.RenderSystemVhosts("example.com", "127.0.0.1:8099", "127.0.0.1:8098")
	for _, want := range []string{
		"server_name api.example.com;",
		"server_name console.example.com;",
		"upstream flotilla_system_api",
		"server 127.0.0.1:8099",
		"upstream flotilla_system_console",
		"server 127.0.0.1:8098",
		"location = /login",
		"location = /auth/console/complete",
		"location = /auth/console/verify",
		"auth_request /_flotilla_console_auth;",
		"proxy_pass http://flotilla_system_api/auth/console/verify;",
		"proxy_pass http://flotilla_system_console;",
		"return 444;",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("system vhost missing %q:\n%s", want, out)
		}
	}
}

func TestRenderSystemVhostsTLSRedirectAndChallenge(t *testing.T) {
	n := testManager(t, false)
	n.SetChallengeDir("/var/lib/flotilla/deploy/acme-challenges")
	n.SetCertificate("api.example.com", "/certs/api.example.com/fullchain.pem", "/certs/api.example.com/privkey.pem")
	n.SetCertificate("console.example.com", "/certs/console.example.com/fullchain.pem", "/certs/console.example.com/privkey.pem")
	out := n.RenderSystemVhosts("example.com", "127.0.0.1:8099", "127.0.0.1:8098")
	for _, want := range []string{
		"listen 443 ssl;",
		"ssl_certificate /certs/api.example.com/fullchain.pem;",
		"ssl_certificate_key /certs/console.example.com/privkey.pem;",
		"return 301 https://$host$request_uri;",
		"location ^~ /.well-known/acme-challenge/ {",
		"root /var/lib/flotilla/deploy/acme-challenges;",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("system TLS vhost missing %q:\n%s", want, out)
		}
	}
}

func TestRenderVhostTLSRedirectAndChallenge(t *testing.T) {
	n := testManager(t, false)
	n.SetChallengeDir("/var/lib/flotilla/deploy/acme-challenges")
	n.SetCertificate("app.example.com", "/certs/app.example.com/fullchain.pem", "/certs/app.example.com/privkey.pem")
	out := n.renderVhost("svc_1", []string{"app.example.com"}, []string{"10.0.0.2:8080"})
	for _, want := range []string{
		"listen 443 ssl;",
		"ssl_certificate /certs/app.example.com/fullchain.pem;",
		"ssl_certificate_key /certs/app.example.com/privkey.pem;",
		"return 301 https://$host$request_uri;",
		"location ^~ /.well-known/acme-challenge/ {",
		"root /var/lib/flotilla/deploy/acme-challenges;",
		"proxy_pass http://flotilla_svc_1;",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("TLS vhost missing %q:\n%s", want, out)
		}
	}
}

func TestRenderVhostLocalTestTLS(t *testing.T) {
	n := testManager(t, false)
	n.SetLocalTLS("/local/ca.crt", "/local/ca.key")
	local := n.renderVhost("svc_1", []string{"web.production.demo.flotilla.test"}, []string{"10.0.0.2:8080"})
	for _, want := range []string{
		"listen 443 ssl;",
		"ssl_certificate /local/ca.crt;",
		"ssl_certificate_key /local/ca.key;",
		"server_name web.production.demo.flotilla.test;",
	} {
		if !strings.Contains(local, want) {
			t.Fatalf("local TLS vhost missing %q:\n%s", want, local)
		}
	}
	public := n.renderVhost("svc_1", []string{"app.example.com"}, []string{"10.0.0.2:8080"})
	if strings.Contains(public, "ssl_certificate") {
		t.Fatalf("local TLS applied to public hostname:\n%s", public)
	}
}

func TestUpdateSystemRoutesWritesAtomically(t *testing.T) {
	dir := t.TempDir()
	writeFakeCommands(t, dir)
	n, err := NewNginxManager(dir+"/deploy", dir+"/conf", "example.com", "vm.internal", false)
	if err != nil {
		t.Fatalf("new manager: %v", err)
	}
	if err := n.UpdateSystemRoutes("example.com", "127.0.0.1:8099", "127.0.0.1:8098"); err != nil {
		t.Fatalf("update system routes: %v", err)
	}
	data, err := os.ReadFile(dir + "/deploy/flotilla-system.conf")
	if err != nil || !strings.Contains(string(data), "return 444;") {
		t.Fatalf("system config = %q %v", string(data), err)
	}
}
