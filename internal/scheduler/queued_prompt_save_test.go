package scheduler

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
	"github.com/cloudfield-ai/cloudfield/internal/collab"
	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

// queueBehindTheTurn launches an Enhanced session VM whose turn runs and
// queues text behind that turn. It returns what the prompt's delivered
// callback was called with so far.
func (e *testEnv) queueBehindTheTurn(t *testing.T, mr *memoryRuntime, text string) (*domain.Run, runtime.ID, func() []error) {
	t.Helper()
	cid := e.launchVM(t, mr, acpmock.PromptWait, 3<<30)
	run := e.waitStoreStatus(t, e.runOf(t, cid), domain.RunRunning)
	var mu sync.Mutex
	var calls []error
	outcome, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: text}, false, func(err error) {
		mu.Lock()
		defer mu.Unlock()
		calls = append(calls, err)
	})
	if err != nil || outcome != acphost.OutcomeQueued {
		t.Fatalf("Inject behind the running turn = %q, %v; want it queued", outcome, err)
	}
	return run, cid, func() []error {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(calls)
	}
}

// agentsGot counts the prompts carrying text that rt's agents were sent.
func agentsGot(rt *acpRuntime, text string) int {
	n := 0
	for _, x := range rt.all() {
		for _, p := range x.agent.Prompts() {
			if strings.Contains(string(p), text) {
				n++
			}
		}
	}
	return n
}

// deliveryOf waits for the prompt carrying text to reach an agent or its
// sender to be told it did not, and a moment more for a second outcome. It
// returns what happened, and whether the prompt was delivered exactly once.
func deliveryOf(t *testing.T, s *Scheduler, rt *acpRuntime, run domain.RunID, text string, told func() []error) (string, bool, bool) {
	t.Helper()
	waitFor(t, "the queued prompt taken or reported unsent", func() bool { return len(told()) > 0 })
	time.Sleep(300 * time.Millisecond)
	page, _ := s.ACPHistory(run, 0, 0)
	said, notices := 0, 0
	for _, it := range page.Items {
		switch {
		case it.Kind == acphost.KindMessage && it.Message.Role == "user" && strings.Contains(it.Message.Text, text):
			said++
		case it.Kind == acphost.KindNotice && it.Notice.Title == "Message not delivered: agent connection closed" && strings.Contains(it.Notice.Description, text):
			notices++
		}
	}
	calls, sent := told(), agentsGot(rt, text)
	got := fmt.Sprintf("the agent got it %d times, the history shows it %d times; delivered callback %v; %d not-delivered notices with its text", sent, said, calls, notices)
	once := sent == 1 && said == 1 && notices == 0 && len(calls) == 1 && calls[0] == nil
	unsent := sent == 0 && notices == 1 && len(calls) == 1 && calls[0] != nil
	return got, once, unsent
}

func deliveredOnce(t *testing.T, s *Scheduler, rt *acpRuntime, run domain.RunID, text string, told func() []error) {
	t.Helper()
	if got, once, _ := deliveryOf(t, s, rt, run, text, told); !once {
		t.Fatalf("the prompt queued behind the turn did not reach the agent exactly once: %s", got)
	}
}

func reportedUnsent(t *testing.T, s *Scheduler, rt *acpRuntime, run domain.RunID, text string, told func() []error) {
	t.Helper()
	if got, _, unsent := deliveryOf(t, s, rt, run, text, told); !unsent {
		t.Fatalf("the prompt queued behind the turn was not reported unsent exactly once: %s", got)
	}
}

// wakeMemory is what the guard needs available to wake a 3 GiB VM.
var wakeMemory = 2*memoryFloor(32<<30) + 3<<30

func TestAPromptQueuedBehindATurnSurvivesTheMemoryGuardsSave(t *testing.T) {
	t.Parallel()
	const want = "queued behind the turn"
	e, mr := newMemoryEnv(t)
	run, cid, told := e.queueBehindTheTurn(t, mr, want)
	mr.setAvailable(3 << 30)
	e.guard(t)
	if !mr.isSaved(cid) || e.memorySaved(run.ID) != 3<<30 {
		t.Fatal("the guard did not save the working VM")
	}
	mr.setAvailable(wakeMemory)
	e.guard(t)
	if e.asleep(run.ID) {
		t.Fatal("the guard did not wake the VM once memory was back")
	}
	if woken := e.sched.acp.session(run.ID); woken == nil || !woken.State().TurnInFlight || woken.State().Queued != 1 {
		t.Fatal("the woken session's turn did not carry on with the prompt queued behind it")
	}
	if err := e.interrupt(t, run); err != nil {
		t.Fatalf("Interrupt of the woken turn: %v", err)
	}
	deliveredOnce(t, e.sched, mr.acpRuntime, run.ID, want, told)
}

