package store

import (
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// holds are the writes that hold a member's wakes, each with the cause it
// is refused for.
func (f *wakeFixture) holds() map[string]func() {
	w := GrantWriter{By: f.member.ID, Via: "cli"}
	return map[string]func(){
		WakeHeldPaused: func() {
			if _, err := f.db.PauseDelegates(f.ctx, f.member.ID, w); err != nil {
				f.t.Fatal(err)
			}
		},
		WakeHeldOff: func() {
			if err := f.db.PutAssistantSettings(f.ctx, f.member.ID, AssistantSettings{Off: true}); err != nil {
				f.t.Fatal(err)
			}
		},
		WakeHeldHold: func() {
			if err := f.db.HoldWakes(f.ctx, WakeHold{Member: f.member.ID, Reason: WakeHoldSignedOut, Agent: "claude", Error: "no sign-in",
				Since: wakeT0}); err != nil {
				f.t.Fatal(err)
			}
		},
		WakeHeldRevoked: func() { f.revokeElsewhere("other") },
	}
}

// revokeElsewhere grants and revokes f's member in a new workspace the
// batch does not name.
func (f *wakeFixture) revokeElsewhere(name string) {
	f.t.Helper()
	other := &domain.Workspace{Name: name}
	if err := f.db.CreateWorkspace(f.ctx, other); err != nil {
		f.t.Fatal(err)
	}
	w := GrantWriter{By: f.member.ID, Via: "cli"}
	if _, err := f.db.SetGrant(f.ctx, GrantChange{Member: f.member.ID, Workspace: other.ID, Capabilities: []GrantCapability{CapActMessage},
		Writer: w}); err != nil {
		f.t.Fatal(err)
	}
	if _, err := f.db.RevokeGrant(f.ctx, f.member.ID, other.ID, w); err != nil {
		f.t.Fatal(err)
	}
}

func TestAWakeDoesNotStartOrSendOnceItsMemberHoldsIt(t *testing.T) {
	t.Parallel()
	at := wakeT0.Add(time.Hour)
	for _, cause := range []string{WakeHeldPaused, WakeHeldOff, WakeHeldHold, WakeHeldRevoked} {
		t.Run("start/"+cause, func(t *testing.T) {
			t.Parallel()
			f := newWakeStoreFixture(t)
			e := f.event(f.run, f.run.ID, "own")
			f.closed()
			if _, err := f.db.ClaimWake(f.ctx, e.BatchID, at); err != nil {
				t.Fatal(err)
			}
			f.holds()[cause]()
			var held *WakeHeldError
			if _, err := f.db.StartWake(f.ctx, e.BatchID, at, 100); !errors.As(err, &held) || held.Cause != cause {
				t.Fatalf("StartWake = %v; want held for %s", err, cause)
			}
			if w := f.wake(e.BatchID); w.State != WakeClaimed || w.StartedAt != nil {
				t.Fatalf("wake = %s; want claimed, not started", w.State)
			}
			if use, err := f.db.BudgetUse(f.ctx, f.member.ID, at); err != nil || use.Wakes != 0 {
				t.Fatalf("use = %+v, %v; want nothing charged", use, err)
			}
		})
		t.Run("send/"+cause, func(t *testing.T) {
			t.Parallel()
			f := newWakeStoreFixture(t)
			e := f.event(f.run, f.run.ID, "own")
			f.closed()
			batch := f.started(e)
			f.holds()[cause]()
			var held *WakeHeldError
			if err := f.db.MarkWakeSent(f.ctx, batch, 1, at, 1, WakePush{}); !errors.As(err, &held) || held.Cause != cause {
				t.Fatalf("MarkWakeSent = %v; want held for %s", err, cause)
			}
			if cause == WakeHeldRevoked && held.Workspace != "other" {
				t.Fatalf("held = %+v; want the revoked workspace named", held)
			}
			if w := f.wake(batch); w.State != WakeStarting || w.SentAt != nil {
				t.Fatalf("wake = %s; want starting, not sent", w.State)
			}
		})
	}
}

func TestARevokeAfterTheClaimHoldsTheWakeWhateverIsDeleted(t *testing.T) {
	t.Parallel()
	at := wakeT0.Add(time.Hour)
	for _, c := range []struct {
		name          string
		sent, revoked bool
	}{{"start", false, false}, {"send", true, false}, {"start, the revoked workspace deleted", false, true}} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := newWakeStoreFixture(t)
			w := GrantWriter{By: f.member.ID, Via: "cli"}
			grant := func(name string) *domain.Workspace {
				ws := &domain.Workspace{Name: name}
				if err := f.db.CreateWorkspace(f.ctx, ws); err != nil {
					t.Fatal(err)
				}
				if _, err := f.db.SetGrant(f.ctx, GrantChange{Member: f.member.ID, Workspace: ws.ID, Capabilities: []GrantCapability{CapActMessage},
					Writer: w}); err != nil {
					t.Fatal(err)
				}
				return ws
			}
			b, newest := grant("b"), grant("c")
			e := f.event(f.run, f.run.ID, "own")
			f.closed()
			batch := e.BatchID
			if c.sent {
				f.started(e)
			} else if _, err := f.db.ClaimWake(f.ctx, batch, at); err != nil {
				t.Fatal(err)
			}
			steps := []func() error{
				func() error { return f.db.DeleteWorkspace(f.ctx, newest.ID) },
				func() error { _, err := f.db.RevokeGrant(f.ctx, f.member.ID, b.ID, w); return err },
			}
			if c.revoked {
				steps = []func() error{steps[1], func() error { return f.db.DeleteWorkspace(f.ctx, b.ID) }}
			}
			for _, step := range steps {
				if err := step(); err != nil {
					t.Fatal(err)
				}
			}
			var err error
			if c.sent {
				err = f.db.MarkWakeSent(f.ctx, batch, 1, at, 1, WakePush{})
			} else {
				_, err = f.db.StartWake(f.ctx, batch, at, 100)
			}
			var held *WakeHeldError
			if !errors.As(err, &held) || held.Cause != WakeHeldRevoked || held.Workspace != "b" {
				t.Fatalf("err = %v; want held for the revoke in b", err)
			}
		})
	}
}

