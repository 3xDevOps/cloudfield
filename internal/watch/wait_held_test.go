package watch

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/github"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func TestAPromptLeavesTheWaitsHeldAndNamesThem(t *testing.T) {
	t.Parallel()
	h := newWaitHarness(t)
	owner, a := h.run(h.ada, "Integrate"), h.run(h.ada, "A")
	if line, err := h.svc.HeldLine(h.ctx, owner.ID); err != nil || line != "" {
		t.Fatalf("line with nothing held = %q, %v; want none", line, err)
	}
	h.mustReport(owner, finished(a.ID), "time:1h")
	line, err := h.svc.HeldLine(h.ctx, owner.ID)
	if err != nil || strings.Contains(line, "\n") {
		t.Fatalf("line = %q, %v; want one line", line, err)
	}
	for _, want := range []string{"Cloudfield: you still wait on ", finished(a.ID) + " (run " + string(a.ID) + " is running; deadline ",
		"time:1h (due at ", "--drop-waits"} {
		if !strings.Contains(line, want) {
			t.Fatalf("line = %q, want it to hold %q", line, want)
		}
	}
	h.settle()
	for _, w := range h.waits(owner.ID) {
		if w.State != protocol.WaitPending {
			t.Fatalf("wait = %+v, want it still held", w)
		}
	}
	h.status(a, domain.RunCompleted, "", "")
	h.wakeHas(owner.ID, finished(a.ID)+" resolved: completed.")
}

