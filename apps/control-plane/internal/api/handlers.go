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
	"github.com/caodinhluong/specwatch/control-plane/internal/config"
	"github.com/caodinhluong/specwatch/control-plane/internal/demo"
	"github.com/caodinhluong/specwatch/control-plane/internal/netguard"
	"github.com/caodinhluong/specwatch/control-plane/internal/queue"
	"github.com/caodinhluong/specwatch/control-plane/internal/storage"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Server struct {
	Pool   *pgxpool.Pool
	Broker *queue.Broker
	Store  *storage.Store
	Cfg    config.Config
	// Guard decides which hosts suite targets and webhooks may reach. A nil Guard is the strict policy
	// (public http/https destinations only).
	Guard *netguard.Policy
	// HTTPClient delivers outgoing webhooks. When nil, a client derived from Guard is used.
	HTTPClient *http.Client
}

var strictGuard = netguard.NewPolicy(nil)

func (s *Server) guard() *netguard.Policy {
	if s.Guard != nil {
		return s.Guard
	}
	return strictGuard
}

func (s *Server) webhookClient() *http.Client {
	if s.HTTPClient != nil {
		return s.HTTPClient
	}
	return s.guard().HTTPClient(8 * time.Second)
}

// maxBodyBytes caps every request body. Job reports are the largest legitimate payload and stay far below it.
const maxBodyBytes = 2 << 20

