package scheduler

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
	"github.com/cloudfield-ai/cloudfield/internal/watch"
)

func TestAHeldWaitThatFiresForARefusedSessionWaitsForTheRefusalsToEnd(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	e, rt := newACPEnv(t, withServerBinary(fakeServerBinary(t, "#!/bin/sh\necho cloudfield\n")))
	rt.fixture.ProviderRefuses = new(atomic.Bool)
	mail := e.mail(t, e.sched, new(atomic.Bool))
	clock := &testClock{now: time.Now().UTC()}
	waits, err := watch.New(watch.Config{
		Store: storetest.Unscoped{DB: e.db}, Bus: e.bus, Runs: e.sched, Now: clock.Now, Tick: 50 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	waits.UseRunNotifier(mail)
	e.sched.UseRunWaits(waits)
	if err = waits.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = waits.Close() })

	run, _ := e.launchTalked(t)
	owner := e.waitStoreStatus(t, run, domain.RunNeedsAttention)
	spec, err := protocol.ParseWaitSpec("time:20m")
	if err != nil {
		t.Fatal(err)
	}
	report := &store.CoordStateReport{RunID: run, Member: owner.MemberID, IdempotencyKey: "timer", Outcome: protocol.CoordOutcomeWaiting,
		Summary: "check back", Until: []string{spec.Spec}, OnlyTimers: true}
	if _, err = waits.RegisterWait(ctx, owner, report, []protocol.WaitSpec{spec}); err != nil {
		t.Fatal(err)
	}
	if err = e.db.MarkCoordStateReportApplied(ctx, run, report.IdempotencyKey); err != nil {
		t.Fatal(err)
	}
	resolved, err := waits.SettleRunWaits(ctx, run)
	if err != nil || len(resolved) != 0 {
		t.Fatalf("resolved = %+v, %v, want the timer held", resolved, err)
	}

	refuseTurns(t, e, rt, run)
	held, err := waits.RunWaits(ctx, run)
	if err != nil || len(held) != 1 || held[0].State != protocol.WaitPending {
		t.Fatalf("waits after three refusals = %+v, %v, want the timer still held", held, err)
	}
	wire := &rt.all()[0].wire
	before := len(wire.prompts(t))
	clock.advance(21 * time.Minute)
	waitFor(t, "the timer's notice in the inbox", func() bool { return len(e.inbox(t, run)) > 0 })
	fired, err := e.db.GetRunWait(ctx, held[0].ID)
	if err != nil || fired.WaitState != protocol.WaitResolved || fired.DeliveredAt == nil {
		t.Fatalf("timer = %+v, %v, want it resolved and delivered", fired, err)
	}
	inbox := e.inbox(t, run)
	if len(inbox) != 1 {
		t.Fatalf("%d messages, want only the timer's notice", len(inbox))
	}
	notice := inbox[0]
	if notice.ToRun != run || notice.CorrelationID != fired.ID || !strings.HasPrefix(notice.Body, domain.WaitNoticeLead+"time:20m resolved: reached.") ||
		notice.DeliveredAt != nil || notice.AckedAt != nil || notice.RetiredAt != nil {
		t.Fatalf("message = %+v, want the timer's unread notice", notice)
	}
	if turns, _ := e.sched.ProviderRefused(run); turns != 3 || e.sched.Wakeable(run) || e.sched.MailWakes(run) {
		t.Fatalf("the timer left %d refusals, want three and mail unable to wake the session", turns)
	}
	if got := len(wire.prompts(t)); got != before {
		t.Fatalf("the timer started %d turns while the session was refused", got-before)
	}

	say(t, e, e.sched, run, "say pong")
	waitItems(t, e.sched, run, "the typed turn", turnEnded("end_turn", 2))
	waitFor(t, "the refusals to end", func() bool {
		turns, _ := e.sched.ProviderRefused(run)
		return turns == 0
	})
	waitItems(t, e.sched, run, "the timer's wake turn", turnEnded("end_turn", 3))
	prompts := wire.prompts(t)[before:]
	if len(prompts) != 2 {
		t.Fatalf("%d prompts, want the typed message and the timer's wake", len(prompts))
	}
	_, rest, _ := strings.Cut(notice.Body, "\n")
	read, _, _ := strings.Cut(rest, "\n")
	want := protocol.CoordWaitContext("time:20m resolved", read, 0)
	if typed, wake := textOf(prompts[0])[0], textOf(prompts[1])[0]; typed != "say pong" || !strings.Contains(wake, want) {
		t.Fatalf("prompts = %q then %q, want the typed message then %q", typed, wake, want)
	}
}
