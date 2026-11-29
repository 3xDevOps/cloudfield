package scheduler

import (
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/agentstatus"
	"github.com/3xDevOps/cloudfield/internal/control"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// owedEnv is a parked interactive run that mail wakes, with a peer to send
// it mail.
type owedEnv struct {
	*testEnv
	run, peer *domain.Run
}

func newOwedEnv(t *testing.T, mutate func(*Config)) *owedEnv {
	t.Helper()
	e := newReportingEnv(t, func(cfg *Config) {
		cfg.StallThreshold = time.Hour
		if mutate != nil {
			mutate(cfg)
		}
	})
	run, _ := e.launchReporting(t)
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	peer, _ := e.launchReporting(t)
	e.waitStoreStatus(t, peer.ID, domain.RunRunning)
	e.sched.mu.Lock()
	wakes := e.sched.runs[run.ID].mailWakes()
	e.sched.mu.Unlock()
	if !wakes {
		t.Fatal("the test run is not one mail wakes")
	}
	return &owedEnv{testEnv: e, run: run, peer: peer}
}

func (e *owedEnv) park(t *testing.T) {
	t.Helper()
	if err := e.sched.ReportAgentState(t.Context(), e.run.ID, agentstatus.Report{State: agentstatus.Idle, Reason: agentstatus.ReasonIdle}); err != nil {
		t.Fatal(err)
	}
	e.waitStoreStatus(t, e.run.ID, domain.RunNeedsAttention)
}

// mail writes unread mail to the run that arrived ago before now.
func (e *owedEnv) mail(t *testing.T, from domain.RunID, key, body string, ago time.Duration) *store.RunMessage {
	t.Helper()
	m := &store.RunMessage{WorkspaceID: e.ws.ID, FromRun: from, ToRun: e.run.ID, Body: body, IdempotencyKey: key,
		CreatedAt: time.Now().UTC().Add(-ago)}
	if err := e.db.AppendRunMessage(t.Context(), m, 100); err != nil {
		t.Fatal(err)
	}
	return m
}

// parkedFor moves the run's parking and its last turn's start into the past.
func (e *owedEnv) parkedFor(parked, turn time.Duration) {
	e.sched.mu.Lock()
	defer e.sched.mu.Unlock()
	entry := e.sched.runs[e.run.ID]
	entry.parkedSince = time.Now().UTC().Add(-parked)
	entry.turnStartedAt = time.Now().UTC().Add(-turn)
}

func (e *owedEnv) row(t *testing.T) *domain.Run {
	t.Helper()
	e.sched.refreshActivities(t.Context())
	row, err := e.db.GetRun(t.Context(), e.run.ID)
	if err != nil {
		t.Fatal(err)
	}
	return row
}

func (e *owedEnv) wantStalled(t *testing.T, what, reason string) {
	t.Helper()
	row := e.row(t)
	if row.Activity != domain.ActivityNeedsYou || row.Reason != reason || !row.NeedsAttention(false) {
		t.Fatalf("%s: got %s %q, want needs-you %q", what, row.Activity, row.Reason, reason)
	}
	if got := e.sched.Stalled(e.run.ID, row.Activity); got != domain.StallOwedWake {
		t.Fatalf("%s: stalled %q, want %q", what, got, domain.StallOwedWake)
	}
	if got := e.sched.Cause(e.run.ID, row.Activity); got != events.CauseWaitFault {
		t.Fatalf("%s: cause %q, want %q", what, got, events.CauseWaitFault)
	}
}

func (e *owedEnv) wantQuiet(t *testing.T, what string) *domain.Run {
	t.Helper()
	row := e.row(t)
	if row.NeedsAttention(false) || strings.HasPrefix(row.Reason, waitBrokenReasonPrefix) || e.sched.Stalled(e.run.ID, row.Activity) != "" {
		t.Fatalf("%s: got %s %q stalled %q, want a session that asks nobody", what, row.Activity, row.Reason, e.sched.Stalled(e.run.ID, row.Activity))
	}
	return row
}

func clock(m *store.RunMessage) string { return m.CreatedAt.UTC().Format("2006-01-02 15:04 UTC") }

// A parked session whose mail sat unread for ten minutes with no turn
// started needs a person, with the oldest unread item and its arrival in the
// reason. The reason holds no age, so the need is announced once.
func TestUnreadMailThatStartsNoTurnNeedsYou(t *testing.T) {
	t.Parallel()
	e := newOwedEnv(t, nil)
	e.park(t)
	e.parkedFor(time.Hour, 2*time.Hour)
	e.wantQuiet(t, "parked with no mail")

	e.mail(t, e.peer.ID, "", "newer", 9*time.Minute)
	e.wantQuiet(t, "mail unread for nine minutes")

	oldest := e.mail(t, e.peer.ID, "", "older", 11*time.Minute)
	want := waitBrokenReasonPrefix + "mail from " + string(e.peer.ID) + " has been unread since " + clock(oldest) + " and started no turn"
	e.wantStalled(t, "mail unread for eleven minutes", want)
	sub := e.subscribe(t)
	e.sched.refreshActivities(t.Context())
	expectNoStatusEvent(t, sub, e.run.ID, "a second look at the same stall")
}

// The wake is owed from the later of the mail's arrival and the end of the
// turn it arrived in: mail that waited out a long turn is not late the
// moment the turn ends.
func TestMailThatArrivedMidTurnIsOwedFromTheTurnsEnd(t *testing.T) {
	t.Parallel()
	e := newOwedEnv(t, nil)
	e.mail(t, e.peer.ID, "", "arrived mid-turn", time.Hour)
	e.wantQuiet(t, "a session working with unread mail")
	e.park(t)
	e.parkedFor(9*time.Minute, 2*time.Hour)
	e.wantQuiet(t, "nine minutes after the turn ended")
	e.parkedFor(11*time.Minute, 2*time.Hour)
	if row := e.row(t); !row.NeedsAttention(false) {
		t.Fatalf("eleven minutes after the turn ended: got %s %q, want needs-you", row.Activity, row.Reason)
	}
}

// A wait's result names the condition and how it ended.
func TestAWrittenWakeThatStartsNoTurnNeedsYou(t *testing.T) {
	t.Parallel()
	waits := &fakeWaits{}
	e := newOwedEnv(t, func(cfg *Config) { cfg.WaitConditions = waits })
	ctx := t.Context()
	if err := e.sched.ReportWaiting(ctx, e.run.ID, "wait-ci", protocol.CoordWaitingForCI, "CI on #582", time.Now()); err != nil {
		t.Fatal(err)
	}
	e.park(t)
	passed := checking(time.Now())
	passed.State, passed.Summary = waitResolved, "checks 12 passed"
	passed.ResolvedAt, passed.DeliveredAt = time.Now(), time.Now()
	waits.set(nil, passed)
	e.parkedFor(time.Hour, 2*time.Hour)
	notice := e.mail(t, e.run.ID, "wait:w1:passed", "Cloudfield: your wait "+checksSpec+" resolved: passed.\nObserved: checks 12 passed.", 11*time.Minute)
	e.wantStalled(t, "a wake written eleven minutes ago",
		waitBrokenReasonPrefix+checksSpec+" resolved: passed; the agent was told at "+clock(notice)+" and started no turn")

	// The next turn clears it, and its own wait starts over.
	if err := e.sched.ReportAgentState(ctx, e.run.ID, agentstatus.Report{State: agentstatus.Working, TurnStart: true}); err != nil {
		t.Fatal(err)
	}
	if row := e.wantQuiet(t, "the next turn"); row.Activity != domain.ActivityWorking {
		t.Fatalf("the next turn shows %s %q, want working", row.Activity, row.Reason)
	}
	e.park(t)
	e.parkedFor(time.Hour, 0)
	e.wantQuiet(t, "parked again with mail from before that turn")
}

// Mail a turn already saw, a session nobody is to wake and a session that is
// not waiting on mail are not stalled.
func TestMailTheSessionIsNotOwedAWakeForIsQuiet(t *testing.T) {
	t.Parallel()
	t.Run("an inbox read returned it", func(t *testing.T) {
		t.Parallel()
		e := newOwedEnv(t, nil)
		e.park(t)
		e.parkedFor(time.Hour, 2*time.Hour)
		e.mail(t, e.peer.ID, "", "read, not yet acknowledged", time.Hour)
		if _, _, _, err := e.db.DeliverRunMessages(t.Context(), e.run.ID, "", 10); err != nil {
			t.Fatal(err)
		}
		e.wantQuiet(t, "mail an inbox read returned")
	})
	t.Run("it arrived before the last turn", func(t *testing.T) {
		t.Parallel()
		e := newOwedEnv(t, nil)
		e.park(t)
		e.mail(t, e.peer.ID, "", "before the turn", time.Hour)
		e.parkedFor(30*time.Minute, 45*time.Minute)
		e.wantQuiet(t, "mail from before the last turn")
	})
	t.Run("the session is protected", func(t *testing.T) {
		t.Parallel()
		e := newOwedEnv(t, nil)
		if err := e.db.SetRunProtected(t.Context(), e.run.ID, true); err != nil {
			t.Fatal(err)
		}
		e.park(t)
		e.parkedFor(time.Hour, 2*time.Hour)
		e.mail(t, e.peer.ID, "", "to a protected session", time.Hour)
		e.wantQuiet(t, "a protected session")
	})
	t.Run("the session is paused", func(t *testing.T) {
		t.Parallel()
		e := newOwedEnv(t, nil)
		e.park(t)
		e.parkedFor(time.Hour, 2*time.Hour)
		e.mail(t, e.peer.ID, "", "to a paused session", time.Hour)
		e.sched.mu.Lock()
		e.sched.runs[e.run.ID].paused = true
		e.sched.mu.Unlock()
		e.wantQuiet(t, "a paused session")
	})
	t.Run("mail does not wake its agent", func(t *testing.T) {
		t.Parallel()
		e := newOwedEnv(t, nil)
		e.park(t)
		e.parkedFor(time.Hour, 2*time.Hour)
		e.mail(t, e.peer.ID, "", "to a session mail cannot wake", time.Hour)
		e.sched.mu.Lock()
		e.sched.runs[e.run.ID].idleWake = false
		e.sched.mu.Unlock()
		e.wantQuiet(t, "a session mail does not wake")
	})
}

// A stall ends when its mail is read with no turn: the session shows what it
// showed before.
func TestAStallEndsWhenItsMailIsRead(t *testing.T) {
	t.Parallel()
	e := newOwedEnv(t, nil)
	e.park(t)
	before := e.row(t)
	e.parkedFor(time.Hour, 2*time.Hour)
	e.mail(t, e.peer.ID, "", "late", time.Hour)
	if row := e.row(t); !row.NeedsAttention(false) {
		t.Fatalf("got %s %q, want needs-you", row.Activity, row.Reason)
	}
	if _, _, _, err := e.db.DeliverRunMessages(t.Context(), e.run.ID, "", 10); err != nil {
		t.Fatal(err)
	}
	if row := e.wantQuiet(t, "its mail read"); row.Activity != before.Activity || row.Reason != before.Reason {
		t.Fatalf("after the read: %s %q, want %s %q again", row.Activity, row.Reason, before.Activity, before.Reason)
	}
}

// An attached subsession's mail waits while a member controls it, by design.
func TestMailHeldForAMemberInControlIsQuiet(t *testing.T) {
	t.Parallel()
	ctl := control.New(control.Config{})
	e := newOwedEnv(t, func(cfg *Config) { cfg.Control = ctl })
	child := launchChildRun(t, e.testEnv, e.peer, "claude", domain.LaunchTUI)
	e.waitStoreStatus(t, child.ID, domain.RunRunning)
	e.run = child
	lease, _, err := ctl.Acquire(string(child.ID), string(e.member.ID), "browser", false)
	if err != nil {
		t.Fatal(err)
	}
	e.park(t)
	e.parkedFor(time.Hour, 2*time.Hour)
	e.mail(t, e.peer.ID, "", "to a held subsession", time.Hour)
	e.wantQuiet(t, "a subsession a member controls")
	if err := ctl.Release(string(child.ID), e.member.ID, "browser", lease.Generation); err != nil {
		t.Fatal(err)
	}
	if row := e.row(t); !row.NeedsAttention(false) {
		t.Fatalf("once the member let go: got %s %q, want needs-you", row.Activity, row.Reason)
	}
}

// A parent whose finished subsession's report sits unread reads "1 unread
// subsession message" only until the wake is late.
func TestUnreadSubsessionMailNeedsYouOnceTheWakeIsLate(t *testing.T) {
	t.Parallel()
	e := newOwedEnv(t, nil)
	child := launchChildRun(t, e.testEnv, e.run, "claude", domain.LaunchTUI)
	e.waitStoreStatus(t, child.ID, domain.RunRunning)
	if err := e.db.SetChildState(t.Context(), child.ID, domain.ChildCancelled, "", domain.ChildQueued, domain.ChildLaunching, domain.ChildStarted); err != nil {
		t.Fatal(err)
	}
	e.park(t)
	e.parkedFor(5*time.Minute, 2*time.Hour)
	e.mail(t, child.ID, "", "done", 11*time.Minute)
	if row := e.wantQuiet(t, "five minutes after the turn ended"); row.Activity != domain.ActivityWaitingAgents || row.Reason != "1 unread subsession message" {
		t.Fatalf("got %s %q, want waiting for agents on 1 unread subsession message", row.Activity, row.Reason)
	}
	e.parkedFor(11*time.Minute, 2*time.Hour)
	if row := e.row(t); !row.NeedsAttention(false) || !strings.Contains(row.Reason, "mail from "+string(child.ID)) {
		t.Fatalf("eleven minutes after the turn ended: got %s %q, want needs-you naming the subsession", row.Activity, row.Reason)
	}
	if _, _, _, err := e.db.DeliverRunMessages(t.Context(), e.run.ID, "", 10); err != nil {
		t.Fatal(err)
	}
	e.wantQuiet(t, "the report read")
}

// A server restart keeps a stall: same reason, so nothing is announced again.
func TestARestartKeepsAStall(t *testing.T) {
	t.Parallel()
	e := newOwedEnv(t, nil)
	e.park(t)
	e.parkedFor(time.Hour, 2*time.Hour)
	e.mail(t, e.peer.ID, "", "late", time.Hour)
	before := e.row(t)
	if !before.NeedsAttention(false) {
		t.Fatalf("got %s %q, want needs-you", before.Activity, before.Reason)
	}
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	cfg := e.cfg
	cfg.PTY = newFakePTY()
	cfg.PTY.(*fakePTY).logDir = e.pty.logDir
	next, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = next.Close() })
	startScheduler(t, next)
	select {
	case <-next.RecoveryReady():
	case <-time.After(30 * time.Second):
		t.Fatal("recovery did not finish")
	}
	next.refreshActivities(t.Context())
	after, err := e.db.GetRun(t.Context(), e.run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Activity != before.Activity || after.Reason != before.Reason || after.StatusSeq != before.StatusSeq {
		t.Fatalf("after the restart: %s %q seq %d, want %s %q seq %d", after.Activity, after.Reason, after.StatusSeq, before.Activity, before.Reason, before.StatusSeq)
	}
	if got := next.Stalled(e.run.ID, after.Activity); got != domain.StallOwedWake {
		t.Fatalf("after the restart: stalled %q", got)
	}
}
