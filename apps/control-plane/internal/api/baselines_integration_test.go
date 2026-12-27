//go:build integration

package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
)

type reviewedJob struct {
	ID              string  `json:"id"`
	ShardKey        string  `json:"shardKey"`
	Status          string  `json:"status"`
	BaselineS3Key   string  `json:"baselineS3Key"`
	BaselineVersion *int    `json:"baselineVersion"`
	DiffRatioPct    float64 `json:"diffRatioPct"`
	Review          *struct {
		Decision string `json:"decision"`
		Reviewer string `json:"reviewer"`
		Note     string `json:"note"`
	} `json:"review"`
}

type reviewedRun struct {
	Run struct {
		Status       string `json:"status"`
		ReviewState  string `json:"reviewState"`
		ApprovedJobs int    `json:"approvedJobs"`
		RejectedJobs int    `json:"rejectedJobs"`
	} `json:"run"`
	Jobs []reviewedJob `json:"jobs"`
}

func (e *testEnv) reviewedRun(t *testing.T, runID string) reviewedRun {
	t.Helper()
	resp, raw := e.doJSON(t, http.MethodGet, "/v1/runs/"+runID, e.viewTok, "", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("get run: %d %s", resp.StatusCode, raw)
	}
	var v reviewedRun
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// finishRun triggers a run and reports every shard with the given status and a screenshot unique to the shard
// and the image name. It drives the same endpoints a worker does.
func (e *testEnv) finishRun(t *testing.T, suiteID, status, image string) string {
	t.Helper()
	runID := e.mustTrigger(t, suiteID, nil)
	for _, j := range e.getRun(t, runID).Jobs {
		base := "/v1/internal/jobs/" + j.ID
		if code, out := e.worker(t, base+"/start", map[string]any{"workerId": "w1"}); code != 200 || out["skip"] != false {
			t.Fatalf("start %s: %d %v", j.ShardKey, code, out)
		}
		key := fmt.Sprintf("runs/%s/%s/actual.png", runID, j.ShardKey)
		if err := e.srv.Store.PutBytes(context.Background(), key, []byte(image+" "+j.ShardKey), "image/png"); err != nil {
			t.Fatal(err)
		}
		report := map[string]any{"status": status, "actualS3Key": key, "workerId": "w1", "width": 1280, "height": 2400}
		if status == "visual_diff" {
			report["diffRatioPct"] = 4.5
		}
		if code, out := e.worker(t, base+"/complete", report); code != 200 || out["ignored"] == true {
			t.Fatalf("complete %s: %d %v", j.ShardKey, code, out)
		}
	}
	return runID
}

func (e *testEnv) post(t *testing.T, path string, body any) (int, string) {
	t.Helper()
	resp, raw := e.doJSON(t, http.MethodPost, path, e.revTok, "", body)
	return resp.StatusCode, string(raw)
}

func TestIntegrationApprovalRequiresTheBaselineThatWasReviewed(t *testing.T) {
	env := setupIntegrationEnv(t)
	ctx := context.Background()
	suiteID := env.mustCreateSuite(t, nil)

	env.finishRun(t, suiteID, "passed", "v1")
	older := env.finishRun(t, suiteID, "visual_diff", "redesign A")
	newer := env.finishRun(t, suiteID, "visual_diff", "redesign B")
	oldJob, newJob := env.reviewedRun(t, older).Jobs[0], env.reviewedRun(t, newer).Jobs[0]
	v1Key := oldJob.BaselineS3Key

	if code, body := env.post(t, "/v1/jobs/"+newJob.ID+"/approve-baseline", map[string]string{"note": "B it is"}); code != 200 {
		t.Fatalf("approve: %d %s", code, body)
	}
	v2Key := env.currentBaselineKey(t, suiteID, newJob.ShardKey)

	// The older diff was made against v1. Approving it now would throw B away without anyone having seen that.
	if code, body := env.post(t, "/v1/jobs/"+oldJob.ID+"/approve-baseline", nil); code != http.StatusConflict || !strings.Contains(body, "has changed since") {
		t.Fatalf("approving a stale diff should be 409, got %d %s", code, body)
	}
	if code, body := env.post(t, "/v1/runs/"+older+"/approve-all-diffs", nil); code != 200 || !strings.Contains(body, `"approvedCount":0`) || !strings.Contains(body, "has changed since") {
		t.Fatalf("bulk approval should report the stale diff as skipped, got %d %s", code, body)
	}
	if got := env.currentBaselineKey(t, suiteID, newJob.ShardKey); got != v2Key {
		t.Fatalf("a refused approval moved the baseline to %s", got)
	}

	// Both runs still show the baseline they were compared with, and the approved job keeps its evidence.
	approved := env.reviewedRun(t, newer)
	j := approved.Jobs[0]
	if j.Status != "passed" || j.BaselineS3Key != v1Key || j.BaselineVersion == nil || *j.BaselineVersion != 1 || j.DiffRatioPct != 4.5 {
		t.Fatalf("approved job lost what was reviewed: %+v", j)
	}
	if j.Review == nil || j.Review.Decision != "approved" || j.Review.Reviewer != "reviewer@specwatch.dev" || j.Review.Note != "B it is" {
		t.Fatalf("review of the approved job: %+v", j.Review)
	}
	if approved.Run.Status != "passed" || approved.Run.ReviewState != "approved" {
		t.Fatalf("run after approval: %+v", approved.Run)
	}
	if v1, _, err := env.srv.Store.GetBytes(ctx, v1Key); err != nil || !bytes.HasPrefix(v1, []byte("v1 ")) {
		t.Fatalf("the v1 image changed: %q err=%v", v1, err)
	}

	// Rolling back is only a pointer move, and makes the diff against v1 current again.
	if code, body := env.post(t, "/v1/suites/"+suiteID+"/baselines/"+oldJob.ShardKey+"/rollback", map[string]int{"versionNum": 1}); code != 200 {
		t.Fatalf("rollback: %d %s", code, body)
	}
	if got := env.currentBaselineKey(t, suiteID, oldJob.ShardKey); got != v1Key {
		t.Fatalf("rollback points at %s, want %s", got, v1Key)
	}
	if code, body := env.post(t, "/v1/suites/"+suiteID+"/baselines/"+oldJob.ShardKey+"/rollback", map[string]int{"versionNum": 99}); code != http.StatusNotFound {
		t.Fatalf("rollback to an unknown version: %d %s", code, body)
	}
	if code, body := env.post(t, "/v1/jobs/"+oldJob.ID+"/approve-baseline", nil); code != 200 || !strings.Contains(body, `"version":3`) {
		t.Fatalf("approve after rollback: %d %s", code, body)
	}

	// A suite with baselines, versions and reviews can still be deleted as a whole.
	if resp, raw := env.doJSON(t, http.MethodDelete, "/v1/suites/"+suiteID, env.ownerTok, "", nil); resp.StatusCode != 200 {
		t.Fatalf("delete suite: %d %s", resp.StatusCode, raw)
	}
}

// Reviewers, bulk approvals and rollbacks hit the same shards at once. Whatever the order, no request may fail
// with an error (a deadlock would), and the version in force must be one whose image really is that version's.
func TestIntegrationConcurrentReviewsAndRollbacksStayConsistent(t *testing.T) {
	env := setupIntegrationEnv(t)
	dataset := make([]map[string]any, 6)
	for i := range dataset {
		dataset[i] = map[string]any{"name": fmt.Sprintf("Row%d", i), "vars": map[string]string{}}
	}
	suiteID := env.mustCreateSuite(t, map[string]any{"dataset": dataset})
	env.finishRun(t, suiteID, "passed", "v1")
	runs := make([]string, 4)
	for i := range runs {
		runs[i] = env.finishRun(t, suiteID, "visual_diff", fmt.Sprintf("candidate %d", i))
	}

	var wg sync.WaitGroup
	shoot := func(path string, body any) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if code, raw := env.post(t, path, body); code != 200 && code != http.StatusConflict {
				t.Errorf("%s: %d %s", path, code, raw)
			}
		}()
	}
	for _, runID := range runs {
		shoot("/v1/runs/"+runID+"/approve-all-diffs", nil)
		for _, j := range env.getRun(t, runID).Jobs {
			shoot("/v1/jobs/"+j.ID+"/approve-baseline", nil)
			shoot("/v1/suites/"+suiteID+"/baselines/"+j.ShardKey+"/rollback", map[string]int{"versionNum": 1})
		}
	}
	wg.Wait()

	// Every version's image must belong to its own shard and to the job it was approved from.
	rows, err := env.srv.Pool.Query(context.Background(), `
		SELECT v.shard_key, v.s3_key, j.actual_s3_key FROM baseline_versions v
		JOIN job_executions j ON j.id = v.approved_from_job_id WHERE v.suite_id = $1`, suiteID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var shard, key, source string
		if err := rows.Scan(&shard, &key, &source); err != nil {
			t.Fatal(err)
		}
		got, _, err1 := env.srv.Store.GetBytes(context.Background(), key)
		want, _, err2 := env.srv.Store.GetBytes(context.Background(), source)
		if err1 != nil || err2 != nil || !bytes.Equal(got, want) || !bytes.HasSuffix(got, []byte(" "+shard)) {
			t.Errorf("version of %s holds %q, its job captured %q (%v, %v)", shard, got, want, err1, err2)
		}
		n++
	}
	if n < 12 {
		t.Fatalf("expected at least v1 and one approval for each of 6 shards, got %d versions", n)
	}
}

