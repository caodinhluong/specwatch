package telemetry

import (
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// Metric is a counter or a histogram in the Prometheus text format, with any number of labels.
//
// ponytail: this covers the two metric types the control plane needs. Switch to prometheus/client_golang when
// exemplars, native histograms or a push gateway are wanted.
type Metric struct {
	name, help string
	labels     []string
	buckets    []float64 // upper bounds in ascending order; nil for a counter

	mu     sync.Mutex
	series map[string]*series // keyed by the rendered labels
}

type series struct {
	sum    float64
	count  uint64
	bucket []uint64 // observations per bucket, not cumulative
}

func NewCounter(name, help string, labels ...string) *Metric {
	return &Metric{name: name, help: help, labels: labels, series: map[string]*series{}}
}

func NewHistogram(name, help string, buckets []float64, labels ...string) *Metric {
	return &Metric{name: name, help: help, labels: labels, buckets: buckets, series: map[string]*series{}}
}

// Add increases a counter. Adding 0 makes the series visible before its first event, which rate() needs in
// order to notice that event.
func (m *Metric) Add(n float64, labelValues ...string) { m.record(n, labelValues) }

// Observe records one measurement in a histogram.
func (m *Metric) Observe(v float64, labelValues ...string) { m.record(v, labelValues) }

func (m *Metric) record(v float64, labelValues []string) {
	key := renderLabels(m.labels, labelValues)
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.series[key]
	if s == nil {
		s = &series{bucket: make([]uint64, len(m.buckets))}
		m.series[key] = s
	}
	s.sum += v
	s.count++
	if i, _ := slices.BinarySearch(m.buckets, v); i < len(m.buckets) {
		s.bucket[i]++
	}
}

// Write prints every series of the metric.
func (m *Metric) Write(w io.Writer) {
	m.mu.Lock()
	defer m.mu.Unlock()
	kind := "counter"
	if m.buckets != nil {
		kind = "histogram"
	}
	writeHeader(w, m.name, m.help, kind)
	for _, key := range slices.Sorted(maps.Keys(m.series)) {
		s := m.series[key]
		if m.buckets == nil {
			writeSample(w, m.name, key, s.sum)
			continue
		}
		var cumulative uint64
		for i, le := range m.buckets {
			cumulative += s.bucket[i]
			writeSample(w, m.name+"_bucket", join(key, `le="`+formatFloat(le)+`"`), float64(cumulative))
		}
		writeSample(w, m.name+"_bucket", join(key, `le="+Inf"`), float64(s.count))
		writeSample(w, m.name+"_sum", key, s.sum)
		writeSample(w, m.name+"_count", key, float64(s.count))
	}
}

// WriteGauge prints values measured at this moment, keyed by the value of label. Without a label, use "" for
// both.
func WriteGauge(w io.Writer, name, help, label string, values map[string]float64) {
	writeHeader(w, name, help, "gauge")
	for _, value := range slices.Sorted(maps.Keys(values)) {
		labels := ""
		if label != "" {
			labels = renderLabels([]string{label}, []string{value})
		}
		writeSample(w, name, labels, values[value])
	}
}

// A failed write means that the scraper has gone away; there is nobody left to tell.
func writeHeader(w io.Writer, name, help, kind string) {
	_, _ = fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s %s\n", name, help, name, kind)
}

func writeSample(w io.Writer, name, labels string, v float64) {
	if labels != "" {
		labels = "{" + labels + "}"
	}
	_, _ = fmt.Fprintf(w, "%s%s %s\n", name, labels, formatFloat(v))
}

var labelEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)

func renderLabels(names, values []string) string {
	if len(names) != len(values) {
		panic(fmt.Sprintf("metric with labels %v got values %v", names, values))
	}
	parts := make([]string, len(names))
	for i, name := range names {
		parts[i] = name + `="` + labelEscaper.Replace(values[i]) + `"`
	}
	return strings.Join(parts, ",")
}

func join(a, b string) string {
	if a == "" {
		return b
	}
	return a + "," + b
}

func formatFloat(v float64) string { return strconv.FormatFloat(v, 'g', -1, 64) }