func TestACheckBackSaysCloudfieldSetIt(t *testing.T) {
	t.Parallel()
	h := newWaitHarness(t)
	owner := h.run(h.ada, "Lead")
	report := &store.CoordStateReport{RunID: owner.ID, IdempotencyKey: "k", Outcome: protocol.CoordOutcomeWaiting, Summary: "on subsessions"}
	if _, err := h.svc.RegisterWait(h.ctx, owner, report, []protocol.WaitSpec{protocol.CheckBackSpec()}); err != nil {
		t.Fatal(err)
	}
	if err := h.db.MarkCoordStateReportApplied(h.ctx, owner.ID, "k"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.SettleRunWaits(h.ctx, owner.ID); err != nil {
		t.Fatal(err)
	}
	w := h.pending(owner.ID)
	created, _ := time.Parse(time.RFC3339Nano, w.CreatedAt)
	due, _ := time.Parse(time.RFC3339Nano, w.ExpiresAt)
	if w.Spec != "time:24h" || due.Sub(created) != 24*time.Hour || !strings.HasPrefix(w.Summary, "check-back Cloudfield set while you wait on subsessions, due at ") {
		t.Fatalf("wait = %+v, want a 24 hour check-back marked as Cloudfield's", w)
	}
	h.clock.advance(24*time.Hour + time.Minute)
	h.wakeHas(owner.ID, "you have waited on subsessions for 24 hours")
}

// timer files owner's report of only a timer, as coord.report does, and
// returns whether it was stopped.
func (h *waitHarness) timer(owner *domain.Run, onlyTimers bool, until ...string) bool {
	h.t.Helper()
	specs := make([]protocol.WaitSpec, 0, len(until))
	for _, raw := range until {
		spec, err := protocol.ParseWaitSpec(raw)
		if err != nil {
			h.t.Fatal(err)
		}
		specs = append(specs, spec)
	}
	h.clock.advance(time.Second)
	report := &store.CoordStateReport{RunID: owner.ID, IdempotencyKey: fmt.Sprintf("t%d", h.keys.Add(1)), Outcome: protocol.CoordOutcomeWaiting,
		Summary: "look again", Until: until, OnlyTimers: onlyTimers}
	if _, err := h.svc.RegisterWait(h.ctx, owner, report, specs); err != nil {
		h.t.Fatal(err)
	}
	if err := h.db.MarkCoordStateReportApplied(h.ctx, owner.ID, report.IdempotencyKey); err != nil {
		h.t.Fatal(err)
	}
	if _, err := h.svc.SettleRunWaits(h.ctx, owner.ID); err != nil {
		h.t.Fatal(err)
	}
	return report.Stopped
}

// fires lets the timer owner set come due.
func (h *waitHarness) fires(owner *domain.Run) {
	h.t.Helper()
	h.clock.advance(21 * time.Minute)
	h.eventually("the timer to fire", func() bool {
		for _, w := range h.waits(owner.ID) {
			if w.State == protocol.WaitResolved && w.DeliveredAt != "" {
				return true
			}
		}
		return false
	})
}

// stopsAfter is how many timers of owner fire, each answered by only another,
// before the answer is stopped.
func (h *waitHarness) stopsAfter(owner *domain.Run) int {
	h.t.Helper()
	for n := 1; n < 10; n++ {
		h.fires(owner)
		if h.timer(owner, true, "time:20m") {
			return n
		}
	}
	h.t.Fatal("no timer was stopped")
	return 0
}

func TestOnlyResettingATimerStopsAtThreeAcrossARestart(t *testing.T) {
	t.Parallel()
	h := newWaitHarness(t)
	owner := h.run(h.ada, "Look again")
	for n := range store.MaxTimerResets {
		// Reporting again before it fires, as after peer mail, is no re-set.
		for range 2 {
			if h.timer(owner, true, "time:20m") || h.only(owner.ID).State != protocol.WaitPending {
				t.Fatalf("after %d timers fired: wait = %+v, want a timer set", n, h.only(owner.ID))
			}
		}
		h.fires(owner)
		h.restart()
	}
	for range 2 {
		if !h.timer(owner, true, "time:20m") {
			t.Fatal("a timer after the third fired was set")
		}
		if w := h.only(owner.ID); w.State != protocol.WaitResolved {
			t.Fatalf("wait = %+v, want no new timer", w)
		}
	}
}

func TestWhatStartsTheTimerCountOver(t *testing.T) {
	t.Parallel()
	accept := func(h *waitHarness, owner *domain.Run, outcome string) {
		report := &store.CoordStateReport{RunID: owner.ID, IdempotencyKey: outcome, Outcome: outcome, Summary: "hi", CreatedAt: h.clock.now()}
		if _, err := h.db.RecordCoordStateReport(h.ctx, report); err != nil {
			h.t.Fatal(err)
		}
		if err := h.db.MarkCoordStateReportApplied(h.ctx, owner.ID, outcome); err != nil {
			h.t.Fatal(err)
		}
		h.timer(owner, true, "time:20m")
	}
	reserve := func(h *waitHarness, owner *domain.Run) *store.CoordReport {
		report := &store.CoordReport{WorkspaceID: h.ws.ID, RunID: owner.ID, Outcome: store.CoordOutcomeSuccess, Summary: "done",
			NextAction: "review", IdempotencyKey: "done", CreatedAt: h.clock.now()}
		if _, err := h.db.ReserveCoordReport(h.ctx, report); err != nil {
			h.t.Fatal(err)
		}
		return report
	}
	for name, tc := range map[string]struct {
		do   func(*waitHarness, *domain.Run)
		want int
	}{
		"nothing": {func(h *waitHarness, owner *domain.Run) { h.timer(owner, true, "time:20m") }, 1},
		// The timer that fired before the prompt is the prompt's to answer.
		"a person's prompt": {func(h *waitHarness, owner *domain.Run) {
			if err := h.svc.PromptAccepted(h.ctx, owner.ID); err != nil {
				h.t.Fatal(err)
			}
			h.timer(owner, true, "time:20m")
		}, 3},
		"another condition": {func(h *waitHarness, owner *domain.Run) {
			h.timer(owner, false, "time:20m", finished(h.run(h.ada, "Build").ID))
		}, 3},
		"a live subsession":  {func(h *waitHarness, owner *domain.Run) { h.timer(owner, false, "time:20m") }, 3},
		"an answered report": {func(h *waitHarness, owner *domain.Run) { accept(h, owner, protocol.CoordOutcomeAnswered) }, 3},
		"a handover": {func(h *waitHarness, owner *domain.Run) {
			h.handOver(owner)
			owner.MemberID = h.bob.ID
			h.timer(owner, true, "time:20m")
		}, 3},
		"a success never accepted": {func(h *waitHarness, owner *domain.Run) {
			reserve(h, owner)
			h.timer(owner, true, "time:20m")
		}, 1},
		"a success": {func(h *waitHarness, owner *domain.Run) {
			if _, err := h.db.FinalizeCoordReport(h.ctx, reserve(h, owner)); err != nil {
				h.t.Fatal(err)
			}
			h.timer(owner, true, "time:20m")
		}, 3},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newWaitHarness(t)
			owner := h.run(h.ada, "Look again")
			for range 2 {
				h.timer(owner, true, "time:20m")
				h.fires(owner)
			}
			// One re-set is counted, and the second timer fired.
			tc.do(h, owner)
			if got := h.stopsAfter(owner); got != tc.want {
				t.Fatalf("stopped after %d more timers fired, want %d", got, tc.want)
			}
		})
	}
}

