package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/caodinhluong/specwatch/control-plane/internal/auth"
	"github.com/caodinhluong/specwatch/control-plane/internal/queue"
	"github.com/caodinhluong/specwatch/control-plane/internal/webhook"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Job state machine
//
//	queued ──/start──▶ running ──/complete──▶ passed | failed | visual_diff
//	   │                  │
//	   │                  ├── lease expired, redelivered ──▶ running (new worker takes over)
//	   │                  └── reaper: lease expired, nobody took over ──▶ queued (republished) or failed
//	   └── run cancelled ──▶ cancelled        (running jobs are cancelled the same way)
//
// Terminal states never change through the worker endpoints: a replayed /start or /complete is answered with
// 200 and no write, so redelivered JetStream messages are harmless. Only a reviewer's approval moves
// visual_diff to passed.

func isTerminalJobStatus(status string) bool {
	switch status {
	case "passed", "failed", "visual_diff", "cancelled":
		return true
	}
	return false
}

func canonicalBaselineKey(suiteID, shardKey string) string {
	return fmt.Sprintf("baselines/%s/%s.png", suiteID, shardKey)
}

func baselineVersionKey(suiteID, shardKey string, version int) string {
	return fmt.Sprintf("baselines/%s/%s/v%d.png", suiteID, shardKey, version)
}

// lockBaselineTx serialises every writer of one (suite, shard) baseline: bootstrap, approval and rollback.
func lockBaselineTx(ctx context.Context, tx pgx.Tx, suiteID, shardKey string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, suiteID+":"+shardKey)
	return err
}

func (s *Server) leaseSec() int {
	if s.Cfg.JobLeaseSec > 0 {
		return s.Cfg.JobLeaseSec
	}
	return 60
}

func (s *Server) maxRuntimeSec() int {
	if s.Cfg.JobMaxRuntimeSec > 0 {
		return s.Cfg.JobMaxRuntimeSec
	}
	return 600
}

func (s *Server) handleJobStart(w http.ResponseWriter, r *http.Request) {
	jobID := chi.URLParam(r, "id")
	if _, err := uuid.Parse(jobID); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "job not found"})
		return
	}
	var body struct {
		WorkerID string `json:"workerId"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	if strings.TrimSpace(body.WorkerID) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "workerId is required"})
		return
	}

	tx, err := s.Pool.Begin(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()

	var runID, suiteID, shardKey, jobStatus, curWorker, runStatus string
	var leaseLive bool
	err = tx.QueryRow(r.Context(), `
		SELECT j.run_id, j.suite_id, j.shard_key, j.status, j.worker_id,
		       (j.lease_expires_at IS NOT NULL AND j.lease_expires_at > NOW()),
		       r.status
		FROM job_executions j JOIN runs r ON r.id = j.run_id
		WHERE j.id = $1
		FOR UPDATE OF j`, jobID,
	).Scan(&runID, &suiteID, &shardKey, &jobStatus, &curWorker, &leaseLive, &runStatus)
	if err != nil {
		s.writeError(w, r, err, "job not found")
		return
	}

	skip := func(reason string) {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":        true,
			"skip":      true,
			"cancelled": reason == "cancelled",
			"reason":    reason,
		})
	}
	switch {
	case runStatus == "cancelled" || jobStatus == "cancelled":
		skip("cancelled")
		return
	case isTerminalJobStatus(jobStatus):
		// A redelivery of a message whose job already finished.
		skip("already " + jobStatus)
		return
	case jobStatus == "running" && leaseLive && curWorker != body.WorkerID:
		// Another worker is alive on this job; a duplicate delivery must not run it a second time.
		skip("running on " + curWorker)
		return
	}
	// Remaining cases may start: queued, running with an expired lease (the previous worker died), or the
	// same worker repeating /start after a lost response.

	// Compare against the baseline that is current now, not the one captured when the run was created.
	var baselineKey string
	err = tx.QueryRow(r.Context(), `
		SELECT s3_key FROM visual_baselines WHERE suite_id = $1 AND shard_key = $2`, suiteID, shardKey,
	).Scan(&baselineKey)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		s.internalError(w, r, err)
		return
	}

	if _, err = tx.Exec(r.Context(), `
		UPDATE job_executions
		SET status = 'running', worker_id = $1, started_at = NOW(),
		    lease_expires_at = NOW() + make_interval(secs => $2), baseline_s3_key = $3
		WHERE id = $4`, body.WorkerID, s.leaseSec(), baselineKey, jobID); err != nil {
		s.internalError(w, r, err)
		return
	}
	if _, err = tx.Exec(r.Context(), `UPDATE runs SET status = 'running' WHERE id = $1 AND status = 'queued'`, runID); err != nil {
		s.internalError(w, r, err)
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		s.internalError(w, r, err)
		return
	}

	s.Broker.PublishEvent(queue.LiveEvent{
		Type:    "job.started",
		RunID:   runID,
		SuiteID: suiteID,
		JobID:   jobID,
		Data:    map[string]any{"workerId": body.WorkerID},
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":            true,
		"skip":          false,
		"cancelled":     false,
		"baselineS3Key": baselineKey,
		"leaseSec":      s.leaseSec(),
		"maxRuntimeSec": s.maxRuntimeSec(),
	})
}

// handleJobHeartbeat renews the lease of a running job. alive=false tells the worker to stop: the run was
// cancelled, another worker took the job over, or it exceeded the maximum runtime.
func (s *Server) handleJobHeartbeat(w http.ResponseWriter, r *http.Request) {
	jobID := chi.URLParam(r, "id")
	if _, err := uuid.Parse(jobID); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "job not found"})
		return
	}
	var body struct {
		WorkerID string `json:"workerId"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)

	tag, err := s.Pool.Exec(r.Context(), `
		UPDATE job_executions
		SET lease_expires_at = NOW() + make_interval(secs => $1)
		WHERE id = $2 AND status = 'running' AND worker_id = $3
		  AND started_at > NOW() - make_interval(secs => $4)`,
		s.leaseSec(), jobID, body.WorkerID, s.maxRuntimeSec())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "alive": tag.RowsAffected() > 0})
}

