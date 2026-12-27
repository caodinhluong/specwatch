package api

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/caodinhluong/specwatch/control-plane/internal/telemetry"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"
)

// Version is reported by /health, /v1/system/status and the metrics.
const Version = "2.1.0"

var (
	httpRequests = telemetry.NewCounter("specwatch_http_requests_total",
		"HTTP requests answered, by route pattern.", "method", "route", "status")
	httpDuration = telemetry.NewHistogram("specwatch_http_request_duration_seconds",
		"Time to answer an HTTP request. The event stream and requests that wait for a run are not included.",
		[]float64{.005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10}, "method", "route")
	jobsFinished = telemetry.NewCounter("specwatch_jobs_finished_total",
		"Jobs that reached a result, by status. Includes jobs the reaper gave up on.", "status")
	jobDuration = telemetry.NewHistogram("specwatch_job_duration_seconds",
		"Time a job occupied a worker slot, with all its attempts.",
		[]float64{1, 2.5, 5, 10, 20, 30, 60, 120, 300, 600}, "status")
	jobQueueWait = telemetry.NewHistogram("specwatch_job_queue_wait_seconds",
		"Time a job spent in the queue before a worker started it.",
		[]float64{.1, .5, 1, 5, 15, 30, 60, 300, 900, 3600})
	jobsReaped = telemetry.NewCounter("specwatch_jobs_reaped_total",
		"Jobs the reaper had to act on, by action.", "action")
	webhookDeliveries = telemetry.NewCounter("specwatch_webhook_deliveries_total",
		"Outgoing webhook deliveries, by result.", "status")
	webhookDuration = telemetry.NewHistogram("specwatch_webhook_duration_seconds",
		"Time until the receiver of a webhook answered.", []float64{.05, .1, .25, .5, 1, 2.5, 5, 10})
	attemptsRefused = telemetry.NewCounter("specwatch_auth_attempts_refused_total",
		"Sign-in attempts refused by the rate limit.")

	recorded = []*telemetry.Metric{httpRequests, httpDuration, jobsFinished, jobDuration, jobQueueWait, jobsReaped,
		webhookDeliveries, webhookDuration, attemptsRefused}
)

func init() {
	for _, status := range []string{"passed", "failed", "visual_diff"} {
		jobsFinished.Add(0, status)
	}
	for _, action := range []string{"published", "timed_out", "requeued", "failed"} {
		jobsReaped.Add(0, action)
	}
	for _, status := range []string{"delivered", "failed"} {
		webhookDeliveries.Add(0, status)
	}
	attemptsRefused.Add(0)
}

// statusClientClosedRequest is nginx's code for a caller that left before the answer. It appears in
// logs and metrics; nobody receives it.
const statusClientClosedRequest = 499

var (
	validRequestID = regexp.MustCompile(`^[A-Za-z0-9._/-]{1,64}$`)
	// Called every few seconds by probes; logging them would bury everything else.
	probePaths   = []string{"/health", "/healthz", "/readyz"}
	knownMethods = []string{http.MethodGet, http.MethodPost, http.MethodPatch, http.MethodDelete, http.MethodOptions, http.MethodHead}
)

// observe gives every request an id, one log line and its metrics, and turns a panic into a logged 500.
func (s *Server) observe(next http.Handler) http.Handler {
	answer := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		w.Header().Set("X-Request-Id", middleware.GetReqID(r.Context()))
		ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)

		defer func() {
			status := ww.Status()
			p := recover()
			if p != nil {
				if p == http.ErrAbortHandler { //nolint:errorlint // a panic value, never wrapped
					panic(p)
				}
				slog.ErrorContext(r.Context(), "panic while handling a request", "panic", fmt.Sprint(p), "stack", string(debug.Stack()))
				if status == 0 {
					writeJSON(ww, http.StatusInternalServerError, map[string]string{
						"error": "internal error", "requestId": middleware.GetReqID(r.Context()),
					})
				} else {
					// Too late for an error message: cut the connection, so that half an answer is not taken for
					// a whole one.
					defer panic(http.ErrAbortHandler)
				}
				status = http.StatusInternalServerError
			}
			s.recordRequest(r, status, ww.BytesWritten(), time.Since(started))
		}()
		next.ServeHTTP(ww, r)
	})
	withID := middleware.RequestID(answer)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// A proxy may supply the id. Anything that is not a plausible one is replaced. The ids chi makes up
		// contain the host name of the server, and this one is shown to callers.
		if !validRequestID.MatchString(r.Header.Get(middleware.RequestIDHeader)) {
			r.Header.Set(middleware.RequestIDHeader, uuid.NewString())
		}
		withID.ServeHTTP(w, r)
	})
}

func (s *Server) recordRequest(r *http.Request, status, bytes int, took time.Duration) {
	if status == 0 {
		status = http.StatusOK
		if r.Context().Err() != nil {
			status = statusClientClosedRequest
		}
	}
	// Labels come from fixed sets only: a caller must not be able to create new time series.
	method, route := r.Method, chi.RouteContext(r.Context()).RoutePattern()
	if !slices.Contains(knownMethods, method) {
		method = "other"
	}
	if route == "" {
		route = "unmatched"
	}
	httpRequests.Add(1, method, route, strconv.Itoa(status))
	if route != "/v1/events/stream" && !r.URL.Query().Has("wait") {
		httpDuration.Observe(took.Seconds(), method, route)
	}

	if status < 500 && (r.Method == http.MethodOptions || slices.Contains(probePaths, r.URL.Path)) {
		return
	}
	level := slog.LevelInfo
	if status >= 500 {
		level = slog.LevelError
	}
	// The path without its query: signed screenshot URLs carry their signature there.
	slog.Log(r.Context(), level, "request",
		"method", r.Method, "path", r.URL.Path, "route", route, "status", status,
		"durationMs", took.Milliseconds(), "bytes", bytes, "clientIp", clientAddr(r, s.Cfg.TrustedProxyHops))
}