// A report that replaces a timer before it fires answers none, also when the
// old one fires before the report is applied.
func TestATimerThatFiresWhileItIsReplacedIsNotCounted(t *testing.T) {
	t.Parallel()
	h := newWaitHarness(t)
	owner := h.run(h.ada, "Look again")
	for range 2 {
		h.timer(owner, true, "time:20m")
		h.fires(owner)
	}
	h.timer(owner, true, "time:20m")
	spec, err := protocol.ParseWaitSpec("time:20m")
	if err != nil {
		t.Fatal(err)
	}
	report := &store.CoordStateReport{RunID: owner.ID, IdempotencyKey: "early", Outcome: protocol.CoordOutcomeWaiting, Summary: "look again",
		Until: []string{"time:20m"}, OnlyTimers: true}
	if _, err = h.svc.RegisterWait(h.ctx, owner, report, []protocol.WaitSpec{spec}); err != nil {
		t.Fatal(err)
	}
	h.fires(owner)
	if err = h.db.MarkCoordStateReportApplied(h.ctx, owner.ID, "early"); err != nil {
		t.Fatal(err)
	}
	if h.timer(owner, true, "time:20m") {
		t.Fatal("a second early replacement was stopped")
	}
	if got := h.stopsAfter(owner); got != 1 {
		t.Fatalf("stopped after %d more timers fired, want the third answered one", got)
	}
}

// A receipt keeps its own decision: a retry after a person's prompt started
// the count over is answered as the report was.
func TestAStoppedTimerStaysStoppedOnARetry(t *testing.T) {
	t.Parallel()
	h := newWaitHarness(t)
	owner := h.run(h.ada, "Look again")
	h.timer(owner, true, "time:20m")
	h.stopsAfter(owner)
	key := fmt.Sprintf("t%d", h.keys.Load())
	if err := h.svc.PromptAccepted(h.ctx, owner.ID); err != nil {
		t.Fatal(err)
	}
	if report, err := h.db.GetCoordStateReport(h.ctx, owner.ID, key); err != nil || !report.Stopped {
		t.Fatalf("receipt = %+v, %v; want it still stopped", report, err)
	}
	if h.timer(owner, true, "time:20m") {
		t.Fatal("a new timer after the prompt was stopped")
	}
}

// Accepting a report drops its conditions in the same commit, so nothing
// that fails after it leaves them held.
func TestAFinalReportDropsItsWaitsAsItIsFinalized(t *testing.T) {
	t.Parallel()
	h := newWaitHarness(t)
	owner, a := h.run(h.ada, "Integrate"), h.run(h.ada, "A")
	h.mustReport(owner, finished(a.ID))
	h.clock.advance(time.Second)
	report := &store.CoordReport{WorkspaceID: h.ws.ID, RunID: owner.ID, Outcome: store.CoordOutcomeSuccess, Summary: "done",
		NextAction: "review", IdempotencyKey: "done", CreatedAt: h.clock.now(), DropWaits: true}
	if _, err := h.db.ReserveCoordReport(h.ctx, report); err != nil {
		t.Fatal(err)
	}
	if w := h.only(owner.ID); w.State != protocol.WaitPending {
		t.Fatalf("wait = %+v, want it held until the report counts", w)
	}
	if _, err := h.db.FinalizeCoordReport(h.ctx, report); err != nil {
		t.Fatal(err)
	}
	if w := h.only(owner.ID); w.State != protocol.WaitCancelled || w.EndedCause != "the session dropped it with its success report" {
		t.Fatalf("wait = %+v, want it dropped", w)
	}
}

// mail is what run's inbox holds, whoever wrote it.
func (h *waitHarness) mail(run domain.RunID) []*store.ListedRunMessage {
	h.t.Helper()
	r, err := h.db.GetRun(h.ctx, run)
	if err != nil {
		h.t.Fatal(err)
	}
	page, err := h.db.ListRunMessages(h.ctx, store.RunMessageFilter{WorkspaceID: r.WorkspaceID, RunID: run, Limit: 10})
	if err != nil {
		h.t.Fatal(err)
	}
	return page.Items
}

