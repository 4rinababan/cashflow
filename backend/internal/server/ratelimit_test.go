package server

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"

	"golang.org/x/time/rate"
)

func TestIPRateLimiter_AllowsUpToBurstThenRejects(t *testing.T) {
	limiter := newIPRateLimiter(rate.Limit(1), 2)
	if !limiter.allow("1.2.3.4") {
		t.Error("first request should be allowed")
	}
	if !limiter.allow("1.2.3.4") {
		t.Error("second request (within burst) should be allowed")
	}
	if limiter.allow("1.2.3.4") {
		t.Error("third immediate request should be rejected (burst exhausted)")
	}
}

func TestIPRateLimiter_TracksEachIPIndependently(t *testing.T) {
	limiter := newIPRateLimiter(rate.Limit(1), 1)
	if !limiter.allow("1.1.1.1") {
		t.Fatal("first IP's first request should be allowed")
	}
	if !limiter.allow("2.2.2.2") {
		t.Error("a different IP must not share the first IP's bucket")
	}
}

func TestIPRateLimiter_RefillsOverTime(t *testing.T) {
	limiter := newIPRateLimiter(rate.Limit(50), 1) // fast refill so the test doesn't sleep long
	if !limiter.allow("1.2.3.4") {
		t.Fatal("first request should be allowed")
	}
	if limiter.allow("1.2.3.4") {
		t.Fatal("immediate second request should be rejected")
	}
	time.Sleep(40 * time.Millisecond)
	if !limiter.allow("1.2.3.4") {
		t.Error("request after the refill interval should be allowed")
	}
}

func TestClientIP_ParsesHostFromRemoteAddr(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "203.0.113.5:54321"
	if got := (clientIPResolver{}).clientIP(req); got != "203.0.113.5" {
		t.Errorf("clientIP() = %q, want 203.0.113.5", got)
	}
}

func TestWithRateLimit_Returns429OnceLimitExceeded(t *testing.T) {
	limiter := newIPRateLimiter(rate.Limit(1), 1)
	handler := withRateLimit(limiter, clientIPResolver{}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	newRequest := func() *http.Request {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.RemoteAddr = "9.9.9.9:1111"
		return req
	}

	first := httptest.NewRecorder()
	handler.ServeHTTP(first, newRequest())
	if first.Code != http.StatusOK {
		t.Fatalf("first request status = %d, want 200", first.Code)
	}

	second := httptest.NewRecorder()
	handler.ServeHTTP(second, newRequest())
	if second.Code != http.StatusTooManyRequests {
		t.Errorf("second request status = %d, want 429", second.Code)
	}
}

func TestClientIP_IgnoresForwardedForFromAnUntrustedPeer(t *testing.T) {
	ips := clientIPResolver{trusted: []netip.Prefix{netip.MustParsePrefix("172.18.0.0/16")}}
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "198.51.100.7:4000"
	req.Header.Set("X-Forwarded-For", "203.0.113.99")
	if got := ips.clientIP(req); got != "198.51.100.7" {
		t.Errorf("clientIP() = %q, want the untrusted peer 198.51.100.7", got)
	}
}

func TestClientIP_UsesRightmostUntrustedForwardedForBehindATrustedProxy(t *testing.T) {
	ips := clientIPResolver{trusted: []netip.Prefix{netip.MustParsePrefix("172.18.0.0/16")}}
	cases := []struct{ name, xff, want string }{
		{"single", "203.0.113.5", "203.0.113.5"},
		{"client-spoofed left entry ignored", "1.1.1.1, 203.0.113.5", "203.0.113.5"},
		{"trusted hops skipped", "203.0.113.5, 172.18.0.9", "203.0.113.5"},
		{"no header falls back to peer", "", "172.18.0.2"},
		{"garbage falls back to peer", "1.1.1.1, nope", "172.18.0.2"},
		{"ipv4-mapped ipv6 unmapped", "::ffff:203.0.113.5", "203.0.113.5"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.RemoteAddr = "172.18.0.2:4000"
			if c.xff != "" {
				req.Header.Set("X-Forwarded-For", c.xff)
			}
			if got := ips.clientIP(req); got != c.want {
				t.Errorf("clientIP() = %q, want %q", got, c.want)
			}
		})
	}
}

func TestWithRateLimit_BehindAProxyLimitsEachClientSeparately(t *testing.T) {
	ips := clientIPResolver{trusted: []netip.Prefix{netip.MustParsePrefix("172.18.0.0/16")}}
	limiter := newIPRateLimiter(rate.Limit(1), 1)
	handler := withRateLimit(limiter, ips, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	send := func(client string) int {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.RemoteAddr = "172.18.0.2:4000" // every request arrives via the proxy
		req.Header.Set("X-Forwarded-For", client)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec.Code
	}

	if send("203.0.113.1") != http.StatusOK {
		t.Fatal("client A first request should pass")
	}
	if send("203.0.113.1") != http.StatusTooManyRequests {
		t.Fatal("client A second request should be limited")
	}
	if code := send("203.0.113.2"); code != http.StatusOK {
		t.Fatalf("client B status = %d, want 200: one client must not lock out the others", code)
	}
}

func TestClientIP_UsesCFConnectingIPOnlyWhenTheWholeChainIsTrusted(t *testing.T) {
	ips := clientIPResolver{trusted: []netip.Prefix{
		netip.MustParsePrefix("172.18.0.0/16"),   // proxy network
		netip.MustParsePrefix("173.245.48.0/20"), // a Cloudflare range
	}}
	cases := []struct{ name, xff, cf, want string }{
		{"via cloudflare", "173.245.48.10", "203.0.113.5", "203.0.113.5"},
		{"direct to origin: spoofed header ignored", "198.51.100.7", "203.0.113.5", "198.51.100.7"},
		{"via cloudflare without header falls back to peer", "173.245.48.10", "", "172.18.0.2"},
		{"garbage header falls back to peer", "173.245.48.10", "nope", "172.18.0.2"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.RemoteAddr = "172.18.0.2:4000"
			req.Header.Set("X-Forwarded-For", c.xff)
			if c.cf != "" {
				req.Header.Set("CF-Connecting-IP", c.cf)
			}
			if got := ips.clientIP(req); got != c.want {
				t.Errorf("clientIP() = %q, want %q", got, c.want)
			}
		})
	}
}
