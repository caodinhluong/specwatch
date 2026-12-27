package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/caodinhluong/specwatch/control-plane/internal/telemetry"
	"github.com/go-chi/chi/v5"
)

// captureLogs redirects the default logger for one test and returns a function that decodes what was logged.
func captureLogs(t *testing.T) func() []map[string]any {
	t.Helper()
	var b bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(telemetry.NewLogger(&b))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return func() []map[string]any {
		var out []map[string]any
		for _, line := range strings.Split(strings.TrimSpace(b.String()), "\n") {
			var rec map[string]any
			if err := json.Unmarshal([]byte(line), &rec); err != nil {
				t.Fatalf("log line is not JSON: %q", line)
			}
			out = append(out, rec)
		}
		return out
	}
}

func TestEveryRequestIsLoggedOnceWithItsID(t *testing.T) {
	logs := captureLogs(t)
	s := &Server{}
	r := chi.NewRouter()
	r.Use(s.observe)
	r.Get("/things/{id}", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) })
	r.Get("/panic", func(http.ResponseWriter, *http.Request) { panic("boom") })
	r.Get("/half", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		panic("too late")
	})
	r.Get("/gone", func(w http.ResponseWriter, r *http.Request) { s.internalError(w, r, errors.New("query cancelled")) })
	r.Get("/healthz", handleLiveness)

	do := func(ctx context.Context, method, target, requestID string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, nil).WithContext(ctx)
		req.Header.Set("X-Request-Id", requestID)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}
	ctx := context.Background()
	cancelled, cancel := context.WithCancel(ctx)
	cancel()

	if got := do(ctx, "GET", "/things/7?sig=secret", "proxy-1").Header().Get("X-Request-Id"); got != "proxy-1" {
		t.Errorf("the id of the proxy was replaced by %q", got)
	}
	if got := do(ctx, "BREW", "/nowhere", "forged\nid").Header().Get("X-Request-Id"); got == "" || strings.Contains(got, "forged") {
		t.Errorf("an implausible id was accepted: %q", got)
	}
	panicked := do(ctx, "GET", "/panic", "p-1")
	if panicked.Code != 500 || !strings.Contains(panicked.Body.String(), `"requestId":"p-1"`) || strings.Contains(panicked.Body.String(), "boom") {
		t.Errorf("answer to a panic: %d %s", panicked.Code, panicked.Body)
	}
	do(cancelled, "GET", "/gone", "g-1")
	func() {
		defer func() {
			if p := recover(); p != http.ErrAbortHandler { //nolint:errorlint // a panic value, never wrapped
				t.Errorf("half an answer must cut the connection, got %v", p)
			}
		}()
		do(ctx, "GET", "/half", "h-1")
	}()
	do(ctx, "GET", "/healthz", "probe")

	var got, causes []string
	for _, rec := range logs() {
		raw, _ := json.Marshal(rec)
		if strings.Contains(string(raw), "secret") {
			t.Errorf("the query string was logged: %s", raw)
		}
		if rec["msg"] == "request" {
			line, _ := json.Marshal([]any{rec["level"], rec["method"], rec["route"], rec["status"]})
			got = append(got, string(line))
		} else {
			causes = append(causes, fmt.Sprint(rec["level"], " ", rec["requestId"], " ", rec["panic"], rec["error"]))
		}
	}
	want := `["INFO","GET","/things/{id}",418] ["INFO","BREW","unmatched",405] ["ERROR","GET","/panic",500] ["INFO","GET","/gone",499] ["ERROR","GET","/half",500]`
	if strings.Join(got, " ") != want {
		t.Errorf("request log:\n got %s\nwant %s", strings.Join(got, " "), want)
	}

	if want := "ERROR p-1 boom<nil>, WARN g-1 <nil>query cancelled, ERROR h-1 too late<nil>"; strings.Join(causes, ", ") != want {
		t.Errorf("logged causes:\n got %s\nwant %s", strings.Join(causes, ", "), want)
	}

	// Neither an invented method nor an unknown path may create time series of its own.
	var metrics bytes.Buffer
	httpRequests.Write(&metrics)
	if m := metrics.String(); !strings.Contains(m, `{method="other",route="unmatched",status="405"} 1`) || strings.Contains(m, "nowhere") || strings.Contains(m, "BREW") {
		t.Errorf("request metrics:\n%s", m)
	}
}
