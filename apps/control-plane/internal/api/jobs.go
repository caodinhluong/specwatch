package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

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
// visual_diff to passed (baselines.go).

// queuedSinceSQL is when job j entered the queue. last_published_at is empty for a moment around each publish: the
// first time the job is as old as its row, later (the reaper re-queued it) it has only just come back.
const queuedSinceSQL = `COALESCE(j.last_published_at, CASE WHEN j.publish_count <= 1 THEN j.created_at END, NOW())`

func isTerminalJobStatus(status string) bool {
	switch status {
	case "passed", "failed", "visual_diff", "cancelled":
		return true
	}
	return false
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
	var waited float64
	err = tx.QueryRow(r.Context(), `
		SELECT j.run_id, j.suite_id, j.shard_key, j.status, j.worker_id,
		       (j.lease_expires_at IS NOT NULL AND j.lease_expires_at > NOW()),
		       r.status, EXTRACT(EPOCH FROM NOW() - `+queuedSinceSQL+`)::float8
		FROM job_executions j JOIN runs r ON r.id = j.run_id
		WHERE j.id = $1
		FOR UPDATE OF j`, jobID,
	).Scan(&runID, &suiteID, &shardKey, &jobStatus, &curWorker, &leaseLive, &runStatus, &waited)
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
	// The version is stored with the job: it is what a later approval has to be based on.
	var baselineKey string
	var baselineVersion *int
	err = tx.QueryRow(r.Context(), currentBaselineSQL+` AND b.shard_key = $2`, suiteID, shardKey).Scan(&shardKey, &baselineVersion, &baselineKey)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		s.internalError(w, r, err)
		return
	}
	// Where the baseline was masked: a date that got shorter leaves a strip of the old, wider mask behind.
	baselineMasks := json.RawMessage("[]")
	if baselineVersion != nil {
		err = tx.QueryRow(r.Context(), `
			SELECT j.masked_boxes_json
			FROM baseline_versions v JOIN job_executions j ON j.id = v.approved_from_job_id
			WHERE v.suite_id = $1 AND v.shard_key = $2 AND v.version_num = $3`, suiteID, shardKey, *baselineVersion,
		).Scan(&baselineMasks)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			s.internalError(w, r, err)
			return
		}
	}

	if _, err = tx.Exec(r.Context(), `
		UPDATE job_executions
		SET status = 'running', worker_id = $1, started_at = NOW(),
		    lease_expires_at = NOW() + make_interval(secs => $2), baseline_s3_key = $3, baseline_version = $4
		WHERE id = $5`, body.WorkerID, s.leaseSec(), baselineKey, baselineVersion, jobID); err != nil {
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

	if jobStatus == "queued" {
		jobQueueWait.Observe(max(waited, 0))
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
		"baselineMasks": baselineMasks,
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
// receives the redelivery can start it immediately instead of waiting for the lease to run out. Its message is
// about to enter the queue again, hence the new last_published_at.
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
		SET status = 'queued', lease_expires_at = NULL, started_at = NULL, last_published_at = NOW()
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

	var runID, suiteID, shardKey, curStatus string
	var vpWidth, vpHeight int
	var hasBaseline bool
	err := s.Pool.QueryRow(r.Context(), `
		SELECT run_id, suite_id, shard_key, status, viewport_width, viewport_height,
		       EXISTS (SELECT 1 FROM visual_baselines b WHERE b.suite_id = j.suite_id AND b.shard_key = j.shard_key)
		FROM job_executions j WHERE id = $1`, jobID,
	).Scan(&runID, &suiteID, &shardKey, &curStatus, &vpWidth, &vpHeight, &hasBaseline)
	if err != nil {
		// Only a missing row is a 404; a database failure is a 500 so the worker retries instead of dropping
		// the result.
		s.writeError(w, r, err, "job not found")
		return
	}
	ignore := func(status string) {
		// Duplicate delivery, a late report after cancellation, or a replay after a reviewer already
		// approved the diff. Acknowledge it and change nothing.
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "ignored": true, "status": status, "runId": runID})
	}
	if isTerminalJobStatus(curStatus) {
		ignore(curStatus)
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
	// steps all passed: a screenshot of an error page must never become the reference image. The image is
	// stored before the transaction opens, so no row lock is ever held across a storage call.
	bootstrapKey := ""
	if req.Status == "passed" && req.ActualS3Key != "" && !hasBaseline {
		bootstrapKey, err = s.storeBaselineImage(r.Context(), suiteID, req.ActualS3Key)
		if err != nil {
			s.internalError(w, r, fmt.Errorf("baseline bootstrap for %s/%s: %w", suiteID, shardKey, err))
			return
		}
	}

	tx, err := s.Pool.Begin(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()

	var owner string
	var occupied float64
	if err := tx.QueryRow(r.Context(), `
		SELECT status, worker_id, EXTRACT(EPOCH FROM NOW() - COALESCE(started_at, NOW()))::float8
		FROM job_executions WHERE id = $1 FOR UPDATE`, jobID,
	).Scan(&curStatus, &owner, &occupied); err != nil {
		s.writeError(w, r, err, "job not found")
		return
	}
	// A worker whose lease ran out may still report after another one took the job over. Its result was measured
	// against the baseline of its own /start, not the one the job row now names, so only the owner's counts.
	if isTerminalJobStatus(curStatus) || (curStatus == "running" && req.WorkerID != owner) {
		ignore(curStatus)
		return
	}

	// This runs before the job row is written so the row is updated exactly once per transaction. A second
	// UPDATE of a row this transaction already modified makes PostgreSQL re-run the foreign-key check, which
	// takes a KEY SHARE lock on the run; concurrent completions of one run then deadlock when each tries to
	// upgrade to the FOR UPDATE lock the roll-up needs.
	bootstrapped := false
	if bootstrapKey != "" {
		bootstrapped, err = bootstrapBaselineTx(r.Context(), tx, suiteID, shardKey, jobID, bootstrapKey, req.Width, req.Height)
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
		    baseline_s3_key = CASE WHEN $19 THEN $20 ELSE baseline_s3_key END,
		    baseline_version = CASE WHEN $19 THEN 1 ELSE baseline_version END,
		    lease_expires_at = NULL,
		    finished_at = NOW()
		WHERE id = $21`,
		req.Status, req.DurationMs, req.AttemptCount, req.IsFlaky,
		string(req.Assertions), string(req.ConsoleErrors), string(req.NetworkErrors),
		string(req.Metrics), string(req.MaskedBoxes),
		req.ActualS3Key, req.DiffS3Key,
		req.DiffPixels, req.TotalPixels, req.DiffRatioPct, req.ErrorMessage, req.WorkerID,
		req.Width, req.Height, bootstrapped, bootstrapKey, jobID,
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

	jobsFinished.Add(1, req.Status)
	jobDuration.Observe(occupied, req.Status)
	s.announceRollup(suiteID, runID, jobID, req.Status, map[string]any{"diffRatioPct": req.DiffRatioPct, "isFlaky": req.IsFlaky}, rollup)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                   true,
		"runId":                runID,
		"runStatus":            rollup.Status,
		"baselineBootstrapped": bootstrapped,
	})
}

func (s *Server) dispatchRunWebhook(ctx context.Context, suiteID, runID string, rollup rollupResult) {
	var suiteName, url, format, secret, branch, sha string
	err := s.Pool.QueryRow(ctx, `
		SELECT s.name, s.webhook_url, s.webhook_format, s.webhook_secret, r.git_branch, r.git_sha
		FROM suites s JOIN runs r ON r.suite_id = s.id
		WHERE s.id = $1 AND r.id = $2`, suiteID, runID,
	).Scan(&suiteName, &url, &format, &secret, &branch, &sha)
	if err != nil {
		slog.ErrorContext(ctx, "reading the webhook of a failed run failed", "runId", runID, "error", err)
		return
	}
	if url == "" {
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
		slog.ErrorContext(ctx, "recording a webhook delivery failed", "runId", runID, "error", err)
	}
}

// deliverWebhook re-checks the destination at send time (a stored URL may predate the guard, or its DNS may
// have changed since it was saved).
func (s *Server) deliverWebhook(ctx context.Context, url string, format webhook.Format, secret string, payload webhook.RunNotification) webhook.DeliveryResult {
	var res webhook.DeliveryResult
	if err := s.guard().ValidateURL(ctx, url); err != nil {
		res.Error = "blocked: " + err.Error()
	} else {
		res = webhook.Deliver(ctx, s.webhookClient(), url, format, secret, payload)
		webhookDuration.Observe(float64(res.LatencyMs) / 1000)
	}
	if res.Error == "" {
		webhookDeliveries.Add(1, "delivered")
		return res
	}
	webhookDeliveries.Add(1, "failed")
	// The error text is kept with the delivery. It can contain the URL, which for Slack and Discord is a secret.
	slog.WarnContext(ctx, "webhook delivery failed", "suiteId", payload.SuiteID, "runId", payload.RunID, "event", payload.Event, "httpStatus", res.HTTPStatus)
	return res
}
