//go:build integration

package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/caodinhluong/specwatch/control-plane/internal/config"
	"github.com/caodinhluong/specwatch/control-plane/internal/queue"
	"github.com/minio/minio-go/v7"
)

// ---------------------------------------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------------------------------------

type jobRef struct {
	ID          string            `json:"id"`
	ShardKey    string            `json:"shardKey"`
	Status      string            `json:"status"`
	RowVars     map[string]string `json:"rowVars"`
	ActualURL   string            `json:"actualUrl"`
	BaselineURL string            `json:"baselineUrl"`
	BaselineKey string            `json:"baselineS3Key"`
	ImageWidth  int               `json:"imageWidth"`
	ImageHeight int               `json:"imageHeight"`
	Error       string            `json:"errorMessage"`
}

type runView struct {
	Run struct {
		ID         string `json:"id"`
		Status     string `json:"status"`
		PassedJobs int    `json:"passedJobs"`
		FailedJobs int    `json:"failedJobs"`
	} `json:"run"`
	Jobs []jobRef `json:"jobs"`
}

func (e *testEnv) mustCreateSuite(t *testing.T, overrides map[string]any) string {
	t.Helper()
	payload := map[string]any{
		"name":          fmt.Sprintf("Hardening Suite %d", time.Now().UnixNano()),
		"targetBaseUrl": e.httpSrv.URL,
		"steps":         []map[string]string{{"action": "goto", "target": "{{baseUrl}}/page"}, {"action": "screenshot"}},
		"dataset":       []map[string]any{{"name": "Row1", "vars": map[string]string{}}},
		"viewports":     []map[string]any{{"name": "desktop", "width": 1280, "height": 800}},
	}
	for k, v := range overrides {
		payload[k] = v
	}
	resp, raw := e.doJSON(t, http.MethodPost, "/v1/suites", e.ownerTok, "", payload)
	if resp.StatusCode != 201 {
		t.Fatalf("create suite failed (%d): %s", resp.StatusCode, raw)
	}
	var out struct {
		Suite struct {
			ID string `json:"id"`
		} `json:"suite"`
	}
	_ = json.Unmarshal(raw, &out)
	id := out.Suite.ID
	t.Cleanup(func() {
		_, _ = e.srv.Pool.Exec(context.Background(), "DELETE FROM suites WHERE id = $1", id)
	})
	return id
}

func (e *testEnv) mustTrigger(t *testing.T, suiteID string, body any) string {
	t.Helper()
	resp, raw := e.doJSON(t, http.MethodPost, "/v1/suites/"+suiteID+"/runs", e.revTok, "", body)
	if resp.StatusCode != 202 {
		t.Fatalf("trigger run failed (%d): %s", resp.StatusCode, raw)
	}
	var out struct {
		RunID string `json:"runId"`
	}
	_ = json.Unmarshal(raw, &out)
	return out.RunID
}

func (e *testEnv) getRun(t *testing.T, runID string) runView {
	t.Helper()
	resp, raw := e.doJSON(t, http.MethodGet, "/v1/runs/"+runID, e.viewTok, "", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("get run failed (%d): %s", resp.StatusCode, raw)
	}
	var v runView
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("decode run: %v", err)
	}
	return v
}

func (e *testEnv) worker(t *testing.T, path string, body any) (int, map[string]any) {
	t.Helper()
	resp, raw := e.doJSON(t, http.MethodPost, path, "", e.srv.Cfg.WorkerToken, body)
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	return resp.StatusCode, out
}

func (e *testEnv) jobField(t *testing.T, jobID, column string) string {
	t.Helper()
	var v string
	if err := e.srv.Pool.QueryRow(context.Background(),
		"SELECT COALESCE("+column+"::text, '') FROM job_executions WHERE id = $1", jobID).Scan(&v); err != nil {
		t.Fatalf("read %s of job %s: %v", column, jobID, err)
	}
	return v
}

// currentBaselineKey resolves the pointer of a shard to the object key of its image.
func (e *testEnv) currentBaselineKey(t *testing.T, suiteID, shardKey string) string {
	t.Helper()
	var key string
	if err := e.srv.Pool.QueryRow(context.Background(), `
		SELECT v.s3_key FROM visual_baselines b JOIN baseline_versions v
		  ON v.suite_id = b.suite_id AND v.shard_key = b.shard_key AND v.version_num = b.current_version
		WHERE b.suite_id = $1 AND b.shard_key = $2`, suiteID, shardKey).Scan(&key); err != nil {
		t.Fatalf("current baseline of %s: %v", shardKey, err)
	}
	return key
}

func (e *testEnv) streamMessages(t *testing.T) uint64 {
	t.Helper()
	stream, err := e.srv.Broker.JS.Stream(context.Background(), queue.StreamName)
	if err != nil {
		t.Fatalf("stream lookup: %v", err)
	}
	info, err := stream.Info(context.Background())
	if err != nil {
		t.Fatalf("stream info: %v", err)
	}
	return info.State.Msgs
}

func (e *testEnv) purgeStream(t *testing.T) {
	t.Helper()
	stream, err := e.srv.Broker.JS.Stream(context.Background(), queue.StreamName)
	if err != nil {
		t.Fatalf("stream lookup: %v", err)
	}
	if err := stream.Purge(context.Background()); err != nil {
		t.Fatalf("stream purge: %v", err)
	}
}

func (e *testEnv) rawGet(t *testing.T, path string) (int, []byte) {
	t.Helper()
	resp, err := e.client.Get(e.httpSrv.URL + path)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, raw
}

// ---------------------------------------------------------------------------------------------------------
// SEC-02 / SEC-04 / SEC-09: sign-up, demo login, information exposure
// ---------------------------------------------------------------------------------------------------------