func NewRouter(s *Server) http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	r.Use(middleware.Recoverer)
	r.Use(corsMiddleware(s.Cfg.AllowedOrigins))
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
			next.ServeHTTP(w, r)
		})
	})

	r.Get("/health", s.handleHealth)
	if s.Cfg.AutoSeed {
		// The sandbox page and the passwordless demo login exist only in demo mode.
		r.Get("/demo-target", demo.ServeDemoTarget)
	}

	r.Route("/v1", func(r chi.Router) {
		// Public auth endpoints
		r.Post("/auth/register", s.handleRegister)
		r.Post("/auth/login", s.handleLogin)
		r.Post("/auth/refresh", s.handleRefresh)
		if s.Cfg.AutoSeed {
			r.Post("/auth/demo-login", s.handleDemoLogin)
		}

		// Screenshot bytes. No session here: access is carried by the short-lived signature in the URL,
		// which only authenticated API responses hand out (see artifacts.go).
		r.Get("/artifacts/*", s.handleServeArtifact)

		// HMAC-SHA256 CI webhook trigger
		r.Post("/webhooks/ci", s.handleCIWebhook)

		// Pipelines, authenticated by a CI token that is limited to one suite
		r.Group(func(r chi.Router) {
			r.Use(s.requireCIToken)
			r.Post("/ci/runs", s.handleCITriggerRun)
			r.Get("/ci/runs/{id}", s.handleCIRunStatus)
			r.Get("/ci/runs/{id}/junit.xml", s.handleCIRunJUnit)
		})

		// Worker-authenticated internal endpoints
		r.Group(func(r chi.Router) {
			r.Use(auth.RequireWorkerToken(s.Cfg.WorkerToken))
			r.Post("/internal/jobs/{id}/start", s.handleJobStart)
			r.Post("/internal/jobs/{id}/heartbeat", s.handleJobHeartbeat)
			r.Post("/internal/jobs/{id}/release", s.handleJobRelease)
			r.Post("/internal/jobs/{id}/complete", s.handleJobComplete)
			r.Post("/internal/workers/heartbeat", s.handleWorkerHeartbeat)
		})

		// Live event stream. EventSource cannot set headers, so this is the one route that takes ?token=.
		r.Group(func(r chi.Router) {
			r.Use(auth.RequireAuthAllowQueryToken(s.Cfg.JWTSecret))
			r.Get("/events/stream", s.handleEventStream)
		})

		// Authenticated dashboard & API endpoints (JWT + 4-tier RBAC)
		r.Group(func(r chi.Router) {
			r.Use(auth.RequireAuth(s.Cfg.JWTSecret))

			// Viewer+ (read-only + JUnit export)
			r.Get("/auth/me", s.handleMe)
			r.Get("/system/status", s.handleSystemStatus)
			r.Get("/suites", s.handleListSuites)
			r.Get("/suites/{id}", s.handleGetSuite)
			r.Get("/suites/{id}/baselines", s.handleListBaselines)
			r.Get("/suites/{id}/analytics", s.handleSuiteAnalytics)
			r.Get("/suites/{id}/webhooks/deliveries", s.handleListWebhookDeliveries)
			r.Get("/runs", s.handleListRuns)
			r.Get("/runs/{id}", s.handleGetRun)
			r.Get("/runs/{id}/junit.xml", s.handleRunJUnitXML)
			r.Get("/workers", s.handleListWorkers)

			// Reviewer+ (trigger/cancel/retry runs, review diffs, roll baselines back)
			r.Group(func(r chi.Router) {
				r.Use(auth.RequireRole(auth.RoleReviewer))
				r.Post("/suites/{id}/runs", s.handleTriggerRun)
				r.Post("/runs/{id}/cancel", s.handleCancelRun)
				r.Post("/runs/{id}/retry-failed", s.handleRetryFailedShards)
				r.Post("/runs/{id}/approve-all-diffs", s.handleApproveAllDiffs)
				r.Post("/jobs/{id}/approve-baseline", s.handleApproveBaseline)
				r.Post("/jobs/{id}/reject", s.handleRejectDiff)
				r.Post("/suites/{id}/baselines/{shardKey}/rollback", s.handleRollbackBaseline)
			})

			// Admin+ (create/edit suites, test webhooks, manage CI tokens, read the audit trail)
			r.Group(func(r chi.Router) {
				r.Use(auth.RequireRole(auth.RoleAdmin))
				r.Post("/suites", s.handleCreateSuite)
				r.Patch("/suites/{id}", s.handleUpdateSuite)
				r.Post("/suites/{id}/webhooks/test", s.handleTestWebhook)
				r.Get("/suites/{id}/ci-tokens", s.handleListCITokens)
				r.Post("/suites/{id}/ci-tokens", s.handleCreateCIToken)
				r.Delete("/suites/{id}/ci-tokens/{tokenId}", s.handleRevokeCIToken)
				r.Get("/audit-logs", s.handleListAuditLogs)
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

// corsMiddleware echoes the Origin header when it is on the allow-list. An empty list means "*": the API
// authenticates with bearer tokens, never cookies, so a wildcard does not expose a logged-in session.
func corsMiddleware(allowedOrigins []string) func(http.Handler) http.Handler {
	allowed := make(map[string]bool, len(allowedOrigins))
	for _, o := range allowedOrigins {
		allowed[strings.TrimRight(o, "/")] = true
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			origin := r.Header.Get("Origin")
			switch {
			case len(allowed) == 0:
				w.Header().Set("Access-Control-Allow-Origin", "*")
			case allowed[origin]:
				w.Header().Set("Access-Control-Allow-Origin", origin)
				w.Header().Add("Vary", "Origin")
			}
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PATCH, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-SpecWatch-Signature-256")
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

type dbExecer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

func insertAudit(ctx context.Context, db dbExecer, actorEmail, action, targetType, targetID string, meta map[string]any) error {
	if actorEmail == "" {
		actorEmail = "system"
	}
	if meta == nil {
		meta = map[string]any{}
	}
	metaB, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	_, err = db.Exec(ctx, `
		INSERT INTO audit_logs (actor_email, action, target_type, target_id, metadata_json)
		VALUES ($1, $2, $3, $4, $5::jsonb)`,
		actorEmail, action, targetType, targetID, string(metaB),
	)
	return err
}

// recordAudit logs an action that has already happened, so a failure can only be reported. Decisions about
// baselines call insertAudit inside their own transaction instead: they do not happen without a record.
func (s *Server) recordAudit(ctx context.Context, actorEmail, action, targetType, targetID string, meta map[string]any) {
	if err := insertAudit(ctx, s.Pool, actorEmail, action, targetType, targetID, meta); err != nil {
		log.Printf("[specwatch-cp] audit %s on %s %s by %s was not recorded: %v", action, targetType, targetID, actorEmail, err)
	}
}

// handleHealth is public and deliberately terse: liveness plus the two flags the login screen needs.
// Bucket names, queue depth and worker counts moved to the authenticated /v1/system/status.
func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()

	status := http.StatusOK
	state := "ok"
	if err := s.Pool.Ping(ctx); err != nil {
		log.Printf("[specwatch-cp] health: postgres ping failed: %v", err)
		status, state = http.StatusServiceUnavailable, "degraded"
	} else if _, err := s.Broker.StreamStats(ctx); err != nil {
		log.Printf("[specwatch-cp] health: jetstream check failed: %v", err)
		status, state = http.StatusServiceUnavailable, "degraded"
	}
	writeJSON(w, status, map[string]any{
		"status":        state,
		"version":       "2.1.0",
		"demoMode":      s.Cfg.AutoSeed,
		"signupEnabled": s.Cfg.AllowSignup,
		"timestamp":     time.Now().UTC().Format(time.RFC3339),
	})
}

func (s *Server) handleSystemStatus(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()

	natsStats, err := s.Broker.StreamStats(ctx)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	var onlineWorkers int
	_ = s.Pool.QueryRow(ctx, `SELECT COUNT(*)::int FROM worker_heartbeats WHERE last_seen_at >= NOW() - INTERVAL '35 seconds'`).Scan(&onlineWorkers)

	writeJSON(w, http.StatusOK, map[string]any{
		"status":        "ok",
		"version":       "2.1.0",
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

// handleRegister is closed unless ALLOW_SIGNUP=true, and a self-registered account is always a read-only
// viewer: it used to be a reviewer, which let any anonymous visitor trigger runs and approve baselines.
func (s *Server) handleRegister(w http.ResponseWriter, r *http.Request) {
	if !s.Cfg.AllowSignup {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "self-registration is disabled; ask an owner for an account"})
		return
	}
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
		VALUES ($1, $2, $3, 'viewer')
		RETURNING id, email, name, role, created_at`,
		email, name, hash,
	).Scan(&u.ID, &u.Email, &u.Name, &roleStr, &u.CreatedAt)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "email already registered"})
			return
		}
		s.internalError(w, r, err)
		return
	}
	u.Role = auth.Role(roleStr)
	access, refresh, err := s.issueTokenPair(u)
	if err != nil {
		s.internalError(w, r, err)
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
		s.internalError(w, r, err)
		return
	}
	u.Role = auth.Role(roleStr)
	access, refresh, err := s.issueTokenPair(u)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"user":         u,
		"accessToken":  access,
		"refreshToken": refresh,
		"expiresIn":    s.Cfg.JWTExpiresInSec,
	})
}

// handleDemoLogin signs a visitor in as one of the three seeded demo accounts. It is only routed when
// AUTO_SEED=true, so the dashboard no longer has to ship a shared demo password in its bundle and the demo
// accounts themselves have no usable password.
func (s *Server) handleDemoLogin(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Role string `json:"role"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON payload"})
		return
	}
	email, ok := demo.AccountEmail(auth.Role(body.Role))
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "role must be owner, reviewer or viewer"})
		return
	}
	var u userDTO
	var roleStr string
	err := s.Pool.QueryRow(r.Context(), `
		SELECT id, email, name, role, created_at FROM users WHERE email = $1`, email,
	).Scan(&u.ID, &u.Email, &u.Name, &roleStr, &u.CreatedAt)
	if err != nil {
		s.writeError(w, r, err, "demo account is not seeded")
		return
	}
	u.Role = auth.Role(roleStr)
	access, refresh, err := s.issueTokenPair(u)
	if err != nil {
		s.internalError(w, r, err)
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
		s.internalError(w, r, err)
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

// runDueScheduledSuites claims every due suite in one statement. SKIP LOCKED plus the immediate
// last_scheduled_at bump means two control-plane replicas never trigger the same schedule twice.
func (s *Server) runDueScheduledSuites(ctx context.Context) {
	rows, err := s.Pool.Query(ctx, `
		UPDATE suites SET last_scheduled_at = NOW()
		WHERE id IN (
			SELECT id FROM suites
			WHERE schedule_interval_min > 0
			  AND (last_scheduled_at IS NULL OR last_scheduled_at <= NOW() - (schedule_interval_min * INTERVAL '1 minute'))
			FOR NO KEY UPDATE SKIP LOCKED
		)
		RETURNING id`)
	if err != nil {
		log.Printf("[specwatch-cp] scheduler: claiming due suites failed: %v", err)
		return
	}
	var dueIDs []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			dueIDs = append(dueIDs, id)
		}
	}
	rows.Close()

	for _, suiteID := range dueIDs {
		if _, _, err := s.triggerRunForSuite(ctx, suiteID, triggerRunReq{
			TriggerSource: "scheduler",
			GitBranch:     "scheduled",
		}); err != nil {
			log.Printf("[specwatch-cp] scheduler: suite %s was not triggered: %v", suiteID, err)
		}
	}
}

// EnsureBootstrapOwner creates the first owner account from BOOTSTRAP_OWNER_EMAIL/PASSWORD. With demo
// seeding off and self-registration limited to viewers, this is how a fresh deployment gets its admin.
func EnsureBootstrapOwner(ctx context.Context, pool *pgxpool.Pool, cfg config.Config) error {
	if cfg.BootstrapOwnerEmail == "" {
		return nil
	}
	hash, err := auth.HashPassword(cfg.BootstrapOwnerPassword)
	if err != nil {
		return err
	}
	tag, err := pool.Exec(ctx, `
		INSERT INTO users (email, name, password_hash, role)
		VALUES ($1, 'Owner', $2, 'owner')
		ON CONFLICT (email) DO NOTHING`, cfg.BootstrapOwnerEmail, hash)
	if err != nil {
		return fmt.Errorf("bootstrap owner: %w", err)
	}
	if tag.RowsAffected() > 0 {
		log.Printf("[specwatch-cp] Created bootstrap owner account %s", cfg.BootstrapOwnerEmail)
	}
	return nil
}
