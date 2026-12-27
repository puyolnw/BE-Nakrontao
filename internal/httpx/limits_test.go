package httpx

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestLimiterMemoryIsBounded(t *testing.T) {
	now := time.Unix(0, 0)
	l := NewLimiter(60, 2)
	l.now = func() time.Time { return now }
	for i := 0; i < maxKeys+5000; i++ {
		l.Allow(fmt.Sprint(i))
	}
	if len(l.buckets) > maxKeys+1 {
		t.Fatalf("%d buckets kept", len(l.buckets))
	}
	if l.Allow("one more stranger") {
		t.Fatal("strangers must share one budget during a flood")
	}
	now = now.Add(time.Minute)
	if !l.Allow("visitor after the flood") || len(l.buckets) > 10 {
		t.Fatalf("limiter did not recover, %d buckets", len(l.buckets))
	}
}

func TestIPv6CountsPerNetwork(t *testing.T) {
	a, b := httptest.NewRequest("GET", "/", nil), httptest.NewRequest("GET", "/", nil)
	a.RemoteAddr, b.RemoteAddr = "[2001:db8:1:2::1]:1", "[2001:db8:1:2:ffff::9]:1"
	if ClientIP(a) != ClientIP(b) {
		t.Fatal("one /64 must be one visitor")
	}
}

func TestGuardLimits(t *testing.T) {
	l := NewLimits()
	l.perIP = 2
	hold, entered := make(chan struct{}), make(chan struct{}, 9)
	h := l.Guard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow" {
			entered <- struct{}{}
			<-hold
		}
	}))
	get := func(method, path string) int {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, path, nil))
		return w.Code
	}
	done := make(chan int, 2)
	for range 2 {
		go func() { done <- get("GET", "/slow") }()
	}
	<-entered
	<-entered
	if c := get("GET", "/slow"); c != http.StatusServiceUnavailable {
		t.Fatalf("third parallel request: %d", c)
	}
	close(hold)
	<-done
	<-done
	// Twenty pictures at once must fit; a machine sending hundreds must not.
	for i := range 20 {
		if c := get("POST", "/api/v1/admin/upload"); c != 200 {
			t.Fatalf("upload %d refused: %d", i, c)
		}
	}
	last := 0
	for range 100 {
		last = get("POST", "/api/v1/track")
	}
	if last != http.StatusTooManyRequests {
		t.Fatalf("flood of writes not stopped: %d", last)
	}
}