func TestAPromptQueuedBehindATurnSurvivesAFrozenSave(t *testing.T) {
	t.Parallel()
	for _, fails := range []bool{false, true} {
		t.Run(fmt.Sprintf("save fails %v", fails), func(t *testing.T) {
			t.Parallel()
			const want = "queued behind the frozen turn"
			e, fr := newFreezeEnv(t)
			run, cid, told := e.queueBehindTheTurn(t, fr.memoryRuntime, want)
			if fails {
				fr.saveMu.Lock()
				fr.saveErr = errors.New("cannot save VM: it shares /workspace over virtio-fs")
				fr.saveMu.Unlock()
			}
			fr.setAvailable(3 << 30)
			e.guard(t)
			if !fr.foundFrozen(cid) || fr.isSaved(cid) == fails {
				t.Fatalf("the guard saved the VM %v, frozen %v", fr.isSaved(cid), fr.foundFrozen(cid))
			}
			if !fails {
				fr.setAvailable(wakeMemory)
				e.guard(t)
			}
			if e.asleep(run.ID) {
				t.Fatal("the session is still asleep")
			}
			if err := e.interrupt(t, run); err != nil {
				t.Fatalf("Interrupt of the turn: %v", err)
			}
			deliveredOnce(t, e.sched, fr.acpRuntime, run.ID, want, told)
		})
	}
}

// A wake that fails once the agent's session reopened saves the VM again,
// with the prompt the reopened session queued, for the next wake.
func TestAPromptQueuedBehindATurnSurvivesTheSaveAfterAFailedWake(t *testing.T) {
	t.Parallel()
	const want = "queued behind the turn twice saved"
	e, mr := newMemoryEnv(t)
	run, cid, told := e.queueBehindTheTurn(t, mr, want)
	mr.setAvailable(3 << 30)
	e.guard(t)
	if !mr.isSaved(cid) {
		t.Fatal("the guard did not save the working VM")
	}
	// A directory where the sidecar was fails the wake's record of itself,
	// after the agent's session reopened.
	sidecar := e.sched.sidecarPath(run.ID)
	var broken atomic.Bool
	var held atomic.Int32
	e.git.mu.Lock()
	e.git.watchHook = func(domain.RunID) {
		if broken.CompareAndSwap(false, true) {
			if sess := e.sched.acp.session(run.ID); sess != nil {
				held.Store(int32(sess.State().Queued))
			}
			// The reopened session's report writes the sidecar under mu.
			e.sched.mu.Lock()
			defer e.sched.mu.Unlock()
			_ = os.Remove(sidecar)
			if err := os.MkdirAll(filepath.Join(sidecar, "in the way"), 0o700); err != nil {
				t.Errorf("put a directory where the sidecar was: %v", err)
			}
		}
	}
	e.git.mu.Unlock()
	mr.setAvailable(wakeMemory)
	e.guard(t)
	if held.Load() != 1 || !e.asleep(run.ID) || !mr.isSaved(cid) {
		t.Fatalf("after a wake that failed once the agent reopened with %d prompts queued: asleep %v, saved %v; want the prompt queued, then the VM saved again", held.Load(), e.asleep(run.ID), mr.isSaved(cid))
	}
	mr.saveMu.Lock()
	bounded := mr.saveBounded
	mr.saveMu.Unlock()
	if !bounded {
		t.Fatal("saving after failed wake had no deadline")
	}
	if err := os.RemoveAll(sidecar); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.WakeRun(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatalf("the next wake: %v", err)
	}
	if err := e.interrupt(t, run); err != nil {
		t.Fatalf("Interrupt of the woken turn: %v", err)
	}
	deliveredOnce(t, e.sched, mr.acpRuntime, run.ID, want, told)
}

