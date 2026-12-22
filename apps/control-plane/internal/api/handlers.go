package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/caodinhluong/specwatch/control-plane/internal/config"
	"github.com/caodinhluong/specwatch/control-plane/internal/demo"
	"github.com/caodinhluong/specwatch/control-plane/internal/matrix"
	"github.com/caodinhluong/specwatch/control-plane/internal/queue"
	"github.com/caodinhluong/specwatch/control-plane/internal/storage"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Server struct {
	Pool   *pgxpool.Pool
	Broker *queue.Broker
	Store  *storage.Store
	Cfg    config.Config
}

func NewRouter(s *Server) http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.Recoverer)
	r.Use(corsMiddleware)

	r.Get("/health", s.handleHealth)
	r.Get("/demo-target", demo.ServeDemoTarget)

	r.Route("/v1", func(r chi.Router) {
		r.Get("/suites", s.handleListSuites)
		r.Post("/suites", s.handleCreateSuite)
		r.Get("/suites/{id}", s.handleGetSuite)
		r.Delete("/suites/{id}", s.handleDeleteSuite)
		r.Post("/suites/{id}/runs", s.handleTriggerRun)

		r.Get("/runs", s.handleListRuns)
		r.Get("/runs/{id}", s.handleGetRun)

		r.Post("/jobs/{id}/approve-baseline", s.handleApproveBaseline)

		r.Post("/internal/jobs/{id}/start", s.handleJobStart)
		r.Post("/internal/jobs/{id}/complete", s.handleJobComplete)

		r.Post("/webhooks/ci", s.handleCIWebhook)

		r.Get("/artifacts/*", s.handleServeArtifact)
	})

	return r
}

func corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PATCH, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-SpecWatch-Signature-256")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()

	if err := s.Pool.Ping(ctx); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"status": "degraded", "postgres": err.Error()})
		return
	}
	natsStats, err := s.Broker.StreamStats(ctx)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"status": "degraded", "nats": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":    "ok",
		"postgres":  "connected",
		"jetstream": natsStats,
		"minio":     s.Store.Bucket,
		"timestamp": time.Now().UTC().Format(time.RFC3339),
	})
}

type suiteDTO struct {
	ID               string              `json:"id"`
	Name             string              `json:"name"`
	Slug             string              `json:"slug"`
	Description      string              `json:"description"`
	TargetBaseURL    string              `json:"targetBaseUrl"`
	Steps            []matrix.Step       `json:"steps"`
	Dataset          []matrix.DatasetRow `json:"dataset"`
	Viewports        []matrix.Viewport   `json:"viewports"`
	DiffThresholdPct float64             `json:"diffThresholdPct"`
	CreatedAt        time.Time           `json:"createdAt"`
	RunCount         int                 `json:"runCount,omitempty"`
	BaselineCount    int                 `json:"baselineCount,omitempty"`
}

func (s *Server) handleListSuites(w http.ResponseWriter, r *http.Request) {
	rows, err := s.Pool.Query(r.Context(), `
		SELECT s.id, s.name, s.slug, s.description, s.target_base_url,
		       s.steps_json, s.dataset_json, s.viewports_json, s.diff_threshold_pct, s.created_at,
		       (SELECT COUNT(*)::int FROM runs r WHERE r.suite_id = s.id) AS run_count,
		       (SELECT COUNT(*)::int FROM visual_baselines vb WHERE vb.suite_id = s.id) AS baseline_count
		FROM suites s
		ORDER BY s.created_at ASC`)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	defer rows.Close()

	suites := make([]suiteDTO, 0)
	for rows.Next() {
		var item suiteDTO
		var stepsRaw, dataRaw, vpRaw []byte
		if err := rows.Scan(
			&item.ID, &item.Name, &item.Slug, &item.Description, &item.TargetBaseURL,
			&stepsRaw, &dataRaw, &vpRaw, &item.DiffThresholdPct, &item.CreatedAt,
			&item.RunCount, &item.BaselineCount,
		); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		_ = json.Unmarshal(stepsRaw, &item.Steps)
		_ = json.Unmarshal(dataRaw, &item.Dataset)
		_ = json.Unmarshal(vpRaw, &item.Viewports)
		suites = append(suites, item)
	}
	writeJSON(w, http.StatusOK, map[string]any{"suites": suites})
}