func TestIntegrationSignupIsClosedByDefaultAndNeverGrantsMoreThanViewer(t *testing.T) {
	closed := setupIntegrationEnv(t)
	email := fmt.Sprintf("visitor-%d@example.com", time.Now().UnixNano())
	body := map[string]string{"email": email, "password": "long-enough-password", "name": "Visitor"}

	resp, raw := closed.doJSON(t, http.MethodPost, "/v1/auth/register", "", "", body)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("registration must be disabled unless ALLOW_SIGNUP=true, got %d: %s", resp.StatusCode, raw)
	}

	open := setupIntegrationEnv(t, withCfg(func(c *config.Config) { c.AllowSignup = true }))
	t.Cleanup(func() {
		_, _ = open.srv.Pool.Exec(context.Background(), "DELETE FROM users WHERE email = $1", email)
	})
	resp, raw = open.doJSON(t, http.MethodPost, "/v1/auth/register", "", "", body)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("registration with ALLOW_SIGNUP=true failed (%d): %s", resp.StatusCode, raw)
	}
	var reg struct {
		User struct {
			Role string `json:"role"`
		} `json:"user"`
		AccessToken string `json:"accessToken"`
	}
	_ = json.Unmarshal(raw, &reg)
	if reg.User.Role != "viewer" {
		t.Fatalf("self-registered account must be a viewer, got %q", reg.User.Role)
	}

	// The first link of the old exploit chain: a freshly registered account triggering a run.
	suiteID := open.mustCreateSuite(t, nil)
	resp, _ = open.doJSON(t, http.MethodPost, "/v1/suites/"+suiteID+"/runs", reg.AccessToken, "", map[string]any{})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("a self-registered viewer must not trigger runs, got %d", resp.StatusCode)
	}
	resp, _ = open.doJSON(t, http.MethodPost, "/v1/auth/register", "", "", body)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("duplicate email should be 409, got %d", resp.StatusCode)
	}
}