// handleJobRelease is called by a worker that is giving a job back without a result (it is shutting down, or
// hit an infrastructure error and has NAKed the message). The job returns to queued so that whichever worker
// receives the redelivery can start it immediately instead of waiting for the lease to run out.
func (s *Server) handleJobRelease(w http.ResponseWriter, r *http.Request) {
	jobID := chi.URLParam(r, "id")
	if _, err := uuid.Parse(jobID); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "job not found"})
		return
	}
	var body struct {
		WorkerID string `json:"workerId"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)

	tag, err := s.Pool.Exec(r.Context(), `
		UPDATE job_executions
		SET status = 'queued', lease_expires_at = NULL, started_at = NULL
		WHERE id = $1 AND status = 'running' AND worker_id = $2`,
		jobID, body.WorkerID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "released": tag.RowsAffected() > 0})
}

type jobCompleteReq struct {
	Status        string          `json:"status"` // passed | failed | visual_diff
	DurationMs    int             `json:"durationMs"`
	AttemptCount  int             `json:"attemptCount"`
	IsFlaky       bool            `json:"isFlaky"`
	Assertions    json.RawMessage `json:"assertions"`
	ConsoleErrors json.RawMessage `json:"consoleErrors"`
	NetworkErrors json.RawMessage `json:"networkErrors"`
	Metrics       json.RawMessage `json:"metrics"`
	MaskedBoxes   json.RawMessage `json:"maskedBoxes"`
	ActualS3Key   string          `json:"actualS3Key"`
	DiffS3Key     string          `json:"diffS3Key"`
	DiffPixels    int             `json:"diffPixels"`
	TotalPixels   int             `json:"totalPixels"`
	DiffRatioPct  float64         `json:"diffRatioPct"`
	ErrorMessage  string          `json:"errorMessage"`
	WorkerID      string          `json:"workerId"`
	// Width and Height are the pixel size of the captured screenshot, not of the viewport.
	Width  int `json:"width"`
	Height int `json:"height"`
}

type rollupResult struct {
	JustFinished     bool
	Status           string
	TotalJobs        int
	PassedJobs       int
	FailedJobs       int
	VisualDiffsCount int
	FlakyJobs        int
}

func (s *Server) recomputeRunRollupTx(ctx context.Context, tx pgx.Tx, runID string) (rollupResult, error) {
	var totalJobs int
	var prevStatus string
	if err := tx.QueryRow(ctx, `SELECT total_jobs, status FROM runs WHERE id = $1 FOR UPDATE`, runID).Scan(&totalJobs, &prevStatus); err != nil {
		return rollupResult{}, err
	}
	if prevStatus == "cancelled" {
		return rollupResult{Status: "cancelled", TotalJobs: totalJobs}, nil
	}

	var passed, failed, visualDiffs, flaky, done int
	err := tx.QueryRow(ctx, `
		SELECT
			COUNT(*) FILTER (WHERE status = 'passed')::int,
			COUNT(*) FILTER (WHERE status IN ('failed', 'visual_diff'))::int,
			COUNT(*) FILTER (WHERE status = 'visual_diff')::int,
			COUNT(*) FILTER (WHERE is_flaky = TRUE)::int,
			COUNT(*) FILTER (WHERE status IN ('passed', 'failed', 'visual_diff'))::int
		FROM job_executions
		WHERE run_id = $1`, runID,
	).Scan(&passed, &failed, &visualDiffs, &flaky, &done)
	if err != nil {
		return rollupResult{}, err
	}

	status := "running"
	var finishedAt any = nil
	justFinished := false
	if done >= totalJobs && totalJobs > 0 {
		now := time.Now().UTC()
		finishedAt = now
		if failed > 0 {
			status = "failed"
		} else {
			status = "passed"
		}
		if prevStatus == "queued" || prevStatus == "running" {
			justFinished = true
		}
	}

	_, err = tx.Exec(ctx, `
		UPDATE runs
		SET status = $1, passed_jobs = $2, failed_jobs = $3, visual_diffs_count = $4, flaky_jobs = $5,
		    finished_at = COALESCE($6, finished_at)
		WHERE id = $7`,
		status, passed, failed, visualDiffs, flaky, finishedAt, runID,
	)
	return rollupResult{
		JustFinished:     justFinished,
		Status:           status,
		TotalJobs:        totalJobs,
		PassedJobs:       passed,
		FailedJobs:       failed,
		VisualDiffsCount: visualDiffs,
		FlakyJobs:        flaky,
	}, err
}

// announceRollup publishes the live events for a job that reached a terminal state and, when that finished
// the run with failures, sends the suite webhook. Shared by /complete and the reaper.
func (s *Server) announceRollup(suiteID, runID, jobID, jobStatus string, extra map[string]any, rollup rollupResult) {
	data := map[string]any{"status": jobStatus, "runStatus": rollup.Status}
	for k, v := range extra {
		data[k] = v
	}
	s.Broker.PublishEvent(queue.LiveEvent{Type: "job.completed", RunID: runID, SuiteID: suiteID, JobID: jobID, Data: data})

	if !rollup.JustFinished {
		return
	}
	s.Broker.PublishEvent(queue.LiveEvent{
		Type:    "run.updated",
		RunID:   runID,
		SuiteID: suiteID,
		Data:    map[string]any{"status": rollup.Status, "passedJobs": rollup.PassedJobs, "failedJobs": rollup.FailedJobs},
	})
	if rollup.Status == "failed" {
		go s.dispatchRunWebhook(context.Background(), suiteID, runID, rollup)
	}
}

func (s *Server) handleJobComplete(w http.ResponseWriter, r *http.Request) {
	jobID := chi.URLParam(r, "id")
	if _, err := uuid.Parse(jobID); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "job not found"})
		return
	}
	var req jobCompleteReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	// An unknown status used to be stored verbatim, leaving the run short of "done" jobs forever.
	if req.Status != "passed" && req.Status != "failed" && req.Status != "visual_diff" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "status must be passed, failed or visual_diff"})
		return
	}
	if req.AttemptCount <= 0 {
		req.AttemptCount = 1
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
	if len(req.Metrics) == 0 {
		req.Metrics = json.RawMessage(`{}`)
	}
	if len(req.MaskedBoxes) == 0 {
		req.MaskedBoxes = json.RawMessage(`[]`)
	}

	tx, err := s.Pool.Begin(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()

	var runID, suiteID, shardKey, curStatus string
	var vpWidth, vpHeight int
	err = tx.QueryRow(r.Context(), `
		SELECT run_id, suite_id, shard_key, status, viewport_width, viewport_height
		FROM job_executions WHERE id = $1 FOR UPDATE`, jobID,
	).Scan(&runID, &suiteID, &shardKey, &curStatus, &vpWidth, &vpHeight)
	if err != nil {
		// Only a missing row is a 404; a database failure is a 500 so the worker retries instead of dropping
		// the result.
		s.writeError(w, r, err, "job not found")
		return
	}

	if isTerminalJobStatus(curStatus) {
		// Duplicate delivery, a late report after cancellation, or a replay after a reviewer already
		// approved the diff. Acknowledge it and change nothing.
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "ignored": true, "status": curStatus, "runId": runID})
		return
	}

	// A worker may only reference artifacts under its own run.
	runPrefix := "runs/" + runID + "/"
	for _, key := range []string{req.ActualS3Key, req.DiffS3Key} {
		if key != "" && (!strings.HasPrefix(key, runPrefix) || !validArtifactKey(key)) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "artifact keys must live under " + runPrefix})
			return
		}
	}
	if req.Width <= 0 || req.Height <= 0 {
		req.Width, req.Height = vpWidth, vpHeight
	}

	// First baseline. Only the control plane writes under baselines/, and only from a job whose functional
	// steps all passed: a screenshot of an error page must never become the reference image.
	//
	// This runs before the job row is written so the row is updated exactly once per transaction. A second
	// UPDATE of a row this transaction already modified makes PostgreSQL re-run the foreign-key check, which
	// takes a KEY SHARE lock on the run; concurrent completions of one run then deadlock when each tries to
	// upgrade to the FOR UPDATE lock the roll-up needs.
	bootstrapKey := ""
	if req.Status == "passed" && req.ActualS3Key != "" {
		bootstrapKey, err = s.bootstrapBaselineTx(r.Context(), tx, suiteID, shardKey, jobID, req.ActualS3Key, req.Width, req.Height)
		if err != nil {
			s.internalError(w, r, fmt.Errorf("baseline bootstrap for %s/%s: %w", suiteID, shardKey, err))
			return
		}
	}

	_, err = tx.Exec(r.Context(), `
		UPDATE job_executions
		SET status = $1,
		    duration_ms = $2,
		    attempt_count = $3,
		    is_flaky = $4,
		    assertions_json = $5::jsonb,
		    console_errors_json = $6::jsonb,
		    network_errors_json = $7::jsonb,
		    metrics_json = $8::jsonb,
		    masked_boxes_json = $9::jsonb,
		    actual_s3_key = $10,
		    diff_s3_key = $11,
		    diff_pixels = $12,
		    total_pixels = $13,
		    diff_ratio_pct = $14,
		    error_message = $15,
		    worker_id = CASE WHEN $16 <> '' THEN $16 ELSE worker_id END,
		    image_width = $17,
		    image_height = $18,
		    baseline_s3_key = CASE WHEN $19 <> '' THEN $19 ELSE baseline_s3_key END,
		    lease_expires_at = NULL,
		    finished_at = NOW()
		WHERE id = $20`,
		req.Status, req.DurationMs, req.AttemptCount, req.IsFlaky,
		string(req.Assertions), string(req.ConsoleErrors), string(req.NetworkErrors),
		string(req.Metrics), string(req.MaskedBoxes),
		req.ActualS3Key, req.DiffS3Key,
		req.DiffPixels, req.TotalPixels, req.DiffRatioPct, req.ErrorMessage, req.WorkerID,
		req.Width, req.Height, bootstrapKey, jobID,
	)
	if err != nil {
		s.internalError(w, r, err)
		return
	}

	rollup, err := s.recomputeRunRollupTx(r.Context(), tx, runID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		s.internalError(w, r, err)
		return
	}

	s.announceRollup(suiteID, runID, jobID, req.Status, map[string]any{"diffRatioPct": req.DiffRatioPct, "isFlaky": req.IsFlaky}, rollup)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                   true,
		"runId":                runID,
		"runStatus":            rollup.Status,
		"baselineBootstrapped": bootstrapKey != "",
	})
}

// bootstrapBaselineTx creates baseline v1 from a passed job when the shard has none. The advisory lock makes
// two first runs finishing together agree on a single v1; a failed copy aborts the transaction, so the
// database never records a version whose object is missing.
//
// It returns the canonical key when it created the baseline and "" when one already existed.
func (s *Server) bootstrapBaselineTx(ctx context.Context, tx pgx.Tx, suiteID, shardKey, jobID, actualKey string, width, height int) (string, error) {
	if err := lockBaselineTx(ctx, tx, suiteID, shardKey); err != nil {
		return "", err
	}
	var exists bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM visual_baselines WHERE suite_id = $1 AND shard_key = $2)`,
		suiteID, shardKey,
	).Scan(&exists); err != nil {
		return "", err
	}
	if exists {
		return "", nil
	}

	canonicalKey := canonicalBaselineKey(suiteID, shardKey)
	versionKey := baselineVersionKey(suiteID, shardKey, 1)
	if err := s.Store.Copy(ctx, actualKey, versionKey); err != nil {
		return "", fmt.Errorf("copy %s -> %s: %w", actualKey, versionKey, err)
	}
	if err := s.Store.Copy(ctx, actualKey, canonicalKey); err != nil {
		return "", fmt.Errorf("copy %s -> %s: %w", actualKey, canonicalKey, err)
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO visual_baselines (suite_id, shard_key, s3_key, width, height, current_version, approved_from_job_id, updated_at)
		VALUES ($1, $2, $3, $4, $5, 1, $6, NOW())`,
		suiteID, shardKey, canonicalKey, width, height, jobID,
	); err != nil {
		return "", err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO baseline_versions (suite_id, shard_key, version_num, s3_key, width, height, approved_by, approved_from_job_id, note)
		VALUES ($1, $2, 1, $3, $4, $5, 'auto-bootstrap', $6, 'Initial baseline bootstrap')
		ON CONFLICT (suite_id, shard_key, version_num)
		DO UPDATE SET s3_key = EXCLUDED.s3_key, width = EXCLUDED.width, height = EXCLUDED.height,
		              approved_from_job_id = EXCLUDED.approved_from_job_id`,
		suiteID, shardKey, versionKey, width, height, jobID,
	); err != nil {
		return "", err
	}
	return canonicalKey, nil
}

