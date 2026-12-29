package watch

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/memberevent"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/push"
	"github.com/cloudfield-ai/cloudfield/internal/store"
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
	return h.stalledFor(run, stall, domain.BlockedReasonPrefix+reason)
}

// stalledFor is stalled with the reason as the scheduler writes it.
func (h *harness) stalledFor(run *domain.Run, stall domain.Stall, reason string) int64 {
	h.t.Helper()
	h.runs.stall(run.ID, stall)
	h.status(run, domain.RunRunning, domain.ActivityNeedsYou, reason)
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
	h.eventually("the first stall's event", func() bool {
		one = h.event(h.ada.ID, domain.StallNeed(run.ID, domain.StallOwedWake, first))
		return one != nil
	})
	if again := h.stalled(run, domain.StallOwedWake, "mail unread"); again == first {
		t.Fatalf("a rewrite of the stall kept status sequence %d; want a new one", first)
	}
	h.settle()
	if open, err := h.db.OpenMemberEvents(h.ctx, h.ada.ID); err != nil || len(open) != 1 || open[0].ID != one.ID {
		t.Fatalf("open events after the stall was rewritten = %+v, %v; want only the first stall's", open, err)
	}
	h.runs.stall(run.ID, "")
	h.status(run, domain.RunRunning, domain.ActivityWorking, "")
	h.settle()
	second := h.stalled(run, domain.StallOwedWake, "mail unread again")
	var two *store.MemberEvent
	h.eventually("the second stall's event", func() bool {
		two = h.event(h.ada.ID, domain.StallNeed(run.ID, domain.StallOwedWake, second))
		return two != nil
	})
	if one.ID == two.ID || one.NeedKey == two.NeedKey {
		t.Fatalf("stall events %s (%s) and %s (%s); want two events with two keys", one.ID, one.NeedKey, two.ID, two.NeedKey)
	}
}

// A message behind a turn is announced once, and is still the member's
// need.
func TestAMessageBehindATurnIsAnEventAndANotice(t *testing.T) {
	t.Parallel()
	h := newWakeEventsHarness(t)
	run := h.run(h.ada, "Fix the login redirect")
	var w *store.Watch
	h.eventually("a held watch on the session", func() bool { w = h.heldWatch(h.ada, run); return w != nil })
	h.settle()
	reason := domain.BehindTurnReasonPrefix + "a message is queued" + domain.InterruptOrWait
	seq := h.stalledFor(run, domain.StallMessageBehindTurn, reason)
	need := domain.StallNeed(run.ID, domain.StallMessageBehindTurn, seq)
	var e *store.MemberEvent
	h.eventually("the stall's event", func() bool { e = h.event(h.ada.ID, need); return e != nil })
	if e.Kind != memberevent.KindStall || e.Payload.Stall != domain.StallMessageBehindTurn {
		t.Fatalf("event = %+v; want the stall", e)
	}
	h.settle()
	if notes := bodies(h.notices(w.ID)); len(notes) != 1 || !strings.Contains(notes[0], reason) {
		t.Fatalf("notices = %q; want one naming the stall", notes)
	}
	open, err := h.db.OpenMemberEvents(h.ctx, h.ada.ID)
	if err != nil || len(open) != 1 {
		t.Fatalf("open events = %+v, %v; want the one stall", open, err)
	}
}

