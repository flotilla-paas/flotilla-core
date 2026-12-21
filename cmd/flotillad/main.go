package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/flotilla-paas/flotilla-core/internal/api"
	"github.com/flotilla-paas/flotilla-core/internal/auth"
	"github.com/flotilla-paas/flotilla-core/internal/backend"
	"github.com/flotilla-paas/flotilla-core/internal/build"
	"github.com/flotilla-paas/flotilla-core/internal/certmanager"
	"github.com/flotilla-paas/flotilla-core/internal/config"
	"github.com/flotilla-paas/flotilla-core/internal/crypto"
	"github.com/flotilla-paas/flotilla-core/internal/fleet"
	"github.com/flotilla-paas/flotilla-core/internal/reconciler"
	"github.com/flotilla-paas/flotilla-core/internal/router"
	"github.com/flotilla-paas/flotilla-core/internal/store"
	"github.com/flotilla-paas/flotilla-core/internal/version"
)

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "version", "--version", "-v":
			if _, err := fmt.Fprintf(os.Stdout, "flotillad %s\n", version.String()); err != nil {
				os.Exit(1)
			}
			return
		case "reset-password", "reset":
			runResetPassword(os.Args[2:])
			return
		case "help", "--help", "-h":
			log.Print("usage: flotillad [version|reset-password] (reset reads new password from FLOTILLA_RESET_PASSWORD or stdin)")
			return
		}
	}
	logger := log.New(os.Stdout, "flotillad ", log.LstdFlags|log.Lmsgprefix)
	logf := func(f string, a ...any) { logger.Printf(f, a...) }

	cfg := config.Default()
	logf("starting; root=%s listen=%s", cfg.Root, cfg.ListenAddr)
	if isLoopbackListen(cfg.ListenAddr) && len(cfg.TrustedProxies) == 0 {
		logf("WARNING: listener %s is loopback with no FLOTILLA_TRUSTED_PROXIES; forwarded headers will be ignored for rate-limit keys", cfg.ListenAddr)
	}

	st, err := store.Open(cfg.DBPath)
	if err != nil {
		logger.Fatalf("open store: %v", err)
	}
	defer func() {
		if err := st.Close(); err != nil {
			logf("close store: %v", err)
		}
	}()

	authSvc := auth.New(st, makeAuthConfig(cfg))
	releaseSetupToken, err := prepareSetupToken(context.Background(), cfg.Root, authSvc, logf)
	if err != nil {
		logger.Fatalf("%v", err)
	}
	defer func() {
		if err := releaseSetupToken(); err != nil {
			logf("release setup token lock: %v", err)
		}
	}()

	sealer, err := crypto.LoadOrCreateSealer(cfg.KeyPath)
	if err != nil {
		logger.Fatalf("sealer: %v", err)
	}

	platformIngress := cfg.IngressMode == "platform"
	ng, err := router.NewNginxManager(cfg.DeployDir, cfg.NginxConfDir, cfg.PublicSuffix, cfg.InternalSuffix, platformIngress)
	if err != nil {
		logger.Fatalf("nginx manager: %v", err)
	}
	challengeDir := filepath.Join(cfg.DeployDir, "acme-challenges")
	ng.SetChallengeDir(challengeDir)
	if cfg.LocalTLSCert != "" && cfg.LocalTLSKey != "" {
		ng.SetLocalTLS(cfg.LocalTLSCert, cfg.LocalTLSKey)
	}
	certMgr, err := certmanager.New(certmanager.Config{
		Dir:          cfg.CertsDir,
		ChallengeDir: challengeDir,
		Email:        cfg.ACMEEmail,
		DirectoryURL: cfg.ACMEDirectory,
	})
	if err != nil {
		logger.Fatalf("certificate manager: %v", err)
	}
	var ingress *router.Ingress
	if platformIngress {
		ingress, err = router.NewIngress(cfg.PublicSuffix)
		if err != nil {
			logf("WARNING: platform ingress unavailable; using %s hostnames: %v", cfg.PublicSuffix, err)
			ingress = nil
		}
	}

	db, err := backend.NewDockerBackend(ng, logf)
	if err != nil {
		logger.Fatalf("docker backend: %v", err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			logf("close docker backend: %v", err)
		}
	}()

	agentCP, err := fleet.NewControlPlane(st, fleet.ControlPlaneConfig{
		Listen:    cfg.AgentListen,
		Advertise: cfg.AgentAdvertise,
		DataDir:   filepath.Join(cfg.Root, "data"),
		Logf:      logf,
	})
	if err != nil {
		logger.Fatalf("agent listener: %v", err)
	}
	defer agentCP.Close()

	fleetBackend := fleet.NewFleetBackend(db, st, agentCP.Hub(), ng, store.LocalNodeID, logf)
	bld := build.New()
	ctrl := reconciler.NewController(st, fleetBackend, bld, sealer, ng, ingress, logf)
	ctrl.SetFleet(agentCP)
	ctrl.SetPublicSuffix(cfg.PublicSuffix)
	ctrl.SetBackupsDir(cfg.BackupsDir)
	ctrl.SetCertManager(certMgr)
	ctrl.SetPublicAddress(cfg.PublicAddress)
	ctrl.SetPublicDomain(cfg.PublicDomain)
	ctrl.SetLocalTest(cfg.LocalTest)
	if cfg.LocalTLSCert != "" && cfg.LocalTLSKey != "" {
		ctrl.SetLocalTLS(cfg.LocalTLSCert, cfg.LocalTLSKey)
	}
	db.SetIntentResolver(ctrl.ResolveIntent)
	apiUpstream := systemAPIUpstream(cfg)
	consoleUpstream := cfg.ConsoleUpstream
	if consoleUpstream == "" {
		consoleUpstream = "127.0.0.1:8098"
	}
	if cfg.PublicDomain != "" {
		if err := ng.UpdateSystemRoutes(cfg.PublicDomain, apiUpstream, consoleUpstream); err != nil {
			logger.Fatalf("system routes: %v", err)
		}
	}
	if err := ctrl.RecoverInterrupted(context.Background()); err != nil {
		logf("recover interrupted releases: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go agentCP.Start(ctx)
	logf("agent control plane listening on %s (endpoint %s)", cfg.AgentListen, agentCP.Endpoint())
	loop := reconciler.NewLoop(ctrl, 30*time.Second)
	loop.Start(ctx)
	defer loop.Stop()
	sampler := reconciler.NewMetricsSampler(st, fleetBackend, logf)
	sampler.Start(ctx)
	defer sampler.Stop()

	srv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           api.New(ctrl, makeAuthConfig(cfg)).Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		logf("API listening on http://%s/api/v1", cfg.ListenAddr)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logger.Fatalf("http: %v", err)
		}
	}()

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	<-sig
	logf("shutting down")
	shctx, shcancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer shcancel()
	if err := srv.Shutdown(shctx); err != nil {
		logf("shutdown: %v", err)
	}
}

