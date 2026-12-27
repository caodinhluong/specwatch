package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestPasswordHashAndVerify(t *testing.T) {
	h1, err := HashPassword("specwatch123")
	if err != nil {
		t.Fatalf("HashPassword failed: %v", err)
	}
	h2, err := HashPassword("specwatch123")
	if err != nil {
		t.Fatalf("HashPassword 2 failed: %v", err)
	}
	if h1 == h2 {
		t.Fatal("expected distinct random salts for identical passwords")
	}
	if !VerifyPassword("specwatch123", h1) {
		t.Fatal("expected correct password to verify")
	}
	if VerifyPassword("wrong", h1) {
		t.Fatal("expected wrong password to fail verification")
	}
	if VerifyPassword("specwatch123", "bad:format") {
		t.Fatal("expected malformed stored hash to fail")
	}
}

func TestJWTSignAndVerify(t *testing.T) {
	secret := "unit-test-secret"
	now := time.Unix(1700000000, 0)
	tok, err := SignToken(Claims{
		Session: "session-1",
		Type:    "access",
	}, secret, 3600, now)
	if err != nil {
		t.Fatalf("SignToken error: %v", err)
	}

	got, err := VerifyToken(tok, secret, "access", now.Add(30*time.Second))
	if err != nil || got.Session != "session-1" {
		t.Fatalf("VerifyToken unexpected result: claims=%+v err=%v", got, err)
	}
	if _, err := VerifyToken(tok, secret, "refresh", now.Add(30*time.Second)); err == nil {
		t.Fatal("expected wrong token type to fail")
	}
	if _, err := VerifyToken(tok, secret, "access", now.Add(3601*time.Second)); err == nil {
		t.Fatal("expected expired token to fail")
	}
	if _, err := VerifyToken(tok, "wrong-secret", "access", now.Add(10*time.Second)); err == nil {
		t.Fatal("expected wrong secret to fail")
	}
	if _, err := VerifyToken(tok+"tamper", secret, "access", now.Add(10*time.Second)); err == nil {
		t.Fatal("expected tampered token to fail")
	}
}

func TestRBACHierarchyAndMiddleware(t *testing.T) {
	roles := []Role{RoleViewer, RoleReviewer, RoleAdmin, RoleOwner}
	for i, actual := range roles {
		for j, required := range roles {
			if HasRole(actual, required) != (i >= j) {
				t.Fatalf("HasRole(%s, %s) = %v, want %v", actual, required, HasRole(actual, required), i >= j)
			}
		}
	}
	if IsValidRole("superhero") {
		t.Fatal("expected invalid role to return false")
	}

	// Worker token middleware
	protected := RequireWorkerToken("secret-worker")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	reqBad := httptest.NewRequest(http.MethodPost, "/v1/internal/jobs/1/start", nil)
	recBad := httptest.NewRecorder()
	protected.ServeHTTP(recBad, reqBad)
	if recBad.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without worker token, got %d", recBad.Code)
	}

	reqOK := httptest.NewRequest(http.MethodPost, "/v1/internal/jobs/1/start", nil)
	reqOK.Header.Set("X-Worker-Token", "secret-worker")
	recOK := httptest.NewRecorder()
	protected.ServeHTTP(recOK, reqOK)
	if recOK.Code != http.StatusOK {
		t.Fatalf("expected 200 with valid worker token, got %d", recOK.Code)
	}
}

func TestWorkerTokenMiddlewareFailsClosedWhenUnset(t *testing.T) {
	protected := RequireWorkerToken("")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	for _, provided := range []string{"", "anything"} {
		req := httptest.NewRequest(http.MethodPost, "/v1/internal/jobs/1/complete", nil)
		if provided != "" {
			req.Header.Set("X-Worker-Token", provided)
		}
		rec := httptest.NewRecorder()
		protected.ServeHTTP(rec, req)
		if rec.Code == http.StatusOK {
			t.Fatalf("an empty expected worker token must not let requests through (provided=%q)", provided)
		}
	}
}

func TestVerifyTokenRefusesTokensWithoutASession(t *testing.T) {
	now := time.Now()
	tok, err := SignToken(Claims{Type: "access"}, "unit-test-secret", 3600, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyToken(tok, "unit-test-secret", "access", now); err == nil {
		t.Fatal("a token of an earlier release names no session and must be refused")
	}
}
