package scheduler

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/collab"
	"github.com/3xDevOps/cloudfield/internal/control"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// A turn that ends between the protection's store write and its sweep of
// the session's queue hands the agent nothing: the message reads cancelled
// when Protect returns.
func TestATurnEndingDuringProtectLeavesNoMessageQueued(t *testing.T) {
	t.Parallel()
	const body = "behind the ending turn"
	e, _, run := workingACP(t)
	room, send, sub := protectedRoom(t, e, run, func(cfg *collab.Config) {
		cfg.LetGo = func(id domain.RunID) {
			endTheTurn(t, e, id)
			e.sched.LetGoMessages(id)
		}
	})
	id := queuedSend(t, send, body)
	protect(t, e, room, run.ID)
	toldTheSender(t, e, sub, id, store.RoomMessageCancelled)
	if n := sentTimes(t, e, run.ID, body); n != 0 {
		t.Fatalf("the agent got the cancelled message %d times", n)
	}
}

// hookedRoomStore is the store a room writes through, calling transition
// before a message is recorded as sent.
type hookedRoomStore struct {
	*store.DB
	transition func(id string)
}

func (s hookedRoomStore) TransitionRoomMessage(ctx context.Context, id string, state store.RoomMessageState, at *time.Time, failure *store.RoomMessageFailure) error {
	if state == store.RoomMessageSent {
		s.transition(id)
	}
	return s.DB.TransitionRoomMessage(ctx, id, state, at, failure)
}

// The member in control sends a message that waits behind the turn while
// the session is protected: the protection comes before the message is
// recorded only once the delivery's admission is over, so the message reads
// cancelled when Protect returns, and the agent never gets it.
func TestAMessageSentDuringProtectIsCancelledOrTaken(t *testing.T) {
	t.Parallel()
	const body = "sent as it is protected"
	e, _, run := workingACP(t)
	var (
		ctl       *control.Service
		room      *collab.Service
		once      sync.Once
		protected = make(chan error, 1)
	)
	protectNow := func() { protected <- room.Protect(context.Background(), run.ID, e.member.ID) }
	room, send, sub := protectedRoom(t, e, run, func(cfg *collab.Config) {
		ctl = cfg.Control
		cfg.Store = hookedRoomStore{DB: e.db, transition: func(string) {
			once.Do(func() {
				// Outside the delivery's admission, protect before the
				// record; inside it, protect as soon as it ends.
				if ctl.TryAdmit(string(run.ID), func() error { return nil }) == nil {
					protectNow()
					return
				}
				go protectNow()
			})
		}}
	})
	r, err := send(body, false)
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	select {
	case err := <-protected:
		if err != nil {
			t.Fatalf("Protect: %v", err)
		}
	case <-time.After(waitTimeout):
		t.Fatal("the message was never recorded as sent")
	}
	toldTheSender(t, e, sub, r.Message.ID, store.RoomMessageCancelled)
	endTheTurn(t, e, run.ID)
	if n := sentTimes(t, e, run.ID, body); n != 0 {
		t.Fatalf("the agent got the cancelled message %d times", n)
	}
}

// A message held for a terminal session's agent, which the resume took out
// of the hold to type, is typed only if it still waits when it is typed: a
// protection after it left the hold cancels it and nothing is typed.
func TestAHeldMessageIsTypedOnlyIfStillWaiting(t *testing.T) {
	t.Parallel()
	const body = "held for the agent"
	e := newTerminalEnv(t)
	runID := e.launchTerminal(t, "omp", true)
	e.agentExits(t, runID, "0")
	e.sleepRun(t, runID)
	run, err := e.db.GetRun(t.Context(), runID)
	if err != nil {
		t.Fatal(err)
	}
	room, send, sub := protectedRoom(t, e.testEnv, run)
	id := queuedSend(t, send, body)
	var once sync.Once
	e.sched.UseHoldChanged(func(r domain.RunID, messages []string) error {
		if slices.Contains(messages, id) {
			// The resume took the message out of the hold and has not
			// typed it yet.
			once.Do(func() {
				protect(t, e.testEnv, room, r)
				toldTheSender(t, e.testEnv, sub, id, store.RoomMessageCancelled)
			})
		}
		return room.HoldChanged(r, messages)
	})
	if err := e.sched.Resume(t.Context(), runID, e.member.ID); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	waitFor(t, "the hold handed on", func() bool {
		e.sched.parkedMu.Lock()
		defer e.sched.parkedMu.Unlock()
		return e.sched.parked[runID] == nil
	})
	if got := e.typed(runID); slices.Contains(got, body) {
		t.Fatalf("typed %q into the protected session", got)
	}
	stillCancelled(t, e.testEnv, id)
}

