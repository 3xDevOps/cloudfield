package watch

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/memberevent"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// heldWatch is member's held watch on run, nil for none.
func (h *harness) heldWatch(member *domain.Member, run *domain.Run) *store.Watch {
	h.t.Helper()
	held, err := h.db.HeldWatches(h.ctx)
	if err != nil {
		h.t.Fatal(err)
	}
	for _, w := range held {
		if w.MemberID == member.ID && w.RunID == run.ID {
			return w
		}
	}
	return nil
}

// While a member's grant observes, every own live session of theirs is
// followed with its end kept 14 days ahead and no end date of its own, a
// received one they have not adopted is not, and once the grant is revoked
// or paused the watch expires 14 days on, as one Follow made without a
// grant.
func TestAGrantFollowsEveryOwnLiveSession(t *testing.T) {
	t.Parallel()
	for _, end := range []string{"revoke", "pause"} {
		t.Run(end, func(t *testing.T) {
			t.Parallel()
			h := newEventsHarness(t)
			run := h.run(h.ada, "Fix the login redirect")
			received := h.run(h.bob, "Rotate the keys")
			if err := h.db.TransferRun(h.ctx, received.ID, h.ada.ID); err != nil {
				t.Fatal(err)
			}
			var w *store.Watch
			h.eventually("a held watch on Ada's session", func() bool { w = h.heldWatch(h.ada, run); return w != nil })
			if w.Source != protocol.WatchSourceAssistant || !followed(w) {
				t.Fatalf("held watch = %+v; want the assistant's follow watch", w)
			}

			// Its end stays 14 days ahead, within heldStep, so what it shows
			// is when it would end if the grant stopped now.
			for _, step := range []time.Duration{7 * 24 * time.Hour, 7*24*time.Hour + 2*heldStep} {
				h.clock.advance(step)
				h.eventually("the held watch's end moved forward", func() bool {
					return !h.watchState(w.ID).ExpiresAt.Before(h.clock.now().Add(DefaultExpiry - heldStep))
				})
			}
			if got := h.watchState(w.ID); got.State != protocol.WatchActive || !got.Held {
				t.Fatalf("held watch past 14 days = %s, held %v; want active and held", got.State, got.Held)
			}
			if _, err := h.svc.Update(h.ctx, h.ada.ID, protocol.WatchUpdateParams{WatchID: w.ID, ExpiresAt: h.clock.now().Add(24 * time.Hour).Format(time.RFC3339)}); !errors.Is(err, ErrInvalid) ||
				!strings.Contains(err.Error(), "cloudfield grant pause") {
				t.Fatalf("an end date on a held watch = %v; want refused with the way out", err)
			}
			listed, err := h.db.ListWatches(h.ctx, store.WatchFilter{MemberID: h.ada.ID, RunID: received.ID})
			if err != nil || len(listed) != 0 {
				t.Fatalf("Ada's watches on a session she received and has not adopted = %+v, %v; want none", listed, err)
			}
			// The assistant may still follow it, as without a grant.
			if h.follow(h.ada, received); h.heldWatch(h.ada, received) != nil {
				t.Fatal("the assistant's follow of a session Ada received and has not adopted is held")
			}
			// Past 14 days the held watch still announces the next need.
			h.runs.ask(run.ID, "p1", "Run the migration?")
			h.publish(run.ID, events.RunInputPayload{PendingInputs: h.runs.PendingInputs(run.ID)})
			h.eventually("the request's notice", func() bool { return len(h.notices(w.ID)) == 1 })

			writer := store.GrantWriter{By: h.ada.ID, Via: "cli"}
			if end == "revoke" {
				_, err = h.db.RevokeGrant(h.ctx, h.ada.ID, h.ws.ID, writer)
			} else {
				_, err = h.db.PauseDelegates(h.ctx, h.ada.ID, writer)
			}
			if err != nil {
				t.Fatal(err)
			}
			before := h.clock.now()
			h.eventually("the watch released", func() bool { return !h.watchState(w.ID).Held })
			got := h.watchState(w.ID)
			if got.ExpiresAt.Before(before.Add(DefaultExpiry)) || got.ExpiresAt.After(h.clock.now().Add(DefaultExpiry)) {
				t.Fatalf("released watch expires at %v; want 14 days after the release at %v", got.ExpiresAt, before)
			}
			h.clock.advance(DefaultExpiry + time.Hour)
			h.eventually("the released watch expired", func() bool { return h.watchState(w.ID).State == protocol.WatchExpired })
		})
	}
}

