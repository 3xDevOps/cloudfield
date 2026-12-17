package scheduler

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/codexapp"
	"github.com/3xDevOps/cloudfield/internal/codexapp/codexmock"
	"github.com/3xDevOps/cloudfield/internal/collab"
	"github.com/3xDevOps/cloudfield/internal/control"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/store/storetest"
)

// codexRoom is the room of server process s, following what s holds, and
// its post of body, which s holds.
func codexRoom(t *testing.T, e *testEnv, s *Scheduler, run domain.RunID) (*collab.Service, func(body string) string) {
	t.Helper()
	ctl := control.New(control.Config{})
	room, err := collab.New(collab.Config{
		Store: e.db, Runs: storetest.Unscoped{DB: e.db}, Workspaces: e.db, Bus: e.bus, Control: ctl,
		Inject: s.Inject, Awaiting: s.Awaiting, TakeBackHeld: s.TakeBackHeld,
		Ready: s.RecoveryReady(), Reattached: s.Reattached, WorkerInterval: 5 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	s.UseHoldChanged(room.HoldChanged)
	if err = room.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = room.Close() })
	lease, _, err := ctl.Acquire(string(run), string(e.member.ID), "session", false)
	if err != nil {
		t.Fatal(err)
	}
	return room, func(body string) string {
		t.Helper()
		result, err := room.Post(t.Context(), collab.MessageInput{
			WorkspaceID: e.ws.ID, RunID: run, ActorID: e.member.ID, Kind: store.RoomMessageSteerRequest,
			Body: body, IdempotencyKey: body, ControllerSessionID: lease.SessionID, ControllerGeneration: lease.Generation,
		})
		if err != nil || result.Outcome != acphost.OutcomeQueued {
			t.Fatalf("post %q = %+v, %v; want it held", body, result, err)
		}
		return result.Message.ID
	}
}

// heldThroughAServerRestart holds texts for a Standard Codex session whose
// agent exited, starts the agent again with every bridge failing to start
// until release, and restarts the server once restartAt passes, counted
// from the agent's start. It returns the new server process, its room, each
// text's room message and the agent's start.
func heldThroughAServerRestart(t *testing.T, restartAt time.Duration, texts ...string) (*testEnv, *Scheduler, *collab.Service, domain.RunID, map[string]string, *codexmock.Server, func(), time.Time) {
	t.Helper()
	e, rt, coord := newCodexEnv(t)
	sup := &fakeSupervisor{coord: coord}
	e.rt.execHandler = sup.exec
	run, _ := e.launchOn(t, "codex")
	sup.run = run.ID
	srv, _ := rt.bridge(t, 1)
	dialed(t, srv, 1)
	srv.StartThread("thread-1", false, "")
	srv.SetStatus("thread-1", "idle")
	waitFor(t, "the recorded session", func() bool {
		r, err := e.db.GetRun(t.Context(), run.ID)
		return err == nil && r.HarnessSessionID == "thread-1"
	})
	sup.setState("exited 0\n")
	if err := e.sched.TerminalChanged(t.Context(), run.ID); err != nil {
		t.Fatal(err)
	}
	e.waitNotRunning(t, e.sched, run.ID, "the agent exited with code 0")
	room, post := codexRoom(t, e, e.sched, run.ID)
	ids := map[string]string{}
	for _, text := range texts {
		ids[text] = post(text)
	}
	rt.mu.Lock()
	rt.startErr = errors.New("codexRuntime: the bridge is not up yet")
	rt.mu.Unlock()
	if err := e.sched.Resume(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	waitFor(t, "the held messages to wait for the sandbox", func() bool { return e.sched.Awaiting(run.ID, ids[texts[0]]) == store.CauseSandbox })
	entry := e.entryOf(run.ID)
	e.sched.mu.Lock()
	started := entry.agentStartedAt
	e.sched.mu.Unlock()
	time.Sleep(time.Until(started.Add(restartAt)))

	if err := e.sched.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := room.Close(); err != nil {
		t.Fatalf("close the room: %v", err)
	}
	cfg := e.cfg
	cfg.PTY = newFakePTY()
	s2, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s2.Close() })
	startScheduler(t, s2)
	room2, _ := codexRoom(t, e, s2, run.ID)
	return e, s2, room2, run.ID, ids, srv, func() {
		rt.mu.Lock()
		rt.startErr = nil
		rt.mu.Unlock()
	}, started
}

