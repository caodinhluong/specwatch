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
	ddl := `
	CREATE EXTENSION IF NOT EXISTS pgcrypto;

	CREATE TABLE IF NOT EXISTS suites (
		id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
		name TEXT NOT NULL,
		slug TEXT NOT NULL UNIQUE,
		description TEXT NOT NULL DEFAULT '',
		target_base_url TEXT NOT NULL,
		steps_json JSONB NOT NULL DEFAULT '[]'::jsonb,
		dataset_json JSONB NOT NULL DEFAULT '[]'::jsonb,
		viewports_json JSONB NOT NULL DEFAULT '[]'::jsonb,
		diff_threshold_pct REAL NOT NULL DEFAULT 0.5,
		created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
		updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
	);

	CREATE TABLE IF NOT EXISTS runs (
		id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
		suite_id UUID NOT NULL REFERENCES suites(id) ON DELETE CASCADE,
		trigger_source TEXT NOT NULL DEFAULT 'manual',
		git_sha TEXT NOT NULL DEFAULT '',
		git_branch TEXT NOT NULL DEFAULT 'main',
		target_override_url TEXT NOT NULL DEFAULT '',
		status TEXT NOT NULL DEFAULT 'queued',
		total_jobs INTEGER NOT NULL DEFAULT 0,
		passed_jobs INTEGER NOT NULL DEFAULT 0,
		failed_jobs INTEGER NOT NULL DEFAULT 0,
		visual_diffs_count INTEGER NOT NULL DEFAULT 0,
		started_at TIMESTAMPTZ,
		finished_at TIMESTAMPTZ,
		created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
	);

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
		assertions_json JSONB NOT NULL DEFAULT '[]'::jsonb,
		console_errors_json JSONB NOT NULL DEFAULT '[]'::jsonb,
		network_errors_json JSONB NOT NULL DEFAULT '[]'::jsonb,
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

	CREATE TABLE IF NOT EXISTS visual_baselines (
		id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
		suite_id UUID NOT NULL REFERENCES suites(id) ON DELETE CASCADE,
		shard_key TEXT NOT NULL,
		s3_key TEXT NOT NULL,
		width INTEGER NOT NULL DEFAULT 0,
		height INTEGER NOT NULL DEFAULT 0,
		approved_from_job_id UUID,
		updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
		UNIQUE (suite_id, shard_key)
	);

	CREATE INDEX IF NOT EXISTS runs_suite_created_idx ON runs (suite_id, created_at DESC);
	CREATE INDEX IF NOT EXISTS jobs_run_idx ON job_executions (run_id, row_index, viewport_name);
	`
	_, err := pool.Exec(ctx, ddl)
	if err != nil {
		return fmt.Errorf("run migrations: %w", err)
	}
	return nil
}