// A handoff ends a follow released while the Assistant was off, as it ends
// a held one.
func TestAHandoffEndsAReleasedFollow(t *testing.T) {
	t.Parallel()
	h := newWakeEventsHarness(t)
	phone := h.subscribe(h.ada)
	run := h.run(h.ada, "Fix the login redirect")
	var w *store.Watch
	h.eventually("a held watch on Ada's session", func() bool { w = h.heldWatch(h.ada, run); return w != nil })
	if err := h.db.PutAssistantSettings(h.ctx, h.ada.ID, store.AssistantSettings{Off: true}); err != nil {
		t.Fatal(err)
	}
	h.eventually("the follow released", func() bool { got := h.watchState(w.ID); return !got.Held && got.State == protocol.WatchActive })
	if err := h.db.TransferRunWithHandoff(h.ctx, &store.HandoffOutbox{ID: "handoff-1", WorkspaceID: h.ws.ID, RunID: run.ID,
		ActorID: h.ada.ID, FromMemberID: h.ada.ID, ToMemberID: h.bob.ID}); err != nil {
		t.Fatal(err)
	}
	if got := h.watchState(w.ID); got.State != protocol.WatchExpired {
		t.Fatalf("Ada's released follow after the handoff = %s; want ended", got.State)
	}
	if err := h.db.PutAssistantSettings(h.ctx, h.ada.ID, store.AssistantSettings{}); err != nil {
		t.Fatal(err)
	}
	h.runs.ask(run.ID, "p1", "Run the migration?")
	h.publish(run.ID, events.RunInputPayload{PendingInputs: h.runs.PendingInputs(run.ID)})
	h.settle()
	if notes := h.notices(w.ID); len(notes) != 0 || phone.received.Load() != 0 {
		t.Fatalf("Ada after Bob's session asked = notices %q, %d pushes; want none", bodies(notes), phone.received.Load())
	}
	if open, err := h.db.OpenMemberEvents(h.ctx, h.ada.ID); err != nil || len(open) != 0 {
		t.Fatalf("Ada's events = %+v, %v; want none", open, err)
	}
}

// handOnBeforeWrite hands run to member to just before the first watch is
// written, as a handoff landing between a follow's read of the session
// and its write.
type handOnBeforeWrite struct {
	*passCounter
	t    *testing.T
	once sync.Once
	run  domain.RunID
	to   domain.MemberID
}

func (s *handOnBeforeWrite) CreateWatch(ctx context.Context, w *store.Watch) error {
	s.once.Do(func() {
		if err := s.TransferRun(ctx, s.run, s.to); err != nil {
			s.t.Error(err)
		}
	})
	return s.passCounter.CreateWatch(ctx, w)
}