type createSuiteReq struct {
	Name             string              `json:"name"`
	Description      string              `json:"description"`
	TargetBaseURL    string              `json:"targetBaseUrl"`
	Steps            []matrix.Step       `json:"steps"`
	Dataset          []matrix.DatasetRow `json:"dataset"`
	Viewports        []matrix.Viewport   `json:"viewports"`
	DiffThresholdPct float64             `json:"diffThresholdPct"`
}

func (s *Server) handleCreateSuite(w http.ResponseWriter, r *http.Request) {
	var req createSuiteReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON payload"})
		return
	}
	if strings.TrimSpace(req.Name) == "" || strings.TrimSpace(req.TargetBaseURL) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name and targetBaseUrl are required"})
		return
	}
	if req.DiffThresholdPct <= 0 {
		req.DiffThresholdPct = 0.5
	}
	if _, err := matrix.ExpandMatrix(req.TargetBaseURL, req.Steps, req.Dataset, req.Viewports); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	slug := fmt.Sprintf("%s-%s", matrix.Slugify(req.Name), uuid.New().String()[:6])
	stepsB, _ := json.Marshal(req.Steps)
	dataB, _ := json.Marshal(req.Dataset)
	vpB, _ := json.Marshal(req.Viewports)

	var id string
	var createdAt time.Time
	err := s.Pool.QueryRow(r.Context(), `
		INSERT INTO suites (name, slug, description, target_base_url, steps_json, dataset_json, viewports_json, diff_threshold_pct)
		VALUES ($1, $2, $3, $4, $5::jsonb, $6::jsonb, $7::jsonb, $8)
		RETURNING id, created_at`,
		req.Name, slug, req.Description, req.TargetBaseURL,
		string(stepsB), string(dataB), string(vpB), req.DiffThresholdPct,
	).Scan(&id, &createdAt)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	writeJSON(w, http.StatusCreated, map[string]any{
		"suite": suiteDTO{
			ID:               id,
			Name:             req.Name,
			Slug:             slug,
			Description:      req.Description,
			TargetBaseURL:    req.TargetBaseURL,
			Steps:            req.Steps,
			Dataset:          req.Dataset,
			Viewports:        req.Viewports,
			DiffThresholdPct: req.DiffThresholdPct,
			CreatedAt:        createdAt,
		},
	})
}

func (s *Server) handleGetSuite(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if _, err := uuid.Parse(id); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid suite id"})
		return
	}
	var item suiteDTO
	var stepsRaw, dataRaw, vpRaw []byte
	err := s.Pool.QueryRow(r.Context(), `
		SELECT id, name, slug, description, target_base_url,
		       steps_json, dataset_json, viewports_json, diff_threshold_pct, created_at
		FROM suites WHERE id = $1`, id,
	).Scan(
		&item.ID, &item.Name, &item.Slug, &item.Description, &item.TargetBaseURL,
		&stepsRaw, &dataRaw, &vpRaw, &item.DiffThresholdPct, &item.CreatedAt,
	)
	if err == pgx.ErrNoRows {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "suite not found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	_ = json.Unmarshal(stepsRaw, &item.Steps)
	_ = json.Unmarshal(dataRaw, &item.Dataset)
	_ = json.Unmarshal(vpRaw, &item.Viewports)
	writeJSON(w, http.StatusOK, map[string]any{"suite": item})
}