func isLoopbackListen(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	host = strings.Trim(strings.TrimSpace(host), "[]")
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func systemAPIUpstream(cfg config.Config) string {
	if cfg.APIUpstream != "" {
		return cfg.APIUpstream
	}
	host, port, err := net.SplitHostPort(cfg.ListenAddr)
	if err != nil {
		return cfg.ListenAddr
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port)
}

func makeAuthConfig(cfg config.Config) auth.Config {
	ac := auth.DefaultConfig()
	ac.LegacyCookieDomains = cfg.LegacyCookieDomains
	ac.ConsoleOrigin = cfg.ConsoleOrigin
	ac.AllowedOrigins = cfg.CORSOrigins
	ac.TrustedProxies = cfg.TrustedProxies
	ac.SetupTokenPath = filepath.Join(cfg.Root, "data", "setup-token")
	return ac
}

func prepareSetupToken(ctx context.Context, root string, authSvc *auth.Service, logf func(string, ...any)) (release func() error, retErr error) {
	dir := filepath.Join(root, "data")
	if err := ensureSetupTokenDir(dir); err != nil {
		return nil, err
	}
	lock, err := lockSetupTokenDir(dir)
	if err != nil {
		return nil, err
	}
	defer func() {
		if retErr != nil {
			if err := unlockSetupTokenLock(lock); err != nil {
				retErr = errors.Join(retErr, err)
			}
		}
	}()
	hasAdmin, err := authSvc.HasAdmin(ctx)
	if err != nil {
		return nil, fmt.Errorf("check admin: %w", err)
	}
	if !hasAdmin {
		token, err := authSvc.EnsureSetupToken(ctx)
		if err != nil {
			return nil, fmt.Errorf("create setup token: %w", err)
		}
		if err := writeSetupToken(root, token, logf); err != nil {
			return nil, fmt.Errorf("deliver setup token: %w", err)
		}
		logf("complete first-run setup with POST /api/v1/setup")
		return func() error { return unlockSetupTokenLock(lock) }, nil
	}
	if err := removeSetupToken(root); err != nil {
		logf("remove stale setup token: %v", err)
	}
	return func() error { return unlockSetupTokenLock(lock) }, nil
}

func ensureSetupTokenDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create state directory: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return fmt.Errorf("tighten state directory permissions: %w", err)
	}
	return nil
}

