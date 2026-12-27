package demo

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"sync"
	"time"

	"github.com/caodinhluong/specwatch/control-plane/internal/auth"
	"github.com/caodinhluong/specwatch/control-plane/internal/matrix"
	"github.com/jackc/pgx/v5/pgxpool"
)

const maxFlakeKeys = 4096

var (
	flakeMu   sync.Mutex
	flakeSeen = map[string]int{}
)

// ServeDemoTarget serves a deterministic SaaS pricing/checkout sandbox page directly
// from the Go Control Plane so Playwright visual regression, Dynamic Region Masking,
// and Flake Auto-Retry runs work 100% offline and deterministically.
func ServeDemoTarget(w http.ResponseWriter, r *http.Request) {
	// Deterministic flake simulator: ?flakeKey=abc returns HTTP 500 on 1st request, 200 thereafter
	if fk := r.URL.Query().Get("flakeKey"); fk != "" {
		flakeMu.Lock()
		if len(flakeSeen) >= maxFlakeKeys {
			// Unbounded growth here was a trivial memory-exhaustion vector; forgetting old keys only means
			// a very old flake key fails once more.
			flakeSeen = map[string]int{}
		}
		flakeSeen[fk]++
		hit := flakeSeen[fk]
		flakeMu.Unlock()
		if hit == 1 {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`<!doctype html><html><body><h1>500 Simulated Transient Flake</h1></body></html>`))
			return
		}
	}

	variant := r.URL.Query().Get("variant")
	if variant == "" {
		variant = "stable"
	}
	plan := r.URL.Query().Get("plan")
	if plan == "" {
		plan = "pro"
	}
	coupon := r.URL.Query().Get("coupon")
	if coupon == "" {
		coupon = "NONE"
	}

	planLabel := "Pro Growth"
	basePrice := 49.00
	if plan == "starter" {
		planLabel = "Starter Team"
		basePrice = 19.00
	} else if plan == "enterprise" {
		planLabel = "Enterprise Scale"
		basePrice = 129.00
	}

	finalPrice := basePrice
	discountText := "No coupon applied"
	if coupon == "SAVE20" {
		if variant == "regression" {
			discountText = "Coupon SAVE20 pending..."
		} else {
			finalPrice = basePrice * 0.8
			discountText = "20% off with SAVE20"
		}
	}

	badgeColor := "#10b981"
	badgeBg := "#ecfdf5"
	ctaOffset := "0px"
	ctaColor := "#0f172a"
	bannerHTML := ""
	regressionScript := ""

	if variant == "regression" {
		badgeColor = "#ef4444"
		badgeBg = "#fef2f2"
		ctaOffset = "28px"
		ctaColor = "#dc2626"
		bannerHTML = `<div class="promo-shift">FLASH SALE OVERFLOW BANNER — LAYOUT SHIFT INJECTED</div>`
		regressionScript = `<script>console.error("PricingCalcError: coupon discount calculation skipped in variant=regression");</script>`
	}

	// Dynamic live server timestamp (changing on every render) to showcase Dynamic Region Masking!
	liveStamp := time.Now().UTC().Format("15:04:05.000 UTC")

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprintf(w, `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1" />
  <title>SpecWatch Demo Checkout (%s)</title>
  <style>
    * { box-sizing: border-box; margin: 0; padding: 0; }
    body {
      font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif;
      background: #0b1120;
      color: #f8fafc;
      min-height: 100vh;
      display: flex;
      align-items: center;
      justify-content: center;
      padding: 24px;
    }
    .card {
      width: 100%%;
      max-width: 480px;
      background: #111827;
      border: 1px solid #1f2937;
      border-radius: 16px;
      padding: 28px;
      box-shadow: 0 24px 50px rgba(0, 0, 0, 0.45);
    }
    .promo-shift {
      background: #991b1b;
      color: #fecaca;
      font-size: 12px;
      font-weight: 700;
      padding: 10px 12px;
      border-radius: 8px;
      margin-bottom: 16px;
      letter-spacing: 0.04em;
    }
    .header { display: flex; justify-content: space-between; align-items: center; margin-bottom: 18px; }
    .brand { font-weight: 700; font-size: 15px; color: #e2e8f0; }
    .badge {
      font-size: 11px; font-weight: 700; padding: 4px 10px; border-radius: 999px;
      color: %s; background: %s; text-transform: uppercase;
    }
    .live-clock {
      font-family: monospace; font-size: 11px; color: #38bdf8;
      background: #0f172a; border: 1px solid #1e293b; border-radius: 6px;
      padding: 4px 8px; margin-bottom: 14px; display: inline-block;
    }
    h1 { font-size: 24px; font-weight: 700; margin-bottom: 6px; }
    .sub { color: #94a3b8; font-size: 13px; margin-bottom: 22px; }
    .price-box {
      background: #0f172a; border: 1px solid #1e293b; border-radius: 12px;
      padding: 18px; margin-bottom: 18px;
    }
    .price { font-size: 34px; font-weight: 800; color: #34d399; letter-spacing: -0.02em; }
    .discount { font-size: 12px; color: #cbd5e1; margin-top: 6px; }
    .features { list-style: none; display: grid; gap: 8px; margin-bottom: 22px; font-size: 13px; color: #cbd5e1; }
    .cta {
      width: 100%%; padding: 13px 16px; border: none; border-radius: 10px;
      background: %s; color: #ffffff; font-size: 14px; font-weight: 700;
      cursor: pointer; margin-left: %s;
      border: 1px solid rgba(255,255,255,0.14);
    }
    .status { margin-top: 12px; font-size: 12px; color: #38bdf8; min-height: 18px; }
  </style>
</head>
<body>
  <main class="card">
    %s
    <div class="header">
      <span class="brand">CloudScale Checkout</span>
      <span class="badge" data-testid="plan-badge">%s</span>
    </div>
    <div class="live-clock" data-testid="live-clock">Session Clock: %s</div>
    <h1 data-testid="plan-title">%s</h1>
    <p class="sub">Deterministic SpecWatch target (variant=%s, coupon=%s)</p>
    <div class="price-box">
      <div class="price" data-testid="final-price">$%.2f/mo</div>
      <div class="discount" data-testid="discount-label">%s</div>
    </div>
    <ul class="features">
      <li>✓ Unlimited NATS JetStream test shards</li>
      <li>✓ Dynamic region masking &amp; pixelmatch visual diffing</li>
      <li>✓ Multi-viewport responsive verification</li>
    </ul>
    <button id="pay-btn" class="cta" data-testid="checkout-cta" onclick="document.getElementById('status').textContent='Order Confirmed'">
      Complete Subscription
    </button>
    <div id="status" class="status" data-testid="order-status"></div>
  </main>
  %s
</body>
</html>`,
		html.EscapeString(variant),
		badgeColor, badgeBg,
		ctaColor, ctaOffset,
		bannerHTML,
		html.EscapeString(plan),
		html.EscapeString(liveStamp),
		html.EscapeString(planLabel),
		html.EscapeString(variant),
		html.EscapeString(coupon),
		finalPrice,
		html.EscapeString(discountText),
		regressionScript,
	)
}