// A failed save whose reattach fails leaves the VM asleep and running; the
// guard saves it later as it stands.
func TestAPromptQueuedBehindATurnSurvivesASaveOfAVMLeftAsleepRunning(t *testing.T) {
	t.Parallel()
	const want = "queued behind the turn left running"
	e, mr := newMemoryEnv(t)
	run, cid, told := e.queueBehindTheTurn(t, mr, want)
	mr.saveMu.Lock()
	mr.saveErr = errors.New("cannot save VM: the disk is full")
	mr.saveMu.Unlock()
	e.rt.mu.Lock()
	e.rt.attachHook = func(context.Context, runtime.ID) (runtime.Attachment, error) {
		return nil, errors.New("the VM's console does not answer")
	}
	e.rt.mu.Unlock()
	mr.setAvailable(3 << 30)
	e.guard(t)
	if !e.asleep(run.ID) || mr.isSaved(cid) {
		t.Fatalf("after a failed save and reattach: asleep %v, saved %v; want it asleep and running", e.asleep(run.ID), mr.isSaved(cid))
	}
	mr.saveMu.Lock()
	mr.saveErr = nil
	mr.saveMu.Unlock()
	e.rt.mu.Lock()
	e.rt.attachHook = nil
	e.rt.mu.Unlock()
	e.sched.mu.Lock()
	e.sched.runs[run.ID].saveFailedAt = time.Time{}
	e.sched.mu.Unlock()
	e.guard(t)
	if !mr.isSaved(cid) {
		t.Fatal("the guard did not save the VM left asleep and running")
	}
	mr.setAvailable(wakeMemory)
	e.guard(t)
	if e.asleep(run.ID) {
		t.Fatal("the guard did not wake the VM once memory was back")
	}
	if err := e.interrupt(t, run); err != nil {
		t.Fatalf("Interrupt of the woken turn: %v", err)
	}
	deliveredOnce(t, e.sched, mr.acpRuntime, run.ID, want, told)
}

// A VM whose saved state cannot be restored starts from its disk with a new
// agent and no turn running: the prompt starts one.
func TestAPromptQueuedBehindATurnStartsTheTurnOfAVMStartedFromItsDisk(t *testing.T) {
	t.Parallel()
	const want = "queued behind the turn of a cold start"
	e, mr := newMemoryEnv(t)
	run, cid, told := e.queueBehindTheTurn(t, mr, want)
	mr.setAvailable(3 << 30)
	e.guard(t)
	if !mr.isSaved(cid) {
		t.Fatal("the guard did not save the working VM")
	}
	mr.saveMu.Lock()
	mr.restoreErr = errors.New("restore: the snapshot is corrupt")
	mr.saveMu.Unlock()
	mr.setAvailable(wakeMemory)
	e.guard(t)
	if e.asleep(run.ID) || len(mr.all()) != 2 {
		t.Fatalf("after a failed restore: asleep %v with %d agents; want it awake on a new agent", e.asleep(run.ID), len(mr.all()))
	}
	deliveredOnce(t, e.sched, mr.acpRuntime, run.ID, want, told)
}

func TestAPromptQueuedBehindATurnIsReportedUnsentWhenAKillCannotWakeTheSavedVM(t *testing.T) {
	t.Parallel()
	// A run whose finish evidence cannot be captured is kept for a retry,
	// and its driver is not stopped.
	for _, evidenceFails := range []bool{false, true} {
		t.Run(fmt.Sprintf("evidence fails %v", evidenceFails), func(t *testing.T) {
			t.Parallel()
			const want = "queued behind the turn of a killed VM"
			// Its saved state is gone, so it cannot wake: the kill ends the
			// VM without a wake.
			e, mr := newMemoryEnv(t)
			capture := newSchedulerEvidenceCapture(e.ws.ID)
			e.sched.UseEvidence(capture)
			run, cid, told := e.queueBehindTheTurn(t, mr, want)
			mr.setAvailable(3 << 30)
			e.guard(t)
			if !mr.isSaved(cid) {
				t.Fatal("the guard did not save the working VM")
			}
			mr.setAvailable(wakeMemory)
			mr.saveMu.Lock()
			mr.restoreErr, mr.restoreGone = errors.New("restore: monitor exited"), true
			mr.saveMu.Unlock()
			if evidenceFails {
				capture.mu.Lock()
				capture.failures = 1
				capture.mu.Unlock()
			}
			if err := e.sched.Kill(t.Context(), run.ID, e.member.ID); err != nil {
				t.Fatalf("Kill of a VM that cannot wake: %v", err)
			}
			waitFor(t, "the session ended", func() bool {
				got, _ := e.db.GetRun(t.Context(), run.ID)
				return got.Status.Terminal()
			})
			reportedUnsent(t, e.sched, mr.acpRuntime, run.ID, want, told)
		})
	}
}

