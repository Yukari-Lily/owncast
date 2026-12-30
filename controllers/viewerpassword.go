package controllers

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/owncast/owncast/core/data"
	"github.com/owncast/owncast/router/middleware"
	log "github.com/sirupsen/logrus"
)

const (
	viewerAuthMaxBodyBytes      = 4096
	viewerAuthMaxFailures       = 10
	viewerAuthFailureWindow     = 5 * time.Minute
	viewerAuthMaxTrackedClients = 2048
)

type viewerAuthAttempt struct {
	windowStart time.Time
	failures    int
}

type viewerAuthRateLimiter struct {
	mu       sync.Mutex
	attempts map[string]viewerAuthAttempt
}

var defaultViewerAuthLimiter = newViewerAuthRateLimiter()

func newViewerAuthRateLimiter() *viewerAuthRateLimiter {
	return &viewerAuthRateLimiter{
		attempts: make(map[string]viewerAuthAttempt),
	}
}

func (l *viewerAuthRateLimiter) isBlocked(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	entry, ok := l.attempts[key]
	if !ok {
		return false
	}
	if now.Sub(entry.windowStart) >= viewerAuthFailureWindow {
		delete(l.attempts, key)
		return false
	}
	return entry.failures >= viewerAuthMaxFailures
}

func (l *viewerAuthRateLimiter) recordFailure(key string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()

	entry, ok := l.attempts[key]
	if !ok || now.Sub(entry.windowStart) >= viewerAuthFailureWindow {
		if !ok && len(l.attempts) >= viewerAuthMaxTrackedClients {
			l.evictExpiredLocked(now)
			if len(l.attempts) >= viewerAuthMaxTrackedClients {
				// Evict the oldest window entry to keep memory bounded.
				var oldestKey string
				var oldestTime time.Time
				first := true
				for k, v := range l.attempts {
					if first || v.windowStart.Before(oldestTime) {
						oldestKey = k
						oldestTime = v.windowStart
						first = false
					}
				}
				if !first {
					delete(l.attempts, oldestKey)
				}
			}
		}
		l.attempts[key] = viewerAuthAttempt{windowStart: now, failures: 1}
		return
	}

	entry.failures++
	l.attempts[key] = entry
}

func (l *viewerAuthRateLimiter) reset(key string) {
	l.mu.Lock()
	delete(l.attempts, key)
	l.mu.Unlock()
}

func (l *viewerAuthRateLimiter) evictExpiredLocked(now time.Time) {
	for k, v := range l.attempts {
		if now.Sub(v.windowStart) >= viewerAuthFailureWindow {
			delete(l.attempts, k)
		}
	}
}

func parseRemoteHost(remoteAddr string) string {
	trimmed := strings.TrimSpace(remoteAddr)
	if host, _, err := net.SplitHostPort(trimmed); err == nil {
		return host
	}
	return strings.Trim(trimmed, "[]")
}

func isTrustedProxyIP(host string) bool {
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	return ip.IsLoopback() || ip.IsPrivate()
}

func isTrustedProxyRemoteAddr(remoteAddr string) bool {
	return isTrustedProxyIP(parseRemoteHost(remoteAddr))
}

// viewerAuthClientIP extracts the rate-limit key without collapsing parse errors
// into a shared empty string and only trusts X-Forwarded-For from loopback or
// private reverse proxies (taking the right-most untrusted IP).
func viewerAuthClientIP(r *http.Request) string {
	remoteHost := parseRemoteHost(r.RemoteAddr)
	if !isTrustedProxyIP(remoteHost) {
		return remoteHost
	}

	xff := r.Header.Get("X-Forwarded-For")
	if xff == "" {
		return remoteHost
	}

	parts := strings.Split(xff, ",")
	fallback := ""
	for i := len(parts) - 1; i >= 0; i-- {
		candidate := parseRemoteHost(parts[i])
		if ip := net.ParseIP(candidate); ip != nil {
			if !ip.IsLoopback() && !ip.IsPrivate() {
				return ip.String()
			}
			if fallback == "" {
				fallback = ip.String()
			}
		}
	}
	if fallback != "" {
		return fallback
	}
	return remoteHost
}

