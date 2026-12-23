package webhook

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/caodinhluong/specwatch/control-plane/internal/matrix"
)

func TestFormatPayloadAndSignedDeliver(t *testing.T) {
	notif := RunNotification{
		Event:            "specwatch.run_failed",
		SuiteID:          "s-1",
		SuiteName:        "Checkout Matrix",
		RunID:            "r-1",
		Status:           "failed",
		GitBranch:        "feat/pricing",
		TotalJobs:        4,
		PassedJobs:       2,
		FailedJobs:       2,
		VisualDiffsCount: 1,
		FlakyJobs:        1,
		TriggeredAt:      time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC),
	}

	slack := FormatPayload(FormatSlack, notif)
	if _, ok := slack["blocks"]; !ok {
		t.Fatal("expected Slack Block Kit blocks")
	}
	discord := FormatPayload(FormatDiscord, notif)
	if _, ok := discord["embeds"]; !ok {
		t.Fatal("expected Discord embeds")
	}

	secret := "whsec_unit_test_secret"
	var gotSig string
	var gotBody []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotSig = r.Header.Get("X-SpecWatch-Signature-256")
		gotBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	res := Deliver(context.Background(), srv.Client(), srv.URL, FormatSlack, secret, notif)
	if res.Error != "" || res.HTTPStatus != 200 {
		t.Fatalf("expected 200 OK delivery, got %+v", res)
	}
	if !matrix.VerifyHMACSignature(gotBody, gotSig, secret) {
		t.Fatalf("HMAC signature verification failed: sig=%q", gotSig)
	}
	if !strings.Contains(string(gotBody), `"blocks"`) {
		t.Fatalf("expected slack payload body, got %s", string(gotBody))
	}

	// Non-2xx returns error
	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer errSrv.Close()
	errRes := Deliver(context.Background(), errSrv.Client(), errSrv.URL, FormatGeneric, secret, notif)
	if errRes.HTTPStatus != 502 || errRes.Error == "" {
		t.Fatalf("expected 502 error result, got %+v", errRes)
	}
}