// A session handed to another member ends its earlier owner's held watch
// in the handoff itself, so the new owner's needs never reach them.
func TestAHandoffEndsTheEarlierOwnersHeldWatch(t *testing.T) {
	t.Parallel()
	h := newEventsHarness(t)
	phone := h.subscribe(h.ada)
	run := h.run(h.ada, "Fix the login redirect")
	var w *store.Watch
	h.eventually("a held watch on Ada's session", func() bool { w = h.heldWatch(h.ada, run); return w != nil })
	if err := h.db.TransferRunWithHandoff(h.ctx, &store.HandoffOutbox{ID: "handoff-1", WorkspaceID: h.ws.ID, RunID: run.ID,
		ActorID: h.ada.ID, FromMemberID: h.ada.ID, ToMemberID: h.bob.ID}); err != nil {
		t.Fatal(err)
	}
	if got := h.watchState(w.ID); got.State != protocol.WatchExpired || got.Held {
		t.Fatalf("Ada's watch right after the handoff = %s, held %v; want ended and not held", got.State, got.Held)
	}
	h.runs.ask(run.ID, "p1", "Run the migration?")
	h.publish(run.ID, events.RunInputPayload{PendingInputs: h.runs.PendingInputs(run.ID)})
	h.settle()
	if notes := h.notices(w.ID); len(notes) != 0 || phone.received.Load() != 0 {
		t.Fatalf("Ada after Bob's session asked = notices %q, %d pushes; want none", bodies(notes), phone.received.Load())
	}
	if err := h.svc.Delete(h.ctx, h.ada.ID, w.ID); err != nil {
		t.Fatalf("deleting the ended watch = %v; want it deleted", err)
	}
}

// Deleting a held watch is refused with the reason and the way out: the
// follow step would make it again within a tick.
func TestDeletingAHeldWatchIsRefused(t *testing.T) {
	t.Parallel()
	h := newEventsHarness(t)
	run := h.run(h.ada, "Fix the login redirect")
	var w *store.Watch
	h.eventually("a held watch on Ada's session", func() bool { w = h.heldWatch(h.ada, run); return w != nil })
	err := h.svc.Delete(h.ctx, h.ada.ID, w.ID)
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "follows session "+string(run.ID)+" while your grant observes in workspace proj") ||
		!strings.Contains(err.Error(), "pause the watch, or stop the grant with cloudfield grant pause or cloudfield grant revoke --workspace proj") {
		t.Fatalf("deleting a held watch = %v; want refused with the reason and the way out", err)
	}
	if got := h.watchState(w.ID); got.State != protocol.WatchActive {
		t.Fatalf("held watch after a refused delete = %s; want it kept", got.State)
	}
}

// A held watch whose session ended is released, and its owner can delete
// it, even when its held mark outlived the end.
func TestAHeldWatchWhoseSessionEndedCanBeDeleted(t *testing.T) {
	t.Parallel()
	h := newEventsHarness(t)
	run := h.run(h.ada, "Fix the login redirect")
	var w *store.Watch
	h.eventually("a held watch on Ada's session", func() bool { w = h.heldWatch(h.ada, run); return w != nil })
	h.status(run, domain.RunAbandoned, "", "abandoned")
	h.eventually("the watch done", func() bool { return h.watchState(w.ID).State == protocol.WatchDone })
	if got := h.watchState(w.ID); got.Held {
		t.Fatal("a done watch is still held")
	}
	if err := h.db.HoldWatch(h.ctx, w.ID); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.Delete(h.ctx, h.ada.ID, w.ID); err != nil {
		t.Fatalf("deleting a held watch whose session ended = %v; want it deleted", err)
	}
}

// A permission prompt raised before a new held watch first reads its
// session is taken as seen, so it is not announced, and still gets
// exactly one event.
func TestANeedBeforeTheHeldWatchGetsOneEventAndNoNotice(t *testing.T) {
	t.Parallel()
	h := newEventsHarness(t)
	writer := store.GrantWriter{By: h.ada.ID, Via: "cli"}
	revoked, err := h.db.RevokeGrant(h.ctx, h.ada.ID, h.ws.ID, writer)
	if err != nil {
		t.Fatal(err)
	}
	// The sweep that runs on the first pass is over before the prompt.
	h.settle()
	run := h.run(h.ada, "Fix the login redirect")
	h.runs.request(run.ID, "p1", "permission", "Run the migration?")
	h.publish(run.ID, events.RunInputPayload{PendingInputs: h.runs.PendingInputs(run.ID)})
	h.settle()
	if _, err = h.db.SetGrant(h.ctx, store.GrantChange{Member: h.ada.ID, Workspace: h.ws.ID, BaseVersion: revoked.Version,
		Capabilities: []store.GrantCapability{store.CapAnswerQuestions}, Writer: writer}); err != nil {
		t.Fatal(err)
	}
	var w *store.Watch
	h.eventually("a held watch on Ada's session", func() bool { w = h.heldWatch(h.ada, run); return w != nil })
	h.settle()
	if notes := h.notices(w.ID); len(notes) != 0 {
		t.Fatalf("notices of the new held watch = %q; want none for the prompt raised before it", bodies(notes))
	}
	e := &store.MemberEvent{MemberID: h.ada.ID, NeedKey: domain.InputNeed(run.ID, "p1"), Kind: "probe", State: store.MemberEventOpen}
	if created, err := h.db.RecordMemberEvent(h.ctx, e); err != nil || created || e.Kind != memberevent.KindInput {
		t.Fatalf("the prompt's event: created by the probe = %v, %v (%+v); want the one the held watch's follow recorded", created, err, e)
	}
}