// No hook closes a session between its open and its publication, so the
// session the save detached, closed once the save ended its connection,
// stands in for one whose agent went away while it opened.
func TestAPromptKeptForASessionThatClosedAsItOpenedIsReportedUnsent(t *testing.T) {
	t.Parallel()
	const want = "queued behind the turn of a session that closed"
	e, mr := newMemoryEnv(t)
	run, cid, told := e.queueBehindTheTurn(t, mr, want)
	detached := e.sched.acp.session(run.ID)
	mr.setAvailable(3 << 30)
	e.guard(t)
	if !mr.isSaved(cid) {
		t.Fatal("the guard did not save the working VM")
	}
	select {
	case <-detached.Done():
	case <-time.After(waitTimeout):
		t.Fatal("the save did not end the detached session")
	}
	d := e.sched.acp
	unlock := d.lockOp(run.ID)
	d.setRun(run.ID, &acpRun{session: detached})
	unlock()
	d.mu.Lock()
	kept := len(d.behind[run.ID])
	d.mu.Unlock()
	page, err := e.sched.ACPHistory(run.ID, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	notices := 0
	for _, it := range page.Items {
		if it.Kind == acphost.KindNotice && it.Notice.Title == "Message not delivered: agent connection closed" && strings.Contains(it.Notice.Description, want) {
			notices++
		}
	}
	if calls := told(); len(calls) != 1 || calls[0] == nil || notices != 1 || kept != 0 || agentsGot(mr.acpRuntime, want) != 0 {
		t.Fatalf("after a closed session refused the kept prompt: delivered callback %v, %d not-delivered notices with its text, %d prompts still kept, the agent got it %d times; want one error, one notice, none kept, never sent",
			calls, notices, kept, agentsGot(mr.acpRuntime, want))
	}
}

// A save that fails leaves the VM awake, and the server reopens its agent;
// when it cannot, the session has no agent to take the prompt.
func TestAPromptQueuedBehindATurnIsReportedUnsentWhenNoAgentReopensAfterAFailedSave(t *testing.T) {
	t.Parallel()
	const want = "queued behind the turn of a lost agent"
	e, mr := newMemoryEnv(t)
	run, _, told := e.queueBehindTheTurn(t, mr, want)
	mr.saveMu.Lock()
	mr.saveErr = errors.New("cannot save VM: the disk is full")
	mr.saveMu.Unlock()
	mr.mu.Lock()
	mr.onAttach = func() error { return errors.New("the keeper does not answer") }
	mr.startErr = errors.New("the agent cannot start")
	mr.mu.Unlock()
	mr.setAvailable(3 << 30)
	e.guard(t)
	if e.asleep(run.ID) {
		t.Fatal("a failed save left the session asleep")
	}
	reportedUnsent(t, e.sched, mr.acpRuntime, run.ID, want, told)
}

// startRoom starts the room service of s's server process, its worker
// checking every few milliseconds, and returns a poster of steers to run.
func startRoom(t *testing.T, e *testEnv, s *Scheduler, run domain.RunID, opts ...func(*collab.Config)) func(string) string {
	t.Helper()
	ctl := control.New(control.Config{})
	cfg := collab.Config{
		Store: e.db, Runs: storetest.Unscoped{DB: e.db}, Workspaces: e.db, Bus: e.bus, Control: ctl, Inject: s.Inject,
		Ready: s.RecoveryReady(), Reattached: s.Reattached, WorkerInterval: 5 * time.Millisecond,
	}
	for _, opt := range opts {
		opt(&cfg)
	}
	room, err := collab.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err = room.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = room.Close() })
	lease, _, err := ctl.Acquire(string(run), string(e.member.ID), "session", false)
	if err != nil {
		t.Fatal(err)
	}
	return func(body string) string {
		t.Helper()
		result, err := room.Post(t.Context(), collab.MessageInput{
			WorkspaceID: e.ws.ID, RunID: run, ActorID: e.member.ID, Kind: store.RoomMessageSteerRequest,
			Body: body, IdempotencyKey: body, ControllerSessionID: lease.SessionID, ControllerGeneration: lease.Generation,
		})
		if err != nil {
			t.Fatalf("post %q: %v", body, err)
		}
		if m := result.Message; result.Outcome != acphost.OutcomeQueued || m.State != store.RoomMessageSent || m.AgentDelivery != store.AgentQueued {
			t.Fatalf("post %q = outcome %q, state %q, agent %q; want queued", body, result.Outcome, m.State, m.AgentDelivery)
		}
		return result.Message.ID
	}
}

