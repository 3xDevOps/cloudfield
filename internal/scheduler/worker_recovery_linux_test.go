package scheduler

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/store/storetest"
)

// recoveringWorkers says one worker holds every sandbox, at generation 3 or
// what the next of generations says.
type recoveringWorkers struct {
	fakeWorkerSessions
	at          sync.Mutex
	generations []int64
}

func (p *recoveringWorkers) Placed(context.Context, domain.RunID) (string, int64, error) {
	p.at.Lock()
	defer p.at.Unlock()
	if len(p.generations) == 0 {
		return "worker-a", 3, nil
	}
	next := p.generations[0]
	p.generations = p.generations[1:]
	return "worker-a", next, nil
}

// linkedRuntime is a runtime whose sandboxes a worker holds. inspects and
// attaches are how many of the next calls find the worker out of reach, and
// asks says it of each next RecoverExec.
type linkedRuntime struct {
	*acpRuntime
	calls                      sync.Mutex
	inspects, attaches         int
	asks                       []bool
	inspected, destroys, asked int
	gone, down                 bool
}

var errLinkDown = errors.New("the worker's link is down")

func (r *linkedRuntime) drop(left *int) bool {
	r.calls.Lock()
	defer r.calls.Unlock()
	*left--
	return *left >= 0
}

func (r *linkedRuntime) count(n *int) int {
	r.calls.Lock()
	defer r.calls.Unlock()
	return *n
}

func (r *linkedRuntime) Inspect(ctx context.Context, id runtime.ID) (runtime.ContainerInfo, error) {
	r.calls.Lock()
	r.inspected++
	gone := r.gone
	r.calls.Unlock()
	switch {
	case gone:
		return runtime.ContainerInfo{}, runtime.ErrNotFound
	case r.drop(&r.inspects):
		return runtime.ContainerInfo{}, errLinkDown
	}
	return r.acpRuntime.Inspect(ctx, id)
}

func (r *linkedRuntime) Attach(ctx context.Context, id runtime.ID) (runtime.Attachment, error) {
	if r.drop(&r.attaches) {
		return nil, errLinkDown
	}
	return r.acpRuntime.Attach(ctx, id)
}

func (r *linkedRuntime) RecoverExec(ctx context.Context, identity runtime.ExecIdentity) (runtime.ManagedExec, error) {
	r.calls.Lock()
	r.asked++
	down := r.down || len(r.asks) > 0 && r.asks[0]
	r.asks = r.asks[min(1, len(r.asks)):]
	r.calls.Unlock()
	if down {
		return nil, fmt.Errorf("%w: %w", runtime.ErrExecUnavailable, errLinkDown)
	}
	return r.acpRuntime.RecoverExec(ctx, identity)
}

func (r *linkedRuntime) Destroy(ctx context.Context, id runtime.ID) error {
	r.calls.Lock()
	r.destroys++
	r.calls.Unlock()
	return r.acpRuntime.Destroy(ctx, id)
}

