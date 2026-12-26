// Package netguard decides which network destinations SpecWatch is allowed to reach on behalf of a user.
//
// Two code paths send requests to user-supplied URLs: Playwright workers navigating to suite targets, and the
// control plane delivering outgoing webhooks. Without a guard both are server-side request forgery primitives
// (cloud metadata endpoints, the MinIO console, the NATS monitor, files on disk). The policy here is:
//
//   - only http and https URLs, no embedded credentials;
//   - hosts on the operator's allow-list are always permitted (that is how internal staging targets are tested);
//   - every other host must resolve exclusively to public unicast addresses.
package netguard

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"
)

// Resolver is the subset of net.Resolver used by Policy; tests substitute a fake.
type Resolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

// Policy is safe for concurrent use.
type Policy struct {
	allowed  map[string]bool
	resolver Resolver
}

// ErrBlocked wraps every rejection so callers can map it to HTTP 400 instead of 500.
var ErrBlocked = errors.New("destination not allowed")

// NewPolicy builds a policy from allow-list entries. An entry is a hostname ("staging.internal"), an IP
// literal ("127.0.0.1", "::1") or host:port ("minio:9000"); matching is case-insensitive and exact.
func NewPolicy(allowedHosts []string) *Policy {
	p := &Policy{allowed: map[string]bool{}, resolver: net.DefaultResolver}
	for _, h := range allowedHosts {
		if n := normalizeEntry(h); n != "" {
			p.allowed[n] = true
		}
	}
	return p
}

// ParseAllowList splits a comma-separated environment value into entries.
func ParseAllowList(raw string) []string {
	out := []string{}
	for _, part := range strings.Split(raw, ",") {
		if t := strings.TrimSpace(part); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// WithResolver returns a copy of the policy that resolves names through r.
func (p *Policy) WithResolver(r Resolver) *Policy {
	cp := &Policy{allowed: p.allowed, resolver: r}
	return cp
}

func normalizeEntry(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.TrimSuffix(s, ".")
	return s
}

// hostAllowed reports whether host (and optionally host:port) is on the allow-list.
func (p *Policy) hostAllowed(host, port string) bool {
	if p == nil {
		return false
	}
	h := normalizeEntry(host)
	if p.allowed[h] {
		return true
	}
	if port != "" && p.allowed[net.JoinHostPort(h, port)] {
		return true
	}
	// IPv6 literals may be listed with brackets.
	if strings.Contains(h, ":") && p.allowed["["+h+"]"] {
		return true
	}
	return false
}

// IsPublicAddr reports whether addr is a globally routable unicast address.
func IsPublicAddr(addr netip.Addr) bool {
	addr = addr.Unmap()
	if !addr.IsValid() ||
		addr.IsUnspecified() ||
		addr.IsLoopback() ||
		addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsInterfaceLocalMulticast() ||
		addr.IsMulticast() {
		return false
	}
	for _, pfx := range reservedPrefixes {
		if pfx.Contains(addr) {
			return false
		}
	}
	return true
}

var reservedPrefixes = func() []netip.Prefix {
	raw := []string{
		"0.0.0.0/8",       // "this network"
		"100.64.0.0/10",   // carrier-grade NAT
		"192.0.0.0/24",    // IETF protocol assignments
		"192.0.2.0/24",    // TEST-NET-1
		"198.18.0.0/15",   // benchmarking
		"198.51.100.0/24", // TEST-NET-2
		"203.0.113.0/24",  // TEST-NET-3
		"240.0.0.0/4",     // reserved + broadcast
		"64:ff9b::/96",    // NAT64, maps onto IPv4 space
		"64:ff9b:1::/48",  // local-use NAT64
		"2001:db8::/32",   // documentation
		"fec0::/10",       // deprecated site-local
	}
	out := make([]netip.Prefix, 0, len(raw))
	for _, r := range raw {
		out = append(out, netip.MustParsePrefix(r))
	}
	return out
}()

// ValidateURL checks scheme, credentials and destination of rawURL against the policy.
func (p *Policy) ValidateURL(ctx context.Context, rawURL string) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return fmt.Errorf("%w: unparseable URL", ErrBlocked)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("%w: scheme %q is not http or https", ErrBlocked, u.Scheme)
	}
	if u.User != nil {
		return fmt.Errorf("%w: URLs with embedded credentials are not accepted", ErrBlocked)
	}
	host := u.Hostname()
	if host == "" {
		return fmt.Errorf("%w: URL has no host", ErrBlocked)
	}
	port := u.Port()
	if p.hostAllowed(host, port) {
		return nil
	}
	return p.validateHost(ctx, host)
}

func (p *Policy) validateHost(ctx context.Context, host string) error {
	if addr, err := netip.ParseAddr(host); err == nil {
		if !IsPublicAddr(addr) {
			return fmt.Errorf("%w: %s is not a public address (add the host to ALLOWED_TARGET_HOSTS to permit it)", ErrBlocked, host)
		}
		return nil
	}
	resolver := p.resolverOrDefault()
	lookupCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	addrs, err := resolver.LookupNetIP(lookupCtx, "ip", host)
	if err != nil || len(addrs) == 0 {
		return fmt.Errorf("%w: host %q does not resolve", ErrBlocked, host)
	}
	for _, a := range addrs {
		if !IsPublicAddr(a) {
			return fmt.Errorf("%w: host %q resolves to non-public address %s (add the host to ALLOWED_TARGET_HOSTS to permit it)", ErrBlocked, host, a.Unmap())
		}
	}
	return nil
}

func (p *Policy) resolverOrDefault() Resolver {
	if p == nil || p.resolver == nil {
		return net.DefaultResolver
	}
	return p.resolver
}

// HTTPClient returns a client for outgoing webhooks. Beyond validating the URL up front it re-validates
// every redirect hop and checks the address actually dialled, so a hostname that passes validation and then
// re-resolves to an internal address (DNS rebinding) is still refused at connect time.
func (p *Policy) HTTPClient(timeout time.Duration) *http.Client {
	dialer := &net.Dialer{
		Timeout: 5 * time.Second,
		Control: func(network, address string, _ syscall.RawConn) error {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return fmt.Errorf("%w: %v", ErrBlocked, err)
			}
			addr, err := netip.ParseAddr(host)
			if err != nil {
				return fmt.Errorf("%w: %v", ErrBlocked, err)
			}
			if IsPublicAddr(addr) || p.hostAllowed(host, port) {
				return nil
			}
			return fmt.Errorf("%w: refusing to connect to non-public address %s", ErrBlocked, addr.Unmap())
		},
	}
	transport := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			if p.hostAllowed(host, port) {
				// Allow-listed names may legitimately resolve to private addresses; skip the address check.
				return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, addr)
			}
			return dialer.DialContext(ctx, network, addr)
		},
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: timeout,
		MaxIdleConns:          8,
		IdleConnTimeout:       30 * time.Second,
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return fmt.Errorf("%w: too many redirects", ErrBlocked)
			}
			return p.ValidateURL(req.Context(), req.URL.String())
		},
	}
}