// roomDelivered waits for the room message id to settle delivered, lets the
// room's worker run many more times, and fails unless the agent got body
// once and the message stayed delivered.
func roomDelivered(t *testing.T, e *testEnv, rt *acpRuntime, id, body string) {
	t.Helper()
	delivered := func(m *store.RoomMessage) bool {
		return m.State == store.RoomMessageSent && m.AgentDelivery == store.AgentDelivered
	}
	waitFor(t, "the room message delivered", func() bool {
		m, err := e.db.GetRoomMessage(t.Context(), id)
		return err == nil && (delivered(m) || m.State == store.RoomMessageNotSent)
	})
	time.Sleep(300 * time.Millisecond)
	m, err := e.db.GetRoomMessage(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if n := agentsGot(rt, body); n != 1 || !delivered(m) {
		t.Fatalf("the agent got the room message %d times; it is %q %q, %+v; want it once and delivered", n, m.State, m.AgentDelivery, m.Failure)
	}
}

func TestARoomMessageQueuedBehindATurnReachesTheAgentOnceAcrossTheMemoryGuardsSave(t *testing.T) {
	t.Parallel()
	const body = "room message behind the saved turn"
	e, mr := newMemoryEnv(t)
	cid := e.launchVM(t, mr, acpmock.PromptWait, 3<<30)
	run := e.waitStoreStatus(t, e.runOf(t, cid), domain.RunRunning)
	id := startRoom(t, e, e.sched, run.ID)(body)
	mr.setAvailable(3 << 30)
	e.guard(t)
	if !mr.isSaved(cid) {
		t.Fatal("the guard did not save the working VM")
	}
	mr.setAvailable(wakeMemory)
	e.guard(t)
	if e.asleep(run.ID) {
		t.Fatal("the guard did not wake the VM once memory was back")
	}
	if err := e.interrupt(t, run); err != nil {
		t.Fatalf("Interrupt of the woken turn: %v", err)
	}
	roomDelivered(t, e, mr.acpRuntime, id, body)
}

// A server killed while it woke a session for a message leaves the message
// waiting for the sandbox. The next one finds the session asleep with its
// agent, wakes it for the message and delivers it once.
func TestARoomMessageStoredBeforeTheWakeReachesTheAgentOnceAfterARestart(t *testing.T) {
	t.Parallel()
	const body = "room message waiting for the wake"
	e, rt, sr := newSaveEnv(t, false)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.sleepRun(t, run.ID)
	msg := &store.RoomMessage{WorkspaceID: e.ws.ID, RunID: run.ID, ActorID: e.member.ID, Kind: store.RoomMessageSteerRequest, Body: body, IdempotencyKey: body}
	if _, err := e.db.CreateClaimedRoomMessage(t.Context(), msg); err != nil {
		t.Fatal(err)
	}
	if ok, err := e.db.MarkRoomMessageWaiting(t.Context(), msg.ID, time.Now(), store.CauseSandbox); err != nil || !ok {
		t.Fatalf("mark the message waiting = %t, %v", ok, err)
	}
	s2 := e.restartACP(t)
	if !s2.MessageWakes(run.ID) {
		t.Fatalf("the session is %+v after the restart, want it asleep", s2.Sleep(run.ID))
	}
	busy := errors.New("the wake did not reattach to the agent")
	startRoom(t, e, s2, run.ID, func(cfg *collab.Config) {
		cfg.Asleep, cfg.Wake = s2.MessageWakes, s2.WakeRun
		rt.mu.Lock()
		defer rt.mu.Unlock()
		rt.onAttach = func() error {
			busy = cfg.Control.TryAdmit(string(run.ID), func() error { return nil })
			return nil
		}
	})
	roomDelivered(t, e, rt, msg.ID, body)
	if sr.restores != 1 || !adopted(rt) || s2.MessageWakes(run.ID) {
		t.Fatalf("%d restores, %d agents; want the message to wake the saved agent once", sr.restores, len(rt.all()))
	}
	if busy != nil {
		t.Fatalf("the session's control during the wake: %v", busy)
	}
}

// The prompt the first server process kept for the session dies with it;
// the next one's room sends the message again once it adopts the session.
func TestARoomMessageQueuedBehindATurnReachesTheAgentOnceAfterARestartWhileSaved(t *testing.T) {
	t.Parallel()
	const body = "room message behind the turn saved across a restart"
	e, mr := newMemoryEnv(t)
	cid := e.launchVM(t, mr, acpmock.PromptWait, 3<<30)
	run := e.waitStoreStatus(t, e.runOf(t, cid), domain.RunRunning)
	id := startRoom(t, e, e.sched, run.ID)(body)
	mr.setAvailable(3 << 30)
	e.guard(t)
	if !mr.isSaved(cid) {
		t.Fatal("the guard did not save the working VM")
	}

	s2 := e.restartACP(t)
	if m, err := e.db.GetRoomMessage(t.Context(), id); err != nil || m.State != store.RoomMessageSent || m.AgentDelivery != store.AgentQueued {
		t.Fatalf("after the first server stopped the room message is %+v, %v; want it still queued", m, err)
	}
	startRoom(t, e, s2, run.ID)
	// The wake's reattach to the agent's keeper takes as long as the room's
	// worker needs to look at the message again, as a slow guest's does.
	mr.mu.Lock()
	mr.onAttach = func() error {
		for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
			if m, err := e.db.GetRoomMessage(t.Context(), id); err != nil || m.State != store.RoomMessageSent {
				break
			}
		}
		return nil
	}
	mr.mu.Unlock()
	mr.setAvailable(wakeMemory)
	if err := s2.WakeRun(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatalf("wake after the restart: %v", err)
	}
	if !adopted(mr.acpRuntime) {
		t.Fatalf("the wake after the restart did not adopt the agent: %d agents", len(mr.all()))
	}
	if err := s2.ACPCancel(t.Context(), run.ID); err != nil {
		t.Fatalf("cancel of the woken turn: %v", err)
	}
	roomDelivered(t, e, mr.acpRuntime, id, body)
}