// A server restart while held messages wait for Codex's connection leaves
// them waiting for the sandbox, and each can still be taken back. Once the
// connection comes up within the wait that began at the agent's start, the
// rest are sent once each, in order, and nothing is typed.
func TestARestartLeavesHeldCodexMessagesWaitingInOrder(t *testing.T) {
	t.Parallel()
	e, s2, room, run, ids, srv, release, _ := heldThroughAServerRestart(t, 0, "first", "taken back", "second")
	held := func() {
		t.Helper()
		for _, text := range []string{"first", "taken back", "second"} {
			if m, err := e.db.GetRoomMessage(t.Context(), ids[text]); err != nil || m.State != store.RoomMessageSent || m.AgentDelivery != store.AgentQueued || m.Cause != store.CauseSandbox {
				t.Fatalf("after the restart %q is %+v, %v; want it sent, held for the sandbox", text, m, err)
			}
		}
	}
	held()
	waitFor(t, "the new server to hold the messages again", func() bool {
		return s2.Awaiting(run, ids["second"]) == store.CauseSandbox
	})
	held()
	if _, err := room.TakeBack(t.Context(), e.ws.ID, run, ids["taken back"], e.member.ID); err != nil {
		t.Fatalf("take back after the restart: %v", err)
	}
	release()
	for _, text := range []string{"first", "second"} {
		waitCause(t, e, ids[text], "", store.AgentDelivered)
	}
	if got := promptTexts(t, append(srv.Requests("turn/start"), srv.Requests("turn/steer")...)); !slices.Equal(got, []string{"first", "second"}) {
		t.Fatalf("turns and steers = %q, want the held messages once each, in order", got)
	}
	if typed := e.pty.injected(); len(typed) != 0 {
		t.Fatalf("terminal injects = %+v, want nothing typed", typed)
	}
}

// A restart does not start the wait for Codex's connection again: a held
// message the connection never takes reads not sent once the wait from the
// agent's start ends.
func TestARestartKeepsTheEndOfAHeldCodexMessagesWait(t *testing.T) {
	wait := heldCodexWait
	heldCodexWait = 4 * time.Second
	t.Cleanup(func() { heldCodexWait = wait })
	e, _, _, _, ids, srv, _, started := heldThroughAServerRestart(t, 2*time.Second, "waiting")
	end := started.Add(heldCodexWait)
	var m *store.RoomMessage
	for {
		var err error
		if m, err = e.db.GetRoomMessage(t.Context(), ids["waiting"]); err != nil {
			t.Fatal(err)
		}
		if m.State != store.RoomMessageSent {
			if early := time.Until(end); early > 500*time.Millisecond {
				t.Fatalf("the message is %s %.1fs before its wait ended; want it held until then", m.State, early.Seconds())
			}
			break
		}
		if time.Now().After(end.Add(1500 * time.Millisecond)) {
			t.Fatalf("%.1fs after the wait ended the message is %+v; want it settled with the wait", time.Since(end).Seconds(), m)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if m.State != store.RoomMessageNotSent || m.Failure == nil || !strings.HasPrefix(m.Failure.Message, codexapp.ErrNoConversation.Error()) {
		t.Fatalf("the message is %s, %+v; want not sent with the reason", m.State, m.Failure)
	}
	if starts := srv.Requests("turn/start"); len(starts) != 0 {
		t.Fatalf("turn/start = %s, want none", starts)
	}
}
