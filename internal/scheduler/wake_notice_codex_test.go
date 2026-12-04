package scheduler

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/codexapp/codexmock"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// codexSaveRuntime runs Standard Codex sessions in VMs that save and
// restore.
type codexSaveRuntime struct {
	*codexRuntime
	saveMu sync.Mutex
	saved  map[runtime.ID]string
}

func (r *codexSaveRuntime) Saves(runtime.ID) bool                                  { return true }
func (r *codexSaveRuntime) SavedMemory(runtime.ID) (uint64, error)                 { return 0, nil }
func (r *codexSaveRuntime) SavedSynced(runtime.ID) bool                            { return true }
func (r *codexSaveRuntime) SetCommand(context.Context, runtime.ID, []string) error { return nil }

func (r *codexSaveRuntime) MemoryUse(context.Context) (map[runtime.ID]uint64, error) {
	r.fakeRuntime.mu.Lock()
	defer r.fakeRuntime.mu.Unlock()
	use := map[runtime.ID]uint64{}
	for id := range r.containers {
		use[id] = 1 << 20
	}
	return use, nil
}

func (r *codexSaveRuntime) Save(_ context.Context, id runtime.ID) error {
	c, err := r.get(id)
	if err != nil {
		return err
	}
	state := c.currentState()
	if state != "running" && state != "paused" {
		return errors.New("save from state " + state)
	}
	c.endProcess(137)
	r.saveMu.Lock()
	r.saved[id] = state
	r.saveMu.Unlock()
	return nil
}

func (r *codexSaveRuntime) Restore(ctx context.Context, id runtime.ID) error {
	r.saveMu.Lock()
	saved := r.saved[id]
	delete(r.saved, id)
	r.saveMu.Unlock()
	if saved == "" {
		return runtime.ErrNotSaved
	}
	return r.Start(ctx, id)
}

// asleepCodexVM launches a Standard Codex session in a VM, lets it go idle
// and puts it to sleep, its VM saved.
func asleepCodexVM(t *testing.T, opts ...func(*Config)) (*testEnv, domain.RunID, *codexmock.Server) {
	t.Helper()
	var sr *codexSaveRuntime
	e, rt, _ := newCodexEnv(t, append(opts, func(cfg *Config) {
		cfg.VMSleepAfter = time.Nanosecond
		sr = &codexSaveRuntime{codexRuntime: cfg.Runtime.(*codexRuntime), saved: map[runtime.ID]string{}}
		cfg.Runtime = sr
	})...)
	e.idleGuestCPU()
	run, _ := e.launchOn(t, "codex")
	srv, _ := rt.bridge(t, 1)
	dialed(t, srv, 1)
	srv.StartThread("thread-1", false, "")
	srv.SetStatus("thread-1", "active")
	srv.SetStatus("thread-1", "idle")
	e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention)
	waitFor(t, "the recorded session", func() bool {
		r, err := e.db.GetRun(t.Context(), run.ID)
		return err == nil && r.HarnessSessionID == "thread-1"
	})
	e.sched.mu.Lock()
	e.sched.runs[run.ID].activity = domain.ActivityAnswered
	e.sched.mu.Unlock()
	e.sleepRun(t, run.ID)
	sr.saveMu.Lock()
	saved := sr.saved[e.cid(t, run.ID)] != ""
	sr.saveMu.Unlock()
	if !saved {
		t.Fatal("the Standard Codex VM was not saved")
	}
	return e, run.ID, srv
}

// onWakeNotice runs fn while the wake of run writes its notice to the
// terminal, before the terminal has it, once the session's app-server
// bridge follows its thread again. wakeable is Wakeable as the notice
// began, while the bridge was still connecting.
func onWakeNotice(t *testing.T, e *testEnv, run domain.RunID, fn func(wakeable bool)) {
	e.pty.mu.Lock()
	defer e.pty.mu.Unlock()
	e.pty.onAnnotate = func(r domain.RunID, msg string) {
		if r != run || !strings.HasPrefix(msg, "Cloudfield had") {
			return
		}
		wakeable := e.sched.Wakeable(run)
		waitFor(t, "the bridge to follow its thread again", func() bool { return e.sched.appServer.connected(run) != nil })
		fn(wakeable)
	}
}

