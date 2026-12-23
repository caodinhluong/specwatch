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
		TotalJobs:  3,
		FailedJobs: 2,
	}, []JobResult{
		{ShardKey: "pro__desktop", RowName: "Pro", ViewportName: "desktop", Status: "passed", DurationMs: 1200, IsFlaky: true, AttemptCount: 2},
		{ShardKey: "pro__mobile", RowName: "Pro", ViewportName: "mobile", Status: "visual_diff", DurationMs: 950, DiffRatioPct: 4.25},
		{ShardKey: "starter__desktop", RowName: "Starter", ViewportName: "desktop", Status: "failed", DurationMs: 800, ErrorMessage: `Expected "$19" <got> "$49"`},
	})
	if err != nil {
		t.Fatalf("BuildXML error: %v", err)
	}

	s := string(raw)
	if !strings.HasPrefix(s, xml.Header) {
		t.Fatal("expected XML header")
	}
	if !strings.Contains(s, `tests="3"`) || !strings.Contains(s, `failures="2"`) {
		t.Fatalf("expected tests=3 failures=2, got:\n%s", s)
	}
	if !strings.Contains(s, `type="VisualRegression"`) || !strings.Contains(s, `type="AssertionFailure"`) {
		t.Fatalf("expected VisualRegression & AssertionFailure tags, got:\n%s", s)
	}
	if !strings.Contains(s, "FLAKY: passed on attempt 2") {
		t.Fatalf("expected flaky note in system-out, got:\n%s", s)
	}

	// Ensure generated XML is strictly parseable
	var parsed xmlTestSuites
	if err := xml.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("generated XML failed to parse: %v", err)
	}
	if parsed.Failures != 2 || len(parsed.Suites) != 1 || len(parsed.Suites[0].Cases) != 3 {
		t.Fatalf("unexpected parsed JUnit structure: %+v", parsed)
	}
}