// promoteJobBaselineTx atomically promotes actualS3Key -> canonical baseline + archived vN in baseline_versions.
// Uses pg_advisory_xact_lock on (suiteId:shardKey) so concurrent baseline approvals produce strictly monotonic versions.
func (s *Server) promoteJobBaselineTx(
	ctx context.Context,
	tx pgx.Tx,
	jobID, actorEmail, note string,
) (suiteID, runID, shardKey, canonicalKey string, nextVersion int, err error) {
	var actualKey, status string
	var width, height, imgWidth, imgHeight int
	err = tx.QueryRow(ctx, `
		SELECT run_id, suite_id, shard_key, actual_s3_key, status,
		       viewport_width, viewport_height, image_width, image_height
		FROM job_executions WHERE id = $1 FOR UPDATE`, jobID,
	).Scan(&runID, &suiteID, &shardKey, &actualKey, &status, &width, &height, &imgWidth, &imgHeight)
	if err != nil {
		return "", "", "", "", 0, err
	}
	// Only a finished job whose functional steps passed can become the reference image. A failed job's
	// screenshot shows a broken page; a running job has no final screenshot yet.
	if status != "visual_diff" && status != "passed" {
		return "", "", "", "", 0, conflict("a %s job cannot be approved as a baseline", status)
	}
	if actualKey == "" {
		return "", "", "", "", 0, badRequest("job has no actual screenshot to promote")
	}
	if imgWidth > 0 && imgHeight > 0 {
		width, height = imgWidth, imgHeight
	}

	// Serialize version increment per (suiteId, shardKey)
	if err = lockBaselineTx(ctx, tx, suiteID, shardKey); err != nil {
		return "", "", "", "", 0, err
	}

	var maxVer int
	if err = tx.QueryRow(ctx, `
		SELECT COALESCE(MAX(version_num), 0)::int FROM baseline_versions
		WHERE suite_id = $1 AND shard_key = $2`, suiteID, shardKey,
	).Scan(&maxVer); err != nil {
		return "", "", "", "", 0, err
	}
	nextVersion = maxVer + 1

	canonicalKey = canonicalBaselineKey(suiteID, shardKey)
	versionKey := baselineVersionKey(suiteID, shardKey, nextVersion)

	// Archive first: if the second copy fails the canonical image is still the previous, consistent one.
	if err = s.Store.Copy(ctx, actualKey, versionKey); err != nil {
		return "", "", "", "", 0, fmt.Errorf("S3 copy version archive failed: %w", err)
	}
	if err = s.Store.Copy(ctx, actualKey, canonicalKey); err != nil {
		return "", "", "", "", 0, fmt.Errorf("S3 copy canonical failed: %w", err)
	}

	_, err = tx.Exec(ctx, `
		INSERT INTO visual_baselines (suite_id, shard_key, s3_key, width, height, current_version, approved_from_job_id, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, NOW())
		ON CONFLICT (suite_id, shard_key)
		DO UPDATE SET s3_key = EXCLUDED.s3_key, width = EXCLUDED.width, height = EXCLUDED.height,
		              current_version = EXCLUDED.current_version, approved_from_job_id = EXCLUDED.approved_from_job_id, updated_at = NOW()`,
		suiteID, shardKey, canonicalKey, width, height, nextVersion, jobID,
	)
	if err != nil {
		return "", "", "", "", 0, err
	}

	_, err = tx.Exec(ctx, `
		INSERT INTO baseline_versions (suite_id, shard_key, version_num, s3_key, width, height, approved_by, approved_from_job_id, note)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		suiteID, shardKey, nextVersion, versionKey, width, height, actorEmail, jobID, note,
	)
	if err != nil {
		return "", "", "", "", 0, err
	}

	_, err = tx.Exec(ctx, `
		UPDATE job_executions
		SET baseline_s3_key = $1,
		    status = CASE WHEN status = 'visual_diff' THEN 'passed' ELSE status END,
		    diff_ratio_pct = CASE WHEN status = 'visual_diff' THEN 0 ELSE diff_ratio_pct END
		WHERE id = $2`,
		canonicalKey, jobID,
	)
	if err != nil {
		return "", "", "", "", 0, err
	}

	return suiteID, runID, shardKey, canonicalKey, nextVersion, nil
}

func (s *Server) handleApproveBaseline(w http.ResponseWriter, r *http.Request) {
	jobID := chi.URLParam(r, "id")
	if _, err := uuid.Parse(jobID); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid job id"})
		return
	}
	var body struct {
		Note string `json:"note"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	u := auth.UserFromContext(r.Context())

	tx, err := s.Pool.Begin(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()

	suiteID, runID, shardKey, canonicalKey, versionNum, err := s.promoteJobBaselineTx(r.Context(), tx, jobID, u.Email, body.Note)
	if err != nil {
		s.writeError(w, r, err, "job not found")
		return
	}

	if _, err := s.recomputeRunRollupTx(r.Context(), tx, runID); err != nil {
		s.internalError(w, r, err)
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		s.internalError(w, r, err)
		return
	}

	s.recordAudit(r.Context(), u.Email, "baseline.approved", "baseline", shardKey, map[string]any{"suiteId": suiteID, "version": versionNum, "jobId": jobID})
	s.Broker.PublishEvent(queue.LiveEvent{Type: "baseline.updated", RunID: runID, SuiteID: suiteID, JobID: jobID, Data: map[string]any{"shardKey": shardKey, "version": versionNum}})

	writeJSON(w, http.StatusOK, map[string]any{
		"approved":      true,
		"baselineS3Key": canonicalKey,
		"version":       versionNum,
		"jobId":         jobID,
		"runId":         runID,
	})
}

func (s *Server) handleApproveAllDiffs(w http.ResponseWriter, r *http.Request) {
	runID := chi.URLParam(r, "id")
	if _, err := uuid.Parse(runID); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid run id"})
		return
	}
	u := auth.UserFromContext(r.Context())

	rows, err := s.Pool.Query(r.Context(), `
		SELECT id FROM job_executions
		WHERE run_id = $1 AND status = 'visual_diff' AND actual_s3_key <> ''
		ORDER BY id ASC`, runID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	var jobIDs []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			jobIDs = append(jobIDs, id)
		}
	}
	rows.Close()
	if len(jobIDs) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"approvedCount": 0, "runId": runID})
		return
	}

	tx, err := s.Pool.Begin(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()

	var suiteID string
	for _, jid := range jobIDs {
		sid, _, _, _, _, err := s.promoteJobBaselineTx(r.Context(), tx, jid, u.Email, "Bulk approved from run")
		if err != nil {
			s.writeError(w, r, err, "job not found")
			return
		}
		suiteID = sid
	}

	rollup, err := s.recomputeRunRollupTx(r.Context(), tx, runID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		s.internalError(w, r, err)
		return
	}

	s.recordAudit(r.Context(), u.Email, "baseline.bulk_approved", "run", runID, map[string]any{"count": len(jobIDs)})
	s.Broker.PublishEvent(queue.LiveEvent{Type: "baseline.updated", RunID: runID, SuiteID: suiteID, Data: map[string]any{"approvedCount": len(jobIDs), "runStatus": rollup.Status}})

	writeJSON(w, http.StatusOK, map[string]any{
		"approvedCount": len(jobIDs),
		"runId":         runID,
		"runStatus":     rollup.Status,
	})
}

