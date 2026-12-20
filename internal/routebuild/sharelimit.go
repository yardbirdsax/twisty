package routebuild

import (
	"sync"
	"time"
)

// Share rate limit: each account may call the share endpoint at most
// shareRateMax times per shareRateWindow.
const (
	shareRateMax    = 10
	shareRateWindow = time.Minute
)

// rateLimiter is a per-key fixed-window limiter. Each key's window is
// independent, so one user hitting the limit never affects another.
type rateLimiter struct {
	max    int
	window time.Duration
	now    func() time.Time

	mu      sync.Mutex
	windows map[string]*rateWindow
}

type rateWindow struct {
	start time.Time
	count int
}

func newRateLimiter(max int, window time.Duration) *rateLimiter {
	return &rateLimiter{max: max, window: window, now: time.Now, windows: map[string]*rateWindow{}}
}

// allow records an attempt for key. If the limit is exceeded it returns false
// and how long until the key's window resets.
func (l *rateLimiter) allow(key string) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	// Drop expired windows so the map does not grow with every account seen.
	for k, w := range l.windows {
		if now.Sub(w.start) >= l.window {
			delete(l.windows, k)
		}
	}
	w, ok := l.windows[key]
	if !ok {
		w = &rateWindow{start: now}
		l.windows[key] = w
	}
	if w.count >= l.max {
		return false, w.start.Add(l.window).Sub(now)
	}
	w.count++
	return true, 0
}