func (s *Server) handleDeleteSuite(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if _, err := uuid.Parse(id); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid suite id"})
		return
	}
	tag, err := s.Pool.Exec(r.Context(), `DELETE FROM suites WHERE id = $1`, id)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if tag.RowsAffected() == 0 {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "suite not found"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

type triggerRunReq struct {
	TriggerSource     string            `json:"triggerSource"`
	GitSHA            string            `json:"gitSha"`
	GitBranch         string            `json:"gitBranch"`
	TargetOverrideURL string            `json:"targetOverrideUrl"`
	VarOverrides      map[string]string `json:"varOverrides"`
}

func (s *Server) triggerRunForSuite(ctx context.Context, suiteID string, req triggerRunReq) (string, int, error) {
	var baseURL string
	var stepsRaw, dataRaw, vpRaw []byte
	var threshold float64

	err := s.Pool.QueryRow(ctx, `
		SELECT target_base_url, steps_json, dataset_json, viewports_json, diff_threshold_pct
		FROM suites WHERE id = $1`, suiteID,
	).Scan(&baseURL, &stepsRaw, &dataRaw, &vpRaw, &threshold)
	if err != nil {
		return "", 0, err
	}

	var steps []matrix.Step
	var dataset []matrix.DatasetRow
	var viewports []matrix.Viewport
	_ = json.Unmarshal(stepsRaw, &steps)
	_ = json.Unmarshal(dataRaw, &dataset)
	_ = json.Unmarshal(vpRaw, &viewports)

	// Allow runtime variable overrides (e.g. toggling variant=regression cleanly from UI/CI)
	if len(req.VarOverrides) > 0 {
		for i := range dataset {
			if dataset[i].Vars == nil {
				dataset[i].Vars = map[string]string{}
			}
			for k, v := range req.VarOverrides {
				dataset[i].Vars[k] = v
			}
		}
	}

	effectiveBase := baseURL
	if strings.TrimSpace(req.TargetOverrideURL) != "" {
		effectiveBase = req.TargetOverrideURL
	}

	shards, err := matrix.ExpandMatrix(effectiveBase, steps, dataset, viewports)
	if err != nil {
		return "", 0, err
	}

	// Load existing baselines for this suite
	baselines := map[string]string{}
	bRows, err := s.Pool.Query(ctx, `SELECT shard_key, s3_key FROM visual_baselines WHERE suite_id = $1`, suiteID)
	if err == nil {
		defer bRows.Close()
		for bRows.Next() {
			var k, s3Key string
			if bRows.Scan(&k, &s3Key) == nil {
				baselines[k] = s3Key
			}
		}
	}

	triggerSource := req.TriggerSource
	if triggerSource == "" {
		triggerSource = "manual"
	}
	branch := req.GitBranch
	if branch == "" {
		branch = "main"
	}

	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var runID string
	err = tx.QueryRow(ctx, `
		INSERT INTO runs (suite_id, trigger_source, git_sha, git_branch, target_override_url, status, total_jobs, started_at)
		VALUES ($1, $2, $3, $4, $5, 'queued', $6, NOW())
		RETURNING id`,
		suiteID, triggerSource, req.GitSHA, branch, req.TargetOverrideURL, len(shards),
	).Scan(&runID)
	if err != nil {
		return "", 0, err
	}

	messages := make([]queue.JobMessage, 0, len(shards))
	for _, sh := range shards {
		varsB, _ := json.Marshal(sh.RowVars)
		baselineKey := baselines[sh.ShardKey]
		var jobID string
		err := tx.QueryRow(ctx, `
			INSERT INTO job_executions
				(run_id, suite_id, shard_key, row_index, row_name, row_vars_json, viewport_name, viewport_width, viewport_height, status, baseline_s3_key)
			VALUES ($1, $2, $3, $4, $5, $6::jsonb, $7, $8, $9, 'queued', $10)
			RETURNING id`,
			runID, suiteID, sh.ShardKey, sh.RowIndex, sh.RowName, string(varsB),
			sh.Viewport.Name, sh.Viewport.Width, sh.Viewport.Height, baselineKey,
		).Scan(&jobID)
		if err != nil {
			return "", 0, err
		}

		messages = append(messages, queue.JobMessage{
			JobID:            jobID,
			RunID:            runID,
			SuiteID:          suiteID,
			ShardKey:         sh.ShardKey,
			RowName:          sh.RowName,
			RowVars:          sh.RowVars,
			Viewport:         sh.Viewport,
			Steps:            sh.Steps,
			BaselineS3Key:    baselineKey,
			DiffThresholdPct: threshold,
		})
	}

	if err := tx.Commit(ctx); err != nil {
		return "", 0, err
	}

	for _, msg := range messages {
		if err := s.Broker.PublishJob(ctx, msg); err != nil {
			return runID, len(messages), fmt.Errorf("publish shard %s: %w", msg.ShardKey, err)
		}
	}

	return runID, len(messages), nil
}

func (s *Server) handleTriggerRun(w http.ResponseWriter, r *http.Request) {
	suiteID := chi.URLParam(r, "id")
	if _, err := uuid.Parse(suiteID); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid suite id"})
		return
	}
	var req triggerRunReq
	_ = json.NewDecoder(r.Body).Decode(&req)

	runID, totalJobs, err := s.triggerRunForSuite(r.Context(), suiteID, req)
	if err == pgx.ErrNoRows {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "suite not found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	writeJSON(w, http.StatusAccepted, map[string]any{
		"runId":     runID,
		"suiteId":   suiteID,
		"totalJobs": totalJobs,
		"status":    "queued",
	})
}

