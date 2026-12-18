package reconciler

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
	"testing"
	"time"

	"github.com/flotilla-paas/flotilla-core/internal/certmanager"
	"github.com/flotilla-paas/flotilla-core/internal/router"
	"github.com/flotilla-paas/flotilla-core/internal/store"
)

type testACME struct {
	material *certmanager.Material
	err      error
	calls    int
}

func (f *testACME) Obtain(_ context.Context, _ string, _ certmanager.HTTPChallengeSolver) (*certmanager.Material, error) {
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	return f.material, nil
}

type testDNS struct {
	records map[string][]string
}

func (r testDNS) LookupHost(_ context.Context, host string) ([]string, error) {
	if vals, ok := r.records[host]; ok {
		return vals, nil
	}
	return nil, errors.New("not found")
}

func testCertificate(t *testing.T, host string, notAfter time.Time) *certmanager.Material {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: host},
		DNSNames:     []string{host},
		NotBefore:    notAfter.Add(-90 * 24 * time.Hour),
		NotAfter:     notAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create cert: %v", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}
	return &certmanager.Material{
		CertificatePEM: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		PrivateKeyPEM:  pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}),
		NotBefore:      tpl.NotBefore,
		NotAfter:       tpl.NotAfter,
	}
}

func createWebService(t *testing.T, ctrl *Controller, projectName, serviceName string) *store.Service {
	t.Helper()
	ctx := context.Background()
	p, err := ctrl.CreateProject(ctx, projectName)
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	envs, err := ctrl.Store().ListEnvironments(ctx, p.ID)
	if err != nil {
		t.Fatalf("list envs: %v", err)
	}
	sv, err := ctrl.CreateService(ctx, CreateServiceInput{
		ProjectID:     p.ID,
		EnvironmentID: envs[0].ID,
		Name:          serviceName,
		Type:          store.TypeWeb,
		Source:        store.SourceImage,
		Image:         "busybox:latest",
	})
	if err != nil {
		t.Fatalf("create service: %v", err)
	}
	return sv
}

func TestManagedHostnameGenerationStableAndActive(t *testing.T) {
	ctx := context.Background()
	ctrl, _ := newTestController(t)
	ctrl.SetPublicSuffix("example.com")
	ctrl.SetPublicAddress("203.0.113.10")
	sv := createWebService(t, ctrl, "Demo", "Web")
	first, err := ctrl.EnsureDomain(ctx, sv)
	if err != nil {
		t.Fatalf("ensure domain: %v", err)
	}
	if first.Hostname != "web.production.demo.example.com" {
		t.Fatalf("managed hostname = %q", first.Hostname)
	}
	if !first.Managed || first.Type != store.DomainManaged || first.Status != store.DomainActive {
		t.Fatalf("managed domain = %+v", first)
	}
	if first.DNSVerificationTarget != "203.0.113.10" || !strings.Contains(first.DNSInstructions, "203.0.113.10") {
		t.Fatalf("managed domain dns fields = %+v", first)
	}
	second, err := ctrl.EnsureDomain(ctx, sv)
	if err != nil {
		t.Fatalf("ensure domain again: %v", err)
	}
	if second.ID != first.ID || second.Hostname != first.Hostname {
		t.Fatalf("managed hostname not stable: %+v %+v", first, second)
	}
	if got := ManagedHostname("api", "staging", "shop", "example.com"); got != "api.staging.shop.example.com" {
		t.Fatalf("hostname helper = %q", got)
	}
}

