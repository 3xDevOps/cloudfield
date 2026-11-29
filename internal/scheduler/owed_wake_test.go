package scheduler

import (
	"errors"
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
	wakes := e.sched.mailWakesLocked(e.sched.runs[run.ID])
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

// parked moves the run's parking alone into the past.
func (e *owedEnv) parked(ago time.Duration) {
	e.sched.mu.Lock()
	defer e.sched.mu.Unlock()
	e.sched.runs[e.run.ID].parkedSince = time.Now().UTC().Add(-ago)
}

// restarted closes the scheduler, as a server update does, and returns the
// next process's on the same state.
func (e *owedEnv) restarted(t *testing.T) *Scheduler {
	t.Helper()
	e.sched.mu.Lock()
	coord := e.sched.coordination
	e.sched.mu.Unlock()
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
	next.UseCoordination(coord.svc, coord.binDir)
	startScheduler(t, next)
	select {
	case <-next.RecoveryReady():
	case <-time.After(30 * time.Second):
		t.Fatal("recovery did not finish")
	}
	return next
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

	sub := e.subscribe(t)
	oldest := e.mail(t, e.peer.ID, "", "older", 11*time.Minute)
	want := waitBrokenReasonPrefix + "mail from another session arrived at " + clock(oldest) + " and started no turn"
	e.wantStalled(t, "mail unread for eleven minutes", want)
	// The event names the rule, for a client that follows events alone.
	if p := waitStatusEvent(t, sub, e.run.ID, domain.RunNeedsAttention).Payload.(events.RunStatusPayload); p.Stalled != domain.StallOwedWake || p.Reason != want || p.Cause != events.CauseWaitFault {
		t.Fatalf("published %q stalled %q by %s, want %q stalled %q by %s", p.Reason, p.Stalled, p.Cause, want, domain.StallOwedWake, events.CauseWaitFault)
	}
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
	notice := e.mail(t, e.run.ID, "wait:w1:passed", domain.WaitNoticeLead+checksSpec+" resolved: passed.\nObserved: checks 12 passed.", 11*time.Minute)
	e.wantStalled(t, "a wake written eleven minutes ago",
		waitBrokenReasonPrefix+checksSpec+" resolved; the agent was told at "+clock(notice)+" and started no turn")

	// The next turn clears it. Parked again, the notice from before that
	// turn is the turn's to have handled.
	if err := e.sched.ReportAgentState(ctx, e.run.ID, agentstatus.Report{State: agentstatus.Working, TurnStart: true}); err != nil {
		t.Fatal(err)
	}
	if row := e.wantQuiet(t, "the next turn"); row.Activity != domain.ActivityWorking {
		t.Fatalf("the next turn shows %s %q, want working", row.Activity, row.Reason)
	}
	e.park(t)
	e.parked(time.Hour)
	e.wantQuiet(t, "parked again with mail from before that turn")
}

// Mail is owed a wake whatever else the session waits on: a pending
// condition that is still being read does not excuse a message nobody read.
// The stalled session shows no wait, so a source read publishes nothing.
func TestUnreadMailBesideAPendingConditionNeedsYou(t *testing.T) {
	t.Parallel()
	waits := &fakeWaits{}
	e := newOwedEnv(t, func(cfg *Config) { cfg.WaitConditions = waits })
	if err := e.sched.ReportWaiting(t.Context(), e.run.ID, "wait-ci", protocol.CoordWaitingForCI, "CI on #582", time.Now()); err != nil {
		t.Fatal(err)
	}
	waits.set(nil, checking(time.Now()))
	e.park(t)
	e.parkedFor(time.Hour, 2*time.Hour)
	if row := e.wantQuiet(t, "a pending condition and no mail"); row.Activity != domain.ActivityWaitingCI {
		t.Fatalf("got %s %q, want waiting for CI", row.Activity, row.Reason)
	}
	e.mail(t, e.peer.ID, "", "while CI runs", 11*time.Minute)
	if row := e.row(t); !row.NeedsAttention(false) || e.sched.Wait(e.run.ID, row.Activity) != nil {
		t.Fatalf("got %s %q wait %+v, want needs-you with no wait shown", row.Activity, row.Reason, e.sched.Wait(e.run.ID, row.Activity))
	}
	sub := e.subscribe(t)
	waits.set(nil, checking(time.Now().Add(2*time.Minute)))
	e.sched.refreshActivities(t.Context())
	expectNoStatusEvent(t, sub, e.run.ID, "a source read while stalled")
	if _, _, _, err := e.db.DeliverRunMessages(t.Context(), e.run.ID, "", 10); err != nil {
		t.Fatal(err)
	}
	if row := e.wantQuiet(t, "the mail read"); row.Activity != domain.ActivityWaitingCI || e.sched.Wait(e.run.ID, row.Activity) == nil {
		t.Fatalf("after the read: %s %q, want waiting for CI on its condition again", row.Activity, row.Reason)
	}
}

// A session already stalled keeps its reason when a condition it waits on
// breaks as well: one stuck session, one announcement.
func TestAStalledSessionKeepsItsReasonWhenItsWaitBreaksToo(t *testing.T) {
	t.Parallel()
	waits := &fakeWaits{}
	e := newOwedEnv(t, func(cfg *Config) { cfg.WaitConditions = waits })
	if err := e.sched.ReportWaiting(t.Context(), e.run.ID, "wait-ci", protocol.CoordWaitingForCI, "CI on #582", time.Now()); err != nil {
		t.Fatal(err)
	}
	waits.set(nil, checking(time.Now()))
	e.park(t)
	e.parkedFor(time.Hour, 2*time.Hour)
	e.mail(t, e.peer.ID, "", "while CI runs", 11*time.Minute)
	stalled := e.row(t)
	if !stalled.NeedsAttention(false) {
		t.Fatalf("got %s %q, want needs-you", stalled.Activity, stalled.Reason)
	}
	unread := checking(time.Now().Add(-2 * time.Hour))
	unread.LastError = "gh: API rate limit exceeded"
	waits.set(nil, unread)
	if row := e.row(t); row.Reason != stalled.Reason || row.StatusSeq != stalled.StatusSeq || e.sched.Stalled(e.run.ID, row.Activity) != domain.StallOwedWake {
		t.Fatalf("its source unread for an hour: %q seq %d, want %q seq %d still", row.Reason, row.StatusSeq, stalled.Reason, stalled.StatusSeq)
	}
}

// A disconnected Enhanced agent takes no wake. Mail that arrived meanwhile
// is owed from its reconnection, whose own report must not publish a stall.
func TestADisconnectedSessionsMailIsOwedFromItsReturn(t *testing.T) {
	t.Parallel()
	e := newOwedEnv(t, nil)
	if err := e.sched.ReportAgentState(t.Context(), e.run.ID, agentstatus.Report{State: agentstatus.Idle, Reason: acpEndedReason + "eof"}); err != nil {
		t.Fatal(err)
	}
	if row := e.waitStoreStatus(t, e.run.ID, domain.RunNeedsAttention); row.Activity != domain.ActivityDisconnected {
		t.Fatalf("got %s %q, want disconnected", row.Activity, row.Reason)
	}
	e.parkedFor(time.Hour, 2*time.Hour)
	e.mail(t, e.peer.ID, "", "while it was gone", 30*time.Minute)
	if row := e.row(t); row.Activity != domain.ActivityDisconnected {
		t.Fatalf("with unread mail: got %s %q, want disconnected still", row.Activity, row.Reason)
	}
	// The last sweep that saw it gone was long ago.
	e.parked(time.Hour)
	sub := e.subscribe(t)
	if err := e.sched.ReportAgentState(t.Context(), e.run.ID, agentstatus.Report{State: agentstatus.Idle, Reason: agentstatus.ReasonIdle}); err != nil {
		t.Fatal(err)
	}
	for drained := false; !drained; {
		select {
		case ev := <-sub.Events():
			if p, ok := ev.Payload.(events.RunStatusPayload); ok && ev.RunID == e.run.ID && p.Stalled != "" {
				t.Fatalf("the reconnection published %s %q stalled %q", p.Activity, p.Reason, p.Stalled)
			}
		case <-time.After(200 * time.Millisecond):
			drained = true
		}
	}
	e.wantQuiet(t, "the moment it reconnected")
	e.sched.mu.Lock()
	back := time.Since(e.sched.runs[e.run.ID].parkedSince)
	e.sched.mu.Unlock()
	if back > time.Minute {
		t.Fatalf("the ten minutes run from %v ago, want from its reconnection", back)
	}
	e.parked(11 * time.Minute)
	if row := e.row(t); !row.NeedsAttention(false) || e.sched.Stalled(e.run.ID, row.Activity) != domain.StallOwedWake {
		t.Fatalf("eleven minutes after it reconnected: got %s %q, want stalled", row.Activity, row.Reason)
	}

	// Stalled, it disconnects and comes back with no sweep in between: the
	// stall does not return with its first report.
	sub = e.subscribe(t)
	for _, reason := range []string{acpEndedReason + "eof", agentstatus.ReasonIdle} {
		if err := e.sched.ReportAgentState(t.Context(), e.run.ID, agentstatus.Report{State: agentstatus.Idle, Reason: reason}); err != nil {
			t.Fatal(err)
		}
	}
	for drained := false; !drained; {
		select {
		case ev := <-sub.Events():
			if p, ok := ev.Payload.(events.RunStatusPayload); ok && ev.RunID == e.run.ID && p.Stalled != "" {
				t.Fatalf("its return published %s %q stalled %q", p.Activity, p.Reason, p.Stalled)
			}
		case <-time.After(200 * time.Millisecond):
			drained = true
		}
	}
	if row := e.wantQuiet(t, "back again"); row.Activity == domain.ActivityDisconnected {
		t.Fatalf("back again: got %s %q, want it returned", row.Activity, row.Reason)
	}
}

// A session saved to disk while idle is woken for its mail. When that wake
// is refused, for want of memory for example, no turn starts and the mail
// stays unread: the session is stalled like any other, asleep or not.
func TestASleepingSessionWhoseWakeWasRefusedNeedsYou(t *testing.T) {
	t.Parallel()
	e := newOwedEnv(t, nil)
	e.park(t)
	e.parkedFor(time.Hour, 2*time.Hour)
	e.sched.mu.Lock()
	entry := e.sched.runs[e.run.ID]
	entry.paused, entry.asleepSince = true, time.Now().UTC().Add(-50*time.Minute)
	e.sched.mu.Unlock()
	e.wantQuiet(t, "asleep with no mail")
	late := e.mail(t, e.peer.ID, "", "to a sleeping session", 20*time.Minute)
	e.sched.mu.Lock()
	entry.wakeErr = errors.New("scheduler: wake the session: the server has 2 GiB free and the session needs 12 GiB")
	e.sched.mu.Unlock()
	e.wantStalled(t, "asleep, its wake refused",
		waitBrokenReasonPrefix+"mail from another session arrived at "+clock(late)+" and started no turn")
}

// A wake is owed ten minutes after the latest of the mail's arrival, the
// session's parking and the typing of a wake notice a member held.
func TestOwedTextCountsFromTheLatestAnchor(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 29, 4, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	for _, tc := range []struct {
		name                   string
		arrived, parked, typed time.Duration
		owed                   bool
	}{
		{"all long ago", time.Hour, time.Hour, time.Hour, true},
		{"mail nine minutes old", 9 * time.Minute, time.Hour, time.Hour, false},
		{"parked nine minutes ago", time.Hour, 9 * time.Minute, time.Hour, false},
		{"a notice typed nine minutes ago", time.Hour, time.Hour, 9 * time.Minute, false},
		{"a notice typed eleven minutes ago", time.Hour, time.Hour, 11 * time.Minute, true},
	} {
		mail := &store.OwedMail{From: "run-peer", CreatedAt: ago(tc.arrived), NoticeTypedAt: ago(tc.typed)}
		if got := owedText("run-self", mail, ago(tc.parked), now); (got != "") != tc.owed {
			t.Errorf("%s: owed %q, want owed %v", tc.name, got, tc.owed)
		}
	}
}

// A notice the server wrote to the session itself, such as a watch's relay,
// is named as one, not as mail from the session.
func TestAnUnreadNoticeIsNamedAsCloudfields(t *testing.T) {
	t.Parallel()
	e := newOwedEnv(t, nil)
	e.park(t)
	e.parkedFor(time.Hour, 2*time.Hour)
	relay := e.mail(t, e.run.ID, "relay:w1:n1", "Cloudfield: watch on acme/api#12: a review comment", time.Hour)
	e.wantStalled(t, "a relay nobody read", waitBrokenReasonPrefix+"a Cloudfield notice arrived at "+clock(relay)+" and started no turn")
}

// Mail a turn already saw, a session nobody is to wake and a session that is
// not waiting on mail are not stalled.
func TestMailTheSessionIsNotOwedAWakeForIsQuiet(t *testing.T) {
	t.Parallel()
	late := func(t *testing.T, e *owedEnv) {
		t.Helper()
		e.parkedFor(time.Hour, 2*time.Hour)
		e.mail(t, e.peer.ID, "", "late", time.Hour)
	}
	t.Run("an inbox read returned it", func(t *testing.T) {
		t.Parallel()
		e := newOwedEnv(t, nil)
		e.park(t)
		late(t, e)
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
	t.Run("mail does not wake its agent", func(t *testing.T) {
		t.Parallel()
		e := newOwedEnv(t, nil)
		e.park(t)
		late(t, e)
		e.sched.mu.Lock()
		e.sched.runs[e.run.ID].idleWake = false
		e.sched.mu.Unlock()
		e.wantQuiet(t, "a session mail does not wake")
	})
	t.Run("coordination is off", func(t *testing.T) {
		t.Parallel()
		e := newOwedEnv(t, nil)
		e.park(t)
		late(t, e)
		e.sched.mu.Lock()
		e.sched.coordination.enabled = false
		e.sched.mu.Unlock()
		e.wantQuiet(t, "a session with coordination off")
	})
	t.Run("a summary that reads like a quiet turn is the agent's text", func(t *testing.T) {
		t.Parallel()
		e := newOwedEnv(t, nil)
		if err := e.sched.ReportAnswered(t.Context(), e.run.ID, "answer", stalledReasonPrefix+"upstream build", time.Now()); err != nil {
			t.Fatal(err)
		}
		e.park(t)
		late(t, e)
		if row := e.row(t); !row.NeedsAttention(false) {
			t.Fatalf("an answered session with unread mail: got %s %q, want needs-you", row.Activity, row.Reason)
		}
		// Nor after a restart, which has only the row and the sidecar.
		if _, _, _, err := e.db.DeliverRunMessages(t.Context(), e.run.ID, "", 10); err != nil {
			t.Fatal(err)
		}
		row := e.wantQuiet(t, "its mail read")
		if row.Activity != domain.ActivityAnswered || row.Reason != stalledReasonPrefix+"upstream build" {
			t.Fatalf("its mail read: got %s %q, want answered with its summary again", row.Activity, row.Reason)
		}
		sc, err := e.sched.readSidecar(e.run.ID)
		if err != nil {
			t.Fatal(err)
		}
		if entry := e.sched.entryFromSidecar(row, sc); entry.midTurn {
			t.Fatalf("recovered from %q as a turn in progress", row.Reason)
		}
	})
	t.Run("its terminal waits for an answer", func(t *testing.T) {
		t.Parallel()
		e := newOwedEnv(t, nil)
		if err := e.sched.ReportAgentState(t.Context(), e.run.ID, agentstatus.Report{State: agentstatus.Idle, Reason: appServerAskingReason}); err != nil {
			t.Fatal(err)
		}
		e.waitStoreStatus(t, e.run.ID, domain.RunNeedsAttention)
		late(t, e)
		e.wantQuiet(t, "a Codex turn waiting for an answer in its terminal")
	})
	t.Run("a member dismissed its wake notice", func(t *testing.T) {
		t.Parallel()
		e := newOwedEnv(t, nil)
		e.park(t)
		late(t, e)
		notice := &store.RoomMessage{WorkspaceID: e.ws.ID, RunID: e.run.ID, ActorID: e.member.ID, Kind: store.RoomMessageSteerRequest,
			Body: "1 unread message", IdempotencyKey: "wake-1", Via: domain.ViaAgentMail, CreatedAt: time.Now().UTC().Add(-30 * time.Minute)}
		if err := e.db.CreateRoomMessage(t.Context(), notice); err != nil {
			t.Fatal(err)
		}
		e.wantQuiet(t, "a wake notice a member holds")
		if _, err := e.db.DecideRoomMessage(t.Context(), notice.ID, store.RoomMessageQueued, store.RoomMessageDenied, string(e.member.ID), time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
		e.parked(time.Hour)
		e.wantQuiet(t, "a wake notice a member dismissed")
		after := e.mail(t, e.peer.ID, "", "after the dismissal", 15*time.Minute)
		e.wantStalled(t, "mail that arrived after the dismissal",
			waitBrokenReasonPrefix+"mail from another session arrived at "+clock(after)+" and started no turn")
	})
}

// A reported success keeps its state and its review when mail to it goes
// unread: a new reason would clear the review.
func TestAFinishedSessionKeepsItsReview(t *testing.T) {
	t.Parallel()
	e := newOwedEnv(t, nil)
	ctx := t.Context()
	if err := e.sched.FinishReported(ctx, e.run.ID, "done", domain.RunCompleted, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	e.park(t)
	waitFor(t, "the finished session", func() bool {
		row, err := e.db.GetRun(ctx, e.run.ID)
		return err == nil && row.Activity == domain.ActivityFinished && row.Review == domain.ReviewReady
	})
	e.parkedFor(time.Hour, 2*time.Hour)
	e.mail(t, e.peer.ID, "", "follow-up", time.Hour)
	if row := e.wantQuiet(t, "a finished session with unread mail"); row.Activity != domain.ActivityFinished || row.Review != domain.ReviewReady {
		t.Fatalf("got %s review %q, want finished and ready for review", row.Activity, row.Review)
	}
}

// While mail is held by design, the wait for a wake starts over: the wake is
// retried when the hold ends, so the session is not stalled the moment it
// does.
func TestAHoldRestartsTheWaitForAWake(t *testing.T) {
	t.Parallel()
	stalledAfterTenMinutes := func(t *testing.T, e *owedEnv, what string) {
		t.Helper()
		e.wantQuiet(t, what+": just released")
		e.parked(9 * time.Minute)
		e.wantQuiet(t, what+": nine minutes later")
		e.parked(11 * time.Minute)
		if row := e.row(t); !row.NeedsAttention(false) {
			t.Fatalf("%s: eleven minutes later: got %s %q, want needs-you", what, row.Activity, row.Reason)
		}
	}
	t.Run("a member controls the subsession", func(t *testing.T) {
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
		stalledAfterTenMinutes(t, e, "control")
	})
	t.Run("a hold that came and went between two sweeps", func(t *testing.T) {
		t.Parallel()
		e := newOwedEnv(t, nil)
		e.park(t)
		e.parkedFor(time.Hour, 2*time.Hour)
		e.mail(t, e.peer.ID, "", "late", time.Hour)
		// The server passes on each change of protection or controller.
		e.sched.MailHoldChanged(e.run.ID)
		stalledAfterTenMinutes(t, e, "an unseen hold")
		// A session already stalled is not cleared by one.
		e.sched.MailHoldChanged(e.run.ID)
		if row := e.row(t); !row.NeedsAttention(false) {
			t.Fatalf("a hold change on a stalled session: got %s %q, want needs-you still", row.Activity, row.Reason)
		}
	})
	t.Run("a member's wake notice was typed", func(t *testing.T) {
		t.Parallel()
		e := newOwedEnv(t, nil)
		e.park(t)
		e.parkedFor(time.Hour, 2*time.Hour)
		e.mail(t, e.peer.ID, "", "late", time.Hour)
		notice := &store.RoomMessage{WorkspaceID: e.ws.ID, RunID: e.run.ID, ActorID: e.member.ID, Kind: store.RoomMessageSteerRequest,
			Body: "1 unread message", IdempotencyKey: "wake-1", Via: domain.ViaAgentMail}
		if err := e.db.CreateRoomMessage(t.Context(), notice); err != nil {
			t.Fatal(err)
		}
		e.wantQuiet(t, "a wake notice a member holds")
		if _, err := e.db.ClaimRoomMessage(t.Context(), notice.ID, time.Now().UTC(), true, string(e.member.ID)); err != nil {
			t.Fatal(err)
		}
		e.parked(time.Hour)
		e.wantQuiet(t, "a wake notice being typed")
		typed := time.Now().UTC()
		if err := e.db.TransitionRoomMessage(t.Context(), notice.ID, store.RoomMessageSent, &typed, nil); err != nil {
			t.Fatal(err)
		}
		e.wantQuiet(t, "a wake notice typed a moment ago")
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
		if err := e.db.SetRunProtected(t.Context(), e.run.ID, false); err != nil {
			t.Fatal(err)
		}
		stalledAfterTenMinutes(t, e, "protection")
	})
	t.Run("the session is paused", func(t *testing.T) {
		t.Parallel()
		e := newOwedEnv(t, nil)
		e.park(t)
		e.parkedFor(time.Hour, 2*time.Hour)
		e.mail(t, e.peer.ID, "", "to a paused session", time.Hour)
		e.sched.mu.Lock()
		entry := e.sched.runs[e.run.ID]
		e.sched.mu.Unlock()
		// A pause and a resume between two sweeps: no sweep saw the hold.
		e.sched.setPaused(entry, true)
		e.sched.setPaused(entry, false)
		stalledAfterTenMinutes(t, e, "a pause")
	})
}

// A quiet turn the stall check parked ends at its idle report, which keeps
// the status: mail that waited out the turn is owed from that report, also
// when the turn reported a wait before it ended.
func TestAQuietTurnsMailIsOwedFromItsRealEnd(t *testing.T) {
	t.Parallel()
	for _, reported := range []bool{false, true} {
		name := "no report"
		if reported {
			name = "a wait reported before the turn ended"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newOwedEnv(t, nil)
			e.mail(t, e.peer.ID, "", "arrived mid-turn", 20*time.Minute)
			if reported {
				if err := e.sched.ReportWaiting(t.Context(), e.run.ID, "wait-ci", protocol.CoordWaitingForCI, "CI on #582", time.Now()); err != nil {
					t.Fatal(err)
				}
			}
			quietFor(t, e.testEnv)
			if row := e.waitStoreStatus(t, e.run.ID, domain.RunNeedsAttention); !strings.HasPrefix(row.Reason, stalledReasonPrefix) {
				t.Fatalf("got %q, want the quiet turn parked", row.Reason)
			}
			e.parked(time.Hour)
			e.wantQuiet(t, "a quiet turn with unread mail")
			sub := e.subscribe(t)
			if err := e.sched.ReportAgentState(t.Context(), e.run.ID, agentstatus.Report{State: agentstatus.Idle, Reason: agentstatus.ReasonIdle}); err != nil {
				t.Fatal(err)
			}
			waitFor(t, "the turn's end", func() bool {
				row, err := e.db.GetRun(t.Context(), e.run.ID)
				return err == nil && !strings.HasPrefix(row.Reason, stalledReasonPrefix)
			})
			// No event on the way there says the session needs anyone.
			for drained := false; !drained; {
				select {
				case ev := <-sub.Events():
					if p, ok := ev.Payload.(events.RunStatusPayload); ok && ev.RunID == e.run.ID && (p.Activity == domain.ActivityNeedsYou || p.Stalled != "") {
						t.Fatalf("the quiet turn's end published %s %q stalled %q", p.Activity, p.Reason, p.Stalled)
					}
				case <-time.After(100 * time.Millisecond):
					drained = true
				}
			}
			e.wantQuiet(t, "the moment the quiet turn ended")
			e.parked(11 * time.Minute)
			if row := e.row(t); !row.NeedsAttention(false) {
				t.Fatalf("eleven minutes after its end: got %s %q, want needs-you", row.Activity, row.Reason)
			}
		})
	}
}

// A Standard Codex turn that waited for an answer in its terminal ends at
// its idle report: mail that arrived meanwhile is owed from then, also for a
// parent that shows its live subsession while it asks.
func TestAnAskingTurnsMailIsOwedFromItsEnd(t *testing.T) {
	t.Parallel()
	for _, parent := range []bool{false, true} {
		name := "alone"
		if parent {
			name = "with a live subsession"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var children *childStore
			e := newOwedEnv(t, func(cfg *Config) {
				children = &childStore{Store: cfg.Store}
				cfg.Store = children
			})
			if parent {
				children.workers.Store(1)
			}
			if err := e.sched.ReportAgentState(t.Context(), e.run.ID, agentstatus.Report{State: agentstatus.Idle, Reason: appServerAskingReason}); err != nil {
				t.Fatal(err)
			}
			e.waitStoreStatus(t, e.run.ID, domain.RunNeedsAttention)
			e.parkedFor(time.Hour, 2*time.Hour)
			e.mail(t, e.peer.ID, "", "while it asked", time.Hour)
			e.wantQuiet(t, "a turn waiting for an answer")
			sub := e.subscribe(t)
			if err := e.sched.ReportAgentState(t.Context(), e.run.ID, agentstatus.Report{State: agentstatus.Idle, Reason: agentstatus.ReasonIdle}); err != nil {
				t.Fatal(err)
			}
			for drained := false; !drained; {
				select {
				case ev := <-sub.Events():
					if p, ok := ev.Payload.(events.RunStatusPayload); ok && ev.RunID == e.run.ID && (p.Activity == domain.ActivityNeedsYou || p.Stalled != "") {
						t.Fatalf("the asking turn's end published %s %q stalled %q", p.Activity, p.Reason, p.Stalled)
					}
				case <-time.After(200 * time.Millisecond):
					drained = true
				}
			}
			e.wantQuiet(t, "the moment the asking turn ended")
			e.parked(11 * time.Minute)
			if row := e.row(t); !row.NeedsAttention(false) {
				t.Fatalf("eleven minutes after its end: got %s %q, want needs-you", row.Activity, row.Reason)
			}
		})
	}
}

// A stall ends when its mail is read with no turn: the session shows what it
// showed before. Reading the oldest of two leaves the reason as it was.
func TestAStallEndsWhenItsMailIsRead(t *testing.T) {
	t.Parallel()
	e := newOwedEnv(t, nil)
	e.park(t)
	before := e.row(t)
	e.parkedFor(time.Hour, 2*time.Hour)
	e.mail(t, e.peer.ID, "", "oldest", time.Hour)
	e.mail(t, e.peer.ID, "", "newer", 30*time.Minute)
	stalled := e.row(t)
	if !stalled.NeedsAttention(false) {
		t.Fatalf("got %s %q, want needs-you", stalled.Activity, stalled.Reason)
	}
	_, token, _, err := e.db.DeliverRunMessages(t.Context(), e.run.ID, "", 1)
	if err != nil {
		t.Fatal(err)
	}
	if row := e.row(t); row.Reason != stalled.Reason || row.StatusSeq != stalled.StatusSeq {
		t.Fatalf("the oldest read: %q seq %d, want %q seq %d still", row.Reason, row.StatusSeq, stalled.Reason, stalled.StatusSeq)
	}
	if _, _, _, err := e.db.DeliverRunMessages(t.Context(), e.run.ID, token, 10); err != nil {
		t.Fatal(err)
	}
	if row := e.wantQuiet(t, "its mail read"); row.Activity != before.Activity || row.Reason != before.Reason {
		t.Fatalf("after the read: %s %q, want %s %q again", row.Activity, row.Reason, before.Activity, before.Reason)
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
	e.parked(11 * time.Minute)
	if row := e.row(t); !row.NeedsAttention(false) || !strings.Contains(row.Reason, "mail from subsession "+string(child.ID)) {
		t.Fatalf("eleven minutes after the turn ended: got %s %q, want needs-you naming the subsession", row.Activity, row.Reason)
	}
	if _, _, _, err := e.db.DeliverRunMessages(t.Context(), e.run.ID, "", 10); err != nil {
		t.Fatal(err)
	}
	e.wantQuiet(t, "the report read")
}

// A server restart keeps a stall: the same reason and status sequence
// through the first sweep, so nothing is announced again; the session then
// returns to what the stall replaced, and its next turn clears it.
func TestARestartKeepsAStall(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		park func(t *testing.T, e *owedEnv)
	}{
		{"a turn that ended", func(t *testing.T, e *owedEnv) { e.park(t) }},
		{"a cancelled turn", func(t *testing.T, e *owedEnv) {
			if err := e.sched.ReportAgentState(t.Context(), e.run.ID, agentstatus.Report{State: agentstatus.Idle, Reason: "turn cancelled"}); err != nil {
				t.Fatal(err)
			}
			e.waitStoreStatus(t, e.run.ID, domain.RunNeedsAttention)
		}},
		{"a reported CI wait", func(t *testing.T, e *owedEnv) {
			if err := e.sched.ReportWaiting(t.Context(), e.run.ID, "wait-ci", protocol.CoordWaitingForCI, "CI on #582", time.Now()); err != nil {
				t.Fatal(err)
			}
			e.park(t)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newOwedEnv(t, nil)
			ctx := t.Context()
			tc.park(t, e)
			under := e.row(t)
			e.parkedFor(time.Hour, 2*time.Hour)
			e.sched.mu.Lock()
			err := e.sched.writeSidecar(e.sched.runs[e.run.ID].sidecar())
			e.sched.mu.Unlock()
			if err != nil {
				t.Fatal(err)
			}
			e.mail(t, e.peer.ID, "", "late", time.Hour)
			before := e.row(t)
			if !before.NeedsAttention(false) {
				t.Fatalf("got %s %q, want needs-you", before.Activity, before.Reason)
			}
			next := e.restarted(t)
			for range 2 {
				next.refreshActivities(ctx)
				next.finishOverdueReports()
			}
			after, err := e.db.GetRun(ctx, e.run.ID)
			if err != nil {
				t.Fatal(err)
			}
			if after.Activity != before.Activity || after.Reason != before.Reason || after.StatusSeq != before.StatusSeq {
				t.Fatalf("after the restart: %s %q seq %d, want %s %q seq %d", after.Activity, after.Reason, after.StatusSeq, before.Activity, before.Reason, before.StatusSeq)
			}
			if got := next.Stalled(e.run.ID, after.Activity); got != domain.StallOwedWake {
				t.Fatalf("after the restart: stalled %q", got)
			}
			if _, _, _, err := e.db.DeliverRunMessages(ctx, e.run.ID, "", 10); err != nil {
				t.Fatal(err)
			}
			next.refreshActivities(ctx)
			if row, err := e.db.GetRun(ctx, e.run.ID); err != nil || row.Activity != under.Activity || row.Reason != under.Reason {
				t.Fatalf("its mail read after the restart: %+v %v, want %s %q again", row, err, under.Activity, under.Reason)
			}
		})
	}
}

// A restart does not start the ten minutes over: the wait for a wake runs
// from when the session last changed state, which the row keeps.
func TestARestartDoesNotHideAStall(t *testing.T) {
	t.Parallel()
	e := newOwedEnv(t, nil)
	ctx := t.Context()
	e.park(t)
	parked, err := e.db.GetRun(ctx, e.run.ID)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	restarted := time.Now().UTC()
	next := e.restarted(t)
	next.mu.Lock()
	since := next.runs[e.run.ID].parkedSince
	next.mu.Unlock()
	if !since.Equal(*parked.StatusChangedAt) || !since.Before(restarted) {
		t.Fatalf("after a restart the wait runs from %v, want the row's %v, before the restart at %v", since, parked.StatusChangedAt, restarted)
	}
}

// Past the threshold at a restart, the new process still gets
// restartWakeGrace to try the wake again before the session is stalled; a
// session already stalled stays so.
func TestARestartGivesItsOwnWakeAChance(t *testing.T) {
	t.Parallel()
	e := newOwedEnv(t, nil)
	e.park(t)
	row, err := e.db.GetRun(t.Context(), e.run.ID)
	if err != nil {
		t.Fatal(err)
	}
	sc, err := e.sched.readSidecar(e.run.ID)
	if err != nil {
		t.Fatal(err)
	}
	long := time.Now().UTC().Add(-time.Hour)
	row.StatusChangedAt = &long
	entry := e.sched.entryFromSidecar(row, sc)
	if left := owedWakeAfter - time.Since(entry.parkedSince); left > restartWakeGrace || left < restartWakeGrace-time.Minute {
		t.Fatalf("parked an hour before a restart, the wake is owed in %v, want about %v", left, restartWakeGrace)
	}
	row.Reason = waitBrokenReasonPrefix + "mail from run-x arrived at 2026-11-29 03:12 UTC and started no turn"
	sc.Stalled, sc.StalledOver, sc.StalledReason = domain.StallOwedWake, "", "wait broken: an older reason"
	if entry = e.sched.entryFromSidecar(row, sc); entry.stalled != "" || entry.owedWake != "" || entry.parkedSince.IsZero() {
		t.Fatalf("a marker written for another reason: stalled %q owed %q parked since %v; want it ignored", entry.stalled, entry.owedWake, entry.parkedSince)
	}
	sc.StalledReason = row.Reason
	entry = e.sched.entryFromSidecar(row, sc)
	if !entry.parkedSince.IsZero() || entry.owedWake == "" || entry.stalled != domain.StallOwedWake || entry.stalledOver != "" {
		t.Fatalf("a stalled session after a restart: parked since %v, owed %q, over %q; want its stall kept", entry.parkedSince, entry.owedWake, entry.stalledOver)
	}
}
