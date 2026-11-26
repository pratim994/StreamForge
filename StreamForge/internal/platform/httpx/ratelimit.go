package httpx

import (
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"
)

type rateEntry struct {
	started  time.Time
	count    int
	lastSeen time.Time
}
type RateLimiter struct {
	mu             sync.Mutex
	entries        map[string]rateEntry
	limit, maxKeys int
	window         time.Duration
	now            func() time.Time
}

func NewRateLimiter(limit int, window time.Duration, maxKeys int) *RateLimiter {
	if limit < 1 {
		limit = 1
	}
	if window <= 0 {
		window = time.Second
	}
	if maxKeys < 1 {
		maxKeys = 1
	}
	return &RateLimiter{entries: make(map[string]rateEntry), limit: limit, window: window, maxKeys: maxKeys, now: time.Now}
}
func (l *RateLimiter) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		allowed, retry := l.allow(clientIP(r), l.now())
		if !allowed {
			w.Header().Set("Retry-After", strconv.Itoa(int(retry.Seconds())+1))
			WriteError(w, http.StatusTooManyRequests, "rate_limited", "too many requests")
			return
		}
		next.ServeHTTP(w, r)
	})
}
func (l *RateLimiter) allow(key string, now time.Time) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	entry, ok := l.entries[key]
	if !ok {
		if len(l.entries) >= l.maxKeys {
			l.evictOldest()
		}
		l.entries[key] = rateEntry{started: now, count: 1, lastSeen: now}
		return true, 0
	}
	if now.Sub(entry.started) >= l.window {
		entry = rateEntry{started: now, count: 1, lastSeen: now}
		l.entries[key] = entry
		return true, 0
	}
	entry.lastSeen = now
	if entry.count >= l.limit {
		l.entries[key] = entry
		return false, l.window - now.Sub(entry.started)
	}
	entry.count++
	l.entries[key] = entry
	return true, 0
}
func (l *RateLimiter) evictOldest() {
	var oldest string
	var seen time.Time
	first := true
	for key, e := range l.entries {
		if first || e.lastSeen.Before(seen) {
			oldest, seen, first = key, e.lastSeen, false
		}
	}
	delete(l.entries, oldest)
}
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil {
		return host
	}
	return r.RemoteAddr
}
