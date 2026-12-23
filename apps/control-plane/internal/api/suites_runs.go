package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/caodinhluong/specwatch/control-plane/internal/auth"
	"github.com/caodinhluong/specwatch/control-plane/internal/junit"
	"github.com/caodinhluong/specwatch/control-plane/internal/matrix"
	"github.com/caodinhluong/specwatch/control-plane/internal/queue"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type suiteDTO struct {
	ID                  string              `json:"id"`
	Name                string              `json:"name"`
	Slug                string              `json:"slug"`
	Description         string              `json:"description"`
	TargetBaseURL       string              `json:"targetBaseUrl"`
	Steps               []matrix.Step       `json:"steps"`
	Dataset             []matrix.DatasetRow `json:"dataset"`
	Viewports           []matrix.Viewport   `json:"viewports"`
	MaskSelectors       []string            `json:"maskSelectors"`
	DiffThresholdPct    float64             `json:"diffThresholdPct"`
	MaxRetries          int                 `json:"maxRetries"`
	ScheduleIntervalMin int                 `json:"scheduleIntervalMin"`
	WebhookURL          string              `json:"webhookUrl"`
	WebhookFormat       string              `json:"webhookFormat"`
	WebhookSecret       string              `json:"webhookSecret,omitempty"`
	CreatedAt           time.Time           `json:"createdAt"`
	RunCount            int                 `json:"runCount,omitempty"`
	BaselineCount       int                 `json:"baselineCount,omitempty"`
}

func randomWebhookSecret() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return "whsec_" + hex.EncodeToString(b)
}

