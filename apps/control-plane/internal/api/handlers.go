package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/caodinhluong/specwatch/control-plane/internal/auth"
	"github.com/caodinhluong/specwatch/control-plane/internal/config"
	"github.com/caodinhluong/specwatch/control-plane/internal/demo"
	"github.com/caodinhluong/specwatch/control-plane/internal/queue"
	"github.com/caodinhluong/specwatch/control-plane/internal/storage"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Server struct {
	Pool       *pgxpool.Pool
	Broker     *queue.Broker
	Store      *storage.Store
	Cfg        config.Config
	HTTPClient *http.Client
}

func NewRouter(s *Server) http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.Recoverer)
	r.Use(corsMiddleware)

	r.Get("/health", s.handleHealth)
	r.Get("/demo-target", demo.ServeDemoTarget)

	r.Route("/v1", func(r chi.Router) {
		// Public auth endpoints
		r.Post("/auth/register", s.handleRegister)
		r.Post("/auth/login", s.handleLogin)
		r.Post("/auth/refresh", s.handleRefresh)

		// Public artifact proxy (immutable MinIO keys rendered by <img> tags)
		r.Get("/artifacts/*", s.handleServeArtifact)

		// Public HMAC-SHA256 CI webhook trigger
		r.Post("/webhooks/ci", s.handleCIWebhook)

		// Worker-authenticated internal endpoints
		r.Group(func(r chi.Router) {
			r.Use(auth.RequireWorkerToken(s.Cfg.WorkerToken))
			r.Post("/internal/jobs/{id}/start", s.handleJobStart)
			r.Post("/internal/jobs/{id}/complete", s.handleJobComplete)
			r.Post("/internal/workers/heartbeat", s.handleWorkerHeartbeat)
		})

		// Authenticated dashboard & API endpoints (JWT + 4-tier RBAC)
		r.Group(func(r chi.Router) {
			r.Use(auth.RequireAuth(s.Cfg.JWTSecret))

			// Viewer+ (read-only + live SSE + JUnit export)
			r.Get("/auth/me", s.handleMe)
			r.Get("/events/stream", s.handleEventStream)
			r.Get("/suites", s.handleListSuites)
			r.Get("/suites/{id}", s.handleGetSuite)
			r.Get("/suites/{id}/baselines", s.handleListBaselines)
			r.Get("/suites/{id}/analytics", s.handleSuiteAnalytics)
			r.Get("/suites/{id}/webhooks/deliveries", s.handleListWebhookDeliveries)
			r.Get("/runs", s.handleListRuns)
			r.Get("/runs/{id}", s.handleGetRun)
			r.Get("/runs/{id}/junit.xml", s.handleRunJUnitXML)
			r.Get("/workers", s.handleListWorkers)
			r.Get("/audit-logs", s.handleListAuditLogs)

			// Reviewer+ (trigger/cancel/retry runs, approve/bulk-approve/rollback baselines)
			r.Group(func(r chi.Router) {
				r.Use(auth.RequireRole(auth.RoleReviewer))
				r.Post("/suites/{id}/runs", s.handleTriggerRun)
				r.Post("/runs/{id}/cancel", s.handleCancelRun)
				r.Post("/runs/{id}/retry-failed", s.handleRetryFailedShards)
				r.Post("/runs/{id}/approve-all-diffs", s.handleApproveAllDiffs)
				r.Post("/jobs/{id}/approve-baseline", s.handleApproveBaseline)
				r.Post("/suites/{id}/baselines/{shardKey}/rollback", s.handleRollbackBaseline)
			})

			// Admin+ (create/edit suites, test webhooks)
			r.Group(func(r chi.Router) {
				r.Use(auth.RequireRole(auth.RoleAdmin))
				r.Post("/suites", s.handleCreateSuite)
				r.Patch("/suites/{id}", s.handleUpdateSuite)
				r.Post("/suites/{id}/webhooks/test", s.handleTestWebhook)
			})

			// Owner only (destructive suite delete)
			r.Group(func(r chi.Router) {
				r.Use(auth.RequireRole(auth.RoleOwner))
				r.Delete("/suites/{id}", s.handleDeleteSuite)
			})
		})
	})

	return r
}

func corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PATCH, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-SpecWatch-Signature-256, X-Worker-Token")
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

func (s *Server) recordAudit(ctx context.Context, actorEmail, action, targetType, targetID string, meta map[string]any) {
	if actorEmail == "" {
		actorEmail = "system"
	}
	metaB, _ := json.Marshal(meta)
	if len(metaB) == 0 {
		metaB = []byte(`{}`)
	}
	_, _ = s.Pool.Exec(ctx, `
		INSERT INTO audit_logs (actor_email, action, target_type, target_id, metadata_json)
		VALUES ($1, $2, $3, $4, $5::jsonb)`,
		actorEmail, action, targetType, targetID, string(metaB),
	)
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
	var onlineWorkers int
	_ = s.Pool.QueryRow(ctx, `SELECT COUNT(*)::int FROM worker_heartbeats WHERE last_seen_at >= NOW() - INTERVAL '35 seconds'`).Scan(&onlineWorkers)

	writeJSON(w, http.StatusOK, map[string]any{
		"status":        "ok",
		"version":       "2.0.0",
		"postgres":      "connected",
		"jetstream":     natsStats,
		"minio":         s.Store.Bucket,
		"onlineWorkers": onlineWorkers,
		"timestamp":     time.Now().UTC().Format(time.RFC3339),
	})
}

// --- Auth Handlers ---

type userDTO struct {
	ID        string    `json:"id"`
	Email     string    `json:"email"`
	Name      string    `json:"name"`
	Role      auth.Role `json:"role"`
	CreatedAt time.Time `json:"createdAt"`
}

func (s *Server) issueTokenPair(u userDTO) (string, string, error) {
	now := time.Now()
	base := auth.Claims{
		Sub:   u.ID,
		Email: u.Email,
		Name:  u.Name,
		Role:  u.Role,
	}
	access, err := auth.SignToken(auth.Claims{
		Sub: base.Sub, Email: base.Email, Name: base.Name, Role: base.Role, Type: "access",
	}, s.Cfg.JWTSecret, s.Cfg.JWTExpiresInSec, now)
	if err != nil {
		return "", "", err
	}
	refresh, err := auth.SignToken(auth.Claims{
		Sub: base.Sub, Email: base.Email, Name: base.Name, Role: base.Role, Type: "refresh",
	}, s.Cfg.JWTSecret, s.Cfg.RefreshExpiresInSec, now)
	return access, refresh, err
}

func (s *Server) handleRegister(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Email    string `json:"email"`
		Password string `json:"password"`
		Name     string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON payload"})
		return
	}
	email := strings.ToLower(strings.TrimSpace(body.Email))
	name := strings.TrimSpace(body.Name)
	if !strings.Contains(email, "@") || len(body.Password) < 8 || len(name) < 2 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "valid email, name (>=2 chars), and password (>=8 chars) required"})
		return
	}

	hash, err := auth.HashPassword(body.Password)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to hash password"})
		return
	}

	var u userDTO
	var roleStr string
	err = s.Pool.QueryRow(r.Context(), `
		INSERT INTO users (email, name, password_hash, role)
		VALUES ($1, $2, $3, 'reviewer')
		RETURNING id, email, name, role, created_at`,
		email, name, hash,
	).Scan(&u.ID, &u.Email, &u.Name, &roleStr, &u.CreatedAt)
	if err != nil {
		if strings.Contains(err.Error(), "duplicate") || strings.Contains(err.Error(), "unique") {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "email already registered"})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	u.Role = auth.Role(roleStr)
	access, refresh, err := s.issueTokenPair(u)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"user":         u,
		"accessToken":  access,
		"refreshToken": refresh,
		"expiresIn":    s.Cfg.JWTExpiresInSec,
	})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON payload"})
		return
	}
	email := strings.ToLower(strings.TrimSpace(body.Email))
	var u userDTO
	var roleStr, hash string
	err := s.Pool.QueryRow(r.Context(), `
		SELECT id, email, name, role, password_hash, created_at
		FROM users WHERE email = $1`, email,
	).Scan(&u.ID, &u.Email, &u.Name, &roleStr, &hash, &u.CreatedAt)
	if err == pgx.ErrNoRows || (err == nil && !auth.VerifyPassword(body.Password, hash)) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid email or password"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	u.Role = auth.Role(roleStr)
	access, refresh, err := s.issueTokenPair(u)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"user":         u,
		"accessToken":  access,
		"refreshToken": refresh,
		"expiresIn":    s.Cfg.JWTExpiresInSec,
	})
}

