package junit

import (
	"encoding/xml"
	"fmt"
	"time"
)

type RunSummary struct {
	RunID      string
	SuiteName  string
	Status     string
	CreatedAt  time.Time
	TotalJobs  int
	FailedJobs int
}

type JobResult struct {
	ShardKey     string
	RowName      string
	ViewportName string
	Status       string
	DurationMs   int
	DiffRatioPct float64
	ErrorMessage string
	IsFlaky      bool
	AttemptCount int
	// Set when a reviewer looked at the visual diff and rejected it.
	RejectedBy    string
	RejectionNote string
}

type xmlTestSuites struct {
	XMLName  xml.Name       `xml:"testsuites"`
	Name     string         `xml:"name,attr"`
	Tests    int            `xml:"tests,attr"`
	Failures int            `xml:"failures,attr"`
	Skipped  int            `xml:"skipped,attr"`
	Time     string         `xml:"time,attr"`
	Suites   []xmlTestSuite `xml:"testsuite"`
}

type xmlTestSuite struct {
	Name      string        `xml:"name,attr"`
	Tests     int           `xml:"tests,attr"`
	Failures  int           `xml:"failures,attr"`
	Skipped   int           `xml:"skipped,attr"`
	Timestamp string        `xml:"timestamp,attr"`
	Time      string        `xml:"time,attr"`
	Cases     []xmlTestCase `xml:"testcase"`
}

type xmlTestCase struct {
	ClassName string      `xml:"classname,attr"`
	Name      string      `xml:"name,attr"`
	Time      string      `xml:"time,attr"`
	Failure   *xmlFailure `xml:"failure,omitempty"`
	Skipped   *xmlSkipped `xml:"skipped,omitempty"`
	SystemOut string      `xml:"system-out,omitempty"`
}

type xmlSkipped struct {
	Message string `xml:"message,attr"`
}

type xmlFailure struct {
	Type    string `xml:"type,attr"`
	Message string `xml:"message,attr"`
	Body    string `xml:",chardata"`
}

// BuildXML generates a CI-standard JUnit XML report for GitHub Actions, GitLab CI, and Jenkins.
func BuildXML(run RunSummary, jobs []JobResult) ([]byte, error) {
	totalMs := 0
	failures, skipped := 0, 0
	cases := make([]xmlTestCase, 0, len(jobs))

	for _, j := range jobs {
		totalMs += j.DurationMs
		tc := xmlTestCase{
			ClassName: fmt.Sprintf("specwatch.%s", run.SuiteName),
			Name:      fmt.Sprintf("%s [%s]", j.RowName, j.ViewportName),
			Time:      fmt.Sprintf("%.3f", float64(j.DurationMs)/1000.0),
		}
		if j.IsFlaky {
			tc.SystemOut = fmt.Sprintf("FLAKY: passed on attempt %d (shard=%s)", j.AttemptCount, j.ShardKey)
		}
		switch j.Status {
		case "failed":
			failures++
			msg := j.ErrorMessage
			if msg == "" {
				msg = "Functional Playwright assertion failed"
			}
			tc.Failure = &xmlFailure{
				Type:    "AssertionFailure",
				Message: msg,
				Body:    fmt.Sprintf("shard=%s viewport=%s diff=%.2f%% error=%s", j.ShardKey, j.ViewportName, j.DiffRatioPct, msg),
			}
		case "visual_diff":
			failures++
			// "Nobody has looked yet" and "somebody looked and said no" call for different reactions.
			kind := "VisualDiffUnreviewed"
			msg := fmt.Sprintf("Visual change awaiting review: %.2f%% pixels changed", j.DiffRatioPct)
			if j.ErrorMessage != "" {
				msg = "Visual change awaiting review: " + j.ErrorMessage
			}
			if j.RejectedBy != "" {
				kind = "VisualDiffRejected"
				msg = fmt.Sprintf("Visual change rejected by %s: %s", j.RejectedBy, j.RejectionNote)
			}
			tc.Failure = &xmlFailure{
				Type:    kind,
				Message: msg,
				Body:    fmt.Sprintf("shard=%s viewport=%s diff=%.2f%%", j.ShardKey, j.ViewportName, j.DiffRatioPct),
			}
		case "cancelled", "queued", "running":
			// Without this a shard that never ran would be reported as a passing test.
			skipped++
			tc.Skipped = &xmlSkipped{Message: "shard did not finish: " + j.Status}
		}
		cases = append(cases, tc)
	}

	totalSec := fmt.Sprintf("%.3f", float64(totalMs)/1000.0)
	doc := xmlTestSuites{
		Name:     fmt.Sprintf("SpecWatch Run %s", run.RunID),
		Tests:    len(jobs),
		Failures: failures,
		Skipped:  skipped,
		Time:     totalSec,
		Suites: []xmlTestSuite{
			{
				Name:      run.SuiteName,
				Tests:     len(jobs),
				Failures:  failures,
				Skipped:   skipped,
				Timestamp: run.CreatedAt.UTC().Format(time.RFC3339),
				Time:      totalSec,
				Cases:     cases,
			},
		},
	}

	out, err := xml.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}
	return append([]byte(xml.Header), out...), nil
}