// restartOnWorkers launches an Enhanced session, gives it to the workers
// and starts a new server over rt and workers.
func restartOnWorkers(t *testing.T, link *linkedRuntime, workers *recoveringWorkers, change func(*Config, *sidecar)) (s *Scheduler, run domain.RunID, agents int) {
	t.Helper()
	e, rt := newACPEnv(t)
	launched := e.launchACP(t, acpmock.PromptAskPermission)
	waitFor(t, "permission request", func() bool { return len(e.sched.PendingInputs(launched.ID)) == 1 })
	e.waitAgentWorking(t, launched.ID)
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	// A placement is kept only by a store that syncs every commit.
	db, err := store.OpenDurable(filepath.Join(filepath.Dir(e.cfg.StateDir), "aether.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err = db.AssignRunToWorkers(t.Context(), launched.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	link.acpRuntime = rt
	cfg := e.cfg
	cfg.Store = storetest.Unscoped{DB: db}
	cfg.Runtime, cfg.WorkerSessions, cfg.workerRetry = link, workers, 5*time.Millisecond
	cfg.PTY = newFakePTY()
	cfg.PTY.(*fakePTY).logDir = e.pty.logDir
	if change != nil {
		sc, readErr := e.sched.readSidecar(launched.ID)
		if readErr != nil {
			t.Fatal(readErr)
		}
		change(&cfg, &sc)
		if err = e.sched.writeSidecar(sc); err != nil {
			t.Fatal(err)
		}
	}
	agents = len(rt.all())
	s, err = New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	startScheduler(t, s)
	return s, launched.ID, agents
}

// After a restart a session on a worker is taken up once its worker shows
// its sandbox, its one generation and its agent. Until then every failure
// leaves the sandbox, and no second agent is started.
func TestARestartTakesUpASessionOnceItsWorkerAnswers(t *testing.T) {
	t.Parallel()
	link := &linkedRuntime{inspects: 2, attaches: 1, asks: []bool{true}}
	// The first proof that gets that far sees the sandbox made again.
	workers := &recoveringWorkers{generations: []int64{3, 3, 3, 3, 4}}
	s, run, agents := restartOnWorkers(t, link, workers, nil)
	waitFor(t, "the session's conversation", func() bool { return s.acp.session(run) != nil })
	if left := link.count(&link.attaches); left >= 0 {
		t.Errorf("the attachment that failed was not tried: %d left", left)
	}
	if n := len(link.all()); n != agents {
		t.Errorf("%d agents run, want the %d the last server left", n, agents)
	}
	if n := link.count(&link.destroys); n != 0 {
		t.Errorf("the sandbox was destroyed %d times", n)
	}
	row, err := s.cfg.Store.GetRun(t.Context(), run)
	if err != nil || row.Status.Terminal() {
		t.Errorf("the session is %+v, %v; want it open", row, err)
	}
}

// The link that fails after the proof, even for one call, fails the open.
// The conversation is opened again with the agent it had, which is neither
// stopped nor started a second time.
func TestAnOpenThatLostItsWorkerIsTriedAgain(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		link func(*linkedRuntime)
	}{
		{"finding the agent", func(l *linkedRuntime) { l.asks = []bool{false, true} }},
		{"attaching to its keeper", func(l *linkedRuntime) {
			var once atomic.Bool
			l.onAttach = func() error {
				if once.Swap(true) {
					return nil
				}
				return errLinkDown
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			link := &linkedRuntime{}
			s, run, agents := restartOnWorkers(t, link, &recoveringWorkers{}, func(*Config, *sidecar) { tc.link(link) })
			waitFor(t, "the session's conversation", func() bool { return s.acp.session(run) != nil })
			if n := link.count(&link.asked); n != 4 {
				t.Errorf("the worker was asked about the agent %d times, want 4: a proof and a failed open, then a proof and an open", n)
			}
			if all := link.all(); len(all) != agents || all[agents-1].exited() {
				t.Errorf("%d agents were started, want %d, and the first still running", len(all), agents)
			}
		})
	}
}

// An agent its keeper says has ended is started again, as on this server.
func TestAnAgentThatEndedOnAWorkerIsStartedAgain(t *testing.T) {
	t.Parallel()
	link := &linkedRuntime{}
	s, run, agents := restartOnWorkers(t, link, &recoveringWorkers{}, func(*Config, *sidecar) { link.dropAdapters(t) })
	waitFor(t, "the session's conversation", func() bool { return s.acp.session(run) != nil })
	if n := len(link.all()); n != agents+1 {
		t.Errorf("%d agents were started, want one more than %d", n, agents)
	}
}

// A connection cut while the agent works says nothing about the agent. The
// server keeps its record, and takes the same agent up once the worker
// answers.
func TestACutConnectionKeepsTheAgentOnItsWorker(t *testing.T) {
	t.Parallel()
	link := &linkedRuntime{}
	s, run, agents := restartOnWorkers(t, link, &recoveringWorkers{}, nil)
	waitFor(t, "the session's conversation", func() bool { return s.acp.session(run) != nil })
	link.calls.Lock()
	link.down = true
	asked := link.asked
	link.calls.Unlock()
	link.mu.Lock()
	for _, b := range link.attached {
		_ = b.conn.Close()
	}
	link.mu.Unlock()
	waitFor(t, "the lost connection", func() bool { return errors.Is(s.acp.openError(run), errKeeperUnreached) })
	waitFor(t, "tries with the worker away", func() bool { return link.count(&link.asked) >= asked+3 })
	recorded := func() bool {
		sc, err := s.readSidecar(run)
		return err == nil && sc.AgentExec != nil && sc.AgentKeeper != nil
	}
	if !recorded() || s.acp.session(run) != nil {
		t.Error("the server forgot an agent that may still run")
	}
	link.calls.Lock()
	link.down = false
	link.calls.Unlock()
	waitFor(t, "the conversation again", func() bool { return s.acp.session(run) != nil })
	if all := link.all(); len(all) != agents || all[agents-1].exited() {
		t.Errorf("%d agents were started, want %d, and the first still running", len(all), agents)
	}
	if n := link.count(&link.destroys); n != 0 {
		t.Errorf("the sandbox was destroyed %d times", n)
	}
}

// pausingLink is a linkedRuntime that pauses sandboxes. The first fails
// pauses get no answer.
type pausingLink struct {
	*linkedRuntime
	paused                bool
	fails, halts, resumes int
}

func (r *pausingLink) Halt(context.Context, runtime.ID) error {
	r.calls.Lock()
	defer r.calls.Unlock()
	r.halts++
	if r.halts <= r.fails {
		return errLinkDown
	}
	r.paused = true
	return nil
}

func (r *pausingLink) Unhalt(context.Context, runtime.ID) error {
	r.calls.Lock()
	defer r.calls.Unlock()
	r.resumes++
	r.paused = false
	return nil
}

func (r *pausingLink) Halted(context.Context, runtime.ID) bool {
	r.calls.Lock()
	defer r.calls.Unlock()
	return r.paused
}

// A session that slept when the server stopped is taken up paused. One
// whose pause never reached its worker, or was undone by a wake nobody
// heard of, is paused again, and is never woken for it.
func TestASleepingSessionOnAWorkerIsTakenUpPaused(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		paused      bool
		fails, want int
		generations []int64
	}{
		{"paused", true, 0, 0, nil},
		{"running", false, 0, 1, nil},
		{"running and the first pauses unanswered", false, 2, 3, nil},
		// The proof reads the record twice; the sandbox is made again
		// before the pause, so none is sent on the first try.
		{"made again before the pause", false, 0, 1, []int64{3, 3, 4}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			link := &pausingLink{linkedRuntime: &linkedRuntime{}, paused: tc.paused, fails: tc.fails}
			s, run, agents := restartOnWorkers(t, link.linkedRuntime, &recoveringWorkers{generations: tc.generations}, func(cfg *Config, sc *sidecar) {
				cfg.Runtime = link
				since := time.Now().UTC()
				sc.AsleepSince = &since
			})
			waitFor(t, "the sleeping session's owner", func() bool {
				s.mu.Lock()
				defer s.mu.Unlock()
				entry := s.runs[run]
				return entry != nil && entry.asleepHalted && entry.asleepRunning && entry.paused
			})
			if n := link.count(&link.halts); n != tc.want {
				t.Errorf("paused %d times, want %d", n, tc.want)
			}
			if n := link.count(&link.resumes) + link.count(&link.destroys); n != 0 {
				t.Errorf("the sandbox was woken or destroyed %d times", n)
			}
			if n := len(link.all()); n != agents {
				t.Errorf("%d agents run, want %d", n, agents)
			}
		})
	}
}

// A sandbox its worker does not list is not taken for one that ended, and
// the tries end with the server.
func TestAMissingWorkerSandboxIsKeptAndTheTriesEndWithTheServer(t *testing.T) {
	t.Parallel()
	link := &linkedRuntime{gone: true}
	s, run, agents := restartOnWorkers(t, link, &recoveringWorkers{}, nil)
	waitFor(t, "three tries", func() bool { return link.count(&link.inspected) >= 3 })
	closed := make(chan error, 1)
	go func() { closed <- s.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the server did not stop while a worker was awaited")
	}
	if n := link.count(&link.destroys); n != 0 || len(link.all()) != agents {
		t.Errorf("destroyed %d times, %d agents; want none and %d", n, len(link.all()), agents)
	}
	if row, err := s.cfg.Store.GetRun(t.Context(), run); err != nil || row.Status.Terminal() {
		t.Errorf("the session is %+v, %v; want it open", row, err)
	}
	if _, err := os.Stat(s.sidecarPath(run)); err != nil {
		t.Errorf("the session's record: %v", err)
	}
}