func TestIntegrationRejectedDiffs(t *testing.T) {
	env := setupIntegrationEnv(t)
	suiteID := env.mustCreateSuite(t, map[string]any{"dataset": []map[string]any{
		{"name": "A", "vars": map[string]string{}}, {"name": "B", "vars": map[string]string{}},
	}})
	passed := env.finishRun(t, suiteID, "passed", "v1")
	runID := env.finishRun(t, suiteID, "visual_diff", "broken header")
	run := env.reviewedRun(t, runID)
	if run.Run.ReviewState != "unreviewed" {
		t.Fatalf("review state before any decision: %q", run.Run.ReviewState)
	}
	bad, good := run.Jobs[0], run.Jobs[1]
	reject := "/v1/jobs/" + bad.ID + "/reject"

	if resp, _ := env.doJSON(t, http.MethodPost, reject, env.viewTok, "", map[string]string{"note": "x"}); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("a viewer must not reject, got %d", resp.StatusCode)
	}
	if code, _ := env.post(t, reject, map[string]string{"note": "  "}); code != http.StatusBadRequest {
		t.Fatalf("a rejection without a reason should be 400, got %d", code)
	}
	if code, _ := env.post(t, "/v1/jobs/"+env.getRun(t, passed).Jobs[0].ID+"/reject", map[string]string{"note": "x"}); code != http.StatusConflict {
		t.Fatalf("a passed job has nothing to reject, got %d", code)
	}
	if code, body := env.post(t, reject, map[string]string{"note": "header overlaps the logo"}); code != 200 {
		t.Fatalf("reject: %d %s", code, body)
	}

	// Bulk approval covers what nobody has decided on; it does not overrule a rejection.
	if code, body := env.post(t, "/v1/runs/"+runID+"/approve-all-diffs", nil); code != 200 || !strings.Contains(body, `"approvedCount":1`) {
		t.Fatalf("bulk approve: %d %s", code, body)
	}
	run = env.reviewedRun(t, runID)
	if run.Run.Status != "failed" || run.Run.ReviewState != "rejected" || run.Run.RejectedJobs != 1 || run.Run.ApprovedJobs != 1 {
		t.Fatalf("run after one rejection and one approval: %+v", run.Run)
	}
	if j := run.Jobs[0]; j.Status != "visual_diff" || j.Review == nil || j.Review.Decision != "rejected" || j.Review.Note != "header overlaps the logo" {
		t.Fatalf("rejected job: %+v", j)
	}
	if run.Jobs[1].ID != good.ID || run.Jobs[1].Status != "passed" {
		t.Fatalf("approved job: %+v", run.Jobs[1])
	}
	_, xml := env.doJSON(t, http.MethodGet, "/v1/runs/"+runID+"/junit.xml", env.viewTok, "", nil)
	if !strings.Contains(string(xml), "VisualDiffRejected") || !strings.Contains(string(xml), "header overlaps the logo") {
		t.Fatalf("JUnit report does not carry the rejection:\n%s", xml)
	}

	// The reviewer may change their mind; both decisions stay on record.
	if code, body := env.post(t, "/v1/jobs/"+bad.ID+"/approve-baseline", map[string]string{"note": "design confirmed it"}); code != 200 {
		t.Fatalf("approve after rejection: %d %s", code, body)
	}
	run = env.reviewedRun(t, runID)
	if run.Run.Status != "passed" || run.Run.ReviewState != "approved" || run.Run.RejectedJobs != 0 {
		t.Fatalf("run after changing the decision: %+v", run.Run)
	}
	var history string
	if err := env.srv.Pool.QueryRow(context.Background(), `SELECT string_agg(decision, ',' ORDER BY id) FROM job_reviews WHERE job_id = $1`, bad.ID).Scan(&history); err != nil || history != "rejected,approved" {
		t.Fatalf("review history %q err=%v", history, err)
	}
}

