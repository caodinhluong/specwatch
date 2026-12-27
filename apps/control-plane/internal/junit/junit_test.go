package junit

import (
	"encoding/xml"
	"strings"
	"testing"
	"time"
)

func TestBuildXML(t *testing.T) {
	raw, err := BuildXML(RunSummary{
		RunID:      "run-1234",
		SuiteName:  "Checkout & Pricing",
		Status:     "failed",
		CreatedAt:  time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC),
		TotalJobs:  5,
		FailedJobs: 2,
	}, []JobResult{
		{ShardKey: "pro__desktop", RowName: "Pro", ViewportName: "desktop", Status: "passed", DurationMs: 1200, IsFlaky: true, AttemptCount: 2},
		{ShardKey: "pro__mobile", RowName: "Pro", ViewportName: "mobile", Status: "visual_diff", DurationMs: 950, DiffRatioPct: 4.25, ErrorMessage: "Page size changed from 390x844 to 390x900"},
		{ShardKey: "starter__desktop", RowName: "Starter", ViewportName: "desktop", Status: "failed", DurationMs: 800, ErrorMessage: `Expected "$19" <got> "$49"`},
		{ShardKey: "team__desktop", RowName: "Team", ViewportName: "desktop", Status: "visual_diff", DiffRatioPct: 9.5, RejectedBy: "qa@example.com", RejectionNote: "header overlaps"},
		{ShardKey: "team__mobile", RowName: "Team", ViewportName: "mobile", Status: "cancelled"},
	})
	if err != nil {
		t.Fatalf("BuildXML error: %v", err)
	}

	s := string(raw)
	if !strings.HasPrefix(s, xml.Header) {
		t.Fatal("expected XML header")
	}
	if !strings.Contains(s, `tests="5"`) || !strings.Contains(s, `failures="3"`) || !strings.Contains(s, `skipped="1"`) {
		t.Fatalf("expected tests=5 failures=3 skipped=1, got:\n%s", s)
	}
	if !strings.Contains(s, `type="VisualDiffUnreviewed"`) || !strings.Contains(s, `type="AssertionFailure"`) {
		t.Fatalf("expected VisualDiffUnreviewed & AssertionFailure tags, got:\n%s", s)
	}
	if !strings.Contains(s, "awaiting review: Page size changed from 390x844 to 390x900") {
		t.Fatalf("a visual diff must say what is different, got:\n%s", s)
	}
	if !strings.Contains(s, "FLAKY: passed on attempt 2") {
		t.Fatalf("expected flaky note in system-out, got:\n%s", s)
	}

	if !strings.Contains(s, `type="VisualDiffRejected"`) || !strings.Contains(s, "rejected by qa@example.com: header overlaps") {
		t.Fatalf("a rejected diff must name the reviewer and the reason, got:\n%s", s)
	}
	if !strings.Contains(s, `<skipped message="shard did not finish: cancelled"`) {
		t.Fatalf("a cancelled shard must not look like a passing test, got:\n%s", s)
	}

	// Ensure generated XML is strictly parseable
	var parsed xmlTestSuites
	if err := xml.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("generated XML failed to parse: %v", err)
	}
	if parsed.Failures != 3 || len(parsed.Suites) != 1 || len(parsed.Suites[0].Cases) != 5 {
		t.Fatalf("unexpected parsed JUnit structure: %+v", parsed)
	}
}
