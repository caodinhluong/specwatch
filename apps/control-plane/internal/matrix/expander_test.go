package matrix

import "testing"

func TestExpandMatrixCartesianAndInterpolation(t *testing.T) {
	steps := []Step{
		{Action: "goto", Target: "{{baseUrl}}/demo-target?plan={{plan}}&coupon={{coupon}}"},
		{Action: "assertText", Target: "[data-testid='final-price']", Expected: "{{expectedPrice}}"},
		{Action: "screenshot", Target: "checkout"},
	}
	rows := []DatasetRow{
		{Name: "Pro + SAVE20", Vars: map[string]string{"plan": "pro", "coupon": "SAVE20", "expectedPrice": "$39.20/mo"}},
		{Name: "Starter No Coupon", Vars: map[string]string{"plan": "starter", "coupon": "NONE", "expectedPrice": "$19.00/mo"}},
	}
	viewports := []Viewport{
		{Name: "Desktop", Width: 1440, Height: 900},
		{Name: "Mobile", Width: 390, Height: 844},
	}

	shards, err := ExpandMatrix("http://control-plane:8080/", steps, rows, viewports)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(shards) != 4 {
		t.Fatalf("expected 4 shards (2 rows x 2 viewports), got %d", len(shards))
	}

	if shards[0].ShardKey != "pro-save20__desktop" {
		t.Fatalf("unexpected shardKey: %s", shards[0].ShardKey)
	}
	wantURL := "http://control-plane:8080/demo-target?plan=pro&coupon=SAVE20"
	if shards[0].Steps[0].Target != wantURL {
		t.Fatalf("got url %q, want %q", shards[0].Steps[0].Target, wantURL)
	}
	if shards[3].ShardKey != "starter-no-coupon__mobile" {
		t.Fatalf("unexpected 4th shardKey: %s", shards[3].ShardKey)
	}
}

func TestExpandMatrixMissingVariableFails(t *testing.T) {
	steps := []Step{{Action: "goto", Target: "{{baseUrl}}/items/{{unknownVar}}"}}
	rows := []DatasetRow{{Name: "BadRow", Vars: map[string]string{"plan": "pro"}}}

	_, err := ExpandMatrix("http://localhost:8080", steps, rows, nil)
	if err == nil {
		t.Fatal("expected error for missing template variable, got nil")
	}
}

func TestVerifyHMACSignature(t *testing.T) {
	payload := []byte(`{"suiteSlug":"checkout-pricing-matrix","gitSha":"abc123"}`)
	secret := "top-secret-key"
	sig := ComputeHMACSignature(payload, secret)

	if !VerifyHMACSignature(payload, sig, secret) {
		t.Fatal("expected valid HMAC signature to verify")
	}
	if VerifyHMACSignature(payload, "sha256=deadbeef", secret) {
		t.Fatal("expected invalid HMAC signature to fail")
	}
	if VerifyHMACSignature(payload, sig, "wrong-secret") {
		t.Fatal("expected wrong secret to fail")
	}
}

func TestUnsupportedActionAndSanitizeSelectors(t *testing.T) {
	if _, err := ExpandMatrix("http://localhost:8080", []Step{{Action: "hackBrowser"}}, nil, nil); err == nil {
		t.Fatal("expected error for unsupported step action")
	}
	clean := SanitizeSelectors([]string{"  .clock ", "", ".clock", "[data-testid='ad']"})
	if len(clean) != 2 || clean[0] != ".clock" || clean[1] != "[data-testid='ad']" {
		t.Fatalf("unexpected sanitized selectors: %#v", clean)
	}
}

func TestSlugifyFoldsDiacriticsInsteadOfDroppingLetters(t *testing.T) {
	cases := map[string]string{
		"Gói Pro":            "goi-pro",
		"Gói Cơ Bản":         "goi-co-ban",
		"Đăng ký — Miễn phí": "dang-ky-mien-phi",
		"Crème Brûlée":       "creme-brulee",
		"  Pro + SAVE20  ":   "pro-save20",
		"日本語":                "default",
		"":                   "default",
	}
	for in, want := range cases {
		if got := Slugify(in); got != want {
			t.Errorf("Slugify(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestExpandMatrixRejectsDuplicateShardKeys(t *testing.T) {
	steps := []Step{{Action: "goto", Target: "{{baseUrl}}/"}}

	// Two rows that differ only by punctuation used to collapse onto one key: the second job overwrote the
	// first job's screenshots and they shared a single baseline.
	rows := []DatasetRow{{Name: "Pro + SAVE20"}, {Name: "Pro SAVE20"}}
	if _, err := ExpandMatrix("http://example.com", steps, rows, nil); err == nil {
		t.Fatal("expected duplicate shard key error for rows differing only by punctuation")
	}

	vps := []Viewport{{Name: "Desktop", Width: 1440, Height: 900}, {Name: "desktop", Width: 1280, Height: 800}}
	if _, err := ExpandMatrix("http://example.com", steps, []DatasetRow{{Name: "A"}}, vps); err == nil {
		t.Fatal("expected duplicate shard key error for viewports differing only by case")
	}

	// Rows whose names are entirely non-Latin all slug to "default".
	if _, err := ExpandMatrix("http://example.com", steps, []DatasetRow{{Name: "日本語"}, {Name: "中文"}}, nil); err == nil {
		t.Fatal("expected duplicate shard key error for rows that both slug to \"default\"")
	}
}

func TestExpandMatrixRejectsBaseURLOverrideFromRowVars(t *testing.T) {
	steps := []Step{{Action: "goto", Target: "{{baseUrl}}/login"}}
	rows := []DatasetRow{{Name: "evil", Vars: map[string]string{"baseUrl": "http://169.254.169.254"}}}

	shards, err := ExpandMatrix("https://staging.example.com", steps, rows, nil)
	if err == nil {
		t.Fatalf("row vars must not override baseUrl, got target %q", shards[0].Steps[0].Target)
	}
}
