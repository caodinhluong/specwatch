package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/caodinhluong/specwatch/control-plane/internal/auth"
	"github.com/caodinhluong/specwatch/control-plane/internal/queue"
	"github.com/caodinhluong/specwatch/control-plane/internal/webhook"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func (s *Server) handleJobStart(w http.ResponseWriter, r *http.Request) {
	jobID := chi.URLParam(r, "id")
	var body struct {
		WorkerID string `json:"workerId"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)

	var runID, suiteID, runStatus string
	err := s.Pool.QueryRow(r.Context(), `
		SELECT j.run_id, j.suite_id, r.status
		FROM job_executions j JOIN runs r ON r.id = j.run_id
		WHERE j.id = $1`, jobID,
	).Scan(&runID, &suiteID, &runStatus)
	if err == pgx.ErrNoRows {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "job not found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if runStatus == "cancelled" {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "cancelled": true})
		return
	}

	_, _ = s.Pool.Exec(r.Context(), `
		UPDATE job_executions
		SET status = 'running', worker_id = $1, started_at = NOW()
		WHERE id = $2`, body.WorkerID, jobID)
	_, _ = s.Pool.Exec(r.Context(), `UPDATE runs SET status = 'running' WHERE id = $1 AND status = 'queued'`, runID)

	s.Broker.PublishEvent(queue.LiveEvent{
		Type:    "job.started",
		RunID:   runID,
		SuiteID: suiteID,
		JobID:   jobID,
		Data:    map[string]any{"workerId": body.WorkerID},
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "cancelled": false})
}

type jobCompleteReq struct {
	Status               string          `json:"status"` // passed | failed | visual_diff
	DurationMs           int             `json:"durationMs"`
	AttemptCount         int             `json:"attemptCount"`
	IsFlaky              bool            `json:"isFlaky"`
	Assertions           json.RawMessage `json:"assertions"`
	ConsoleErrors        json.RawMessage `json:"consoleErrors"`
	NetworkErrors        json.RawMessage `json:"networkErrors"`
	Metrics              json.RawMessage `json:"metrics"`
	MaskedBoxes          json.RawMessage `json:"maskedBoxes"`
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

func (s *Server) handleJobComplete(w http.ResponseWriter, r *http.Request) {
	jobID := chi.URLParam(r, "id")
	var req jobCompleteReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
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
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()

	var runID, suiteID, shardKey string
	err = tx.QueryRow(r.Context(), `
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
		    baseline_s3_key = CASE WHEN $10 <> '' THEN $10 ELSE baseline_s3_key END,
		    actual_s3_key = $11,
		    diff_s3_key = $12,
		    diff_pixels = $13,
		    total_pixels = $14,
		    diff_ratio_pct = $15,
		    error_message = $16,
		    worker_id = CASE WHEN $17 <> '' THEN $17 ELSE worker_id END,
		    finished_at = NOW()
		WHERE id = $18
		RETURNING run_id, suite_id, shard_key`,
		req.Status, req.DurationMs, req.AttemptCount, req.IsFlaky,
		string(req.Assertions), string(req.ConsoleErrors), string(req.NetworkErrors),
		string(req.Metrics), string(req.MaskedBoxes),
		req.BaselineS3Key, req.ActualS3Key, req.DiffS3Key,
		req.DiffPixels, req.TotalPixels, req.DiffRatioPct, req.ErrorMessage, req.WorkerID, jobID,
	).Scan(&runID, &suiteID, &shardKey)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "job not found"})
		return
	}

	// Auto-save initial v1 baseline on bootstrap run
	if req.BaselineBootstrapped && req.BaselineS3Key != "" {
		tag, err := tx.Exec(r.Context(), `
			INSERT INTO visual_baselines (suite_id, shard_key, s3_key, width, height, current_version, approved_from_job_id, updated_at)
			VALUES ($1, $2, $3, $4, $5, 1, $6, NOW())
			ON CONFLICT (suite_id, shard_key) DO NOTHING`,
			suiteID, shardKey, req.BaselineS3Key, req.Width, req.Height, jobID,
		)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		if tag.RowsAffected() > 0 {
			versionKey := fmt.Sprintf("baselines/%s/%s/v1.png", suiteID, shardKey)
			_ = s.Store.Copy(r.Context(), req.BaselineS3Key, versionKey)
			_, _ = tx.Exec(r.Context(), `
				INSERT INTO baseline_versions (suite_id, shard_key, version_num, s3_key, width, height, approved_by, approved_from_job_id, note)
				VALUES ($1, $2, 1, $3, $4, $5, 'auto-bootstrap', $6, 'Initial baseline bootstrap')
				ON CONFLICT (suite_id, shard_key, version_num) DO NOTHING`,
				suiteID, shardKey, versionKey, req.Width, req.Height, jobID,
			)
		}
	}

	rollup, err := s.recomputeRunRollupTx(r.Context(), tx, runID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	if err := tx.Commit(r.Context()); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	s.Broker.PublishEvent(queue.LiveEvent{
		Type:    "job.completed",
		RunID:   runID,
		SuiteID: suiteID,
		JobID:   jobID,
		Data:    map[string]any{"status": req.Status, "runStatus": rollup.Status, "diffRatioPct": req.DiffRatioPct, "isFlaky": req.IsFlaky},
	})

	if rollup.JustFinished {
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

	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "runId": runID, "runStatus": rollup.Status})
}

// promoteJobBaselineTx atomically promotes actualS3Key -> canonical baseline + archived vN in baseline_versions.
// Uses pg_advisory_xact_lock on (suiteId:shardKey) so concurrent baseline approvals produce strictly monotonic versions.
func (s *Server) promoteJobBaselineTx(
	ctx context.Context,
	tx pgx.Tx,
	jobID, actorEmail, note string,
) (suiteID, runID, shardKey, canonicalKey string, nextVersion int, err error) {
	var actualKey string
	var width, height int
	err = tx.QueryRow(ctx, `
		SELECT run_id, suite_id, shard_key, actual_s3_key, viewport_width, viewport_height
		FROM job_executions WHERE id = $1`, jobID,
	).Scan(&runID, &suiteID, &shardKey, &actualKey, &width, &height)
	if err != nil {
		return "", "", "", "", 0, err
	}
	if actualKey == "" {
		return "", "", "", "", 0, fmt.Errorf("job has no actual screenshot to promote")
	}

	// Serialize version increment per (suiteId, shardKey)
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, suiteID+":"+shardKey); err != nil {
		return "", "", "", "", 0, err
	}

	var maxVer int
	_ = tx.QueryRow(ctx, `
		SELECT COALESCE(MAX(version_num), 0)::int FROM baseline_versions
		WHERE suite_id = $1 AND shard_key = $2`, suiteID, shardKey,
	).Scan(&maxVer)
	nextVersion = maxVer + 1

	canonicalKey = fmt.Sprintf("baselines/%s/%s.png", suiteID, shardKey)
	versionKey := fmt.Sprintf("baselines/%s/%s/v%d.png", suiteID, shardKey, nextVersion)

	if err = s.Store.Copy(ctx, actualKey, canonicalKey); err != nil {
		return "", "", "", "", 0, fmt.Errorf("S3 copy canonical failed: %w", err)
	}
	if err = s.Store.Copy(ctx, actualKey, versionKey); err != nil {
		return "", "", "", "", 0, fmt.Errorf("S3 copy version archive failed: %w", err)
	}

	_, err = tx.Exec(ctx, `
		INSERT INTO visual_baselines (suite_id, shard_key, s3_key, width, height, current_version, approved_from_job_id, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, NOW())
		ON CONFLICT (suite_id, shard_key)
		DO UPDATE SET s3_key = EXCLUDED.s3_key, current_version = EXCLUDED.current_version, approved_from_job_id = EXCLUDED.approved_from_job_id, updated_at = NOW()`,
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
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()

	suiteID, runID, shardKey, canonicalKey, versionNum, err := s.promoteJobBaselineTx(r.Context(), tx, jobID, u.Email, body.Note)
	if err == pgx.ErrNoRows {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "job not found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	if _, err := s.recomputeRunRollupTx(r.Context(), tx, runID); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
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
		ORDER BY shard_key ASC`, runID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	defer rows.Close()

	var jobIDs []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			jobIDs = append(jobIDs, id)
		}
	}
	if len(jobIDs) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"approvedCount": 0, "runId": runID})
		return
	}

	tx, err := s.Pool.Begin(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()

	var suiteID string
	for _, jid := range jobIDs {
		sid, _, _, _, _, err := s.promoteJobBaselineTx(r.Context(), tx, jid, u.Email, "Bulk approved from run")
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		suiteID = sid
	}

	rollup, err := s.recomputeRunRollupTx(r.Context(), tx, runID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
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
		ApprovedBy string    `json:"approvedBy"`
		Note       string    `json:"note"`
		CreatedAt  time.Time `json:"createdAt"`
	}
	type baselineDTO struct {
		ShardKey       string       `json:"shardKey"`
		S3Key          string       `json:"s3Key"`
		Width          int          `json:"width"`
		Height         int          `json:"height"`
		CurrentVersion int          `json:"currentVersion"`
		UpdatedAt      time.Time    `json:"updatedAt"`
		Versions       []versionDTO `json:"versions"`
	}

	bRows, err := s.Pool.Query(r.Context(), `
		SELECT shard_key, s3_key, width, height, current_version, updated_at
		FROM visual_baselines WHERE suite_id = $1 ORDER BY shard_key ASC`, suiteID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	defer bRows.Close()

	baselines := make([]baselineDTO, 0)
	byKey := map[string]int{}
	for bRows.Next() {
		var b baselineDTO
		if bRows.Scan(&b.ShardKey, &b.S3Key, &b.Width, &b.Height, &b.CurrentVersion, &b.UpdatedAt) == nil {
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

	var versionS3Key string
	var width, height int
	err := s.Pool.QueryRow(r.Context(), `
		SELECT s3_key, width, height FROM baseline_versions
		WHERE suite_id = $1 AND shard_key = $2 AND version_num = $3`,
		suiteID, shardKey, body.VersionNum,
	).Scan(&versionS3Key, &width, &height)
	if err == pgx.ErrNoRows {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "baseline version not found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	canonicalKey := fmt.Sprintf("baselines/%s/%s.png", suiteID, shardKey)
	if err := s.Store.Copy(r.Context(), versionS3Key, canonicalKey); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": fmt.Sprintf("S3 rollback copy failed: %v", err)})
		return
	}

	_, err = s.Pool.Exec(r.Context(), `
		UPDATE visual_baselines
		SET s3_key = $1, width = $2, height = $3, current_version = $4, updated_at = NOW()
		WHERE suite_id = $5 AND shard_key = $6`,
		canonicalKey, width, height, body.VersionNum, suiteID, shardKey,
	)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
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
	res := webhook.Deliver(ctx, s.HTTPClient, url, webhook.Format(format), secret, payload)
	status := "delivered"
	if res.Error != "" {
		status = "failed"
	}
	_, _ = s.Pool.Exec(ctx, `
		INSERT INTO webhook_deliveries (suite_id, run_id, event_type, target_url, format, status, http_status, latency_ms, error_message)
		VALUES ($1, $2::uuid, $3, $4, $5, $6, $7, $8, $9)`,
		suiteID, runID, payload.Event, url, format, status, res.HTTPStatus, res.LatencyMs, res.Error,
	)
}
