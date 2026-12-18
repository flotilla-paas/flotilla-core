package certmanager

import (
	"bytes"
	"context"
	"crypto"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	DefaultDirectory = "https://acme-v02.api.letsencrypt.org/directory"
	StagingDirectory = "https://acme-staging-v02.api.letsencrypt.org/directory"

	DefaultRenewBefore = 30 * 24 * time.Hour
	DefaultRetryBase   = time.Minute
	DefaultRetryMax    = 6 * time.Hour
)

type HTTPChallengeSolver interface {
	Present(ctx context.Context, hostname, token, keyAuth string) error
	Remove(ctx context.Context, hostname, token string) error
}

type Material struct {
	CertificatePEM []byte
	PrivateKeyPEM  []byte
	NotBefore      time.Time
	NotAfter       time.Time
}

type Client interface {
	Obtain(ctx context.Context, hostname string, solver HTTPChallengeSolver) (*Material, error)
}

type Issued struct {
	CertificatePath string
	KeyPath         string
	NotBefore       time.Time
	NotAfter        time.Time
	CertificatePEM  []byte
	PrivateKeyPEM   []byte
}

type Resolver interface {
	LookupHost(ctx context.Context, host string) ([]string, error)
}

type netResolver struct{}

func (netResolver) LookupHost(ctx context.Context, host string) ([]string, error) {
	return net.DefaultResolver.LookupHost(ctx, host)
}

type Config struct {
	Dir          string
	ChallengeDir string
	Email        string
	DirectoryURL string
	RenewBefore  time.Duration
	RetryBase    time.Duration
	RetryMax     time.Duration
	Now          func() time.Time
}

type Manager struct {
	dir          string
	challengeDir string
	email        string
	directory    string
	renewBefore  time.Duration
	retryBase    time.Duration
	retryMax     time.Duration
	now          func() time.Time
	mu           sync.Mutex
	issueMu      sync.Mutex
	client       Client
	resolver     Resolver
}

func New(cfg Config) (*Manager, error) {
	dir := strings.TrimSpace(cfg.Dir)
	if dir == "" {
		return nil, errors.New("certificate directory is required")
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	m := &Manager{
		dir:          abs,
		challengeDir: strings.TrimSpace(cfg.ChallengeDir),
		email:        strings.TrimSpace(cfg.Email),
		directory:    strings.TrimSpace(cfg.DirectoryURL),
		renewBefore:  cfg.RenewBefore,
		retryBase:    cfg.RetryBase,
		retryMax:     cfg.RetryMax,
		now:          cfg.Now,
		resolver:     netResolver{},
	}
	switch strings.ToLower(strings.TrimSpace(m.directory)) {
	case "":
		m.directory = DefaultDirectory
	case "staging", "non-prod", "nonprod":
		m.directory = StagingDirectory
	case "production", "prod":
		m.directory = DefaultDirectory
	}
	if m.renewBefore <= 0 {
		m.renewBefore = DefaultRenewBefore
	}
	if m.retryBase <= 0 {
		m.retryBase = DefaultRetryBase
	}
	if m.retryMax <= 0 {
		m.retryMax = DefaultRetryMax
	}
	if m.now == nil {
		m.now = time.Now
	}
	if err := ensurePrivateDir(m.dir); err != nil {
		return nil, err
	}
	if m.challengeDir != "" {
		absChallenge, err := filepath.Abs(m.challengeDir)
		if err != nil {
			return nil, err
		}
		m.challengeDir = absChallenge
		if err := os.MkdirAll(filepath.Join(m.challengeDir, ".well-known", "acme-challenge"), 0o755); err != nil {
			return nil, err
		}
	}
	return m, nil
}

func ensurePrivateDir(path string) error {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return err
	}
	return os.Chmod(path, 0o700)
}

func (m *Manager) Now() time.Time { return m.now().UTC() }

func (m *Manager) SetClient(c Client) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.client = c
}

func (m *Manager) SetResolver(r Resolver) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r == nil {
		m.resolver = netResolver{}
		return
	}
	m.resolver = r
}

func (m *Manager) SetNow(now func() time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if now == nil {
		m.now = time.Now
		return
	}
	m.now = now
}

func (m *Manager) clientForUse() Client {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.client != nil {
		return m.client
	}
	return &acmeClient{manager: m}
}

func (m *Manager) resolverForUse() Resolver {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.resolver != nil {
		return m.resolver
	}
	return netResolver{}
}

func NormalizeHostname(raw string) (string, error) {
	host := strings.TrimSpace(raw)
	host = strings.TrimSuffix(host, ".")
	host = strings.ToLower(host)
	if err := ValidateHostname(host); err != nil {
		return "", err
	}
	return host, nil
}

