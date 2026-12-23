package config

import (
	"os"
	"strconv"
)

type Config struct {
	Port                string
	DatabaseURL         string
	NatsURL             string
	MinioEndpoint       string
	MinioAccessKey      string
	MinioSecretKey      string
	MinioBucket         string
	MinioUseSSL         bool
	InternalBaseURL     string
	WebhookHMACSecret   string
	JWTSecret           string
	JWTExpiresInSec     int
	RefreshExpiresInSec int
	WorkerToken         string
	SchedulerTickSec    int
	AutoSeed            bool
}

func Load() Config {
	return Config{
		Port:                getEnv("PORT", "8080"),
		DatabaseURL:         getEnv("DATABASE_URL", "postgres://specwatch:specwatch_dev@localhost:5434/specwatch?sslmode=disable"),
		NatsURL:             getEnv("NATS_URL", "nats://localhost:4222"),
		MinioEndpoint:       getEnv("MINIO_ENDPOINT", "localhost:9000"),
		MinioAccessKey:      getEnv("MINIO_ACCESS_KEY", "specwatch"),
		MinioSecretKey:      getEnv("MINIO_SECRET_KEY", "specwatch_secret"),
		MinioBucket:         getEnv("MINIO_BUCKET", "specwatch-artifacts"),
		MinioUseSSL:         getEnv("MINIO_USE_SSL", "false") == "true",
		InternalBaseURL:     getEnv("INTERNAL_BASE_URL", "http://localhost:8080"),
		WebhookHMACSecret:   getEnv("WEBHOOK_HMAC_SECRET", "specwatch-dev-hmac-secret"),
		JWTSecret:           getEnv("JWT_SECRET", "specwatch-dev-jwt-secret-change-me"),
		JWTExpiresInSec:     getEnvInt("JWT_EXPIRES_IN_SEC", 86400),
		RefreshExpiresInSec: getEnvInt("REFRESH_EXPIRES_IN_SEC", 604800),
		WorkerToken:         getEnv("WORKER_TOKEN", "specwatch-dev-worker-token"),
		SchedulerTickSec:    getEnvInt("SCHEDULER_TICK_SEC", 30),
		AutoSeed:            getEnv("AUTO_SEED", "true") == "true",
	}
}

func getEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func getEnvInt(key string, fallback int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	return fallback
}