func isSecureRequest(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	if !isTrustedProxyRemoteAddr(r.RemoteAddr) {
		return false
	}
	proto := strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0]
	return strings.EqualFold(strings.TrimSpace(proto), "https")
}

func writeViewerAuthJSON(w http.ResponseWriter, status int, payload interface{}) {
	w.Header().Set("Content-Type", "application/json")
	middleware.DisableCache(w)
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		log.Errorln("Unable to encode viewer auth response:", err)
	}
}

// VerifyViewerPassword handles the viewer password verification request.
func VerifyViewerPassword(w http.ResponseWriter, r *http.Request) {
	middleware.EnableCors(w)

	if r.Method == "OPTIONS" {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.WriteHeader(http.StatusNoContent)
		return
	}

	if r.Method != http.MethodPost {
		WriteSimpleResponse(w, false, r.Method+" not supported")
		return
	}

	type viewerAuthRequest struct {
		Password string `json:"password"`
	}

	type viewerAuthResponse struct {
		Authenticated bool `json:"authenticated"`
	}

	// Check if viewer password is enabled
	if !data.GetViewerPasswordEnabled() {
		writeViewerAuthJSON(w, http.StatusOK, viewerAuthResponse{Authenticated: true})
		return
	}

	clientIP := viewerAuthClientIP(r)
	now := time.Now()
	if defaultViewerAuthLimiter.isBlocked(clientIP, now) {
		writeViewerAuthJSON(w, http.StatusTooManyRequests, viewerAuthResponse{Authenticated: false})
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, viewerAuthMaxBodyBytes)
	decoder := json.NewDecoder(r.Body)
	var request viewerAuthRequest
	if err := decoder.Decode(&request); err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			writeViewerAuthJSON(w, http.StatusRequestEntityTooLarge, viewerAuthResponse{Authenticated: false})
			return
		}
		log.Warnln("Unable to parse viewer auth request:", err)
		writeViewerAuthJSON(w, http.StatusOK, viewerAuthResponse{Authenticated: false})
		return
	}

	if request.Password == "" {
		writeViewerAuthJSON(w, http.StatusOK, viewerAuthResponse{Authenticated: false})
		return
	}

	viewerPassword := data.GetViewerPassword()
	if viewerPassword == "" {
		writeViewerAuthJSON(w, http.StatusOK, viewerAuthResponse{Authenticated: false})
		return
	}

	// Constant-time comparison to prevent timing attacks
	if subtle.ConstantTimeCompare([]byte(request.Password), []byte(viewerPassword)) != 1 {
		defaultViewerAuthLimiter.recordFailure(clientIP, now)
		writeViewerAuthJSON(w, http.StatusOK, viewerAuthResponse{Authenticated: false})
		return
	}

	defaultViewerAuthLimiter.reset(clientIP)

	// Password is correct, set cookie
	cookieValue := data.GenerateViewerAuthCookieValue()
	if cookieValue == "" {
		writeViewerAuthJSON(w, http.StatusInternalServerError, viewerAuthResponse{Authenticated: false})
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     data.ViewerAuthCookieName,
		Value:    cookieValue,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isSecureRequest(r),
		// Cookie valid for 30 days
		MaxAge: 30 * 24 * 60 * 60,
	})

	writeViewerAuthJSON(w, http.StatusOK, viewerAuthResponse{Authenticated: true})
}

// CheckViewerAuth checks if the viewer has a valid auth cookie.
func CheckViewerAuth(r *http.Request) bool {
	return data.CheckViewerAuthCookie(r)
}

// GetViewerAuthStatus returns the current viewer authentication status.
func GetViewerAuthStatus(w http.ResponseWriter, r *http.Request) {
	middleware.EnableCors(w)
	w.Header().Set("Content-Type", "application/json")

	type viewerAuthStatusResponse struct {
		PasswordEnabled bool `json:"passwordEnabled"`
		Authenticated   bool `json:"authenticated"`
	}

	response := viewerAuthStatusResponse{
		PasswordEnabled: data.GetViewerPasswordEnabled(),
		Authenticated:   data.CheckViewerAuthCookie(r),
	}

	if err := json.NewEncoder(w).Encode(response); err != nil {
		log.Errorln(err)
	}
}
