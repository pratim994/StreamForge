package httpx

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestRateLimiterBoundsEntriesAndAllowsAfterWindow(t *testing.T) {
	l := NewRateLimiter(1, time.Minute, 1)
	now := time.Now()
	if ok, _ := l.allow("one", now); !ok {
		t.Fatal("first request rejected")
	}
	if ok, retry := l.allow("one", now.Add(time.Second)); ok || retry <= 0 {
		t.Fatal("second request should be limited")
	}
	if ok, _ := l.allow("two", now.Add(2*time.Second)); !ok {
		t.Fatal("new client should be admitted")
	}
	if len(l.entries) != 1 {
		t.Fatalf("entries=%d exceeds configured bound", len(l.entries))
	}
	if ok, _ := l.allow("two", now.Add(63*time.Second)); !ok {
		t.Fatal("request after window was rejected")
	}
}
func TestRateLimiterReturns429(t *testing.T) {
	l := NewRateLimiter(1, time.Hour, 10)
	handler := l.Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }))
	for i := 0; i < 2; i++ {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = "192.0.2.10:1234"
		handler.ServeHTTP(w, r)
		if i == 0 && w.Code != 204 {
			t.Fatalf("first status %d", w.Code)
		}
		if i == 1 && (w.Code != 429 || w.Header().Get("Retry-After") == "") {
			t.Fatalf("second status=%d headers=%v", w.Code, w.Header())
		}
	}
}