type runDTO struct {
	ID                string     `json:"id"`
	SuiteID           string     `json:"suiteId"`
	SuiteName         string     `json:"suiteName"`
	TriggerSource     string     `json:"triggerSource"`
	GitSHA            string     `json:"gitSha"`
	GitBranch         string     `json:"gitBranch"`
	Status            string     `json:"status"`
	TotalJobs         int        `json:"totalJobs"`
	PassedJobs        int        `json:"passedJobs"`
	FailedJobs        int        `json:"failedJobs"`
	VisualDiffsCount  int        `json:"visualDiffsCount"`
	StartedAt         *time.Time `json:"startedAt"`
	FinishedAt        *time.Time `json:"finishedAt"`
	CreatedAt         time.Time  `json:"createdAt"`
}

func (s *Server) handleListRuns(w http.ResponseWriter, r *http.Request) {
	suiteID := r.URL.Query().Get("suiteId")
	var rows pgx.Rows
	var err error
	if suiteID != "" {
		rows, err = s.Pool.Query(r.Context(), `
			SELECT r.id, r.suite_id, s.name, r.trigger_source, r.git_sha, r.git_branch,
			       r.status, r.total_jobs, r.passed_jobs, r.failed_jobs, r.visual_diffs_count,
			       r.started_at, r.finished_at, r.created_at
			FROM runs r JOIN suites s ON s.id = r.suite_id
			WHERE r.suite_id = $1
			ORDER BY r.created_at DESC LIMIT 30`, suiteID)
	} else {
		rows, err = s.Pool.Query(r.Context(), `
			SELECT r.id, r.suite_id, s.name, r.trigger_source, r.git_sha, r.git_branch,
			       r.status, r.total_jobs, r.passed_jobs, r.failed_jobs, r.visual_diffs_count,
			       r.started_at, r.finished_at, r.created_at
			FROM runs r JOIN suites s ON s.id = r.suite_id
			ORDER BY r.created_at DESC LIMIT 30`)
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	defer rows.Close()

	runs := make([]runDTO, 0)
	for rows.Next() {
		var item runDTO
		if err := rows.Scan(
			&item.ID, &item.SuiteID, &item.SuiteName, &item.TriggerSource, &item.GitSHA, &item.GitBranch,
			&item.Status, &item.TotalJobs, &item.PassedJobs, &item.FailedJobs, &item.VisualDiffsCount,
			&item.StartedAt, &item.FinishedAt, &item.CreatedAt,
		); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		runs = append(runs, item)
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": runs})
}

type jobDTO struct {
	ID             string          `json:"id"`
	RunID          string          `json:"runId"`
	SuiteID        string          `json:"suiteId"`
	ShardKey       string          `json:"shardKey"`
	RowIndex       int             `json:"rowIndex"`
	RowName        string          `json:"rowName"`
	RowVars        json.RawMessage `json:"rowVars"`
	ViewportName   string          `json:"viewportName"`
	ViewportWidth  int             `json:"viewportWidth"`
	ViewportHeight int             `json:"viewportHeight"`
	Status         string          `json:"status"`
	DurationMs     int             `json:"durationMs"`
	Assertions     json.RawMessage `json:"assertions"`
	ConsoleErrors  json.RawMessage `json:"consoleErrors"`
	NetworkErrors  json.RawMessage `json:"networkErrors"`
	BaselineS3Key  string          `json:"baselineS3Key"`
	ActualS3Key    string          `json:"actualS3Key"`
	DiffS3Key      string          `json:"diffS3Key"`
	DiffPixels     int             `json:"diffPixels"`
	TotalPixels    int             `json:"totalPixels"`
	DiffRatioPct   float64         `json:"diffRatioPct"`
	ErrorMessage   string          `json:"errorMessage"`
	WorkerID       string          `json:"workerId"`
	StartedAt      *time.Time      `json:"startedAt"`
	FinishedAt     *time.Time      `json:"finishedAt"`
}

func (s *Server) handleGetRun(w http.ResponseWriter, r *http.Request) {
	runID := chi.URLParam(r, "id")
	if _, err := uuid.Parse(runID); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid run id"})
		return
	}
	var run runDTO
	err := s.Pool.QueryRow(r.Context(), `
		SELECT r.id, r.suite_id, s.name, r.trigger_source, r.git_sha, r.git_branch,
		       r.status, r.total_jobs, r.passed_jobs, r.failed_jobs, r.visual_diffs_count,
		       r.started_at, r.finished_at, r.created_at
		FROM runs r JOIN suites s ON s.id = r.suite_id
		WHERE r.id = $1`, runID,
	).Scan(
		&run.ID, &run.SuiteID, &run.SuiteName, &run.TriggerSource, &run.GitSHA, &run.GitBranch,
		&run.Status, &run.TotalJobs, &run.PassedJobs, &run.FailedJobs, &run.VisualDiffsCount,
		&run.StartedAt, &run.FinishedAt, &run.CreatedAt,
	)
	if err == pgx.ErrNoRows {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "run not found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	jRows, err := s.Pool.Query(r.Context(), `
		SELECT id, run_id, suite_id, shard_key, row_index, row_name, row_vars_json,
		       viewport_name, viewport_width, viewport_height, status, duration_ms,
		       assertions_json, console_errors_json, network_errors_json,
		       baseline_s3_key, actual_s3_key, diff_s3_key,
		       diff_pixels, total_pixels, diff_ratio_pct, error_message, worker_id,
		       started_at, finished_at
		FROM job_executions
		WHERE run_id = $1
		ORDER BY row_index ASC, viewport_name ASC`, runID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	defer jRows.Close()

	jobs := make([]jobDTO, 0)
	for jRows.Next() {
		var j jobDTO
		if err := jRows.Scan(
			&j.ID, &j.RunID, &j.SuiteID, &j.ShardKey, &j.RowIndex, &j.RowName, &j.RowVars,
			&j.ViewportName, &j.ViewportWidth, &j.ViewportHeight, &j.Status, &j.DurationMs,
			&j.Assertions, &j.ConsoleErrors, &j.NetworkErrors,
			&j.BaselineS3Key, &j.ActualS3Key, &j.DiffS3Key,
			&j.DiffPixels, &j.TotalPixels, &j.DiffRatioPct, &j.ErrorMessage, &j.WorkerID,
			&j.StartedAt, &j.FinishedAt,
		); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		jobs = append(jobs, j)
	}

	writeJSON(w, http.StatusOK, map[string]any{"run": run, "jobs": jobs})
}

func (s *Server) handleJobStart(w http.ResponseWriter, r *http.Request) {
	jobID := chi.URLParam(r, "id")
	var body struct {
		WorkerID string `json:"workerId"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)

	var runID string
	err := s.Pool.QueryRow(r.Context(), `
		UPDATE job_executions
		SET status = 'running', worker_id = $1, started_at = NOW()
		WHERE id = $2
		RETURNING run_id`, body.WorkerID, jobID,
	).Scan(&runID)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "job not found"})
		return
	}
	_, _ = s.Pool.Exec(r.Context(), `UPDATE runs SET status = 'running' WHERE id = $1 AND status = 'queued'`, runID)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