// A handover ends the session's waits in the transfer itself, an unapplied
// report's and an undelivered wake included, and tells the session once.
func TestAHandoverEndsTheWaitsAndTellsTheSessionOnce(t *testing.T) {
	t.Parallel()
	for name, transfer := range map[string]func(*waitHarness, *domain.Run) error{
		"handoff": func(h *waitHarness, run *domain.Run) error {
			return h.db.TransferRunWithHandoff(h.ctx, &store.HandoffOutbox{ID: "handoff-1", WorkspaceID: h.ws.ID, RunID: run.ID,
				ActorID: h.ada.ID, FromMemberID: h.ada.ID, ToMemberID: h.bob.ID})
		},
		"transfer": func(h *waitHarness, run *domain.Run) error { return h.db.TransferRun(h.ctx, run.ID, h.bob.ID) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newWaitHarness(t)
			owner, a, b, c := h.run(h.ada, "Integrate"), h.run(h.ada, "A"), h.run(h.ada, "B"), h.run(h.ada, "C")
			h.mustReport(owner, finished(a.ID), finished(b.ID))
			h.inbox.fail.Store(true)
			h.status(a, domain.RunCompleted, "", "")
			h.eventually("a failed attempt", func() bool {
				for _, w := range h.waits(owner.ID) {
					if w.LastDeliveryError == "inbox unavailable" {
						return true
					}
				}
				return false
			})
			if err := h.register(owner, "unapplied", finished(c.ID)); err != nil {
				t.Fatal(err)
			}
			if err := transfer(h, owner); err != nil {
				t.Fatal(err)
			}
			waits := h.waits(owner.ID)
			if len(waits) != 3 {
				t.Fatalf("waits = %+v, want all three", waits)
			}
			for _, w := range waits {
				if w.State != protocol.WaitCancelled || w.EndedCause != "the session was handed to another member" {
					t.Fatalf("wait right after the transfer = %+v, want it ended by the handover", w)
				}
			}
			h.inbox.fail.Store(false)
			h.status(b, domain.RunCompleted, "", "")
			h.clock.advance(maxBackoff)
			h.restart()
			h.eventually("the mail", func() bool { return len(h.mail(owner.ID)) > 0 })
			h.clock.advance(maxBackoff)
			h.settle()
			mail := h.mail(owner.ID)
			if len(mail) != 1 {
				t.Fatalf("mail = %+v, want one message", mail)
			}
			for _, want := range []string{"handed to another member", "- " + finished(a.ID), "- " + finished(b.ID), "- " + finished(c.ID), "--until"} {
				if !strings.Contains(mail[0].Body, want) {
					t.Fatalf("mail =\n%s\nwant it to hold %q", mail[0].Body, want)
				}
			}
		})
	}
}

// A wait set again after a handover is checked as the new owner's: here bob
// cannot see the target, which ada could.
func TestAWaitSetAfterAHandoverIsCheckedAsTheNewOwner(t *testing.T) {
	t.Parallel()
	h := newWaitHarness(t)
	other := &domain.Workspace{Name: "other", BaseBranch: domain.DefaultBaseBranch}
	if err := h.db.CreateWorkspace(h.ctx, other); err != nil {
		t.Fatal(err)
	}
	if err := h.db.GrantWorkspace(h.ctx, other.ID, h.ada.ID, ""); err != nil {
		t.Fatal(err)
	}
	owner := h.run(h.ada, "Integrate")
	target := &domain.Run{WorkspaceID: h.ws.ID, MemberID: h.ada.ID, Task: "Build", Harness: "claude", Mode: domain.LaunchACP, ACP: true,
		Status: domain.RunRunning, Extras: []domain.RunRepo{{WorkspaceID: other.ID, Name: "lib", Path: "/repos/lib", Branch: "cloudfield/e"}}}
	if err := h.db.CreateRun(h.ctx, target); err != nil {
		t.Fatal(err)
	}
	h.mustReport(owner, finished(target.ID), reported(target.ID))
	if err := h.db.TransferRun(h.ctx, owner.ID, h.bob.ID); err != nil {
		t.Fatal(err)
	}
	owner, err := h.db.GetRun(h.ctx, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, until := range []string{finished(target.ID), reported(target.ID)} {
		if err = h.register(owner, "again-"+until, until); err == nil || !strings.HasSuffix(err.Error(), "no such run") {
			t.Fatalf("%s as the new owner = %v, want it refused as missing", until, err)
		}
	}
}

// handOver gives run to bob in one of the two transfers.
func (h *waitHarness) handOver(run *domain.Run) {
	h.t.Helper()
	if err := h.db.TransferRun(h.ctx, run.ID, h.bob.ID); err != nil {
		h.t.Fatal(err)
	}
}

// A handover that lands after a wake was claimed and before it was written
// wins: the wake, which quotes what the earlier owner could read, is not.
func TestAHandoverStopsAWakeAlreadyClaimed(t *testing.T) {
	t.Parallel()
	h := newWaitHarness(t)
	owner, a := h.run(h.ada, "Integrate"), h.run(h.ada, "A")
	h.mustReport(owner, finished(a.ID))
	handed := func() { h.handOver(owner) }
	h.inbox.claimed.Store(&handed)
	h.status(a, domain.RunCompleted, "", "a secret")
	h.eventually("the mail", func() bool { return len(h.mail(owner.ID)) > 0 })
	h.settle()
	mail := h.mail(owner.ID)
	if len(mail) != 1 || !strings.Contains(mail[0].Body, "handed to another member") || strings.Contains(mail[0].Body, "secret") {
		t.Fatalf("mail = %+v, want only the handover's", mail)
	}
}

// A handover withdraws a wake the session has not acknowledged and says so;
// one it acknowledged is part of the conversation and stays.
func TestAHandoverWithdrawsAWakeNotAcknowledged(t *testing.T) {
	t.Parallel()
	const lead, withdrew = "Cloudfield: this session was handed to another member", "\n1 wake you had not acknowledged was withdrawn.\n"
	for name, tc := range map[string]struct{ held, read, acked bool }{
		"unread": {}, "unread beside a held wait": {held: true}, "read, not acknowledged": {read: true}, "acknowledged": {read: true, acked: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newWaitHarness(t)
			owner, a, b := h.run(h.ada, "Integrate"), h.run(h.ada, "A"), h.run(h.ada, "B")
			until := []string{finished(a.ID)}
			if tc.held {
				until = append(until, finished(b.ID))
			}
			h.mustReport(owner, until...)
			h.status(a, domain.RunCompleted, "", "")
			h.awaitWake(owner.ID)
			wake := h.mail(owner.ID)[0]
			if tc.read {
				_, token, _, err := h.db.DeliverRunMessages(h.ctx, owner.ID, "", 10)
				if err != nil {
					t.Fatal(err)
				}
				if tc.acked {
					if _, _, err = h.db.AckRunMessages(h.ctx, owner.ID, token); err != nil {
						t.Fatal(err)
					}
				}
			}
			h.handOver(owner)
			h.clock.advance(maxBackoff)
			h.settle()
			inbox, _, _, err := h.db.DeliverRunMessages(h.ctx, owner.ID, "", 10)
			if err != nil {
				t.Fatal(err)
			}
			after, err := h.db.GetRunMessage(h.ctx, wake.ID)
			if err != nil {
				t.Fatal(err)
			}
			if tc.acked {
				if len(inbox) != 0 || after.RetiredAt != nil {
					t.Fatalf("inbox = %+v, wake = %+v; want an empty inbox and the wake kept", inbox, after)
				}
				return
			}
			if len(inbox) != 1 || !strings.HasPrefix(inbox[0].Body, lead) || !strings.Contains(inbox[0].Body, withdrew) ||
				strings.Contains(inbox[0].Body, "- "+finished(b.ID)) != tc.held || strings.Contains(inbox[0].Body, string(a.ID)) || after.RetiredAt == nil {
				t.Fatalf("inbox = %+v, wake = %+v; want only the handover's message, which says the wake was withdrawn", inbox, after)
			}
		})
	}
}

