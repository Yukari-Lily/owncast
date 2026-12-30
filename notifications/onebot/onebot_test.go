package onebot

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/owncast/owncast/models"
)

func TestViewerDedupeCacheBoundsMemory(t *testing.T) {
	cache := newViewerDedupeCache(2)
	k1 := viewerKey{ip: "1.1.1.1", userAgent: "ua1"}
	k2 := viewerKey{ip: "2.2.2.2", userAgent: "ua2"}
	k3 := viewerKey{ip: "3.3.3.3", userAgent: "ua3"}

	if !cache.markSeen(k1) {
		t.Fatal("expected k1 to be newly added")
	}
	if cache.markSeen(k1) {
		t.Fatal("expected k1 duplicate to be suppressed")
	}
	if !cache.markSeen(k2) {
		t.Fatal("expected k2 to be newly added")
	}
	// Adding k3 should evict oldest entry (k1).
	if !cache.markSeen(k3) {
		t.Fatal("expected k3 to be newly added")
	}
	if len(cache.entries) != 2 || cache.order.Len() != 2 {
		t.Fatalf("expected cache size 2, got entries=%d order=%d", len(cache.entries), cache.order.Len())
	}
	if !cache.markSeen(k1) {
		t.Fatal("expected evicted k1 to be treated as new again")
	}
}

func TestViewerDedupeCacheRemoveAllowsRetry(t *testing.T) {
	cache := newViewerDedupeCache(2)
	k1 := viewerKey{ip: "1.1.1.1", userAgent: "ua1"}
	k2 := viewerKey{ip: "2.2.2.2", userAgent: "ua2"}
	k3 := viewerKey{ip: "3.3.3.3", userAgent: "ua3"}

	// Removing a non-existent key must be a safe no-op.
	cache.remove(k1)

	if !cache.markSeen(k1) {
		t.Fatal("expected k1 to be added")
	}
	cache.remove(k1)
	if !cache.markSeen(k1) {
		t.Fatal("expected removed k1 to be allowed for retry")
	}
	if !cache.markSeen(k2) {
		t.Fatal("expected k2 to be added")
	}
	// Eviction must drop k1 (oldest after re-insert), not k2.
	if !cache.markSeen(k3) {
		t.Fatal("expected k3 to be added")
	}
	if cache.markSeen(k2) {
		t.Fatal("expected k2 to remain in cache")
	}
}

func TestViewerDedupeCacheLimitOneAndConcurrency(t *testing.T) {
	cache := newViewerDedupeCache(1)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				k := viewerKey{ip: "10.0.0.1", userAgent: string(rune('a' + (id+j)%10))}
				cache.markSeen(k)
				if j%3 == 0 {
					cache.remove(k)
				}
			}
		}(i)
	}
	wg.Wait()
	if len(cache.entries) > 1 || cache.order.Len() > 1 {
		t.Fatalf("expected cache bounded to 1, got entries=%d order=%d", len(cache.entries), cache.order.Len())
	}
}

func TestSendRejectsRedirectsAndChecksResponse(t *testing.T) {
	var authHeader string
	redirectSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://127.0.0.1:9/evil", http.StatusFound)
	}))
	defer redirectSrv.Close()

	err := send(models.OneBotConfiguration{
		APIURL:     redirectSrv.URL,
		TargetType: models.OneBotTargetGroup,
		TargetID:   "12345",
		Enabled:    true,
	}, "hello")
	if err == nil || !strings.Contains(err.Error(), "HTTP status 302") {
		t.Fatalf("expected redirect to fail with HTTP 302, got %v", err)
	}

	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authHeader = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","retcode":0}   `))
	}))
	defer okSrv.Close()

	if err := send(models.OneBotConfiguration{
		APIURL:      okSrv.URL,
		AccessToken: "secret",
		TargetType:  models.OneBotTargetPrivate,
		TargetID:    "67890",
		Enabled:     true,
	}, "hello"); err != nil {
		t.Fatalf("expected valid OneBot call to succeed, got %v", err)
	}
	if authHeader != "Bearer secret" {
		t.Fatalf("expected Bearer auth header, got %q", authHeader)
	}

	rejectSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"failed","retcode":1400,"wording":"denied"}`))
	}))
	defer rejectSrv.Close()

	err = send(models.OneBotConfiguration{
		APIURL:     rejectSrv.URL,
		TargetType: models.OneBotTargetGroup,
		TargetID:   "12345",
		Enabled:    true,
	}, "hello")
	if err == nil || !strings.Contains(err.Error(), "retcode 1400") {
		t.Fatalf("expected rejection error, got %v", err)
	}
}
