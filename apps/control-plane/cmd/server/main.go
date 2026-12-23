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
	"github.com/caodinhluong/specwatch/control-plane/internal/queue"
	"github.com/caodinhluong/specwatch/control-plane/internal/storage"
)

func main() {
	cfg := config.Load()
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

	if cfg.AutoSeed {
		if err := demo.SeedDemoSuites(ctx, pool, cfg.InternalBaseURL); err != nil {
			log.Printf("[specwatch-cp] Warning: auto-seed failed: %v", err)
		}
	}

	srv := &api.Server{
		Pool:   pool,
		Broker: broker,
		Store:  store,
		Cfg:    cfg,
	}

	go srv.StartScheduler(ctx)

	httpServer := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           api.NewRouter(srv),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		log.Printf("[specwatch-cp] Go Control Plane v2.0 listening on :%s (bucket=%s, stream=%s)", cfg.Port, cfg.MinioBucket, queue.StreamName)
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
