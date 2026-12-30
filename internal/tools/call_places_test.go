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
