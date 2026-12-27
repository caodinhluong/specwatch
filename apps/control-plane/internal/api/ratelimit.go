package api

import (
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// Every password check costs about 50 ms of CPU and 16 MB of memory, so it is limited per caller.
	authAttemptsPerIP = 10
	// Guards one account against guessing from many addresses. The price: whoever controls a few addresses can
	// use up the attempts of an account and keep it from signing in for that long. Open sessions are not affected.
	loginAttemptsPerAccount = 30
	rateWindow              = time.Minute
)

type rateWindowState struct {
	count int
	ends  time.Time
}

// rateLimiter counts attempts per key in fixed one-minute windows. The zero value is ready to use.
//
// ponytail: counters live in this process, so N control-plane replicas allow N times the limit. Move them to
// Postgres or Redis when there are more than a few replicas.
type rateLimiter struct {
	mu        sync.Mutex
	windows   map[string]rateWindowState
	nextSweep time.Time
}

// take counts one attempt. It returns zero when the attempt is allowed, otherwise how long to wait.
func (l *rateLimiter) take(key string, limit int, now time.Time) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !now.Before(l.nextSweep) {
		for k, w := range l.windows {
			if !now.Before(w.ends) {
				delete(l.windows, k)
			}
		}
		l.nextSweep = now.Add(rateWindow)
	}
	w := l.windows[key]
	if !now.Before(w.ends) {
		w = rateWindowState{ends: now.Add(rateWindow)}
	}
	w.count++
	if l.windows == nil {
		l.windows = map[string]rateWindowState{}
	}
	l.windows[key] = w
	if w.count <= limit {
		return 0
	}
	if w.count == limit+1 {
		kind, _, _ := strings.Cut(key, ":") // the rest is an address or somebody's e-mail
		slog.Warn("sign-in limit reached", "limit", kind)
	}
	return w.ends.Sub(now)
}

// clientAddr is the address a request came from. X-Forwarded-For is written by the caller unless a proxy of
// ours appended to it, so it is read only when the operator states how many such proxies there are.
func clientAddr(r *http.Request, trustedProxyHops int) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if trustedProxyHops > 0 {
		hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
		if i := len(hops) - trustedProxyHops; i >= 0 {
			if _, err := netip.ParseAddr(strings.TrimSpace(hops[i])); err == nil {
				host = strings.TrimSpace(hops[i])
			}
		}
	}
	return host
}

// clientIP identifies the caller for rate limiting.
func clientIP(r *http.Request, trustedProxyHops int) string {
	host := clientAddr(r, trustedProxyHops)
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return host
	}
	if addr = addr.Unmap(); addr.Is6() {
		// One customer usually owns a whole /64.
		if prefix, err := addr.WithZone("").Prefix(64); err == nil {
			return prefix.String()
		}
	}
	return addr.String()
}

// allow counts one attempt under key and answers 429 when the limit is reached.
func (s *Server) allow(w http.ResponseWriter, key string, limit int) bool {
	wait := s.limiter.take(key, limit, time.Now())
	if wait <= 0 {
		return true
	}
	attemptsRefused.Add(1)
	w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
	writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "too many attempts, try again in a minute"})
	return false
}

// limitAuthAttempts covers the endpoints where a password or a one-time link can be guessed.
func (s *Server) limitAuthAttempts(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.Cfg.TrustedProxyHops == 0 && r.Header.Get("X-Forwarded-For") != "" {
			s.proxyHint.Do(func() {
				slog.WarnContext(r.Context(), "a sign-in request carries X-Forwarded-For but TRUSTED_PROXY_HOPS is 0; if there is a reverse proxy in front, all users share one sign-in limit")
			})
		}
		if s.allow(w, "auth:"+clientIP(r, s.Cfg.TrustedProxyHops), authAttemptsPerIP) {
			next.ServeHTTP(w, r)
		}
	})
}
