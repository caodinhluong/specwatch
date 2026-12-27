//go:build integration

package api_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/caodinhluong/specwatch/control-plane/internal/api"
	"github.com/caodinhluong/specwatch/control-plane/internal/config"
	"github.com/caodinhluong/specwatch/control-plane/internal/db"
	"github.com/caodinhluong/specwatch/control-plane/internal/demo"
	"github.com/caodinhluong/specwatch/control-plane/internal/matrix"
	"github.com/caodinhluong/specwatch/control-plane/internal/netguard"
	"github.com/caodinhluong/specwatch/control-plane/internal/queue"
	"github.com/caodinhluong/specwatch/control-plane/internal/storage"
)

type testEnv struct {
	srv      *api.Server
	httpSrv  *httptest.Server
	client   *http.Client
	ownerTok string
	revTok   string
	viewTok  string
}

// testPassword is the password the three seeded accounts get inside this test binary only.
const testPassword = "integration-test-password"

type envOpts struct {
	cfg         func(*config.Config)
	strictGuard bool
}

type envOpt func(*envOpts)

// withCfg adjusts the configuration of one test's server (signup, demo mode, job lease timings...).
func withCfg(fn func(*config.Config)) envOpt {
	return func(o *envOpts) { o.cfg = fn }
}

// withStrictGuard uses the production default: no allow-listed internal hosts at all.
func withStrictGuard() envOpt {
	return func(o *envOpts) { o.strictGuard = true }
}

func setenvDefault(key, value string) {
	if os.Getenv(key) == "" {
		_ = os.Setenv(key, value)
	}
}

func setupIntegrationEnv(t *testing.T, opts ...envOpt) *testEnv {
	t.Helper()
	ctx := context.Background()

	var o envOpts
	for _, opt := range opts {
		opt(&o)
	}

	// The server refuses to start without secrets; these values exist only inside the test process.
	setenvDefault("JWT_SECRET", "integration-test-jwt-secret-0123456789abcdef")
	setenvDefault("WORKER_TOKEN", "integration-test-worker-token")
	setenvDefault("WEBHOOK_HMAC_SECRET", "integration-test-hmac-secret")
	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("config.Load: %v (MINIO_ACCESS_KEY and MINIO_SECRET_KEY must match the MinIO started by `make infra-up`)", err)
	}
	if v := os.Getenv("TEST_DATABASE_URL"); v != "" {
		cfg.DatabaseURL = v
	}
	if v := os.Getenv("TEST_NATS_URL"); v != "" {
		cfg.NatsURL = v
	}
	if v := os.Getenv("TEST_MINIO_ENDPOINT"); v != "" {
		cfg.MinioEndpoint = v
	}
	if o.cfg != nil {
		o.cfg(&cfg)
	}

	pool, err := db.ConnectAndMigrate(ctx, cfg.DatabaseURL)
	if err != nil {
		t.Fatalf("ConnectAndMigrate: %v", err)
	}
	store, err := storage.New(ctx, cfg.MinioEndpoint, cfg.MinioAccessKey, cfg.MinioSecretKey, cfg.MinioBucket, cfg.MinioUseSSL)
	if err != nil {
		pool.Close()
		t.Fatalf("storage.New: %v", err)
	}
	broker, err := queue.Connect(ctx, cfg.NatsURL)
	if err != nil {
		pool.Close()
		t.Fatalf("queue.Connect: %v", err)
	}
	if err := demo.SeedDemoUsers(ctx, pool, testPassword); err != nil {
		t.Fatalf("SeedDemoUsers: %v", err)
	}

	// httptest servers listen on 127.0.0.1, so the default test guard allow-lists exactly that address.
	// Everything else (other loopback addresses, private ranges, metadata endpoints) stays blocked.
	guard := netguard.NewPolicy([]string{"127.0.0.1"})
	if o.strictGuard {
		guard = netguard.NewPolicy(nil)
	}
	srv := &api.Server{
		Pool:       pool,
		Broker:     broker,
		Store:      store,
		Cfg:        cfg,
		Guard:      guard,
		HTTPClient: guard.HTTPClient(5 * time.Second),
	}
	httpSrv := httptest.NewServer(api.NewRouter(srv))

	t.Cleanup(func() {
		httpSrv.Close()
		broker.Close()
		pool.Close()
	})

	env := &testEnv{srv: srv, httpSrv: httpSrv, client: httpSrv.Client()}
	env.ownerTok = env.login(t, "owner@specwatch.dev", testPassword)
	env.revTok = env.login(t, "reviewer@specwatch.dev", testPassword)
	env.viewTok = env.login(t, "viewer@specwatch.dev", testPassword)
	return env
}