// wakeTwiceAndPrune wakes owner for a and b, unacknowledged, has it wait on
// c, which prunes the wait on a, and returns the two wakes, a's first.
func (h *waitHarness) wakeTwiceAndPrune(owner, a, b, c, held *domain.Run) []*store.ListedRunMessage {
	h.t.Helper()
	wake := func(target *domain.Run) *store.ListedRunMessage {
		h.t.Helper()
		var found *store.ListedRunMessage
		h.status(target, domain.RunCompleted, "", "")
		h.eventually("the wake", func() bool {
			for _, m := range h.mail(owner.ID) {
				if strings.Contains(m.Body, finished(target.ID)+" resolved") {
					found = m
				}
			}
			return found != nil
		})
		return found
	}
	h.mustReport(owner, finished(a.ID), finished(held.ID))
	first := wake(a)
	h.mustReport(owner, finished(b.ID))
	second := wake(b)
	h.mustReport(owner, finished(c.ID))
	if _, err := h.db.GetRunWait(h.ctx, first.CorrelationID); !errors.Is(err, store.ErrNotFound) {
		h.t.Fatalf("the wait on %s = %v, want it pruned", a.ID, err)
	}
	if _, err := h.db.GetRunWait(h.ctx, second.CorrelationID); err != nil {
		h.t.Fatalf("the wait on %s = %v, want it kept", b.ID, err)
	}
	return []*store.ListedRunMessage{first, second}
}

// Later waiting reports prune the row of a wait that woke the session, and
// a handover withdraws its wake all the same.
func TestAHandoverWithdrawsTheWakeOfAWaitSincePruned(t *testing.T) {
	t.Parallel()
	h := newWaitHarness(t)
	owner, a, b, c, d := h.run(h.ada, "Integrate"), h.run(h.ada, "A"), h.run(h.ada, "B"), h.run(h.ada, "C"), h.run(h.ada, "D")
	h.wakeTwiceAndPrune(owner, a, b, c, d)
	h.handOver(owner)
	inbox, _, _, err := h.db.DeliverRunMessages(h.ctx, owner.ID, "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(inbox) != 1 || !strings.Contains(inbox[0].Body, "\n2 wakes you had not acknowledged were withdrawn.\n") || strings.Contains(inbox[0].Body, string(d.ID)) {
		t.Fatalf("inbox = %+v, want only the handover's message, which counts both wakes", inbox)
	}
}

