package watch

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

func TestAPromptLeavesTheWaitsHeldAndNamesThem(t *testing.T) {
	t.Parallel()
	h := newWaitHarness(t)
	owner, a := h.run(h.ada, "Integrate"), h.run(h.ada, "A")
	if line, err := h.svc.PersonPrompted(h.ctx, owner.ID); err != nil || line != "" {
		t.Fatalf("line with nothing held = %q, %v; want none", line, err)
	}
	h.mustReport(owner, finished(a.ID), "time:1h")
	line, err := h.svc.PersonPrompted(h.ctx, owner.ID)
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
// returns its count.
func (h *waitHarness) timer(owner *domain.Run, onlyTimers bool, until ...string) int {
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
	return report.TimerResets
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

func TestOnlyResettingATimerStopsAtThreeAcrossARestart(t *testing.T) {
	t.Parallel()
	h := newWaitHarness(t)
	owner := h.run(h.ada, "Look again")
	for want := range store.MaxTimerResets {
		if got := h.timer(owner, true, "time:20m"); got != want {
			t.Fatalf("report %d counts %d, want %d", want+1, got, want)
		}
		if h.only(owner.ID).State != protocol.WaitPending {
			t.Fatalf("report %d set no timer", want+1)
		}
		// Reporting before it fires, as after peer mail, is no re-set.
		if got := h.timer(owner, true, "time:20m"); got != want {
			t.Fatalf("a timer replaced before it fired counts %d, want %d", got, want)
		}
		h.fires(owner)
		h.restart()
	}
	if got := h.timer(owner, true, "time:20m"); got != store.MaxTimerResets {
		t.Fatalf("the third re-set counts %d", got)
	}
	if w := h.only(owner.ID); w.State != protocol.WaitResolved {
		t.Fatalf("wait = %+v, want the third re-set to set no timer", w)
	}
	if got := h.timer(owner, true, "time:20m"); got != store.MaxTimerResets {
		t.Fatalf("a timer after the stop counts %d, want it still stopped", got)
	}
}

func TestWhatStartsTheTimerCountOver(t *testing.T) {
	t.Parallel()
	for name, reset := range map[string]func(*waitHarness, *domain.Run){
		"a person's prompt": func(h *waitHarness, owner *domain.Run) {
			if _, err := h.svc.PersonPrompted(h.ctx, owner.ID); err != nil {
				h.t.Fatal(err)
			}
			h.timer(owner, true, "time:20m")
		},
		"another condition": func(h *waitHarness, owner *domain.Run) {
			h.timer(owner, false, "time:20m", finished(h.run(h.ada, "Build").ID))
		},
		"a live subsession": func(h *waitHarness, owner *domain.Run) { h.timer(owner, false, "time:20m") },
		"an answered report": func(h *waitHarness, owner *domain.Run) {
			h.clock.advance(time.Second)
			report := &store.CoordStateReport{RunID: owner.ID, IdempotencyKey: "a", Outcome: protocol.CoordOutcomeAnswered, Summary: "hi", CreatedAt: h.clock.now()}
			if _, err := h.db.RecordCoordStateReport(h.ctx, report); err != nil {
				h.t.Fatal(err)
			}
			if err := h.db.MarkCoordStateReportApplied(h.ctx, owner.ID, "a"); err != nil {
				h.t.Fatal(err)
			}
			h.timer(owner, true, "time:20m")
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newWaitHarness(t)
			owner := h.run(h.ada, "Look again")
			h.timer(owner, true, "time:20m")
			h.fires(owner)
			h.timer(owner, true, "time:20m")
			h.fires(owner)
			if got := h.timer(owner, true, "time:20m"); got != 2 {
				t.Fatalf("count before the reset = %d, want 2", got)
			}
			h.fires(owner)
			reset(h, owner)
			h.fires(owner)
			if got := h.timer(owner, true, "time:20m"); got < 1 || got >= store.MaxTimerResets {
				t.Fatalf("count after the reset = %d, want it started over", got)
			}
		})
	}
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
				if w.State != protocol.WaitCancelled || w.EndedCause != store.WaitHandedOver {
					t.Fatalf("wait right after the transfer = %+v, want it ended by the handover", w)
				}
			}
			h.inbox.fail.Store(false)
			h.status(b, domain.RunCompleted, "", "")
			h.clock.advance(maxBackoff)
			h.restart()
			h.eventually("the mail", func() bool { return len(h.inbox.messages(owner.ID)) > 0 })
			h.clock.advance(maxBackoff)
			h.settle()
			mail := h.inbox.messages(owner.ID)
			if len(mail) != 1 {
				t.Fatalf("mail = %+v, want one message", mail)
			}
			for _, want := range []string{"handed to another member", "- " + finished(a.ID), "- " + finished(b.ID), "- " + finished(c.ID), "--until"} {
				if !strings.Contains(mail[0].body, want) {
					t.Fatalf("mail =\n%s\nwant it to hold %q", mail[0].body, want)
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