func ValidateHostname(host string) error {
	if host == "" || len(host) > 253 {
		return errors.New("invalid hostname")
	}
	if strings.ContainsAny(host, " /:\t\r\n*?#\\") || strings.Contains(host, "..") {
		return errors.New("invalid hostname")
	}
	if strings.HasPrefix(host, ".") || strings.HasSuffix(host, ".") {
		return errors.New("invalid hostname")
	}
	if net.ParseIP(host) != nil {
		return errors.New("invalid hostname")
	}
	labels := strings.Split(host, ".")
	if len(labels) < 2 {
		return errors.New("invalid hostname")
	}
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 {
			return errors.New("invalid hostname")
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return errors.New("invalid hostname")
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' {
				continue
			}
			return errors.New("invalid hostname")
		}
	}
	return nil
}

func DNSInstructions(hostname, target string) string {
	hostname = strings.TrimSpace(hostname)
	target = strings.TrimSpace(target)
	if hostname == "" || target == "" {
		return ""
	}
	if net.ParseIP(target) != nil {
		return fmt.Sprintf("Create a DNS A record for %s pointing to %s", hostname, target)
	}
	return fmt.Sprintf("Create a DNS CNAME record for %s pointing to %s", hostname, target)
}

func (m *Manager) VerifyDNS(ctx context.Context, hostname, target string) error {
	host, err := NormalizeHostname(hostname)
	if err != nil {
		return err
	}
	target = strings.TrimSpace(target)
	if target == "" {
		return errors.New("public address is not configured")
	}
	resolver := m.resolverForUse()
	hostIPs, err := resolver.LookupHost(ctx, host)
	if err != nil {
		return fmt.Errorf("dns lookup %s: %w", host, err)
	}
	if len(hostIPs) == 0 {
		return fmt.Errorf("dns lookup %s returned no addresses", host)
	}
	want := []string{target}
	if net.ParseIP(strings.Trim(target, "[]")) == nil {
		want, err = resolver.LookupHost(ctx, strings.TrimSuffix(target, "."))
		if err != nil {
			return fmt.Errorf("public address lookup %s: %w", target, err)
		}
	}
	for _, raw := range hostIPs {
		got := parseIPString(raw)
		for _, expectedRaw := range want {
			if got != "" {
				if got == parseIPString(expectedRaw) {
					return nil
				}
				continue
			}
			if strings.EqualFold(strings.TrimSuffix(raw, "."), strings.TrimSuffix(expectedRaw, ".")) {
				return nil
			}
		}
	}
	return fmt.Errorf("dns for %s does not point to %s", host, target)
}

func parseIPString(raw string) string {
	value := strings.Trim(strings.TrimSpace(raw), "[]")
	ip := net.ParseIP(value)
	if ip == nil {
		return ""
	}
	return ip.String()
}

func CertFiles(dir, hostname string) (string, string) {
	base := filepath.Join(dir, hostname)
	return filepath.Join(base, "fullchain.pem"), filepath.Join(base, "privkey.pem")
}

func (m *Manager) CertificateFiles(hostname string) (string, string) {
	return CertFiles(m.dir, hostname)
}

var certificatePairMu sync.RWMutex

func LockCertificateFiles() func() {
	certificatePairMu.Lock()
	return certificatePairMu.Unlock
}

func ReadLockCertificateFiles() func() {
	certificatePairMu.RLock()
	return certificatePairMu.RUnlock
}

func createPrivateTemp(dir string, data []byte) (string, error) {
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return "", err
	}
	name := tmp.Name()
	if err := tmp.Chmod(0o600); err != nil {
		return "", errors.Join(fmt.Errorf("chmod temp file: %w", err), tmp.Close(), os.Remove(name))
	}
	if _, err := tmp.Write(data); err != nil {
		return "", errors.Join(fmt.Errorf("write temp file: %w", err), tmp.Close(), os.Remove(name))
	}
	if err := tmp.Close(); err != nil {
		return "", errors.Join(fmt.Errorf("close temp file: %w", err), os.Remove(name))
	}
	return name, nil
}