func TestCustomDomainNormalizationUniquenessAndDeletion(t *testing.T) {
	ctx := context.Background()
	ctrl, _ := newTestController(t)
	ctrl.SetPublicSuffix("example.com")
	ctrl.SetPublicAddress("203.0.113.10")
	first := createWebService(t, ctrl, "Shop", "Web")
	second := createWebService(t, ctrl, "Blog", "Site")
	domain, err := ctrl.AddDomain(ctx, first.ID, "  App.Example.COM. ")
	if err != nil {
		t.Fatalf("add domain: %v", err)
	}
	if domain.Hostname != "app.example.com" || domain.Managed || domain.Type != store.DomainCustom {
		t.Fatalf("normalized domain = %+v", domain)
	}
	if domain.Status != store.DomainPending || !strings.Contains(domain.DNSInstructions, "203.0.113.10") || domain.DNSVerificationTarget != "203.0.113.10" {
		t.Fatalf("dns fields = %+v", domain)
	}
	if _, err := ctrl.AddDomain(ctx, second.ID, "APP.EXAMPLE.COM"); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("duplicate across services error = %v", err)
	}
	if _, err := ctrl.AddDomain(ctx, second.ID, "bad host"); !errors.Is(err, ErrValidation) {
		t.Fatalf("malformed host error = %v", err)
	}
	managed, err := ctrl.EnsureDomain(ctx, first)
	if err != nil {
		t.Fatalf("ensure managed: %v", err)
	}
	if err := ctrl.DeleteDomain(ctx, first.ID, managed.ID); !errors.Is(err, ErrValidation) {
		t.Fatalf("delete managed error = %v", err)
	}
	if err := ctrl.DeleteDomain(ctx, first.ID, store.DomainID(domain.Hostname)); err != nil {
		t.Fatalf("delete custom: %v", err)
	}
	domains, err := ctrl.ListDomains(ctx, first.ID)
	if err != nil || len(domains) != 1 || domains[0].ID != managed.ID {
		t.Fatalf("domains after delete = %+v %v", domains, err)
	}
}

func TestCertificateIssuanceRenewalAndBackoff(t *testing.T) {
	ctx := context.Background()
	ctrl, _ := newTestController(t)
	ctrl.SetPublicSuffix("example.com")
	ctrl.SetPublicAddress("203.0.113.10")
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	notAfter := now.Add(90 * 24 * time.Hour).Truncate(time.Second)
	mgr, err := certmanager.New(certmanager.Config{
		Dir:          filepath.Join(t.TempDir(), "certs"),
		ChallengeDir: filepath.Join(t.TempDir(), "challenges"),
		Email:        "ops@example.com",
		Now:          func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("new cert manager: %v", err)
	}
	mgr.SetResolver(testDNS{records: map[string][]string{"app.example.com": {"203.0.113.10"}}})
	fake := &testACME{material: testCertificate(t, "app.example.com", notAfter)}
	mgr.SetClient(fake)
	ctrl.SetCertManager(mgr)
	sv := createWebService(t, ctrl, "Shop", "Web")
	domain, err := ctrl.AddDomain(ctx, sv.ID, "app.example.com")
	if err != nil {
		t.Fatalf("add domain: %v", err)
	}
	ctrl.RenewCertificates(ctx)
	got, err := ctrl.Store().GetDomain(ctx, domain.ID)
	if err != nil {
		t.Fatalf("get domain: %v", err)
	}
	if got.CertificateStatus != store.CertificateActive || got.CertificateExpiresAt == nil || !got.CertificateExpiresAt.Equal(notAfter) || got.CertificateError != "" {
		t.Fatalf("issued domain = %+v", got)
	}
	if got.Status != store.DomainVerified || fake.calls != 1 {
		t.Fatalf("issued status/calls = %s/%d", got.Status, fake.calls)
	}
	certPath, keyPath := mgr.CertificateFiles("app.example.com")
	for _, path := range []string{certPath, keyPath} {
		fi, err := os.Stat(path)
		if err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("cert file %s mode = %v %v", path, fi, err)
		}
	}
	ctrl.RenewCertificates(ctx)
	if fake.calls != 1 {
		t.Fatalf("renewed before window: calls=%d", fake.calls)
	}
	now = notAfter.Add(-20 * 24 * time.Hour)
	fake.err = errors.New("acme unavailable")
	ctrl.RenewCertificates(ctx)
	got, err = ctrl.Store().GetDomain(ctx, domain.ID)
	if err != nil {
		t.Fatalf("get failed renewal domain: %v", err)
	}
	if got.CertificateStatus != store.CertificateError || !strings.Contains(got.CertificateError, "acme unavailable") || got.CertificateAttempts != 1 || got.CertificateNextAttempt == nil {
		t.Fatalf("failed renewal domain = %+v", got)
	}
	if got.Status != store.DomainVerified {
		t.Fatalf("renewal failure changed domain status = %s", got.Status)
	}
	if got.CertificateExpiresAt == nil || !got.CertificateExpiresAt.Equal(notAfter) {
		t.Fatalf("renewal failure lost existing expiry: %+v", got)
	}
	calls := fake.calls
	ctrl.RenewCertificates(ctx)
	if fake.calls != calls {
		t.Fatalf("retried before backoff: calls=%d want=%d", fake.calls, calls)
	}
	now = got.CertificateNextAttempt.Add(time.Second)
	ctrl.RenewCertificates(ctx)
	got, err = ctrl.Store().GetDomain(ctx, domain.ID)
	if err != nil {
		t.Fatalf("get second failure: %v", err)
	}
	if fake.calls != calls+1 || got.CertificateAttempts != 2 {
		t.Fatalf("second failure calls/attempts = %d/%d", fake.calls, got.CertificateAttempts)
	}
}