var demoAccounts = []struct {
	email string
	name  string
	role  auth.Role
}{
	{"owner@specwatch.dev", "Alex Owner", auth.RoleOwner},
	{"reviewer@specwatch.dev", "Minh QA Reviewer", auth.RoleReviewer},
	{"viewer@specwatch.dev", "Linh Read-Only", auth.RoleViewer},
}

// AccountEmail returns the seeded demo account for a role.
func AccountEmail(role auth.Role) (string, bool) {
	for _, a := range demoAccounts {
		if a.role == role {
			return a.email, true
		}
	}
	return "", false
}

// SeedDemoUsers ensures the 3 RBAC demo accounts exist idempotently, with the given password. The server
// passes a random one (demo sign-in goes through POST /v1/auth/demo-login, which needs no password); tests
// pass a password of their own. No shared demo password lives in the source any more.
func SeedDemoUsers(ctx context.Context, pool *pgxpool.Pool, password string) error {
	if len(password) < 12 {
		return fmt.Errorf("demo password must be at least 12 characters")
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		return err
	}
	for _, u := range demoAccounts {
		_, err := pool.Exec(ctx, `
			INSERT INTO users (email, name, password_hash, role)
			VALUES ($1, $2, $3, $4)
			ON CONFLICT (email) DO UPDATE SET password_hash = EXCLUDED.password_hash, role = EXCLUDED.role, disabled_at = NULL`,
			u.email, u.name, hash, string(u.role),
		)
		if err != nil {
			return err
		}
	}
	return nil
}

