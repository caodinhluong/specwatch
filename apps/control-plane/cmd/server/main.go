package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/caodinhluong/specwatch/control-plane/internal/api"
	"github.com/caodinhluong/specwatch/control-plane/internal/config"
	"github.com/caodinhluong/specwatch/control-plane/internal/db"
	"github.com/caodinhluong/specwatch/control-plane/internal/demo"
	"github.com/caodinhluong/specwatch/control-plane/internal/netguard"
	"github.com/caodinhluong/specwatch/control-plane/internal/queue"
	"github.com/caodinhluong/specwatch/control-plane/internal/storage"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("[specwatch-cp] Configuration error: %v", err)
	}
	ctx, cancelMain := context.WithCancel(context.Background())
	defer cancelMain()

	pool, err := db.ConnectAndMigrate(ctx, cfg.DatabaseURL)
	if err != nil {
		log.Fatalf("[specwatch-cp] DB startup error: %v", err)
	}
	defer pool.Close()

	store, err := storage.New(ctx, cfg.MinioEndpoint, cfg.MinioAccessKey, cfg.MinioSecretKey, cfg.MinioBucket, cfg.MinioUseSSL)
	if err != nil {
		log.Fatalf("[specwatch-cp] MinIO startup error: %v", err)
	}

	broker, err := queue.Connect(ctx, cfg.NatsURL)
	if err != nil {
		log.Fatalf("[specwatch-cp] NATS JetStream startup error: %v", err)
	}
	defer broker.Close()

	if err := api.EnsureBootstrapOwner(ctx, pool, cfg); err != nil {
		log.Fatalf("[specwatch-cp] %v", err)
	}

	if cfg.AutoSeed {
		log.Printf("[specwatch-cp] WARNING: AUTO_SEED=true — demo mode. Anyone who can reach this server can sign in as the demo owner. Never enable this on a shared or public deployment.")
		demoPassword, err := demo.RandomPassword()
		if err != nil {
			log.Fatalf("[specwatch-cp] demo seed: %v", err)
		}
		if err := demo.SeedDemoUsers(ctx, pool, demoPassword); err != nil {
			log.Printf("[specwatch-cp] Warning: demo user seed failed: %v", err)
		}
		if err := demo.SeedDemoSuites(ctx, pool, cfg.InternalBaseURL); err != nil {
			log.Printf("[specwatch-cp] Warning: demo suite seed failed: %v", err)
		}
	} else if n, err := demo.RetireDemoUsers(ctx, pool); err != nil {
		log.Fatalf("[specwatch-cp] retiring demo accounts: %v", err)
	} else if n > 0 {
		log.Printf("[specwatch-cp] Demo mode is off: disabled %d demo account(s). Create your own owner with BOOTSTRAP_OWNER_EMAIL if there is none.", n)
	}

	guard := netguard.NewPolicy(cfg.AllowedTargetHosts)
	srv := &api.Server{
		Pool:       pool,
		Broker:     broker,
		Store:      store,
		Cfg:        cfg,
		Guard:      guard,
		HTTPClient: guard.HTTPClient(8 * time.Second),
	}

	go srv.StartScheduler(ctx)
	go srv.StartReaper(ctx)

	httpServer := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           api.NewRouter(srv),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       120 * time.Second,
		// No WriteTimeout: /v1/events/stream is a long-lived SSE response.
	}

	go func() {
		log.Printf("[specwatch-cp] Go Control Plane v2.1 listening on :%s (bucket=%s, stream=%s, allowedTargetHosts=%v, signup=%v)",
			cfg.Port, cfg.MinioBucket, queue.StreamName, cfg.AllowedTargetHosts, cfg.AllowSignup)
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("[specwatch-cp] HTTP server error: %v", err)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop
	cancelMain()

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = httpServer.Shutdown(shutdownCtx)
	log.Println("[specwatch-cp] Shutdown complete.")
}