func TestIntegrationReportOfAReplacedWorkerIsIgnored(t *testing.T) {
	env := setupIntegrationEnv(t)
	ctx := context.Background()
	suiteID := env.mustCreateSuite(t, nil)
	env.finishRun(t, suiteID, "passed", "v1")

	runID := env.mustTrigger(t, suiteID, nil)
	job := env.getRun(t, runID).Jobs[0]
	base := "/v1/internal/jobs/" + job.ID
	env.worker(t, base+"/start", map[string]any{"workerId": "w1"})

	// w1 loses its connection; the baseline moves on; w2 takes the job over and is compared with v2.
	if code, body := env.post(t, "/v1/jobs/"+env.getRun(t, env.finishRun(t, suiteID, "visual_diff", "v2")).Jobs[0].ID+"/approve-baseline", nil); code != 200 {
		t.Fatalf("approve: %d %s", code, body)
	}
	if _, err := env.srv.Pool.Exec(ctx, "UPDATE job_executions SET lease_expires_at = NOW() - INTERVAL '1 minute' WHERE id = $1", job.ID); err != nil {
		t.Fatal(err)
	}
	if code, out := env.worker(t, base+"/start", map[string]any{"workerId": "w2"}); code != 200 || out["skip"] != false {
		t.Fatalf("takeover: %d %v", code, out)
	}

	if code, out := env.worker(t, base+"/complete", map[string]any{"status": "passed", "workerId": "w1"}); code != 200 || out["ignored"] != true {
		t.Fatalf("the replaced worker's result against v1 was accepted: %d %v", code, out)
	}
	if code, out := env.worker(t, base+"/complete", map[string]any{"status": "visual_diff", "workerId": "w2"}); code != 200 || out["ignored"] == true {
		t.Fatalf("the owner's result was refused: %d %v", code, out)
	}
	if got := env.reviewedRun(t, runID).Jobs[0]; got.Status != "visual_diff" || got.BaselineVersion == nil || *got.BaselineVersion != 2 {
		t.Fatalf("job after both reports: %+v", got)
	}
}

