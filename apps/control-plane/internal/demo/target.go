package demo

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/http"

	"github.com/caodinhluong/specwatch/control-plane/internal/matrix"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ServeDemoTarget serves a deterministic SaaS pricing/checkout sandbox page directly
// from the Go Control Plane so Playwright visual regression & data-driven runs work
// 100% offline and deterministically (variant=stable vs variant=regression).
func ServeDemoTarget(w http.ResponseWriter, r *http.Request) {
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
			// Intentional regression: coupon fails to apply & console error fires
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
    <h1 data-testid="plan-title">%s</h1>
    <p class="sub">Deterministic SpecWatch target (variant=%s, coupon=%s)</p>
    <div class="price-box">
      <div class="price" data-testid="final-price">$%.2f/mo</div>
      <div class="discount" data-testid="discount-label">%s</div>
    </div>
    <ul class="features">
      <li>✓ Unlimited NATS JetStream test shards</li>
      <li>✓ Pixel-level visual diffing &amp; MinIO artifacts</li>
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
		html.EscapeString(planLabel),
		html.EscapeString(variant),
		html.EscapeString(coupon),
		finalPrice,
		html.EscapeString(discountText),
		regressionScript,
	)
}

// SeedDemoSuites inserts deterministic starter suites if none exist yet.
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

	stepsB, _ := json.Marshal(steps)
	dataB, _ := json.Marshal(dataset)
	vpB, _ := json.Marshal(viewports)

	_, err := pool.Exec(ctx, `
		INSERT INTO suites (name, slug, description, target_base_url, steps_json, dataset_json, viewports_json, diff_threshold_pct)
		VALUES ($1, $2, $3, $4, $5::jsonb, $6::jsonb, $7::jsonb, 0.5)
		ON CONFLICT (slug) DO NOTHING`,
		"Checkout & Pricing Data Matrix",
		"checkout-pricing-matrix",
		"Data-driven Playwright + Visual Regression suite targeting the built-in deterministic checkout app across 2 pricing rows x 2 viewports (4 parallel JetStream shards).",
		internalBaseURL,
		string(stepsB),
		string(dataB),
		string(vpB),
	)
	if err != nil {
		return err
	}

	// Second suite preconfigured to inject a visual + functional regression on demand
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
		INSERT INTO suites (name, slug, description, target_base_url, steps_json, dataset_json, viewports_json, diff_threshold_pct)
		VALUES ($1, $2, $3, $4, $5::jsonb, $6::jsonb, $7::jsonb, 0.5)
		ON CONFLICT (slug) DO NOTHING`,
		"Enterprise Responsive Layout Check",
		"enterprise-responsive-check",
		"Single-row visual regression probe demonstrating layout-shift pixel diffs and captured browser console errors.",
		internalBaseURL,
		string(stepsB),
		string(regDataB),
		string(vpB),
	)
	return err
}