func installCertificatePair(dir, certPath, keyPath string, certPEM, keyPEM []byte) error {
	unlock := LockCertificateFiles()
	defer unlock()
	certTmp, err := createPrivateTemp(dir, certPEM)
	if err != nil {
		return err
	}
	keyTmp, err := createPrivateTemp(dir, keyPEM)
	if err != nil {
		return errors.Join(err, removeIfExistsLocal(certTmp))
	}
	oldCert, certReadErr := os.ReadFile(certPath)
	hadCert := certReadErr == nil
	if certReadErr != nil && !errors.Is(certReadErr, os.ErrNotExist) {
		return errors.Join(certReadErr, removeIfExistsLocal(certTmp), removeIfExistsLocal(keyTmp))
	}
	if _, err := os.ReadFile(keyPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return errors.Join(err, removeIfExistsLocal(certTmp), removeIfExistsLocal(keyTmp))
	}
	certBackup := ""
	if hadCert {
		certBackup, err = createPrivateTemp(dir, oldCert)
		if err != nil {
			return errors.Join(err, removeIfExistsLocal(certTmp), removeIfExistsLocal(keyTmp))
		}
	}
	cleanup := func() error {
		err := errors.Join(removeIfExistsLocal(certTmp), removeIfExistsLocal(keyTmp))
		if certBackup != "" {
			err = errors.Join(err, removeIfExistsLocal(certBackup))
		}
		return err
	}
	if err := os.Rename(certTmp, certPath); err != nil {
		return errors.Join(fmt.Errorf("install certificate: %w", err), cleanup())
	}
	if err := os.Rename(keyTmp, keyPath); err != nil {
		var restoreErr error
		if certBackup != "" {
			restoreErr = os.Rename(certBackup, certPath)
			if restoreErr == nil {
				certBackup = ""
			}
		} else {
			restoreErr = removeIfExistsLocal(certPath)
		}
		return errors.Join(fmt.Errorf("install private key: %w", err), restoreErr, cleanup())
	}
	if certBackup != "" {
		return removeIfExistsLocal(certBackup)
	}
	return nil
}

func removeIfExistsLocal(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func writePrivateFileAtomic(path string, data []byte) error {
	name, err := createPrivateTemp(filepath.Dir(path), data)
	if err != nil {
		return err
	}
	if err := os.Rename(name, path); err != nil {
		return errors.Join(fmt.Errorf("install file: %w", err), removeIfExistsLocal(name))
	}
	return nil
}

func validateCertificateMaterial(hostname string, mat *Material) (time.Time, time.Time, error) {
	if mat == nil || len(mat.CertificatePEM) == 0 || len(mat.PrivateKeyPEM) == 0 {
		return time.Time{}, time.Time{}, errors.New("empty certificate material")
	}
	block, _ := pem.Decode(mat.CertificatePEM)
	if block == nil || block.Type != "CERTIFICATE" {
		return time.Time{}, time.Time{}, errors.New("invalid certificate PEM")
	}
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	keyBlock, _ := pem.Decode(mat.PrivateKeyPEM)
	if keyBlock == nil {
		return time.Time{}, time.Time{}, errors.New("invalid private key PEM")
	}
	var key any
	switch keyBlock.Type {
	case "RSA PRIVATE KEY":
		key, err = x509.ParsePKCS1PrivateKey(keyBlock.Bytes)
	case "EC PRIVATE KEY":
		key, err = x509.ParseECPrivateKey(keyBlock.Bytes)
	default:
		key, err = x509.ParsePKCS8PrivateKey(keyBlock.Bytes)
	}
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("invalid private key: %w", err)
	}
	signer, ok := key.(crypto.Signer)
	if !ok {
		return time.Time{}, time.Time{}, errors.New("unsupported private key type")
	}
	keyPub, err := x509.MarshalPKIXPublicKey(signer.Public())
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	leafPub, err := x509.MarshalPKIXPublicKey(leaf.PublicKey)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	if !bytes.Equal(keyPub, leafPub) {
		return time.Time{}, time.Time{}, errors.New("private key does not match certificate")
	}
	if len(leaf.DNSNames) == 0 {
		if !strings.EqualFold(leaf.Subject.CommonName, hostname) {
			return time.Time{}, time.Time{}, errors.New("certificate does not cover hostname")
		}
	} else {
		found := false
		for _, name := range leaf.DNSNames {
			if strings.HasPrefix(name, "*.") {
				return time.Time{}, time.Time{}, errors.New("wildcard certificates are not supported")
			}
			if strings.EqualFold(name, hostname) {
				found = true
			}
		}
		if !found {
			return time.Time{}, time.Time{}, errors.New("certificate does not cover hostname")
		}
	}
	return leaf.NotBefore, leaf.NotAfter, nil
}

func ValidateCertificateFiles(hostname, certFile, keyFile string) (time.Time, time.Time, error) {
	host, err := NormalizeHostname(hostname)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	unlock := ReadLockCertificateFiles()
	defer unlock()
	certPEM, err := os.ReadFile(certFile)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	keyPEM, err := os.ReadFile(keyFile)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	return validateCertificateMaterial(host, &Material{CertificatePEM: certPEM, PrivateKeyPEM: keyPEM})
}