type jobCompleteReq struct {
	Status               string          `json:"status"` // passed | failed | visual_diff
	DurationMs           int             `json:"durationMs"`
	Assertions           json.RawMessage `json:"assertions"`
	ConsoleErrors        json.RawMessage `json:"consoleErrors"`
	NetworkErrors        json.RawMessage `json:"networkErrors"`
	BaselineS3Key        string          `json:"baselineS3Key"`
	ActualS3Key          string          `json:"actualS3Key"`
	DiffS3Key            string          `json:"diffS3Key"`
	DiffPixels           int             `json:"diffPixels"`
	TotalPixels          int             `json:"totalPixels"`
	DiffRatioPct         float64         `json:"diffRatioPct"`
	ErrorMessage         string          `json:"errorMessage"`
	WorkerID             string          `json:"workerId"`
	BaselineBootstrapped bool            `json:"baselineBootstrapped"`
	Width                int             `json:"width"`
	Height               int             `json:"height"`
}

func (s *Server) recomputeRunRollupTx(ctx context.Context, tx pgx.Tx, runID string) error {
	// Lock run row to avoid race conditions when parallel shards finish simultaneously
	var totalJobs int
	if err := tx.QueryRow(ctx, `SELECT total_jobs FROM runs WHERE id = $1 FOR UPDATE`, runID).Scan(&totalJobs); err != nil {
		return err
	}

	var passed, failed, visualDiffs, done int
	err := tx.QueryRow(ctx, `
		SELECT
			COUNT(*) FILTER (WHERE status = 'passed')::int,
			COUNT(*) FILTER (WHERE status IN ('failed', 'visual_diff'))::int,
			COUNT(*) FILTER (WHERE status = 'visual_diff')::int,
			COUNT(*) FILTER (WHERE status IN ('passed', 'failed', 'visual_diff'))::int
		FROM job_executions
		WHERE run_id = $1`, runID,
	).Scan(&passed, &failed, &visualDiffs, &done)
	if err != nil {
		return err
	}

	status := "running"
	var finishedAt any = nil
	if done >= totalJobs && totalJobs > 0 {
		now := time.Now().UTC()
		finishedAt = now
		if failed > 0 {
			status = "failed"
		} else {
			status = "passed"
		}
	}

	_, err = tx.Exec(ctx, `
		UPDATE runs
		SET status = $1, passed_jobs = $2, failed_jobs = $3, visual_diffs_count = $4, finished_at = COALESCE($5, finished_at)
		WHERE id = $6`,
		status, passed, failed, visualDiffs, finishedAt, runID,
	)
	return err
}