func TestCertificateIssuanceRequiresMatchingDNS(t *testing.T) {
	ctx := context.Background()
	ctrl, _ := newTestController(t)
	ctrl.SetPublicSuffix("example.com")
	ctrl.SetPublicAddress("203.0.113.10")
	mgr, err := certmanager.New(certmanager.Config{
		Dir:          filepath.Join(t.TempDir(), "certs"),
		ChallengeDir: filepath.Join(t.TempDir(), "challenges"),
		Email:        "ops@example.com",
	})
	if err != nil {
		t.Fatalf("new cert manager: %v", err)
	}
	mgr.SetResolver(testDNS{records: map[string][]string{"app.example.com": {"198.51.100.9"}}})
	fake := &testACME{material: testCertificate(t, "app.example.com", time.Now().Add(90*24*time.Hour))}
	mgr.SetClient(fake)
	ctrl.SetCertManager(mgr)
	sv := createWebService(t, ctrl, "Shop", "Web")
	domain, err := ctrl.AddDomain(ctx, sv.ID, "app.example.com")
	if err != nil {
		t.Fatalf("add domain: %v", err)
	}
	ctrl.RenewCertificates(ctx)
	got, err := ctrl.Store().GetDomain(ctx, domain.ID)
	if err != nil {
		t.Fatalf("get domain: %v", err)
	}
	if fake.calls != 0 || got.CertificateStatus != store.CertificateError || !strings.Contains(got.CertificateError, "does not point") {
		t.Fatalf("dns mismatch domain = %+v calls=%d", got, fake.calls)
	}
}

func TestLocalTestHostnamesSkipACME(t *testing.T) {
	ctx := context.Background()
	ctrl, _ := newTestController(t)
	ctrl.SetPublicSuffix("flotilla.test")
	ctrl.SetPublicAddress("203.0.113.10")
	ctrl.SetLocalTest(true)
	sv := createWebService(t, ctrl, "Demo", "Web")
	managed, err := ctrl.EnsureDomain(ctx, sv)
	if err != nil {
		t.Fatalf("ensure domain: %v", err)
	}
	if managed.Hostname != "web.production.demo.flotilla.test" {
		t.Fatalf("local hostname = %q", managed.Hostname)
	}
	mgr, err := certmanager.New(certmanager.Config{
		Dir:          filepath.Join(t.TempDir(), "certs"),
		ChallengeDir: filepath.Join(t.TempDir(), "challenges"),
		Email:        "ops@example.com",
	})
	if err != nil {
		t.Fatalf("new cert manager: %v", err)
	}
	fake := &testACME{material: testCertificate(t, managed.Hostname, time.Now().Add(90*24*time.Hour))}
	mgr.SetClient(fake)
	ctrl.SetCertManager(mgr)
	ctrl.RenewCertificates(ctx)
	if fake.calls != 0 {
		t.Fatalf("ACME called for .test host: %d", fake.calls)
	}
}

