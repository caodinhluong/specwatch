package telemetry

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5/middleware"
)

func TestMetricsTextFormat(t *testing.T) {
	c := NewCounter("jobs_total", "Jobs.", "status")
	c.Add(0, "failed")
	c.Add(2, `a"b\c`+"\n")
	h := NewHistogram("wait_seconds", "Wait.", []float64{1, 5})
	for _, v := range []float64{0.5, 1, 3, 9} { // a bucket includes its upper bound
		h.Observe(v)
	}
	var b bytes.Buffer
	c.Write(&b)
	h.Write(&b)
	WriteGauge(&b, "queue", "Queue.", "state", map[string]float64{"running": 1.5, "queued": 3})
	WriteGauge(&b, "up", "Up.", "", map[string]float64{"": 1})
	want := `# HELP jobs_total Jobs.
# TYPE jobs_total counter
jobs_total{status="a\"b\\c\n"} 2
jobs_total{status="failed"} 0
# HELP wait_seconds Wait.
# TYPE wait_seconds histogram
wait_seconds_bucket{le="1"} 2
wait_seconds_bucket{le="5"} 3
wait_seconds_bucket{le="+Inf"} 4
wait_seconds_sum 13.5
wait_seconds_count 4
# HELP queue Queue.
# TYPE queue gauge
queue{state="queued"} 3
queue{state="running"} 1.5
# HELP up Up.
# TYPE up gauge
up 1
`
	if b.String() != want {
		t.Fatalf("got:\n%s\nwant:\n%s", b.String(), want)
	}
}

func TestLogLinesCarryTheRequestID(t *testing.T) {
	var b bytes.Buffer
	log := NewLogger(&b).With("runId", "r1")
	ctx := context.WithValue(context.Background(), middleware.RequestIDKey, "req-7")
	log.InfoContext(ctx, "first\nline")
	log.Info("second")
	lines := strings.Split(strings.TrimSpace(b.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("want one line per record, got %q", b.String())
	}
	var first, second map[string]any
	if json.Unmarshal([]byte(lines[0]), &first) != nil || json.Unmarshal([]byte(lines[1]), &second) != nil {
		t.Fatalf("not JSON: %q", b.String())
	}
	if first["requestId"] != "req-7" || first["runId"] != "r1" || first["service"] != "control-plane" || second["requestId"] != nil {
		t.Fatalf("unexpected fields: %v / %v", first, second)
	}
}
