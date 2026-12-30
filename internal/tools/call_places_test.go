package tools

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

// enterAll takes n places for user.
func enterAll(t *testing.T, p *callPlaces, user string, n int) {
	t.Helper()
	for i := range n {
		if err := p.enter(t.Context(), user, 0); err != nil {
			t.Fatalf("place %d of %s: %v", i+1, user, err)
		}
	}
}

func TestCallPlacesLimits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var p callPlaces
		enterAll(t, &p, "ana", 4)
		start := time.Now()
		if err := p.enter(t.Context(), "ana", 10*time.Second); !errors.Is(err, errUserCalls) {
			t.Errorf("fifth place of a user: %v", err)
		}
		if d := time.Since(start); d != 10*time.Second {
			t.Errorf("waited %v, want 10 s", d)
		}
		enterAll(t, &p, "beto", 4)
		if err := p.enter(t.Context(), "carla", 10*time.Second); !errors.Is(err, errAllCalls) {
			t.Errorf("ninth place: %v", err)
		}
		// The two limits: the user can do something about their own calls.
		if err := p.enter(t.Context(), "ana", time.Second); !errors.Is(err, errUserCalls) {
			t.Errorf("two limits: %v", err)
		}
		// The calls that gave up are not in the queue: the places are free.
		for range 4 {
			p.leave("ana")
			p.leave("beto")
		}
		enterAll(t, &p, "carla", 4)
		enterAll(t, &p, "ana", 4)
	})
}

// A place goes to the call that waits for the longest time and can take it.
// A user at their limit does not stop the others.
func TestCallPlacesOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var p callPlaces
		enterAll(t, &p, "ana", 4)
		enterAll(t, &p, "beto", 4)
		got := make(chan string, 10)
		wait := func(user string) {
			go func() {
				if err := p.enter(t.Context(), user, time.Minute); err != nil {
					t.Error(err)
				}
				got <- user
			}()
			synctest.Wait()
		}
		wait("ana")
		wait("carla")
		wait("dani")
		for _, step := range []struct{ leaves, enters string }{{"beto", "carla"}, {"ana", "ana"}, {"beto", "dani"}} {
			p.leave(step.leaves)
			synctest.Wait()
			select {
			case user := <-got:
				if user != step.enters {
					t.Errorf("%s left: the place went to %s, want %s", step.leaves, user, step.enters)
				}
			default:
				t.Errorf("%s left: no call got the place", step.leaves)
			}
			if len(got) != 0 {
				t.Errorf("%s left: more than one call got a place", step.leaves)
			}
		}
	})
}

// A canceled call goes out of the queue and takes no place.
func TestCallPlacesCanceled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var p callPlaces
		enterAll(t, &p, "ana", 4)
		ctx, cancel := context.WithCancel(t.Context())
		end := make(chan error, 1)
		go func() { end <- p.enter(ctx, "ana", time.Minute) }()
		synctest.Wait()
		cancel()
		if err := <-end; !errors.Is(err, context.Canceled) {
			t.Errorf("canceled call: %v", err)
		}
		p.leave("ana")
		enterAll(t, &p, "ana", 1)
		if err := p.enter(t.Context(), "ana", 0); !errors.Is(err, errUserCalls) {
			t.Errorf("one place was free, not 2: %v", err)
		}
	})
}

// queueUp puts n calls of user in the queue. Each one sends its result to end.
func queueUp(ctx context.Context, p *callPlaces, user string, n int, wait time.Duration, end chan error) {
	for range n {
		go func() { end <- p.enter(ctx, user, wait) }()
	}
	synctest.Wait()
}

// refusedAtOnce checks that one more call of user gets the error want, with no
// wait.
func refusedAtOnce(t *testing.T, p *callPlaces, user string, want error) {
	t.Helper()
	start := time.Now()
	if err := p.enter(t.Context(), user, time.Minute); !errors.Is(err, want) {
		t.Errorf("a call of %s over the queue limit: %v, want %v", user, err, want)
	}
	if d := time.Since(start); d != 0 {
		t.Errorf("a call of %s over the queue limit waited %v", user, d)
	}
}

// A user has at most 16 calls in the queue. The next one fails at once, and
// the other users can still wait.
func TestCallPlacesQueueLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var p callPlaces
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		enterAll(t, &p, "ana", 4)
		queueUp(ctx, &p, "ana", 16, time.Hour, make(chan error, 16))
		refusedAtOnce(t, &p, "ana", errUserCalls)

		enterAll(t, &p, "beto", 4)
		carla := make(chan error, 16)
		queueUp(ctx, &p, "carla", 16, time.Hour, carla)
		// carla has no call in progress: the cause is the limit of the replica.
		refusedAtOnce(t, &p, "carla", errAllCalls)
		p.leave("beto")
		synctest.Wait()
		if len(carla) != 1 {
			t.Fatalf("%d calls of the other user got the place, want 1", len(carla))
		}
		if err := <-carla; err != nil {
			t.Errorf("other user: %v", err)
		}
	})
}

// When a call goes out of the queue, the user can add one more, and only one.
func TestCallPlacesQueueLimitAfterACallGoesOut(t *testing.T) {
	for name, tc := range map[string]struct {
		out  func(p *callPlaces, cancel context.CancelFunc)
		want error
	}{
		"with a place": {func(p *callPlaces, _ context.CancelFunc) { p.leave("ana") }, nil},
		"canceled":     {func(_ *callPlaces, cancel context.CancelFunc) { cancel() }, context.Canceled},
		"after the wait": {func(*callPlaces, context.CancelFunc) { time.Sleep(10 * time.Second) },
			errUserCalls},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var p callPlaces
				all, cancelAll := context.WithCancel(t.Context())
				defer cancelAll()
				one, cancel := context.WithCancel(all)
				enterAll(t, &p, "ana", 4)
				first, rest := make(chan error, 1), make(chan error, 16)
				queueUp(one, &p, "ana", 1, 10*time.Second, first)
				queueUp(all, &p, "ana", 15, time.Hour, rest)
				refusedAtOnce(t, &p, "ana", errUserCalls)

				tc.out(&p, cancel)
				synctest.Wait()
				if err := <-first; !errors.Is(err, tc.want) {
					t.Fatalf("the call that went out: %v, want %v", err, tc.want)
				}
				queueUp(all, &p, "ana", 1, time.Hour, rest)
				if len(rest) != 0 {
					t.Errorf("no room in the queue after a call went out: %v", <-rest)
				}
				refusedAtOnce(t, &p, "ana", errUserCalls)
			})
		})
	}
}