func TestDatabaseServiceGetsManagedHostnameAndCustomDomain(t *testing.T) {
	ctx := context.Background()
	ctrl, _ := newTestController(t)
	ctrl.SetPublicSuffix("example.com")
	ctrl.SetPublicAddress("203.0.113.10")
	p, err := ctrl.CreateProject(ctx, "Data")
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	envs, err := ctrl.Store().ListEnvironments(ctx, p.ID)
	if err != nil {
		t.Fatalf("list envs: %v", err)
	}
	sv, err := ctrl.CreateService(ctx, CreateServiceInput{
		ProjectID:     p.ID,
		EnvironmentID: envs[0].ID,
		Name:          "Cache",
		Type:          store.TypeDatabase,
		Source:        store.SourceImage,
		Image:         "redis:7",
		Engine:        store.EngineRedis,
	})
	if err != nil {
		t.Fatalf("create database service: %v", err)
	}
	domains, err := ctrl.ListDomains(ctx, sv.ID)
	if err != nil || len(domains) != 1 {
		t.Fatalf("database domains = %+v %v", domains, err)
	}
	if domains[0].Hostname != "cache.production.data.example.com" || !domains[0].Managed || domains[0].Status != store.DomainActive {
		t.Fatalf("database managed domain = %+v", domains[0])
	}
	custom, err := ctrl.AddDomain(ctx, sv.ID, "cache.example.org")
	if err != nil || custom.Hostname != "cache.example.org" {
		t.Fatalf("database custom domain = %+v %v", custom, err)
	}
}

func TestReservedSystemRouteUsesPublicDomain(t *testing.T) {
	ctx := context.Background()
	ctrl, _ := newTestController(t)
	ctrl.SetPublicSuffix("example.com")
	ctrl.SetPublicDomain("public.test")
	ctrl.SetPublicAddress("203.0.113.10")
	sv := createWebService(t, ctrl, "Shop", "Web")
	if _, err := ctrl.AddDomain(ctx, sv.ID, "api.public.test"); !errors.Is(err, ErrValidation) {
		t.Fatalf("reserved system route error = %v", err)
	}
	if _, err := ctrl.AddDomain(ctx, sv.ID, "api.example.com"); err != nil {
		t.Fatalf("non-system api host rejected: %v", err)
	}
}

func TestVerifyDomainReconcilesServiceAfterCertificate(t *testing.T) {
	ctx := context.Background()
	ctrl, be := newTestController(t)
	ctrl.SetPublicSuffix("example.com")
	ctrl.SetPublicAddress("203.0.113.10")
	mgr, err := certmanager.New(certmanager.Config{
		Dir:          filepath.Join(t.TempDir(), "certs"),
		ChallengeDir: filepath.Join(t.TempDir(), "challenges"),
		Email:        "ops@example.com",
	})
	if err != nil {
		t.Fatalf("new cert manager: %v", err)
	}
	mgr.SetResolver(testDNS{records: map[string][]string{"app.example.com": {"203.0.113.10"}}})
	fake := &testACME{material: testCertificate(t, "app.example.com", time.Now().Add(90*24*time.Hour))}
	mgr.SetClient(fake)
	ctrl.SetCertManager(mgr)
	sv := createWebService(t, ctrl, "Shop", "Web")
	if _, err := ctrl.Deploy(ctx, sv.ID); err != nil {
		t.Fatalf("deploy: %v", err)
	}
	domain, err := ctrl.AddDomain(ctx, sv.ID, "app.example.com")
	if err != nil {
		t.Fatalf("add domain: %v", err)
	}
	before := be.reconcileCalls
	updated, err := ctrl.VerifyDomain(ctx, sv.ID, domain.ID)
	if err != nil {
		t.Fatalf("verify domain: %v", err)
	}
	if updated.CertificateStatus != store.CertificateActive || fake.calls != 1 {
		t.Fatalf("verified domain = %+v calls=%d", updated, fake.calls)
	}
	if be.reconcileCalls <= before {
		t.Fatalf("verify did not re-render service: calls before=%d after=%d", before, be.reconcileCalls)
	}
}

