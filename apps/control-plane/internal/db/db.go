package db

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
)

func ConnectAndMigrate(ctx context.Context, databaseURL string) (*pgxpool.Pool, error) {
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		return nil, fmt.Errorf("pgxpool.New: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("db ping: %w", err)
	}
	if err := RunMigrations(ctx, pool); err != nil {
		pool.Close()
		return nil, err
	}
	return pool, nil
}

func RunMigrations(ctx context.Context, pool *pgxpool.Pool) error {
	// The whole script runs as one implicit transaction; the advisory lock serialises replicas (and parallel
	// test binaries) that start at the same moment.
	ddl := `
	SELECT pg_advisory_xact_lock(727274001);

	CREATE EXTENSION IF NOT EXISTS pgcrypto;

	CREATE TABLE IF NOT EXISTS users (
		id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
		email TEXT NOT NULL UNIQUE,
		name TEXT NOT NULL,
		password_hash TEXT NOT NULL,
		role TEXT NOT NULL DEFAULT 'viewer',
		created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
	);

	ALTER TABLE users ALTER COLUMN role SET DEFAULT 'viewer';

	CREATE TABLE IF NOT EXISTS suites (
		id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
		name TEXT NOT NULL,
		slug TEXT NOT NULL UNIQUE,
		description TEXT NOT NULL DEFAULT '',
		target_base_url TEXT NOT NULL,
		steps_json JSONB NOT NULL DEFAULT '[]'::jsonb,
		dataset_json JSONB NOT NULL DEFAULT '[]'::jsonb,
		viewports_json JSONB NOT NULL DEFAULT '[]'::jsonb,
		mask_selectors_json JSONB NOT NULL DEFAULT '[]'::jsonb,
		diff_threshold_pct REAL NOT NULL DEFAULT 0.5,
		max_retries INTEGER NOT NULL DEFAULT 0,
		schedule_interval_min INTEGER NOT NULL DEFAULT 0,
		webhook_url TEXT NOT NULL DEFAULT '',
		webhook_format TEXT NOT NULL DEFAULT 'generic',
		webhook_secret TEXT NOT NULL DEFAULT '',
		last_scheduled_at TIMESTAMPTZ,
		created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
		updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
	);

	ALTER TABLE suites ADD COLUMN IF NOT EXISTS mask_selectors_json JSONB NOT NULL DEFAULT '[]'::jsonb;
	ALTER TABLE suites ADD COLUMN IF NOT EXISTS max_retries INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE suites ADD COLUMN IF NOT EXISTS schedule_interval_min INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE suites ADD COLUMN IF NOT EXISTS webhook_url TEXT NOT NULL DEFAULT '';
	ALTER TABLE suites ADD COLUMN IF NOT EXISTS webhook_format TEXT NOT NULL DEFAULT 'generic';
	ALTER TABLE suites ADD COLUMN IF NOT EXISTS webhook_secret TEXT NOT NULL DEFAULT '';
	ALTER TABLE suites ADD COLUMN IF NOT EXISTS last_scheduled_at TIMESTAMPTZ;

	CREATE TABLE IF NOT EXISTS runs (
		id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
		suite_id UUID NOT NULL REFERENCES suites(id) ON DELETE CASCADE,
		parent_run_id UUID REFERENCES runs(id) ON DELETE SET NULL,
		trigger_source TEXT NOT NULL DEFAULT 'manual',
		git_sha TEXT NOT NULL DEFAULT '',
		git_branch TEXT NOT NULL DEFAULT 'main',
		target_override_url TEXT NOT NULL DEFAULT '',
		status TEXT NOT NULL DEFAULT 'queued',
		total_jobs INTEGER NOT NULL DEFAULT 0,
		passed_jobs INTEGER NOT NULL DEFAULT 0,
		failed_jobs INTEGER NOT NULL DEFAULT 0,
		visual_diffs_count INTEGER NOT NULL DEFAULT 0,
		flaky_jobs INTEGER NOT NULL DEFAULT 0,
		started_at TIMESTAMPTZ,
		finished_at TIMESTAMPTZ,
		cancelled_at TIMESTAMPTZ,
		created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
	);

	ALTER TABLE runs ADD COLUMN IF NOT EXISTS parent_run_id UUID REFERENCES runs(id) ON DELETE SET NULL;
	ALTER TABLE runs ADD COLUMN IF NOT EXISTS flaky_jobs INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE runs ADD COLUMN IF NOT EXISTS cancelled_at TIMESTAMPTZ;
	-- Per-run variable overrides, kept so "retry failed shards" re-runs with the same inputs.
	ALTER TABLE runs ADD COLUMN IF NOT EXISTS var_overrides_json JSONB NOT NULL DEFAULT '{}'::jsonb;

	CREATE TABLE IF NOT EXISTS job_executions (
		id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
		run_id UUID NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
		suite_id UUID NOT NULL REFERENCES suites(id) ON DELETE CASCADE,
		shard_key TEXT NOT NULL,
		row_index INTEGER NOT NULL,
		row_name TEXT NOT NULL,
		row_vars_json JSONB NOT NULL DEFAULT '{}'::jsonb,
		viewport_name TEXT NOT NULL,
		viewport_width INTEGER NOT NULL,
		viewport_height INTEGER NOT NULL,
		status TEXT NOT NULL DEFAULT 'queued',
		duration_ms INTEGER NOT NULL DEFAULT 0,
		attempt_count INTEGER NOT NULL DEFAULT 1,
		is_flaky BOOLEAN NOT NULL DEFAULT FALSE,
		assertions_json JSONB NOT NULL DEFAULT '[]'::jsonb,
		console_errors_json JSONB NOT NULL DEFAULT '[]'::jsonb,
		network_errors_json JSONB NOT NULL DEFAULT '[]'::jsonb,
		metrics_json JSONB NOT NULL DEFAULT '{}'::jsonb,
		masked_boxes_json JSONB NOT NULL DEFAULT '[]'::jsonb,
		baseline_s3_key TEXT NOT NULL DEFAULT '',
		actual_s3_key TEXT NOT NULL DEFAULT '',
		diff_s3_key TEXT NOT NULL DEFAULT '',
		diff_pixels INTEGER NOT NULL DEFAULT 0,
		total_pixels INTEGER NOT NULL DEFAULT 0,
		diff_ratio_pct REAL NOT NULL DEFAULT 0,
		error_message TEXT NOT NULL DEFAULT '',
		worker_id TEXT NOT NULL DEFAULT '',
		started_at TIMESTAMPTZ,
		finished_at TIMESTAMPTZ,
		created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
	);

	ALTER TABLE job_executions ADD COLUMN IF NOT EXISTS attempt_count INTEGER NOT NULL DEFAULT 1;
	ALTER TABLE job_executions ADD COLUMN IF NOT EXISTS is_flaky BOOLEAN NOT NULL DEFAULT FALSE;
	ALTER TABLE job_executions ADD COLUMN IF NOT EXISTS metrics_json JSONB NOT NULL DEFAULT '{}'::jsonb;
	ALTER TABLE job_executions ADD COLUMN IF NOT EXISTS masked_boxes_json JSONB NOT NULL DEFAULT '[]'::jsonb;

	-- Dispatch bookkeeping. The job row doubles as its own outbox record: message_json is written in the same
	-- transaction that creates the run, last_published_at stays NULL until JetStream has accepted the message,
	-- and the reaper (internal/api/reaper.go) publishes whatever is still NULL.
	ALTER TABLE job_executions ADD COLUMN IF NOT EXISTS message_json JSONB;
	ALTER TABLE job_executions ADD COLUMN IF NOT EXISTS publish_count INTEGER NOT NULL DEFAULT 1;
	ALTER TABLE job_executions ADD COLUMN IF NOT EXISTS last_published_at TIMESTAMPTZ;
	-- A running job holds a lease that its worker renews; an expired lease means the worker is gone.
	ALTER TABLE job_executions ADD COLUMN IF NOT EXISTS lease_expires_at TIMESTAMPTZ;
	-- Real pixel size of the captured screenshot (a full-page capture is usually taller than the viewport).
	ALTER TABLE job_executions ADD COLUMN IF NOT EXISTS image_width INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE job_executions ADD COLUMN IF NOT EXISTS image_height INTEGER NOT NULL DEFAULT 0;

	-- Rows created before the outbox columns existed were published by the old code path.
	UPDATE job_executions SET last_published_at = created_at
	WHERE last_published_at IS NULL AND message_json IS NULL;

	CREATE TABLE IF NOT EXISTS visual_baselines (
		id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
		suite_id UUID NOT NULL REFERENCES suites(id) ON DELETE CASCADE,
		shard_key TEXT NOT NULL,
		s3_key TEXT NOT NULL,
		width INTEGER NOT NULL DEFAULT 0,
		height INTEGER NOT NULL DEFAULT 0,
		current_version INTEGER NOT NULL DEFAULT 1,
		approved_from_job_id UUID,
		updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
		UNIQUE (suite_id, shard_key)
	);

	ALTER TABLE visual_baselines ADD COLUMN IF NOT EXISTS current_version INTEGER NOT NULL DEFAULT 1;

	CREATE TABLE IF NOT EXISTS baseline_versions (
		id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
		suite_id UUID NOT NULL REFERENCES suites(id) ON DELETE CASCADE,
		shard_key TEXT NOT NULL,
		version_num INTEGER NOT NULL,
		s3_key TEXT NOT NULL,
		width INTEGER NOT NULL DEFAULT 0,
		height INTEGER NOT NULL DEFAULT 0,
		approved_by TEXT NOT NULL DEFAULT 'system',
		approved_from_job_id UUID,
		note TEXT NOT NULL DEFAULT '',
		created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
		UNIQUE (suite_id, shard_key, version_num)
	);

	CREATE TABLE IF NOT EXISTS worker_heartbeats (
		worker_id TEXT PRIMARY KEY,
		hostname TEXT NOT NULL DEFAULT '',
		chromium_version TEXT NOT NULL DEFAULT '',
		concurrency INTEGER NOT NULL DEFAULT 1,
		in_flight INTEGER NOT NULL DEFAULT 0,
		completed_jobs INTEGER NOT NULL DEFAULT 0,
		last_seen_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
	);

	CREATE TABLE IF NOT EXISTS webhook_deliveries (
		id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
		suite_id UUID NOT NULL REFERENCES suites(id) ON DELETE CASCADE,
		run_id UUID REFERENCES runs(id) ON DELETE SET NULL,
		event_type TEXT NOT NULL,
		target_url TEXT NOT NULL,
		format TEXT NOT NULL DEFAULT 'generic',
		status TEXT NOT NULL DEFAULT 'delivered',
		http_status INTEGER NOT NULL DEFAULT 0,
		latency_ms INTEGER NOT NULL DEFAULT 0,
		error_message TEXT NOT NULL DEFAULT '',
		created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
	);

	CREATE TABLE IF NOT EXISTS audit_logs (
		id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
		actor_email TEXT NOT NULL,
		action TEXT NOT NULL,
		target_type TEXT NOT NULL DEFAULT '',
		target_id TEXT NOT NULL DEFAULT '',
		metadata_json JSONB NOT NULL DEFAULT '{}'::jsonb,
		created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
	);

	CREATE INDEX IF NOT EXISTS runs_suite_created_idx ON runs (suite_id, created_at DESC);
	CREATE INDEX IF NOT EXISTS jobs_run_idx ON job_executions (run_id, row_index, viewport_name);
	CREATE INDEX IF NOT EXISTS jobs_suite_shard_idx ON job_executions (suite_id, shard_key, created_at DESC);
	CREATE INDEX IF NOT EXISTS baseline_versions_lookup_idx ON baseline_versions (suite_id, shard_key, version_num DESC);
	CREATE INDEX IF NOT EXISTS webhook_deliveries_suite_idx ON webhook_deliveries (suite_id, created_at DESC);
	CREATE INDEX IF NOT EXISTS audit_logs_created_idx ON audit_logs (created_at DESC);
	CREATE INDEX IF NOT EXISTS jobs_active_idx ON job_executions (status) WHERE status IN ('queued', 'running');

	-- One job per shard per run. Databases that already contain duplicates keep working: the index is skipped
	-- with a warning instead of blocking startup, and ExpandMatrix now refuses to create new duplicates.
	DO $$
	BEGIN
		CREATE UNIQUE INDEX IF NOT EXISTS jobs_run_shard_uidx ON job_executions (run_id, shard_key);
	EXCEPTION WHEN unique_violation THEN
		RAISE WARNING 'specwatch: duplicate (run_id, shard_key) rows exist; unique index jobs_run_shard_uidx not created';
	END
	$$;
	`
	_, err := pool.Exec(ctx, ddl)
	if err != nil {
		return fmt.Errorf("run migrations: %w", err)
	}
	return nil
}