// RetireDemoUsers disables the demo accounts and ends their sessions. Anyone could sign in as the demo owner
// while demo mode was on, so none of that may carry over when the same database goes into real use.
func RetireDemoUsers(ctx context.Context, pool *pgxpool.Pool) (int64, error) {
	var emails []string
	for _, a := range demoAccounts {
		emails = append(emails, a.email)
	}
	tag, err := pool.Exec(ctx, `
		WITH demo AS (SELECT id FROM users WHERE email = ANY($1)),
		     s AS (DELETE FROM sessions WHERE user_id IN (SELECT id FROM demo)),
		     l AS (DELETE FROM password_links WHERE user_id IN (SELECT id FROM demo))
		UPDATE users SET disabled_at = NOW() WHERE id IN (SELECT id FROM demo) AND disabled_at IS NULL`, emails)
	return tag.RowsAffected(), err
}

// RandomPassword returns 32 hex characters from crypto/rand.
func RandomPassword() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// SeedDemoSuites inserts the deterministic starter suites if no suite exists yet.
func SeedDemoSuites(ctx context.Context, pool *pgxpool.Pool, internalBaseURL string) error {
	var count int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM suites`).Scan(&count); err != nil {
		return err
	}
	if count > 0 {
		return nil
	}

	steps := []matrix.Step{
		{Action: "goto", Target: "{{baseUrl}}/demo-target?variant={{variant}}&plan={{plan}}&coupon={{coupon}}"},
		{Action: "assertVisible", Target: "[data-testid='plan-title']"},
		{Action: "assertText", Target: "[data-testid='final-price']", Expected: "{{expectedPrice}}"},
		{Action: "click", Target: "[data-testid='checkout-cta']"},
		{Action: "assertText", Target: "[data-testid='order-status']", Expected: "Order Confirmed"},
		{Action: "screenshot", Target: "checkout-final"},
	}

	dataset := []matrix.DatasetRow{
		{
			Name: "Pro + SAVE20",
			Vars: map[string]string{
				"variant":       "stable",
				"plan":          "pro",
				"coupon":        "SAVE20",
				"expectedPrice": "$39.20/mo",
			},
		},
		{
			Name: "Starter Standard",
			Vars: map[string]string{
				"variant":       "stable",
				"plan":          "starter",
				"coupon":        "NONE",
				"expectedPrice": "$19.00/mo",
			},
		},
	}

	viewports := []matrix.Viewport{
		{Name: "desktop", Width: 1280, Height: 800},
		{Name: "mobile", Width: 390, Height: 844},
	}

	masks := []string{"[data-testid='live-clock']"}

	stepsB, _ := json.Marshal(steps)
	dataB, _ := json.Marshal(dataset)
	vpB, _ := json.Marshal(viewports)
	masksB, _ := json.Marshal(masks)

	_, err := pool.Exec(ctx, `
		INSERT INTO suites
			(name, slug, description, target_base_url, steps_json, dataset_json, viewports_json, mask_selectors_json, diff_threshold_pct, max_retries, webhook_secret)
		VALUES ($1, $2, $3, $4, $5::jsonb, $6::jsonb, $7::jsonb, $8::jsonb, 0.5, 1, 'whsec_specwatch_checkout_demo')
		ON CONFLICT (slug) DO NOTHING`,
		"Checkout & Pricing Data Matrix",
		"checkout-pricing-matrix",
		"Data-driven Playwright + Visual Regression suite with live-clock dynamic masking across 2 pricing rows x 2 viewports (4 parallel JetStream shards).",
		internalBaseURL,
		string(stepsB),
		string(dataB),
		string(vpB),
		string(masksB),
	)
	if err != nil {
		return err
	}

	regDataset := []matrix.DatasetRow{
		{
			Name: "Pro + SAVE20",
			Vars: map[string]string{
				"variant":       "regression",
				"plan":          "pro",
				"coupon":        "SAVE20",
				"expectedPrice": "$39.20/mo",
			},
		},
	}
	regDataB, _ := json.Marshal(regDataset)
	_, err = pool.Exec(ctx, `
		INSERT INTO suites
			(name, slug, description, target_base_url, steps_json, dataset_json, viewports_json, mask_selectors_json, diff_threshold_pct, max_retries, webhook_secret)
		VALUES ($1, $2, $3, $4, $5::jsonb, $6::jsonb, $7::jsonb, $8::jsonb, 0.5, 1, 'whsec_specwatch_enterprise_demo')
		ON CONFLICT (slug) DO NOTHING`,
		"Enterprise Responsive Layout Check",
		"enterprise-responsive-check",
		"Single-row visual regression probe demonstrating layout-shift pixel diffs, dynamic region masking, and captured browser console errors.",
		internalBaseURL,
		string(stepsB),
		string(regDataB),
		string(vpB),
		string(masksB),
	)
	return err
}