// A session that already needed its owner when their grant began is not
// announced again by the held watch: its own notification told them.
func TestAGrantDoesNotResendAStandingNeed(t *testing.T) {
	t.Parallel()
	h := newEventsHarness(t)
	writer := store.GrantWriter{By: h.ada.ID, Via: "cli"}
	revoked, err := h.db.RevokeGrant(h.ctx, h.ada.ID, h.ws.ID, writer)
	if err != nil {
		t.Fatal(err)
	}
	run := h.run(h.ada, "Fix the login redirect")
	h.status(run, domain.RunRunning, domain.ActivityNeedsYou, domain.NeedsInputReasonPrefix+"which database?")
	h.settle()
	if _, err = h.db.SetGrant(h.ctx, store.GrantChange{Member: h.ada.ID, Workspace: h.ws.ID, BaseVersion: revoked.Version,
		Capabilities: []store.GrantCapability{store.CapAnswerQuestions}, Writer: writer}); err != nil {
		t.Fatal(err)
	}
	var w *store.Watch
	h.eventually("a held watch on Ada's session", func() bool { w = h.heldWatch(h.ada, run); return w != nil })
	h.settle()
	if notes := h.notices(w.ID); len(notes) != 0 {
		t.Fatalf("notices of the new held watch = %q; want none for the need Ada already had", bodies(notes))
	}
}

// The sweep records one event for an open question that has none, none for
// a need the watch path already recorded, and one when it races the
// question's own producer.
func TestTheSweepRecordsOnlyNeedsWithNoEvent(t *testing.T) {
	t.Parallel()
	h := newEventsHarness(t)
	run := h.run(h.ada, "Fix the login redirect")
	question := func(key string) *store.Question {
		q := &store.Question{RunID: run.ID, Source: store.QuestionFromAsk, IdempotencyKey: key, Text: "Ship it?", Urgency: "soon"}
		if _, err := h.db.CreateQuestion(h.ctx, q, 0); err != nil {
			t.Fatal(err)
		}
		return q
	}
	// A question inside Ada's grant is an open event.
	count := func(need string) int {
		open, err := h.db.OpenMemberEvents(h.ctx, h.ada.ID)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, e := range open {
			if e.NeedKey == need {
				n++
			}
		}
		return n
	}

	var w *store.Watch
	h.eventually("a held watch on Ada's session", func() bool { w = h.heldWatch(h.ada, run); return w != nil })
	// The watch path records a notice's event before it commits the
	// notice; no grant answers a request, so the event is in the inbox.
	h.runs.ask(run.ID, "p1", "Run the migration?")
	h.publish(run.ID, events.RunInputPayload{PendingInputs: h.runs.PendingInputs(run.ID)})
	h.eventually("the request's notice", func() bool { return len(h.notices(w.ID)) == 1 })
	probe := func() *store.MemberEvent {
		e := &store.MemberEvent{MemberID: h.ada.ID, NeedKey: domain.InputNeed(run.ID, "p1"), Kind: "probe", State: store.MemberEventOpen}
		if created, err := h.db.RecordMemberEvent(h.ctx, e); err != nil || created {
			t.Fatalf("the request's event: created by the probe = %v, %v; want the watch path's", created, err)
		}
		return e
	}
	input := probe()

	alone := question("alone")
	if err := h.svc.sweep(h.ctx); err != nil {
		t.Fatal(err)
	}
	if n := count(domain.QuestionNeed(alone.ID)); n != 1 {
		t.Fatalf("events of a question with none before the sweep = %d; want 1", n)
	}
	if again := probe(); again.ID != input.ID || again.State != store.MemberEventInbox {
		t.Fatalf("the request's event after the sweep = %+v; want the watch path's %+v unchanged", again, input)
	}

	raced := question("raced")
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			var err error
			if i%2 == 0 {
				err = h.svc.sweep(h.ctx)
			} else {
				err = h.svc.events.Record(h.ctx, memberevent.QuestionEvent(raced))
			}
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if n := count(domain.QuestionNeed(raced.ID)); n != 1 {
		t.Fatalf("events of a question the sweep raced its producer for = %d; want 1", n)
	}
}
