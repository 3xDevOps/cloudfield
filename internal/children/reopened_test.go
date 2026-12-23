package children

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

func (h *harness) sentWith(text string) (n int) {
	h.mail.mu.Lock()
	defer h.mail.mu.Unlock()
	for _, m := range h.mail.sent {
		if strings.Contains(m.body, text) {
			n++
		}
	}
	return n
}

// restart has a new service take over from what the store holds.
func (h *harness) restart() {
	h.t.Helper()
	next, err := New(h.svc.cfg)
	if err != nil {
		h.t.Fatal(err)
	}
	next.SetMailer(h.mail)
	if err = next.loadKept(h.ctx); err != nil {
		h.t.Fatal(err)
	}
	h.svc = next
}

func TestAnOwedNoticeOutlastsAFullInboxAndARestart(t *testing.T) {
	for name, tc := range map[string]struct {
		text string
		owe  func(h *harness, parent, child domain.RunID)
	}{
		"stays open": {"stays open", func(h *harness, _, child domain.RunID) {
			h.runs.keptOpen = map[domain.RunID]string{child: "it is protected"}
			h.mail.fail = true
			h.pass()
		}},
		"not resumed": {"never received", func(h *harness, parent, child domain.RunID) {
			h.svc.cfg.Reopen = func(_ context.Context, _ *domain.Run, _ domain.RunID, check bool) error {
				if check {
					return nil
				}
				return denied("no access")
			}
			h.pass()
			h.resumeFor(parent, child)
			h.mail.fail = true
			h.pass()
		}},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			parent, child := h.returned()
			tc.owe(h, parent, child)
			h.restart()
			h.pass()
			if n := h.sentWith(tc.text); n != 0 {
				t.Fatalf("%d notices reached a full inbox", n)
			}
			h.mail.fail = false
			for range 3 {
				h.pass()
			}
			h.restart()
			h.pass()
			if n := h.sentWith(tc.text); n != 1 {
				t.Fatalf("the parent was told %d times, want once", n)
			}
		})
	}
}

// What changes while a check runs is not in what the check answers.
func TestAChangeDuringACheckHasTheSubsessionCheckedAgain(t *testing.T) {
	for name, tc := range map[string]func(parent, child domain.RunID) events.Event{
		"its parent's branch moves": func(parent, _ domain.RunID) events.Event {
			return events.Event{RunID: parent, Payload: events.GitBranchPayload{}}
		},
		"its branch moves": func(_, child domain.RunID) events.Event {
			return events.Event{RunID: child, Payload: events.GitBranchPayload{}}
		},
		"it is unprotected": func(_, child domain.RunID) events.Event {
			return events.Event{RunID: child, Payload: events.RunProtectedPayload{}}
		},
		"it wakes": func(_, child domain.RunID) events.Event {
			return events.Event{RunID: child, Payload: events.RunSleepPayload{}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			for _, during := range []bool{true, false} {
				h := newHarness(t)
				parent, child := h.returned()
				h.runs.keptOpen = map[domain.RunID]string{child: "commit a is on neither branch"}
				clears := func() {
					h.runs.mu.Lock()
					h.runs.keptOpen = nil
					h.runs.mu.Unlock()
					h.svc.recheck(h.ctx, tc(parent, child))
				}
				if during {
					h.runs.returning = func(domain.RunID) {
						h.runs.returning = nil
						clears()
					}
				}
				h.pass()
				if !during {
					clears()
				}
				// No other event comes.
				h.pass()
				if got := h.get(child); got.Status != domain.RunCompleted {
					t.Fatalf("during the check %v: the subsession is %s, kept for %q; want it ended", during, got.Status, got.KeptOpen)
				}
			}
		})
	}
}

