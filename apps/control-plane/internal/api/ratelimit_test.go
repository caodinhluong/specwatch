package api

import (
	"net/http/httptest"
	"testing"
	"time"
)

func TestRateLimiterAllowsTheLimitPerWindowAndKey(t *testing.T) {
	var l rateLimiter
	now := time.Unix(1_700_000_000, 0)
	for i := 1; i <= 10; i++ {
		if wait := l.take("a", 10, now); wait != 0 {
			t.Fatalf("attempt %d was refused", i)
		}
	}
	if wait := l.take("a", 10, now.Add(20*time.Second)); wait != 40*time.Second {
		t.Fatalf("attempt 11: wait %s, want 40s", wait)
	}
	if wait := l.take("b", 10, now); wait != 0 {
		t.Fatal("another key must have its own counter")
	}
	if wait := l.take("a", 10, now.Add(time.Minute)); wait != 0 {
		t.Fatal("a new window must start after a minute")
	}
	l.take("c", 10, now.Add(3*time.Minute))
	if len(l.windows) != 1 {
		t.Fatalf("finished windows must be forgotten, %d kept", len(l.windows))
	}
}

func TestClientIPTrustsForwardedHeadersOnlyFromKnownProxies(t *testing.T) {
	for _, tc := range []struct {
		remote, forwarded string
		hops              int
		want              string
	}{
		{"203.0.113.7:4711", "", 0, "203.0.113.7"},
		{"203.0.113.7:4711", "198.51.100.1", 0, "203.0.113.7"},
		{"10.0.0.2:4711", "198.51.100.1", 1, "198.51.100.1"},
		// The caller wrote the first entry; our proxy appended the second one.
		{"10.0.0.2:4711", "1.1.1.1, 198.51.100.1", 1, "198.51.100.1"},
		{"10.0.0.2:4711", "1.1.1.1, 198.51.100.1, 10.0.0.9", 2, "198.51.100.1"},
		{"10.0.0.2:4711", "", 1, "10.0.0.2"},
		{"10.0.0.2:4711", "not-an-address", 1, "10.0.0.2"},
		{"[2001:db8:1:2:aaaa::1]:4711", "", 0, "2001:db8:1:2::/64"},
		{"[::ffff:203.0.113.7]:4711", "", 0, "203.0.113.7"},
	} {
		r := httptest.NewRequest("POST", "/v1/auth/login", nil)
		r.RemoteAddr = tc.remote
		if tc.forwarded != "" {
			r.Header.Set("X-Forwarded-For", tc.forwarded)
		}
		if got := clientIP(r, tc.hops); got != tc.want {
			t.Errorf("clientIP(%s, %q, %d) = %s, want %s", tc.remote, tc.forwarded, tc.hops, got, tc.want)
		}
	}
}
