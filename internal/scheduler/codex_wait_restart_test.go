package scheduler

import (
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
	"github.com/cloudfield-ai/cloudfield/internal/codexapp"
	"github.com/cloudfield-ai/cloudfield/internal/codexapp/codexmock"
	"github.com/cloudfield-ai/cloudfield/internal/collab"
	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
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
// from the agent's start.
func heldThroughAServerRestart(t *testing.T, restartAt time.Duration, texts ...string) *restarted {
	t.Helper()
	e, rt, coord := newCodexEnv(t)
	sup := &fakeSupervisor{coord: coord}
	e.rt.execHandler = sup.exec
	run, _ := e.launchOn(t, "codex")
	sup.run = run.ID
	r := &restarted{e: e, run: run.ID, ids: map[string]string{}, steers: countSteers(t, e, run.ID)}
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
	ids := r.ids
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
	r.started = entry.agentStartedAt
	e.sched.mu.Unlock()
	time.Sleep(time.Until(r.started.Add(restartAt)))

	if err := e.sched.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := room.Close(); err != nil {
		t.Fatalf("close the room: %v", err)
	}
	cfg := e.cfg
	cfg.PTY = newFakePTY()
	var err error
	if r.s2, err = New(cfg); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.s2.Close() })
	startScheduler(t, r.s2)
	r.room, _ = codexRoom(t, e, r.s2, run.ID)
	r.srv = srv
	r.release = func() {
		rt.mu.Lock()
		rt.startErr = nil
		rt.mu.Unlock()
	}
	return r
}

// restarted is a Standard Codex session whose held messages, ids by text,
// waited through a server restart: the new server process s2 and its room,
// the session's app-server, the release of its bridge, the agent's start,
// and the steer events each text got.
type restarted struct {
	e       *testEnv
	s2      *Scheduler
	room    *collab.Service
	run     domain.RunID
	ids     map[string]string
	srv     *codexmock.Server
	release func()
	started time.Time
	steers  func(text string) int
}

// steeredOnce fails t unless each of texts got exactly one steer event.
func (r *restarted) steeredOnce(t *testing.T, texts ...string) {
	t.Helper()
	time.Sleep(200 * time.Millisecond)
	for _, text := range texts {
		if n := r.steers(text); n != 1 {
			t.Fatalf("%q got %d steer events, want one", text, n)
		}
	}
}

// countSteers counts the steer events each message text gets on run from
// now on.
func countSteers(t *testing.T, e *testEnv, run domain.RunID) func(text string) int {
	t.Helper()
	var mu sync.Mutex
	steers := map[string]int{}
	sub := e.subscribe(t)
	go func() {
		for ev := range sub.Events() {
			if p, ok := ev.Payload.(events.TimelinePayload); ok && ev.RunID == run && p.Kind == events.TimelineSteer {
				mu.Lock()
				steers[p.Message]++
				mu.Unlock()
			}
		}
	}()
	return func(text string) int {
		mu.Lock()
		defer mu.Unlock()
		return steers[text]
	}
}

// A message an earlier server process recorded waiting for a busy Enhanced
// session, and stopped before crediting, is credited once when it is sent
// again behind the turn.
func TestAReplayedMessageQueuedBehindATurnIsCreditedOnce(t *testing.T) {
	t.Parallel()
	e, _ := newACPEnv(t)
	run := e.launchACP(t, acpmock.PromptWait)
	e.waitAgentWorking(t, run.ID)
	steers := countSteers(t, e, run.ID)
	const body = "behind the turn"
	e.sending(t, run.ID, body)
	time.Sleep(10 * time.Millisecond)
	ready := make(chan struct{})
	close(ready)
	startRoom(t, e, e.sched, run.ID, func(cfg *collab.Config) {
		cfg.Ready = ready
		cfg.Reattached = func(domain.RunID) ([]string, collab.Reattach) { return nil, collab.Adopted }
	})
	waitFor(t, "the replayed message's steer event", func() bool { return steers(body) > 0 })
	time.Sleep(200 * time.Millisecond)
	if n := steers(body); n != 1 {
		t.Fatalf("the replayed message got %d steer events, want one", n)
	}
}

// A server restart while held messages wait for Codex's connection leaves
// them held with their cause, and each can still be taken back. Once the
// connection comes up within the wait that began at the agent's start, the
// rest are sent once each, in order, and nothing is typed. Each shows as
// sent once.
func TestARestartLeavesHeldCodexMessagesWaitingInOrder(t *testing.T) {
	t.Parallel()
	r := heldThroughAServerRestart(t, 0, "first", "taken back", "second")
	e, s2, room, run, ids, srv := r.e, r.s2, r.room, r.run, r.ids, r.srv
	held := func() {
		t.Helper()
		for _, text := range []string{"first", "taken back", "second"} {
			if m, err := e.db.GetRoomMessage(t.Context(), ids[text]); err != nil || m.State != store.RoomMessageSent || m.AgentDelivery != store.AgentQueued || m.Cause == "" {
				t.Fatalf("after the restart %q is %+v, %v; want it sent, held with its cause", text, m, err)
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
	r.release()
	for _, text := range []string{"first", "second"} {
		waitCause(t, e, ids[text], "", store.AgentDelivered)
	}
	r.steeredOnce(t, "first", "taken back", "second")
	if got := promptTexts(t, append(srv.Requests("turn/start"), srv.Requests("turn/steer")...)); !slices.Equal(got, []string{"first", "second"}) {
		t.Fatalf("turns and steers = %q, want the held messages once each, in order", got)
	}
	if typed := e.pty.injected(); len(typed) != 0 {
		t.Fatalf("terminal injects = %+v, want nothing typed", typed)
	}
}

// A restart does not start the wait for Codex's connection again: a held
// message the connection never takes reads not sent once the wait from the
// agent's start ends. It shows as sent once.
func TestARestartKeepsTheEndOfAHeldCodexMessagesWait(t *testing.T) {
	wait := heldCodexWait
	heldCodexWait = 12 * time.Second
	t.Cleanup(func() { heldCodexWait = wait })
	r := heldThroughAServerRestart(t, 6*time.Second, "waiting")
	e, ids, srv := r.e, r.ids, r.srv
	end := r.started.Add(heldCodexWait)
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
		if time.Now().After(end.Add(5 * time.Second)) {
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
	r.steeredOnce(t, "waiting")
}
