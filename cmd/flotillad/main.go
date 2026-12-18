package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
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
	"github.com/flotilla-paas/flotilla-core/internal/config"
	"github.com/flotilla-paas/flotilla-core/internal/crypto"
	"github.com/flotilla-paas/flotilla-core/internal/reconciler"
	"github.com/flotilla-paas/flotilla-core/internal/router"
	"github.com/flotilla-paas/flotilla-core/internal/store"
)

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "reset-password", "reset":
			runResetPassword(os.Args[2:])
			return
		case "help", "--help", "-h":
			log.Print("usage: flotillad [reset-password] (read new password from FLOTILLA_RESET_PASSWORD or stdin)")
			return
		}
	}
	logger := log.New(os.Stdout, "flotillad ", log.LstdFlags|log.Lmsgprefix)
	logf := func(f string, a ...any) { logger.Printf(f, a...) }

	cfg := config.Default()
	logf("starting; root=%s listen=%s", cfg.Root, cfg.ListenAddr)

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
	if hasAdmin, err := authSvc.HasAdmin(context.Background()); err != nil {
		logger.Fatalf("check admin: %v", err)
	} else if !hasAdmin {
		token, err := authSvc.EnsureSetupToken(context.Background())
		if err != nil {
			logger.Fatalf("create setup token: %v", err)
		}
		if err := writeSetupToken(cfg.Root, token, logf); err != nil {
			logger.Fatalf("deliver setup token: %v", err)
		}
		logf("complete first-run setup with POST /api/v1/setup")
	} else if err := removeSetupToken(cfg.Root); err != nil {
		logf("remove stale setup token: %v", err)
	}

	sealer, err := crypto.LoadOrCreateSealer(cfg.KeyPath)
	if err != nil {
		logger.Fatalf("sealer: %v", err)
	}

	platformIngress := cfg.IngressMode == "platform"
	ng, err := router.NewNginxManager(cfg.DeployDir, cfg.NginxConfDir, cfg.PublicSuffix, cfg.InternalSuffix, platformIngress)
	if err != nil {
		logger.Fatalf("nginx manager: %v", err)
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

	bld := build.New()
	ctrl := reconciler.NewController(st, db, bld, sealer, ng, ingress, logf)
	ctrl.SetPublicSuffix(cfg.PublicSuffix)
	db.SetIntentResolver(ctrl.ResolveIntent)
	if err := ctrl.RecoverInterrupted(context.Background()); err != nil {
		logf("recover interrupted releases: %v", err)
	}

	loop := reconciler.NewLoop(ctrl, 30*time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	loop.Start(ctx)
	defer loop.Stop()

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

func makeAuthConfig(cfg config.Config) auth.Config {
	ac := auth.DefaultConfig()
	ac.LegacyCookieDomains = cfg.LegacyCookieDomains
	ac.ConsoleOrigin = cfg.ConsoleOrigin
	ac.AllowedOrigins = cfg.CORSOrigins
	ac.TrustedProxies = cfg.TrustedProxies
	ac.SetupTokenPath = filepath.Join(cfg.Root, "data", "setup-token")
	return ac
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
	fi, err := stdout.Stat()
	if err != nil {
		return false, fmt.Errorf("stat stdout: %w", err)
	}
	return fi.Mode()&os.ModeCharDevice != 0, nil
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
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create state directory: %w", err)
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

func removeSetupToken(root string) error {
	path := filepath.Join(root, "data", "setup-token")
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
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
