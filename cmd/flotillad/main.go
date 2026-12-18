package main

import (
	"context"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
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
			log.Print("usage: flotillad [reset-password <new-password>]")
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
		logf("no admin configured; one-time setup token: %s", token)
		logf("complete first-run setup with POST /api/v1/setup")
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
	ac.CookieDomain = cfg.CookieDomain
	ac.ConsoleOrigin = cfg.ConsoleOrigin
	ac.AllowedOrigins = cfg.CORSOrigins
	ac.SecureCookies = true
	ac.AllowInsecureCookies = listenIsLoopback(cfg.ListenAddr)
	return ac
}

func listenIsLoopback(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	ip := net.ParseIP(strings.Trim(strings.TrimSpace(host), "[]"))
	return ip != nil && ip.IsLoopback()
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
	if len(args) > 0 && args[0] != "" {
		password = args[0]
	}
	if password == "" {
		logger.Fatal("usage: flotillad reset-password <new-password> (or set FLOTILLA_RESET_PASSWORD)")
	}
	svc := auth.New(st, makeAuthConfig(cfg))
	if err := svc.ResetPassword(context.Background(), password); err != nil {
		logger.Fatalf("reset password: %v", err)
	}
	logger.Print("admin password reset; all sessions and API tokens revoked")
}
