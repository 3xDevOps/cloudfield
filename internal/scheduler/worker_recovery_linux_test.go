package scheduler

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
	"github.com/cloudfield-ai/cloudfield/internal/collab"
	"github.com/cloudfield-ai/cloudfield/internal/devexec"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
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
	calls              sync.Mutex
	inspects, attaches int
	asks               []bool
	lostSupervisor     runtime.ExecIdentity
	missedSignals      int
	inspected, asked   int
	destroyed          []runtime.ID
	// sandbox is the session's, and swept the container that the sweep of
	// its member's saved images removes at each start, which holds nothing.
	sandbox, swept runtime.ID
	gone, down     bool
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
	if identity == r.lostSupervisor {
		return nil, fmt.Errorf("%w: %w", runtime.ErrExecUnavailable, devexec.ErrNoSupervisor)
	}
	return r.acpRuntime.RecoverExec(ctx, identity)
}

// Destroy notes each container it is asked to end but swept.
func (r *linkedRuntime) Destroy(ctx context.Context, id runtime.ID) error {
	if id != r.swept {
		r.calls.Lock()
		r.destroyed = append(r.destroyed, id)
		r.calls.Unlock()
	}
	return r.acpRuntime.Destroy(ctx, id)
}

// keptSandbox fails t unless the session's sandbox still runs and nothing
// else was destroyed.
func (r *linkedRuntime) keptSandbox(t *testing.T) {
	t.Helper()
	info, err := r.acpRuntime.Inspect(t.Context(), r.sandbox)
	if r.sandbox == "" || err != nil || info.Exited {
		t.Errorf("the session's sandbox %q is %+v, %v; want it running", r.sandbox, info, err)
	}
	r.calls.Lock()
	defer r.calls.Unlock()
	if len(r.destroyed) != 0 {
		t.Errorf("destroyed %q; the session's sandbox is %q", r.destroyed, r.sandbox)
	}
}

// nextOnWorkers stops e's server, gives run to workers and starts the next
// server, whose configuration and record of run change may alter first.
func (e *testEnv) nextOnWorkers(t *testing.T, run domain.RunID, workers WorkerSessions, change func(*Config, *sidecar)) *Scheduler {
	t.Helper()
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	// A placement is kept only by a store that syncs every commit.
	db, err := store.OpenDurable(filepath.Join(filepath.Dir(e.cfg.StateDir), "cloudfield.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err = db.AssignRunToWorkers(t.Context(), run, time.Now()); err != nil {
		t.Fatal(err)
	}
	cfg := e.cfg
	cfg.Store = storetest.Unscoped{DB: db}
	cfg.WorkerSessions, cfg.workerRetry = workers, 5*time.Millisecond
	cfg.PTY = newFakePTY()
	cfg.PTY.(*fakePTY).logDir = e.pty.logDir
	sc, err := e.sched.readSidecar(run)
	if err != nil {
		t.Fatal(err)
	}
	change(&cfg, &sc)
	if err = e.sched.writeSidecar(sc); err != nil {
		t.Fatal(err)
	}
	next, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = next.Close() })
	startScheduler(t, next)
	return next
}

// restartOnWorkers launches an Enhanced session, gives it to the workers
// and starts a new server over rt and workers.
func restartOnWorkers(t *testing.T, link *linkedRuntime, workers *recoveringWorkers, change func(*Config, *sidecar)) (s *Scheduler, run domain.RunID, agents int) {
	t.Helper()
	return restartTaskOnWorkers(t, link, workers, change, acpmock.PromptAskPermission, domain.LaunchACP)
}