func TestQueuedFirstMessageCarriesInstructionsOnceAcrossSave(t *testing.T) {
	h := &hookedMemory{}
	e, mr := newMemoryEnvWith(t, func(m *memoryRuntime) runtime.Runtime { return m }, withHookedMemory(t, h), withServerBinary(fakeServerBinary(t, "#!/bin/sh\necho cloudfield\n")))
	withCoordination(t, e)
	seedKnowledge(t, e, h.Service, true)
	run := e.launchACP(t, "").ID
	cid := e.cid(t, run)
	mr.memMu.Lock()
	mr.vm[cid] = 3 << 30
	mr.memMu.Unlock()
	sess := e.sched.acp.session(run)
	if _, err := sess.Prompt(t.Context(), []acp.ContentBlock{acp.TextBlock(acpmock.PromptWait)}, false, nil); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "turn", func() bool { return sess.State().TurnInFlight })
	if outcome, err := e.sched.Inject(t.Context(), run, e.member.ID, domain.AgentPrompt{Text: "hello first"}, false, nil); err != nil || outcome != acphost.OutcomeQueued {
		t.Fatalf("first = %q, %v", outcome, err)
	}
	mr.setAvailable(3 << 30)
	e.guard(t)
	if !mr.isSaved(cid) {
		t.Fatal("not saved")
	}
	mr.setAvailable(wakeMemory)
	e.guard(t)
	woken := e.sched.acp.session(run)
	if woken == nil || woken.State().Queued != 1 {
		t.Fatal("queue lost")
	}
	if err := woken.Cancel(t.Context()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "first", func() bool { return agentsGot(mr.acpRuntime, "hello first") == 1 })
	waitFor(t, "the first turn finished", func() bool { return !woken.State().TurnInFlight })
	waitFor(t, "the first message's pack given", func() bool { return firstMessageIs(t, e, run, store.KnowledgeFirstMessageGiven, "") })
	if n := agentsGot(mr.acpRuntime, "You are Cloudfield session"); n != 1 {
		t.Fatalf("first message got instructions %d times", n)
	}
	if err := e.sched.Pause(t.Context(), run, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.Resume(t.Context(), run, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if latest := latestDelivery(t, e, run); latest.FirstMessage == store.KnowledgeFirstMessageWaiting {
		t.Fatalf("pack %d still waiting after resume", latest.ID)
	}
	if _, err := e.sched.Inject(t.Context(), run, e.member.ID, domain.AgentPrompt{Text: "hello second"}, false, nil); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "second", func() bool { return agentsGot(mr.acpRuntime, "hello second") == 1 })
	if n := agentsGot(mr.acpRuntime, "You are Cloudfield session"); n != 1 {
		t.Fatalf("instructions sent %d times, want once", n)
	}
}