func (s *Server) handleListSuites(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	showSecret := u != nil && auth.HasRole(u.Role, auth.RoleAdmin)

	rows, err := s.Pool.Query(r.Context(), `
		SELECT s.id, s.name, s.slug, s.description, s.target_base_url,
		       s.steps_json, s.dataset_json, s.viewports_json, s.mask_selectors_json,
		       s.diff_threshold_pct, s.max_retries, s.schedule_interval_min,
		       s.webhook_url, s.webhook_format, s.webhook_secret, s.created_at,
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
		var stepsRaw, dataRaw, vpRaw, maskRaw []byte
		var secret string
		if err := rows.Scan(
			&item.ID, &item.Name, &item.Slug, &item.Description, &item.TargetBaseURL,
			&stepsRaw, &dataRaw, &vpRaw, &maskRaw,
			&item.DiffThresholdPct, &item.MaxRetries, &item.ScheduleIntervalMin,
			&item.WebhookURL, &item.WebhookFormat, &secret, &item.CreatedAt,
			&item.RunCount, &item.BaselineCount,
		); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		_ = json.Unmarshal(stepsRaw, &item.Steps)
		_ = json.Unmarshal(dataRaw, &item.Dataset)
		_ = json.Unmarshal(vpRaw, &item.Viewports)
		_ = json.Unmarshal(maskRaw, &item.MaskSelectors)
		if item.MaskSelectors == nil {
			item.MaskSelectors = []string{}
		}
		if showSecret {
			item.WebhookSecret = secret
		}
		suites = append(suites, item)
	}
	writeJSON(w, http.StatusOK, map[string]any{"suites": suites})
}

type createSuiteReq struct {
	Name                string              `json:"name"`
	Description         string              `json:"description"`
	TargetBaseURL       string              `json:"targetBaseUrl"`
	Steps               []matrix.Step       `json:"steps"`
	Dataset             []matrix.DatasetRow `json:"dataset"`
	Viewports           []matrix.Viewport   `json:"viewports"`
	MaskSelectors       []string            `json:"maskSelectors"`
	DiffThresholdPct    float64             `json:"diffThresholdPct"`
	MaxRetries          int                 `json:"maxRetries"`
	ScheduleIntervalMin int                 `json:"scheduleIntervalMin"`
	WebhookURL          string              `json:"webhookUrl"`
	WebhookFormat       string              `json:"webhookFormat"`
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
	if req.MaxRetries < 0 {
		req.MaxRetries = 0
	}
	if req.MaxRetries > 3 {
		req.MaxRetries = 3
	}
	if req.ScheduleIntervalMin < 0 {
		req.ScheduleIntervalMin = 0
	}
	if req.WebhookFormat != "slack" && req.WebhookFormat != "discord" {
		req.WebhookFormat = "generic"
	}
	if _, err := matrix.ExpandMatrix(req.TargetBaseURL, req.Steps, req.Dataset, req.Viewports); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	masks := matrix.SanitizeSelectors(req.MaskSelectors)
	slug := fmt.Sprintf("%s-%s", matrix.Slugify(req.Name), uuid.New().String()[:6])
	secret := randomWebhookSecret()

	stepsB, _ := json.Marshal(req.Steps)
	dataB, _ := json.Marshal(req.Dataset)
	vpB, _ := json.Marshal(req.Viewports)
	maskB, _ := json.Marshal(masks)

	var id string
	var createdAt time.Time
	err := s.Pool.QueryRow(r.Context(), `
		INSERT INTO suites
			(name, slug, description, target_base_url, steps_json, dataset_json, viewports_json, mask_selectors_json,
			 diff_threshold_pct, max_retries, schedule_interval_min, webhook_url, webhook_format, webhook_secret)
		VALUES ($1, $2, $3, $4, $5::jsonb, $6::jsonb, $7::jsonb, $8::jsonb, $9, $10, $11, $12, $13, $14)
		RETURNING id, created_at`,
		strings.TrimSpace(req.Name), slug, req.Description, strings.TrimSpace(req.TargetBaseURL),
		string(stepsB), string(dataB), string(vpB), string(maskB),
		req.DiffThresholdPct, req.MaxRetries, req.ScheduleIntervalMin,
		strings.TrimSpace(req.WebhookURL), req.WebhookFormat, secret,
	).Scan(&id, &createdAt)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	u := auth.UserFromContext(r.Context())
	s.recordAudit(r.Context(), u.Email, "suite.created", "suite", id, map[string]any{"name": req.Name, "slug": slug})

	writeJSON(w, http.StatusCreated, map[string]any{
		"suite": suiteDTO{
			ID:                  id,
			Name:                strings.TrimSpace(req.Name),
			Slug:                slug,
			Description:         req.Description,
			TargetBaseURL:       strings.TrimSpace(req.TargetBaseURL),
			Steps:               req.Steps,
			Dataset:             req.Dataset,
			Viewports:           req.Viewports,
			MaskSelectors:       masks,
			DiffThresholdPct:    req.DiffThresholdPct,
			MaxRetries:          req.MaxRetries,
			ScheduleIntervalMin: req.ScheduleIntervalMin,
			WebhookURL:          strings.TrimSpace(req.WebhookURL),
			WebhookFormat:       req.WebhookFormat,
			WebhookSecret:       secret,
			CreatedAt:           createdAt,
		},
	})
}

func (s *Server) handleGetSuite(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if _, err := uuid.Parse(id); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid suite id"})
		return
	}
	u := auth.UserFromContext(r.Context())
	showSecret := u != nil && auth.HasRole(u.Role, auth.RoleAdmin)

	var item suiteDTO
	var stepsRaw, dataRaw, vpRaw, maskRaw []byte
	var secret string
	err := s.Pool.QueryRow(r.Context(), `
		SELECT id, name, slug, description, target_base_url,
		       steps_json, dataset_json, viewports_json, mask_selectors_json,
		       diff_threshold_pct, max_retries, schedule_interval_min,
		       webhook_url, webhook_format, webhook_secret, created_at
		FROM suites WHERE id = $1`, id,
	).Scan(
		&item.ID, &item.Name, &item.Slug, &item.Description, &item.TargetBaseURL,
		&stepsRaw, &dataRaw, &vpRaw, &maskRaw,
		&item.DiffThresholdPct, &item.MaxRetries, &item.ScheduleIntervalMin,
		&item.WebhookURL, &item.WebhookFormat, &secret, &item.CreatedAt,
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
	_ = json.Unmarshal(maskRaw, &item.MaskSelectors)
	if showSecret {
		item.WebhookSecret = secret
	}
	writeJSON(w, http.StatusOK, map[string]any{"suite": item})
}

func (s *Server) handleUpdateSuite(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if _, err := uuid.Parse(id); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid suite id"})
		return
	}

	var cur suiteDTO
	var stepsRaw, dataRaw, vpRaw, maskRaw []byte
	var secret string
	err := s.Pool.QueryRow(r.Context(), `
		SELECT id, name, slug, description, target_base_url,
		       steps_json, dataset_json, viewports_json, mask_selectors_json,
		       diff_threshold_pct, max_retries, schedule_interval_min,
		       webhook_url, webhook_format, webhook_secret, created_at
		FROM suites WHERE id = $1`, id,
	).Scan(
		&cur.ID, &cur.Name, &cur.Slug, &cur.Description, &cur.TargetBaseURL,
		&stepsRaw, &dataRaw, &vpRaw, &maskRaw,
		&cur.DiffThresholdPct, &cur.MaxRetries, &cur.ScheduleIntervalMin,
		&cur.WebhookURL, &cur.WebhookFormat, &secret, &cur.CreatedAt,
	)
	if err == pgx.ErrNoRows {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "suite not found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	_ = json.Unmarshal(stepsRaw, &cur.Steps)
	_ = json.Unmarshal(dataRaw, &cur.Dataset)
	_ = json.Unmarshal(vpRaw, &cur.Viewports)
	_ = json.Unmarshal(maskRaw, &cur.MaskSelectors)

	var patch struct {
		Name                *string              `json:"name"`
		Description         *string              `json:"description"`
		TargetBaseURL       *string              `json:"targetBaseUrl"`
		Steps               *[]matrix.Step       `json:"steps"`
		Dataset             *[]matrix.DatasetRow `json:"dataset"`
		Viewports           *[]matrix.Viewport   `json:"viewports"`
		MaskSelectors       *[]string            `json:"maskSelectors"`
		DiffThresholdPct    *float64             `json:"diffThresholdPct"`
		MaxRetries          *int                 `json:"maxRetries"`
		ScheduleIntervalMin *int                 `json:"scheduleIntervalMin"`
		WebhookURL          *string              `json:"webhookUrl"`
		WebhookFormat       *string              `json:"webhookFormat"`
	}
	if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON payload"})
		return
	}

	if patch.Name != nil && strings.TrimSpace(*patch.Name) != "" {
		cur.Name = strings.TrimSpace(*patch.Name)
	}
	if patch.Description != nil {
		cur.Description = *patch.Description
	}
	if patch.TargetBaseURL != nil && strings.TrimSpace(*patch.TargetBaseURL) != "" {
		cur.TargetBaseURL = strings.TrimSpace(*patch.TargetBaseURL)
	}
	if patch.Steps != nil {
		cur.Steps = *patch.Steps
	}
	if patch.Dataset != nil {
		cur.Dataset = *patch.Dataset
	}
	if patch.Viewports != nil {
		cur.Viewports = *patch.Viewports
	}
	if patch.MaskSelectors != nil {
		cur.MaskSelectors = matrix.SanitizeSelectors(*patch.MaskSelectors)
	}
	if patch.DiffThresholdPct != nil && *patch.DiffThresholdPct > 0 {
		cur.DiffThresholdPct = *patch.DiffThresholdPct
	}
	if patch.MaxRetries != nil && *patch.MaxRetries >= 0 && *patch.MaxRetries <= 3 {
		cur.MaxRetries = *patch.MaxRetries
	}
	if patch.ScheduleIntervalMin != nil && *patch.ScheduleIntervalMin >= 0 {
		cur.ScheduleIntervalMin = *patch.ScheduleIntervalMin
	}
	if patch.WebhookURL != nil {
		cur.WebhookURL = strings.TrimSpace(*patch.WebhookURL)
	}
	if patch.WebhookFormat != nil && (*patch.WebhookFormat == "generic" || *patch.WebhookFormat == "slack" || *patch.WebhookFormat == "discord") {
		cur.WebhookFormat = *patch.WebhookFormat
	}

	if _, err := matrix.ExpandMatrix(cur.TargetBaseURL, cur.Steps, cur.Dataset, cur.Viewports); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	stepsB, _ := json.Marshal(cur.Steps)
	dataB, _ := json.Marshal(cur.Dataset)
	vpB, _ := json.Marshal(cur.Viewports)
	maskB, _ := json.Marshal(cur.MaskSelectors)

	_, err = s.Pool.Exec(r.Context(), `
		UPDATE suites
		SET name = $1, description = $2, target_base_url = $3,
		    steps_json = $4::jsonb, dataset_json = $5::jsonb, viewports_json = $6::jsonb,
		    mask_selectors_json = $7::jsonb, diff_threshold_pct = $8,
		    max_retries = $9, schedule_interval_min = $10,
		    webhook_url = $11, webhook_format = $12, updated_at = NOW()
		WHERE id = $13`,
		cur.Name, cur.Description, cur.TargetBaseURL,
		string(stepsB), string(dataB), string(vpB), string(maskB),
		cur.DiffThresholdPct, cur.MaxRetries, cur.ScheduleIntervalMin,
		cur.WebhookURL, cur.WebhookFormat, id,
	)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	cur.WebhookSecret = secret
	u := auth.UserFromContext(r.Context())
	s.recordAudit(r.Context(), u.Email, "suite.updated", "suite", id, map[string]any{"name": cur.Name})
	writeJSON(w, http.StatusOK, map[string]any{"suite": cur})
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
	u := auth.UserFromContext(r.Context())
	s.recordAudit(r.Context(), u.Email, "suite.deleted", "suite", id, nil)
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

// --- Matrix Trigger, Runs, Cancel, Retry-Failed, JUnit XML & Analytics ---

type triggerRunReq struct {
	TriggerSource     string            `json:"triggerSource"`
	GitSHA            string            `json:"gitSha"`
	GitBranch         string            `json:"gitBranch"`
	TargetOverrideURL string            `json:"targetOverrideUrl"`
	VarOverrides      map[string]string `json:"varOverrides"`
	OnlyShardKeys     []string          `json:"onlyShardKeys,omitempty"`
	ParentRunID       string            `json:"parentRunId,omitempty"`
}

func (s *Server) triggerRunForSuite(ctx context.Context, suiteID string, req triggerRunReq) (string, int, error) {
	var baseURL string
	var stepsRaw, dataRaw, vpRaw, maskRaw []byte
	var threshold float64
	var maxRetries int

	err := s.Pool.QueryRow(ctx, `
		SELECT target_base_url, steps_json, dataset_json, viewports_json, mask_selectors_json, diff_threshold_pct, max_retries
		FROM suites WHERE id = $1`, suiteID,
	).Scan(&baseURL, &stepsRaw, &dataRaw, &vpRaw, &maskRaw, &threshold, &maxRetries)
	if err != nil {
		return "", 0, err
	}

	var steps []matrix.Step
	var dataset []matrix.DatasetRow
	var viewports []matrix.Viewport
	var masks []string
	_ = json.Unmarshal(stepsRaw, &steps)
	_ = json.Unmarshal(dataRaw, &dataset)
	_ = json.Unmarshal(vpRaw, &viewports)
	_ = json.Unmarshal(maskRaw, &masks)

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

	if len(req.OnlyShardKeys) > 0 {
		allowed := make(map[string]bool, len(req.OnlyShardKeys))
		for _, k := range req.OnlyShardKeys {
			allowed[k] = true
		}
		filtered := make([]matrix.ExpandedShard, 0, len(req.OnlyShardKeys))
		for _, sh := range shards {
			if allowed[sh.ShardKey] {
				filtered = append(filtered, sh)
			}
		}
		shards = filtered
		if len(shards) == 0 {
			return "", 0, fmt.Errorf("no matching shards found to retry")
		}
	}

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

	var parentPtr *string
	if req.ParentRunID != "" {
		parentPtr = &req.ParentRunID
	}

	var runID string
	err = tx.QueryRow(ctx, `
		INSERT INTO runs (suite_id, parent_run_id, trigger_source, git_sha, git_branch, target_override_url, status, total_jobs, started_at)
		VALUES ($1, $2::uuid, $3, $4, $5, $6, 'queued', $7, NOW())
		RETURNING id`,
		suiteID, parentPtr, triggerSource, req.GitSHA, branch, req.TargetOverrideURL, len(shards),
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
			MaskSelectors:    masks,
			MaxRetries:       maxRetries,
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

	s.Broker.PublishEvent(queue.LiveEvent{
		Type:    "run.created",
		RunID:   runID,
		SuiteID: suiteID,
		Data:    map[string]any{"totalJobs": len(messages), "triggerSource": triggerSource},
	})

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
	ID               string     `json:"id"`
	SuiteID          string     `json:"suiteId"`
	SuiteName        string     `json:"suiteName"`
	ParentRunID      *string    `json:"parentRunId,omitempty"`
	TriggerSource    string     `json:"triggerSource"`
	GitSHA           string     `json:"gitSha"`
	GitBranch        string     `json:"gitBranch"`
	Status           string     `json:"status"`
	TotalJobs        int        `json:"totalJobs"`
	PassedJobs       int        `json:"passedJobs"`
	FailedJobs       int        `json:"failedJobs"`
	VisualDiffsCount int        `json:"visualDiffsCount"`
	FlakyJobs        int        `json:"flakyJobs"`
	StartedAt        *time.Time `json:"startedAt"`
	FinishedAt       *time.Time `json:"finishedAt"`
	CancelledAt      *time.Time `json:"cancelledAt,omitempty"`
	CreatedAt        time.Time  `json:"createdAt"`
}

func (s *Server) handleListRuns(w http.ResponseWriter, r *http.Request) {
	suiteID := r.URL.Query().Get("suiteId")
	var rows pgx.Rows
	var err error
	if suiteID != "" {
		rows, err = s.Pool.Query(r.Context(), `
			SELECT r.id, r.suite_id, s.name, r.parent_run_id::text, r.trigger_source, r.git_sha, r.git_branch,
			       r.status, r.total_jobs, r.passed_jobs, r.failed_jobs, r.visual_diffs_count, r.flaky_jobs,
			       r.started_at, r.finished_at, r.cancelled_at, r.created_at
			FROM runs r JOIN suites s ON s.id = r.suite_id
			WHERE r.suite_id = $1
			ORDER BY r.created_at DESC LIMIT 30`, suiteID)
	} else {
		rows, err = s.Pool.Query(r.Context(), `
			SELECT r.id, r.suite_id, s.name, r.parent_run_id::text, r.trigger_source, r.git_sha, r.git_branch,
			       r.status, r.total_jobs, r.passed_jobs, r.failed_jobs, r.visual_diffs_count, r.flaky_jobs,
			       r.started_at, r.finished_at, r.cancelled_at, r.created_at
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
			&item.ID, &item.SuiteID, &item.SuiteName, &item.ParentRunID, &item.TriggerSource, &item.GitSHA, &item.GitBranch,
			&item.Status, &item.TotalJobs, &item.PassedJobs, &item.FailedJobs, &item.VisualDiffsCount, &item.FlakyJobs,
			&item.StartedAt, &item.FinishedAt, &item.CancelledAt, &item.CreatedAt,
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
	AttemptCount   int             `json:"attemptCount"`
	IsFlaky        bool            `json:"isFlaky"`
	Assertions     json.RawMessage `json:"assertions"`
	ConsoleErrors  json.RawMessage `json:"consoleErrors"`
	NetworkErrors  json.RawMessage `json:"networkErrors"`
	Metrics        json.RawMessage `json:"metrics"`
	MaskedBoxes    json.RawMessage `json:"maskedBoxes"`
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

func (s *Server) fetchRunAndJobs(ctx context.Context, runID string) (*runDTO, []jobDTO, error) {
	var run runDTO
	err := s.Pool.QueryRow(ctx, `
		SELECT r.id, r.suite_id, s.name, r.parent_run_id::text, r.trigger_source, r.git_sha, r.git_branch,
		       r.status, r.total_jobs, r.passed_jobs, r.failed_jobs, r.visual_diffs_count, r.flaky_jobs,
		       r.started_at, r.finished_at, r.cancelled_at, r.created_at
		FROM runs r JOIN suites s ON s.id = r.suite_id
		WHERE r.id = $1`, runID,
	).Scan(
		&run.ID, &run.SuiteID, &run.SuiteName, &run.ParentRunID, &run.TriggerSource, &run.GitSHA, &run.GitBranch,
		&run.Status, &run.TotalJobs, &run.PassedJobs, &run.FailedJobs, &run.VisualDiffsCount, &run.FlakyJobs,
		&run.StartedAt, &run.FinishedAt, &run.CancelledAt, &run.CreatedAt,
	)
	if err != nil {
		return nil, nil, err
	}

	jRows, err := s.Pool.Query(ctx, `
		SELECT id, run_id, suite_id, shard_key, row_index, row_name, row_vars_json,
		       viewport_name, viewport_width, viewport_height, status, duration_ms,
		       attempt_count, is_flaky, assertions_json, console_errors_json, network_errors_json,
		       metrics_json, masked_boxes_json,
		       baseline_s3_key, actual_s3_key, diff_s3_key,
		       diff_pixels, total_pixels, diff_ratio_pct, error_message, worker_id,
		       started_at, finished_at
		FROM job_executions
		WHERE run_id = $1
		ORDER BY row_index ASC, viewport_name ASC`, runID)
	if err != nil {
		return nil, nil, err
	}
	defer jRows.Close()

	jobs := make([]jobDTO, 0)
	for jRows.Next() {
		var j jobDTO
		if err := jRows.Scan(
			&j.ID, &j.RunID, &j.SuiteID, &j.ShardKey, &j.RowIndex, &j.RowName, &j.RowVars,
			&j.ViewportName, &j.ViewportWidth, &j.ViewportHeight, &j.Status, &j.DurationMs,
			&j.AttemptCount, &j.IsFlaky, &j.Assertions, &j.ConsoleErrors, &j.NetworkErrors,
			&j.Metrics, &j.MaskedBoxes,
			&j.BaselineS3Key, &j.ActualS3Key, &j.DiffS3Key,
			&j.DiffPixels, &j.TotalPixels, &j.DiffRatioPct, &j.ErrorMessage, &j.WorkerID,
			&j.StartedAt, &j.FinishedAt,
		); err != nil {
			return nil, nil, err
		}
		jobs = append(jobs, j)
	}
	return &run, jobs, nil
}

func (s *Server) handleGetRun(w http.ResponseWriter, r *http.Request) {
	runID := chi.URLParam(r, "id")
	if _, err := uuid.Parse(runID); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid run id"})
		return
	}
	run, jobs, err := s.fetchRunAndJobs(r.Context(), runID)
	if err == pgx.ErrNoRows {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "run not found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"run": run, "jobs": jobs})
}

func (s *Server) handleCancelRun(w http.ResponseWriter, r *http.Request) {
	runID := chi.URLParam(r, "id")
	if _, err := uuid.Parse(runID); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid run id"})
		return
	}

	tx, err := s.Pool.Begin(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()

	var suiteID string
	err = tx.QueryRow(r.Context(), `
		UPDATE runs
		SET status = 'cancelled', cancelled_at = NOW(), finished_at = COALESCE(finished_at, NOW())
		WHERE id = $1 AND status IN ('queued', 'running')
		RETURNING suite_id`, runID,
	).Scan(&suiteID)
	if err == pgx.ErrNoRows {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "run is already completed or not found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	_, _ = tx.Exec(r.Context(), `
		UPDATE job_executions
		SET status = 'cancelled', finished_at = NOW()
		WHERE run_id = $1 AND status IN ('queued', 'running')`, runID)

	if err := tx.Commit(r.Context()); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	u := auth.UserFromContext(r.Context())
	s.recordAudit(r.Context(), u.Email, "run.cancelled", "run", runID, nil)
	s.Broker.PublishEvent(queue.LiveEvent{Type: "run.updated", RunID: runID, SuiteID: suiteID, Data: map[string]any{"status": "cancelled"}})
	writeJSON(w, http.StatusOK, map[string]any{"cancelled": true, "runId": runID})
}

func (s *Server) handleRetryFailedShards(w http.ResponseWriter, r *http.Request) {
	runID := chi.URLParam(r, "id")
	if _, err := uuid.Parse(runID); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid run id"})
		return
	}

	var suiteID, gitSHA, gitBranch, targetOverride string
	err := s.Pool.QueryRow(r.Context(), `
		SELECT suite_id, git_sha, git_branch, target_override_url FROM runs WHERE id = $1`, runID,
	).Scan(&suiteID, &gitSHA, &gitBranch, &targetOverride)
	if err == pgx.ErrNoRows {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "run not found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	rows, err := s.Pool.Query(r.Context(), `
		SELECT shard_key FROM job_executions
		WHERE run_id = $1 AND status IN ('failed', 'visual_diff', 'cancelled')`, runID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	defer rows.Close()

	var failedKeys []string
	for rows.Next() {
		var k string
		if rows.Scan(&k) == nil {
			failedKeys = append(failedKeys, k)
		}
	}
	if len(failedKeys) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "run has no failed or diff shards to retry"})
		return
	}

	newRunID, totalJobs, err := s.triggerRunForSuite(r.Context(), suiteID, triggerRunReq{
		TriggerSource:     "retry_failed",
		GitSHA:            gitSHA,
		GitBranch:         gitBranch,
		TargetOverrideURL: targetOverride,
		OnlyShardKeys:     failedKeys,
		ParentRunID:       runID,
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	u := auth.UserFromContext(r.Context())
	s.recordAudit(r.Context(), u.Email, "run.retry_failed", "run", newRunID, map[string]any{"parentRunId": runID, "shards": failedKeys})
	writeJSON(w, http.StatusAccepted, map[string]any{
		"runId":       newRunID,
		"parentRunId": runID,
		"totalJobs":   totalJobs,
		"shardKeys":   failedKeys,
	})
}

func (s *Server) handleRunJUnitXML(w http.ResponseWriter, r *http.Request) {
	runID := chi.URLParam(r, "id")
	if _, err := uuid.Parse(runID); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid run id"})
		return
	}
	run, jobs, err := s.fetchRunAndJobs(r.Context(), runID)
	if err == pgx.ErrNoRows {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "run not found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	jJobs := make([]junit.JobResult, 0, len(jobs))
	for _, j := range jobs {
		jJobs = append(jJobs, junit.JobResult{
			ShardKey:     j.ShardKey,
			RowName:      j.RowName,
			ViewportName: j.ViewportName,
			Status:       j.Status,
			DurationMs:   j.DurationMs,
			DiffRatioPct: j.DiffRatioPct,
			ErrorMessage: j.ErrorMessage,
			IsFlaky:      j.IsFlaky,
			AttemptCount: j.AttemptCount,
		})
	}
	xmlBytes, err := junit.BuildXML(junit.RunSummary{
		RunID:      run.ID,
		SuiteName:  run.SuiteName,
		Status:     run.Status,
		CreatedAt:  run.CreatedAt,
		TotalJobs:  run.TotalJobs,
		FailedJobs: run.FailedJobs,
	}, jJobs)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="specwatch-run-%s.xml"`, run.ID[:8]))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(xmlBytes)
}

func (s *Server) handleSuiteAnalytics(w http.ResponseWriter, r *http.Request) {
	suiteID := chi.URLParam(r, "id")
	if _, err := uuid.Parse(suiteID); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid suite id"})
		return
	}

	// Pass-rate trend across last 20 finished runs
	trendRows, err := s.Pool.Query(r.Context(), `
		SELECT id, status, total_jobs, passed_jobs, failed_jobs, visual_diffs_count, flaky_jobs, git_branch, created_at
		FROM runs
		WHERE suite_id = $1 AND status IN ('passed', 'failed')
		ORDER BY created_at DESC LIMIT 20`, suiteID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	defer trendRows.Close()

	type trendPoint struct {
		RunID       string    `json:"runId"`
		Status      string    `json:"status"`
		PassRatePct float64   `json:"passRatePct"`
		TotalJobs   int       `json:"totalJobs"`
		FlakyJobs   int       `json:"flakyJobs"`
		VisualDiffs int       `json:"visualDiffs"`
		GitBranch   string    `json:"gitBranch"`
		CreatedAt   time.Time `json:"createdAt"`
	}
	trend := make([]trendPoint, 0)
	for trendRows.Next() {
		var tp trendPoint
		var passed, failed int
		if trendRows.Scan(&tp.RunID, &tp.Status, &tp.TotalJobs, &passed, &failed, &tp.VisualDiffs, &tp.FlakyJobs, &tp.GitBranch, &tp.CreatedAt) == nil {
			if tp.TotalJobs > 0 {
				tp.PassRatePct = float64(int(float64(passed)/float64(tp.TotalJobs)*1000)) / 10.0
			}
			trend = append(trend, tp)
		}
	}

	// Per-shard flakiness & latency breakdown
	shardRows, err := s.Pool.Query(r.Context(), `
		SELECT shard_key, viewport_name,
		       COUNT(*)::int AS total_runs,
		       COUNT(*) FILTER (WHERE is_flaky = TRUE)::int AS flaky_runs,
		       COUNT(*) FILTER (WHERE status IN ('failed', 'visual_diff'))::int AS failed_runs,
		       COALESCE(ROUND(AVG(duration_ms))::int, 0) AS avg_ms,
		       COALESCE(PERCENTILE_CONT(0.95) WITHIN GROUP (ORDER BY duration_ms)::int, 0) AS p95_ms
		FROM job_executions
		WHERE suite_id = $1 AND status IN ('passed', 'failed', 'visual_diff')
		GROUP BY shard_key, viewport_name
		ORDER BY flaky_runs DESC, failed_runs DESC, shard_key ASC`, suiteID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	defer shardRows.Close()

	type shardStat struct {
		ShardKey    string  `json:"shardKey"`
		Viewport    string  `json:"viewport"`
		TotalRuns   int     `json:"totalRuns"`
		FlakyRuns   int     `json:"flakyRuns"`
		FailedRuns  int     `json:"failedRuns"`
		FlakeRate   float64 `json:"flakeRatePct"`
		AvgDuration int     `json:"avgDurationMs"`
		P95Duration int     `json:"p95DurationMs"`
	}
	shards := make([]shardStat, 0)
	for shardRows.Next() {
		var st shardStat
		if shardRows.Scan(&st.ShardKey, &st.Viewport, &st.TotalRuns, &st.FlakyRuns, &st.FailedRuns, &st.AvgDuration, &st.P95Duration) == nil {
			if st.TotalRuns > 0 {
				st.FlakeRate = float64(int(float64(st.FlakyRuns)/float64(st.TotalRuns)*1000)) / 10.0
			}
			shards = append(shards, st)
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"suiteId": suiteID,
		"trend":   trend,
		"shards":  shards,
	})
}