// keepsWaits fails unless owner's inbox holds exactly the messages want and
// its one wait is still pending.
func (h *waitHarness) keepsWaits(owner domain.RunID, want ...string) {
	h.t.Helper()
	inbox, _, _, err := h.db.DeliverRunMessages(h.ctx, owner, "", 10)
	if err != nil {
		h.t.Fatal(err)
	}
	got := make([]string, 0, len(inbox))
	for _, m := range inbox {
		got = append(got, m.ID)
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		h.t.Fatalf("inbox = %v, want the messages %v alone", got, want)
	}
	if w := h.only(owner); w.State != protocol.WaitPending {
		h.t.Fatalf("wait = %+v, want it still held", w)
	}
}

func TestATransferToTheSameOwnerLeavesTheWaitsAndWakes(t *testing.T) {
	t.Parallel()
	for name, transfer := range map[string]func(*waitHarness, *domain.Run) error{
		"handoff": func(h *waitHarness, run *domain.Run) error {
			return h.db.TransferRunWithHandoff(h.ctx, &store.HandoffOutbox{ID: "handoff-1", WorkspaceID: h.ws.ID, RunID: run.ID,
				ActorID: h.ada.ID, FromMemberID: h.ada.ID, ToMemberID: h.ada.ID})
		},
		"transfer": func(h *waitHarness, run *domain.Run) error { return h.db.TransferRun(h.ctx, run.ID, h.ada.ID) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newWaitHarness(t)
			owner, a, b, c, d := h.run(h.ada, "Integrate"), h.run(h.ada, "A"), h.run(h.ada, "B"), h.run(h.ada, "C"), h.run(h.ada, "D")
			wakes := h.wakeTwiceAndPrune(owner, a, b, c, d)
			if err := transfer(h, owner); err != nil {
				t.Fatal(err)
			}
			h.keepsWaits(owner.ID, wakes[0].ID, wakes[1].ID)
		})
	}
}