func TestARevokeBeforeTheClaimDoesNotHoldTheWake(t *testing.T) {
	t.Parallel()
	f := newWakeStoreFixture(t)
	f.revokeElsewhere("earlier")
	e := f.event(f.run, f.run.ID, "own")
	f.closed()
	batch := f.started(e)
	if err := f.db.MarkWakeSent(f.ctx, batch, 1, wakeT0.Add(time.Hour), 1, WakePush{}); err != nil {
		t.Fatalf("MarkWakeSent = %v; want sent", err)
	}
}

func TestAnEndedUsageLimitHoldDoesNotHoldTheWake(t *testing.T) {
	t.Parallel()
	f := newWakeStoreFixture(t)
	until := wakeT0.Add(30 * time.Minute)
	if err := f.db.HoldWakes(f.ctx, WakeHold{Member: f.member.ID, Reason: WakeHoldUsageLimit, Agent: "claude", Error: "limit", Since: wakeT0,
		Until: &until}); err != nil {
		t.Fatal(err)
	}
	e := f.event(f.run, f.run.ID, "own")
	f.closed()
	batch := f.started(e)
	if err := f.db.MarkWakeSent(f.ctx, batch, 1, wakeT0.Add(time.Hour), 1, WakePush{}); err != nil {
		t.Fatalf("MarkWakeSent = %v; want sent", err)
	}
}

func TestCancelEndsAClaimedWakeAndStopsALiveOne(t *testing.T) {
	t.Parallel()
	f := newWakeStoreFixture(t)
	other := mustCreateRun(t, f.db, f.ws.ID, f.member.ID, domain.RunRunning)
	a, b := f.event(f.run, f.run.ID, "own"), f.event(other, other.ID, "own")
	f.closed()
	at := wakeT0.Add(time.Hour)
	live := f.started(a)
	if _, err := f.db.ClaimWake(f.ctx, b.BatchID, at); err != nil {
		t.Fatal(err)
	}
	stopped, err := f.db.CancelMemberWakes(f.ctx, f.member.ID, "you paused your Assistant", at)
	if err != nil || len(stopped) != 1 || stopped[0] != live {
		t.Fatalf("CancelMemberWakes = %v, %v; want the live wake stopped", stopped, err)
	}
	if w := f.wake(b.BatchID); w.State != WakeCancelled || w.EndReason != "you paused your Assistant" {
		t.Fatalf("claimed wake = %s %q; want cancelled", w.State, w.EndReason)
	}
	if state, _, _ := f.state(b); state != MemberEventInbox {
		t.Fatalf("its event = %s; want the inbox", state)
	}
	w := f.wake(live)
	if w.State != WakeStarting || w.StopState != WakeCancelled || w.StopReason != "you paused your Assistant" {
		t.Fatalf("live wake = %s, stop %s %q; want still starting with the cancel recorded", w.State, w.StopState, w.StopReason)
	}
	if err = f.db.MarkWakeSent(f.ctx, live, 1, at, 1, WakePush{}); !errors.Is(err, ErrConflict) {
		t.Fatalf("MarkWakeSent after the cancel = %v; want ErrConflict", err)
	}
}

func TestTheBreakerStopsTheWakeInTheCallThatTripsIt(t *testing.T) {
	t.Parallel()
	f := newWakeStoreFixture(t)
	e := f.event(f.run, f.run.ID, "own")
	f.closed()
	batch := f.started(e)
	if err := f.db.MarkWakeSent(f.ctx, batch, 1, wakeT0.Add(time.Hour), 1, WakePush{}); err != nil {
		t.Fatal(err)
	}
	park := WakeTry{Method: "run.inject", Outcome: WakeCallParked}
	for i := range MaxWakeInRow {
		got, err := f.db.NoteWakeCall(f.ctx, batch, park, "")
		if err != nil || (got.Stopped != "") != (i == MaxWakeInRow-1) {
			t.Fatalf("call %d = %+v, %v; want stopped at the third", i, got, err)
		}
	}
	if _, err := f.db.NoteWakeCall(f.ctx, batch, park, ""); !errors.Is(err, ErrConflict) {
		t.Fatalf("a call after the stop = %v; want ErrConflict", err)
	}
	if w := f.wake(batch); w.StopState != WakeStopped || w.StopReason != "stopped after 3 steps in a row needed you" || w.Stopped != 3 {
		t.Fatalf("wake = stop %s %q after %d; want stopped at the third", w.StopState, w.StopReason, w.Stopped)
	}
}

