package server

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

// ipRateLimiter is a simple in-memory, per-IP token-bucket limiter — enough
// for a single-instance deployment (Phase 7's scope; the only one this app
// has — see docs/roadmap.md). If this ever runs behind more than one
// instance, per-IP state needs to move somewhere shared (e.g. Redis)
// instead of living in each instance's memory. Entries not seen in a while
// are swept so memory doesn't grow unbounded from one-off/spoofed IPs.
type ipRateLimiter struct {
	mu       sync.Mutex
	limiters map[string]*rateLimiterEntry
	rate     rate.Limit
	burst    int
}

type rateLimiterEntry struct {
	limiter  *rate.Limiter
	lastSeen time.Time
}

func newIPRateLimiter(r rate.Limit, burst int) *ipRateLimiter {
	l := &ipRateLimiter{limiters: make(map[string]*rateLimiterEntry), rate: r, burst: burst}
	go l.sweepLoop()
	return l
}

func (l *ipRateLimiter) allow(ip string) bool {
	l.mu.Lock()
	entry, ok := l.limiters[ip]
	if !ok {
		entry = &rateLimiterEntry{limiter: rate.NewLimiter(l.rate, l.burst)}
		l.limiters[ip] = entry
	}
	entry.lastSeen = time.Now()
	limiter := entry.limiter
	l.mu.Unlock()
	return limiter.Allow()
}

func (l *ipRateLimiter) sweepLoop() {
	ticker := time.NewTicker(10 * time.Minute)
	defer ticker.Stop()
	for range ticker.C {
		cutoff := time.Now().Add(-30 * time.Minute)
		l.mu.Lock()
		for ip, entry := range l.limiters {
			if entry.lastSeen.Before(cutoff) {
				delete(l.limiters, ip)
			}
		}
		l.mu.Unlock()
	}
}

// withRateLimit rejects a request with 429 once its client IP, as ips
// resolves it, exceeds limiter's rate.
func withRateLimit(limiter *ipRateLimiter, ips clientIPResolver, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !limiter.allow(ips.clientIP(r)) {
			writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "too many requests, please slow down"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

// clientIPResolver finds the address a request came from. Behind a reverse
// proxy every request's RemoteAddr is the proxy, so with no trusted proxies
// configured all clients would share one rate-limit bucket. X-Forwarded-For
// is only read when the direct peer is a trusted proxy; anyone else could
// put any address in it.
type clientIPResolver struct {
	trusted []netip.Prefix
}

func (c clientIPResolver) clientIP(r *http.Request) string {
	peer := remoteHost(r)
	if !c.isTrusted(peer) {
		return peer
	}
	// Walk X-Forwarded-For right to left: each trusted proxy appended the
	// address it received from, so the first untrusted entry is the client.
	// Entries left of it were written by the client and are ignored.
	entries := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(entries) - 1; i >= 0; i-- {
		addr, err := netip.ParseAddr(strings.TrimSpace(entries[i]))
		if err != nil {
			return peer // malformed: fall back to the proxy rather than trust it
		}
		if !c.isTrusted(addr.Unmap().String()) {
			return addr.Unmap().String()
		}
	}
	// Every hop is a trusted proxy. With Cloudflare in front, the hop nearest
	// the client is a Cloudflare edge, which does not append the client to
	// X-Forwarded-For in a way the next proxy keeps, but sets
	// CF-Connecting-IP. It is believed only here, where the whole chain is
	// trusted; a request sent straight to the origin fails the walk above.
	if addr, err := netip.ParseAddr(strings.TrimSpace(r.Header.Get("CF-Connecting-IP"))); err == nil {
		return addr.Unmap().String()
	}
	return peer
}

func (c clientIPResolver) isTrusted(ip string) bool {
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	for _, p := range c.trusted {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

func remoteHost(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
