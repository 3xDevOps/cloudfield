package watch

import (
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/memberevent"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// newWakeEventsHarness is a harness whose watches record member events
// with wakes on, where Ada has sent her Assistant a prompt and holds no
// grant, and Bob has done neither.
func newWakeEventsHarness(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t)
	_ = h.svc.Close()
	if err := h.db.MarkAssistantFirstPrompt(h.ctx, h.ada.ID, h.clock.now()); err != nil {
		t.Fatal(err)
	}
	svc, err := New(Config{
		Store: h.bg, Bus: h.bus, Runs: h.runs, Push: h.push, Head: h.log.LastSeq,
		Debounce: 50 * time.Millisecond, Tick: 50 * time.Millisecond, Now: h.clock.now,
		Events: &memberevent.Recorder{Store: h.db, Now: h.clock.now, Wake: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = svc.Start(h.ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	h.svc = svc
	return h
}

// event is member's open event for need, nil for none.
func (h *harness) event(member domain.MemberID, need string) *store.MemberEvent {
	h.t.Helper()
	open, err := h.db.OpenMemberEvents(h.ctx, member)
	if err != nil {
		h.t.Fatal(err)
	}
	for _, e := range open {
		if e.NeedKey == need {
			return e
		}
	}
	return nil
}

// stalled moves run into stall, as the scheduler reports it, and returns
// the status sequence it entered it at.
func (h *harness) stalled(run *domain.Run, stall domain.Stall, reason string) int64 {
	h.t.Helper()
	h.runs.stall(run.ID, stall)
	h.status(run, domain.RunRunning, domain.ActivityNeedsYou, domain.BlockedReasonPrefix+reason)
	got, err := h.db.GetRun(h.ctx, run.ID)
	if err != nil {
		h.t.Fatal(err)
	}
	return got.StatusSeq
}

func TestAssistantMembersSessionsAreFollowed(t *testing.T) {
	t.Parallel()
	h := newWakeEventsHarness(t)
	ada, bob := h.run(h.ada, "Fix the login redirect"), h.run(h.bob, "Rotate the keys")
	h.eventually("a held watch on Ada's session", func() bool { return h.heldWatch(h.ada, ada) != nil })
	h.settle()
	if w := h.heldWatch(h.bob, bob); w != nil {
		t.Fatalf("held watch on Bob's session = %+v; want none for a member who never used the Assistant", w)
	}
}

func TestEachStallKindBecomesAnEvent(t *testing.T) {
	t.Parallel()
	h := newWakeEventsHarness(t)
	for _, stall := range []domain.Stall{domain.StallOwedWake, domain.StallReadyNotQueued, domain.StallMessageBehindTurn} {
		run := h.run(h.ada, "Fix "+string(stall))
		h.eventually("a held watch on the session", func() bool { return h.heldWatch(h.ada, run) != nil })
		seq := h.stalled(run, stall, "no progress")
		need := domain.StallNeed(run.ID, stall, seq)
		var e *store.MemberEvent
		h.eventually("the stall's event", func() bool { e = h.event(h.ada.ID, need); return e != nil })
		if e.Kind != memberevent.KindStall || e.Payload.Stall != stall || e.State != store.MemberEventOpen {
			t.Fatalf("%s event = %+v; want a stall event", stall, e)
		}
	}
}

func TestRepeatedStallIsANewNeed(t *testing.T) {
	t.Parallel()
	h := newWakeEventsHarness(t)
	run := h.run(h.ada, "Fix the login redirect")
	h.eventually("a held watch on the session", func() bool { return h.heldWatch(h.ada, run) != nil })
	first := h.stalled(run, domain.StallOwedWake, "mail unread")
	var one *store.MemberEvent
	h.eventually("the first stall's event", func() bool { one = h.event(h.ada.ID, domain.StallNeed(run.ID, domain.StallOwedWake, first)); return one != nil })
	h.runs.stall(run.ID, "")
	h.status(run, domain.RunRunning, domain.ActivityWorking, "")
	h.settle()
	second := h.stalled(run, domain.StallOwedWake, "mail unread again")
	var two *store.MemberEvent
	h.eventually("the second stall's event", func() bool { two = h.event(h.ada.ID, domain.StallNeed(run.ID, domain.StallOwedWake, second)); return two != nil })
	if one.ID == two.ID || one.NeedKey == two.NeedKey {
		t.Fatalf("stall events %s (%s) and %s (%s); want two events with two keys", one.ID, one.NeedKey, two.ID, two.NeedKey)
	}
}