func (s *Server) handleListBaselines(w http.ResponseWriter, r *http.Request) {
	suiteID := chi.URLParam(r, "id")
	if _, err := uuid.Parse(suiteID); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid suite id"})
		return
	}

	type versionDTO struct {
		ID         string    `json:"id"`
		VersionNum int       `json:"versionNum"`
		S3Key      string    `json:"s3Key"`
		URL        string    `json:"url"`
		ApprovedBy string    `json:"approvedBy"`
		Note       string    `json:"note"`
		CreatedAt  time.Time `json:"createdAt"`
	}
	type baselineDTO struct {
		ShardKey       string       `json:"shardKey"`
		S3Key          string       `json:"s3Key"`
		URL            string       `json:"url"`
		Width          int          `json:"width"`
		Height         int          `json:"height"`
		CurrentVersion int          `json:"currentVersion"`
		UpdatedAt      time.Time    `json:"updatedAt"`
		Versions       []versionDTO `json:"versions"`
	}
	now := time.Now()

	bRows, err := s.Pool.Query(r.Context(), `
		SELECT shard_key, s3_key, width, height, current_version, updated_at
		FROM visual_baselines WHERE suite_id = $1 ORDER BY shard_key ASC`, suiteID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	defer bRows.Close()

	baselines := make([]baselineDTO, 0)
	byKey := map[string]int{}
	for bRows.Next() {
		var b baselineDTO
		if bRows.Scan(&b.ShardKey, &b.S3Key, &b.Width, &b.Height, &b.CurrentVersion, &b.UpdatedAt) == nil {
			// The canonical key is overwritten on approve/rollback; the version number keeps the URL (and
			// therefore the browser cache entry) distinct for each image.
			b.URL = s.signArtifactURL(b.S3Key, now)
			if b.URL != "" {
				b.URL += fmt.Sprintf("&v=%d-%d", b.CurrentVersion, b.UpdatedAt.Unix())
			}
			b.Versions = []versionDTO{}
			byKey[b.ShardKey] = len(baselines)
			baselines = append(baselines, b)
		}
	}

	vRows, err := s.Pool.Query(r.Context(), `
		SELECT id, shard_key, version_num, s3_key, approved_by, note, created_at
		FROM baseline_versions WHERE suite_id = $1 ORDER BY version_num DESC`, suiteID)
	if err == nil {
		defer vRows.Close()
		for vRows.Next() {
			var v versionDTO
			var sk string
			if vRows.Scan(&v.ID, &sk, &v.VersionNum, &v.S3Key, &v.ApprovedBy, &v.Note, &v.CreatedAt) == nil {
				v.URL = s.signArtifactURL(v.S3Key, now)
				if idx, ok := byKey[sk]; ok {
					baselines[idx].Versions = append(baselines[idx].Versions, v)
				}
			}
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{"baselines": baselines})
}

func (s *Server) handleRollbackBaseline(w http.ResponseWriter, r *http.Request) {
	suiteID := chi.URLParam(r, "id")
	shardKey := chi.URLParam(r, "shardKey")
	if _, err := uuid.Parse(suiteID); err != nil || shardKey == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid suiteId or shardKey"})
		return
	}
	var body struct {
		VersionNum int `json:"versionNum"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.VersionNum <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "positive versionNum required"})
		return
	}
	u := auth.UserFromContext(r.Context())

	tx, err := s.Pool.Begin(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()

	// Same lock as approval and bootstrap, so a rollback cannot interleave with a promotion of the same shard.
	if err := lockBaselineTx(r.Context(), tx, suiteID, shardKey); err != nil {
		s.internalError(w, r, err)
		return
	}

	var versionS3Key string
	var width, height int
	err = tx.QueryRow(r.Context(), `
		SELECT s3_key, width, height FROM baseline_versions
		WHERE suite_id = $1 AND shard_key = $2 AND version_num = $3`,
		suiteID, shardKey, body.VersionNum,
	).Scan(&versionS3Key, &width, &height)
	if err != nil {
		s.writeError(w, r, err, "baseline version not found")
		return
	}

	canonicalKey := canonicalBaselineKey(suiteID, shardKey)
	if err := s.Store.Copy(r.Context(), versionS3Key, canonicalKey); err != nil {
		s.internalError(w, r, fmt.Errorf("S3 rollback copy %s -> %s: %w", versionS3Key, canonicalKey, err))
		return
	}

	tag, err := tx.Exec(r.Context(), `
		UPDATE visual_baselines
		SET s3_key = $1, width = $2, height = $3, current_version = $4, updated_at = NOW()
		WHERE suite_id = $5 AND shard_key = $6`,
		canonicalKey, width, height, body.VersionNum, suiteID, shardKey,
	)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if tag.RowsAffected() == 0 {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "baseline not found"})
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		s.internalError(w, r, err)
		return
	}

	s.recordAudit(r.Context(), u.Email, "baseline.rollback", "baseline", shardKey, map[string]any{"suiteId": suiteID, "rolledBackToVersion": body.VersionNum})
	s.Broker.PublishEvent(queue.LiveEvent{Type: "baseline.updated", SuiteID: suiteID, Data: map[string]any{"shardKey": shardKey, "rolledBackTo": body.VersionNum}})

	writeJSON(w, http.StatusOK, map[string]any{
		"rolledBack":     true,
		"shardKey":       shardKey,
		"currentVersion": body.VersionNum,
		"baselineS3Key":  canonicalKey,
	})
}

func (s *Server) dispatchRunWebhook(ctx context.Context, suiteID, runID string, rollup rollupResult) {
	var suiteName, url, format, secret, branch, sha string
	err := s.Pool.QueryRow(ctx, `
		SELECT s.name, s.webhook_url, s.webhook_format, s.webhook_secret, r.git_branch, r.git_sha
		FROM suites s JOIN runs r ON r.suite_id = s.id
		WHERE s.id = $1 AND r.id = $2`, suiteID, runID,
	).Scan(&suiteName, &url, &format, &secret, &branch, &sha)
	if err != nil || url == "" {
		return
	}

	payload := webhook.RunNotification{
		Event:            "specwatch.run_failed",
		SuiteID:          suiteID,
		SuiteName:        suiteName,
		RunID:            runID,
		Status:           rollup.Status,
		GitBranch:        branch,
		GitSHA:           sha,
		TotalJobs:        rollup.TotalJobs,
		PassedJobs:       rollup.PassedJobs,
		FailedJobs:       rollup.FailedJobs,
		VisualDiffsCount: rollup.VisualDiffsCount,
		FlakyJobs:        rollup.FlakyJobs,
		TriggeredAt:      time.Now().UTC(),
	}
	res := s.deliverWebhook(ctx, url, webhook.Format(format), secret, payload)
	status := "delivered"
	if res.Error != "" {
		status = "failed"
	}
	if _, err := s.Pool.Exec(ctx, `
		INSERT INTO webhook_deliveries (suite_id, run_id, event_type, target_url, format, status, http_status, latency_ms, error_message)
		VALUES ($1, $2::uuid, $3, $4, $5, $6, $7, $8, $9)`,
		suiteID, runID, payload.Event, url, format, status, res.HTTPStatus, res.LatencyMs, res.Error,
	); err != nil {
		log.Printf("[specwatch-cp] recording webhook delivery for run %s failed: %v", runID, err)
	}
}

// deliverWebhook re-checks the destination at send time (a stored URL may predate the guard, or its DNS may
// have changed since it was saved).
func (s *Server) deliverWebhook(ctx context.Context, url string, format webhook.Format, secret string, payload webhook.RunNotification) webhook.DeliveryResult {
	if err := s.guard().ValidateURL(ctx, url); err != nil {
		return webhook.DeliveryResult{Error: "blocked: " + err.Error()}
	}
	return webhook.Deliver(ctx, s.webhookClient(), url, format, secret, payload)
}
