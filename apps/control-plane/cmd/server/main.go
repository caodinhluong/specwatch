package main

import (
	"context"
	"errors"
	"log/slog"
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
	"github.com/caodinhluong/specwatch/control-plane/internal/telemetry"
)

func fatal(msg string, err error) {
	slog.Error(msg, "error", err)
	os.Exit(1)
}

func main() {
	logger := telemetry.NewLogger(os.Stdout)
	slog.SetDefault(logger)

	cfg, err := config.Load()
	if err != nil {
		fatal("invalid configuration", err)
	}
	ctx, cancelMain := context.WithCancel(context.Background())
	defer cancelMain()

	pool, err := db.ConnectAndMigrate(ctx, cfg.DatabaseURL)
	if err != nil {
		fatal("database is not available", err)
	}
	defer pool.Close()

	store, err := storage.New(ctx, cfg.MinioEndpoint, cfg.MinioAccessKey, cfg.MinioSecretKey, cfg.MinioBucket, cfg.MinioUseSSL)
	if err != nil {
		fatal("object storage is not available", err)
	}

	broker, err := queue.Connect(ctx, cfg.NatsURL)
	if err != nil {
		fatal("NATS JetStream is not available", err)
	}
	defer broker.Close()

	if err := api.EnsureBootstrapOwner(ctx, pool, cfg); err != nil {
		fatal("creating the bootstrap owner failed", err)
	}

	if cfg.AutoSeed {
		slog.Warn("AUTO_SEED=true: demo mode. Anyone who can reach this server can sign in as the demo owner. Never enable this on a shared or public deployment.")
		demoPassword, err := demo.RandomPassword()
		if err != nil {
			fatal("seeding demo data failed", err)
		}
		if err := demo.SeedDemoUsers(ctx, pool, demoPassword); err != nil {
			slog.Error("seeding demo users failed", "error", err)
		}
		if err := demo.SeedDemoSuites(ctx, pool, cfg.InternalBaseURL); err != nil {
			slog.Error("seeding demo suites failed", "error", err)
		}
	} else if n, err := demo.RetireDemoUsers(ctx, pool); err != nil {
		fatal("retiring demo accounts failed", err)
	} else if n > 0 {
		slog.Warn("demo mode is off: disabled the demo accounts; create your own owner with BOOTSTRAP_OWNER_EMAIL if there is none", "accounts", n)
	}

	guard := netguard.NewPolicy(cfg.AllowedTargetHosts)
	srv := &api.Server{
		Pool:       pool,
		Broker:     broker,
		Store:      store,
		Cfg:        cfg,
		Guard:      guard,
		HTTPClient: guard.HTTPClient(8 * time.Second),
		Stopping:   ctx.Done(),
	}

	go srv.StartScheduler(ctx)
	go srv.StartReaper(ctx)

	httpServer := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           api.NewRouter(srv),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       120 * time.Second,
		ErrorLog:          slog.NewLogLogger(logger.Handler(), slog.LevelWarn),
		// No WriteTimeout: /v1/events/stream is a long-lived SSE response.
	}

	servers := []*http.Server{httpServer}
	if cfg.MetricsAddr != "" {
		servers = append(servers, &http.Server{
			Addr: cfg.MetricsAddr, Handler: srv.MetricsHandler(), ReadHeaderTimeout: 10 * time.Second,
			ErrorLog: httpServer.ErrorLog,
		})
	}
	for _, server := range servers {
		go func() {
			if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				fatal("HTTP server failed on "+server.Addr, err)
			}
		}()
	}
	slog.Info("control plane started", "version", api.Version, "port", cfg.Port, "metricsAddr", cfg.MetricsAddr,
		"bucket", cfg.MinioBucket, "stream", queue.StreamName, "allowedTargetHosts", cfg.AllowedTargetHosts, "signup", cfg.AllowSignup)

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop
	cancelMain()

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, server := range servers {
		if err := server.Shutdown(shutdownCtx); err != nil {
			slog.Warn("requests were cut off by the shutdown", "addr", server.Addr, "error", err)
		}
	}
	slog.Info("shutdown complete")
}
