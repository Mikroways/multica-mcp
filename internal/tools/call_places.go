package tools

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"
)

// The short reads and the writes. One call keeps up to some MB of Multica in
// memory: the lists of the workspace, or an issue with its comments. Many at a
// time can use all the memory of the container, and then the service stops for
// all the users. The limits are per replica. The long reads have their own
// limits (long_reads.go) and take no place here.
const (
	maxCallsPerUser = 4
	maxCalls        = 8
	// maxWaitingPerUser is the most calls of a user in the queue: a call that
	// waits uses memory too.
	maxWaitingPerUser = 16
	// defaultCallWait is the most time that a call waits for a place. Claude
	// can make many calls at a time for one question: almost all of them end
	// in less than a second, so the user does not see the limit.
	defaultCallWait = 10 * time.Second
	// defaultCallBudget is the most time that a read keeps its place, as
	// defaultLongReadBudget. A write has no limit: a cut write can be half done.
	defaultCallBudget = 60 * time.Second
)

// There is no place for another call after the wait: the user, or the replica,
// is at the limit.
var (
	errUserCalls = errors.New("tools: too many calls of the user")
	errAllCalls  = errors.New("tools: too many calls")
)

// callPlaces counts the calls in progress, and has the queue of the ones that
// wait. The zero value is ready.
type callPlaces struct {
	mu     sync.Mutex
	total  int
	byUser map[string]int // oauth.UserID -> calls; no entry with 0
	queue  []*waiter      // the oldest first; none of them can take a place now
}

type waiter struct {
	user string
	got  chan struct{} // closed when the call has its place
}

// full returns nil if user can take a place. With the two limits reached, the
// error is the one of the user, who can do something about it.
func (p *callPlaces) full(user string) error {
	switch {
	case p.byUser[user] >= maxCallsPerUser:
		return errUserCalls
	case p.total >= maxCalls:
		return errAllCalls
	}
	return nil
}

func (p *callPlaces) take(user string) {
	if p.byUser == nil {
		p.byUser = map[string]int{}
	}
	p.total++
	p.byUser[user]++
}

// enter takes a place for user. With no place, it waits for one at most the
// time wait, and then returns errUserCalls or errAllCalls. A user with
// maxWaitingPerUser calls in the queue gets that error at once. The caller
// calls leave once for each enter without an error.
func (p *callPlaces) enter(ctx context.Context, user string, wait time.Duration) error {
	p.mu.Lock()
	full := p.full(user)
	if full == nil {
		p.take(user)
		p.mu.Unlock()
		return nil
	}
	waiting := 0
	for _, w := range p.queue {
		if w.user == user {
			waiting++
		}
	}
	if waiting >= maxWaitingPerUser {
		p.mu.Unlock()
		return full
	}
	w := &waiter{user: user, got: make(chan struct{})}
	p.queue = append(p.queue, w)
	p.mu.Unlock()

	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case <-w.got:
		return nil
	case <-ctx.Done():
	case <-t.C:
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	i := slices.Index(p.queue, w)
	if i < 0 {
		return nil // it got the place at the last moment
	}
	p.queue = slices.Delete(p.queue, i, i+1)
	if err := ctx.Err(); err != nil {
		return err
	}
	return p.full(user)
}

// leave gives a place of user back. The place goes to the first call of the
// queue that can take it.
func (p *callPlaces) leave(user string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.total--
	if p.byUser[user]--; p.byUser[user] == 0 {
		delete(p.byUser, user)
	}
	i := slices.IndexFunc(p.queue, func(w *waiter) bool { return p.full(w.user) == nil })
	if i < 0 {
		return
	}
	w := p.queue[i]
	p.queue = slices.Delete(p.queue, i, i+1)
	p.take(w.user)
	close(w.got)
}

// place is the place of one call. Only the goroutine of the call uses it.
type place struct {
	all  *callPlaces // nil: a call with no place (a long read)
	user string
	wait time.Duration
	held bool
}

// take waits for a place. See callPlaces.enter.
func (p *place) take(ctx context.Context) error {
	if p.all == nil || p.held {
		return nil
	}
	if err := p.all.enter(ctx, p.user, p.wait); err != nil {
		return err
	}
	p.held = true
	return nil
}

// free gives the place back, if the call has it.
func (p *place) free() {
	if p.held {
		p.held = false
		p.all.leave(p.user)
	}
}