// takeHookStore is the store the scheduler takes messages through, calling
// took after each message it takes.
type takeHookStore struct {
	store.Store
	took func()
}

func (s takeHookStore) TakeRoomMessage(ctx context.Context, id string) (bool, error) {
	taken, err := s.Store.TakeRoomMessage(ctx, id)
	if taken {
		s.took()
	}
	return taken, err
}

// A held message is taken and typed inside the session's control
// admission: a protection that comes once it is taken waits for the line,
// and the message reads sent.
func TestAHeldMessageIsTakenAndTypedBeforeProtectRuns(t *testing.T) {
	t.Parallel()
	const body = "typed as it is protected"
	var (
		once       sync.Once
		midway     bool
		runID      domain.RunID
		protectNow func()
		protected  = make(chan error, 1)
	)
	// The room and the scheduler share one control service, as in the server.
	ctl := control.New(control.Config{})
	e := newTerminalEnv(t, func(cfg *Config) {
		cfg.Control = ctl
		cfg.Store = takeHookStore{Store: cfg.Store, took: func() {
			once.Do(func() {
				if ctl.TryAdmit(string(runID), func() error { return nil }) == nil {
					midway = true
					protectNow()
					return
				}
				go protectNow()
			})
		}}
	})
	runID = e.launchTerminal(t, "omp", true)
	e.agentExits(t, runID, "0")
	e.sleepRun(t, runID)
	run, err := e.db.GetRun(t.Context(), runID)
	if err != nil {
		t.Fatal(err)
	}
	room, send, _ := protectedRoom(t, e.testEnv, run, func(cfg *collab.Config) { cfg.Control = ctl })
	protectNow = func() { protected <- room.Protect(context.Background(), runID, e.member.ID) }
	id := queuedSend(t, send, body)
	if err := e.sched.Resume(t.Context(), runID, e.member.ID); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	select {
	case err := <-protected:
		if err != nil {
			t.Fatalf("Protect: %v", err)
		}
	case <-time.After(waitTimeout):
		t.Fatal("the held message was never taken")
	}
	if midway {
		t.Fatal("the session was protected between taking the message and typing it")
	}
	if got := e.typed(runID); !slices.Contains(got, body) {
		t.Fatalf("typed %q, want the taken message", got)
	}
	if m, err := e.db.GetRoomMessage(t.Context(), id); err != nil || m.State != store.RoomMessageSent || m.AgentDelivery != store.AgentDelivered {
		t.Fatalf("the typed message is %+v, %v; want it sent and taken", m, err)
	}
}

// A release stops the agent with the session's held messages out of the
// hold, and puts them back after. A protection and an unprotect while they
// are out of it still leave them cancelled, and the next agent gets none.
func TestAMessageHeldAcrossAReleaseStaysCancelledAfterUnprotect(t *testing.T) {
	t.Parallel()
	const body = "held across the release"
	e, run := awaySession(t)
	room, send, sub := protectedRoom(t, e, run)
	id := queuedSend(t, send, body)
	e.sched.keepingHeld(run.ID, func() {
		protect(t, e, room, run.ID)
		toldTheSender(t, e, sub, id, store.RoomMessageCancelled)
		unprotect(t, e, run.ID)
	})
	if err := e.sched.WakeRun(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatalf("WakeRun: %v", err)
	}
	waitFor(t, "the hold handed on", func() bool {
		e.sched.parkedMu.Lock()
		defer e.sched.parkedMu.Unlock()
		return e.sched.parked[run.ID] == nil
	})
	if n := sentTimes(t, e, run.ID, body); n != 0 {
		t.Fatalf("the agent got the cancelled message %d times", n)
	}
	stillCancelled(t, e, id)
}
