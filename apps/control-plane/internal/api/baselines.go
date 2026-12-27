package api

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/caodinhluong/specwatch/control-plane/internal/auth"
	"github.com/caodinhluong/specwatch/control-plane/internal/queue"
	"github.com/caodinhluong/specwatch/control-plane/internal/storage"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Baseline model
//
//	baselines/{suite}/{sha256}.png   image objects, addressed by content and never overwritten
//	baseline_versions                append-only history: which image is v1, v2, ... of a shard
//	visual_baselines.current_version the pointer: which version new jobs are compared with
//
// Approving adds a version and moves the pointer; rolling back only moves the pointer. Both are plain database
// writes, so the image and the version number can never disagree. Images are stored before the transaction
// opens; if the transaction then fails, an unreferenced object is left behind and nothing else.

// currentBaselineSQL lists (shard_key, version, s3_key) of the baselines in force for suite $1.
const currentBaselineSQL = `
	SELECT b.shard_key, v.version_num, v.s3_key
	FROM visual_baselines b
	JOIN baseline_versions v
	  ON v.suite_id = b.suite_id AND v.shard_key = b.shard_key AND v.version_num = b.current_version
	WHERE b.suite_id = $1`

const maxNoteLen = 2000

// lockBaselineTx serialises every writer of one (suite, shard) baseline: bootstrap, approval and rollback.
// A transaction that needs several of these locks must take them in shard_key order.
func lockBaselineTx(ctx context.Context, tx pgx.Tx, suiteID, shardKey string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, suiteID+":"+shardKey)
	return err
}

// storeBaselineImage copies a run's screenshot to its content address and returns the new key.
func (s *Server) storeBaselineImage(ctx context.Context, suiteID, actualKey string) (string, error) {
	data, contentType, err := s.Store.GetBytes(ctx, actualKey)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", actualKey, err)
	}
	key := fmt.Sprintf("baselines/%s/%x.png", suiteID, sha256.Sum256(data))
	exists, err := s.Store.Exists(ctx, key)
	if err != nil {
		return "", fmt.Errorf("check %s: %w", key, err)
	}
	if exists {
		return key, nil
	}
	if err := s.Store.PutBytes(ctx, key, data, contentType); err != nil {
		return "", fmt.Errorf("store %s: %w", key, err)
	}
	return key, nil
}

// bootstrapBaselineTx makes an already stored image v1 of a shard that has no baseline yet. The advisory lock
// makes two first runs finishing together agree on a single v1; it reports false to the one that lost.
func bootstrapBaselineTx(ctx context.Context, tx pgx.Tx, suiteID, shardKey, jobID, s3Key string, width, height int) (bool, error) {
	if err := lockBaselineTx(ctx, tx, suiteID, shardKey); err != nil {
		return false, err
	}
	var exists bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM visual_baselines WHERE suite_id = $1 AND shard_key = $2)`,
		suiteID, shardKey,
	).Scan(&exists); err != nil || exists {
		return false, err
	}
	_, err := addBaselineVersionTx(ctx, tx, suiteID, shardKey, jobID, s3Key, width, height, "auto-bootstrap", "Initial baseline bootstrap")
	return err == nil, err
}

// addBaselineVersionTx appends the next version and points the shard at it. The caller holds the shard's lock.
func addBaselineVersionTx(ctx context.Context, tx pgx.Tx, suiteID, shardKey, jobID, s3Key string, width, height int, approvedBy, note string) (int, error) {
	var version int
	if err := tx.QueryRow(ctx, `
		INSERT INTO baseline_versions (suite_id, shard_key, version_num, s3_key, width, height, approved_by, approved_from_job_id, note)
		SELECT $1, $2, COALESCE(MAX(version_num), 0) + 1, $3, $4, $5, $6, $7, $8
		FROM baseline_versions WHERE suite_id = $1 AND shard_key = $2
		RETURNING version_num`,
		suiteID, shardKey, s3Key, width, height, approvedBy, jobID, note,
	).Scan(&version); err != nil {
		return 0, err
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO visual_baselines (suite_id, shard_key, current_version)
		VALUES ($1, $2, $3)
		ON CONFLICT (suite_id, shard_key)
		DO UPDATE SET current_version = EXCLUDED.current_version, updated_at = NOW()`,
		suiteID, shardKey, version,
	)
	return version, err
}