// restartTaskOnWorkers is restartOnWorkers for a session launched on task in
// mode, whose turn is in flight when the server stops.
func restartTaskOnWorkers(t *testing.T, link *linkedRuntime, workers *recoveringWorkers, change func(*Config, *sidecar), task string, mode domain.LaunchMode) (s *Scheduler, run domain.RunID, agents int) {
	t.Helper()
	var e *testEnv
	var rt *acpRuntime
	agent := "fake"
	if mode == domain.LaunchHeadless {
		agent = enhancedAgent
		e, rt = newBackgroundEnv(t, agent, true)
	} else {
		e, rt = newACPEnv(t)
	}
	launched, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, task, agent, mode)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the task's turn", func() bool { return inFlight(e.sched, launched.ID) })
	if task == acpmock.PromptAskPermission {
		waitFor(t, "permission request", func() bool { return len(e.sched.PendingInputs(launched.ID)) == 1 })
		e.waitAgentWorking(t, launched.ID)
	}
	s = e.nextOnWorkers(t, launched.ID, workers, func(cfg *Config, sc *sidecar) {
		cfg.Runtime = link
		link.acpRuntime = rt
		link.sandbox, link.swept = runtime.ID(sc.ContainerID), runtime.ExportContainer(pendingImageRepo(e.member.ID))
		if change != nil {
			change(cfg, sc)
		}
		agents = len(rt.all())
	})
	return s, launched.ID, agents
}

func TestWorkerMessagesWaitForTheKeepersAnswer(t *testing.T) {
	t.Parallel()
	link := &linkedRuntime{down: true}
	s, run, _ := restartOnWorkers(t, link, &recoveringWorkers{}, nil)
	waitFor(t, "the first proof", func() bool { return link.count(&link.asked) > 0 })
	if _, got := s.Reattached(run); got != collab.Undecided {
		t.Errorf("while the worker is unreachable: got %v, want Undecided", got)
	}
	link.restore()
	waitFor(t, "keeper adoption", func() bool {
		_, got := s.Reattached(run)
		return got == collab.Adopted
	})
}

func TestWorkerRestartsAnAgentWhoseSupervisorDied(t *testing.T) {
	t.Parallel()
	link := &linkedRuntime{}
	s, run, agents := restartOnWorkers(t, link, &recoveringWorkers{}, func(_ *Config, sc *sidecar) {
		link.lostSupervisor = *sc.AgentExec
		link.dropAdapters(t)
	})
	waitFor(t, "an answer about the supervisor", func() bool { return link.count(&link.asked) > 0 })
	waitFor(t, "a new conversation", func() bool { return s.acp.session(run) != nil })
	if n := len(link.all()); n != agents+1 {
		t.Errorf("started %d agents, want %d", n, agents+1)
	}
}

func TestWorkerTerminalRetriesAnUnansweredRecovery(t *testing.T) {
	e := newTerminalTestEnv(t, nil)
	run, _ := e.launchFake(t, "terminal")
	tab := startTestTerminal(t, e, run.ID, "server")
	original := terminalTestProcess(t, e, run.ID, tab)
	if err := e.sched.DetachDevelopmentTerminals(); err != nil {
		t.Fatal(err)
	}
	cfg := e.sched.cfg
	cfg.Store = pointRunStore{Store: cfg.Store, run: domain.Run{ID: run.ID, Machine: "worker-a"}}
	cfg.WorkerSessions = &recoveringWorkers{}
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	rt := cfg.Runtime.(*terminalTestRuntime)
	hold := make(chan struct{})
	close(hold)
	rt.mu.Lock()
	rt.recoverHold = hold
	rt.mu.Unlock()
	if err := s.RecoverDevelopmentTerminals(t.Context(), run.ID); err != nil {
		t.Fatal(err)
	}
	if s.runShellTerminals[run.ID].Terminals[tab.TerminalID].Exec != nil {
		t.Fatal("recovered while unreachable")
	}
	rt.mu.Lock()
	rt.recoverHold = nil
	rt.mu.Unlock()
	if err := s.RecoverDevelopmentTerminals(t.Context(), run.ID); err != nil {
		t.Fatal(err)
	}
	got := s.runShellTerminals[run.ID].Terminals[tab.TerminalID]
	if got.Exec == nil || got.Exec.Identity() != original.identity || !got.State.Running {
		t.Fatal("the original terminal was not recovered")
	}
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
	link.keptSandbox(t)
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
	asked := link.cut()
	waitFor(t, "the lost connection", func() bool { return errors.Is(s.acp.openError(run), errKeeperUnreached) })
	waitFor(t, "tries with the worker away", func() bool { return link.count(&link.asked) >= asked+3 })
	recorded := func() bool {
		sc, err := s.readSidecar(run)
		return err == nil && sc.AgentExec != nil && sc.AgentKeeper != nil
	}
	if !recorded() || s.acp.session(run) != nil {
		t.Error("the server forgot an agent that may still run")
	}
	link.restore()
	waitFor(t, "the conversation again", func() bool { return s.acp.session(run) != nil })
	if all := link.all(); len(all) != agents || all[agents-1].exited() {
		t.Errorf("%d agents were started, want %d, and the first still running", len(all), agents)
	}
	link.keptSandbox(t)
}