func (s *Server) handleJobComplete(w http.ResponseWriter, r *http.Request) {
	jobID := chi.URLParam(r, "id")
	var req jobCompleteReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	if len(req.Assertions) == 0 {
		req.Assertions = json.RawMessage(`[]`)
	}
	if len(req.ConsoleErrors) == 0 {
		req.ConsoleErrors = json.RawMessage(`[]`)
	}
	if len(req.NetworkErrors) == 0 {
		req.NetworkErrors = json.RawMessage(`[]`)
	}

	tx, err := s.Pool.Begin(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()

	var runID, suiteID, shardKey string
	err = tx.QueryRow(r.Context(), `
		UPDATE job_executions
		SET status = $1,
		    duration_ms = $2,
		    assertions_json = $3::jsonb,
		    console_errors_json = $4::jsonb,
		    network_errors_json = $5::jsonb,
		    baseline_s3_key = CASE WHEN $6 <> '' THEN $6 ELSE baseline_s3_key END,
		    actual_s3_key = $7,
		    diff_s3_key = $8,
		    diff_pixels = $9,
		    total_pixels = $10,
		    diff_ratio_pct = $11,
		    error_message = $12,
		    worker_id = CASE WHEN $13 <> '' THEN $13 ELSE worker_id END,
		    finished_at = NOW()
		WHERE id = $14
		RETURNING run_id, suite_id, shard_key`,
		req.Status, req.DurationMs, string(req.Assertions), string(req.ConsoleErrors), string(req.NetworkErrors),
		req.BaselineS3Key, req.ActualS3Key, req.DiffS3Key,
		req.DiffPixels, req.TotalPixels, req.DiffRatioPct, req.ErrorMessage, req.WorkerID, jobID,
	).Scan(&runID, &suiteID, &shardKey)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "job not found"})
		return
	}

	// Auto-save baseline on initial bootstrap run so subsequent runs diff against it
	if req.BaselineBootstrapped && req.BaselineS3Key != "" {
		_, err = tx.Exec(r.Context(), `
			INSERT INTO visual_baselines (suite_id, shard_key, s3_key, width, height, approved_from_job_id, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, NOW())
			ON CONFLICT (suite_id, shard_key) DO NOTHING`,
			suiteID, shardKey, req.BaselineS3Key, req.Width, req.Height, jobID,
		)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
	}

	if err := s.recomputeRunRollupTx(r.Context(), tx, runID); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	if err := tx.Commit(r.Context()); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "runId": runID})
}

