//go:build integration

package api_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/caodinhluong/specwatch/control-plane/internal/storage"
	"github.com/caodinhluong/specwatch/control-plane/internal/telemetry"
)

func (e *testEnv) metricsText() string {
	rec := httptest.NewRecorder()
	e.srv.MetricsHandler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	return rec.Body.String()
}

// metric reads one sample from /metrics; a missing one fails the test.
func (e *testEnv) metric(t *testing.T, sample string) float64 {
	t.Helper()
	text := e.metricsText()
	m := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(sample) + ` (\S+)$`).FindStringSubmatch(text)
	if m == nil {
		t.Fatalf("no sample %s in:\n%s", sample, text)
	}
	v, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestIntegrationProbesTellLivenessFromReadiness(t *testing.T) {
	env := setupIntegrationEnv(t)
	for _, path := range []string{"/healthz", "/readyz"} {
		if code, raw := env.rawGet(t, path); code != 200 {
			t.Fatalf("%s: %d %s", path, code, raw)
		}
	}

	healthy := env.srv.Store
	env.srv.Store = &storage.Store{Client: healthy.Client, Bucket: "no-such-bucket"}
	t.Cleanup(func() { env.srv.Store = healthy })
	code, raw := env.rawGet(t, "/readyz")
	if code != 503 || strings.Contains(string(raw), "bucket") || strings.Contains(string(raw), "storage") {
		t.Fatalf("readiness without storage: %d %s", code, raw)
	}
	if code, _ := env.rawGet(t, "/healthz"); code != 200 {
		t.Fatalf("a missing dependency must not get the process restarted: %d", code)
	}
	if up := env.metric(t, `specwatch_dependency_up{dependency="storage"}`); up != 0 {
		t.Fatalf("dependency_up for storage: %v", up)
	}
	if up := env.metric(t, `specwatch_dependency_up{dependency="postgres"}`); up != 1 {
		t.Fatalf("dependency_up for postgres: %v", up)
	}
	if code, _ := env.rawGet(t, "/metrics"); code != 404 {
		t.Fatalf("the public API must not serve metrics: %d", code)
	}
}

func TestIntegrationMetricsFollowAJob(t *testing.T) {
	env := setupIntegrationEnv(t)
	env.purgeStream(t)
	const (
		queued  = `specwatch_jobs{status="queued"}`
		running = `specwatch_jobs{status="running"}`
		passed  = `specwatch_jobs_finished_total{status="passed"}`
		online  = `specwatch_workers_online`
		slots   = `specwatch_worker_slots{state="total"}`
		pending = `specwatch_queue_messages{state="pending"}`
	)
	workerID := fmt.Sprintf("w-metrics-%d", time.Now().UnixNano())
	before := map[string]float64{}
	for _, name := range []string{queued, running, passed, pending, online, slots} {
		before[name] = env.metric(t, name)
	}
	expect := func(step, name string, delta float64) {
		t.Helper()
		if got := env.metric(t, name) - before[name]; got != delta {
			t.Fatalf("%s: %s changed by %v, want %v", step, name, got, delta)
		}
	}

	run := env.getRun(t, env.mustTrigger(t, env.mustCreateSuite(t, nil), nil))
	jobs := float64(len(run.Jobs))
	expect("triggered", queued, jobs)
	expect("triggered", pending, jobs)
	if age := env.metric(t, "specwatch_jobs_oldest_queued_seconds"); age <= 0 {
		t.Fatalf("age of the oldest queued job: %v", age)
	}

	// The job was triggered an hour ago and waited for a minute; its first worker gave it back after 40 minutes.
	// Only the waiting may count as waiting, and only the last start as work.
	job := "/v1/internal/jobs/" + run.Jobs[0].ID
	age := func(columns string) {
		t.Helper()
		if _, err := env.srv.Pool.Exec(context.Background(), "UPDATE job_executions SET "+columns+" WHERE id = $1", run.Jobs[0].ID); err != nil {
			t.Fatal(err)
		}
	}
	age("created_at = NOW() - INTERVAL '1 hour', last_published_at = NOW() - INTERVAL '1 minute'")
	waited := func() float64 { return env.metric(t, "specwatch_job_queue_wait_seconds_sum") }
	start := func() {
		t.Helper()
		if code, out := env.worker(t, job+"/start", map[string]any{"workerId": workerID}); code != 200 {
			t.Fatalf("start: %d %v", code, out)
		}
	}
	waitedBefore := waited()
	start()
	expect("started", queued, jobs-1)
	expect("started", running, 1)
	if got := waited() - waitedBefore; got < 60 || got > 70 {
		t.Fatalf("first queue wait: %v s, want about 60", got)
	}
	age("started_at = NOW() - INTERVAL '40 minutes', last_published_at = NOW() - INTERVAL '41 minutes'")
	if code, out := env.worker(t, job+"/release", map[string]any{"workerId": workerID}); code != 200 || out["released"] != true {
		t.Fatalf("release: %d %v", code, out)
	}
	if oldest := env.metric(t, "specwatch_jobs_oldest_queued_seconds"); oldest > 600 {
		t.Fatalf("the time on the first worker counts as waiting: %v", oldest)
	}
	waitedBefore = waited()
	start()
	if got := waited() - waitedBefore; got > 10 {
		t.Fatalf("queue wait after a hand-back: %v s", got)
	}
	age("started_at = NOW() - INTERVAL '90 seconds'")
	occupiedBefore := 0.0
	if text := env.metricsText(); strings.Contains(text, `specwatch_job_duration_seconds_sum{status="passed"}`) {
		occupiedBefore = env.metric(t, `specwatch_job_duration_seconds_sum{status="passed"}`)
	}

	report := map[string]any{"status": "passed", "durationMs": 1500, "workerId": workerID}
	for range 2 { // the replay must not be counted
		if code, out := env.worker(t, job+"/complete", report); code != 200 {
			t.Fatalf("complete: %d %v", code, out)
		}
	}
	expect("completed", running, 0)
	expect("completed", passed, 1)
	// The report covers the last attempt (1.5 s); the slot was taken for much longer.
	if got := env.metric(t, `specwatch_job_duration_seconds_sum{status="passed"}`) - occupiedBefore; got < 90 || got > 100 {
		t.Fatalf("job duration: %v s, want about 90", got)
	}

	if code, out := env.worker(t, "/v1/internal/workers/heartbeat", map[string]any{"workerId": workerID, "concurrency": 4, "inFlight": 1}); code != 200 {
		t.Fatalf("heartbeat: %d %v", code, out)
	}
	expect("heartbeat", online, 1)
	expect("heartbeat", slots, 4)
}