// A handoff stored again under its id, once the new owner's session waits
// for itself, ends and withdraws nothing more.
func TestAReplayedHandoffLeavesTheNewOwnersWaitsAndWakes(t *testing.T) {
	t.Parallel()
	h := newWaitHarness(t)
	owner, a, b, c, d := h.run(h.ada, "Integrate"), h.run(h.ada, "A"), h.run(h.ada, "B"), h.run(h.ada, "C"), h.run(h.ada, "D")
	handoff := func() {
		t.Helper()
		if err := h.db.TransferRunWithHandoff(h.ctx, &store.HandoffOutbox{ID: "handoff-1", WorkspaceID: h.ws.ID, RunID: owner.ID,
			ActorID: h.ada.ID, FromMemberID: h.ada.ID, ToMemberID: h.bob.ID}); err != nil {
			t.Fatal(err)
		}
	}
	h.mustReport(owner, "time:20m")
	handoff()
	mail := h.mail(owner.ID)
	if len(mail) != 1 || !strings.Contains(mail[0].Body, "handed to another member") {
		t.Fatalf("mail = %+v, want the handover's alone", mail)
	}
	given, err := h.db.GetRun(h.ctx, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	wakes := h.wakeTwiceAndPrune(given, a, b, c, d)
	handoff()
	h.keepsWaits(owner.ID, mail[0].ID, wakes[0].ID, wakes[1].ID)
}

// openPR answers that every pull request is open.
type openPR struct{ mergedPR }

func (p openPR) Snapshot(ctx context.Context, member domain.MemberID, repo string, number int, ci, fresh bool) (github.Snapshot, error) {
	snap, err := p.mergedPR.Snapshot(ctx, member, repo, number, ci, fresh)
	snap.State, snap.MergedAt = "open", nil
	return snap, err
}

// Every kind of condition ends, and the mail names only what everyone who
// reads the session may read about, with nothing a read found.
func TestAHandoverMailNamesOnlyWhatItsReadersMaySee(t *testing.T) {
	t.Parallel()
	h := newWaitHarness(t)
	h.pr = openPR{}
	h.restart()
	secret := &domain.Workspace{Name: "secret", BaseBranch: domain.DefaultBaseBranch, Origin: "https://github.com/acme/secret.git"}
	if err := h.db.CreateWorkspace(h.ctx, secret); err != nil {
		t.Fatal(err)
	}
	mine := &domain.Workspace{Name: "mine", BaseBranch: domain.DefaultBaseBranch, Origin: "https://github.com/Acme/App.git"}
	if err := h.db.CreateWorkspace(h.ctx, mine); err != nil {
		t.Fatal(err)
	}
	for _, ws := range []domain.WorkspaceID{secret.ID, mine.ID} {
		if err := h.db.GrantWorkspace(h.ctx, ws, h.ada.ID, ""); err != nil {
			t.Fatal(err)
		}
	}
	run := func(extras ...domain.RunRepo) *domain.Run {
		r := &domain.Run{WorkspaceID: mine.ID, MemberID: h.ada.ID, Task: "Ship", Harness: "claude", Mode: domain.LaunchACP, ACP: true,
			Status: domain.RunRunning, Extras: extras}
		if err := h.db.CreateRun(h.ctx, r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	target := run(domain.RunRepo{WorkspaceID: secret.ID, Name: "lib", Path: "/repos/lib", Branch: "cloudfield/e"})
	for name, tc := range map[string]struct {
		until []string
		more  string
	}{
		"hidden": {[]string{"pr:acme/secret#5:merged", finished(target.ID), "time:5h"}, "- 2 more, about a repository or session outside"},
		"shown":  {[]string{"pr:acme/app#7:merged", "terminal:build:exited", "time:5h"}, ""},
	} {
		owner := run()
		h.terms.set(owner.ID, "build", "b1", runningProcess)
		h.mustReport(owner, tc.until...)
		h.handOver(owner)
		for _, w := range h.waits(owner.ID) {
			if w.State != protocol.WaitCancelled {
				t.Fatalf("%s: wait = %+v, want it ended", name, w)
			}
		}
		h.eventually("the mail", func() bool { return len(h.mail(owner.ID)) == 1 })
		mail := h.mail(owner.ID)[0]
		body := mail.Body
		// Members who read the first line alone are told apart by the wait.
		if first, _, _ := strings.Cut(body, "\n"); !strings.HasPrefix(mail.CorrelationID, "wat-") || strings.ContainsAny(first, "#@") || strings.Contains(first, "time:") {
			t.Fatalf("%s: mail about %q starts %q, want it to name no condition", name, mail.CorrelationID, first)
		}
		if tc.more == "" {
			for _, spec := range tc.until {
				if !strings.Contains(body, "- "+spec+"\n") {
					t.Fatalf("%s: mail =\n%s\nwant it to name %s", name, body, spec)
				}
			}
			continue
		}
		if !strings.Contains(body, tc.more) || !strings.Contains(body, "- time:5h\n") || strings.Contains(body, "acme/secret") || strings.Contains(body, string(target.ID)) {
			t.Fatalf("%s: mail =\n%s", name, body)
		}
	}
}

// A waiting report that read its session before a handover is refused,
// whatever it names; one that rests on held conditions needs one still held.
func TestAWaitingReceiptIsCheckedAsItIsStored(t *testing.T) {
	t.Parallel()
	h := newWaitHarness(t)
	owner := h.run(h.ada, "Integrate")
	h.mustReport(owner, "time:20m")
	record := func(key string, member domain.MemberID, needsHeld bool) error {
		_, err := h.db.RecordCoordStateReport(h.ctx, &store.CoordStateReport{RunID: owner.ID, IdempotencyKey: key,
			Outcome: protocol.CoordOutcomeWaiting, Summary: "s", Member: member, NeedsHeld: needsHeld})
		return err
	}
	if err := record("held", h.ada.ID, true); err != nil {
		t.Fatal(err)
	}
	h.handOver(owner)
	if err := h.register(owner, "late", "time:20m"); !errors.Is(err, store.ErrNotOwned) {
		t.Fatalf("a condition for the earlier owner = %v, want it refused", err)
	}
	if err := record("late-bare", h.ada.ID, true); !errors.Is(err, store.ErrNotOwned) {
		t.Fatalf("a bare report for the earlier owner = %v, want it refused", err)
	}
	if err := record("bare", h.bob.ID, true); !errors.Is(err, store.ErrNothingHeld) {
		t.Fatalf("a report resting on conditions that ended = %v, want it refused", err)
	}
	for _, key := range []string{"late", "late-bare", "bare"} {
		if _, err := h.db.GetCoordStateReport(h.ctx, owner.ID, key); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("the refused report %s kept its key: %v", key, err)
		}
	}
}

// After a handover no wake follows, however far the clock runs, so none
// names what the session waited on before it.
func TestNoWakeFollowsAHandover(t *testing.T) {
	t.Parallel()
	h := newWaitHarness(t)
	h.pr = openPR{}
	h.restart()
	secret := &domain.Workspace{Name: "secret", BaseBranch: domain.DefaultBaseBranch, Origin: "https://github.com/acme/secret.git"}
	if err := h.db.CreateWorkspace(h.ctx, secret); err != nil {
		t.Fatal(err)
	}
	owner := h.run(h.ada, "Ship")
	h.mustReport(owner, "time:20m", "pr:acme/secret#5:merged")
	if err := h.db.TransferRunWithHandoff(h.ctx, &store.HandoffOutbox{ID: "handoff-1", WorkspaceID: h.ws.ID, RunID: owner.ID,
		ActorID: h.ada.ID, FromMemberID: h.ada.ID, ToMemberID: h.bob.ID}); err != nil {
		t.Fatal(err)
	}
	h.eventually("the handover's mail", func() bool { return len(h.mail(owner.ID)) == 1 })
	for _, d := range []time.Duration{21 * time.Minute, protocol.WaitMaxDeadline} {
		h.clock.advance(d)
		h.settle()
	}
	mail := h.mail(owner.ID)
	if len(mail) != 1 || !strings.Contains(mail[0].Body, "handed to another member") || strings.Contains(mail[0].Body, "acme/secret") {
		t.Fatalf("mail = %+v, want the handover's alone, without the private condition", mail)
	}
}

// The handover's message is in the inbox once the transfer commits, so what
// the session reports next, or drops, takes nothing from it.
func TestAHandoverMailOutlivesTheNextReport(t *testing.T) {
	t.Parallel()
	h := newWaitHarness(t)
	owner, a, b := h.run(h.ada, "Integrate"), h.run(h.ada, "A"), h.run(h.ada, "B")
	h.mustReport(owner, finished(a.ID))
	h.handOver(owner)
	owner, err := h.db.GetRun(h.ctx, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	h.mustReport(owner, finished(b.ID))
	if err = h.svc.EndRunWaits(h.ctx, owner.ID, "the session dropped it", h.clock.now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if mail := h.mail(owner.ID); len(mail) != 1 || !strings.Contains(mail[0].Body, "- "+finished(a.ID)+"\n") || strings.Contains(mail[0].Body, finished(b.ID)) {
		t.Fatalf("mail = %+v, want the handover's, naming what it ended", mail)
	}
}

// A wake is written and recorded as delivered at once, so a handover that
// lands right after it does not name its wait again.
func TestAHandoverRightAfterAWakeDoesNotNameItsWait(t *testing.T) {
	t.Parallel()
	h := newWaitHarness(t)
	owner, a := h.run(h.ada, "Integrate"), h.run(h.ada, "A")
	h.mustReport(owner, finished(a.ID))
	handed := make(chan struct{})
	hand := func() { h.handOver(owner); close(handed) }
	h.inbox.written.Store(&hand)
	h.status(a, domain.RunCompleted, "", "")
	<-handed
	h.settle()
	inbox, _, _, err := h.db.DeliverRunMessages(h.ctx, owner.ID, "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(inbox) != 1 || !strings.Contains(inbox[0].Body, "handed to another member.") || strings.Contains(inbox[0].Body, string(a.ID)) {
		t.Fatalf("inbox = %+v, want only the handover's message, which names no wait", inbox)
	}
	if w := h.only(owner.ID); w.State != protocol.WaitResolved || w.DeliveredAt == "" {
		t.Fatalf("wait = %+v, want it resolved and delivered", w)
	}
}

// The check-back the server sets counts against the same hourly limit as the
// conditions a session names.
func TestCheckBacksCountAgainstTheHourlyLimit(t *testing.T) {
	t.Parallel()
	h := newWaitHarness(t)
	owner := h.run(h.ada, "Lead")
	checkBack := func(key string) error {
		_, err := h.svc.RegisterWait(h.ctx, owner, &store.CoordStateReport{RunID: owner.ID, IdempotencyKey: key,
			Outcome: protocol.CoordOutcomeWaiting, Summary: "s", CheckBack: true}, []protocol.WaitSpec{protocol.CheckBackSpec()})
		return err
	}
	for n := range store.MaxWaitReportsPerHour {
		if err := checkBack(fmt.Sprintf("c%d", n)); err != nil {
			t.Fatalf("check-back %d: %v", n+1, err)
		}
	}
	if err := checkBack("over"); err == nil || !strings.Contains(err.Error(), "in the last hour") {
		t.Fatalf("a check-back past the limit = %v, want it refused", err)
	}
	if err := h.register(owner, "named", "time:20m"); err == nil {
		t.Fatal("a named condition past the limit was set")
	}
}
