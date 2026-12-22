package config

import "os"

type Config struct {
	Port              string
	DatabaseURL       string
	NatsURL           string
	MinioEndpoint     string
	MinioAccessKey    string
	MinioSecretKey    string
	MinioBucket       string
	MinioUseSSL       bool
	InternalBaseURL   string
	WebhookHMACSecret string
	AutoSeed          bool
}

func Load() Config {
	return Config{
		Port:              getEnv("PORT", "8080"),
		DatabaseURL:       getEnv("DATABASE_URL", "postgres://specwatch:specwatch_dev@localhost:5434/specwatch?sslmode=disable"),
		NatsURL:           getEnv("NATS_URL", "nats://localhost:4222"),
		MinioEndpoint:     getEnv("MINIO_ENDPOINT", "localhost:9000"),
		MinioAccessKey:    getEnv("MINIO_ACCESS_KEY", "specwatch"),
		MinioSecretKey:    getEnv("MINIO_SECRET_KEY", "specwatch_secret"),
		MinioBucket:       getEnv("MINIO_BUCKET", "specwatch-artifacts"),
		MinioUseSSL:       getEnv("MINIO_USE_SSL", "false") == "true",
		InternalBaseURL:   getEnv("INTERNAL_BASE_URL", "http://localhost:8080"),
		WebhookHMACSecret: getEnv("WEBHOOK_HMAC_SECRET", "specwatch-dev-hmac-secret"),
		AutoSeed:          getEnv("AUTO_SEED", "true") == "true",
	}
}

func getEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