func TestLocalTestCertificateReportsStatusAndExpiry(t *testing.T) {
	ctx := context.Background()
	ctrl, _ := newTestController(t)
	ctrl.SetPublicSuffix("flotilla.test")
	ctrl.SetLocalTest(true)
	notAfter := time.Now().Add(60 * 24 * time.Hour).UTC().Truncate(time.Second)
	mat := testCertificate(t, "web.production.demo.flotilla.test", notAfter)
	dir := t.TempDir()
	certFile := filepath.Join(dir, "local.crt")
	keyFile := filepath.Join(dir, "local.key")
	if err := os.WriteFile(certFile, mat.CertificatePEM, 0o600); err != nil {
		t.Fatalf("write cert: %v", err)
	}
	if err := os.WriteFile(keyFile, mat.PrivateKeyPEM, 0o600); err != nil {
		t.Fatalf("write key: %v", err)
	}
	ctrl.SetLocalTLS(certFile, keyFile)
	mgr, err := certmanager.New(certmanager.Config{
		Dir:          filepath.Join(t.TempDir(), "certs"),
		ChallengeDir: filepath.Join(t.TempDir(), "challenges"),
		Email:        "ops@example.com",
	})
	if err != nil {
		t.Fatalf("new cert manager: %v", err)
	}
	fake := &testACME{material: mat}
	mgr.SetClient(fake)
	ctrl.SetCertManager(mgr)
	sv := createWebService(t, ctrl, "Demo", "Web")
	domains, err := ctrl.ListDomains(ctx, sv.ID)
	if err != nil || len(domains) != 1 {
		t.Fatalf("managed local domain = %+v %v", domains, err)
	}
	ctrl.RenewCertificates(ctx)
	got, err := ctrl.Store().GetDomain(ctx, domains[0].ID)
	if err != nil {
		t.Fatalf("get local domain: %v", err)
	}
	if fake.calls != 0 {
		t.Fatalf("ACME called for local .test domain: %d", fake.calls)
	}
	if got.CertificateStatus != store.CertificateActive || got.CertificateExpiresAt == nil || !got.CertificateExpiresAt.Equal(notAfter) {
		t.Fatalf("local certificate status = %+v", got)
	}
}

func TestDeleteDomainRemovesCertificateMaterial(t *testing.T) {
	ctx := context.Background()
	ctrl, _ := newTestController(t)
	ctrl.SetPublicSuffix("example.com")
	ctrl.SetPublicAddress("203.0.113.10")
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	notAfter := now.Add(90 * 24 * time.Hour).Truncate(time.Second)
	mgr, err := certmanager.New(certmanager.Config{
		Dir:          filepath.Join(t.TempDir(), "certs"),
		ChallengeDir: filepath.Join(t.TempDir(), "challenges"),
		Email:        "ops@example.com",
		Now:          func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("new cert manager: %v", err)
	}
	mgr.SetResolver(testDNS{records: map[string][]string{"app.example.com": {"203.0.113.10"}}})
	mgr.SetClient(&testACME{material: testCertificate(t, "app.example.com", notAfter)})
	ctrl.SetCertManager(mgr)
	first := createWebService(t, ctrl, "Shop", "Web")
	second := createWebService(t, ctrl, "Blog", "Site")
	domain, err := ctrl.AddDomain(ctx, first.ID, "app.example.com")
	if err != nil {
		t.Fatalf("add domain: %v", err)
	}
	ctrl.RenewCertificates(ctx)
	certPath, keyPath := mgr.CertificateFiles(domain.Hostname)
	if err := ctrl.DeleteDomain(ctx, first.ID, domain.ID); err != nil {
		t.Fatalf("delete domain: %v", err)
	}
	for _, path := range []string{certPath, keyPath} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("certificate file %s still exists: %v", path, err)
		}
	}
	mgr.SetResolver(testDNS{records: map[string][]string{"app.example.com": {"198.51.100.9"}}})
	readded, err := ctrl.AddDomain(ctx, second.ID, "app.example.com")
	if err != nil {
		t.Fatalf("readd domain: %v", err)
	}
	ctrl.RenewCertificates(ctx)
	got, err := ctrl.Store().GetDomain(ctx, readded.ID)
	if err != nil {
		t.Fatalf("get readded domain: %v", err)
	}
	if got.CertificateStatus != store.CertificateError || got.Status == store.DomainVerified {
		t.Fatalf("readded domain trusted stale certificate: %+v", got)
	}
}

