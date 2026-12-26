package netguard

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"
)

type fakeResolver map[string][]string

func (f fakeResolver) LookupNetIP(_ context.Context, _ string, host string) ([]netip.Addr, error) {
	raw, ok := f[host]
	if !ok {
		return nil, fmt.Errorf("no such host %s", host)
	}
	out := make([]netip.Addr, 0, len(raw))
	for _, r := range raw {
		out = append(out, netip.MustParseAddr(r))
	}
	return out, nil
}

func TestIsPublicAddr(t *testing.T) {
	cases := map[string]bool{
		"8.8.8.8":                true,
		"1.1.1.1":                true,
		"2606:4700:4700::1111":   true,
		"127.0.0.1":              false,
		"127.8.9.10":             false,
		"0.0.0.0":                false,
		"10.1.2.3":               false,
		"172.16.0.1":             false,
		"172.31.255.255":         false,
		"192.168.1.1":            false,
		"169.254.169.254":        false, // cloud metadata
		"100.64.0.1":             false, // CGNAT
		"198.18.0.1":             false,
		"224.0.0.1":              false,
		"255.255.255.255":        false,
		"::1":                    false,
		"::":                     false,
		"fe80::1":                false,
		"fc00::1":                false,
		"fd12:3456::1":           false,
		"::ffff:127.0.0.1":       false, // IPv4-mapped loopback
		"::ffff:169.254.169.254": false,
		"64:ff9b::7f00:1":        false, // NAT64 of 127.0.0.1
	}
	for raw, want := range cases {
		if got := IsPublicAddr(netip.MustParseAddr(raw)); got != want {
			t.Errorf("IsPublicAddr(%s) = %v, want %v", raw, got, want)
		}
	}
}

func TestValidateURLRejectsNonHTTPAndInternalDestinations(t *testing.T) {
	p := NewPolicy(nil).WithResolver(fakeResolver{
		"example.com":        {"93.184.216.34"},
		"rebind.attacker.io": {"93.184.216.34", "10.0.0.5"},
		"metadata.internal":  {"169.254.169.254"},
		"minio":              {"172.18.0.4"},
	})
	ctx := context.Background()

	blocked := []string{
		"file:///etc/passwd",
		"file:///proc/self/environ",
		"ftp://example.com/x",
		"javascript:alert(1)",
		"data:text/html,<h1>x</h1>",
		"chrome://version",
		"http://127.0.0.1/",
		"http://127.0.0.1:8222/varz",
		"http://localhost.invalid/",
		"http://[::1]:9000/",
		"http://169.254.169.254/latest/meta-data/",
		"http://10.0.0.5/",
		"http://192.168.0.10:9001/",
		"http://0.0.0.0/",
		"http://2130706433/",         // decimal form of 127.0.0.1 (unresolvable name here)
		"http://minio:9000/",         // compose-internal service name
		"http://metadata.internal/",  // resolves to link-local
		"http://rebind.attacker.io/", // one of several records is private
		"http://user:pass@example.com/",
		"http:///nohost",
		"://bad",
	}
	for _, raw := range blocked {
		err := p.ValidateURL(ctx, raw)
		if err == nil {
			t.Errorf("ValidateURL(%q) = nil, want blocked", raw)
			continue
		}
		if !errors.Is(err, ErrBlocked) {
			t.Errorf("ValidateURL(%q) error %v does not wrap ErrBlocked", raw, err)
		}
	}

	for _, raw := range []string{"http://example.com/", "https://example.com:8443/a?b=c", "HTTPS://example.com/"} {
		if err := p.ValidateURL(ctx, raw); err != nil {
			t.Errorf("ValidateURL(%q) = %v, want allowed", raw, err)
		}
	}
}

func TestAllowListPermitsInternalHosts(t *testing.T) {
	p := NewPolicy(ParseAllowList(" control-plane , minio:9000, 127.0.0.1 ,, [::1] ")).WithResolver(fakeResolver{
		"control-plane": {"172.18.0.5"},
		"minio":         {"172.18.0.4"},
	})
	ctx := context.Background()

	allowed := []string{
		"http://control-plane:8080/demo-target",
		"http://CONTROL-PLANE/demo-target",
		"http://minio:9000/",
		"http://127.0.0.1:41234/hook",
		"http://[::1]:8080/",
	}
	for _, raw := range allowed {
		if err := p.ValidateURL(ctx, raw); err != nil {
			t.Errorf("ValidateURL(%q) = %v, want allowed by allow-list", raw, err)
		}
	}

	// host:port entries do not extend to other ports of the same host.
	if err := p.ValidateURL(ctx, "http://minio:9001/"); err == nil {
		t.Error("minio:9001 must stay blocked when only minio:9000 is allow-listed")
	}
	// The allow-list never relaxes the scheme rule.
	if err := p.ValidateURL(ctx, "file://control-plane/etc/passwd"); err == nil {
		t.Error("file:// must be blocked even for allow-listed hosts")
	}
}

func TestHTTPClientRefusesLoopbackAndRedirectsIntoInternalNetwork(t *testing.T) {
	internal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("internal-secret"))
	}))
	defer internal.Close()

	// 1. A strict policy refuses to dial the loopback test server at all.
	strict := NewPolicy(nil).HTTPClient(3 * time.Second)
	resp, err := strict.Get(internal.URL)
	if err == nil {
		resp.Body.Close()
		t.Fatal("strict client reached a loopback server")
	}
	if !strings.Contains(err.Error(), "non-public") && !errors.Is(err, ErrBlocked) {
		t.Fatalf("unexpected error for loopback dial: %v", err)
	}

	// 2. An allow-listed entry point that redirects to a non-allow-listed internal URL is stopped at the redirect.
	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://169.254.169.254/latest/meta-data/", http.StatusFound)
	}))
	defer redirector.Close()

	host := strings.TrimPrefix(redirector.URL, "http://")
	permissive := NewPolicy([]string{host}).HTTPClient(3 * time.Second)
	resp, err = permissive.Get(redirector.URL)
	if err == nil {
		resp.Body.Close()
		t.Fatal("client followed a redirect to the metadata address")
	}
	if !errors.Is(err, ErrBlocked) {
		t.Fatalf("redirect rejection should wrap ErrBlocked, got %v", err)
	}

	// 3. The same allow-listed host is reachable directly.
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }))
	defer ok.Close()
	okClient := NewPolicy([]string{strings.TrimPrefix(ok.URL, "http://")}).HTTPClient(3 * time.Second)
	resp, err = okClient.Get(ok.URL)
	if err != nil {
		t.Fatalf("allow-listed loopback server should be reachable: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != 204 {
		t.Fatalf("unexpected status %d", resp.StatusCode)
	}
}