func TestIntegrationFailuresAreCountedAndLoggedWithoutSecrets(t *testing.T) {
	env := setupIntegrationEnv(t, behindProxy())
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(telemetry.NewLogger(&logs))
	defer slog.SetDefault(previous)

	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) }))
	defer receiver.Close()
	const (
		undelivered = `specwatch_webhook_deliveries_total{status="failed"}`
		refused     = `specwatch_auth_attempts_refused_total`
	)
	undeliveredBefore, refusedBefore := env.metric(t, undelivered), env.metric(t, refused)

	suiteID := env.mustCreateSuite(t, map[string]any{"webhookUrl": receiver.URL + "/services/webhook-secret"})
	if code := env.status(t, http.MethodPost, "/v1/suites/"+suiteID+"/webhooks/test", env.ownerTok, nil); code != 200 {
		t.Fatalf("webhook test: %d", code)
	}
	if got := env.metric(t, undelivered) - undeliveredBefore; got != 1 {
		t.Fatalf("failed deliveries: %v, want 1", got)
	}
	for range 11 {
		env.authPost(t, "/v1/auth/login", "198.51.100.77", map[string]string{"email": "somebody@example.com", "password": "guessed-password"})
	}
	if got := env.metric(t, refused) - refusedBefore; got != 1 {
		t.Fatalf("refused attempts: %v, want 1", got)
	}

	for _, want := range []string{"webhook delivery failed", "sign-in limit reached", `"clientIp":"198.51.100.77"`} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("not logged: %s", want)
		}
	}
	for _, secret := range []string{"webhook-secret", "somebody@example.com", "guessed-password", env.ownerTok} {
		if strings.Contains(logs.String(), secret) {
			t.Errorf("%q was logged", secret)
		}
	}
}

func TestIntegrationShutdownEndsLongResponses(t *testing.T) {
	stopping := make(chan struct{})
	env := setupIntegrationEnv(t)
	env.srv.Stopping = stopping
	suiteID := env.mustCreateSuite(t, nil)
	_, token := env.createCIToken(t, suiteID)
	runID := env.mustTrigger(t, suiteID, nil)

	open := func(path, bearer string) *http.Response {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, env.httpSrv.URL+path, nil)
		req.Header.Set("Authorization", "Bearer "+bearer)
		resp, err := env.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	stream := open("/v1/events/stream", env.viewTok)
	defer stream.Body.Close()
	done := make(chan string, 2)
	go func() {
		_, _ = io.Copy(io.Discard, stream.Body)
		done <- "stream"
	}()
	go func() {
		resp := open(fmt.Sprintf("/v1/ci/runs/%s?wait=50", runID), token)
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != 200 || !strings.Contains(string(raw), `"finished":false`) {
			t.Errorf("waiting pipeline: %d %s", resp.StatusCode, raw)
		}
		done <- "pipeline"
	}()

	time.Sleep(300 * time.Millisecond)
	close(stopping)
	for range 2 {
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("a long response held up the shutdown")
		}
	}
}