func (s *Server) handleRefresh(w http.ResponseWriter, r *http.Request) {
	var body struct {
		RefreshToken string `json:"refreshToken"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.RefreshToken == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "refreshToken is required"})
		return
	}
	claims, err := auth.VerifyToken(body.RefreshToken, s.Cfg.JWTSecret, "refresh", time.Now())
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid or expired refresh token"})
		return
	}
	var u userDTO
	var roleStr string
	err = s.Pool.QueryRow(r.Context(), `
		SELECT id, email, name, role, created_at FROM users WHERE id = $1`, claims.Sub,
	).Scan(&u.ID, &u.Email, &u.Name, &roleStr, &u.CreatedAt)
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "user no longer exists"})
		return
	}
	u.Role = auth.Role(roleStr)
	access, refresh, err := s.issueTokenPair(u)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"user":         u,
		"accessToken":  access,
		"refreshToken": refresh,
		"expiresIn":    s.Cfg.JWTExpiresInSec,
	})
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	claims := auth.UserFromContext(r.Context())
	if claims == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthenticated"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"user": map[string]any{
			"id":    claims.Sub,
			"email": claims.Email,
			"name":  claims.Name,
			"role":  claims.Role,
		},
	})
}

// --- Real-Time SSE over NATS Core ---

func (s *Server) handleEventStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "streaming unsupported"})
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	eventsCh := make(chan queue.LiveEvent, 64)
	sub, err := s.Broker.SubscribeEvents(func(ev queue.LiveEvent) {
		select {
		case eventsCh <- ev:
		default:
		}
	})
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "event stream unavailable"})
		return
	}
	defer func() { _ = sub.Unsubscribe() }()

	fmt.Fprintf(w, "event: connected\ndata: {\"status\":\"connected\",\"timestamp\":\"%s\"}\n\n", time.Now().UTC().Format(time.RFC3339))
	flusher.Flush()

	pingTicker := time.NewTicker(15 * time.Second)
	defer pingTicker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-pingTicker.C:
			fmt.Fprintf(w, ": ping %d\n\n", time.Now().Unix())
			flusher.Flush()
		case ev := <-eventsCh:
			raw, err := json.Marshal(ev)
			if err != nil {
				continue
			}
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.Type, string(raw))
			flusher.Flush()
		}
	}
}

// StartScheduler periodically triggers suites configured with schedule_interval_min > 0.
func (s *Server) StartScheduler(ctx context.Context) {
	interval := time.Duration(s.Cfg.SchedulerTickSec) * time.Second
	if interval <= 0 {
		interval = 30 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.runDueScheduledSuites(ctx)
		}
	}
}

func (s *Server) runDueScheduledSuites(ctx context.Context) {
	rows, err := s.Pool.Query(ctx, `
		SELECT id FROM suites
		WHERE schedule_interval_min > 0
		  AND (last_scheduled_at IS NULL OR last_scheduled_at <= NOW() - (schedule_interval_min * INTERVAL '1 minute'))`)
	if err != nil {
		return
	}
	defer rows.Close()

	var dueIDs []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			dueIDs = append(dueIDs, id)
		}
	}
	for _, suiteID := range dueIDs {
		_, _ = s.Pool.Exec(ctx, `UPDATE suites SET last_scheduled_at = NOW() WHERE id = $1`, suiteID)
		_, _, _ = s.triggerRunForSuite(ctx, suiteID, triggerRunReq{
			TriggerSource: "scheduler",
			GitBranch:     "scheduled",
		})
	}
}