// inFlight reports whether run's conversation is open with a turn running.
func inFlight(s *Scheduler, run domain.RunID) bool {
	sess := s.acp.session(run)
	return sess != nil && sess.State().TurnInFlight
}

// cut ends every connection to an agent and keeps its worker out of reach.
// It answers how often the worker was asked about its agent before.
func (r *linkedRuntime) cut() int {
	r.calls.Lock()
	r.down = true
	asked := r.asked
	r.calls.Unlock()
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, b := range r.attached {
		_ = b.conn.Close()
	}
	return asked
}

func (r *linkedRuntime) restore() {
	r.calls.Lock()
	defer r.calls.Unlock()
	r.down = false
}

// A turn runs on through a cut connection: once the worker answers the
// session has the same turn in flight and the request it asked, the agent
// was sent nothing more, and the turn ends as the agent ends it.
func TestATurnRunsOnThroughACutConnection(t *testing.T) {
	t.Parallel()
	link := &linkedRuntime{}
	s, run, agents := restartOnWorkers(t, link, &recoveringWorkers{}, nil)
	var asked []domain.RunInputRequest
	waitFor(t, "the request after the restart", func() bool {
		asked = s.PendingInputs(run)
		return inFlight(s, run) && len(asked) == 1
	})
	link.cut()
	waitFor(t, "the lost connection", func() bool { return errors.Is(s.acp.openError(run), errKeeperUnreached) })
	link.restore()
	waitFor(t, "the conversation again", func() bool { return s.acp.session(run) != nil })
	if !inFlight(s, run) {
		t.Fatal("the turn the agent still runs is recorded as over")
	}
	var again []domain.RunInputRequest
	waitFor(t, "the request again", func() bool {
		again = s.PendingInputs(run)
		return len(again) == 1
	})
	if again[0].ID != asked[0].ID {
		t.Errorf("the request is %q after the cut, want %q", again[0].ID, asked[0].ID)
	}
	if err := s.ACPAnswer(run, again[0].ID, "allow", nil); err != nil {
		t.Fatal(err)
	}
	items := waitItems(t, s, run, "the turn's own end", turnEnded("end_turn", 1))
	if interrupted(items) || !assistantSaid("permission: allow")(items) {
		t.Errorf("the cut interrupted the turn, or its answer was lost: %+v", items)
	}
	all := link.all()
	if len(all) != agents {
		t.Fatalf("%d agents were started, want %d", len(all), agents)
	}
	if prompts := all[agents-1].wire.prompts(t); len(prompts) != 1 {
		t.Errorf("the agent got %d prompts, want the one the member sent", len(prompts))
	}
}

func (r *linkedRuntime) Signal(ctx context.Context, id runtime.ID, sig syscall.Signal) error {
	if r.drop(&r.missedSignals) {
		return errLinkDown
	}
	return r.acpRuntime.Signal(ctx, id, sig)
}

func (r *linkedRuntime) WorkerSignal(id runtime.ID, sig syscall.Signal) func(context.Context) error {
	return func(ctx context.Context) error { return r.Signal(ctx, id, sig) }
}