func TestIntegrationDemoLoginAndDemoTargetExistOnlyInDemoMode(t *testing.T) {
	prod := setupIntegrationEnv(t)
	resp, _ := prod.doJSON(t, http.MethodPost, "/v1/auth/demo-login", "", "", map[string]string{"role": "owner"})
	if resp.StatusCode == http.StatusOK {
		t.Fatal("demo login must not exist when AUTO_SEED is off")
	}
	if code, _ := prod.rawGet(t, "/demo-target"); code == http.StatusOK {
		t.Fatal("/demo-target must not be served when AUTO_SEED is off")
	}

	demoEnv := setupIntegrationEnv(t, withCfg(func(c *config.Config) { c.AutoSeed = true }))
	resp, raw := demoEnv.doJSON(t, http.MethodPost, "/v1/auth/demo-login", "", "", map[string]string{"role": "reviewer"})
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"role":"reviewer"`) {
		t.Fatalf("demo login in demo mode failed (%d): %s", resp.StatusCode, raw)
	}
	resp, _ = demoEnv.doJSON(t, http.MethodPost, "/v1/auth/demo-login", "", "", map[string]string{"role": "admin"})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("demo login for a role without a demo account should be 400, got %d", resp.StatusCode)
	}
	if code, _ := demoEnv.rawGet(t, "/demo-target"); code != http.StatusOK {
		t.Fatalf("/demo-target should be served in demo mode, got %d", code)
	}
}

func TestIntegrationInternalDetailsNeedAuthentication(t *testing.T) {
	env := setupIntegrationEnv(t)

	code, raw := env.rawGet(t, "/health")
	if code != 200 {
		t.Fatalf("health: %d %s", code, raw)
	}
	for _, leaked := range []string{env.srv.Store.Bucket, "jetstream", "onlineWorkers", "messages"} {
		if strings.Contains(string(raw), leaked) {
			t.Fatalf("public /health must not expose %q: %s", leaked, raw)
		}
	}
	if code, _ := env.rawGet(t, "/v1/system/status"); code != http.StatusUnauthorized {
		t.Fatalf("/v1/system/status must require authentication, got %d", code)
	}
	resp, raw := env.doJSON(t, http.MethodGet, "/v1/system/status", env.viewTok, "", nil)
	if resp.StatusCode != 200 || !strings.Contains(string(raw), "jetstream") {
		t.Fatalf("authenticated system status failed: %d %s", resp.StatusCode, raw)
	}

	// The audit trail lists every operator's e-mail address.
	for name, tok := range map[string]string{"viewer": env.viewTok, "reviewer": env.revTok} {
		resp, _ := env.doJSON(t, http.MethodGet, "/v1/audit-logs", tok, "", nil)
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("%s must not read audit logs, got %d", name, resp.StatusCode)
		}
	}
	resp, _ = env.doJSON(t, http.MethodGet, "/v1/audit-logs", env.ownerTok, "", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("owner should read audit logs, got %d", resp.StatusCode)
	}

	// A token in the query string is never accepted: URLs end up in logs.
	for _, path := range []string{"/v1/suites", "/v1/events/stream"} {
		if code, _ := env.rawGet(t, path+"?token="+env.ownerTok); code != http.StatusUnauthorized {
			t.Fatalf("?token= must not authenticate %s, got %d", path, code)
		}
	}

	// Malformed identifiers are client errors, not database errors echoed back.
	resp, raw = env.doJSON(t, http.MethodGet, "/v1/runs?suiteId=not-a-uuid", env.viewTok, "", nil)
	if resp.StatusCode != http.StatusBadRequest || strings.Contains(string(raw), "SQLSTATE") {
		t.Fatalf("invalid suiteId should be a clean 400, got %d %s", resp.StatusCode, raw)
	}
}

// ---------------------------------------------------------------------------------------------------------
// SEC-01 / SEC-05: SSRF through suite targets, run overrides and webhooks
// ---------------------------------------------------------------------------------------------------------

func TestIntegrationSSRFDestinationsAreRejectedEverywhere(t *testing.T) {
	env := setupIntegrationEnv(t)
	ctx := context.Background()

	create := func(overrides map[string]any) (int, string) {
		payload := map[string]any{
			"name":          fmt.Sprintf("SSRF probe %d", time.Now().UnixNano()),
			"targetBaseUrl": env.httpSrv.URL,
			"steps":         []map[string]string{{"action": "goto", "target": "{{baseUrl}}/"}},
		}
		for k, v := range overrides {
			payload[k] = v
		}
		resp, raw := env.doJSON(t, http.MethodPost, "/v1/suites", env.ownerTok, "", payload)
		if resp.StatusCode == 201 {
			var out struct {
				Suite struct {
					ID string `json:"id"`
				} `json:"suite"`
			}
			_ = json.Unmarshal(raw, &out)
			_, _ = env.srv.Pool.Exec(ctx, "DELETE FROM suites WHERE id = $1", out.Suite.ID)
		}
		return resp.StatusCode, string(raw)
	}

	badSuites := map[string]map[string]any{
		"file target":            {"targetBaseUrl": "file:///etc"},
		"metadata target":        {"targetBaseUrl": "http://169.254.169.254/latest/meta-data"},
		"private target":         {"targetBaseUrl": "http://10.0.0.5:9000"},
		"other loopback target":  {"targetBaseUrl": "http://127.0.0.2:8222"},
		"ipv6 loopback target":   {"targetBaseUrl": "http://[::1]:9000"},
		"internal webhook":       {"webhookUrl": "http://192.168.1.10/hook"},
		"non-http webhook":       {"webhookUrl": "gopher://example.com/x"},
		"absolute goto internal": {"steps": []map[string]string{{"action": "goto", "target": "http://172.16.0.9/admin"}}},
		"absolute goto file":     {"steps": []map[string]string{{"action": "goto", "target": "file:///proc/self/environ"}}},
		"baseUrl in dataset": {"dataset": []map[string]any{
			{"name": "evil", "vars": map[string]string{"baseUrl": "http://169.254.169.254"}},
		}},
	}
	for name, overrides := range badSuites {
		if code, raw := create(overrides); code != http.StatusBadRequest {
			t.Errorf("%s: expected 400, got %d: %s", name, code, raw)
		}
	}

	suiteID := env.mustCreateSuite(t, nil)
	countRuns := func() int {
		var n int
		_ = env.srv.Pool.QueryRow(ctx, "SELECT COUNT(*)::int FROM runs WHERE suite_id = $1", suiteID).Scan(&n)
		return n
	}

	// A reviewer can no longer redirect a suite at all...
	resp, raw := env.doJSON(t, http.MethodPost, "/v1/suites/"+suiteID+"/runs", env.revTok, "", map[string]any{
		"targetOverrideUrl": "https://example.com",
	})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("reviewer targetOverrideUrl should be 403, got %d: %s", resp.StatusCode, raw)
	}
	// ...the baseUrl variable cannot be overridden by anyone...
	for _, tok := range []string{env.revTok, env.ownerTok} {
		resp, raw = env.doJSON(t, http.MethodPost, "/v1/suites/"+suiteID+"/runs", tok, "", map[string]any{
			"varOverrides": map[string]string{"baseUrl": "http://169.254.169.254"},
		})
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("varOverrides.baseUrl should be 400, got %d: %s", resp.StatusCode, raw)
		}
	}
	// ...and an admin's override still has to pass the guard.
	for _, target := range []string{"file:///etc/passwd", "http://[::1]:9000", "http://169.254.169.254", "http://10.1.2.3"} {
		resp, raw = env.doJSON(t, http.MethodPost, "/v1/suites/"+suiteID+"/runs", env.ownerTok, "", map[string]any{
			"targetOverrideUrl": target,
		})
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("owner targetOverrideUrl %q should be 400, got %d: %s", target, resp.StatusCode, raw)
		}
	}
	// A syntactically broken body is not silently treated as "run with defaults".
	req, _ := http.NewRequest(http.MethodPost, env.httpSrv.URL+"/v1/suites/"+suiteID+"/runs", strings.NewReader(`{"gitBranch": `))
	req.Header.Set("Authorization", "Bearer "+env.revTok)
	badResp, err := env.client.Do(req)
	if err != nil {
		t.Fatalf("malformed trigger request: %v", err)
	}
	badResp.Body.Close()
	if badResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("malformed JSON should be 400, got %d", badResp.StatusCode)
	}
	if n := countRuns(); n != 0 {
		t.Fatalf("rejected triggers must not create runs, found %d", n)
	}

	// Suites stored before the guard existed (or edited directly in the database) are re-checked when used.
	if _, err := env.srv.Pool.Exec(ctx,
		"UPDATE suites SET target_base_url = 'http://169.254.169.254', webhook_url = 'http://10.0.0.1/hook' WHERE id = $1", suiteID); err != nil {
		t.Fatalf("plant legacy URLs: %v", err)
	}
	resp, raw = env.doJSON(t, http.MethodPost, "/v1/suites/"+suiteID+"/runs", env.revTok, "", map[string]any{})
	if resp.StatusCode != http.StatusBadRequest || countRuns() != 0 {
		t.Fatalf("legacy internal target must be refused at trigger time, got %d: %s", resp.StatusCode, raw)
	}
	resp, raw = env.doJSON(t, http.MethodPost, "/v1/suites/"+suiteID+"/webhooks/test", env.ownerTok, "", nil)
	if resp.StatusCode != 200 || !strings.Contains(string(raw), `"status":"failed"`) || !strings.Contains(string(raw), "blocked") {
		t.Fatalf("webhook to an internal address must be blocked, got %d: %s", resp.StatusCode, raw)
	}
}

func TestIntegrationStrictGuardBlocksLoopbackAndWebhookRedirects(t *testing.T) {
	// 1. Production default: nothing allow-listed, so even the loopback test server is refused.
	strict := setupIntegrationEnv(t, withStrictGuard())
	resp, raw := strict.doJSON(t, http.MethodPost, "/v1/suites", strict.ownerTok, "", map[string]any{
		"name":          "strict",
		"targetBaseUrl": strict.httpSrv.URL,
		"steps":         []map[string]string{{"action": "goto", "target": "{{baseUrl}}/"}},
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("loopback target must be rejected without an allow-list entry, got %d: %s", resp.StatusCode, raw)
	}

	// 2. A permitted webhook that answers with a redirect into the internal network is not followed.
	env := setupIntegrationEnv(t)
	var internalHits int
	var mu sync.Mutex
	internal := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		internalHits++
		mu.Unlock()
		w.WriteHeader(200)
	}))
	internal.Start()
	defer internal.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Same machine, but through a hostname that is not on the allow-list.
		http.Redirect(w, r, strings.Replace(internal.URL, "127.0.0.1", "localhost", 1), http.StatusTemporaryRedirect)
	}))
	defer redirector.Close()

	suiteID := env.mustCreateSuite(t, map[string]any{"webhookUrl": redirector.URL})
	resp, raw = env.doJSON(t, http.MethodPost, "/v1/suites/"+suiteID+"/webhooks/test", env.ownerTok, "", nil)
	if resp.StatusCode != 200 || !strings.Contains(string(raw), `"status":"failed"`) {
		t.Fatalf("redirected webhook should be reported as failed, got %d: %s", resp.StatusCode, raw)
	}
	mu.Lock()
	hits := internalHits
	mu.Unlock()
	if hits != 0 {
		t.Fatalf("webhook client followed a redirect to a non-allow-listed internal host (%d hits)", hits)
	}
}

// ---------------------------------------------------------------------------------------------------------
// SEC-03: screenshots are served only through signed, expiring URLs
// ---------------------------------------------------------------------------------------------------------

func TestIntegrationArtifactsNeedAValidSignedURL(t *testing.T) {
	env := setupIntegrationEnv(t)
	ctx := context.Background()

	suiteID := env.mustCreateSuite(t, nil)
	runID := env.mustTrigger(t, suiteID, map[string]any{})
	job := env.getRun(t, runID).Jobs[0]

	png := []byte("PNG_PRIVATE_SCREENSHOT")
	key := fmt.Sprintf("runs/%s/%s/actual.png", runID, job.ShardKey)
	if err := env.srv.Store.PutBytes(ctx, key, png, "image/png"); err != nil {
		t.Fatalf("put artifact: %v", err)
	}
	if code, out := env.worker(t, "/v1/internal/jobs/"+job.ID+"/complete", map[string]any{
		"status": "failed", "actualS3Key": key, "errorMessage": "boom",
	}); code != 200 {
		t.Fatalf("complete: %d %v", code, out)
	}

	// The predictable, unsigned URL that used to be public.
	if code, _ := env.rawGet(t, "/v1/artifacts/"+key); code != http.StatusUnauthorized {
		t.Fatalf("unsigned artifact URL must be refused, got %d", code)
	}

	signed := env.getRun(t, runID).Jobs[0].ActualURL
	if !strings.HasPrefix(signed, "/v1/artifacts/"+key+"?") {
		t.Fatalf("API should hand out a signed URL for the screenshot, got %q", signed)
	}
	code, body := env.rawGet(t, signed)
	if code != 200 || !bytes.Equal(body, png) {
		t.Fatalf("signed URL should serve the image, got %d %q", code, body)
	}

	// Tampering with any part invalidates it.
	sigIdx := strings.Index(signed, "&sig=") + len("&sig=")
	flipped := signed[:sigIdx] + flipHex(signed[sigIdx:sigIdx+1]) + signed[sigIdx+1:]
	if code, _ := env.rawGet(t, flipped); code != http.StatusForbidden {
		t.Fatalf("tampered signature must be refused, got %d", code)
	}
	otherKey := fmt.Sprintf("runs/%s/%s/diff.png", runID, job.ShardKey)
	_ = env.srv.Store.PutBytes(ctx, otherKey, []byte("OTHER"), "image/png")
	reused := strings.Replace(signed, key, otherKey, 1)
	if code, _ := env.rawGet(t, reused); code != http.StatusForbidden {
		t.Fatalf("a signature must not be transferable to another key, got %d", code)
	}
	expIdx := strings.Index(signed, "?exp=") + len("?exp=")
	stale := signed[:expIdx] + "1700000000" + signed[strings.Index(signed, "&sig="):]
	if code, _ := env.rawGet(t, stale); code != http.StatusForbidden {
		t.Fatalf("changing the expiry must invalidate the signature, got %d", code)
	}

	// Only run artifacts and baselines are addressable at all.
	if code, _ := env.rawGet(t, "/v1/artifacts/secrets/config.json?exp=9999999999&sig=00"); code != http.StatusBadRequest {
		t.Fatalf("keys outside runs/ and baselines/ must be rejected, got %d", code)
	}
}

func flipHex(c string) string {
	if c == "0" {
		return "1"
	}
	return "0"
}

// ---------------------------------------------------------------------------------------------------------
// BUG-03 / BUG-18 / BUG-23: job state machine and idempotent worker callbacks
// ---------------------------------------------------------------------------------------------------------

func TestIntegrationJobStateMachineIsIdempotent(t *testing.T) {
	env := setupIntegrationEnv(t)
	ctx := context.Background()

	suiteID := env.mustCreateSuite(t, nil)
	runID := env.mustTrigger(t, suiteID, map[string]any{})
	job := env.getRun(t, runID).Jobs[0]
	base := "/v1/internal/jobs/" + job.ID

	// --- /start --------------------------------------------------------------------------------------
	if code, out := env.worker(t, base+"/start", map[string]any{"workerId": "w1"}); code != 200 || out["skip"] != false {
		t.Fatalf("first /start should begin the job: %d %v", code, out)
	}
	if code, out := env.worker(t, base+"/start", map[string]any{"workerId": "w2"}); code != 200 || out["skip"] != true {
		t.Fatalf("a duplicate delivery to another worker must be told to skip: %d %v", code, out)
	}
	if got := env.jobField(t, job.ID, "worker_id"); got != "w1" {
		t.Fatalf("duplicate /start stole the job: worker_id=%q", got)
	}
	if code, out := env.worker(t, base+"/start", map[string]any{"workerId": "w1"}); code != 200 || out["skip"] != false {
		t.Fatalf("the owning worker repeating /start should be accepted: %d %v", code, out)
	}
	if code, out := env.worker(t, base+"/heartbeat", map[string]any{"workerId": "w1"}); code != 200 || out["alive"] != true {
		t.Fatalf("owner heartbeat should renew the lease: %d %v", code, out)
	}
	if code, out := env.worker(t, base+"/heartbeat", map[string]any{"workerId": "w2"}); code != 200 || out["alive"] != false {
		t.Fatalf("a foreign heartbeat must not renew the lease: %d %v", code, out)
	}

	// A worker that gives the job back (shutdown, infrastructure error) frees it for anyone at once; nobody
	// else can release it.
	if code, out := env.worker(t, base+"/release", map[string]any{"workerId": "w2"}); code != 200 || out["released"] != false {
		t.Fatalf("a foreign worker must not release the job: %d %v", code, out)
	}
	if code, out := env.worker(t, base+"/release", map[string]any{"workerId": "w1"}); code != 200 || out["released"] != true {
		t.Fatalf("owner release failed: %d %v", code, out)
	}
	if got := env.jobField(t, job.ID, "status"); got != "queued" {
		t.Fatalf("released job should be queued, got %q", got)
	}
	if code, out := env.worker(t, base+"/start", map[string]any{"workerId": "w1"}); code != 200 || out["skip"] != false {
		t.Fatalf("a released job must be startable: %d %v", code, out)
	}

	// A dead worker's job (lease expired) is taken over by whoever receives the redelivery.
	if _, err := env.srv.Pool.Exec(ctx, "UPDATE job_executions SET lease_expires_at = NOW() - INTERVAL '5 minutes' WHERE id = $1", job.ID); err != nil {
		t.Fatal(err)
	}
	if code, out := env.worker(t, base+"/start", map[string]any{"workerId": "w2"}); code != 200 || out["skip"] != false {
		t.Fatalf("expired lease should allow takeover: %d %v", code, out)
	}
	if got := env.jobField(t, job.ID, "worker_id"); got != "w2" {
		t.Fatalf("takeover did not record the new worker: %q", got)
	}

	// --- /complete -----------------------------------------------------------------------------------
	actKey := fmt.Sprintf("runs/%s/%s/actual.png", runID, job.ShardKey)
	_ = env.srv.Store.PutBytes(ctx, actKey, []byte("PNG_ACTUAL"), "image/png")

	if code, _ := env.worker(t, base+"/complete", map[string]any{"status": "error"}); code != http.StatusBadRequest {
		t.Fatalf("unknown status must be rejected, got %d", code)
	}
	if code, _ := env.worker(t, base+"/complete", map[string]any{"status": "passed", "actualS3Key": "baselines/" + suiteID + "/x.png"}); code != http.StatusBadRequest {
		t.Fatalf("artifact key outside the job's run must be rejected, got %d", code)
	}
	if got := env.jobField(t, job.ID, "status"); got != "running" {
		t.Fatalf("rejected reports must not change the job, status=%q", got)
	}
	if code, _ := env.worker(t, "/v1/internal/jobs/00000000-0000-4000-8000-000000000000/complete", map[string]any{"status": "passed"}); code != http.StatusNotFound {
		t.Fatalf("unknown job should be 404, got %d", code)
	}
	if code, _ := env.worker(t, "/v1/internal/jobs/not-a-uuid/complete", map[string]any{"status": "passed"}); code != http.StatusNotFound {
		t.Fatalf("malformed job id should be 404, got %d", code)
	}

	diffReport := map[string]any{"status": "visual_diff", "actualS3Key": actKey, "diffRatioPct": 4.2, "workerId": "w2"}
	if code, out := env.worker(t, base+"/complete", diffReport); code != 200 || out["ignored"] == true {
		t.Fatalf("first /complete should be applied: %d %v", code, out)
	}
	if v := env.getRun(t, runID); v.Run.Status != "failed" || v.Jobs[0].Status != "visual_diff" {
		t.Fatalf("unexpected state after visual_diff: run=%s job=%s", v.Run.Status, v.Jobs[0].Status)
	}

	// A reviewer approves the diff; then the worker's old report is delivered again. This sequence used to
	// flip the job back to visual_diff and the run back to failed while the baseline was already the new image.
	if resp, raw := env.doJSON(t, http.MethodPost, "/v1/jobs/"+job.ID+"/approve-baseline", env.revTok, "", map[string]string{"note": "ok"}); resp.StatusCode != 200 {
		t.Fatalf("approve failed: %d %s", resp.StatusCode, raw)
	}
	if code, out := env.worker(t, base+"/complete", diffReport); code != 200 || out["ignored"] != true {
		t.Fatalf("replayed /complete must be acknowledged and ignored: %d %v", code, out)
	}
	if v := env.getRun(t, runID); v.Run.Status != "passed" || v.Jobs[0].Status != "passed" {
		t.Fatalf("replayed /complete reverted an approved job: run=%s job=%s", v.Run.Status, v.Jobs[0].Status)
	}
	if code, out := env.worker(t, base+"/start", map[string]any{"workerId": "w3"}); code != 200 || out["skip"] != true {
		t.Fatalf("/start on a finished job must skip: %d %v", code, out)
	}
	if got := env.jobField(t, job.ID, "status"); got != "passed" {
		t.Fatalf("/start on a finished job moved it to %q", got)
	}

	// --- cancellation --------------------------------------------------------------------------------
	run2 := env.mustTrigger(t, suiteID, map[string]any{})
	job2 := env.getRun(t, run2).Jobs[0]
	base2 := "/v1/internal/jobs/" + job2.ID
	if code, out := env.worker(t, base2+"/start", map[string]any{"workerId": "w1"}); code != 200 || out["skip"] != false {
		t.Fatalf("start job2: %d %v", code, out)
	}
	if resp, raw := env.doJSON(t, http.MethodPost, "/v1/runs/"+run2+"/cancel", env.revTok, "", nil); resp.StatusCode != 200 {
		t.Fatalf("cancel: %d %s", resp.StatusCode, raw)
	}
	if code, out := env.worker(t, base2+"/heartbeat", map[string]any{"workerId": "w1"}); code != 200 || out["alive"] != false {
		t.Fatalf("heartbeat after cancel must tell the worker to stop: %d %v", code, out)
	}
	if code, out := env.worker(t, base2+"/complete", map[string]any{"status": "passed", "workerId": "w1"}); code != 200 || out["ignored"] != true {
		t.Fatalf("late /complete after cancel must be ignored: %d %v", code, out)
	}
	if code, out := env.worker(t, base2+"/start", map[string]any{"workerId": "w4"}); code != 200 || out["skip"] != true || out["cancelled"] != true {
		t.Fatalf("/start after cancel must skip: %d %v", code, out)
	}
	if v := env.getRun(t, run2); v.Run.Status != "cancelled" || v.Jobs[0].Status != "cancelled" {
		t.Fatalf("cancelled run was modified by late worker calls: run=%s job=%s", v.Run.Status, v.Jobs[0].Status)
	}
}

// ---------------------------------------------------------------------------------------------------------
// BUG-07 / BUG-17: first baseline is created by the control plane, only from a passed job
// ---------------------------------------------------------------------------------------------------------

func TestIntegrationBaselineBootstrapOnlyFromPassedJobs(t *testing.T) {
	env := setupIntegrationEnv(t)
	ctx := context.Background()

	suiteID := env.mustCreateSuite(t, nil)
	baselineCount := func() (rows, versions int) {
		_ = env.srv.Pool.QueryRow(ctx, "SELECT COUNT(*)::int FROM visual_baselines WHERE suite_id = $1", suiteID).Scan(&rows)
		_ = env.srv.Pool.QueryRow(ctx, "SELECT COUNT(*)::int FROM baseline_versions WHERE suite_id = $1", suiteID).Scan(&versions)
		return
	}

	// Run 1 fails functionally (the page was an error page). Its screenshot must not become the baseline.
	run1 := env.mustTrigger(t, suiteID, map[string]any{})
	job1 := env.getRun(t, run1).Jobs[0]
	key1 := fmt.Sprintf("runs/%s/%s/actual.png", run1, job1.ShardKey)
	_ = env.srv.Store.PutBytes(ctx, key1, []byte("PNG_OF_A_500_PAGE"), "image/png")
	if code, out := env.worker(t, "/v1/internal/jobs/"+job1.ID+"/complete", map[string]any{
		"status": "failed", "actualS3Key": key1, "errorMessage": "Navigation returned HTTP 500", "width": 1280, "height": 800,
	}); code != 200 || out["baselineBootstrapped"] == true {
		t.Fatalf("failed job must not bootstrap: %d %v", code, out)
	}
	if rows, versions := baselineCount(); rows != 0 || versions != 0 {
		t.Fatalf("a failed job created a baseline (rows=%d versions=%d)", rows, versions)
	}
	for obj := range env.srv.Store.Client.ListObjects(ctx, env.srv.Store.Bucket, minio.ListObjectsOptions{Prefix: "baselines/" + suiteID + "/", Recursive: true}) {
		t.Fatalf("baseline object %s exists although no job has passed (err=%v)", obj.Key, obj.Err)
	}
	// And a reviewer cannot promote it by hand either.
	if resp, raw := env.doJSON(t, http.MethodPost, "/v1/jobs/"+job1.ID+"/approve-baseline", env.revTok, "", nil); resp.StatusCode != http.StatusConflict {
		t.Fatalf("approving a failed job should be 409, got %d: %s", resp.StatusCode, raw)
	}

	// A passed job whose screenshot object is missing: the copy error must surface (500 → the worker
	// retries), and no half-created baseline may remain.
	run2 := env.mustTrigger(t, suiteID, map[string]any{})
	job2 := env.getRun(t, run2).Jobs[0]
	missing := fmt.Sprintf("runs/%s/%s/actual.png", run2, job2.ShardKey)
	if code, _ := env.worker(t, "/v1/internal/jobs/"+job2.ID+"/complete", map[string]any{"status": "passed", "actualS3Key": missing}); code != http.StatusInternalServerError {
		t.Fatalf("bootstrap from a missing object must fail loudly, got %d", code)
	}
	if rows, versions := baselineCount(); rows != 0 || versions != 0 {
		t.Fatalf("failed bootstrap left baseline rows behind (rows=%d versions=%d)", rows, versions)
	}
	if got := env.jobField(t, job2.ID, "status"); got != "queued" {
		t.Fatalf("a /complete that failed must leave the job untouched, status=%q", got)
	}

	// Two first runs finish the same shard at the same moment. Exactly one v1 must result, and the
	// stored image and the database row must describe the same screenshot.
	run3 := env.mustTrigger(t, suiteID, map[string]any{})
	job3 := env.getRun(t, run3).Jobs[0]
	keyA := missing
	keyB := fmt.Sprintf("runs/%s/%s/actual.png", run3, job3.ShardKey)
	_ = env.srv.Store.PutBytes(ctx, keyA, []byte("PNG_FROM_RUN_A"), "image/png")
	_ = env.srv.Store.PutBytes(ctx, keyB, []byte("PNG_FROM_RUN_B"), "image/png")

	var wg sync.WaitGroup
	boot := make([]bool, 2)
	for i, c := range []struct{ jobID, key string }{{job2.ID, keyA}, {job3.ID, keyB}} {
		wg.Add(1)
		go func(i int, jobID, key string) {
			defer wg.Done()
			code, out := env.worker(t, "/v1/internal/jobs/"+jobID+"/complete", map[string]any{
				"status": "passed", "actualS3Key": key, "width": 1280, "height": 2400,
			})
			if code != 200 {
				t.Errorf("concurrent complete %d: %d %v", i, code, out)
			}
			boot[i] = out["baselineBootstrapped"] == true
		}(i, c.jobID, c.key)
	}
	wg.Wait()
	if boot[0] == boot[1] {
		t.Fatalf("exactly one of two concurrent first runs must bootstrap, got %v", boot)
	}
	if rows, versions := baselineCount(); rows != 1 || versions != 1 {
		t.Fatalf("expected exactly one baseline and one version, got rows=%d versions=%d", rows, versions)
	}
	want := []byte("PNG_FROM_RUN_A")
	if boot[1] {
		want = []byte("PNG_FROM_RUN_B")
	}
	v1Key := env.currentBaselineKey(t, suiteID, job3.ShardKey)
	v1, _, err := env.srv.Store.GetBytes(ctx, v1Key)
	if err != nil || !bytes.Equal(v1, want) {
		t.Fatalf("baseline v1 does not match the bootstrapping job: %q err=%v", v1, err)
	}

	// The stored size is the screenshot's (full page), not the viewport's 1280x800.
	var w, h int
	_ = env.srv.Pool.QueryRow(ctx, "SELECT width, height FROM baseline_versions WHERE suite_id = $1", suiteID).Scan(&w, &h)
	if w != 1280 || h != 2400 {
		t.Fatalf("baseline should record the image size 1280x2400, got %dx%d", w, h)
	}

	// The next job is told to compare against that baseline when it starts.
	run4 := env.mustTrigger(t, suiteID, map[string]any{})
	job4 := env.getRun(t, run4).Jobs[0]
	code, out := env.worker(t, "/v1/internal/jobs/"+job4.ID+"/start", map[string]any{"workerId": "w1"})
	if code != 200 || out["baselineS3Key"] != v1Key {
		t.Fatalf("/start should return the current baseline %q, got %d %v", v1Key, code, out)
	}
}

// ---------------------------------------------------------------------------------------------------------
// BUG-10 / BUG-23: retry keeps the run's inputs; overrides apply to the implicit default row
// ---------------------------------------------------------------------------------------------------------

func TestIntegrationRetryFailedKeepsVarOverrides(t *testing.T) {
	env := setupIntegrationEnv(t)

	suiteID := env.mustCreateSuite(t, map[string]any{
		"steps":   []map[string]string{{"action": "goto", "target": "{{baseUrl}}/page?variant={{variant}}"}},
		"dataset": []map[string]any{{"name": "Pro", "vars": map[string]string{"variant": "stable"}}},
	})
	runID := env.mustTrigger(t, suiteID, map[string]any{"varOverrides": map[string]string{"variant": "regression"}})
	job := env.getRun(t, runID).Jobs[0]
	if job.RowVars["variant"] != "regression" {
		t.Fatalf("override not applied to the first run: %v", job.RowVars)
	}
	if code, out := env.worker(t, "/v1/internal/jobs/"+job.ID+"/complete", map[string]any{"status": "failed", "errorMessage": "x"}); code != 200 {
		t.Fatalf("complete: %d %v", code, out)
	}

	resp, raw := env.doJSON(t, http.MethodPost, "/v1/runs/"+runID+"/retry-failed", env.revTok, "", nil)
	if resp.StatusCode != 202 {
		t.Fatalf("retry-failed: %d %s", resp.StatusCode, raw)
	}
	var retry struct {
		RunID string `json:"runId"`
	}
	_ = json.Unmarshal(raw, &retry)
	retried := env.getRun(t, retry.RunID).Jobs[0]
	if retried.RowVars["variant"] != "regression" {
		t.Fatalf("retry dropped the run's varOverrides: got %v, want variant=regression", retried.RowVars)
	}
	var target string
	_ = env.srv.Pool.QueryRow(context.Background(),
		"SELECT message_json->'steps'->0->>'target' FROM job_executions WHERE id = $1", retried.ID).Scan(&target)
	if !strings.HasSuffix(target, "variant=regression") {
		t.Fatalf("retried job would navigate to %q", target)
	}

	// A suite without dataset rows runs one implicit "default" row; overrides must reach it too.
	noRows := env.mustCreateSuite(t, map[string]any{
		"steps":   []map[string]string{{"action": "goto", "target": "{{baseUrl}}/page?variant={{variant}}"}},
		"dataset": []map[string]any{{"name": "seed", "vars": map[string]string{"variant": "stable"}}},
	})
	if _, err := env.srv.Pool.Exec(context.Background(), "UPDATE suites SET dataset_json = '[]'::jsonb WHERE id = $1", noRows); err != nil {
		t.Fatal(err)
	}
	run2 := env.mustTrigger(t, noRows, map[string]any{"varOverrides": map[string]string{"variant": "canary"}})
	if got := env.getRun(t, run2).Jobs[0].RowVars["variant"]; got != "canary" {
		t.Fatalf("override ignored for a suite with an empty dataset: %q", got)
	}
}

// ---------------------------------------------------------------------------------------------------------
// BUG-04: nothing stays queued or running forever
// ---------------------------------------------------------------------------------------------------------

func TestIntegrationReaperResolvesStuckJobs(t *testing.T) {
	env := setupIntegrationEnv(t, withCfg(func(c *config.Config) {
		c.JobLeaseSec = 30
		c.JobMaxRuntimeSec = 600
		c.JobOrphanGraceSec = 60
		c.JobQueuedRepublishSec = 300
		c.JobMaxPublishes = 2
	}))
	ctx := context.Background()

	var hookMu sync.Mutex
	var hooks []string
	hookSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		hookMu.Lock()
		hooks = append(hooks, string(raw))
		hookMu.Unlock()
		w.WriteHeader(200)
	}))
	defer hookSrv.Close()

	suiteID := env.mustCreateSuite(t, map[string]any{"webhookUrl": hookSrv.URL})
	counters := func() (reaped map[string]float64, failed float64) {
		reaped = map[string]float64{}
		for _, action := range []string{"published", "timed_out", "requeued", "failed"} {
			reaped[action] = env.metric(t, `specwatch_jobs_reaped_total{action="`+action+`"}`)
		}
		return reaped, env.metric(t, `specwatch_jobs_finished_total{status="failed"}`)
	}
	reapedBefore, failedBefore := counters()
	reap := func() {
		t.Helper()
		if _, err := env.srv.ReapOnce(ctx); err != nil {
			t.Fatalf("ReapOnce: %v", err)
		}
	}
	setJob := func(jobID, assignment string) {
		t.Helper()
		if _, err := env.srv.Pool.Exec(ctx, "UPDATE job_executions SET "+assignment+" WHERE id = $1", jobID); err != nil {
			t.Fatalf("update job: %v", err)
		}
	}

	// --- 1. outbox: the publish after commit never happened -------------------------------------------
	runA := env.mustTrigger(t, suiteID, map[string]any{})
	jobA := env.getRun(t, runA).Jobs[0]
	// Recreate the state "committed, never published": no message in the stream, and a job id JetStream has
	// never seen (re-using the id would be dropped by the 2-minute duplicate window, which is exactly what
	// protects a publish whose acknowledgement was lost).
	env.purgeStream(t)
	var freshID string
	if err := env.srv.Pool.QueryRow(ctx, `
		UPDATE job_executions
		SET id = gen_random_uuid(), last_published_at = NULL, created_at = NOW() - INTERVAL '1 minute'
		WHERE id = $1 RETURNING id`, jobA.ID).Scan(&freshID); err != nil {
		t.Fatalf("re-key job: %v", err)
	}
	setJob(freshID, "message_json = jsonb_set(message_json, '{jobId}', to_jsonb(id::text))")
	jobA.ID = freshID
	before := env.streamMessages(t)
	reap()
	if got := env.streamMessages(t); got != before+1 {
		t.Fatalf("reaper should have published the unpublished job: stream went from %d to %d messages", before, got)
	}
	if env.jobField(t, jobA.ID, "last_published_at") == "" {
		t.Fatal("published job was not marked as published")
	}
	reap()
	if got := env.streamMessages(t); got != before+1 {
		t.Fatalf("a published job must not be published again on the next tick (%d messages)", got)
	}

	// --- 2. stranded: published long ago, but the stream no longer holds the message --------------------
	setJob(jobA.ID, "last_published_at = NOW() - INTERVAL '1 hour'")
	reap() // the consumer still has this job's message pending → a slow queue, not a lost message
	if got := env.jobField(t, jobA.ID, "publish_count"); got != "1" {
		t.Fatalf("a job waiting behind a non-empty queue must be left alone, publish_count=%s", got)
	}
	env.purgeStream(t)
	reap()
	if got := env.jobField(t, jobA.ID, "publish_count"); got != "2" {
		t.Fatalf("a queued job whose message was lost should be republished, publish_count=%s", got)
	}
	if got := env.streamMessages(t); got != 1 {
		t.Fatalf("expected the republished message in the stream, found %d", got)
	}

	// --- 3. orphaned: the worker died mid-job and nobody took over -------------------------------------
	if code, out := env.worker(t, "/v1/internal/jobs/"+jobA.ID+"/start", map[string]any{"workerId": "doomed"}); code != 200 || out["skip"] != false {
		t.Fatalf("start: %d %v", code, out)
	}
	reap()
	if got := env.jobField(t, jobA.ID, "status"); got != "running" {
		t.Fatalf("a job with a live lease must not be touched, status=%s", got)
	}
	// Lease expired an hour ago; the publish budget (2) is already used up, so the job is failed.
	setJob(jobA.ID, "lease_expires_at = NOW() - INTERVAL '1 hour'")
	reap()
	if got := env.jobField(t, jobA.ID, "status"); got != "failed" {
		t.Fatalf("an abandoned job out of publish budget should be failed, status=%s", got)
	}
	if msg := env.jobField(t, jobA.ID, "error_message"); !strings.Contains(msg, "worker lost") {
		t.Fatalf("unexpected error message %q", msg)
	}
	if v := env.getRun(t, runA); v.Run.Status != "failed" || v.Run.FailedJobs != 1 {
		t.Fatalf("run should be rolled up to failed, got %+v", v.Run)
	}

	// With budget left, an abandoned job goes back to the queue with a fresh message instead.
	runB := env.mustTrigger(t, suiteID, map[string]any{})
	jobB := env.getRun(t, runB).Jobs[0]
	env.worker(t, "/v1/internal/jobs/"+jobB.ID+"/start", map[string]any{"workerId": "doomed"})
	setJob(jobB.ID, "lease_expires_at = NOW() - INTERVAL '1 hour'")
	env.purgeStream(t)
	reap()
	if st, pc := env.jobField(t, jobB.ID, "status"), env.jobField(t, jobB.ID, "publish_count"); st != "queued" || pc != "2" {
		t.Fatalf("abandoned job should be re-queued: status=%s publish_count=%s", st, pc)
	}
	if got := env.streamMessages(t); got != 1 {
		t.Fatalf("re-queued job should have a new message, stream has %d", got)
	}
	if code, out := env.worker(t, "/v1/internal/jobs/"+jobB.ID+"/start", map[string]any{"workerId": "healthy"}); code != 200 || out["skip"] != false {
		t.Fatalf("a re-queued job must be startable again: %d %v", code, out)
	}

	// --- 4. overdue: a job that runs past the maximum runtime -------------------------------------------
	setJob(jobB.ID, "started_at = NOW() - INTERVAL '2 hours', lease_expires_at = NOW() + INTERVAL '1 minute'")
	if code, out := env.worker(t, "/v1/internal/jobs/"+jobB.ID+"/heartbeat", map[string]any{"workerId": "healthy"}); code != 200 || out["alive"] != false {
		t.Fatalf("heartbeat must stop renewing past the maximum runtime: %d %v", code, out)
	}
	reap()
	if st, msg := env.jobField(t, jobB.ID, "status"), env.jobField(t, jobB.ID, "error_message"); st != "failed" || !strings.HasPrefix(msg, "timeout") {
		t.Fatalf("overdue job should be failed with a timeout, got status=%s error=%q", st, msg)
	}
	if v := env.getRun(t, runB); v.Run.Status != "failed" {
		t.Fatalf("run with a timed-out job should be failed, got %s", v.Run.Status)
	}
	// The late result of the job the reaper already failed is ignored.
	if code, out := env.worker(t, "/v1/internal/jobs/"+jobB.ID+"/complete", map[string]any{"status": "passed"}); code != 200 || out["ignored"] != true {
		t.Fatalf("late /complete after a reaper timeout must be ignored: %d %v", code, out)
	}

	// Both runs ended as failed through the reaper, so both must have alerted the webhook.
	deadline := time.Now().Add(3 * time.Second)
	for {
		hookMu.Lock()
		n := len(hooks)
		hookMu.Unlock()
		if n >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected 2 failure webhooks from reaper-finished runs, got %d", n)
		}
		time.Sleep(50 * time.Millisecond)
	}

	// Cancelled runs are never resurrected.
	runC := env.mustTrigger(t, suiteID, map[string]any{})
	jobC := env.getRun(t, runC).Jobs[0]
	if resp, _ := env.doJSON(t, http.MethodPost, "/v1/runs/"+runC+"/cancel", env.revTok, "", nil); resp.StatusCode != 200 {
		t.Fatalf("cancel: %d", resp.StatusCode)
	}
	setJob(jobC.ID, "last_published_at = NOW() - INTERVAL '1 hour'")
	env.purgeStream(t)
	reap()
	if st := env.jobField(t, jobC.ID, "status"); st != "cancelled" {
		t.Fatalf("reaper touched a cancelled job: %s", st)
	}

	// Everything above is visible in the metrics. Jobs of other tests may have been reaped as well.
	reaped, failed := counters()
	for action := range reaped {
		reaped[action] -= reapedBefore[action]
		if reaped[action] < 1 {
			t.Errorf("reaper metric %q did not move", action)
		}
	}
	if gaveUp := reaped["failed"] + reaped["timed_out"]; failed-failedBefore != gaveUp {
		t.Errorf("%v jobs finished as failed, but the reaper gave up on %v", failed-failedBefore, gaveUp)
	}
}