// checkReviewable refuses a decision on anything but an open visual diff. A failed job's screenshot shows a
// broken page, a running job has no final screenshot, and a passed job has nothing left to decide.
func checkReviewable(status string) error {
	if status != "visual_diff" {
		return conflict("only a visual_diff job can be reviewed; this job is %s", status)
	}
	return nil
}

type approvedBaseline struct {
	RunID, SuiteID, ShardKey, S3Key string
	Version                         int
}

// approveJobTx turns the screenshot of a visual_diff job, already stored at s3Key, into the shard's baseline.
// It writes nothing when it returns a userError, so a bulk approval can skip that job and go on.
func approveJobTx(ctx context.Context, tx pgx.Tx, jobID, s3Key, reviewer, note string) (approvedBaseline, error) {
	a := approvedBaseline{S3Key: s3Key}
	var status string
	var width, height int
	var comparedWith *int
	if err := tx.QueryRow(ctx, `
		SELECT run_id, suite_id, shard_key, status, baseline_version,
		       COALESCE(NULLIF(image_width, 0), viewport_width), COALESCE(NULLIF(image_height, 0), viewport_height)
		FROM job_executions WHERE id = $1 FOR UPDATE`, jobID,
	).Scan(&a.RunID, &a.SuiteID, &a.ShardKey, &status, &comparedWith, &width, &height); err != nil {
		return a, err
	}
	if err := checkReviewable(status); err != nil {
		return a, err
	}
	if err := lockBaselineTx(ctx, tx, a.SuiteID, a.ShardKey); err != nil {
		return a, err
	}

	// The reviewer judged a diff against one particular baseline. If the shard has moved on since, approving
	// would silently discard whatever replaced it.
	var stale bool
	if err := tx.QueryRow(ctx, `
		SELECT (SELECT current_version FROM visual_baselines WHERE suite_id = $1 AND shard_key = $2) IS DISTINCT FROM $3::int`,
		a.SuiteID, a.ShardKey, comparedWith,
	).Scan(&stale); err != nil {
		return a, err
	}
	if stale {
		return a, conflict("the baseline of %s has changed since this job ran; re-run it and review the new diff", a.ShardKey)
	}

	var err error
	if a.Version, err = addBaselineVersionTx(ctx, tx, a.SuiteID, a.ShardKey, jobID, s3Key, width, height, reviewer, note); err != nil {
		return a, err
	}
	// baseline_s3_key, baseline_version and the diff numbers stay as they are: they record what was reviewed.
	if _, err := tx.Exec(ctx, `UPDATE job_executions SET status = 'passed' WHERE id = $1`, jobID); err != nil {
		return a, err
	}
	if err := insertReview(ctx, tx, jobID, "approved", reviewer, note); err != nil {
		return a, err
	}
	return a, insertAudit(ctx, tx, reviewer, "baseline.approved", "baseline", a.ShardKey,
		map[string]any{"suiteId": a.SuiteID, "version": a.Version, "jobId": jobID})
}

