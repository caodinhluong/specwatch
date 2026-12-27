//go:build integration

package db

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// newDatabase creates an empty database on the test server and drops it afterwards.
func newDatabase(t *testing.T) *pgxpool.Pool {
	t.Helper()
	ctx := context.Background()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		dsn = os.Getenv("DATABASE_URL")
	}
	if dsn == "" {
		dsn = "postgres://specwatch:specwatch_dev@localhost:5434/specwatch?sslmode=disable"
	}
	admin, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf("specwatch_migrate_%d", time.Now().UnixNano())
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatalf("create database: %v", err)
	}
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	pool, err := pgxpool.New(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Close()
		_, _ = admin.Exec(ctx, "DROP DATABASE "+name)
		admin.Close()
	})
	return pool
}

func mustExec(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

func queryText(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) string {
	t.Helper()
	var v string
	if err := pool.QueryRow(context.Background(), sql, args...).Scan(&v); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return v
}

const (
	suiteID = "10000000-0000-4000-8000-000000000001"
	runID   = "20000000-0000-4000-8000-000000000001"
	jobID   = "30000000-0000-4000-8000-000000000001"
)

func insertRun(t *testing.T, pool *pgxpool.Pool, runStatus, jobStatus string) {
	t.Helper()
	mustExec(t, pool, `INSERT INTO suites (id, name, slug, target_base_url) VALUES ($1, 'S', 's', 'http://x')`, suiteID)
	mustExec(t, pool, `INSERT INTO runs (id, suite_id, status) VALUES ($1, $2, $3)`, runID, suiteID, runStatus)
	mustExec(t, pool, `
		INSERT INTO job_executions (id, run_id, suite_id, shard_key, row_index, row_name, viewport_name, viewport_width, viewport_height, status)
		VALUES ($1, $2, $3, 'a__desktop', 0, 'a', 'desktop', 1280, 800, $4)`, jobID, runID, suiteID, jobStatus)
}

func TestIntegrationMigrateEmptyDatabase(t *testing.T) {
	pool := newDatabase(t)
	ctx := context.Background()

	// Several replicas starting together must apply each migration exactly once.
	errs := make(chan error, 4)
	for i := 0; i < cap(errs); i++ {
		go func() { errs <- RunMigrations(ctx, pool) }()
	}
	for i := 0; i < cap(errs); i++ {
		if err := <-errs; err != nil {
			t.Fatalf("concurrent start: %v", err)
		}
	}
	migrations, err := loadMigrations()
	if err != nil {
		t.Fatal(err)
	}
	if got := queryText(t, pool, `SELECT COUNT(*) || '/' || MAX(version) FROM schema_migrations`); got != fmt.Sprintf("%d/%d", len(migrations), len(migrations)) {
		t.Fatalf("schema_migrations = %s, want all %d recorded once", got, len(migrations))
	}

	insertRun(t, pool, "running", "running")
	for _, sql := range []string{
		`UPDATE job_executions SET status = 'abc'`,
		`UPDATE runs SET status = 'visual_diff'`,
		`INSERT INTO users (email, name, password_hash, role) VALUES ('a@b', 'A', 'x', 'superhero')`,
		`UPDATE suites SET webhook_format = 'teams'`,
		`INSERT INTO visual_baselines (suite_id, shard_key, current_version) VALUES ('` + suiteID + `', 'a__desktop', 1)`,
	} {
		if _, err := pool.Exec(ctx, sql); err == nil {
			t.Errorf("the database accepted: %s", sql)
		}
	}
}

func TestIntegrationMigrateDatabaseOfAnEarlierRelease(t *testing.T) {
	pool := newDatabase(t)
	ctx := context.Background()

	// Earlier releases ran exactly the first file and kept no record of it.
	initial, err := migrationFiles.ReadFile("migrations/0001_initial_schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, pool, string(initial))
	insertRun(t, pool, "running", "error")
	mustExec(t, pool, `INSERT INTO users (email, name, password_hash, role) VALUES ('a@b', 'A', 'x', 'root')`)
	// Shard "a" has a full history; shard "b" lost its version row and points at a job that no longer exists.
	mustExec(t, pool, `
		INSERT INTO visual_baselines (suite_id, shard_key, s3_key, width, height, current_version, approved_from_job_id) VALUES
			($1, 'a', 'baselines/s/a.png', 1280, 2400, 2, $2),
			($1, 'b', 'baselines/s/b.png', 390, 844, 3, gen_random_uuid())`, suiteID, jobID)
	mustExec(t, pool, `
		INSERT INTO baseline_versions (suite_id, shard_key, version_num, s3_key, width, height, approved_by, approved_from_job_id, note) VALUES
			($1, 'a', 1, 'baselines/s/a/v1.png', 1280, 2000, 'auto-bootstrap', $2, ''),
			($1, 'a', 2, 'baselines/s/a/v2.png', 1280, 2400, 'qa@example.com', $2, 'new header')`, suiteID, jobID)

	// Two diffs wait for a review: one ran against the baseline in force, one before that baseline was approved.
	for i, name := range []string{"fresh", "stale"} {
		mustExec(t, pool, `
			WITH run AS (INSERT INTO runs (suite_id, status) VALUES ($1, 'failed') RETURNING id)
			INSERT INTO job_executions (run_id, suite_id, shard_key, row_index, row_name, viewport_name, viewport_width, viewport_height, status, started_at)
			SELECT id, $1, 'a', $2, $3, 'desktop', 1280, 800, 'visual_diff', NOW() + make_interval(mins => $4) FROM run`,
			suiteID, i+1, name, 1-2*i)
	}

	if err := RunMigrations(ctx, pool); err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	if err := RunMigrations(ctx, pool); err != nil {
		t.Fatalf("second start: %v", err)
	}

	for sql, want := range map[string]string{
		`SELECT status FROM job_executions WHERE id = '` + jobID + `'`:             "failed",
		`SELECT status || ' ' || failed_jobs FROM runs WHERE id = '` + runID + `'`: "failed 1",
		`SELECT role FROM users`: "viewer",
		// A suite somebody tuned keeps its behaviour; only new ones get the absolute limit.
		`SELECT max_diff_pixels::text FROM suites`: "0",
		// The image in force before the upgrade is still the one in force after it.
		`SELECT string_agg(b.shard_key || '=v' || v.version_num || ':' || v.s3_key || ':' || v.height, ' ' ORDER BY b.shard_key)
		 FROM visual_baselines b JOIN baseline_versions v
		   ON v.suite_id = b.suite_id AND v.shard_key = b.shard_key AND v.version_num = b.current_version`: "a=v2:baselines/s/a.png:2400 b=v3:baselines/s/b.png:844",
		`SELECT s3_key || ' ' || note FROM baseline_versions WHERE shard_key = 'a' AND version_num = 1`:      "baselines/s/a/v1.png ",
		`SELECT approved_by || ' ' || note FROM baseline_versions WHERE shard_key = 'a' AND version_num = 2`: "qa@example.com new header",
		`SELECT string_agg(row_name || '=' || COALESCE(baseline_version::text, 'unknown'), ' ' ORDER BY row_index)
		 FROM job_executions WHERE status = 'visual_diff'`: "fresh=2 stale=unknown",
	} {
		if got := queryText(t, pool, sql); got != want {
			t.Errorf("%s\n got %q\nwant %q", sql, got, want)
		}
	}

	// Deleting a suite still removes everything below it, across the new foreign keys.
	mustExec(t, pool, `DELETE FROM suites`)
	if got := queryText(t, pool, `SELECT (SELECT COUNT(*) FROM visual_baselines) + (SELECT COUNT(*) FROM baseline_versions) + (SELECT COUNT(*) FROM job_executions) || ''`); got != "0" {
		t.Errorf("%s rows survived the suite", got)
	}
}