func TestAKeptReasonReachesItsParentsPage(t *testing.T) {
	h := newHarness(t)
	bus, err := events.NewInProc(h.ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	h.svc.cfg.Bus = bus
	parent, child := h.returned()
	sub, err := bus.Subscribe(h.ctx, events.SubscribeOptions{Filter: events.Filter{Types: []events.Type{events.TypeRunChildren}}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sub.Close() }()
	told := func() (runs []domain.RunID) {
		for {
			select {
			case ev := <-sub.Events():
				runs = append(runs, ev.RunID)
			case <-time.After(100 * time.Millisecond):
				return runs
			}
		}
	}
	for _, reason := range []string{"it is protected", "it has files that are not committed"} {
		h.runs.keptOpen = map[domain.RunID]string{child: reason}
		h.svc.recheck(h.ctx, events.Event{RunID: child, Payload: events.RunProtectedPayload{}})
		h.pass()
		if runs := told(); !slices.Contains(runs, parent) || !slices.Contains(runs, child) {
			t.Fatalf("events for %q went to %v, want the parent %s and the subsession", reason, runs, parent)
		}
	}
}

// A subsession opened again whose sandbox does not start keeps what its
// parent sent. Only a new message of the parent has it tried again.
func TestAReopenThatDoesNotStartKeepsItsMessages(t *testing.T) {
	h := newHarness(t)
	const why = "start container: runtime: setup script exited 3: npm error code E404"
	starts := 0
	sandbox := func(run domain.RunID, s protocol.RunSandbox) {
		h.runs.mu.Lock()
		defer h.runs.mu.Unlock()
		h.runs.sandboxes = map[domain.RunID]protocol.RunSandbox{run: s}
	}
	works := false
	h.svc.cfg.Reopen = func(ctx context.Context, child *domain.Run, _ domain.RunID, check bool) error {
		if check {
			return nil
		}
		starts++
		row, err := h.db.GetRun(ctx, child.ID)
		if err != nil {
			return err
		}
		row.Status, row.Activity, row.FinishedAt = domain.RunNeedsAttention, "", nil
		if err = h.db.ClaimReturnedSandbox(ctx, row); err != nil {
			return err
		}
		if works {
			sandbox(child.ID, protocol.RunSandbox{State: protocol.SandboxAwake})
			return nil
		}
		sandbox(child.ID, protocol.RunSandbox{State: protocol.SandboxNone, Error: why})
		return h.db.SetRunSandboxReleased(ctx, child.ID, time.Now().UTC())
	}
	parent, child := h.returned()
	h.pass()
	h.resumeFor(parent, child)
	unread := func(want int, when string) {
		t.Helper()
		if n, err := h.db.CountUnackedRunMessages(h.ctx, child); err != nil || n != want {
			t.Fatalf("%s %d messages wait, %v; want %d", when, n, err, want)
		}
	}
	for range 4 {
		h.pass()
	}
	h.restart()
	for range 4 {
		h.pass()
	}
	if starts != 1 {
		t.Fatalf("one message started it %d times", starts)
	}
	unread(1, "after the failed start")
	if n := h.sentWith("could not start again: " + why); n != 1 {
		t.Fatalf("the parent was told %d times, want once: %+v", n, h.mail.sent)
	}
	if r, err := h.db.ChildReturn(h.ctx, child); err != nil || r.State != domain.ChildReturnUnopened || r.Reason != why {
		t.Fatalf("return = %+v, %v", r, err)
	}
	if got, err := h.svc.ReopenFailed(h.ctx, child, parent, time.Now()); err != nil || got != why {
		t.Fatalf("a new message is told %q, %v", got, err)
	}
	if got, err := h.svc.ReopenFailed(h.ctx, child, parent, time.Now().Add(-time.Hour)); err != nil || got != "" {
		t.Fatalf("a message from before the failure is told %q, %v", got, err)
	}

	works = true
	if _, err := h.db.AppendRunMessageCreated(h.ctx, &store.RunMessage{WorkspaceID: h.ws.ID, FromRun: parent, ToRun: child,
		Kind: store.RunMessageKindMessage, Body: "and this", IdempotencyKey: "second"}, protocol.CoordMaxUnread); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		h.pass()
	}
	if starts != 2 {
		t.Fatalf("the next message started it %d times, want once more", starts-1)
	}
	msgs, _, _, err := h.db.DeliverRunMessages(h.ctx, child, "", 10)
	if err != nil || len(msgs) != 2 || msgs[0].Body != "fix it" || msgs[1].Body != "and this" {
		t.Fatalf("it reads %+v, %v; want both, in order", msgs, err)
	}
	if _, err = h.db.ChildReturn(h.ctx, child); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the open subsession still has a return: %v", err)
	}
}

func TestACancelledReopenStartsNothing(t *testing.T) {
	h := newHarness(t)
	starts := 0
	refusal := errNoRoom
	h.svc.cfg.Reopen = func(ctx context.Context, child *domain.Run, _ domain.RunID, check bool) error {
		if check {
			return nil
		}
		if refusal != nil {
			return refusal
		}
		starts++
		row, err := h.db.GetRun(ctx, child.ID)
		if err != nil {
			return err
		}
		row.Status, row.FinishedAt = domain.RunNeedsAttention, nil
		return h.db.ClaimReturnedSandbox(ctx, row)
	}
	parent, child := h.returned()
	h.pass()
	h.resumeFor(parent, child)
	h.pass()
	notices := len(h.mail.sent)
	if _, err := h.svc.HandleAgent(h.ctx, parent, protocol.MethodChildCancel, []byte(`{"run_id":"`+string(child)+`"}`)); err != nil {
		t.Fatal(err)
	}
	// The pass that read the row before the cancel comes to the claim after.
	row := h.get(child)
	row.Status, row.FinishedAt = domain.RunNeedsAttention, nil
	if err := h.db.ClaimReturnedSandbox(h.ctx, row); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("the claim of a cancelled reopen = %v, want a conflict", err)
	}
	refusal = nil
	for range 3 {
		h.pass()
	}
	n, err := h.db.CountUnackedRunMessages(h.ctx, child)
	if err != nil || n != 0 || starts != 0 || !h.get(child).Status.Terminal() || len(h.mail.sent) != notices {
		t.Fatalf("after the cancel: %d messages wait (%v), %d starts, status %s, %d notices", n, err, starts, h.get(child).Status, len(h.mail.sent)-notices)
	}
}

// The running service hears of what can settle a kept subsession.
func TestUnprotectingOrWakingASubsessionHasItCheckedAgain(t *testing.T) {
	for name, payload := range map[string]events.Payload{"unprotected": events.RunProtectedPayload{}, "woken": events.RunSleepPayload{}} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			bus, err := events.NewInProc(h.ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			h.svc.cfg.Bus, h.svc.cfg.Interval = bus, 20*time.Millisecond
			_, child := h.returned()
			h.runs.keptOpen = map[domain.RunID]string{child: "it is protected"}
			h.pass()
			if err = h.svc.Start(h.ctx); err != nil {
				t.Fatal(err)
			}
			defer func() { _ = h.svc.Close() }()
			h.runs.mu.Lock()
			h.runs.keptOpen = nil
			h.runs.mu.Unlock()
			time.Sleep(200 * time.Millisecond)
			if h.get(child).Status.Terminal() {
				t.Fatal("a kept subsession was checked again with nothing changed")
			}
			if _, err = bus.Publish(h.ctx, events.Event{WorkspaceID: h.ws.ID, RunID: child, Payload: payload}); err != nil {
				t.Fatal(err)
			}
			for deadline := time.Now().Add(10 * time.Second); !h.get(child).Status.Terminal(); time.Sleep(20 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatal("the subsession was not checked again")
				}
			}
		})
	}
}