// handleApproveBaseline copies actual screenshot -> canonical baseline in MinIO,
// updates visual_baselines, marks the job passed, and recomputes the run rollup atomically.
func (s *Server) handleApproveBaseline(w http.ResponseWriter, r *http.Request) {
	jobID := chi.URLParam(r, "id")
	if _, err := uuid.Parse(jobID); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid job id"})
		return
	}

	var runID, suiteID, shardKey, actualKey string
	var width, height int
	err := s.Pool.QueryRow(r.Context(), `
		SELECT run_id, suite_id, shard_key, actual_s3_key, viewport_width, viewport_height
		FROM job_executions WHERE id = $1`, jobID,
	).Scan(&runID, &suiteID, &shardKey, &actualKey, &width, &height)
	if err == pgx.ErrNoRows {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "job not found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if actualKey == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "job has no actual screenshot to promote"})
		return
	}

	newBaselineKey := fmt.Sprintf("baselines/%s/%s.png", suiteID, shardKey)
	if err := s.Store.Copy(r.Context(), actualKey, newBaselineKey); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": fmt.Sprintf("S3 copy failed: %v", err)})
		return
	}

	tx, err := s.Pool.Begin(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()

	_, err = tx.Exec(r.Context(), `
		INSERT INTO visual_baselines (suite_id, shard_key, s3_key, width, height, approved_from_job_id, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, NOW())
		ON CONFLICT (suite_id, shard_key)
		DO UPDATE SET s3_key = EXCLUDED.s3_key, approved_from_job_id = EXCLUDED.approved_from_job_id, updated_at = NOW()`,
		suiteID, shardKey, newBaselineKey, width, height, jobID,
	)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	// Only flip to passed if it failed solely due to visual diff (keep functional assertion failures failed)
	_, err = tx.Exec(r.Context(), `
		UPDATE job_executions
		SET baseline_s3_key = $1,
		    status = CASE WHEN status = 'visual_diff' THEN 'passed' ELSE status END,
		    diff_ratio_pct = CASE WHEN status = 'visual_diff' THEN 0 ELSE diff_ratio_pct END
		WHERE id = $2`,
		newBaselineKey, jobID,
	)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	if err := s.recomputeRunRollupTx(r.Context(), tx, runID); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"approved":       true,
		"baselineS3Key":  newBaselineKey,
		"jobId":          jobID,
		"runId":          runID,
	})
}

func (s *Server) handleCIWebhook(w http.ResponseWriter, r *http.Request) {
	bodyBytes, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unable to read body"})
		return
	}

	sig := r.Header.Get("X-SpecWatch-Signature-256")
	if s.Cfg.WebhookHMACSecret != "" && !matrix.VerifyHMACSignature(bodyBytes, sig, s.Cfg.WebhookHMACSecret) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid HMAC signature"})
		return
	}

	var payload struct {
		SuiteSlug         string            `json:"suiteSlug"`
		GitSHA            string            `json:"gitSha"`
		GitBranch         string            `json:"gitBranch"`
		TargetOverrideURL string            `json:"targetOverrideUrl"`
		VarOverrides      map[string]string `json:"varOverrides"`
	}
	if err := json.Unmarshal(bodyBytes, &payload); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}

	var suiteID string
	err = s.Pool.QueryRow(r.Context(), `SELECT id FROM suites WHERE slug = $1`, payload.SuiteSlug).Scan(&suiteID)
	if err == pgx.ErrNoRows {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "suiteSlug not found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	runID, totalJobs, err := s.triggerRunForSuite(r.Context(), suiteID, triggerRunReq{
		TriggerSource:     "github_actions",
		GitSHA:            payload.GitSHA,
		GitBranch:         payload.GitBranch,
		TargetOverrideURL: payload.TargetOverrideURL,
		VarOverrides:      payload.VarOverrides,
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	writeJSON(w, http.StatusAccepted, map[string]any{
		"runId":     runID,
		"suiteSlug": payload.SuiteSlug,
		"totalJobs": totalJobs,
		"statusUrl": fmt.Sprintf("/v1/runs/%s", runID),
	})
}

func (s *Server) handleServeArtifact(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimPrefix(chi.URLParam(r, "*"), "/")
	if key == "" || strings.Contains(key, "..") {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid artifact key"})
		return
	}
	data, contentType, err := s.Store.GetBytes(r.Context(), key)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "artifact not found"})
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "public, max-age=60")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}