func (e *testEnv) doJSON(t *testing.T, method, path, bearer, workerTok string, body any) (*http.Response, []byte) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, e.httpSrv.URL+path, reader)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	if workerTok != "" {
		req.Header.Set("X-Worker-Token", workerTok)
	}
	resp, err := e.client.Do(req)
	if err != nil {
		t.Fatalf("HTTP %s %s failed: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp, raw
}

func (e *testEnv) login(t *testing.T, email, password string) string {
	t.Helper()
	resp, raw := e.doJSON(t, http.MethodPost, "/v1/auth/login", "", "", map[string]string{
		"email":    email,
		"password": password,
	})
	if resp.StatusCode != 200 {
		t.Fatalf("login %s failed (%d): %s", email, resp.StatusCode, string(raw))
	}
	var out struct {
		AccessToken string `json:"accessToken"`
	}
	_ = json.Unmarshal(raw, &out)
	return out.AccessToken
}

func TestIntegrationAuthRBACAndWorkerGuards(t *testing.T) {
	env := setupIntegrationEnv(t)

	// 1. Unauthenticated returns 401
	resp, _ := env.doJSON(t, http.MethodGet, "/v1/suites", "", "", nil)
	if resp.StatusCode != 401 {
		t.Fatalf("expected 401 unauthenticated, got %d", resp.StatusCode)
	}

	// 2. Internal endpoint without X-Worker-Token returns 401
	resp, _ = env.doJSON(t, http.MethodPost, "/v1/internal/workers/heartbeat", "", "", map[string]any{"workerId": "rogue"})
	if resp.StatusCode != 401 {
		t.Fatalf("expected 401 without worker token, got %d", resp.StatusCode)
	}

	// 3. Viewer can read suites, cannot create suite (403)
	resp, _ = env.doJSON(t, http.MethodGet, "/v1/suites", env.viewTok, "", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("expected viewer GET /v1/suites 200, got %d", resp.StatusCode)
	}
	createPayload := map[string]any{
		"name":          fmt.Sprintf("RBAC Suite %d", time.Now().UnixNano()),
		"targetBaseUrl": env.httpSrv.URL,
		"steps":         []map[string]string{{"action": "goto", "target": "{{baseUrl}}/demo-target"}},
		"dataset":       []map[string]any{{"name": "Row1", "vars": map[string]string{}}},
		"viewports":     []map[string]any{{"name": "desktop", "width": 1280, "height": 800}},
		"maskSelectors": []string{"[data-testid='live-clock']"},
		"maxRetries":    1,
	}
	resp, _ = env.doJSON(t, http.MethodPost, "/v1/suites", env.viewTok, "", createPayload)
	if resp.StatusCode != 403 {
		t.Fatalf("expected viewer POST /v1/suites 403, got %d", resp.StatusCode)
	}
	resp, _ = env.doJSON(t, http.MethodPost, "/v1/suites", env.revTok, "", createPayload)
	if resp.StatusCode != 403 {
		t.Fatalf("expected reviewer POST /v1/suites 403, got %d", resp.StatusCode)
	}

	// 4. Owner creates, updates, and deletes suite; audit logs capture events
	resp, raw := env.doJSON(t, http.MethodPost, "/v1/suites", env.ownerTok, "", createPayload)
	if resp.StatusCode != 201 {
		t.Fatalf("expected owner create 201, got %d: %s", resp.StatusCode, string(raw))
	}
	var created struct {
		Suite struct {
			ID string `json:"id"`
		} `json:"suite"`
	}
	_ = json.Unmarshal(raw, &created)
	suiteID := created.Suite.ID

	// Reviewer cannot delete suite
	resp, _ = env.doJSON(t, http.MethodDelete, "/v1/suites/"+suiteID, env.revTok, "", nil)
	if resp.StatusCode != 403 {
		t.Fatalf("expected reviewer DELETE 403, got %d", resp.StatusCode)
	}

	// Owner updates suite
	resp, _ = env.doJSON(t, http.MethodPatch, "/v1/suites/"+suiteID, env.ownerTok, "", map[string]any{
		"maxRetries": 2,
	})
	if resp.StatusCode != 200 {
		t.Fatalf("expected owner PATCH 200, got %d", resp.StatusCode)
	}

	// Owner deletes suite cleanly
	resp, _ = env.doJSON(t, http.MethodDelete, "/v1/suites/"+suiteID, env.ownerTok, "", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("expected owner DELETE 200, got %d", resp.StatusCode)
	}
}

func TestIntegrationFullPipelineBaselinesRollbackSSEWebhookAndJUnit(t *testing.T) {
	env := setupIntegrationEnv(t)
	ctx := context.Background()

	// Local signed webhook receiver
	var whMu sync.Mutex
	var whBodies []string
	var whSigs []string
	whSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		whMu.Lock()
		whBodies = append(whBodies, string(raw))
		whSigs = append(whSigs, r.Header.Get("X-SpecWatch-Signature-256"))
		whMu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer whSrv.Close()

	// Create test suite with webhook configured
	resp, raw := env.doJSON(t, http.MethodPost, "/v1/suites", env.ownerTok, "", map[string]any{
		"name":          fmt.Sprintf("Pipeline Suite %d", time.Now().UnixNano()),
		"targetBaseUrl": env.httpSrv.URL,
		"steps":         []map[string]string{{"action": "goto", "target": "{{baseUrl}}/demo-target"}, {"action": "screenshot"}},
		"dataset":       []map[string]any{{"name": "Pro", "vars": map[string]string{"plan": "pro"}}},
		"viewports": []map[string]any{
			{"name": "desktop", "width": 1280, "height": 800},
			{"name": "mobile", "width": 390, "height": 844},
		},
		"maskSelectors": []string{"[data-testid='live-clock']"},
		"webhookUrl":    whSrv.URL,
		"webhookFormat": "slack",
	})
	if resp.StatusCode != 201 {
		t.Fatalf("create suite failed (%d): %s", resp.StatusCode, string(raw))
	}
	var suiteOut struct {
		Suite struct {
			ID            string `json:"id"`
			WebhookSecret string `json:"webhookSecret"`
		} `json:"suite"`
	}
	_ = json.Unmarshal(raw, &suiteOut)
	suiteID := suiteOut.Suite.ID
	t.Cleanup(func() {
		_, _ = env.srv.Pool.Exec(ctx, "DELETE FROM suites WHERE id = $1", suiteID)
	})

	// Subscribe to real SSE stream over NATS Core
	sseCtx, sseCancel := context.WithCancel(ctx)
	defer sseCancel()
	sseReq, _ := http.NewRequestWithContext(sseCtx, http.MethodGet, env.httpSrv.URL+"/v1/events/stream", nil)
	sseReq.Header.Set("Authorization", "Bearer "+env.ownerTok)
	sseResp, err := env.client.Do(sseReq)
	if err != nil || sseResp.StatusCode != 200 {
		t.Fatalf("SSE connect failed: err=%v status=%v", err, sseResp)
	}
	defer sseResp.Body.Close()

	sseEvents := make(chan string, 32)
	go func() {
		scanner := bufio.NewScanner(sseResp.Body)
		for scanner.Scan() {
			line := scanner.Text()
			if strings.HasPrefix(line, "event:") {
				sseEvents <- strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			}
		}
	}()

	select {
	case ev := <-sseEvents:
		if ev != "connected" {
			t.Fatalf("expected connected SSE event, got %q", ev)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for SSE connected event")
	}

	// Register worker heartbeat
	hbResp, _ := env.doJSON(t, http.MethodPost, "/v1/internal/workers/heartbeat", "", env.srv.Cfg.WorkerToken, map[string]any{
		"workerId":        "int-worker-1",
		"hostname":        "test-node",
		"chromiumVersion": "133.0",
		"concurrency":     4,
		"inFlight":        1,
		"completedJobs":   5,
	})
	if hbResp.StatusCode != 200 {
		t.Fatalf("heartbeat failed: %d", hbResp.StatusCode)
	}
	wResp, wRaw := env.doJSON(t, http.MethodGet, "/v1/workers", env.viewTok, "", nil)
	if wResp.StatusCode != 200 || !strings.Contains(string(wRaw), "int-worker-1") {
		t.Fatalf("expected worker in fleet list, got %d %s", wResp.StatusCode, string(wRaw))
	}

	// Trigger Run #1 (bootstrap v1 baselines in real MinIO!)
	r1Resp, r1Raw := env.doJSON(t, http.MethodPost, "/v1/suites/"+suiteID+"/runs", env.revTok, "", map[string]any{
		"gitBranch": "main",
	})
	if r1Resp.StatusCode != 202 {
		t.Fatalf("trigger run 1 failed: %d %s", r1Resp.StatusCode, string(r1Raw))
	}
	var run1 struct {
		RunID string `json:"runId"`
	}
	_ = json.Unmarshal(r1Raw, &run1)

	_, run1DetailRaw := env.doJSON(t, http.MethodGet, "/v1/runs/"+run1.RunID, env.viewTok, "", nil)
	var detail1 struct {
		Jobs []struct {
			ID       string `json:"id"`
			ShardKey string `json:"shardKey"`
		} `json:"jobs"`
	}
	_ = json.Unmarshal(run1DetailRaw, &detail1)
	if len(detail1.Jobs) != 2 {
		t.Fatalf("expected 2 shards, got %d", len(detail1.Jobs))
	}

	// The image behind the version in force, read the way a worker gets it: pointer, version row, object.
	baselineImage := func(shardKey string) []byte {
		t.Helper()
		data, _, err := env.srv.Store.GetBytes(ctx, env.currentBaselineKey(t, suiteID, shardKey))
		if err != nil {
			t.Fatalf("read current baseline of %s: %v", shardKey, err)
		}
		return data
	}

	v1Bytes := []byte("PNG_V1_CANONICAL_BYTES")
	for _, j := range detail1.Jobs {
		actKey := fmt.Sprintf("runs/%s/%s/actual.png", run1.RunID, j.ShardKey)
		// Only the run artifact is uploaded (that is all a worker may write). Baseline v1 must be created by the
		// control plane when the job passes.
		_ = env.srv.Store.PutBytes(ctx, actKey, v1Bytes, "image/png")

		cResp, _ := env.doJSON(t, http.MethodPost, "/v1/internal/jobs/"+j.ID+"/complete", "", env.srv.Cfg.WorkerToken, map[string]any{
			"status":       "passed",
			"durationMs":   420,
			"attemptCount": 2,
			"isFlaky":      j.ShardKey == "pro__mobile",
			"actualS3Key":  actKey,
			"width":        1280,
			"height":       2400,
			"workerId":     "int-worker-1",
		})
		if cResp.StatusCode != 200 {
			t.Fatalf("complete job failed: %d", cResp.StatusCode)
		}
		if got := baselineImage(j.ShardKey); !bytes.Equal(got, v1Bytes) {
			t.Fatalf("baseline of %s after bootstrap is %q", j.ShardKey, got)
		}
	}

	// Verify SSE received job.completed live!
	sawCompleted := false
	deadline := time.After(3 * time.Second)
	for !sawCompleted {
		select {
		case ev := <-sseEvents:
			if ev == "job.completed" {
				sawCompleted = true
			}
		case <-deadline:
			t.Fatal("timed out waiting for live SSE job.completed event")
		}
	}

	// Trigger Run #2 with 1 visual_diff + 1 functional failure -> triggers signed Slack webhook!
	_, r2Raw := env.doJSON(t, http.MethodPost, "/v1/suites/"+suiteID+"/runs", env.revTok, "", map[string]any{
		"gitBranch": "feat/regression",
	})
	var run2 struct {
		RunID string `json:"runId"`
	}
	_ = json.Unmarshal(r2Raw, &run2)
	_, run2DetailRaw := env.doJSON(t, http.MethodGet, "/v1/runs/"+run2.RunID, env.viewTok, "", nil)
	var detail2 struct {
		Jobs []struct {
			ID       string `json:"id"`
			ShardKey string `json:"shardKey"`
		} `json:"jobs"`
	}
	_ = json.Unmarshal(run2DetailRaw, &detail2)

	v2Bytes := []byte("PNG_V2_UPDATED_BYTES")
	for idx, j := range detail2.Jobs {
		actKey := fmt.Sprintf("runs/%s/%s/actual.png", run2.RunID, j.ShardKey)
		_ = env.srv.Store.PutBytes(ctx, actKey, v2Bytes, "image/png")
		status := "visual_diff"
		errMsg := ""
		if idx == 1 {
			status = "failed"
			errMsg = "Expected $39.20 got $49.00"
		}
		env.doJSON(t, http.MethodPost, "/v1/internal/jobs/"+j.ID+"/complete", "", env.srv.Cfg.WorkerToken, map[string]any{
			"status":       status,
			"durationMs":   650,
			"actualS3Key":  actKey,
			"diffRatioPct": 5.25,
			"errorMessage": errMsg,
			"workerId":     "int-worker-1",
		})
	}

	// Wait briefly for async outgoing HMAC webhook delivery
	time.Sleep(350 * time.Millisecond)
	whMu.Lock()
	whCount := len(whBodies)
	var whBody0, whSig0 string
	if whCount > 0 {
		whBody0, whSig0 = whBodies[0], whSigs[0]
	}
	whMu.Unlock()
	if whCount == 0 {
		t.Fatal("expected outgoing failure webhook to be delivered")
	}
	if !matrix.VerifyHMACSignature([]byte(whBody0), whSig0, suiteOut.Suite.WebhookSecret) {
		t.Fatalf("outgoing webhook HMAC signature verification failed: sig=%q", whSig0)
	}
	if !strings.Contains(whBody0, `"blocks"`) {
		t.Fatalf("expected Slack Block Kit format, got %s", whBody0)
	}

	// Bulk Approve All Diffs -> creates baseline v2
	baResp, baRaw := env.doJSON(t, http.MethodPost, "/v1/runs/"+run2.RunID+"/approve-all-diffs", env.revTok, "", nil)
	if baResp.StatusCode != 200 || !strings.Contains(string(baRaw), `"approvedCount":1`) {
		t.Fatalf("approve-all-diffs unexpected: %d %s", baResp.StatusCode, string(baRaw))
	}

	shard0 := detail2.Jobs[0].ShardKey
	if got := baselineImage(shard0); !bytes.Equal(got, v2Bytes) {
		t.Fatalf("expected the baseline to be v2Bytes after approval, got %q", got)
	}

	// Rollback to v1 -> the shard is compared with the v1 image again.
	rbResp, rbRaw := env.doJSON(t, http.MethodPost, "/v1/suites/"+suiteID+"/baselines/"+shard0+"/rollback", env.revTok, "", map[string]int{
		"versionNum": 1,
	})
	if rbResp.StatusCode != 200 {
		t.Fatalf("rollback failed: %d %s", rbResp.StatusCode, string(rbRaw))
	}
	if got := baselineImage(shard0); !bytes.Equal(got, v1Bytes) {
		t.Fatalf("expected the baseline to be v1Bytes after rollback, got %q", got)
	}

	// Retry Failed Shards Only -> should queue ONLY the 1 remaining failed shard!
	rfResp, rfRaw := env.doJSON(t, http.MethodPost, "/v1/runs/"+run2.RunID+"/retry-failed", env.revTok, "", nil)
	if rfResp.StatusCode != 202 {
		t.Fatalf("retry-failed failed: %d %s", rfResp.StatusCode, string(rfRaw))
	}
	var rfOut struct {
		RunID     string `json:"runId"`
		TotalJobs int    `json:"totalJobs"`
	}
	_ = json.Unmarshal(rfRaw, &rfOut)
	if rfOut.TotalJobs != 1 {
		t.Fatalf("expected retry-failed to enqueue exactly 1 failed shard, got %d", rfOut.TotalJobs)
	}

	// Cancel the retried run cleanly
	cnResp, _ := env.doJSON(t, http.MethodPost, "/v1/runs/"+rfOut.RunID+"/cancel", env.revTok, "", nil)
	if cnResp.StatusCode != 200 {
		t.Fatalf("cancel run failed: %d", cnResp.StatusCode)
	}

	// Verify JUnit XML export parses cleanly
	jResp, jRaw := env.doJSON(t, http.MethodGet, "/v1/runs/"+run2.RunID+"/junit.xml", env.viewTok, "", nil)
	if jResp.StatusCode != 200 || !strings.Contains(jResp.Header.Get("Content-Type"), "xml") {
		t.Fatalf("expected XML JUnit response, got %d %s", jResp.StatusCode, jResp.Header.Get("Content-Type"))
	}
	var parsedXML struct {
		XMLName xml.Name `xml:"testsuites"`
		Tests   int      `xml:"tests,attr"`
	}
	if err := xml.Unmarshal(jRaw, &parsedXML); err != nil || parsedXML.Tests != 2 {
		t.Fatalf("invalid JUnit XML: err=%v tests=%d body=%s", err, parsedXML.Tests, string(jRaw))
	}

	// Verify Analytics returns flaky stats
	anResp, anRaw := env.doJSON(t, http.MethodGet, "/v1/suites/"+suiteID+"/analytics", env.viewTok, "", nil)
	if anResp.StatusCode != 200 || !strings.Contains(string(anRaw), `"flakyRuns":1`) {
		t.Fatalf("expected flaky shard stats in analytics: %d %s", anResp.StatusCode, string(anRaw))
	}
}

func TestStress24ParallelShardsAnd10ConcurrentBaselineApprovals(t *testing.T) {
	env := setupIntegrationEnv(t)
	ctx := context.Background()

	// Create 6 rows x 4 viewports = 24 parallel shards!
	rows := make([]map[string]any, 6)
	for i := 0; i < 6; i++ {
		rows[i] = map[string]any{"name": fmt.Sprintf("Row%d", i+1), "vars": map[string]string{"idx": fmt.Sprintf("%d", i)}}
	}
	vps := []map[string]any{
		{"name": "xl", "width": 1440, "height": 900},
		{"name": "lg", "width": 1280, "height": 800},
		{"name": "md", "width": 768, "height": 1024},
		{"name": "sm", "width": 390, "height": 844},
	}

	_, raw := env.doJSON(t, http.MethodPost, "/v1/suites", env.ownerTok, "", map[string]any{
		"name":          fmt.Sprintf("Stress 24-Shard Suite %d", time.Now().UnixNano()),
		"targetBaseUrl": env.httpSrv.URL,
		"steps":         []map[string]string{{"action": "goto", "target": "{{baseUrl}}/demo-target"}},
		"dataset":       rows,
		"viewports":     vps,
	})
	var sOut struct {
		Suite struct {
			ID string `json:"id"`
		} `json:"suite"`
	}
	_ = json.Unmarshal(raw, &sOut)
	suiteID := sOut.Suite.ID
	t.Cleanup(func() {
		_, _ = env.srv.Pool.Exec(ctx, "DELETE FROM suites WHERE id = $1", suiteID)
	})

	_, rRaw := env.doJSON(t, http.MethodPost, "/v1/suites/"+suiteID+"/runs", env.revTok, "", nil)
	var runOut struct {
		RunID     string `json:"runId"`
		TotalJobs int    `json:"totalJobs"`
	}
	_ = json.Unmarshal(rRaw, &runOut)
	if runOut.TotalJobs != 24 {
		t.Fatalf("expected 24 shards, got %d", runOut.TotalJobs)
	}

	_, detailRaw := env.doJSON(t, http.MethodGet, "/v1/runs/"+runOut.RunID, env.viewTok, "", nil)
	var detail struct {
		Jobs []struct {
			ID       string `json:"id"`
			ShardKey string `json:"shardKey"`
		} `json:"jobs"`
	}
	_ = json.Unmarshal(detailRaw, &detail)

	// Upload 1 sample image to MinIO for concurrent baseline approvals later
	sampleKey := fmt.Sprintf("runs/%s/sample.png", runOut.RunID)
	_ = env.srv.Store.PutBytes(ctx, sampleKey, []byte("PNG_STRESS_DATA"), "image/png")

	// 1. Fire ALL 24 shard completions simultaneously in parallel goroutines!
	var wg sync.WaitGroup
	errCh := make(chan error, 24)
	for i, j := range detail.Jobs {
		wg.Add(1)
		go func(idx int, jobID string) {
			defer wg.Done()
			status := "passed"
			isFlaky := idx < 4
			if idx >= 20 {
				status = "visual_diff"
			}
			body, _ := json.Marshal(map[string]any{
				"status":       status,
				"durationMs":   300 + idx*10,
				"attemptCount": 1,
				"isFlaky":      isFlaky,
				"actualS3Key":  sampleKey,
				"diffRatioPct": 1.2,
			})
			req, _ := http.NewRequest(http.MethodPost, env.httpSrv.URL+"/v1/internal/jobs/"+jobID+"/complete", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Worker-Token", env.srv.Cfg.WorkerToken)
			resp, err := env.client.Do(req)
			if err != nil {
				errCh <- err
				return
			}
			resp.Body.Close()
			if resp.StatusCode != 200 {
				errCh <- fmt.Errorf("job %d returned %d", idx, resp.StatusCode)
			}
		}(i, j.ID)
	}
	wg.Wait()
	close(errCh)
	for e := range errCh {
		t.Fatalf("concurrent shard complete error: %v", e)
	}

	// Verify exact atomic FOR UPDATE rollup: 20 passed, 4 failed (visual_diff), 4 flaky, finished!
	_, finalRaw := env.doJSON(t, http.MethodGet, "/v1/runs/"+runOut.RunID, env.viewTok, "", nil)
	var finalRun struct {
		Run struct {
			Status           string     `json:"status"`
			PassedJobs       int        `json:"passedJobs"`
			FailedJobs       int        `json:"failedJobs"`
			VisualDiffsCount int        `json:"visualDiffsCount"`
			FlakyJobs        int        `json:"flakyJobs"`
			FinishedAt       *time.Time `json:"finishedAt"`
		} `json:"run"`
	}
	_ = json.Unmarshal(finalRaw, &finalRun)
	if finalRun.Run.Status != "failed" || finalRun.Run.PassedJobs != 20 || finalRun.Run.FailedJobs != 4 || finalRun.Run.VisualDiffsCount != 4 || finalRun.Run.FlakyJobs != 4 || finalRun.Run.FinishedAt == nil {
		t.Fatalf("unexpected stress rollup: %+v", finalRun.Run)
	}

	// 2. Fire 10 concurrent approvals of the SAME visual_diff job. One decision is taken: exactly one creates a
	// baseline version, the other nine are told the job has already been decided.
	targetJob := detail.Jobs[20]
	var awg sync.WaitGroup
	aErrs := make(chan error, 10)
	codes := make(chan int, 10)
	for i := 0; i < 10; i++ {
		awg.Add(1)
		go func(idx int) {
			defer awg.Done()
			body, _ := json.Marshal(map[string]string{"note": fmt.Sprintf("parallel-%d", idx)})
			req, _ := http.NewRequest(http.MethodPost, env.httpSrv.URL+"/v1/jobs/"+targetJob.ID+"/approve-baseline", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+env.revTok)
			resp, err := env.client.Do(req)
			if err != nil {
				aErrs <- err
				return
			}
			rawB, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			codes <- resp.StatusCode
			if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusConflict {
				aErrs <- fmt.Errorf("approve %d returned %d: %s", idx, resp.StatusCode, string(rawB))
			}
		}(i)
	}
	awg.Wait()
	close(aErrs)
	for e := range aErrs {
		t.Fatalf("concurrent baseline approve error: %v", e)
	}

	approvals := 0
	for i := 0; i < 10; i++ {
		if <-codes == http.StatusOK {
			approvals++
		}
	}
	if approvals != 1 {
		t.Fatalf("expected exactly 1 of 10 concurrent approvals to succeed, got %d", approvals)
	}

	var verCount, maxVer, curVer int
	_ = env.srv.Pool.QueryRow(ctx, `
		SELECT COUNT(*)::int, COALESCE(MAX(version_num), 0)::int
		FROM baseline_versions WHERE suite_id = $1 AND shard_key = $2`,
		suiteID, targetJob.ShardKey,
	).Scan(&verCount, &maxVer)
	_ = env.srv.Pool.QueryRow(ctx, `
		SELECT current_version FROM visual_baselines WHERE suite_id = $1 AND shard_key = $2`,
		suiteID, targetJob.ShardKey,
	).Scan(&curVer)
	if verCount != 1 || maxVer != 1 || curVer != 1 {
		t.Fatalf("expected one baseline version from one decision, got count=%d max=%d current=%d", verCount, maxVer, curVer)
	}

	// All 20 passed shards were bootstrapped concurrently, and of the 4 visual_diff shards only the approved one
	// has a baseline.
	var baselineRows int
	_ = env.srv.Pool.QueryRow(ctx, `SELECT COUNT(*)::int FROM visual_baselines WHERE suite_id = $1`, suiteID).Scan(&baselineRows)
	if baselineRows != 21 {
		t.Fatalf("expected 20 bootstrapped baselines and 1 approved one, got %d", baselineRows)
	}
}