func codexPrompts(srv *codexmock.Server) int {
	return len(srv.Requests("turn/start")) + len(srv.Requests("turn/steer"))
}

// Mail that comes while a Standard Codex VM wakes waits for the wake, as it
// does while the VM is asleep: the wake clears asleepSince before it writes
// its notice, and a prompt let in then reached the agent first (#1565).
func TestMailDuringAStandardCodexWakeWaitsForTheNotice(t *testing.T) {
	t.Parallel()
	e, run, srv := asleepCodexVM(t)

	type seen struct {
		wakeable              bool
		promptsBefore, during int
	}
	var at []seen
	mail := make(chan error, 1)
	onWakeNotice(t, e, run, func(wakeable bool) {
		w := seen{wakeable: wakeable, promptsBefore: codexPrompts(srv)}
		go func() {
			mail <- e.sched.Wake(context.Background(), run, "Cloudfield has 1 unacknowledged inbox item(s).")
		}()
		// Long enough for a Wake that does not wait to reach the app-server.
		waitUntil := time.Now().Add(2 * time.Second)
		for time.Now().Before(waitUntil) && codexPrompts(srv) == w.promptsBefore {
			time.Sleep(10 * time.Millisecond)
		}
		w.during = codexPrompts(srv)
		at = append(at, w)
	})

	if err := e.sched.WakeRun(t.Context(), run, e.member.ID); err != nil {
		t.Fatalf("the wake: %v", err)
	}
	if len(at) != 1 {
		t.Fatalf("the wake notice was written %d times, want once", len(at))
	}
	w := at[0]
	if w.during != w.promptsBefore {
		t.Fatalf("the mail reached the Codex app-server (turn/start or turn/steer, %d -> %d) before the terminal had the wake notice", w.promptsBefore, w.during)
	}
	if !w.wakeable {
		t.Fatal("the session read as not wakeable while it woke, so mail that came then would wait for the next sweep")
	}
	if err := <-mail; err != nil {
		t.Fatalf("the mail after the wake: %v", err)
	}
	if got := codexPrompts(srv); got != w.promptsBefore+1 {
		t.Fatalf("the Codex app-server took %d prompts after the wake, want the mail's one", got-w.promptsBefore)
	}
}

// wakeEntered is closed once Scheduler.wake reads autoWake from it, which
// it does before it waits on a wake under way.
type wakeEntered struct {
	context.Context
	once    sync.Once
	entered chan struct{}
}

func (c *wakeEntered) Value(key any) any {
	if _, ok := key.(autoWake); ok {
		c.once.Do(func() { close(c.entered) })
	}
	return c.Context.Value(key)
}

// A member can pause the session while its wake writes the notice. Mail
// that came then is not delivered, and Wake must say so: coordination marks
// a batch woken when Wake returns nil or domain.ErrPromptRefused, and never
// offers it again. After the resume the same batch gets one prompt.
func TestMailToAStandardCodexSessionPausedAsItWokeStaysOwed(t *testing.T) {
	t.Parallel()
	e, run, srv := asleepCodexVM(t)
	const prompt = "Cloudfield has 1 unacknowledged inbox item(s)."

	var paused []error
	before := -1
	mail := make(chan error, 1)
	onWakeNotice(t, e, run, func(bool) {
		before = codexPrompts(srv)
		ctx := &wakeEntered{Context: context.Background(), entered: make(chan struct{})}
		go func() { mail <- e.sched.Wake(ctx, run, prompt) }()
		select {
		case <-ctx.entered:
		case <-time.After(30 * time.Second):
			t.Error("the mail did not wait on the wake")
			return
		}
		paused = append(paused, e.sched.Pause(context.Background(), run, e.member.ID))
	})

	if err := e.sched.WakeRun(t.Context(), run, e.member.ID); err != nil {
		t.Fatalf("the wake: %v", err)
	}
	if len(paused) != 1 || paused[0] != nil {
		t.Fatalf("the pause during the wake's notice returned %v, want once nil", paused)
	}
	err := <-mail
	if !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("the mail to the paused session returned %v, want ErrInvalidTransition, which leaves its batch owed", err)
	}
	if got := codexPrompts(srv); got != before {
		t.Fatalf("the paused session's app-server took %d prompts", got-before)
	}

	if err := e.sched.Resume(t.Context(), run, e.member.ID); err != nil {
		t.Fatalf("resume: %v", err)
	}
	waitFor(t, "the bridge after the resume", func() bool { return e.sched.Wakeable(run) })
	if err := e.sched.Wake(t.Context(), run, prompt); err != nil {
		t.Fatalf("the mail after the resume: %v", err)
	}
	if got := codexPrompts(srv); got != before+1 {
		t.Fatalf("the Codex app-server took %d prompts for the batch, want one", got-before)
	}
}