func TestWorkerCompletionSurvivesALostSignal(t *testing.T) {
	for _, tc := range []struct {
		sig    syscall.Signal
		status domain.RunStatus
	}{
		{syscall.SIGUSR1, domain.RunCompleted},
		{syscall.SIGUSR2, domain.RunFailed},
	} {
		t.Run(tc.sig.String(), func(t *testing.T) {
			t.Parallel()
			link := &linkedRuntime{missedSignals: 1}
			s, run, _ := restartTaskOnWorkers(t, link, &recoveringWorkers{}, nil, acpmock.PromptWait, domain.LaunchHeadless)
			waitFor(t, "the recovered turn", func() bool { return inFlight(s, run) })
			s.mu.Lock()
			entry := s.runs[run]
			s.mu.Unlock()
			ok := tc.sig == syscall.SIGUSR1
			s.acp.endOneShot(entry, s.acp.current(run), ok, turnEndReport("cancelled"))
			waitFor(t, "completion after a lost signal", func() bool {
				row, err := s.cfg.Store.GetRun(t.Context(), run)
				return err == nil && row.Status == tc.status
			})
			if sent := link.sent(); len(sent) != 1 || sent[0] != tc.sig {
				t.Errorf("sent %v, want only %v", sent, tc.sig)
			}
		})
	}
}

func TestWorkerMessagesWaitUntilAdoptionIsPublished(t *testing.T) {
	entry := &supervised{keeperAdopted: true, agentKeeper: &keeperRecord{}}
	s := &Scheduler{
		runs:             map[domain.RunID]*supervised{"run": entry},
		workerRecovering: map[domain.RunID]bool{"run": true},
	}
	if _, got := s.Reattached("run"); got != collab.Undecided {
		t.Errorf("during adoption: got %v, want Undecided", got)
	}
	delete(s.workerRecovering, "run")
	entry.workerReopening = true
	if _, got := s.Reattached("run"); got != collab.Undecided {
		t.Errorf("during reconnect: got %v, want Undecided", got)
	}
	entry.workerReopening = false
	if _, got := s.Reattached("run"); got != collab.Adopted {
		t.Errorf("published: got %v, want Adopted", got)
	}
}

// A Background session's only turn runs on through a cut connection: its
// agent is not told to carry on beside it, and the session is not ended,
// also when the cut comes while the open that took the agent up is still
// deciding what the session does next.
func TestABackgroundTurnRunsOnThroughACutConnection(t *testing.T) {
	t.Parallel()
	for _, opened := range []bool{true, false} {
		t.Run(fmt.Sprintf("open ended %v", opened), func(t *testing.T) {
			t.Parallel()
			link := &linkedRuntime{}
			s, run, agents := restartTaskOnWorkers(t, link, &recoveringWorkers{}, nil, acpmock.PromptWait, domain.LaunchHeadless)
			waitFor(t, "the turn after the restart", func() bool { return inFlight(s, run) })
			if opened {
				// The open holds the run's op lock to its end.
				s.acp.lockOp(run)()
			}
			link.cut()
			waitFor(t, "the lost connection", func() bool {
				if s.acp.current(run) != nil && errors.Is(s.acp.openError(run), errKeeperUnreached) {
					return true
				}
				if all := link.all(); all[agents-1].exited() {
					t.Fatal("the cut ended the session and its agent")
				}
				return false
			})
			link.restore()
			waitFor(t, "the conversation again", func() bool { return s.acp.session(run) != nil })
			if !inFlight(s, run) {
				t.Fatal("the turn the agent still runs is recorded as over")
			}
			if err := s.ACPCancel(t.Context(), run); err != nil {
				t.Fatal(err)
			}
			items := waitItems(t, s, run, "the turn's own end", turnEnded("cancelled", 1))
			if interrupted(items) {
				t.Errorf("the cut interrupted the turn: %+v", items)
			}
			all := link.all()
			if len(all) != agents {
				t.Fatalf("%d agents were started, want %d", len(all), agents)
			}
			if prompts := all[agents-1].wire.prompts(t); len(prompts) != 1 {
				t.Errorf("the agent got %d prompts, want its task alone", len(prompts))
			}
		})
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
			// The take-up of halted sessions at start, which may come before
			// or after the worker answers, wakes none of them.
			s.takeUpHalted(t.Context())
			if n := link.count(&link.halts); n != tc.want {
				t.Errorf("paused %d times, want %d", n, tc.want)
			}
			if n := link.count(&link.resumes); n != 0 {
				t.Errorf("the sandbox was woken %d times", n)
			}
			link.keptSandbox(t)
			if n := len(link.all()); n != agents {
				t.Errorf("%d agents run, want %d", n, agents)
			}
		})
	}
}

