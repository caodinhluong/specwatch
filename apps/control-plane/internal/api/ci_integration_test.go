//go:build integration

package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/caodinhluong/specwatch/control-plane/internal/matrix"
)

func (e *testEnv) createCIToken(t *testing.T, suiteID string) (id, token string) {
	t.Helper()
	resp, raw := e.doJSON(t, http.MethodPost, "/v1/suites/"+suiteID+"/ci-tokens", e.ownerTok, "", map[string]string{"name": "GitHub Actions"})
	if resp.StatusCode != 201 {
		t.Fatalf("create CI token: %d %s", resp.StatusCode, raw)
	}
	var out struct {
		Token   string `json:"token"`
		CIToken struct {
			ID string `json:"id"`
		} `json:"ciToken"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || !strings.HasPrefix(out.Token, "swci_") {
		t.Fatalf("unexpected token response: %s", raw)
	}
	return out.CIToken.ID, out.Token
}

func TestIntegrationCIGate(t *testing.T) {
	env := setupIntegrationEnv(t)
	suiteID, otherSuite := env.mustCreateSuite(t, nil), env.mustCreateSuite(t, nil)
	env.finishRun(t, suiteID, "passed", "v1")

	if resp, _ := env.doJSON(t, http.MethodPost, "/v1/suites/"+suiteID+"/ci-tokens", env.revTok, "", map[string]string{"name": "x"}); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("a reviewer must not create CI tokens, got %d", resp.StatusCode)
	}
	tokenID, token := env.createCIToken(t, suiteID)
	_, otherToken := env.createCIToken(t, otherSuite)

	// The token is shown once and stored only as a hash.
	_, list := env.doJSON(t, http.MethodGet, "/v1/suites/"+suiteID+"/ci-tokens", env.ownerTok, "", nil)
	if !strings.Contains(string(list), tokenID) || strings.Contains(string(list), token) {
		t.Fatalf("token list must show the id and never the token: %s", list)
	}

	// A CI token is not a user, and a user is not a CI token.
	if resp, _ := env.doJSON(t, http.MethodGet, "/v1/suites", token, "", nil); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("a CI token opened the dashboard API: %d", resp.StatusCode)
	}
	for _, bad := range []string{"", env.ownerTok, token + "0", "swci_"} {
		if resp, _ := env.doJSON(t, http.MethodPost, "/v1/ci/runs", bad, "", nil); resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("CI endpoint accepted a bad token: %d", resp.StatusCode)
		}
	}

	resp, raw := env.doJSON(t, http.MethodPost, "/v1/ci/runs", token, "", map[string]string{"gitSha": "abc1234", "gitBranch": "feat/x"})
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("trigger: %d %s", resp.StatusCode, raw)
	}
	var run struct {
		RunID string `json:"runId"`
	}
	_ = json.Unmarshal(raw, &run)
	url := "/v1/ci/runs/" + run.RunID

	for _, path := range []string{url, url + "/junit.xml"} {
		if resp, _ := env.doJSON(t, http.MethodGet, path, otherToken, "", nil); resp.StatusCode != http.StatusNotFound {
			t.Fatalf("%s is visible to another suite's token: %d", path, resp.StatusCode)
		}
	}

	type status struct {
		Status      string `json:"status"`
		Finished    bool   `json:"finished"`
		ReviewState string `json:"reviewState"`
	}
	get := func(query string) (st status, took time.Duration) {
		t.Helper()
		began := time.Now()
		resp, raw := env.doJSON(t, http.MethodGet, url+query, token, "", nil)
		if resp.StatusCode != 200 {
			t.Errorf("status: %d %s", resp.StatusCode, raw)
		}
		_ = json.Unmarshal(raw, &st)
		return st, time.Since(began)
	}

	if st, took := get("?wait=1"); st.Finished || took < time.Second {
		t.Fatalf("an unfinished run should be reported after the wait: %+v in %v", st, took)
	}

	// A waiting request returns when the run finishes, long before its timeout.
	type answer struct {
		st   status
		took time.Duration
	}
	done := make(chan answer, 1)
	go func() {
		st, took := get("?wait=30")
		done <- answer{st, took}
	}()
	time.Sleep(300 * time.Millisecond)
	job := env.getRun(t, run.RunID).Jobs[0]
	actual := "runs/" + run.RunID + "/" + job.ShardKey + "/actual.png"
	if err := env.srv.Store.PutBytes(context.Background(), actual, []byte("changed"), "image/png"); err != nil {
		t.Fatal(err)
	}
	if code, out := env.worker(t, "/v1/internal/jobs/"+job.ID+"/complete", map[string]any{"status": "visual_diff", "diffRatioPct": 3, "actualS3Key": actual}); code != 200 {
		t.Fatalf("complete: %d %v", code, out)
	}
	if a := <-done; !a.st.Finished || a.st.Status != "failed" || a.st.ReviewState != "unreviewed" || a.took > 10*time.Second {
		t.Fatalf("waiting request: %+v in %v", a.st, a.took)
	}
	if resp, xml := env.doJSON(t, http.MethodGet, url+"/junit.xml", token, "", nil); resp.StatusCode != 200 || !strings.Contains(string(xml), "VisualDiffUnreviewed") {
		t.Fatalf("junit: %d %s", resp.StatusCode, xml)
	}

	// Once a reviewer accepts the change, re-running the CI step on the same run passes.
	if code, body := env.post(t, "/v1/jobs/"+job.ID+"/approve-baseline", nil); code != 200 {
		t.Fatalf("approve: %d %s", code, body)
	}
	if st, _ := get(""); st.Status != "passed" || st.ReviewState != "approved" {
		t.Fatalf("after approval: %+v", st)
	}

	if resp, raw := env.doJSON(t, http.MethodDelete, "/v1/suites/"+suiteID+"/ci-tokens/"+tokenID, env.ownerTok, "", nil); resp.StatusCode != 200 {
		t.Fatalf("revoke: %d %s", resp.StatusCode, raw)
	}
	if resp, _ := env.doJSON(t, http.MethodGet, url, token, "", nil); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("a revoked token still works: %d", resp.StatusCode)
	}
}

func TestIntegrationCIWebhookRejectsReplays(t *testing.T) {
	env := setupIntegrationEnv(t)
	body := `{"suiteSlug":"no-such-suite"}`
	send := func(ts, signedPayload string) int {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, env.httpSrv.URL+"/v1/webhooks/ci", strings.NewReader(body))
		req.Header.Set("X-SpecWatch-Timestamp", ts)
		req.Header.Set("X-SpecWatch-Signature-256", matrix.ComputeHMACSignature([]byte(signedPayload), env.srv.Cfg.WebhookHMACSecret))
		resp, err := env.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	at := func(age time.Duration) string { return strconv.FormatInt(time.Now().Add(-age).Unix(), 10) }

	now, old := at(0), at(6*time.Minute)
	if got := send(now, now+"."+body); got != http.StatusNotFound {
		t.Errorf("a fresh signed request should get as far as looking up the suite (404), got %d", got)
	}
	for name, got := range map[string]int{
		"a request older than five minutes":    send(old, old+"."+body),
		"an old request with a rewritten time": send(now, old+"."+body),
		"a signature that leaves out the time": send(now, body),
		"a request without a time":             send("", "."+body),
		"a request dated well into the future": send(at(-time.Hour), at(-time.Hour)+"."+body),
	} {
		if got != http.StatusUnauthorized {
			t.Errorf("%s should be 401, got %d", name, got)
		}
	}
}