var errSetupTokenLockBusy = errors.New("setup token lock is already held")

func lockSetupTokenDir(dir string) (*os.File, error) {
	f, err := os.OpenFile(filepath.Join(dir, ".setup-token.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open setup token lock: %w", err)
	}
	if err := lockSetupTokenFile(f); err != nil {
		if errors.Is(err, errSetupTokenLockBusy) {
			err = fmt.Errorf("another flotillad instance is already running: %w", err)
		}
		if closeErr := f.Close(); closeErr != nil {
			return nil, errors.Join(fmt.Errorf("lock setup token: %w", err), closeErr)
		}
		return nil, fmt.Errorf("lock setup token: %w", err)
	}
	return f, nil
}

func unlockSetupTokenLock(f *os.File) error {
	unlockErr := unlockSetupTokenFile(f)
	closeErr := f.Close()
	if unlockErr != nil {
		unlockErr = fmt.Errorf("unlock setup token: %w", unlockErr)
	}
	if closeErr != nil {
		closeErr = fmt.Errorf("close setup token lock: %w", closeErr)
	}
	return errors.Join(unlockErr, closeErr)
}

func writeSetupToken(root, token string, logf func(string, ...any)) error {
	interactive, err := stdoutIsTerminal(os.Stdout)
	if err != nil {
		return err
	}
	return deliverSetupToken(root, token, interactive, printSetupToken, logf)
}

func stdoutIsTerminal(stdout *os.File) (bool, error) {
	if stdout == nil {
		return false, fmt.Errorf("stdout is nil")
	}
	if _, err := stdout.Stat(); err != nil {
		return false, fmt.Errorf("stat stdout: %w", err)
	}
	terminal, err := isTerminalFd(stdout.Fd())
	if err != nil {
		return false, fmt.Errorf("check stdout terminal: %w", err)
	}
	return terminal, nil
}

func printSetupToken(token string) error {
	_, err := fmt.Fprintf(os.Stdout, "flotillad no admin configured; one-time setup token: %s\n", token)
	return err
}

func deliverSetupToken(root, token string, interactive bool, printToken func(string) error, logf func(string, ...any)) error {
	path := filepath.Join(root, "data", "setup-token")
	if interactive {
		if err := printToken(token); err != nil {
			return fmt.Errorf("print setup token: %w", err)
		}
		if err := removeSetupToken(root); err != nil {
			return fmt.Errorf("remove stale setup token: %w", err)
		}
		return nil
	}
	if err := writeSetupTokenFile(path, token); err != nil {
		return err
	}
	logf("no admin configured; one-time setup token written to %s (mode 0600)", path)
	return nil
}