func TestIntegrationBulkApprovalKeepsARejectionMadeMeanwhile(t *testing.T) {
	env := setupIntegrationEnv(t)
	ctx := context.Background()
	suiteID := env.mustCreateSuite(t, nil)
	env.finishRun(t, suiteID, "passed", "v1")
	runID := env.finishRun(t, suiteID, "visual_diff", "bug")
	job := env.getRun(t, runID).Jobs[0]

	// Hold the job as a reviewer who is rejecting it does. The bulk approval has read its candidates by then and
	// waits for the lock.
	tx, err := env.srv.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, "SELECT 1 FROM job_executions WHERE id = $1 FOR UPDATE", job.ID); err != nil {
		t.Fatal(err)
	}
	type answer struct {
		code int
		body string
	}
	done := make(chan answer, 1)
	go func() {
		code, body := env.post(t, "/v1/runs/"+runID+"/approve-all-diffs", nil)
		done <- answer{code, body}
	}()
	for waiting := 0; waiting == 0; {
		select {
		case a := <-done:
			t.Fatalf("bulk approval did not wait for the reviewer: %+v", a)
		default:
		}
		if err := env.srv.Pool.QueryRow(ctx, `
			SELECT COUNT(*)::int FROM pg_stat_activity
			WHERE wait_event_type = 'Lock' AND query LIKE '%job_executions WHERE run_id%FOR UPDATE%'`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := tx.Exec(ctx, "INSERT INTO job_reviews (job_id, decision, reviewer_email, note) VALUES ($1, 'rejected', 'qa@example.com', 'a bug')", job.ID); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if a := <-done; a.code != 200 || !strings.Contains(a.body, `"approvedCount":0`) || !strings.Contains(a.body, "another reviewer") {
		t.Fatalf("bulk approval overruled the rejection: %+v", a)
	}
}

func TestIntegrationWorkersReceiveLimitsAndBaselineMasks(t *testing.T) {
	env := setupIntegrationEnv(t)
	suiteID := env.mustCreateSuite(t, map[string]any{"maskSelectors": []string{"#date"}})
	limits := func(runID string) string {
		t.Helper()
		var got string
		if err := env.srv.Pool.QueryRow(context.Background(), `
			SELECT string_agg(DISTINCT message_json->>'maxDiffPixels', ',') FROM job_executions WHERE run_id = $1`, runID).Scan(&got); err != nil {
			t.Fatal(err)
		}
		return got
	}

	// A new suite is strict unless it says otherwise.
	first := env.mustTrigger(t, suiteID, nil)
	if got := limits(first); got != "5" {
		t.Fatalf("default limit in the job message: %s", got)
	}
	for value, want := range map[int]int{-1: 400, 100_000_001: 400, 0: 200} {
		if got := env.status(t, http.MethodPatch, "/v1/suites/"+suiteID, env.ownerTok, map[string]any{"maxDiffPixels": value}); got != want {
			t.Fatalf("maxDiffPixels %d: %d, want %d", value, got, want)
		}
	}

	// A status that is none is refused instead of ignored, and "exact" reaches the worker.
	steps := func(status string) map[string]any {
		return map[string]any{"steps": []map[string]any{
			{"action": "goto", "target": "{{baseUrl}}/", "expected": status},
			{"action": "assertText", "target": "h1", "expected": "x", "exact": true},
		}}
	}
	for status, want := range map[string]int{"4xx": 400, "40": 400, "404": 200} {
		if got := env.status(t, http.MethodPatch, "/v1/suites/"+suiteID, env.ownerTok, steps(status)); got != want {
			t.Fatalf("expected status %q: %d, want %d", status, got, want)
		}
	}

	// The first run becomes the baseline, and where it was masked is told to whoever compares with it.
	masks := []map[string]any{{"x": 1, "y": 2, "width": 30, "height": 4, "selector": "#date"}}
	job := env.getRun(t, first).Jobs[0]
	base := "/v1/internal/jobs/" + job.ID
	if code, out := env.worker(t, base+"/start", map[string]any{"workerId": "w1"}); code != 200 || fmt.Sprint(out["baselineMasks"]) != "[]" {
		t.Fatalf("start without a baseline: %d %v", code, out)
	}
	key := fmt.Sprintf("runs/%s/%s/actual.png", first, job.ShardKey)
	if err := env.srv.Store.PutBytes(context.Background(), key, []byte("masked"), "image/png"); err != nil {
		t.Fatal(err)
	}
	if code, out := env.worker(t, base+"/complete", map[string]any{
		"status": "passed", "actualS3Key": key, "workerId": "w1", "width": 1280, "height": 800, "maskedBoxes": masks,
	}); code != 200 {
		t.Fatalf("complete: %d %v", code, out)
	}

	second := env.mustTrigger(t, suiteID, nil)
	if got := limits(second); got != "0" {
		t.Fatalf("limit after the update: %s", got)
	}
	var exact bool
	if err := env.srv.Pool.QueryRow(context.Background(), `
		SELECT bool_and((message_json->'steps'->1->>'exact')::boolean) FROM job_executions WHERE run_id = $1`, second).Scan(&exact); err != nil || !exact {
		t.Fatalf("exact did not reach the job message: %v %v", exact, err)
	}
	for _, j := range env.getRun(t, second).Jobs {
		if j.ShardKey != job.ShardKey {
			continue
		}
		_, out := env.worker(t, "/v1/internal/jobs/"+j.ID+"/start", map[string]any{"workerId": "w1"})
		got, _ := json.Marshal(out["baselineMasks"])
		want, _ := json.Marshal(masks)
		if string(got) != string(want) {
			t.Fatalf("baseline masks: %s, want %s", got, want)
		}
	}
}
