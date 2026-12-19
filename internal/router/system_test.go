package router

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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
		"proxy_read_timeout 300s;",
		"proxy_send_timeout 300s;",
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

func writeLocalCert(t *testing.T, names ...string) (string, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: names[0]},
		DNSNames:     names,
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create cert: %v", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}
	dir := t.TempDir()
	certFile := filepath.Join(dir, "local.crt")
	keyFile := filepath.Join(dir, "local.key")
	if err := os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatalf("write cert: %v", err)
	}
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		t.Fatalf("write key: %v", err)
	}
	return certFile, keyFile
}

func TestRenderVhostLocalTestTLS(t *testing.T) {
	n := testManager(t, false)
	certFile, keyFile := writeLocalCert(t, "web.production.demo.flotilla.test")
	n.SetLocalTLS(certFile, keyFile)
	local := n.renderVhost("svc_1", []string{"web.production.demo.flotilla.test"}, []string{"10.0.0.2:8080"})
	for _, want := range []string{
		"listen 443 ssl;",
		"ssl_certificate " + certFile + ";",
		"ssl_certificate_key " + keyFile + ";",
		"server_name web.production.demo.flotilla.test;",
	} {
		if !strings.Contains(local, want) {
			t.Fatalf("local TLS vhost missing %q:\n%s", want, local)
		}
	}
	other := n.renderVhost("svc_1", []string{"other.production.demo.flotilla.test"}, []string{"10.0.0.2:8080"})
	if strings.Contains(other, "ssl_certificate") {
		t.Fatalf("local TLS applied to uncovered .test hostname:\n%s", other)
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
