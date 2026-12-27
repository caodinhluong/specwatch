package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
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
	MaxDiffPixels       int                 `json:"maxDiffPixels"`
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
		       s.diff_threshold_pct, s.max_diff_pixels, s.max_retries, s.schedule_interval_min,
		       s.webhook_url, s.webhook_format, s.webhook_secret, s.created_at,
		       (SELECT COUNT(*)::int FROM runs r WHERE r.suite_id = s.id) AS run_count,
		       (SELECT COUNT(*)::int FROM visual_baselines vb WHERE vb.suite_id = s.id) AS baseline_count
		FROM suites s
		ORDER BY s.created_at ASC`)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	defer rows.Close()

	suites := make([]suiteDTO, 0)
	for rows.Next() {
		var item suiteDTO
		var secret string
		if err := rows.Scan(
			&item.ID, &item.Name, &item.Slug, &item.Description, &item.TargetBaseURL,
			&item.Steps, &item.Dataset, &item.Viewports, &item.MaskSelectors,
			&item.DiffThresholdPct, &item.MaxDiffPixels, &item.MaxRetries, &item.ScheduleIntervalMin,
			&item.WebhookURL, &item.WebhookFormat, &secret, &item.CreatedAt,
			&item.RunCount, &item.BaselineCount,
		); err != nil {
			s.internalError(w, r, fmt.Errorf("suite %s: %w", item.ID, err))
			return
		}
		if item.MaskSelectors == nil {
			item.MaskSelectors = []string{}
		}
		if showSecret {
			item.WebhookSecret = secret
		}
		suites = append(suites, item)
	}
	if err := rows.Err(); err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"suites": suites})
}

// defaultMaxDiffPixels is what a new suite allows. Rendering the same page twice in the same worker image gives
// identical pixels, while turning a full stop into a comma already changes about ten.
const (
	defaultMaxDiffPixels = 5
	errMaxDiffPixels     = "maxDiffPixels must be between 0 (no absolute limit) and 100000000"
)

func validMaxDiffPixels(n int) bool { return n >= 0 && n <= 100_000_000 }

type createSuiteReq struct {
	Name                string              `json:"name"`
	Description         string              `json:"description"`
	TargetBaseURL       string              `json:"targetBaseUrl"`
	Steps               []matrix.Step       `json:"steps"`
	Dataset             []matrix.DatasetRow `json:"dataset"`
	Viewports           []matrix.Viewport   `json:"viewports"`
	MaskSelectors       []string            `json:"maskSelectors"`
	DiffThresholdPct    float64             `json:"diffThresholdPct"`
	MaxDiffPixels       *int                `json:"maxDiffPixels"`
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
	maxDiffPixels := defaultMaxDiffPixels
	if req.MaxDiffPixels != nil {
		maxDiffPixels = *req.MaxDiffPixels
	}
	if !validMaxDiffPixels(maxDiffPixels) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": errMaxDiffPixels})
		return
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
	shards, err := matrix.ExpandMatrix(req.TargetBaseURL, req.Steps, req.Dataset, req.Viewports)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := validateExpectedStatus(shards); err != nil {
		s.writeError(w, r, err, "")
		return
	}
	if err := s.validateSuiteURLs(r.Context(), req.TargetBaseURL, req.WebhookURL, shards); err != nil {
		s.writeError(w, r, err, "")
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
	err = s.Pool.QueryRow(r.Context(), `
		INSERT INTO suites
			(name, slug, description, target_base_url, steps_json, dataset_json, viewports_json, mask_selectors_json,
			 diff_threshold_pct, max_retries, schedule_interval_min, webhook_url, webhook_format, webhook_secret, max_diff_pixels)
		VALUES ($1, $2, $3, $4, $5::jsonb, $6::jsonb, $7::jsonb, $8::jsonb, $9, $10, $11, $12, $13, $14, $15)
		RETURNING id, created_at`,
		strings.TrimSpace(req.Name), slug, req.Description, strings.TrimSpace(req.TargetBaseURL),
		string(stepsB), string(dataB), string(vpB), string(maskB),
		req.DiffThresholdPct, req.MaxRetries, req.ScheduleIntervalMin,
		strings.TrimSpace(req.WebhookURL), req.WebhookFormat, secret, maxDiffPixels,
	).Scan(&id, &createdAt)
	if err != nil {
		s.internalError(w, r, err)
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
			MaxDiffPixels:       maxDiffPixels,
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
	var secret string
	err := s.Pool.QueryRow(r.Context(), `
		SELECT id, name, slug, description, target_base_url,
		       steps_json, dataset_json, viewports_json, mask_selectors_json,
		       diff_threshold_pct, max_diff_pixels, max_retries, schedule_interval_min,
		       webhook_url, webhook_format, webhook_secret, created_at
		FROM suites WHERE id = $1`, id,
	).Scan(
		&item.ID, &item.Name, &item.Slug, &item.Description, &item.TargetBaseURL,
		&item.Steps, &item.Dataset, &item.Viewports, &item.MaskSelectors,
		&item.DiffThresholdPct, &item.MaxDiffPixels, &item.MaxRetries, &item.ScheduleIntervalMin,
		&item.WebhookURL, &item.WebhookFormat, &secret, &item.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "suite not found"})
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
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
	var secret string
	err := s.Pool.QueryRow(r.Context(), `
		SELECT id, name, slug, description, target_base_url,
		       steps_json, dataset_json, viewports_json, mask_selectors_json,
		       diff_threshold_pct, max_diff_pixels, max_retries, schedule_interval_min,
		       webhook_url, webhook_format, webhook_secret, created_at
		FROM suites WHERE id = $1`, id,
	).Scan(
		&cur.ID, &cur.Name, &cur.Slug, &cur.Description, &cur.TargetBaseURL,
		&cur.Steps, &cur.Dataset, &cur.Viewports, &cur.MaskSelectors,
		&cur.DiffThresholdPct, &cur.MaxDiffPixels, &cur.MaxRetries, &cur.ScheduleIntervalMin,
		&cur.WebhookURL, &cur.WebhookFormat, &secret, &cur.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "suite not found"})
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}

	var patch struct {
		Name                *string              `json:"name"`
		Description         *string              `json:"description"`
		TargetBaseURL       *string              `json:"targetBaseUrl"`
		Steps               *[]matrix.Step       `json:"steps"`
		Dataset             *[]matrix.DatasetRow `json:"dataset"`
		Viewports           *[]matrix.Viewport   `json:"viewports"`
		MaskSelectors       *[]string            `json:"maskSelectors"`
		DiffThresholdPct    *float64             `json:"diffThresholdPct"`
		MaxDiffPixels       *int                 `json:"maxDiffPixels"`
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
	if patch.MaxDiffPixels != nil {
		if !validMaxDiffPixels(*patch.MaxDiffPixels) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": errMaxDiffPixels})
			return
		}
		cur.MaxDiffPixels = *patch.MaxDiffPixels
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

	shards, err := matrix.ExpandMatrix(cur.TargetBaseURL, cur.Steps, cur.Dataset, cur.Viewports)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := validateExpectedStatus(shards); err != nil {
		s.writeError(w, r, err, "")
		return
	}
	if err := s.validateSuiteURLs(r.Context(), cur.TargetBaseURL, cur.WebhookURL, shards); err != nil {
		s.writeError(w, r, err, "")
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
		    webhook_url = $11, webhook_format = $12, max_diff_pixels = $13, updated_at = NOW()
		WHERE id = $14`,
		cur.Name, cur.Description, cur.TargetBaseURL,
		string(stepsB), string(dataB), string(vpB), string(maskB),
		cur.DiffThresholdPct, cur.MaxRetries, cur.ScheduleIntervalMin,
		cur.WebhookURL, cur.WebhookFormat, cur.MaxDiffPixels, id,
	)
	if err != nil {
		s.internalError(w, r, err)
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
		s.internalError(w, r, err)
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

var httpStatusRe = regexp.MustCompile(`^[1-5]\d\d$`)

// validateExpectedStatus refuses a goto step whose expected status is no status. The worker would have to ignore
// it, and the author would believe that an error page is being tested. Only checked when a suite is saved.
func validateExpectedStatus(shards []matrix.ExpandedShard) error {
	for _, sh := range shards {
		for i, st := range sh.Steps {
			want := strings.TrimSpace(st.Expected)
			if st.Action == "goto" && want != "" && !httpStatusRe.MatchString(want) {
				return badRequest("step %d (goto): expected must be an HTTP status such as 404, got %q", i+1, st.Expected)
			}
		}
	}
	return nil
}

// validateSuiteURLs applies the network guard to everything a suite can make SpecWatch connect to: the
// target base URL, every absolute URL a goto step expands to, and the webhook.
func (s *Server) validateSuiteURLs(ctx context.Context, targetBaseURL, webhookURL string, shards []matrix.ExpandedShard) error {
	if err := s.guard().ValidateURL(ctx, targetBaseURL); err != nil {
		return badRequest("targetBaseUrl: %v", err)
	}
	if err := s.validateGotoTargets(ctx, shards); err != nil {
		return err
	}
	if strings.TrimSpace(webhookURL) != "" {
		if err := s.guard().ValidateURL(ctx, webhookURL); err != nil {
			return badRequest("webhookUrl: %v", err)
		}
	}
	return nil
}

// validateGotoTargets checks each distinct origin reached by a goto step once (one DNS lookup per origin,
// not per shard).
func (s *Server) validateGotoTargets(ctx context.Context, shards []matrix.ExpandedShard) error {
	checked := map[string]bool{}
	for _, sh := range shards {
		for idx, st := range sh.Steps {
			if st.Action != "goto" {
				continue
			}
			origin := st.Target
			if u, err := url.Parse(st.Target); err == nil && u.Host != "" {
				origin = u.Scheme + "://" + u.Host
			}
			if checked[origin] {
				continue
			}
			checked[origin] = true
			if err := s.guard().ValidateURL(ctx, st.Target); err != nil {
				return badRequest("row %q step %d (goto): %v", sh.RowName, idx+1, err)
			}
		}
	}
	return nil
}

func (s *Server) triggerRunForSuite(ctx context.Context, suiteID string, req triggerRunReq) (string, int, error) {
	var baseURL string
	var steps []matrix.Step
	var dataset []matrix.DatasetRow
	var viewports []matrix.Viewport
	var masks []string
	var threshold float64
	var maxDiffPixels, maxRetries int

	err := s.Pool.QueryRow(ctx, `
		SELECT target_base_url, steps_json, dataset_json, viewports_json, mask_selectors_json, diff_threshold_pct, max_diff_pixels, max_retries
		FROM suites WHERE id = $1`, suiteID,
	).Scan(&baseURL, &steps, &dataset, &viewports, &masks, &threshold, &maxDiffPixels, &maxRetries)
	if err != nil {
		return "", 0, err
	}

	if len(req.VarOverrides) > 0 {
		if _, clash := req.VarOverrides[matrix.ReservedVarBaseURL]; clash {
			return "", 0, badRequest("varOverrides may not set %q; use targetOverrideUrl (admin only)", matrix.ReservedVarBaseURL)
		}
		if len(dataset) == 0 {
			// Without this the implicit "default" row is created inside ExpandMatrix and silently ignores
			// the overrides.
			dataset = []matrix.DatasetRow{{Name: "default", Vars: map[string]string{}}}
		}
		for i := range dataset {
			merged := make(map[string]string, len(dataset[i].Vars)+len(req.VarOverrides))
			for k, v := range dataset[i].Vars {
				merged[k] = v
			}
			for k, v := range req.VarOverrides {
				merged[k] = v
			}
			dataset[i].Vars = merged
		}
	}

	effectiveBase := baseURL
	if strings.TrimSpace(req.TargetOverrideURL) != "" {
		effectiveBase = strings.TrimSpace(req.TargetOverrideURL)
	}
	if err := s.guard().ValidateURL(ctx, effectiveBase); err != nil {
		return "", 0, badRequest("target URL: %v", err)
	}

	shards, err := matrix.ExpandMatrix(effectiveBase, steps, dataset, viewports)
	if err != nil {
		return "", 0, badRequest("%v", err)
	}
	if err := s.validateGotoTargets(ctx, shards); err != nil {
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
			return "", 0, badRequest("no matching shards found to retry")
		}
	}

	type baselineRef struct {
		version *int
		s3Key   string
	}
	baselines := map[string]baselineRef{}
	bRows, err := s.Pool.Query(ctx, currentBaselineSQL, suiteID) //nolint:rowserrcheck // ForEachRow checks it
	if err != nil {
		return "", 0, err
	}
	var k string
	var ref baselineRef
	if _, err := pgx.ForEachRow(bRows, []any{&k, &ref.version, &ref.s3Key}, func() error {
		baselines[k] = ref
		return nil
	}); err != nil {
		return "", 0, err
	}

	triggerSource := req.TriggerSource
	if triggerSource == "" {
		triggerSource = "manual"
	}
	branch := req.GitBranch
	if branch == "" {
		branch = "main"
	}
	overridesB, _ := json.Marshal(req.VarOverrides)
	if len(req.VarOverrides) == 0 {
		overridesB = []byte(`{}`)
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
		INSERT INTO runs (suite_id, parent_run_id, trigger_source, git_sha, git_branch, target_override_url, var_overrides_json, status, total_jobs, started_at)
		VALUES ($1, $2::uuid, $3, $4, $5, $6, $7::jsonb, 'queued', $8, NOW())
		RETURNING id`,
		suiteID, parentPtr, triggerSource, req.GitSHA, branch, strings.TrimSpace(req.TargetOverrideURL), string(overridesB), len(shards),
	).Scan(&runID)
	if err != nil {
		return "", 0, err
	}

	// Each job row is written together with the exact message a worker will receive. last_published_at stays
	// NULL until JetStream accepts it, so a crash between this commit and the publish below loses nothing:
	// the reaper publishes whatever is still unpublished.
	type pending struct {
		jobID   string
		payload []byte
	}
	outbox := make([]pending, 0, len(shards))
	for _, sh := range shards {
		varsB, _ := json.Marshal(sh.RowVars)
		baseline := baselines[sh.ShardKey]
		jobID := uuid.NewString()
		payload, err := json.Marshal(queue.JobMessage{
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
			BaselineS3Key:    baseline.s3Key,
			DiffThresholdPct: threshold,
			MaxDiffPixels:    maxDiffPixels,
		})
		if err != nil {
			return "", 0, err
		}
		_, err = tx.Exec(ctx, `
			INSERT INTO job_executions
				(id, run_id, suite_id, shard_key, row_index, row_name, row_vars_json, viewport_name, viewport_width, viewport_height,
				 status, baseline_s3_key, baseline_version, message_json, publish_count, last_published_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7::jsonb, $8, $9, $10, 'queued', $11, $12, $13::jsonb, 1, NULL)`,
			jobID, runID, suiteID, sh.ShardKey, sh.RowIndex, sh.RowName, string(varsB),
			sh.Viewport.Name, sh.Viewport.Width, sh.Viewport.Height, baseline.s3Key, baseline.version, string(payload),
		)
		if err != nil {
			return "", 0, err
		}
		outbox = append(outbox, pending{jobID: jobID, payload: payload})
	}

	if err := tx.Commit(ctx); err != nil {
		return "", 0, err
	}

	published := make([]string, 0, len(outbox))
	for _, item := range outbox {
		if err := s.Broker.PublishRaw(ctx, item.payload, jobMsgID(item.jobID, 1)); err != nil {
			// The run exists and is durable; the reaper will dispatch the remaining shards.
			slog.ErrorContext(ctx, "publishing a job failed, leaving it to the reaper", "runId", runID, "jobId", item.jobID, "error", err)
			break
		}
		published = append(published, item.jobID)
	}
	if len(published) > 0 {
		// Locked in id order, like cancellation does, so the two cannot deadlock on a large run.
		if _, err := s.Pool.Exec(ctx, `UPDATE job_executions SET last_published_at = NOW()
			WHERE id IN (SELECT id FROM job_executions WHERE id = ANY($1::uuid[]) ORDER BY id FOR UPDATE)`, published); err != nil {
			slog.ErrorContext(ctx, "marking jobs as published failed", "runId", runID, "jobs", len(published), "error", err)
		}
	}

	s.Broker.PublishEvent(queue.LiveEvent{
		Type:    "run.created",
		RunID:   runID,
		SuiteID: suiteID,
		Data:    map[string]any{"totalJobs": len(outbox), "triggerSource": triggerSource},
	})

	return runID, len(outbox), nil
}

// jobMsgID is the JetStream de-duplication id of one publish of one job.
func jobMsgID(jobID string, publishCount int) string {
	if publishCount <= 1 {
		return jobID
	}
	return fmt.Sprintf("%s:%d", jobID, publishCount)
}

func (s *Server) handleTriggerRun(w http.ResponseWriter, r *http.Request) {
	suiteID := chi.URLParam(r, "id")
	if _, err := uuid.Parse(suiteID); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid suite id"})
		return
	}
	var req triggerRunReq
	if err := decodeOptionalJSON(r, &req); err != nil {
		s.writeError(w, r, err, "")
		return
	}

	// Fields that describe provenance are set by the server, not taken from the caller.
	u := auth.UserFromContext(r.Context())
	req.TriggerSource = "manual"
	req.ParentRunID = ""
	req.OnlyShardKeys = nil
	if strings.TrimSpace(req.TargetOverrideURL) != "" && !auth.HasRole(u.Role, auth.RoleAdmin) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "targetOverrideUrl requires admin role or higher"})
		return
	}

	runID, totalJobs, err := s.triggerRunForSuite(r.Context(), suiteID, req)
	if err != nil {
		s.writeError(w, r, err, "suite not found")
		return
	}
	s.recordAudit(r.Context(), u.Email, "run.triggered", "run", runID, map[string]any{"suiteId": suiteID, "totalJobs": totalJobs})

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
	ApprovedJobs     int        `json:"approvedJobs"`
	RejectedJobs     int        `json:"rejectedJobs"`
	ReviewState      string     `json:"reviewState"` // none | unreviewed | rejected | approved
	StartedAt        *time.Time `json:"startedAt"`
	FinishedAt       *time.Time `json:"finishedAt"`
	CancelledAt      *time.Time `json:"cancelledAt,omitempty"`
	CreatedAt        time.Time  `json:"createdAt"`
}

// runSelectSQL lists the columns scanRun reads. The latest review of a job is the one in force, and approving a
// job makes it passed, so a visual_diff job that has any review at all is a rejected one.
const runSelectSQL = `
	SELECT r.id, r.suite_id, s.name, r.parent_run_id::text, r.trigger_source, r.git_sha, r.git_branch,
	       r.status, r.total_jobs, r.passed_jobs, r.failed_jobs, r.visual_diffs_count, r.flaky_jobs,
	       r.started_at, r.finished_at, r.cancelled_at, r.created_at,
	       (SELECT COUNT(DISTINCT j.id)::int FROM job_executions j JOIN job_reviews rv ON rv.job_id = j.id
	        WHERE j.run_id = r.id AND j.status = 'visual_diff'),
	       (SELECT COUNT(DISTINCT j.id)::int FROM job_executions j JOIN job_reviews rv ON rv.job_id = j.id
	        WHERE j.run_id = r.id AND rv.decision = 'approved')
	FROM runs r JOIN suites s ON s.id = r.suite_id`

func scanRun(row pgx.CollectableRow) (runDTO, error) {
	var run runDTO
	err := row.Scan(
		&run.ID, &run.SuiteID, &run.SuiteName, &run.ParentRunID, &run.TriggerSource, &run.GitSHA, &run.GitBranch,
		&run.Status, &run.TotalJobs, &run.PassedJobs, &run.FailedJobs, &run.VisualDiffsCount, &run.FlakyJobs,
		&run.StartedAt, &run.FinishedAt, &run.CancelledAt, &run.CreatedAt,
		&run.RejectedJobs, &run.ApprovedJobs,
	)
	switch {
	case run.RejectedJobs > 0:
		run.ReviewState = "rejected"
	case run.VisualDiffsCount > 0:
		run.ReviewState = "unreviewed"
	case run.ApprovedJobs > 0:
		run.ReviewState = "approved"
	default:
		run.ReviewState = "none"
	}
	return run, err
}

func (s *Server) handleListRuns(w http.ResponseWriter, r *http.Request) {
	suiteID := r.URL.Query().Get("suiteId")
	where, args := "", []any{}
	if suiteID != "" {
		if _, err := uuid.Parse(suiteID); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid suiteId"})
			return
		}
		where, args = " WHERE r.suite_id = $1", []any{suiteID}
	}
	rows, err := s.Pool.Query(r.Context(), runSelectSQL+where+` ORDER BY r.created_at DESC LIMIT 30`, args...)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	runs, err := pgx.CollectRows(rows, scanRun)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": runs})
}

// reviewDTO is the decision in force on a visual diff.
type reviewDTO struct {
	Decision  string    `json:"decision"` // approved | rejected
	Reviewer  string    `json:"reviewer"`
	Note      string    `json:"note"`
	CreatedAt time.Time `json:"createdAt"`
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
	// The baseline version the job was compared with; null when the shard had none.
	BaselineVersion *int   `json:"baselineVersion"`
	ActualS3Key     string `json:"actualS3Key"`
	DiffS3Key       string `json:"diffS3Key"`
	// Short-lived signed URLs for the three images (empty when the image does not exist).
	BaselineURL  string     `json:"baselineUrl"`
	ActualURL    string     `json:"actualUrl"`
	DiffURL      string     `json:"diffUrl"`
	ImageWidth   int        `json:"imageWidth"`
	ImageHeight  int        `json:"imageHeight"`
	DiffPixels   int        `json:"diffPixels"`
	TotalPixels  int        `json:"totalPixels"`
	DiffRatioPct float64    `json:"diffRatioPct"`
	ErrorMessage string     `json:"errorMessage"`
	WorkerID     string     `json:"workerId"`
	StartedAt    *time.Time `json:"startedAt"`
	FinishedAt   *time.Time `json:"finishedAt"`
	Review       *reviewDTO `json:"review"`
}

func (s *Server) fetchRunAndJobs(ctx context.Context, runID string) (*runDTO, []jobDTO, error) {
	rRows, err := s.Pool.Query(ctx, runSelectSQL+` WHERE r.id = $1`, runID)
	if err != nil {
		return nil, nil, err
	}
	run, err := pgx.CollectExactlyOneRow(rRows, scanRun)
	if err != nil {
		return nil, nil, err
	}

	jRows, err := s.Pool.Query(ctx, `
		SELECT j.id, j.run_id, j.suite_id, j.shard_key, j.row_index, j.row_name, j.row_vars_json,
		       j.viewport_name, j.viewport_width, j.viewport_height, j.status, j.duration_ms,
		       j.attempt_count, j.is_flaky, j.assertions_json, j.console_errors_json, j.network_errors_json,
		       j.metrics_json, j.masked_boxes_json,
		       j.baseline_s3_key, j.baseline_version, j.actual_s3_key, j.diff_s3_key,
		       j.diff_pixels, j.total_pixels, j.diff_ratio_pct, j.error_message, j.worker_id,
		       j.started_at, j.finished_at, j.image_width, j.image_height,
		       rv.decision, rv.reviewer_email, rv.note, rv.created_at
		FROM job_executions j
		LEFT JOIN LATERAL (
			SELECT decision, reviewer_email, note, created_at FROM job_reviews
			WHERE job_id = j.id ORDER BY id DESC LIMIT 1
		) rv ON TRUE
		WHERE j.run_id = $1
		ORDER BY j.row_index ASC, j.viewport_name ASC`, runID)
	if err != nil {
		return nil, nil, err
	}
	defer jRows.Close()

	jobs := make([]jobDTO, 0)
	now := time.Now()
	for jRows.Next() {
		var j jobDTO
		var decision, reviewer, note *string
		var reviewedAt *time.Time
		if err := jRows.Scan(
			&j.ID, &j.RunID, &j.SuiteID, &j.ShardKey, &j.RowIndex, &j.RowName, &j.RowVars,
			&j.ViewportName, &j.ViewportWidth, &j.ViewportHeight, &j.Status, &j.DurationMs,
			&j.AttemptCount, &j.IsFlaky, &j.Assertions, &j.ConsoleErrors, &j.NetworkErrors,
			&j.Metrics, &j.MaskedBoxes,
			&j.BaselineS3Key, &j.BaselineVersion, &j.ActualS3Key, &j.DiffS3Key,
			&j.DiffPixels, &j.TotalPixels, &j.DiffRatioPct, &j.ErrorMessage, &j.WorkerID,
			&j.StartedAt, &j.FinishedAt, &j.ImageWidth, &j.ImageHeight,
			&decision, &reviewer, &note, &reviewedAt,
		); err != nil {
			return nil, nil, err
		}
		if decision != nil {
			j.Review = &reviewDTO{Decision: *decision, Reviewer: *reviewer, Note: *note, CreatedAt: *reviewedAt}
		}
		j.BaselineURL = s.signArtifactURL(j.BaselineS3Key, now)
		j.ActualURL = s.signArtifactURL(j.ActualS3Key, now)
		j.DiffURL = s.signArtifactURL(j.DiffS3Key, now)
		jobs = append(jobs, j)
	}
	if err := jRows.Err(); err != nil {
		return nil, nil, err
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
	if errors.Is(err, pgx.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "run not found"})
		return
	}
	if err != nil {
		s.internalError(w, r, err)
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
		s.internalError(w, r, err)
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()

	// Lock order is jobs first, then the run: the same order /complete and baseline approval use, so a
	// cancellation racing a completing shard waits instead of deadlocking.
	if _, err := tx.Exec(r.Context(), `
		SELECT id FROM job_executions WHERE run_id = $1 ORDER BY id FOR UPDATE`, runID); err != nil {
		s.internalError(w, r, err)
		return
	}

	var suiteID string
	err = tx.QueryRow(r.Context(), `
		UPDATE runs
		SET status = 'cancelled', cancelled_at = NOW(), finished_at = COALESCE(finished_at, NOW())
		WHERE id = $1 AND status IN ('queued', 'running')
		RETURNING suite_id`, runID,
	).Scan(&suiteID)
	if errors.Is(err, pgx.ErrNoRows) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "run is already completed or not found"})
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}

	if _, err := tx.Exec(r.Context(), `
		UPDATE job_executions
		SET status = 'cancelled', finished_at = NOW(), lease_expires_at = NULL
		WHERE run_id = $1 AND status IN ('queued', 'running')`, runID); err != nil {
		s.internalError(w, r, err)
		return
	}

	if err := tx.Commit(r.Context()); err != nil {
		s.internalError(w, r, err)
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
	var varOverrides map[string]string
	err := s.Pool.QueryRow(r.Context(), `
		SELECT suite_id, git_sha, git_branch, target_override_url, var_overrides_json FROM runs WHERE id = $1`, runID,
	).Scan(&suiteID, &gitSHA, &gitBranch, &targetOverride, &varOverrides)
	if err != nil {
		s.writeError(w, r, err, "run not found")
		return
	}
	rows, err := s.Pool.Query(r.Context(), `
		SELECT shard_key FROM job_executions
		WHERE run_id = $1 AND status IN ('failed', 'visual_diff', 'cancelled')`, runID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	failedKeys, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if len(failedKeys) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "run has no failed or diff shards to retry"})
		return
	}

	// Re-run the failed shards with the inputs of the original run. Dropping the overrides used to turn a
	// retry of a "regression" run into a run of the default variant.
	newRunID, totalJobs, err := s.triggerRunForSuite(r.Context(), suiteID, triggerRunReq{
		TriggerSource:     "retry_failed",
		GitSHA:            gitSHA,
		GitBranch:         gitBranch,
		TargetOverrideURL: targetOverride,
		VarOverrides:      varOverrides,
		OnlyShardKeys:     failedKeys,
		ParentRunID:       runID,
	})
	if err != nil {
		s.writeError(w, r, err, "suite not found")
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
	if errors.Is(err, pgx.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "run not found"})
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}

	s.writeJUnit(w, r, run, jobs)
}

func (s *Server) writeJUnit(w http.ResponseWriter, r *http.Request, run *runDTO, jobs []jobDTO) {
	jJobs := make([]junit.JobResult, 0, len(jobs))
	for _, j := range jobs {
		res := junit.JobResult{
			ShardKey:     j.ShardKey,
			RowName:      j.RowName,
			ViewportName: j.ViewportName,
			Status:       j.Status,
			DurationMs:   j.DurationMs,
			DiffRatioPct: j.DiffRatioPct,
			ErrorMessage: j.ErrorMessage,
			IsFlaky:      j.IsFlaky,
			AttemptCount: j.AttemptCount,
		}
		if j.Review != nil && j.Review.Decision == "rejected" {
			res.RejectedBy, res.RejectionNote = j.Review.Reviewer, j.Review.Note
		}
		jJobs = append(jJobs, res)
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
		s.internalError(w, r, err)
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
		s.internalError(w, r, err)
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
		if err := trendRows.Scan(&tp.RunID, &tp.Status, &tp.TotalJobs, &passed, &failed, &tp.VisualDiffs, &tp.FlakyJobs, &tp.GitBranch, &tp.CreatedAt); err != nil {
			s.internalError(w, r, err)
			return
		}
		if tp.TotalJobs > 0 {
			tp.PassRatePct = float64(int(float64(passed)/float64(tp.TotalJobs)*1000)) / 10.0
		}
		trend = append(trend, tp)
	}
	if err := trendRows.Err(); err != nil {
		s.internalError(w, r, err)
		return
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
		s.internalError(w, r, err)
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
		if err := shardRows.Scan(&st.ShardKey, &st.Viewport, &st.TotalRuns, &st.FlakyRuns, &st.FailedRuns, &st.AvgDuration, &st.P95Duration); err != nil {
			s.internalError(w, r, err)
			return
		}
		if st.TotalRuns > 0 {
			st.FlakeRate = float64(int(float64(st.FlakyRuns)/float64(st.TotalRuns)*1000)) / 10.0
		}
		shards = append(shards, st)
	}
	if err := shardRows.Err(); err != nil {
		s.internalError(w, r, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"suiteId": suiteID,
		"trend":   trend,
		"shards":  shards,
	})
}
