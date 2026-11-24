package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestRateLimiter_Allow(t *testing.T) {
	rl := NewRateLimiter(3, 1*time.Minute)

	for i := 0; i < 3; i++ {
		if !rl.Allow("1.2.3.4") {
			t.Fatalf("request %d should be allowed", i+1)
		}
	}

	if rl.Allow("1.2.3.4") {
		t.Error("4th request should be rate limited")
	}

	// Different IP should still be allowed
	if !rl.Allow("5.6.7.8") {
		t.Error("different IP should be allowed")
	}
}

func TestRateLimiter_WindowReset(t *testing.T) {
	rl := NewRateLimiter(1, 50*time.Millisecond)

	if !rl.Allow("1.2.3.4") {
		t.Fatal("first request should be allowed")
	}
	if rl.Allow("1.2.3.4") {
		t.Fatal("second request should be rate limited")
	}

	time.Sleep(60 * time.Millisecond)

	if !rl.Allow("1.2.3.4") {
		t.Error("request after window should be allowed")
	}
}

func TestRateLimitMiddleware(t *testing.T) {
	mw := RateLimit(2, 1*time.Minute)
	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.RemoteAddr = "10.0.0.1:1234"
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("request %d: expected 200, got %d", i+1, rec.Code)
		}
	}

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "10.0.0.1:1234"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Errorf("expected 429, got %d", rec.Code)
	}
}

func TestRateLimitMiddleware_XForwardedFor(t *testing.T) {
	mw := RateLimit(1, 1*time.Minute)
	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	// First request. Caddy appends the real client IP (10.0.0.1) as the last
	// XFF entry; the leftmost value is attacker-supplied.
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "proxy:1234"
	req.Header.Set("X-Forwarded-For", "198.51.100.1, 10.0.0.1")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}

	// Second request from the SAME real client, but with a different spoofed
	// leftmost value. This must still be rate-limited — the attacker cannot
	// escape the bucket by rotating the client-supplied portion of XFF.
	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "proxy:5678"
	req.Header.Set("X-Forwarded-For", "198.51.100.2, 10.0.0.1")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Errorf("expected 429 for same real client IP despite rotated spoofed XFF, got %d", rec.Code)
	}
}

// TestClientIP covers every branch of ClientIP directly. The rightmost entry is
// the only part of X-Forwarded-For a client cannot write (Caddy appends it), so
// everything to its left must be ignored.
//
// Note ClientIP does not validate IP syntax — the value is an opaque bucket key,
// and only the proxy can write the position we read.
func TestClientIP(t *testing.T) {
	cases := []struct {
		name       string
		remoteAddr string
		xff        string
		want       string
	}{
		{"rightmost beats spoofed prefix", "172.18.0.5:443", "198.51.100.1, 203.0.113.7", "203.0.113.7"},
		{"long spoofed chain", "172.18.0.5:443", "a, b, c, 203.0.113.7", "203.0.113.7"},
		{"single entry", "172.18.0.5:443", "203.0.113.7", "203.0.113.7"},
		{"whitespace padding", "172.18.0.5:443", "  198.51.100.1 , 203.0.113.7  ", "203.0.113.7"},
		{"trailing comma falls through", "10.1.2.3:5555", "203.0.113.7, ", "10.1.2.3"},
		{"whitespace-only header falls through", "10.1.2.3:5555", "   ", "10.1.2.3"},
		{"no header strips port", "10.1.2.3:5555", "", "10.1.2.3"},
		{"no header no port", "10.1.2.3", "", "10.1.2.3"},
		{"ipv6 peer with port", "[2001:db8::1]:443", "", "2001:db8::1"},
		{"bare ipv6 peer", "2001:db8::1", "", "2001:db8::1"},
		{"ipv6 in xff", "172.18.0.5:443", "2001:db8::1", "2001:db8::1"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.RemoteAddr = tc.remoteAddr
			if tc.xff != "" {
				req.Header.Set("X-Forwarded-For", tc.xff)
			}
			if got := ClientIP(req); got != tc.want {
				t.Errorf("ClientIP() = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestRateLimitMiddleware_IgnoresEphemeralPort pins the port-stripping half of
// ClientIP. TestRateLimitMiddleware cannot: it reuses one identical
// RemoteAddr:port, so it passes with or without net.SplitHostPort. Without the
// stripping, each new TCP connection from one host would get its own bucket.
func TestRateLimitMiddleware_IgnoresEphemeralPort(t *testing.T) {
	mw := RateLimit(1, 1*time.Minute)
	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "10.0.0.1:1111"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "10.0.0.1:2222"
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Errorf("expected 429 for the same host on a new port, got %d", rec.Code)
	}
}

// TestRateLimitMiddleware_DistinctClientsGetOwnBuckets brackets the fix from
// the opposite side. A "fix" that always keyed on r.RemoteAddr would pass both
// the X-Forwarded-For and ephemeral-port tests while collapsing every visitor
// on the internet into one bucket, because in production RemoteAddr is always
// Caddy's container address.
func TestRateLimitMiddleware_DistinctClientsGetOwnBuckets(t *testing.T) {
	mw := RateLimit(1, 1*time.Minute)
	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	for _, clientIP := range []string{"10.0.0.1", "10.0.0.2"} {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.RemoteAddr = "proxy:1234"
		req.Header.Set("X-Forwarded-For", "198.51.100.9, "+clientIP)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Errorf("client %s should have its own bucket, got %d", clientIP, rec.Code)
		}
	}
}