// warmLink is a haltRuntime whose sandboxes only an unhalt wakes, as a
// worker's.
type warmLink struct{ *haltRuntime }

func (warmLink) WarmWakeOnly(runtime.ID) bool { return true }

// A session that slept on a worker with a request keeps it through a
// restart: it is listed as it was asked while the sandbox stays paused, and
// the member's answer alone wakes the sandbox, once, and reaches the agent
// that asked, once.
func TestARequestOfASleepingWorkerSessionIsAnsweredAfterARestart(t *testing.T) {
	t.Parallel()
	e, hr := newWaitEnv(t, time.Hour, true)
	run, cid, request := e.launchAsking(t, hr)
	e.sleepRun(t, run)
	agents, before := len(hr.all()), hr.unhalts.Load()
	s := e.nextOnWorkers(t, run, &recoveringWorkers{}, func(cfg *Config, _ *sidecar) { cfg.Runtime = warmLink{hr} })
	waitFor(t, "the sleeping session's owner", func() bool { return s.Sleep(run).InMemory })
	s.takeUpHalted(t.Context())

	if n := hr.unhalts.Load(); n != before || !hr.Halted(t.Context(), cid) {
		t.Fatalf("the restart woke the sandbox %d times, paused %v", n-before, hr.Halted(t.Context(), cid))
	}
	if pending := s.PendingInputs(run); len(pending) != 1 || pending[0] != request {
		t.Fatalf("the session's record holds %v, want %v", pending, request)
	}
	if shown := s.ACPPending(run); len(shown) != 1 || shown[0].ID != request.ID || shown[0].Title != "rm -rf build" || len(shown[0].Options) != 3 {
		t.Fatalf("a member is shown %+v, want request %s with its title and three options", shown, request.ID)
	}
	if err := s.WakeEnhanced(t.Context(), run, "mail"); !errors.Is(err, errACPBusy) || hr.unhalts.Load() != before {
		t.Fatalf("mail to the waiting session: %v after %d wakes, want it refused as busy", err, hr.unhalts.Load()-before)
	}

	e.sched = s
	if err := e.answer(t, run, request.ID, "allow"); err != nil {
		t.Fatalf("the answer: %v", err)
	}
	if n := int(hr.unhalts.Load()-before) + hr.restores; n != 1 || e.asleep(run) {
		t.Fatalf("the answer woke the sandbox %d times and left the session asleep %v, want one wake", n, e.asleep(run))
	}
	items := waitItems(t, s, run, "the turn that asked", turnEnded("end_turn", 2))
	if n := strings.Count(spoken(items, "assistant"), "permission: allow"); n != 1 || interrupted(items) {
		t.Fatalf("the agent got the answer %d times, want once and its turn whole: %+v", n, items)
	}
	if err := e.answer(t, run, request.ID, "reject"); !errors.Is(err, acphost.ErrAlreadyAnswered) {
		t.Fatalf("a second answer: %v, want it refused as already answered", err)
	}
	if n := len(hr.all()); n != agents {
		t.Errorf("%d agents were started, want %d", n, agents)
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
	link.keptSandbox(t)
	if n := len(link.all()); n != agents {
		t.Errorf("%d agents were started, want %d", n, agents)
	}
	if row, err := s.cfg.Store.GetRun(t.Context(), run); err != nil || row.Status.Terminal() {
		t.Errorf("the session is %+v, %v; want it open", row, err)
	}
	if _, err := os.Stat(s.sidecarPath(run)); err != nil {
		t.Errorf("the session's record: %v", err)
	}
}

func TestStopInterruptedMachineLaunch(t *testing.T) {
	for _, state := range []string{"placing", "placed", "hosted"} {
		t.Run(state, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			e := newTestEnv(t, func(c *Config) {
				c.WorkerSessions = &recoveringWorkers{}
				if state != "hosted" {
					c.Machines = &fakeMachines{}
				}
			})
			r := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "launch", Harness: "fake", Mode: domain.LaunchTUI, Status: domain.RunQueued}
			if state != "hosted" {
				r.ChosenMachine = joinMachine(t, e, domain.HostOn).ID
			}
			db, err := store.OpenDurable(filepath.Join(filepath.Dir(e.cfg.StateDir), "cloudfield.db"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = db.Close() })
			if err = db.CreateRun(ctx, r); err != nil {
				t.Fatal(err)
			}
			if _, err = db.UpdateRunStatus(ctx, r.ID, domain.RunProvisioning, "", "", nil, nil); err != nil {
				t.Fatal(err)
			}
			if err = db.AssignRunToWorkers(ctx, r.ID, time.Now()); err != nil {
				t.Fatal(err)
			}
			gen, err := db.ReserveWorkerGeneration(ctx, r.ID, 0, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			if state == "placed" {
				if err = db.PlaceRunOnWorker(ctx, r.ID, gen, string(r.ChosenMachine), time.Now()); err != nil {
					t.Fatal(err)
				}
			}
			cid, err := e.rt.Create(ctx, runtime.Spec{Name: string(r.ID), Image: "busybox:1.36", Command: []string{"fake-agent"}, TTY: true, CreationKey: string(r.ID)})
			if err != nil {
				t.Fatal(err)
			}
			if err = e.sched.recoverRuns(ctx); err != nil {
				t.Fatal(err)
			}
			if !e.sched.RetainsContainer(ctx, r.ID) {
				t.Error("lost the pending sandbox before the machine answered")
			}
			e.rt.mu.Lock()
			e.rt.destroyErr = errLinkDown
			e.rt.mu.Unlock()
			if err = e.sched.Kill(ctx, r.ID, e.member.ID); err == nil {
				t.Error("stopped without a confirmed release")
			}
			if err = e.sched.DeleteRun(ctx, r.ID, e.member.ID); err == nil {
				t.Error("deleted without a confirmed release")
			}
			if row, readErr := db.GetRun(ctx, r.ID); readErr != nil || row.Status != domain.RunProvisioning {
				t.Fatalf("pending launch = %+v, %v", row, readErr)
			}
			if p, readErr := db.WorkerPlacement(ctx, r.ID); readErr != nil || p.Generation != gen || p.State == store.WorkerUnplaced {
				t.Fatalf("pending placement = %+v, %v", p, readErr)
			}
			if state == "hosted" {
				return
			}
			e.rt.mu.Lock()
			e.rt.destroyErr = nil
			e.rt.destroyHook = func(id runtime.ID) {
				if id != cid {
					t.Errorf("destroy %s, want %s", id, cid)
					return
				}
				if releaseErr := db.UnplaceRun(ctx, r.ID, gen, "released", time.Now()); releaseErr != nil {
					t.Error(releaseErr)
				}
			}
			e.rt.mu.Unlock()
			if err = e.sched.Kill(ctx, r.ID, e.member.ID); err != nil {
				t.Fatal(err)
			}
			if p, readErr := db.WorkerPlacement(ctx, r.ID); readErr != nil || p.State != store.WorkerUnplaced || e.rt.byName(string(r.ID)) != nil {
				t.Fatalf("after stop = %+v, %v; want released", p, readErr)
			}
			if err = e.sched.DeleteRun(ctx, r.ID, e.member.ID); err != nil {
				t.Fatal(err)
			}
		})
	}
}
