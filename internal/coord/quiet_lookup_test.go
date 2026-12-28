package coord

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// lookupWaker is a waker whose answer to whether a session takes a prompt
// can fail or stall, as a read of the session's record can.
type lookupWaker struct {
	*fakeWaker
	mu    sync.Mutex
	err   error
	stall chan struct{}
}

func (w *lookupWaker) set(err error, stall chan struct{}) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.err, w.stall = err, stall
}

func (w *lookupWaker) Wakeable(run domain.RunID) bool {
	ok, err := w.WakeableWithin(context.Background(), run)
	return ok && err == nil
}

func (w *lookupWaker) WakeableWithin(ctx context.Context, run domain.RunID) (bool, error) {
	w.mu.Lock()
	err, stall := w.err, w.stall
	w.mu.Unlock()
	if stall != nil {
		select {
		case <-stall:
		case <-ctx.Done():
			return false, ctx.Err()
		}
	}
	if err != nil {
		return false, err
	}
	return w.fakeWaker.Wakeable(run), nil
}

// When the server cannot tell in time whether a session with fresh mail
// takes a turn, that is a hold, named with the error, within the caller's
// limit.
func TestSleepHoldsWhenASessionCannotBeRead(t *testing.T) {
	retries := enhancedWakeRetries
	enhancedWakeRetries = []time.Duration{time.Millisecond}
	t.Cleanup(func() { enhancedWakeRetries = retries })
	waker := &lookupWaker{fakeWaker: newFakeWaker()}
	h := newHarness(t, 2, func(c *Config) {
		c.Waker = waker
		c.WakeSweep = time.Hour
		c.WakeAdmission = func(context.Context, domain.RunID, func() error) error {
			return errors.New("no room to start the session")
		}
	})
	a, b := h.run(0), h.run(1)
	h.peers.pair(a, b, "shared.go")
	if _, err := h.svc.Provision(t.Context(), b, nil); err != nil {
		t.Fatal(err)
	}
	h.start()
	waker.endTurn(b)
	if _, err := h.svc.Send(t.Context(), a, sendParams(b, "owed")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	if got := strings.Join(h.svc.SleepHolds(t.Context()), "; "); got != "1 session has unread mail it is still to be started for" {
		t.Fatalf("with a refused wake: %q", got)
	}

	waker.set(errors.New("the session's record could not be read"), nil)
	got := strings.Join(h.svc.SleepHolds(t.Context()), "; ")
	if !strings.HasPrefix(got, "state unknown: ") || !strings.Contains(got, "the session's record could not be read") {
		t.Fatalf("with a session that cannot be read: %q", got)
	}

	stall := make(chan struct{})
	t.Cleanup(func() { close(stall) })
	waker.set(nil, stall)
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	looked := make(chan string, 1)
	go func() { looked <- strings.Join(h.svc.SleepHolds(ctx), "; ") }()
	select {
	case got = <-looked:
		if !strings.HasPrefix(got, "state unknown: ") {
			t.Fatalf("with a read that outlasts the limit: %q", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the look outlasted its limit")
	}
}
