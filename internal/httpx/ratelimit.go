package httpx

import (
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	maxKeys = 50_000 // memory stays bounded even when requests come from countless addresses
	// overflow is the shared budget for new addresses once maxKeys are being tracked.
	overflow = "\x00overflow"
)

// Limiter is an in-memory token bucket per key. One process serves the whole site, so no Redis is needed.
type Limiter struct {
	mu      sync.Mutex
	rate    float64 // tokens per second
	burst   float64
	buckets map[string]*bucket
	swept   time.Time
	now     func() time.Time
}

type bucket struct {
	tokens float64
	last   time.Time
}

func NewLimiter(perMinute, burst int) *Limiter {
	return &Limiter{rate: float64(perMinute) / 60, burst: float64(burst), buckets: map[string]*bucket{}, now: time.Now}
}

func (l *Limiter) Allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	b, ok := l.buckets[key]
	if !ok && len(l.buckets) >= maxKeys {
		l.sweep(now)
		if len(l.buckets) >= maxKeys {
			key = overflow
			b, ok = l.buckets[key]
		}
	}
	if !ok {
		b = &bucket{tokens: l.burst, last: now}
		l.buckets[key] = b
	}
	b.tokens = min(l.burst, b.tokens+now.Sub(b.last).Seconds()*l.rate)
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// sweep drops buckets that have refilled: they are the same as no bucket at all.
func (l *Limiter) sweep(now time.Time) {
	if now.Sub(l.swept) < 5*time.Second {
		return // a flood of new keys must not turn into a scan per request
	}
	l.swept = now
	for k, b := range l.buckets {
		if b.tokens+now.Sub(b.last).Seconds()*l.rate >= l.burst {
			delete(l.buckets, k)
		}
	}
}

// DailyCap counts events per UTC day and refuses after max.
type DailyCap struct {
	mu    sync.Mutex
	max   int
	day   string
	count int
}

func NewDailyCap(max int) *DailyCap { return &DailyCap{max: max} }

// KeyedDailyCap allows max events per key per UTC day, e.g. per visitor. Counts reset at midnight UTC.
type KeyedDailyCap struct {
	mu     sync.Mutex
	max    int
	day    string
	counts map[string]int
}

func NewKeyedDailyCap(max int) *KeyedDailyCap {
	return &KeyedDailyCap{max: max, counts: map[string]int{}}
}

func (d *KeyedDailyCap) Allow(key string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	today := time.Now().UTC().Format("2006-01-02")
	if today != d.day {
		d.day, d.counts = today, map[string]int{}
	}
	if _, ok := d.counts[key]; !ok && len(d.counts) >= maxKeys {
		key = overflow
	}
	if d.counts[key] >= d.max {
		return false
	}
	d.counts[key]++
	return true
}

func (d *DailyCap) Take() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	today := time.Now().UTC().Format("2006-01-02")
	if today != d.day {
		d.day, d.count = today, 0
	}
	if d.count >= d.max {
		return false
	}
	d.count++
	return true
}

// Limits holds the per-address budgets. Everybody on one Wi-Fi or mobile network can share an address,
// so the budgets fit a busy festival day and only stop machines.
type Limits struct {
	Reads, Writes, Uploads, Heavy, Files *Limiter
	perIP                                int // requests one address may have in progress
	total                                int // requests the whole server works on at once
	mu                                   sync.Mutex
	active                               map[string]int
	busy                                 int
}

func NewLimits() *Limits {
	return &Limits{
		Reads: NewLimiter(900, 300), Writes: NewLimiter(120, 60), Uploads: NewLimiter(120, 60),
		Heavy: NewLimiter(30, 15), Files: NewLimiter(6000, 3000),
		perIP: 100, total: 1000, active: map[string]int{},
	}
}

func (l *Limits) pick(r *http.Request) *Limiter {
	p := r.URL.Path
	switch {
	case !strings.HasPrefix(p, "/api/"):
		return l.Files
	case strings.HasPrefix(p, "/api/v1/admin/upload"):
		return l.Uploads
	case strings.HasPrefix(p, "/api/v1/admin/export/"), p == "/api/v1/admin/eval/export", p == "/api/v1/admin/reindex":
		return l.Heavy
	case r.Method != http.MethodGet && r.Method != http.MethodHead:
		return l.Writes
	}
	return l.Reads
}

func (l *Limits) enter(ip string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.busy >= l.total || l.active[ip] >= l.perIP {
		return false
	}
	l.busy++
	l.active[ip]++
	return true
}

func (l *Limits) leave(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.busy--
	if l.active[ip]--; l.active[ip] <= 0 {
		delete(l.active, ip)
	}
}

// drain reads what the client is still sending. Answering and closing before that resets the
// connection, and the browser then reports "no network" instead of the 429 it could wait out.
func drain(r *http.Request) {
	limit := int64(256 << 10)
	if strings.HasSuffix(r.URL.Path, "/admin/upload") {
		limit = 10 << 20
	}
	io.Copy(io.Discard, io.LimitReader(r.Body, limit))
}

// Guard refuses floods (429) and overload (503) before a request reaches the database or the disk.
func (l *Limits) Guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/health" {
			next.ServeHTTP(w, r)
			return
		}
		ip := ClientIP(r)
		if !l.pick(r).Allow(ip) {
			drain(r)
			w.Header().Set("Retry-After", "30")
			WriteError(w, r, TooMany())
			return
		}
		if !l.enter(ip) {
			w.Header().Set("Retry-After", "5")
			WriteError(w, r, Busy())
			return
		}
		defer l.leave(ip)
		next.ServeHTTP(w, r)
	})
}