// A follow of a member's own session writes nothing once the session
// changed hands after it was read, so the earlier owner hears nothing of
// the new owner's needs.
func TestAFollowWritesNothingOnASessionHandedOnMeanwhile(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	_ = h.svc.Close()
	if err := h.db.MarkAssistantFirstPrompt(h.ctx, h.ada.ID, h.clock.now()); err != nil {
		t.Fatal(err)
	}
	phone := h.subscribe(h.ada)
	run := h.run(h.ada, "Fix the login redirect")
	st := &handOnBeforeWrite{passCounter: h.bg, t: t, run: run.ID, to: h.bob.ID}
	svc, err := New(Config{
		Store: st, Bus: h.bus, Runs: h.runs, Push: h.push, Head: h.log.LastSeq,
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
	h.eventually("the session handed to Bob", func() bool {
		got, gerr := h.db.GetRun(h.ctx, run.ID)
		return gerr == nil && got.MemberID == h.bob.ID
	})
	h.runs.ask(run.ID, "p1", "Run the migration?")
	h.publish(run.ID, events.RunInputPayload{PendingInputs: h.runs.PendingInputs(run.ID)})
	h.settle()
	watches, err := h.db.ListWatches(h.ctx, store.WatchFilter{MemberID: h.ada.ID, RunID: run.ID})
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range watches {
		if w.State != protocol.WatchExpired && w.State != protocol.WatchDone {
			t.Fatalf("Ada's watch on Bob's session = %s, held %v; want none live", w.State, w.Held)
		}
		if notes := h.notices(w.ID); len(notes) != 0 {
			t.Fatalf("Ada's notices on Bob's session = %q; want none", bodies(notes))
		}
	}
	if n := phone.received.Load(); n != 0 {
		t.Fatalf("Ada's phone after Bob's session asked = %d pushes; want none", n)
	}
}

// A request answered, or a stall cleared, before a turn starts settles
// its event out of its batch, so it costs no turn and is not packed.
func TestANeedGoneBeforeATurnIsSettled(t *testing.T) {
	t.Parallel()
	h := newWakeEventsHarness(t)
	gone := func(need string) {
		t.Helper()
		h.eventually("the event settled", func() bool {
			e, err := h.db.GetMemberEvent(h.ctx, h.ada.ID, need)
			return err == nil && e.State == store.MemberEventHandled && e.BatchID == ""
		})
	}

	asked := h.run(h.ada, "Fix the login redirect")
	h.eventually("a held watch on the session", func() bool { return h.heldWatch(h.ada, asked) != nil })
	h.runs.ask(asked.ID, "p1", "Run the migration?")
	h.publish(asked.ID, events.RunInputPayload{PendingInputs: h.runs.PendingInputs(asked.ID)})
	input := domain.InputNeed(asked.ID, "p1")
	h.eventually("the request's event", func() bool { return h.event(h.ada.ID, input) != nil })
	h.runs.answer(asked.ID)
	h.publish(asked.ID, events.RunInputPayload{PendingInputs: h.runs.PendingInputs(asked.ID)})
	gone(input)

	stalled := h.run(h.ada, "Rotate the keys")
	h.eventually("a held watch on the session", func() bool { return h.heldWatch(h.ada, stalled) != nil })
	stall := domain.StallNeed(stalled.ID, domain.StallOwedWake, h.stalled(stalled, domain.StallOwedWake, "mail unread"))
	h.eventually("the stall's event", func() bool { return h.event(h.ada.ID, stall) != nil })
	h.runs.stall(stalled.ID, "")
	h.status(stalled, domain.RunRunning, domain.ActivityWorking, "")
	gone(stall)
}

// A follow paused in Settings, or changed to finished only, still has its
// session's needs recorded as events, with no notice; with wakes off a
// stall no notice announces records nothing, as before wakes.
func TestNeedsAreRecordedWhateverTheFollowNotifies(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"paused", "finished only"} {
		t.Run(change, func(t *testing.T) {
			t.Parallel()
			h := newWakeEventsHarness(t)
			run := h.run(h.ada, "Fix the login redirect")
			var w *store.Watch
			h.eventually("a held watch on the session", func() bool { w = h.heldWatch(h.ada, run); return w != nil })
			for {
				got := h.watchState(w.ID)
				if change == "paused" {
					got.State = protocol.WatchPaused
				} else {
					got.Conditions = []string{protocol.WatchFinished}
				}
				err := h.db.UpdateWatch(h.ctx, got)
				if err == nil {
					break
				}
				if !errors.Is(err, store.ErrConflict) {
					t.Fatal(err)
				}
			}
			h.settle()
			seq := h.stalledFor(run, domain.StallMessageBehindTurn, domain.BehindTurnReasonPrefix+"a message is queued"+domain.InterruptOrWait)
			need := domain.StallNeed(run.ID, domain.StallMessageBehindTurn, seq)
			h.eventually("the stall's event", func() bool { return h.event(h.ada.ID, need) != nil })
			h.settle()
			if notes := h.notices(w.ID); len(notes) != 0 {
				t.Fatalf("notices = %q; want none", bodies(notes))
			}
			if open, err := h.db.OpenMemberEvents(h.ctx, h.ada.ID); err != nil || len(open) != 1 {
				t.Fatalf("open events = %+v, %v; want the one stall", open, err)
			}
		})
	}
	t.Run("wakes off", func(t *testing.T) {
		t.Parallel()
		h := newEventsHarness(t)
		run := h.run(h.ada, "Fix the login redirect")
		h.eventually("a held watch on the session", func() bool { return h.heldWatch(h.ada, run) != nil })
		h.settle()
		h.stalledFor(run, domain.StallMessageBehindTurn, domain.BehindTurnReasonPrefix+"a message is queued"+domain.InterruptOrWait)
		h.settle()
		if open, err := h.db.OpenMemberEvents(h.ctx, h.ada.ID); err != nil || len(open) != 0 {
			t.Fatalf("open events with wakes off = %+v, %v; want none", open, err)
		}
	})
}

// A push failure of a watch the server made is named by its kind only,
// never by the push service's answer, which can name the subscription; a
// watch a member made shows the answer as is.
func TestAServerWatchNamesAPushFailureByKindOnly(t *testing.T) {
	t.Parallel()
	const marker = "subscription-marker-3f9"
	refused := fmt.Errorf("%w: 400 Bad Request: %s", push.ErrDelivery, marker)
	results := []push.DeviceResult{{Status: push.DeviceFailed, Err: refused}, {Status: push.DeviceDelivered}}
	for _, kindOnly := range []bool{true, false} {
		for _, rs := range [][]push.DeviceResult{results, results[:1]} {
			_, detail := pushOutcome(rs, nil, kindOnly)
			if strings.Contains(detail, marker) == kindOnly {
				t.Errorf("kind only %v: detail %q; want the push service's answer only for a member's watch", kindOnly, detail)
			}
			if kindOnly && !strings.Contains(detail, push.ErrDelivery.Error()) {
				t.Errorf("detail %q; want the failure's kind", detail)
			}
		}
	}
}

// A follow held because its member uses the Assistant names that, and the
// switch that releases it, when it refuses a delete or an end date.
func TestAHeldFollowOfAnAssistantMemberNamesItsHold(t *testing.T) {
	t.Parallel()
	h := newWakeEventsHarness(t)
	run := h.run(h.ada, "Fix the login redirect")
	var w *store.Watch
	h.eventually("a held watch on Ada's session", func() bool { w = h.heldWatch(h.ada, run); return w != nil })
	errs := []error{h.svc.Delete(h.ctx, h.ada.ID, w.ID)}
	_, err := h.svc.Update(h.ctx, h.ada.ID, protocol.WatchUpdateParams{WatchID: w.ID, ExpiresAt: h.clock.now().Add(24 * time.Hour).Format(time.RFC3339)})
	errs = append(errs, err)
	for _, err := range errs {
		if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "Use the Assistant") || strings.Contains(err.Error(), "grant") {
			t.Fatalf("change to the held follow = %v; want refused naming the Assistant switch, not a grant", err)
		}
	}
}

