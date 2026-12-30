package controllers

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestIsSecureRequest(t *testing.T) {
	plain, _ := http.NewRequest(http.MethodPost, "http://example.com/api/viewer/auth", nil)
	plain.RemoteAddr = "127.0.0.1:12345"
	if isSecureRequest(plain) {
		t.Fatal("expected plain HTTP request to be insecure")
	}

	tlsReq, _ := http.NewRequest(http.MethodPost, "https://example.com/api/viewer/auth", nil)
	tlsReq.RemoteAddr = "203.0.113.5:54321"
	tlsReq.TLS = &tls.ConnectionState{}
	if !isSecureRequest(tlsReq) {
		t.Fatal("expected TLS request to be secure")
	}

	proxied, _ := http.NewRequest(http.MethodPost, "http://example.com/api/viewer/auth", nil)
	proxied.RemoteAddr = "127.0.0.1:12345"
	proxied.Header.Set("X-Forwarded-Proto", "https, http")
	if !isSecureRequest(proxied) {
		t.Fatal("expected trusted-proxy X-Forwarded-Proto https request to be secure")
	}

	directSpoof, _ := http.NewRequest(http.MethodPost, "http://example.com/api/viewer/auth", nil)
	directSpoof.RemoteAddr = "203.0.113.5:12345"
	directSpoof.Header.Set("X-Forwarded-Proto", "https")
	if isSecureRequest(directSpoof) {
		t.Fatal("expected untrusted direct X-Forwarded-Proto https header to be ignored")
	}

	httpProto, _ := http.NewRequest(http.MethodPost, "http://example.com/api/viewer/auth", nil)
	httpProto.RemoteAddr = "127.0.0.1:12345"
	httpProto.Header.Set("X-Forwarded-Proto", "http")
	if isSecureRequest(httpProto) {
		t.Fatal("expected X-Forwarded-Proto http request to be insecure")
	}
}

func TestViewerAuthClientIP(t *testing.T) {
	direct, _ := http.NewRequest(http.MethodPost, "http://example.com", nil)
	direct.RemoteAddr = "203.0.113.9:4444"
	direct.Header.Set("X-Forwarded-For", "198.51.100.1")
	if got := viewerAuthClientIP(direct); got != "203.0.113.9" {
		t.Fatalf("expected direct spoofed XFF to be ignored, got %q", got)
	}

	proxied, _ := http.NewRequest(http.MethodPost, "http://example.com", nil)
	proxied.RemoteAddr = "127.0.0.1:4444"
	proxied.Header.Set("X-Forwarded-For", "198.51.100.1,203.0.113.8:9999,10.0.0.1")
	if got := viewerAuthClientIP(proxied); got != "203.0.113.8" {
		t.Fatalf("expected right-most untrusted IP without spaces, got %q", got)
	}

	badXFF, _ := http.NewRequest(http.MethodPost, "http://example.com", nil)
	badXFF.RemoteAddr = "172.17.0.1:5555"
	badXFF.Header.Set("X-Forwarded-For", "not-an-ip")
	if got := viewerAuthClientIP(badXFF); got != "172.17.0.1" {
		t.Fatalf("expected fallback to proxy RemoteAddr instead of empty string, got %q", got)
	}
}

func TestViewerAuthRateLimiter(t *testing.T) {
	limiter := newViewerAuthRateLimiter()
	base := time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)

	for i := 0; i < viewerAuthMaxFailures-1; i++ {
		limiter.recordFailure("1.2.3.4", base)
		if limiter.isBlocked("1.2.3.4", base) {
			t.Fatalf("unexpected block after %d failures", i+1)
		}
	}

	limiter.recordFailure("1.2.3.4", base)
	if !limiter.isBlocked("1.2.3.4", base) {
		t.Fatal("expected IP to be blocked at failure limit")
	}

	// Window expiration unblocks the IP.
	if limiter.isBlocked("1.2.3.4", base.Add(viewerAuthFailureWindow)) {
		t.Fatal("expected IP to unblock after failure window expires")
	}

	// Reset clears failures immediately.
	limiter.recordFailure("5.6.7.8", base)
	limiter.reset("5.6.7.8")
	if limiter.isBlocked("5.6.7.8", base) {
		t.Fatal("expected reset IP not to be blocked")
	}
}

func TestViewerAuthRateLimiterConcurrencyAndCap(t *testing.T) {
	limiter := newViewerAuthRateLimiter()
	now := time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 300; i++ {
				key := "ip-" + string(rune('a'+id)) + "-" + time.Duration(i).String()
				limiter.recordFailure(key, now.Add(time.Duration(i)*time.Millisecond))
				_ = limiter.isBlocked(key, now)
			}
		}(g)
	}
	wg.Wait()

	limiter.mu.Lock()
	count := len(limiter.attempts)
	limiter.mu.Unlock()
	if count > viewerAuthMaxTrackedClients {
		t.Fatalf("expected tracked clients <= %d, got %d", viewerAuthMaxTrackedClients, count)
	}
}

func TestWriteViewerAuthJSONSetsHeadersBeforeStatus(t *testing.T) {
	rec := httptest.NewRecorder()
	writeViewerAuthJSON(rec, http.StatusTooManyRequests, map[string]bool{"authenticated": false})

	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected status 429, got %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("expected application/json Content-Type, got %q", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); cc == "" {
		t.Fatal("expected Cache-Control header to be set")
	}
	if body := strings.TrimSpace(rec.Body.String()); body != `{"authenticated":false}` {
		t.Fatalf("unexpected body %q", body)
	}
}
