package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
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
	MetricsAddr         string // where /metrics is served; empty turns it off
	AutoSeed            bool

	// AllowSignup opens POST /v1/auth/register. New accounts always start as read-only viewers.
	AllowSignup bool
	// BootstrapOwnerEmail/Password create the first owner account at startup when no such user exists.
	BootstrapOwnerEmail    string
	BootstrapOwnerPassword string
	// AllowedTargetHosts lists internal hosts that suite targets and webhooks may reach despite resolving
	// to private addresses. Everything else must be a public http(s) destination.
	AllowedTargetHosts []string
	// AllowedOrigins is the CORS allow-list for the dashboard. Empty means "*" (no credentials are sent
	// via cookies, the API is bearer-token only).
	AllowedOrigins []string
	// TrustedProxyHops is the number of reverse proxies in front of the API that append to X-Forwarded-For.
	// 0 means callers connect directly and the header is ignored.
	TrustedProxyHops int
	// ArtifactURLTTLSec is the signing window of screenshot URLs: each URL is valid for one to two windows.
	ArtifactURLTTLSec int

	// Job lifecycle (see internal/api/reaper.go).
	JobLeaseSec           int // a running job must renew its lease within this window
	JobMaxRuntimeSec      int // leases are not renewed past this age; the job is then reclaimed
	JobOrphanGraceSec     int // wait this long after a lease expires for JetStream redelivery before re-queueing
	JobQueuedRepublishSec int // re-publish a job that has sat in "queued" this long without being started
	JobMaxPublishes       int // give up (fail the job) after this many publishes
	ReaperTickSec         int
}

// requiredSecrets must be supplied by the operator. There are deliberately no fallbacks: a control plane that
// boots with a well-known signing key lets anyone mint an owner token.
var requiredSecrets = []string{
	"JWT_SECRET",
	"WORKER_TOKEN",
	"WEBHOOK_HMAC_SECRET",
	"MINIO_ACCESS_KEY",
	"MINIO_SECRET_KEY",
}

const minJWTSecretLen = 32

// Load reads configuration from the environment and fails when a required secret is missing or too weak.
func Load() (Config, error) {
	var missing []string
	for _, key := range requiredSecrets {
		if strings.TrimSpace(os.Getenv(key)) == "" {
			missing = append(missing, key)
		}
	}
	if len(missing) > 0 {
		return Config{}, fmt.Errorf("missing required environment variables: %s (run `make env` to generate a local .env)", strings.Join(missing, ", "))
	}
	if n := len(os.Getenv("JWT_SECRET")); n < minJWTSecretLen {
		return Config{}, fmt.Errorf("JWT_SECRET must be at least %d characters, got %d", minJWTSecretLen, n)
	}

	cfg := Config{
		Port:                getEnv("PORT", "8080"),
		DatabaseURL:         getEnv("DATABASE_URL", "postgres://specwatch:specwatch_dev@localhost:5434/specwatch?sslmode=disable"),
		NatsURL:             getEnv("NATS_URL", "nats://localhost:4222"),
		MinioEndpoint:       getEnv("MINIO_ENDPOINT", "localhost:9000"),
		MinioAccessKey:      os.Getenv("MINIO_ACCESS_KEY"),
		MinioSecretKey:      os.Getenv("MINIO_SECRET_KEY"),
		MinioBucket:         getEnv("MINIO_BUCKET", "specwatch-artifacts"),
		MinioUseSSL:         getEnv("MINIO_USE_SSL", "false") == "true",
		InternalBaseURL:     getEnv("INTERNAL_BASE_URL", "http://localhost:8080"),
		WebhookHMACSecret:   os.Getenv("WEBHOOK_HMAC_SECRET"),
		JWTSecret:           os.Getenv("JWT_SECRET"),
		JWTExpiresInSec:     getEnvInt("JWT_EXPIRES_IN_SEC", 900),
		RefreshExpiresInSec: getEnvInt("REFRESH_EXPIRES_IN_SEC", 604800),
		WorkerToken:         os.Getenv("WORKER_TOKEN"),
		SchedulerTickSec:    getEnvInt("SCHEDULER_TICK_SEC", 30),
		MetricsAddr:         os.Getenv("METRICS_ADDR"),
		AutoSeed:            getEnv("AUTO_SEED", "false") == "true",

		AllowSignup:            getEnv("ALLOW_SIGNUP", "false") == "true",
		BootstrapOwnerEmail:    strings.ToLower(strings.TrimSpace(os.Getenv("BOOTSTRAP_OWNER_EMAIL"))),
		BootstrapOwnerPassword: os.Getenv("BOOTSTRAP_OWNER_PASSWORD"),
		AllowedTargetHosts:     splitList(os.Getenv("ALLOWED_TARGET_HOSTS")),
		AllowedOrigins:         splitList(os.Getenv("ALLOWED_ORIGINS")),
		TrustedProxyHops:       getEnvInt("TRUSTED_PROXY_HOPS", 0),
		ArtifactURLTTLSec:      getEnvInt("ARTIFACT_URL_TTL_SEC", 300),

		JobLeaseSec:           getEnvInt("JOB_LEASE_SEC", 60),
		JobMaxRuntimeSec:      getEnvInt("JOB_MAX_RUNTIME_SEC", 600),
		JobOrphanGraceSec:     getEnvInt("JOB_ORPHAN_GRACE_SEC", 150),
		JobQueuedRepublishSec: getEnvInt("JOB_QUEUED_REPUBLISH_SEC", 600),
		JobMaxPublishes:       getEnvInt("JOB_MAX_PUBLISHES", 3),
		ReaperTickSec:         getEnvInt("REAPER_TICK_SEC", 30),
	}

	if (cfg.BootstrapOwnerEmail == "") != (cfg.BootstrapOwnerPassword == "") {
		return Config{}, fmt.Errorf("BOOTSTRAP_OWNER_EMAIL and BOOTSTRAP_OWNER_PASSWORD must be set together")
	}
	if cfg.BootstrapOwnerPassword != "" && len(cfg.BootstrapOwnerPassword) < 12 {
		return Config{}, fmt.Errorf("BOOTSTRAP_OWNER_PASSWORD must be at least 12 characters")
	}
	return cfg, nil
}

func splitList(raw string) []string {
	out := []string{}
	for _, part := range strings.Split(raw, ",") {
		if t := strings.TrimSpace(part); t != "" {
			out = append(out, t)
		}
	}
	return out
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
