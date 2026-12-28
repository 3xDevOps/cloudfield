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

// Mail kept for a protected session holds nothing: the server starts no
// turn for it until a person lifts the protection. From then the mail is
// owed, and holds until its turn starts.
func TestSleepHoldsLeavesOutMailKeptForAProtectedSession(t *testing.T) {
	retries := enhancedWakeRetries
	enhancedWakeRetries = []time.Duration{time.Millisecond}
	t.Cleanup(func() { enhancedWakeRetries = retries })
	waker := newFakeWaker()
	var admit atomic.Bool
	h := newHarness(t, 2, func(c *Config) {
		c.Waker = waker
		c.WakeSweep = time.Hour
		c.WakeAdmission = func(_ context.Context, _ domain.RunID, dispatch func() error) error {
			if !admit.Load() {
				return errors.New("the session takes no turn now")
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
	if err := h.db.SetRunProtected(t.Context(), b, true); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.Send(t.Context(), a, sendParams(b, "kept")); err != nil {
		t.Fatal(err)
	}
	// Past the event's own tries, all refused.
	time.Sleep(200 * time.Millisecond)
	if holds := h.svc.SleepHolds(t.Context()); len(holds) != 0 {
		t.Fatalf("with mail kept for a protected session: %q", holds)
	}

	if err := h.db.SetRunProtected(t.Context(), b, false); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(h.svc.SleepHolds(t.Context()), "; "); got != "1 session has unread mail it is still to be started for" {
		t.Fatalf("once protection is lifted and the turn cannot start yet: %q", got)
	}
	admit.Store(true)
	h.svc.wakeEnhanced(b)
	waker.next(t)
	for deadline := time.Now().Add(10 * time.Second); len(h.svc.SleepHolds(t.Context())) != 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("after the turn started: %q", h.svc.SleepHolds(t.Context()))
		}
	}
	select {
	case prompt := <-waker.woken:
		t.Fatalf("the session was started twice: %q", prompt)
	case <-time.After(200 * time.Millisecond):
	}
}
