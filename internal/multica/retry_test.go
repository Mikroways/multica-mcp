package multica_test

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Mikroways/multica-mcp/internal/multica"
)

// A read that gets a 5xx tries again, up to three attempts in total.
func TestReadRetriesOn5xx(t *testing.T) {
	f, c := setup(t)
	c.WithRetryWait(time.Millisecond)
	f.FailNext("GET /api/workspaces", 503, "")
	f.FailNext("GET /api/workspaces", 500, "")
	ws, err := c.ListWorkspaces(context.Background(), patOf(t, f, c))
	if err != nil || len(ws) != 1 {
		t.Fatalf("workspaces: %v %v", err, ws)
	}
	if n := f.Calls("GET /api/workspaces"); n != 3 {
		t.Fatalf("%d calls, want 3", n)
	}
}

func TestReadGivesUpAfterThreeAttempts(t *testing.T) {
	f, c := setup(t)
	c.WithRetryWait(time.Millisecond)
	for range 4 {
		f.FailNext("GET /api/workspaces", 502, "")
	}
	_, err := c.ListWorkspaces(context.Background(), "mul_x")
	if multica.StatusOf(err) != 502 || !multica.IsUnavailable(err) {
		t.Fatalf("err = %v", err)
	}
	if n := f.Calls("GET /api/workspaces"); n != 3 {
		t.Fatalf("%d calls, want 3", n)
	}
}

// A 4xx is an answer: the client does not try again.
func TestReadDoesNotRetryOn4xx(t *testing.T) {
	f, c := setup(t)
	c.WithRetryWait(time.Millisecond)
	f.FailNext("GET /api/workspaces", 403, "")
	_, err := c.ListWorkspaces(context.Background(), "mul_x")
	if multica.StatusOf(err) != 403 || f.Calls("GET /api/workspaces") != 1 {
		t.Fatalf("err = %v, calls %d", err, f.Calls("GET /api/workspaces"))
	}
}

// A write never tries again: Multica can have done it before the 5xx.
func TestWriteDoesNotRetry(t *testing.T) {
	f, c := setup(t)
	c.WithRetryWait(time.Millisecond)
	f.FailNext("POST /api/issues", 503, "")
	_, err := c.CreateIssue(context.Background(), patOf(t, f, c), "ws-1", multica.NewIssue{Title: "x"})
	if multica.StatusOf(err) != 503 || f.Calls("POST /api/issues") != 1 {
		t.Fatalf("err = %v, calls %d", err, f.Calls("POST /api/issues"))
	}
}

// A read that times out tries again.
func TestReadRetriesOnTimeout(t *testing.T) {
	var n atomic.Int32
	srv := newRawServer(t, func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) == 1 {
			select {
			case <-time.After(10 * time.Second):
			case <-r.Context().Done():
			}
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[{"id":"ws-1","name":"Acme"}]`))
	})
	c := multica.New(srv, &http.Client{Timeout: time.Second}, "test").WithRetryWait(time.Millisecond)
	ws, err := c.ListWorkspaces(context.Background(), "mul_x")
	if err != nil || len(ws) != 1 || n.Load() != 2 {
		t.Fatalf("workspaces: %v %v, %d calls", err, ws, n.Load())
	}
}

// A canceled context stops the attempts. The server cancels the context in
// the first attempt, so the test does not depend on the speed of the machine.
func TestRetryStopsWithTheContext(t *testing.T) {
	var n atomic.Int32
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	srv := newRawServer(t, func(w http.ResponseWriter, _ *http.Request) {
		n.Add(1)
		cancel()
		w.WriteHeader(503)
	})
	c := multica.New(srv, nil, "test").WithRetryWait(time.Hour)
	start := time.Now()
	_, err := c.ListWorkspaces(ctx, "mul_x")
	if err == nil || time.Since(start) > 5*time.Second || n.Load() != 1 {
		t.Fatalf("err = %v after %v, calls %d", err, time.Since(start), n.Load())
	}
}

// patOf links the test user and returns a PAT.
func patOf(t *testing.T, f interface{ Code(string) string }, c *multica.Client) string {
	t.Helper()
	ctx := context.Background()
	if err := c.SendCode(ctx, email); err != nil {
		t.Fatal(err)
	}
	jwt, err := c.VerifyCode(ctx, email, f.Code(email))
	if err != nil {
		t.Fatal(err)
	}
	tok, err := c.CreateToken(ctx, jwt, "t", 1)
	if err != nil {
		t.Fatal(err)
	}
	return tok.Secret
}

// Retry-After makes the wait longer.
func TestRetryAfterMakesTheWaitLonger(t *testing.T) {
	var n atomic.Int32
	var first, second time.Time
	srv := newRawServer(t, func(w http.ResponseWriter, _ *http.Request) {
		if n.Add(1) == 1 {
			first = time.Now()
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(503)
			return
		}
		second = time.Now()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[]`))
	})
	c := multica.New(srv, nil, "test").WithRetryWait(time.Millisecond)
	if _, err := c.ListWorkspaces(context.Background(), "mul_x"); err != nil {
		t.Fatal(err)
	}
	if d := second.Sub(first); d < time.Second {
		t.Fatalf("waited %v, want at least 1 s", d)
	}
}

// The retries stop when the next wait does not fit in the deadline of the context.
func TestRetryRespectsTheDeadline(t *testing.T) {
	f, c := setup(t)
	c.WithRetryWait(1500 * time.Millisecond)
	for range 3 {
		f.FailNext("GET /api/workspaces", 503, "")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, err := c.ListWorkspaces(ctx, "mul_x")
	if multica.StatusOf(err) != 503 || f.Calls("GET /api/workspaces") != 1 {
		t.Fatalf("err %v, calls %d", err, f.Calls("GET /api/workspaces"))
	}
}

// The retries of one read stop after the budget, also without a deadline.
// The first attempt fails at once and the second takes longer than the
// budget, so the test does not depend on the speed of the machine.
func TestRetryBudget(t *testing.T) {
	var n atomic.Int32
	srv := newRawServer(t, func(w http.ResponseWriter, _ *http.Request) {
		if n.Add(1) == 2 {
			time.Sleep(1500 * time.Millisecond)
		}
		w.WriteHeader(503)
	})
	c := multica.New(srv, nil, "test").WithRetryWait(time.Millisecond).WithRetryBudget(time.Second)
	_, err := c.ListWorkspaces(context.Background(), "mul_x")
	if multica.StatusOf(err) != 503 || n.Load() != 2 {
		t.Fatalf("err %v, %d calls, want 2", err, n.Load())
	}
}