func (m *Manager) Obtain(ctx context.Context, hostname string) (*Issued, error) {
	m.issueMu.Lock()
	defer m.issueMu.Unlock()
	host, err := NormalizeHostname(hostname)
	if err != nil {
		return nil, err
	}
	if m.email == "" {
		return nil, errors.New("FLOTILLA_ACME_EMAIL is required")
	}
	if err := ensurePrivateDir(m.dir); err != nil {
		return nil, err
	}
	var solver HTTPChallengeSolver = &fileSolver{dir: m.challengeDir}
	if m.challengeDir == "" {
		solver = &fileSolver{dir: ""}
	}
	mat, err := m.clientForUse().Obtain(ctx, host, solver)
	if err != nil {
		return nil, err
	}
	notBefore, notAfter, err := validateCertificateMaterial(host, mat)
	if err != nil {
		return nil, err
	}
	hostDir := filepath.Join(m.dir, host)
	if err := ensurePrivateDir(hostDir); err != nil {
		return nil, err
	}
	certPath, keyPath := m.CertificateFiles(host)
	if err := installCertificatePair(hostDir, certPath, keyPath, mat.CertificatePEM, mat.PrivateKeyPEM); err != nil {
		return nil, err
	}
	return &Issued{
		CertificatePath: certPath,
		KeyPath:         keyPath,
		NotBefore:       notBefore,
		NotAfter:        notAfter,
		CertificatePEM:  mat.CertificatePEM,
		PrivateKeyPEM:   mat.PrivateKeyPEM,
	}, nil
}

func (m *Manager) Load(hostname string) (*Issued, error) {
	host, err := NormalizeHostname(hostname)
	if err != nil {
		return nil, err
	}
	unlock := ReadLockCertificateFiles()
	defer unlock()
	certPath, keyPath := m.CertificateFiles(host)
	certPEM, err := os.ReadFile(certPath)
	if err != nil {
		return nil, err
	}
	keyPEM, err := os.ReadFile(keyPath)
	if err != nil {
		return nil, err
	}
	notBefore, notAfter, err := validateCertificateMaterial(host, &Material{CertificatePEM: certPEM, PrivateKeyPEM: keyPEM})
	if err != nil {
		return nil, err
	}
	return &Issued{
		CertificatePath: certPath,
		KeyPath:         keyPath,
		NotBefore:       notBefore,
		NotAfter:        notAfter,
		CertificatePEM:  certPEM,
		PrivateKeyPEM:   keyPEM,
	}, nil
}

func (m *Manager) Remove(hostname string) error {
	host, err := NormalizeHostname(hostname)
	if err != nil {
		return err
	}
	unlock := LockCertificateFiles()
	defer unlock()
	return os.RemoveAll(filepath.Join(m.dir, host))
}

func (m *Manager) RenewalDue(notAfter time.Time) bool {
	return RenewalDue(notAfter, m.Now(), m.renewBefore)
}

func (m *Manager) NextAttempt(now time.Time, attempts int) time.Time {
	return NextAttempt(now, attempts, m.retryBase, m.retryMax)
}

func NextAttempt(now time.Time, attempts int, base, max time.Duration) time.Time {
	if attempts < 1 {
		attempts = 1
	}
	return now.Add(Backoff(attempts, base, max))
}

func Backoff(attempt int, base, max time.Duration) time.Duration {
	if base <= 0 {
		base = DefaultRetryBase
	}
	if max <= 0 {
		max = DefaultRetryMax
	}
	if attempt < 1 {
		attempt = 1
	}
	d := base
	for i := 1; i < attempt; i++ {
		if d >= max/2 {
			return max
		}
		d *= 2
	}
	if d > max {
		return max
	}
	return d
}

func RenewalDue(notAfter, now time.Time, before time.Duration) bool {
	if notAfter.IsZero() {
		return true
	}
	if before <= 0 {
		before = DefaultRenewBefore
	}
	return !now.Add(before).Before(notAfter)
}

type fileSolver struct {
	dir string
}

func (s *fileSolver) Present(_ context.Context, hostname, token, keyAuth string) error {
	if s.dir == "" {
		return errors.New("ACME challenge directory is not configured")
	}
	if token == "" || strings.ContainsAny(token, "/\\") || token == "." || token == ".." {
		return errors.New("invalid challenge token")
	}
	dir := filepath.Join(s.dir, ".well-known", "acme-challenge")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	path := filepath.Join(dir, token)
	if filepath.Base(path) != token {
		return errors.New("invalid challenge token")
	}
	_ = hostname
	return os.WriteFile(path, []byte(keyAuth), 0o644)
}

func (s *fileSolver) Remove(_ context.Context, hostname, token string) error {
	if s.dir == "" || token == "" || strings.ContainsAny(token, "/\\") {
		return nil
	}
	_ = hostname
	path := filepath.Join(s.dir, ".well-known", "acme-challenge", token)
	if filepath.Base(path) != token {
		return nil
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
