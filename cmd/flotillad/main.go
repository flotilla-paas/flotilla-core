// Command flotillad is the Flotilla control plane: a single static binary that
// runs the intent store, reconciler, execution backend, router and REST/SSE API.
package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/flotilla-paas/flotilla-core/internal/api"
	"github.com/flotilla-paas/flotilla-core/internal/backend"
	"github.com/flotilla-paas/flotilla-core/internal/build"
	"github.com/flotilla-paas/flotilla-core/internal/config"
	"github.com/flotilla-paas/flotilla-core/internal/crypto"
	"github.com/flotilla-paas/flotilla-core/internal/reconciler"
	"github.com/flotilla-paas/flotilla-core/internal/router"
	"github.com/flotilla-paas/flotilla-core/internal/store"
)

func main() {
	logger := log.New(os.Stdout, "flotillad ", log.LstdFlags|log.Lmsgprefix)
	logf := func(f string, a ...any) { logger.Printf(f, a...) }

	cfg := config.Default()
	logf("starting; root=%s listen=%s", cfg.Root, cfg.ListenAddr)

	// Intent store (SQLite behind the Store interface).
	st, err := store.Open(cfg.DBPath)
	if err != nil {
		logger.Fatalf("open store: %v", err)
	}
	defer st.Close()

	// Envelope-encryption sealer (master key file, 0600).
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

	// Execution backend (Docker).
	db, err := backend.NewDockerBackend(ng, logf)
	if err != nil {
		logger.Fatalf("docker backend: %v", err)
	}
	defer db.Close()

	// Build service + controller.
	bld := build.New()
	ctrl := reconciler.NewController(st, db, bld, sealer, ng, ingress, logf)
	ctrl.SetPublicSuffix(cfg.PublicSuffix)
	db.SetIntentResolver(ctrl.ResolveIntent)
	if err := ctrl.RecoverInterrupted(context.Background()); err != nil {
		logf("recover interrupted releases: %v", err)
	}

	// Reconcile loop (self-heal / drift correction).
	loop := reconciler.NewLoop(ctrl, 30*time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	loop.Start(ctx)
	defer loop.Stop()

	// HTTP API.
	srv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           api.New(ctrl).Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		logf("API listening on http://%s/api/v0", cfg.ListenAddr)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logger.Fatalf("http: %v", err)
		}
	}()

	// Graceful shutdown.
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
