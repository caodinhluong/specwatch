package config

import (
	"strings"
	"testing"
)

func setValidEnv(t *testing.T) {
	t.Helper()
	t.Setenv("JWT_SECRET", "unit-test-jwt-secret-0123456789abcdef")
	t.Setenv("WORKER_TOKEN", "unit-test-worker-token")
	t.Setenv("WEBHOOK_HMAC_SECRET", "unit-test-hmac-secret")
	t.Setenv("MINIO_ACCESS_KEY", "unit-access")
	t.Setenv("MINIO_SECRET_KEY", "unit-secret")
}

func TestLoadRefusesToStartWithoutSecrets(t *testing.T) {
	for _, key := range requiredSecrets {
		t.Run(key, func(t *testing.T) {
			setValidEnv(t)
			t.Setenv(key, "")
			_, err := Load()
			if err == nil {
				t.Fatalf("Load() succeeded with %s unset", key)
			}
			if !strings.Contains(err.Error(), key) {
				t.Fatalf("error should name the missing variable %s, got: %v", key, err)
			}
		})
	}
}

func TestLoadRejectsShortJWTSecret(t *testing.T) {
	setValidEnv(t)
	t.Setenv("JWT_SECRET", "too-short")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "JWT_SECRET") {
		t.Fatalf("expected JWT_SECRET length error, got %v", err)
	}
}

func TestLoadSafeDefaults(t *testing.T) {
	setValidEnv(t)
	t.Setenv("AUTO_SEED", "")
	t.Setenv("ALLOW_SIGNUP", "")
	t.Setenv("ALLOWED_TARGET_HOSTS", " control-plane , 127.0.0.1,")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load(): %v", err)
	}
	if cfg.AutoSeed {
		t.Error("AUTO_SEED must default to false")
	}
	if cfg.AllowSignup {
		t.Error("ALLOW_SIGNUP must default to false")
	}
	if len(cfg.AllowedTargetHosts) != 2 || cfg.AllowedTargetHosts[0] != "control-plane" || cfg.AllowedTargetHosts[1] != "127.0.0.1" {
		t.Errorf("unexpected allow-list: %#v", cfg.AllowedTargetHosts)
	}
	if cfg.JobLeaseSec <= 0 || cfg.JobMaxRuntimeSec <= cfg.JobLeaseSec {
		t.Errorf("job lease settings are inconsistent: %+v", cfg)
	}
}

func TestLoadBootstrapOwnerRequiresBothFields(t *testing.T) {
	setValidEnv(t)
	t.Setenv("BOOTSTRAP_OWNER_EMAIL", "ops@example.com")
	t.Setenv("BOOTSTRAP_OWNER_PASSWORD", "")
	if _, err := Load(); err == nil {
		t.Fatal("expected error when only BOOTSTRAP_OWNER_EMAIL is set")
	}
	t.Setenv("BOOTSTRAP_OWNER_PASSWORD", "short")
	if _, err := Load(); err == nil {
		t.Fatal("expected error for a short bootstrap password")
	}
	t.Setenv("BOOTSTRAP_OWNER_PASSWORD", "a-long-enough-passphrase")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load(): %v", err)
	}
	if cfg.BootstrapOwnerEmail != "ops@example.com" {
		t.Fatalf("unexpected bootstrap email %q", cfg.BootstrapOwnerEmail)
	}
}