func TestACallOfAnUnknownOutcomeCountsAsRefused(t *testing.T) {
	t.Parallel()
	f := newWakeStoreFixture(t)
	e := f.event(f.run, f.run.ID, "own")
	f.closed()
	batch := f.started(e)
	if err := f.db.MarkWakeSent(f.ctx, batch, 1, wakeT0.Add(time.Hour), 1, WakePush{}); err != nil {
		t.Fatal(err)
	}
	for _, o := range []string{WakeCallParked, WakeCallParked, ""} {
		if _, err := f.db.NoteWakeCall(f.ctx, batch, WakeTry{Method: "run.inject", Outcome: o}, ""); err != nil {
			t.Fatal(err)
		}
	}
	if w := f.wake(batch); w.InRow != 3 || w.StopState != WakeStopped {
		t.Fatalf("wake = %d in a row, stop %q; want the unknown outcome to trip the breaker", w.InRow, w.StopState)
	}
}

func TestAWakesPushesWaitForItsEndEachTopicApart(t *testing.T) {
	t.Parallel()
	f := newWakeStoreFixture(t)
	e := f.event(f.run, f.run.ID, "own")
	f.closed()
	batch := f.started(e)
	at := wakeT0.Add(time.Hour)
	if err := f.db.MarkWakeSent(f.ctx, batch, 1, at, 1, WakePush{Topic: WakeNoticeBudgetWarn, Used: 80}); err != nil {
		t.Fatal(err)
	}
	if pending, err := f.db.PendingWakePushes(f.ctx); err != nil || len(pending) != 0 {
		t.Fatalf("pending during the turn = %+v, %v; want none", pending, err)
	}
	if _, err := f.db.EndWake(f.ctx, batch, at, WakeEnd{State: WakeFailed, Ended: "usage_limit", Unhandled: MemberEventInbox,
		Notice: WakeNoticeUsageLimit}); err != nil {
		t.Fatal(err)
	}
	pending, err := f.db.PendingWakePushes(f.ctx)
	if err != nil || len(pending) != 2 || pending[0].Topic != WakeNoticeBudgetWarn || pending[0].Used != 80 ||
		pending[1].Topic != WakeNoticeUsageLimit || pending[1].BatchID != batch {
		t.Fatalf("pending = %+v, %v; want the warning with its count, then the usage limit", pending, err)
	}
	if err = f.db.MarkWakePushed(f.ctx, batch, WakeNoticeBudgetWarn, at); err != nil {
		t.Fatal(err)
	}
	if pending, err = f.db.PendingWakePushes(f.ctx); err != nil || len(pending) != 1 || pending[0].Topic != WakeNoticeUsageLimit {
		t.Fatalf("pending after the warning = %+v, %v; want the usage limit still", pending, err)
	}
}

func TestAForgottenNoteCanBeNotedAgain(t *testing.T) {
	t.Parallel()
	f := newWakeStoreFixture(t)
	at := wakeT0.Add(time.Hour)
	for i, want := range []bool{true, false} {
		if first, err := f.db.NoteOnce(f.ctx, f.member.ID, WakeNoticeStartFailed, at); err != nil || first != want {
			t.Fatalf("note %d = %v, %v; want %v", i, first, err, want)
		}
	}
	if err := f.db.ForgetNote(f.ctx, f.member.ID, WakeNoticeStartFailed, at); err != nil {
		t.Fatal(err)
	}
	if first, err := f.db.NoteOnce(f.ctx, f.member.ID, WakeNoticeStartFailed, at.Add(time.Minute)); err != nil || !first {
		t.Fatalf("note after forgetting = %v, %v; want noted", first, err)
	}
}

func TestAFailedSendKeepsItsCauseInWordsForAPerson(t *testing.T) {
	t.Parallel()
	f := newWakeStoreFixture(t)
	e := f.event(f.run, f.run.ID, "own")
	f.closed()
	batch := f.started(e)
	if _, err := f.db.db.ExecContext(f.ctx, `DROP TABLE assistant_wake_revokes`); err != nil {
		t.Fatal(err)
	}
	err := f.db.MarkWakeSent(f.ctx, batch, 1, wakeT0.Add(time.Hour), 1, WakePush{})
	if err == nil || !strings.Contains(err.Error(), "no such table") || regexp.MustCompile(`\bwakes?\b`).MatchString(err.Error()) {
		t.Fatalf("err = %v; want the database's error, in words without wake", err)
	}
}
