package coord

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// Mail whose turn could not be started holds the server awake until a
// later try starts it.
func TestSleepHoldsMailStillOwedAWake(t *testing.T) {
	retries := enhancedWakeRetries
	enhancedWakeRetries = []time.Duration{time.Millisecond}
	t.Cleanup(func() { enhancedWakeRetries = retries })
	waker := newFakeWaker()
	var admit atomic.Bool
	h := newHarness(t, 2, func(c *Config) {
		c.Waker = waker
		c.WakeSweep = 50 * time.Millisecond
		c.WakeAdmission = func(_ context.Context, _ domain.RunID, dispatch func() error) error {
			if !admit.Load() {
				return errors.New("no room to start the session")
			}
			return dispatch()
		}
	})
	a, b := h.run(0), h.run(1)
	h.peers.pair(a, b, "shared.go")
	if _, err := h.svc.Provision(t.Context(), b, nil); err != nil {
		t.Fatal(err)
	}
	h.start()
	waker.endTurn(b)
	if holds := h.svc.SleepHolds(t.Context()); len(holds) != 0 {
		t.Fatalf("with no mail: %q", holds)
	}
	if _, err := h.svc.Send(t.Context(), a, sendParams(b, "owed")); err != nil {
		t.Fatal(err)
	}
	// Past the event's own tries and a sweep, all refused.
	time.Sleep(200 * time.Millisecond)
	if got := strings.Join(h.svc.SleepHolds(t.Context()), "; "); got != "1 session has unread mail it is still to be started for" {
		t.Fatalf("with a refused wake: %q", got)
	}
	admit.Store(true)
	waker.next(t)
	deadline := time.Now().Add(10 * time.Second)
	for len(h.svc.SleepHolds(t.Context())) != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("after the turn started: %q", h.svc.SleepHolds(t.Context()))
		}
		time.Sleep(10 * time.Millisecond)
	}
}
