package linking

import (
	"sync"
	"time"
)

// limiter applies the local limits of send-code (design §5.1, step 3):
// one send per user every perUser, and perMinute sends in total per minute.
// The limits are per replica.
type limiter struct {
	mu        sync.Mutex
	now       func() time.Time
	perUser   time.Duration
	perMinute int
	last      map[string]time.Time
	window    []time.Time
}

func newLimiter(now func() time.Time, perUser time.Duration, perMinute int) *limiter {
	return &limiter{now: now, perUser: perUser, perMinute: perMinute, last: map[string]time.Time{}}
}

// allow records a send for key and returns 0, or returns the time to wait.
func (l *limiter) allow(key string) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	for k, t := range l.last {
		if now.Sub(t) >= l.perUser {
			delete(l.last, k)
		}
	}
	keep := l.window[:0]
	for _, t := range l.window {
		if now.Sub(t) < time.Minute {
			keep = append(keep, t)
		}
	}
	l.window = keep

	if t, ok := l.last[key]; ok {
		return l.perUser - now.Sub(t)
	}
	if len(l.window) >= l.perMinute {
		return time.Minute - now.Sub(l.window[0])
	}
	l.last[key] = now
	l.window = append(l.window, now)
	return 0
}