func insertReview(ctx context.Context, tx pgx.Tx, jobID, decision, reviewer, note string) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO job_reviews (job_id, decision, reviewer_email, note) VALUES ($1, $2, $3, $4)`,
		jobID, decision, reviewer, note)
	return err
}

// readNote decodes the optional {"note": "..."} body of a review request.
func readNote(r *http.Request) (string, error) {
	var body struct {
		Note string `json:"note"`
	}
	if err := decodeOptionalJSON(r, &body); err != nil {
		return "", err
	}
	note := strings.TrimSpace(body.Note)
	if len(note) > maxNoteLen {
		return "", badRequest("note must be at most %d bytes", maxNoteLen)
	}
	return note, nil
}

func (s *Server) handleApproveBaseline(w http.ResponseWriter, r *http.Request) {
	jobID := chi.URLParam(r, "id")
	if _, err := uuid.Parse(jobID); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid job id"})
		return
	}
	note, err := readNote(r)
	if err != nil {
		s.writeError(w, r, err, "")
		return
	}
	u := auth.UserFromContext(r.Context())

	var suiteID, actualKey, status string
	if err := s.Pool.QueryRow(r.Context(), `
		SELECT suite_id, actual_s3_key, status FROM job_executions WHERE id = $1`, jobID,
	).Scan(&suiteID, &actualKey, &status); err != nil {
		s.writeError(w, r, err, "job not found")
		return
	}
	if err := checkReviewable(status); err != nil {
		s.writeError(w, r, err, "")
		return
	}
	s3Key, err := s.storeReviewedImage(r.Context(), suiteID, actualKey)
	if err != nil {
		s.writeError(w, r, err, "")
		return
	}

	var approved approvedBaseline
	err = pgx.BeginFunc(r.Context(), s.Pool, func(tx pgx.Tx) error {
		var err error
		if approved, err = approveJobTx(r.Context(), tx, jobID, s3Key, u.Email, note); err != nil {
			return err
		}
		_, err = s.recomputeRunRollupTx(r.Context(), tx, approved.RunID)
		return err
	})
	if err != nil {
		s.writeError(w, r, err, "job not found")
		return
	}

	s.Broker.PublishEvent(queue.LiveEvent{Type: "baseline.updated", RunID: approved.RunID, SuiteID: suiteID, JobID: jobID, Data: map[string]any{"shardKey": approved.ShardKey, "version": approved.Version}})
	writeJSON(w, http.StatusOK, map[string]any{
		"approved":      true,
		"baselineS3Key": approved.S3Key,
		"version":       approved.Version,
		"jobId":         jobID,
		"runId":         approved.RunID,
	})
}

// storeReviewedImage is storeBaselineImage for a reviewer's request, where a missing screenshot is an answer
// rather than an outage.
func (s *Server) storeReviewedImage(ctx context.Context, suiteID, actualKey string) (string, error) {
	if actualKey == "" {
		return "", conflict("the job has no screenshot to approve")
	}
	key, err := s.storeBaselineImage(ctx, suiteID, actualKey)
	if storage.IsNotFound(err) {
		return "", conflict("the job's screenshot is no longer in storage; re-run it")
	}
	return key, err
}

// handleApproveAllDiffs approves every diff of a run nobody has decided on yet. Rejected diffs are left alone,
// and diffs that can no longer be approved are reported in "skipped" instead of failing the rest.
func (s *Server) handleApproveAllDiffs(w http.ResponseWriter, r *http.Request) {
	runID := chi.URLParam(r, "id")
	if _, err := uuid.Parse(runID); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid run id"})
		return
	}
	u := auth.UserFromContext(r.Context())

	type candidate struct{ JobID, SuiteID, ShardKey, ActualKey, S3Key string }
	type skippedDiff struct {
		JobID    string `json:"jobId"`
		ShardKey string `json:"shardKey"`
		Reason   string `json:"reason"`
	}
	skipped := []skippedDiff{}
	var ue *userError

	// Processed in shard_key order, which is the order lockBaselineTx requires.
	rows, err := s.Pool.Query(r.Context(), `
		SELECT j.id, j.suite_id, j.shard_key, j.actual_s3_key, ''
		FROM job_executions j
		WHERE j.run_id = $1 AND j.status = 'visual_diff'
		  AND NOT EXISTS (SELECT 1 FROM job_reviews rv WHERE rv.job_id = j.id)
		ORDER BY j.shard_key, j.id`, runID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	found, err := pgx.CollectRows(rows, pgx.RowToStructByPos[candidate])
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	candidates := found[:0]
	for _, c := range found {
		c.S3Key, err = s.storeReviewedImage(r.Context(), c.SuiteID, c.ActualKey)
		if errors.As(err, &ue) {
			skipped = append(skipped, skippedDiff{c.JobID, c.ShardKey, ue.msg})
			continue
		}
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		candidates = append(candidates, c)
	}

	approvedCount := 0
	var rollup rollupResult
	err = pgx.BeginFunc(r.Context(), s.Pool, func(tx pgx.Tx) error {
		// Lock order is jobs by id, then baselines, then the run: the order cancellation and /complete use.
		if _, err := tx.Exec(r.Context(), `SELECT id FROM job_executions WHERE run_id = $1 ORDER BY id FOR UPDATE`, runID); err != nil {
			return err
		}
		// Storing the images took a while. A rejection that arrived in the meantime stands.
		rows, err := tx.Query(r.Context(), `
			SELECT DISTINCT rv.job_id::text FROM job_reviews rv JOIN job_executions j ON j.id = rv.job_id WHERE j.run_id = $1`, runID)
		if err != nil {
			return err
		}
		decided, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		for _, c := range candidates {
			if slices.Contains(decided, c.JobID) {
				skipped = append(skipped, skippedDiff{c.JobID, c.ShardKey, "another reviewer has just decided on this diff"})
				continue
			}
			_, err := approveJobTx(r.Context(), tx, c.JobID, c.S3Key, u.Email, "Bulk approved from run")
			if errors.As(err, &ue) {
				skipped = append(skipped, skippedDiff{c.JobID, c.ShardKey, ue.msg})
				continue
			}
			if err != nil {
				return err
			}
			approvedCount++
		}
		if approvedCount > 0 {
			if err := insertAudit(r.Context(), tx, u.Email, "baseline.bulk_approved", "run", runID, map[string]any{"count": approvedCount, "skipped": len(skipped)}); err != nil {
				return err
			}
		}
		rollup, err = s.recomputeRunRollupTx(r.Context(), tx, runID)
		return err
	})
	if err != nil {
		s.writeError(w, r, err, "run not found")
		return
	}

	if approvedCount > 0 {
		s.Broker.PublishEvent(queue.LiveEvent{Type: "baseline.updated", RunID: runID, SuiteID: candidates[0].SuiteID, Data: map[string]any{"approvedCount": approvedCount, "runStatus": rollup.Status}})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"approvedCount": approvedCount,
		"skipped":       skipped,
		"runId":         runID,
		"runStatus":     rollup.Status,
	})
}

// handleRejectDiff records that a visual diff is a real regression. The job stays visual_diff, so the run stays
// failed; the decision tells everyone that the change was looked at and has to be fixed in the application.
func (s *Server) handleRejectDiff(w http.ResponseWriter, r *http.Request) {
	jobID := chi.URLParam(r, "id")
	if _, err := uuid.Parse(jobID); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid job id"})
		return
	}
	note, err := readNote(r)
	if err == nil && note == "" {
		err = badRequest("a note is required: say what is wrong so the change can be fixed")
	}
	if err != nil {
		s.writeError(w, r, err, "")
		return
	}
	u := auth.UserFromContext(r.Context())

	var runID, suiteID, shardKey, status string
	err = pgx.BeginFunc(r.Context(), s.Pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(r.Context(), `
			SELECT run_id, suite_id, shard_key, status FROM job_executions WHERE id = $1 FOR UPDATE`, jobID,
		).Scan(&runID, &suiteID, &shardKey, &status); err != nil {
			return err
		}
		if err := checkReviewable(status); err != nil {
			return err
		}
		if err := insertReview(r.Context(), tx, jobID, "rejected", u.Email, note); err != nil {
			return err
		}
		return insertAudit(r.Context(), tx, u.Email, "diff.rejected", "job", jobID, map[string]any{"suiteId": suiteID, "runId": runID, "shardKey": shardKey, "note": note})
	})
	if err != nil {
		s.writeError(w, r, err, "job not found")
		return
	}

	s.Broker.PublishEvent(queue.LiveEvent{Type: "job.reviewed", RunID: runID, SuiteID: suiteID, JobID: jobID, Data: map[string]any{"decision": "rejected"}})
	writeJSON(w, http.StatusOK, map[string]any{"rejected": true, "jobId": jobID, "runId": runID})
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

	//nolint:rowserrcheck // ForEachRow checks it
	rows, err := s.Pool.Query(r.Context(), `
		SELECT b.shard_key, b.current_version, b.updated_at,
		       v.id, v.version_num, v.s3_key, v.width, v.height, v.approved_by, v.note, v.created_at
		FROM visual_baselines b
		JOIN baseline_versions v ON v.suite_id = b.suite_id AND v.shard_key = b.shard_key
		WHERE b.suite_id = $1
		ORDER BY b.shard_key ASC, v.version_num DESC`, suiteID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	baselines := make([]baselineDTO, 0)
	var b baselineDTO
	var v versionDTO
	var width, height int
	_, err = pgx.ForEachRow(rows, []any{
		&b.ShardKey, &b.CurrentVersion, &b.UpdatedAt,
		&v.ID, &v.VersionNum, &v.S3Key, &width, &height, &v.ApprovedBy, &v.Note, &v.CreatedAt,
	}, func() error {
		if n := len(baselines); n == 0 || baselines[n-1].ShardKey != b.ShardKey {
			baselines = append(baselines, b)
		}
		cur := &baselines[len(baselines)-1]
		v.URL = s.signArtifactURL(v.S3Key, now)
		if v.VersionNum == cur.CurrentVersion {
			cur.S3Key, cur.URL, cur.Width, cur.Height = v.S3Key, v.URL, width, height
		}
		cur.Versions = append(cur.Versions, v)
		return nil
	})
	if err != nil {
		s.internalError(w, r, err)
		return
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

	var s3Key string
	err := pgx.BeginFunc(r.Context(), s.Pool, func(tx pgx.Tx) error {
		// Same lock as approval and bootstrap, so a rollback cannot interleave with a promotion of the same shard.
		if err := lockBaselineTx(r.Context(), tx, suiteID, shardKey); err != nil {
			return err
		}
		var from int
		if err := tx.QueryRow(r.Context(), `
			SELECT b.current_version, v.s3_key
			FROM visual_baselines b
			JOIN baseline_versions v ON v.suite_id = b.suite_id AND v.shard_key = b.shard_key AND v.version_num = $3
			WHERE b.suite_id = $1 AND b.shard_key = $2`,
			suiteID, shardKey, body.VersionNum,
		).Scan(&from, &s3Key); err != nil {
			return err
		}
		if _, err := tx.Exec(r.Context(), `
			UPDATE visual_baselines SET current_version = $3, updated_at = NOW()
			WHERE suite_id = $1 AND shard_key = $2`, suiteID, shardKey, body.VersionNum); err != nil {
			return err
		}
		return insertAudit(r.Context(), tx, u.Email, "baseline.rollback", "baseline", shardKey,
			map[string]any{"suiteId": suiteID, "rolledBackFromVersion": from, "rolledBackToVersion": body.VersionNum})
	})
	if err != nil {
		s.writeError(w, r, err, "baseline version not found")
		return
	}

	s.Broker.PublishEvent(queue.LiveEvent{Type: "baseline.updated", SuiteID: suiteID, Data: map[string]any{"shardKey": shardKey, "rolledBackTo": body.VersionNum}})
	writeJSON(w, http.StatusOK, map[string]any{
		"rolledBack":     true,
		"shardKey":       shardKey,
		"currentVersion": body.VersionNum,
		"baselineS3Key":  s3Key,
	})
}