func TestPendingDomainDoesNotTrustExistingCertificateWithoutDNS(t *testing.T) {
	ctx := context.Background()
	ctrl, _ := newTestController(t)
	ctrl.SetPublicSuffix("example.com")
	ctrl.SetPublicAddress("203.0.113.10")
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	notAfter := now.Add(90 * 24 * time.Hour).Truncate(time.Second)
	mgr, err := certmanager.New(certmanager.Config{
		Dir:          filepath.Join(t.TempDir(), "certs"),
		ChallengeDir: filepath.Join(t.TempDir(), "challenges"),
		Email:        "ops@example.com",
		Now:          func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("new cert manager: %v", err)
	}
	mgr.SetResolver(testDNS{records: map[string][]string{"app.example.com": {"203.0.113.10"}}})
	fake := &testACME{material: testCertificate(t, "app.example.com", notAfter)}
	mgr.SetClient(fake)
	if _, err := mgr.Obtain(ctx, "app.example.com"); err != nil {
		t.Fatalf("seed certificate: %v", err)
	}
	mgr.SetResolver(testDNS{records: map[string][]string{"app.example.com": {"198.51.100.9"}}})
	ctrl.SetCertManager(mgr)
	sv := createWebService(t, ctrl, "Shop", "Web")
	domain, err := ctrl.AddDomain(ctx, sv.ID, "app.example.com")
	if err != nil {
		t.Fatalf("add domain: %v", err)
	}
	ctrl.RenewCertificates(ctx)
	got, err := ctrl.Store().GetDomain(ctx, domain.ID)
	if err != nil {
		t.Fatalf("get domain: %v", err)
	}
	if got.CertificateStatus != store.CertificateError || got.Status == store.DomainVerified || fake.calls != 1 {
		t.Fatalf("pending domain trusted stale certificate: %+v calls=%d", got, fake.calls)
	}
}

func writeFakeNginx(t *testing.T, dir string) {
	t.Helper()
	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatalf("mkdir bin: %v", err)
	}
	nginx := "#!/bin/sh\nexit 0\n"
	systemctl := "#!/bin/sh\nexit 0\n"
	if err := os.WriteFile(filepath.Join(bin, "nginx"), []byte(nginx), 0o755); err != nil {
		t.Fatalf("write nginx: %v", err)
	}
	if err := os.WriteFile(filepath.Join(bin, "systemctl"), []byte(systemctl), 0o755); err != nil {
		t.Fatalf("write systemctl: %v", err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
}

func TestExistingDueSystemCertificateRenderedWhenRenewalFails(t *testing.T) {
	ctx := context.Background()
	ctrl, _ := newTestController(t)
	ctrl.SetPublicDomain("example.com")
	ctrl.SetPublicAddress("203.0.113.10")
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	notAfter := now.Add(10 * 24 * time.Hour).Truncate(time.Second)
	mgr, err := certmanager.New(certmanager.Config{
		Dir:          filepath.Join(t.TempDir(), "certs"),
		ChallengeDir: filepath.Join(t.TempDir(), "challenges"),
		Email:        "ops@example.com",
		Now:          func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("new cert manager: %v", err)
	}
	mgr.SetResolver(testDNS{records: map[string][]string{}})
	fake := &testACME{material: testCertificate(t, "api.example.com", notAfter)}
	mgr.SetClient(fake)
	if _, err := mgr.Obtain(ctx, "api.example.com"); err != nil {
		t.Fatalf("seed system certificate: %v", err)
	}
	dir := t.TempDir()
	writeFakeNginx(t, dir)
	ng, err := router.NewNginxManager(filepath.Join(dir, "deploy"), filepath.Join(dir, "conf"), "example.com", "vm.internal", false)
	if err != nil {
		t.Fatalf("new nginx manager: %v", err)
	}
	if err := ng.UpdateSystemRoutes("example.com", "127.0.0.1:8099", "127.0.0.1:8098"); err != nil {
		t.Fatalf("seed system routes: %v", err)
	}
	ctrl.ng = ng
	ctrl.SetCertManager(mgr)
	ctrl.RenewCertificates(ctx)
	content, err := os.ReadFile(filepath.Join(dir, "deploy", "flotilla-system.conf"))
	if err != nil {
		t.Fatalf("read system vhost: %v", err)
	}
	certPath, keyPath := mgr.CertificateFiles("api.example.com")
	out := string(content)
	if !strings.Contains(out, "ssl_certificate "+certPath+";") || !strings.Contains(out, "ssl_certificate_key "+keyPath+";") {
		t.Fatalf("existing system certificate not rendered:\n%s", out)
	}
}