// A stall that goes on across a restart keeps its need key: one event,
// with wakes on for a member who prompted their Assistant and with both
// Assistant options off for a member with a grant.
func TestARestartKeepsAStallsEvent(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		harness func(*testing.T) *harness
		events  func(*harness) Events
	}{
		"assistant-wake on": {newWakeEventsHarness, func(h *harness) Events {
			return &memberevent.Recorder{Store: h.db, Now: h.clock.now, Wake: true}
		}},
		"both options off": {newEventsHarness, func(h *harness) Events { return memberevent.New(h.db) }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := c.harness(t)
			run := h.run(h.ada, "Fix the login redirect")
			h.eventually("a held watch on the session", func() bool { return h.heldWatch(h.ada, run) != nil })
			first := domain.StallNeed(run.ID, domain.StallOwedWake, h.stalled(run, domain.StallOwedWake, "mail unread"))
			var e *store.MemberEvent
			h.eventually("the stall's event", func() bool {
				var err error
				e, err = h.db.GetMemberEvent(h.ctx, h.ada.ID, first)
				return err == nil
			})
			h.settle()
			_ = h.svc.Close()
			later := h.stalled(run, domain.StallOwedWake, "mail unread")
			h.restart(c.events(h))
			got, err := h.db.GetMemberEvent(h.ctx, h.ada.ID, first)
			if err != nil || got.ID != e.ID || got.State != e.State {
				t.Fatalf("the stall's event after the restart = %+v, %v; want %s still %s", got, err, e.ID, e.State)
			}
			if again, err := h.db.GetMemberEvent(h.ctx, h.ada.ID, domain.StallNeed(run.ID, domain.StallOwedWake, later)); !errors.Is(err, store.ErrNotFound) {
				t.Fatalf("a second event for the same stall after the restart = %+v, %v; want none", again, err)
			}
		})
	}
}