// --- Probes ---

// dependencyErrors asks everything the control plane cannot work without, at the same time.
// A probe that gives up early does not cut the checks short: they would all look like failures.
func (s *Server) dependencyErrors(ctx context.Context) map[string]error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	checks := map[string]func() error{
		"postgres": func() error { return s.Pool.Ping(ctx) },
		"nats": func() error {
			_, err := s.Broker.ConsumerInfo(ctx)
			return err
		},
		"storage": func() error {
			exists, err := s.Store.Client.BucketExists(ctx, s.Store.Bucket)
			if err == nil && !exists {
				err = fmt.Errorf("bucket %s does not exist", s.Store.Bucket)
			}
			return err
		},
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	result := map[string]error{}
	for name, check := range checks {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := check()
			mu.Lock()
			defer mu.Unlock()
			result[name] = err
		}()
	}
	wg.Wait()
	return result
}

// handleLiveness answers as long as the process serves requests. It looks at nothing else on purpose:
// restarting the control plane does not repair a database.
func handleLiveness(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// handleReadiness tells a load balancer whether to send requests here. It is public, so what exactly is wrong
// goes to the log only.
func (s *Server) handleReadiness(w http.ResponseWriter, r *http.Request) {
	status, state := http.StatusOK, "ready"
	for name, err := range s.dependencyErrors(r.Context()) {
		if err != nil {
			slog.ErrorContext(r.Context(), "not ready", "dependency", name, "error", err)
			status, state = http.StatusServiceUnavailable, "not ready"
		}
	}
	writeJSON(w, status, map[string]string{"status": state})
}

// --- Metrics ---

// MetricsHandler serves /metrics. It has no authentication and is not part of the public router: it belongs on
// an address that only the monitoring system can reach (METRICS_ADDR).
func (s *Server) MetricsHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/metrics" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		for _, m := range recorded {
			m.Write(w)
		}
		gauge := func(name, help, label string, values map[string]float64) {
			telemetry.WriteGauge(w, name, help, label, values)
		}

		up := map[string]float64{}
		for name, err := range s.dependencyErrors(r.Context()) {
			up[name] = 1
			if err != nil {
				up[name] = 0
				slog.WarnContext(r.Context(), "dependency check failed", "dependency", name, "error", err)
			}
		}
		gauge("specwatch_dependency_up", "Whether a dependency answered during this scrape.", "dependency", up)

		// The state of the system lives in Postgres and NATS, so every replica reports the same values: use
		// max(), not sum(). When one of them is down its gauges are missing instead of wrong.
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		if up["postgres"] == 1 {
			var queued, running, oldest, online, slots, busy float64
			err := s.Pool.QueryRow(ctx, `
				SELECT j.queued, j.running, j.oldest, w.online, w.slots, w.busy
				FROM (SELECT COUNT(*) FILTER (WHERE status = 'queued')::float8 AS queued,
				             COUNT(*) FILTER (WHERE status = 'running')::float8 AS running,
				             COALESCE(EXTRACT(EPOCH FROM NOW() - MIN(`+queuedSinceSQL+`)
				                      FILTER (WHERE status = 'queued')), 0)::float8 AS oldest
				      FROM job_executions j WHERE status IN ('queued', 'running')) j,
				     (SELECT COUNT(*)::float8 AS online, COALESCE(SUM(concurrency), 0)::float8 AS slots,
				             COALESCE(SUM(in_flight), 0)::float8 AS busy
				      FROM worker_heartbeats WHERE last_seen_at >= NOW() - `+workerOnlineWindow+`) w`,
			).Scan(&queued, &running, &oldest, &online, &slots, &busy)
			if err != nil {
				slog.WarnContext(ctx, "reading job metrics failed", "error", err)
			} else {
				gauge("specwatch_jobs", "Unfinished jobs, by status.", "status", map[string]float64{"queued": queued, "running": running})
				gauge("specwatch_jobs_oldest_queued_seconds", "How long the oldest queued job has been waiting.", "", map[string]float64{"": max(oldest, 0)})
				gauge("specwatch_workers_online", "Workers with a recent heartbeat.", "", map[string]float64{"": online})
				gauge("specwatch_worker_slots", "Job slots of the online workers.", "state", map[string]float64{"total": slots, "busy": busy})
			}
		}
		if up["nats"] == 1 {
			info, err := s.Broker.ConsumerInfo(ctx)
			if err != nil {
				slog.WarnContext(ctx, "reading queue metrics failed", "error", err)
			} else {
				gauge("specwatch_queue_messages", "Messages of the job queue, by state.", "state", map[string]float64{
					"pending":     float64(info.NumPending),
					"unacked":     float64(info.NumAckPending),
					"redelivered": float64(info.NumRedelivered),
				})
			}
		}

		pool := s.Pool.Stat()
		gauge("specwatch_db_connections", "Connections of this process to Postgres.", "state", map[string]float64{
			"in_use": float64(pool.AcquiredConns()), "idle": float64(pool.IdleConns()), "max": float64(pool.MaxConns()),
		})
		var mem runtime.MemStats
		runtime.ReadMemStats(&mem)
		gauge("specwatch_goroutines", "Goroutines of this process.", "", map[string]float64{"": float64(runtime.NumGoroutine())})
		gauge("specwatch_heap_bytes", "Heap memory of this process in use.", "", map[string]float64{"": float64(mem.HeapAlloc)})
		gauge("specwatch_build_info", "Always 1; the label names the running version.", "version", map[string]float64{Version: 1})
	})
}
