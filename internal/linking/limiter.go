package linking

import (
	"sync"
	"time"
)

// limiter applies two local limits on calls to Multica: perUser calls per
// user in userWindow, and global calls in total per minute (design §5.1).
// send-code uses 1 per 60 s per user and 4 per minute in total.
// verify-code uses 3 per minute per user and 15 per minute in total.
// The limits are per replica.
type limiter struct {
	mu         sync.Mutex
	now        func() time.Time
	perUser    int
	userWindow time.Duration
	global     int
	users      map[string][]time.Time
	all        []time.Time
}

func newLimiter(now func() time.Time, perUser int, userWindow time.Duration, global int) *limiter {
	return &limiter{now: now, perUser: perUser, userWindow: userWindow, global: global,
		users: map[string][]time.Time{}}
}

// since keeps the times of ts that are less than d before now.
func since(ts []time.Time, now time.Time, d time.Duration) []time.Time {
	keep := ts[:0]
	for _, t := range ts {
		if now.Sub(t) < d {
			keep = append(keep, t)
		}
	}
	return keep
}

// allow records a call for key and returns 0, or returns the time to wait.
func (l *limiter) allow(key string) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	for k, ts := range l.users {
		if ts = since(ts, now, l.userWindow); len(ts) == 0 {
			delete(l.users, k)
		} else {
			l.users[k] = ts
		}
	}
	l.all = since(l.all, now, time.Minute)

	if ts := l.users[key]; len(ts) >= l.perUser {
		return l.userWindow - now.Sub(ts[0])
	}
	if len(l.all) >= l.global {
		return time.Minute - now.Sub(l.all[0])
	}
	l.users[key] = append(l.users[key], now)
	l.all = append(l.all, now)
	return 0
}