func writeSetupTokenFile(path, token string) error {
	dir := filepath.Dir(path)
	if err := ensureSetupTokenDir(dir); err != nil {
		return err
	}
	if err := removeSetupTokenTemps(dir); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".setup-token-*")
	if err != nil {
		return fmt.Errorf("create setup token file: %w", err)
	}
	tmpName := tmp.Name()
	if _, err := tmp.WriteString(token + "\n"); err != nil {
		return cleanupSetupTokenTemp(tmp, tmpName, fmt.Errorf("write setup token file: %w", err))
	}
	if err := tmp.Chmod(0o600); err != nil {
		return cleanupSetupTokenTemp(tmp, tmpName, fmt.Errorf("chmod setup token file: %w", err))
	}
	if err := tmp.Close(); err != nil {
		return errors.Join(fmt.Errorf("close setup token file: %w", err), removeSetupTokenTemp(tmpName))
	}
	if err := os.Rename(tmpName, path); err != nil {
		return errors.Join(fmt.Errorf("install setup token file: %w", err), removeSetupTokenTemp(tmpName))
	}
	return nil
}

func cleanupSetupTokenTemp(tmp *os.File, name string, cause error) error {
	var closeErr error
	if err := tmp.Close(); err != nil {
		closeErr = fmt.Errorf("close setup token file: %w", err)
	}
	return errors.Join(cause, closeErr, removeSetupTokenTemp(name))
}

func removeSetupTokenTemp(name string) error {
	if err := os.Remove(name); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove setup token temp: %w", err)
	}
	return nil
}

func removeSetupTokenTemps(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("read state directory: %w", err)
	}
	var errs []error
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasPrefix(entry.Name(), ".setup-token-") {
			continue
		}
		if err := os.Remove(filepath.Join(dir, entry.Name())); err != nil && !os.IsNotExist(err) {
			errs = append(errs, fmt.Errorf("remove setup token temp: %w", err))
		}
	}
	return errors.Join(errs...)
}

func removeSetupToken(root string) error {
	dir := filepath.Join(root, "data")
	if err := removeSetupTokenTemps(dir); err != nil {
		return err
	}
	return removeSetupTokenFile(filepath.Join(dir, "setup-token"), "setup token")
}

func removeSetupTokenFile(name, label string) error {
	if err := os.Remove(name); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove %s: %w", label, err)
	}
	return nil
}

func runResetPassword(args []string) {
	logger := log.New(os.Stdout, "flotillad ", log.LstdFlags|log.Lmsgprefix)
	cfg := config.Default()
	st, err := store.Open(cfg.DBPath)
	if err != nil {
		logger.Fatalf("open store: %v", err)
	}
	defer func() {
		if err := st.Close(); err != nil {
			logger.Printf("close store: %v", err)
		}
	}()
	password := os.Getenv("FLOTILLA_RESET_PASSWORD")
	if password == "" {
		if fi, err := os.Stdin.Stat(); err == nil && fi.Mode()&os.ModeCharDevice == 0 {
			data, rerr := io.ReadAll(io.LimitReader(os.Stdin, 4097))
			if rerr != nil {
				logger.Fatalf("read password: %v", rerr)
			}
			if len(data) > 4096 {
				logger.Fatal("password too long (max 1024 bytes)")
			}
			password = strings.TrimSpace(string(data))
		}
	}
	if password == "" {
		logger.Fatal("usage: set FLOTILLA_RESET_PASSWORD or pipe the new password to flotillad reset-password on stdin")
	}
	svc := auth.New(st, makeAuthConfig(cfg))
	if err := svc.ResetPassword(context.Background(), password); err != nil {
		logger.Fatalf("reset password: %v", err)
	}
	logger.Print("admin password reset; all sessions and API tokens revoked")
}
