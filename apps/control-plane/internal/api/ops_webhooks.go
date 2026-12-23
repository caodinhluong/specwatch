package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/caodinhluong/specwatch/control-plane/internal/auth"
	"github.com/caodinhluong/specwatch/control-plane/internal/matrix"
	"github.com/caodinhluong/specwatch/control-plane/internal/queue"
	"github.com/caodinhluong/specwatch/control-plane/internal/webhook"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func (s *Server) handleWorkerHeartbeat(w http.ResponseWriter, r *http.Request) {
	var body struct {
		WorkerID        string `json:"workerId"`
		Hostname        string `json:"hostname"`
		ChromiumVersion string `json:"chromiumVersion"`
		Concurrency     int    `json:"concurrency"`
		InFlight        int    `json:"inFlight"`
		CompletedJobs   int    `json:"completedJobs"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.WorkerID) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "workerId is required"})
		return
	}

	_, err := s.Pool.Exec(r.Context(), `
		INSERT INTO worker_heartbeats (worker_id, hostname, chromium_version, concurrency, in_flight, completed_jobs, last_seen_at)
		VALUES ($1, $2, $3, $4, $5, $6, NOW())
		ON CONFLICT (worker_id)
		DO UPDATE SET hostname = EXCLUDED.hostname,
		              chromium_version = EXCLUDED.chromium_version,
		              concurrency = EXCLUDED.concurrency,
		              in_flight = EXCLUDED.in_flight,
		              completed_jobs = EXCLUDED.completed_jobs,
		              last_seen_at = NOW()`,
		body.WorkerID, body.Hostname, body.ChromiumVersion, body.Concurrency, body.InFlight, body.CompletedJobs,
	)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	s.Broker.PublishEvent(queue.LiveEvent{
		Type: "worker.heartbeat",
		Data: map[string]any{"workerId": body.WorkerID, "inFlight": body.InFlight, "completedJobs": body.CompletedJobs},
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleListWorkers(w http.ResponseWriter, r *http.Request) {
	rows, err := s.Pool.Query(r.Context(), `
		SELECT worker_id, hostname, chromium_version, concurrency, in_flight, completed_jobs, last_seen_at,
		       (last_seen_at >= NOW() - INTERVAL '35 seconds') AS online
		FROM worker_heartbeats
		ORDER BY last_seen_at DESC LIMIT 30`)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	defer rows.Close()

	type workerDTO struct {
		WorkerID        string    `json:"workerId"`
		Hostname        string    `json:"hostname"`
		ChromiumVersion string    `json:"chromiumVersion"`
		Concurrency     int       `json:"concurrency"`
		InFlight        int       `json:"inFlight"`
		CompletedJobs   int       `json:"completedJobs"`
		LastSeenAt      time.Time `json:"lastSeenAt"`
		Online          bool      `json:"online"`
	}
	workers := make([]workerDTO, 0)
	for rows.Next() {
		var item workerDTO
		if rows.Scan(&item.WorkerID, &item.Hostname, &item.ChromiumVersion, &item.Concurrency, &item.InFlight, &item.CompletedJobs, &item.LastSeenAt, &item.Online) == nil {
			workers = append(workers, item)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"workers": workers})
}

func (s *Server) handleTestWebhook(w http.ResponseWriter, r *http.Request) {
	suiteID := chi.URLParam(r, "id")
	if _, err := uuid.Parse(suiteID); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid suite id"})
		return
	}

	var name, url, format, secret string
	err := s.Pool.QueryRow(r.Context(), `
		SELECT name, webhook_url, webhook_format, webhook_secret FROM suites WHERE id = $1`, suiteID,
	).Scan(&name, &url, &format, &secret)
	if err == pgx.ErrNoRows {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "suite not found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if url == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "configure webhookUrl on the suite first"})
		return
	}

	payload := webhook.RunNotification{
		Event:       "specwatch.webhook_test",
		SuiteID:     suiteID,
		SuiteName:   name,
		Status:      "passed",
		GitBranch:   "main",
		TriggeredAt: time.Now().UTC(),
	}
	res := webhook.Deliver(r.Context(), s.HTTPClient, url, webhook.Format(format), secret, payload)
	status := "delivered"
	if res.Error != "" {
		status = "failed"
	}

	var deliveryID string
	_ = s.Pool.QueryRow(r.Context(), `
		INSERT INTO webhook_deliveries (suite_id, event_type, target_url, format, status, http_status, latency_ms, error_message)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		RETURNING id`,
		suiteID, payload.Event, url, format, status, res.HTTPStatus, res.LatencyMs, res.Error,
	).Scan(&deliveryID)

	u := auth.UserFromContext(r.Context())
	s.recordAudit(r.Context(), u.Email, "webhook.tested", "suite", suiteID, map[string]any{"status": status, "httpStatus": res.HTTPStatus})

	writeJSON(w, http.StatusOK, map[string]any{
		"deliveryId": deliveryID,
		"status":     status,
		"httpStatus": res.HTTPStatus,
		"latencyMs":  res.LatencyMs,
		"error":      res.Error,
	})
}

func (s *Server) handleListWebhookDeliveries(w http.ResponseWriter, r *http.Request) {
	suiteID := chi.URLParam(r, "id")
	if _, err := uuid.Parse(suiteID); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid suite id"})
		return
	}

	rows, err := s.Pool.Query(r.Context(), `
		SELECT id, run_id::text, event_type, target_url, format, status, http_status, latency_ms, error_message, created_at
		FROM webhook_deliveries
		WHERE suite_id = $1
		ORDER BY created_at DESC LIMIT 30`, suiteID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	defer rows.Close()

	type deliveryDTO struct {
		ID           string    `json:"id"`
		RunID        *string   `json:"runId,omitempty"`
		EventType    string    `json:"eventType"`
		TargetURL    string    `json:"targetUrl"`
		Format       string    `json:"format"`
		Status       string    `json:"status"`
		HTTPStatus   int       `json:"httpStatus"`
		LatencyMs    int       `json:"latencyMs"`
		ErrorMessage string    `json:"errorMessage"`
		CreatedAt    time.Time `json:"createdAt"`
	}
	list := make([]deliveryDTO, 0)
	for rows.Next() {
		var d deliveryDTO
		if rows.Scan(&d.ID, &d.RunID, &d.EventType, &d.TargetURL, &d.Format, &d.Status, &d.HTTPStatus, &d.LatencyMs, &d.ErrorMessage, &d.CreatedAt) == nil {
			list = append(list, d)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"deliveries": list})
}

func (s *Server) handleListAuditLogs(w http.ResponseWriter, r *http.Request) {
	rows, err := s.Pool.Query(r.Context(), `
		SELECT id, actor_email, action, target_type, target_id, metadata_json, created_at
		FROM audit_logs ORDER BY created_at DESC LIMIT 50`)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	defer rows.Close()

	type logDTO struct {
		ID         string          `json:"id"`
		ActorEmail string          `json:"actorEmail"`
		Action     string          `json:"action"`
		TargetType string          `json:"targetType"`
		TargetID   string          `json:"targetId"`
		Metadata   json.RawMessage `json:"metadata"`
		CreatedAt  time.Time       `json:"createdAt"`
	}
	logs := make([]logDTO, 0)
	for rows.Next() {
		var l logDTO
		if rows.Scan(&l.ID, &l.ActorEmail, &l.Action, &l.TargetType, &l.TargetID, &l.Metadata, &l.CreatedAt) == nil {
			logs = append(logs, l)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"logs": logs})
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
		"junitUrl":  fmt.Sprintf("/v1/runs/%s/junit.xml", runID),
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
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}