// An event keyed by run and stall alone, with no status sequence, stays
// the event of that stall until it clears.
func TestAnUpgradeKeepsAStallsEventWithoutASequence(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		harness func(*testing.T) *harness
		events  func(*harness) Events
	}{
		"assistant-wake on": {newWakeEventsHarness, func(h *harness) Events {
			return &memberevent.Recorder{Store: h.db, Now: h.clock.now, Wake: true}
		}},
		"both options off": {newEventsHarness, func(h *harness) Events { return memberevent.New(h.db) }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := c.harness(t)
			run := h.run(h.ada, "Fix the login redirect")
			h.eventually("a held watch on the session", func() bool { return h.heldWatch(h.ada, run) != nil })
			h.settle()
			_ = h.svc.Close()
			seq := h.stalled(run, domain.StallOwedWake, "mail unread")
			key := "stall:" + string(run.ID) + ":" + string(domain.StallOwedWake)
			events := c.events(h)
			planted := memberevent.Event{Member: h.ada.ID, Run: run, Kind: memberevent.KindStall, NeedKey: key}
			planted.Payload.Stall = domain.StallOwedWake
			if err := events.Record(h.ctx, planted); err != nil {
				t.Fatal(err)
			}
			e, err := h.db.GetMemberEvent(h.ctx, h.ada.ID, key)
			if err != nil {
				t.Fatal(err)
			}
			h.restart(events)
			got, err := h.db.GetMemberEvent(h.ctx, h.ada.ID, key)
			if err != nil || got.ID != e.ID || got.State != e.State {
				t.Fatalf("the stall's event after the upgrade = %+v, %v; want %s still %s", got, err, e.ID, e.State)
			}
			if again, err := h.db.GetMemberEvent(h.ctx, h.ada.ID, domain.StallNeed(run.ID, domain.StallOwedWake, seq)); !errors.Is(err, store.ErrNotFound) {
				t.Fatalf("a second event for the same stall after the upgrade = %+v, %v; want none", again, err)
			}
			h.runs.stall(run.ID, "")
			h.status(run, domain.RunRunning, domain.ActivityWorking, "")
			h.eventually("the cleared stall's event handled", func() bool {
				got, err := h.db.GetMemberEvent(h.ctx, h.ada.ID, key)
				return err == nil && got.State == store.MemberEventHandled
			})
			next := h.stalled(run, domain.StallOwedWake, "mail unread again")
			h.eventually("the next stall's own event", func() bool {
				got, err := h.db.GetMemberEvent(h.ctx, h.ada.ID, domain.StallNeed(run.ID, domain.StallOwedWake, next))
				return err == nil && got.ID != e.ID && got.State != store.MemberEventHandled
			})
		})
	}
}

// restart replaces h's watch service with a new one on the same store,
// recording to events, and lets it read every watch once.
func (h *harness) restart(events Events) {
	h.t.Helper()
	svc, err := New(Config{
		Store: h.bg, Bus: h.bus, Runs: h.runs, Push: h.push, Head: h.log.LastSeq,
		Debounce: 50 * time.Millisecond, Tick: 50 * time.Millisecond, Now: h.clock.now, Events: events,
	})
	if err != nil {
		h.t.Fatal(err)
	}
	if err = svc.Start(h.ctx); err != nil {
		h.t.Fatal(err)
	}
	h.t.Cleanup(func() { _ = svc.Close() })
	h.svc = svc
	h.clock.advance(time.Minute)
	h.settle()
}
