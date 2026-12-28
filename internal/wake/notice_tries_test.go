package wake

import (
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/push"
)

// A push no device takes for now is tried again at each delivery, and
// arrives once when one takes it; after PushTries failed sends it is given
// up.
func TestAPushIsTriedAgainAFewTimesThenGivenUp(t *testing.T) {
	t.Parallel()
	for _, recovers := range []bool{true, false} {
		h := newHarness(t)
		h.agents.set("claude", nil)
		h.notify.mu.Lock()
		h.notify.fail = push.ErrNotTaken
		h.notify.mu.Unlock()
		h.question()
		h.tickThrough()
		if recovers {
			h.notify.mu.Lock()
			h.notify.fail = nil
			h.notify.mu.Unlock()
		}
		for range PushTries {
			h.advance(time.Minute)
			_ = h.deliverNow()
		}
		h.notify.mu.Lock()
		h.notify.fail = nil
		h.notify.mu.Unlock()
		h.advance(time.Minute)
		_ = h.deliverNow()
		want := 1
		if !recovers {
			want = 0
		}
		if n := h.notify.count(push.TopicWakeSignedOut); n != want {
			t.Fatalf("recovers %v: signed-out pushes = %d; want %d", recovers, n, want)
		}
		pending, err := h.db.PendingWakePushes(h.ctx)
		if err != nil || len(pending) != 0 {
			t.Fatalf("recovers %v: pending pushes = %+v, %v; want none", recovers, pending, err)
		}
	}
}

func (h *harness) deliverNow() error { return h.c.deliver(h.ctx) }
