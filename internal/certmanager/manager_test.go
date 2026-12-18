package certmanager

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type fakeClient struct {
	material *Material
	err      error
	calls    int
	hosts    []string
	solverOK bool
}

func (f *fakeClient) Obtain(ctx context.Context, hostname string, solver HTTPChallengeSolver) (*Material, error) {
	f.calls++
	f.hosts = append(f.hosts, hostname)
	if f.err != nil {
		return nil, f.err
	}
	if err := solver.Present(ctx, hostname, "tok123", "tok123.key"); err != nil {
		return nil, err
	}
	f.solverOK = true
	if err := solver.Remove(ctx, hostname, "tok123"); err != nil {
		return nil, err
	}
	return f.material, nil
}

type fakeResolver struct {
	records map[string][]string
	err     error
}

func (r fakeResolver) LookupHost(_ context.Context, host string) ([]string, error) {
	if r.err != nil {
		return nil, r.err
	}
	return r.records[host], nil
}

func certMaterial(t *testing.T, names []string, notAfter time.Time) *Material {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: names[0]},
		DNSNames:     names,
		NotBefore:    notAfter.Add(-90 * 24 * time.Hour),
		NotAfter:     notAfter,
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
	return &Material{
		CertificatePEM: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		PrivateKeyPEM:  pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}),
		NotBefore:      tpl.NotBefore,
		NotAfter:       tpl.NotAfter,
	}
}

func TestHostnameNormalizationAndValidation(t *testing.T) {
	got, err := NormalizeHostname("  App.Example.COM. ")
	if err != nil || got != "app.example.com" {
		t.Fatalf("normalize = %q, %v", got, err)
	}
	for _, bad := range []string{"", "localhost", "bad host", "https://example.com", "*.example.com", "-bad.example.com", "foo..example.com", "127.0.0.1", "example.com/path"} {
		if _, err := NormalizeHostname(bad); err == nil {
			t.Fatalf("expected invalid hostname %q", bad)
		}
	}
}

func TestDNSInstructionsRequireTarget(t *testing.T) {
	if got := DNSInstructions("app.example.com", ""); got != "" {
		t.Fatalf("instructions without target = %q", got)
	}
	got := DNSInstructions("app.example.com", "203.0.113.10")
	if !strings.Contains(got, "A record") || !strings.Contains(got, "203.0.113.10") {
		t.Fatalf("instructions = %q", got)
	}
}

func TestRenewalDueAndBackoff(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if RenewalDue(now.Add(31*24*time.Hour), now, 30*24*time.Hour) {
		t.Fatal("certificate outside renewal window marked due")
	}
	if !RenewalDue(now.Add(29*24*time.Hour), now, 30*24*time.Hour) {
		t.Fatal("certificate inside renewal window not marked due")
	}
	if !RenewalDue(now.Add(-time.Hour), now, 30*24*time.Hour) {
		t.Fatal("expired certificate not marked due")
	}
	base := time.Minute
	max := time.Hour
	if got := Backoff(1, base, max); got != time.Minute {
		t.Fatalf("backoff1 = %s", got)
	}
	if got := Backoff(2, base, max); got != 2*time.Minute {
		t.Fatalf("backoff2 = %s", got)
	}
	if got := Backoff(10, base, max); got != time.Hour {
		t.Fatalf("backoff cap = %s", got)
	}
	if got := NextAttempt(now, 3, base, max); !got.Equal(now.Add(4 * time.Minute)) {
		t.Fatalf("next attempt = %s", got)
	}
}

func TestObtainStoresRestrictiveMaterialAndRejectsWrongNames(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "certs")
	challenge := filepath.Join(t.TempDir(), "challenges")
	m, err := New(Config{Dir: dir, ChallengeDir: challenge, Email: "ops@example.com"})
	if err != nil {
		t.Fatalf("new manager: %v", err)
	}
	if m.directory != DefaultDirectory {
		t.Fatalf("default directory = %q", m.directory)
	}
	info, err := os.Stat(dir)
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("certs dir mode = %v %v", info, err)
	}
	notAfter := time.Now().UTC().Add(90 * 24 * time.Hour).Truncate(time.Second)
	fc := &fakeClient{material: certMaterial(t, []string{"app.example.com"}, notAfter)}
	m.SetClient(fc)
	issued, err := m.Obtain(context.Background(), "App.Example.Com.")
	if err != nil {
		t.Fatalf("obtain: %v", err)
	}
	if fc.calls != 1 || !fc.solverOK || fc.hosts[0] != "app.example.com" {
		t.Fatalf("client = %+v", fc)
	}
	if !issued.NotAfter.Equal(notAfter) {
		t.Fatalf("notAfter = %s", issued.NotAfter)
	}
	for _, path := range []string{issued.CertificatePath, issued.KeyPath} {
		fi, err := os.Stat(path)
		if err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("file %s mode = %v %v", path, fi, err)
		}
	}
	if strings.Contains(issued.CertificatePath, "..") || !strings.HasPrefix(issued.CertificatePath, dir) {
		t.Fatalf("certificate path = %q", issued.CertificatePath)
	}
	loaded, err := m.Load("app.example.com")
	if err != nil || !loaded.NotAfter.Equal(notAfter) {
		t.Fatalf("load = %+v %v", loaded, err)
	}
	m.SetClient(&fakeClient{material: certMaterial(t, []string{"*.example.com"}, notAfter)})
	if _, err := m.Obtain(context.Background(), "app.example.com"); err == nil {
		t.Fatal("wildcard certificate accepted")
	}
	m.SetClient(&fakeClient{material: certMaterial(t, []string{"other.example.com"}, notAfter)})
	if _, err := m.Obtain(context.Background(), "app.example.com"); err == nil {
		t.Fatal("wrong-host certificate accepted")
	}
	mismatched := certMaterial(t, []string{"app.example.com"}, notAfter)
	mismatched.PrivateKeyPEM = certMaterial(t, []string{"app.example.com"}, notAfter).PrivateKeyPEM
	m.SetClient(&fakeClient{material: mismatched})
	if _, err := m.Obtain(context.Background(), "app.example.com"); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("mismatched private key error = %v", err)
	}
	override, err := New(Config{Dir: filepath.Join(t.TempDir(), "certs"), DirectoryURL: StagingDirectory})
	if err != nil {
		t.Fatalf("override manager: %v", err)
	}
	if override.directory != StagingDirectory {
		t.Fatalf("override directory = %q", override.directory)
	}
}