// A member can resume the session paused during the wake's notice between
// the end of the mail's wait and Wake's choice of where the mail goes. Read
// apart, the pause and the app-server could make Wake take the session for
// one whose hook takes its mail, and return nil with nothing sent.
func TestMailToAStandardCodexSessionResumedAsItsWakeEndsIsPrompted(t *testing.T) {
	t.Parallel()
	var waited func(domain.RunID)
	e, run, srv := asleepCodexVM(t, func(cfg *Config) {
		cfg.wakeWaited = func(r domain.RunID) { waited(r) }
	})
	resumed := make(chan error, 1)
	waited = func(r domain.RunID) { resumed <- e.sched.Resume(context.Background(), r, e.member.ID) }

	var paused []error
	before := -1
	mail := make(chan error, 1)
	onWakeNotice(t, e, run, func(bool) {
		before = codexPrompts(srv)
		ctx := &wakeEntered{Context: context.Background(), entered: make(chan struct{})}
		go func() { mail <- e.sched.Wake(ctx, run, "Cloudfield has 1 unacknowledged inbox item(s).") }()
		select {
		case <-ctx.entered:
		case <-time.After(30 * time.Second):
			t.Error("the mail did not wait on the wake")
			return
		}
		paused = append(paused, e.sched.Pause(context.Background(), run, e.member.ID))
	})

	if err := e.sched.WakeRun(t.Context(), run, e.member.ID); err != nil {
		t.Fatalf("the wake: %v", err)
	}
	if len(paused) != 1 || paused[0] != nil {
		t.Fatalf("the pause during the wake's notice returned %v, want once nil", paused)
	}
	if err := <-mail; err != nil {
		t.Fatalf("the mail to the session resumed as its wake ended: %v", err)
	}
	if err := <-resumed; err != nil {
		t.Fatalf("resume: %v", err)
	}
	if got := codexPrompts(srv); got != before+1 {
		t.Fatalf("the Codex app-server took %d prompts for the mail, want one", got-before)
	}
}

// An interrupt runs inside control admission, so it must not wait for a
// wake under way, which mail now does.
func TestAnInterruptDuringAStandardCodexWakeDoesNotWaitForIt(t *testing.T) {
	t.Parallel()
	e, run, srv := asleepCodexVM(t)
	stored, err := e.db.GetRun(t.Context(), run)
	if err != nil {
		t.Fatal(err)
	}

	var interrupted []error
	onWakeNotice(t, e, run, func(bool) {
		asked := len(srv.Requests("thread/turns/list"))
		done := make(chan error, 1)
		go func() {
			stopped, err := e.sched.Interrupt(context.Background(), stored, e.member.ID)
			if err == nil {
				err = stopped()
			}
			done <- err
		}()
		select {
		case err := <-done:
			if err == nil && len(srv.Requests("thread/turns/list")) == asked {
				err = errors.New("the interrupt did not ask the app-server for the turn to stop")
			}
			interrupted = append(interrupted, err)
		case <-time.After(30 * time.Second):
			t.Error("the interrupt waited for the wake")
		}
	})

	if err := e.sched.WakeRun(t.Context(), run, e.member.ID); err != nil {
		t.Fatalf("the wake: %v", err)
	}
	if len(interrupted) != 1 || interrupted[0] != nil {
		t.Fatalf("the interrupt during the wake's notice returned %v, want once nil", interrupted)
	}
}
