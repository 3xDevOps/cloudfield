package watch

import (
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/memberevent"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// A need a follow watch finds on the own session of a member who uses
// grants is one event of theirs; a member who uses none gets no event.
func TestAFollowRecordsOneEventPerNeedOnlyForAMemberWhoUsesGrants(t *testing.T) {
	t.Parallel()
	h := newEventsHarness(t)

	ada, bob := h.run(h.ada, "Fix the login redirect"), h.run(h.bob, "Rotate the keys")
	adaWatch, bobWatch := h.follow(h.ada, ada), h.follow(h.bob, bob)
	for _, run := range []*domain.Run{ada, bob} {
		h.runs.ask(run.ID, "p1", "Run the migration?")
		h.publish(run.ID, events.RunInputPayload{PendingInputs: h.runs.PendingInputs(run.ID)})
	}
	h.eventually("both notices", func() bool { return len(h.notices(adaWatch.ID)) == 1 && len(h.notices(bobWatch.ID)) == 1 })
	// A second announcement of the same need is the same event.
	h.publish(ada.ID, events.RunInputPayload{PendingInputs: h.runs.PendingInputs(ada.ID)})
	h.settle()

	got := &store.MemberEvent{MemberID: h.ada.ID, NeedKey: domain.InputNeed(ada.ID, "p1"), Kind: "probe", State: store.MemberEventOpen}
	created, err := h.db.RecordMemberEvent(h.ctx, got)
	if err != nil || created {
		t.Fatalf("Ada's event for her session's request: created by the probe = %v, %v; want it recorded by the watch", created, err)
	}
	if got.Kind != memberevent.KindInput || got.RunID != ada.ID || got.State != store.MemberEventInbox ||
		got.Payload.InputKind != "question" || got.Payload.WorkspaceID != h.ws.ID {
		t.Fatalf("Ada's event = %+v; want an input event of her session, in the inbox: no grant answers a request", got)
	}
	created, err = h.db.RecordMemberEvent(h.ctx, &store.MemberEvent{MemberID: h.bob.ID, NeedKey: domain.InputNeed(bob.ID, "p1"), Kind: "probe", State: store.MemberEventOpen})
	if err != nil || !created {
		t.Fatalf("Bob's event: created by the probe = %v, %v; want none recorded for a member who uses no grants", created, err)
	}
}

// newEventsHarness is a harness whose watches record member events, with
// Ada holding a grant that answers questions.
func newEventsHarness(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t)
	_ = h.svc.Close()
	svc, err := New(Config{
		Store: h.bg, Bus: h.bus, Runs: h.runs, Push: h.push, Head: h.log.LastSeq,
		Debounce: 50 * time.Millisecond, Tick: 50 * time.Millisecond, Now: h.clock.now,
		Events: memberevent.New(h.db),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = svc.Start(h.ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	h.svc = svc
	if _, err = h.db.SetGrant(h.ctx, store.GrantChange{Member: h.ada.ID, Workspace: h.ws.ID,
		Capabilities: []store.GrantCapability{store.CapAnswerQuestions}, Writer: store.GrantWriter{By: h.ada.ID, Via: "cli"}}); err != nil {
		t.Fatal(err)
	}
	return h
}

// A needs-input report is one need: with questions on it is the event of
// the question coord files with it, never a report event too; with
// questions off it is the report event.
func TestANeedsInputReportIsOneEvent(t *testing.T) {
	t.Parallel()
	for _, on := range []bool{true, false} {
		h := newEventsHarness(t)
		if err := h.db.SetWorkspaceQuestions(h.ctx, h.ws.ID, on, h.ada.ID); err != nil {
			t.Fatal(err)
		}
		run := h.run(h.ada, "Fix the login redirect")
		w := h.follow(h.ada, run)
		reason := domain.NeedsInputReasonPrefix + "which database?"
		h.status(run, domain.RunRunning, domain.ActivityNeedsYou, reason)
		var question string
		if on {
			// What coord.report does with questions on: file the question,
			// then record it as its owner's event.
			q := &store.Question{RunID: run.ID, Source: store.QuestionFromNeedsInput, IdempotencyKey: "needs-input:r1", Text: reason, Urgency: "blocking"}
			if _, err := h.db.CreateQuestion(h.ctx, q, 0); err != nil {
				t.Fatal(err)
			}
			question = domain.QuestionNeed(q.ID)
			if err := memberevent.New(h.db).Record(h.ctx, memberevent.Event{Member: h.ada.ID, NeedKey: question,
				Kind: memberevent.KindQuestion, RunID: run.ID, Payload: store.MemberEventPayload{Urgency: q.Urgency}}); err != nil {
				t.Fatal(err)
			}
		}
		h.eventually("the needs-you notice", func() bool { return len(h.notices(w.ID)) == 1 })
		h.settle()

		got, err := h.db.GetRun(h.ctx, run.ID)
		if err != nil {
			t.Fatal(err)
		}
		open, err := h.db.OpenMemberEvents(h.ctx, h.ada.ID)
		if err != nil {
			t.Fatal(err)
		}
		report := &store.MemberEvent{MemberID: h.ada.ID, NeedKey: domain.ReportNeed(run.ID, got.StatusSeq), Kind: "probe", State: store.MemberEventOpen}
		created, err := h.db.RecordMemberEvent(h.ctx, report)
		if err != nil {
			t.Fatal(err)
		}
		if on && (!created || len(open) != 1 || open[0].NeedKey != question) {
			t.Fatalf("questions on: the watch recorded a report event = %v; open events %+v; want only the question's event", !created, open)
		}
		if !on && (created || report.Kind != memberevent.KindReport || report.State != store.MemberEventInbox || len(open) != 0) {
			t.Fatalf("questions off: report event %+v, recorded by the watch %v; open events %+v; want one report event in the inbox", report, !created, open)
		}
	}
}