func TestObtainRequiresEmail(t *testing.T) {
	m, err := New(Config{Dir: filepath.Join(t.TempDir(), "certs")})
	if err != nil {
		t.Fatalf("new manager: %v", err)
	}
	m.SetClient(&fakeClient{material: certMaterial(t, []string{"app.example.com"}, time.Now().Add(time.Hour))})
	if _, err := m.Obtain(context.Background(), "app.example.com"); err == nil {
		t.Fatal("obtain without email succeeded")
	}
}

func TestVerifyDNS(t *testing.T) {
	m, err := New(Config{Dir: filepath.Join(t.TempDir(), "certs")})
	if err != nil {
		t.Fatalf("new manager: %v", err)
	}
	m.SetResolver(fakeResolver{records: map[string][]string{"app.example.com": {"203.0.113.10"}}})
	if err := m.VerifyDNS(context.Background(), "app.example.com", "203.0.113.10"); err != nil {
		t.Fatalf("verify dns: %v", err)
	}
	err = m.VerifyDNS(context.Background(), "app.example.com", "203.0.113.11")
	if err == nil || !strings.Contains(err.Error(), "does not point") {
		t.Fatalf("mismatch error = %v", err)
	}
	if err := m.VerifyDNS(context.Background(), "app.example.com", ""); err == nil {
		t.Fatal("verify without target succeeded")
	}
	m.SetResolver(fakeResolver{err: errors.New("nxdomain")})
	if err := m.VerifyDNS(context.Background(), "app.example.com", "203.0.113.10"); err == nil {
		t.Fatal("resolver error ignored")
	}
}

type serialClient struct {
	material *Material
	active   atomic.Int32
	max      atomic.Int32
}

func (c *serialClient) Obtain(_ context.Context, _ string, _ HTTPChallengeSolver) (*Material, error) {
	current := c.active.Add(1)
	for {
		prev := c.max.Load()
		if current <= prev || c.max.CompareAndSwap(prev, current) {
			break
		}
	}
	time.Sleep(20 * time.Millisecond)
	c.active.Add(-1)
	return c.material, nil
}

func TestObtainSerializesConcurrentIssuance(t *testing.T) {
	m, err := New(Config{Dir: filepath.Join(t.TempDir(), "certs"), ChallengeDir: filepath.Join(t.TempDir(), "challenges"), Email: "ops@example.com"})
	if err != nil {
		t.Fatalf("new manager: %v", err)
	}
	client := &serialClient{material: certMaterial(t, []string{"app.example.com"}, time.Now().Add(90*24*time.Hour))}
	m.SetClient(client)
	done := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() {
			_, err := m.Obtain(context.Background(), "app.example.com")
			done <- err
		}()
	}
	for i := 0; i < 2; i++ {
		if err := <-done; err != nil {
			t.Fatalf("concurrent obtain: %v", err)
		}
	}
	if client.max.Load() != 1 {
		t.Fatalf("concurrent client calls = %d, want 1", client.max.Load())
	}
}

func TestRemoveDeletesStoredCertificateMaterial(t *testing.T) {
	m, err := New(Config{Dir: filepath.Join(t.TempDir(), "certs"), ChallengeDir: filepath.Join(t.TempDir(), "challenges"), Email: "ops@example.com"})
	if err != nil {
		t.Fatalf("new manager: %v", err)
	}
	m.SetClient(&fakeClient{material: certMaterial(t, []string{"app.example.com"}, time.Now().Add(90*24*time.Hour))})
	issued, err := m.Obtain(context.Background(), "app.example.com")
	if err != nil {
		t.Fatalf("obtain: %v", err)
	}
	if err := m.Remove("App.Example.Com."); err != nil {
		t.Fatalf("remove: %v", err)
	}
	for _, path := range []string{issued.CertificatePath, issued.KeyPath} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("file %s still exists: %v", path, err)
		}
	}
	if _, err := m.Load("app.example.com"); err == nil {
		t.Fatal("removed certificate still loads")
	}
	if err := m.Remove("app.example.com"); err != nil {
		t.Fatalf("idempotent remove: %v", err)
	}
}
