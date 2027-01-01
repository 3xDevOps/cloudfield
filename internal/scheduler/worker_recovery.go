package scheduler

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

const (
	// workerRetryInitial and workerRetryMax bound the waits between tries
	// to take up a session whose worker did not answer.
	workerRetryInitial = time.Second
	workerRetryMax     = 30 * time.Second
	// workerProofTimeout bounds what one try asks a worker.
	workerProofTimeout = 30 * time.Second
	// workerSettled is how long a conversation opened again must last for
	// the next loss of its worker to be a new one.
	workerSettled = time.Minute
)

// errWorkerLeft ends the tries to take a session up: it stays as its
// record has it.
var errWorkerLeft = errors.New("the session is left as its record has it")

type workerEnd struct {
	Worker     string `json:"worker"`
	Generation int64  `json:"generation"`
}

type workerEndFinisher interface {
	FinishWorkerEnd(context.Context, domain.RunID, string, int64) error
}

// workerRecovery takes up one session on workers after a restart, or its
// conversation after its worker went out of reach. The worker connects in
// its own time, so each try first proves the sandbox, its generation and
// its agent, and a try that proves nothing changes nothing. No try destroys
// a sandbox or ends a session.
type workerRecovery struct {
	s   *Scheduler
	run domain.RunID
	// taken is the owner whose conversation is opened again; nil has a try
	// take the session up.
	taken *supervised
}

// recoverOnWorkers starts taking up the sessions of active that are on
// workers, runRecoveryConcurrency at once, and does not wait for them.
func (s *Scheduler) recoverOnWorkers(active []*domain.Run) {
	placements, ok := s.cfg.WorkerSessions.(WorkerPlacements)
	if !ok {
		return
	}
	slots := make(chan struct{}, runRecoveryConcurrency)
	for _, r := range active {
		if elsewhere(r) && !r.Spare {
			w := &workerRecovery{s: s, run: r.ID}
			s.mu.Lock()
			if s.workerRecovering == nil {
				s.workerRecovering = make(map[domain.RunID]bool)
			}
			s.workerRecovering[r.ID] = true
			s.mu.Unlock()
			s.goMove(func() {
				w.retry(s.superCtx, placements, slots)
				s.mu.Lock()
				delete(s.workerRecovering, w.run)
				s.mu.Unlock()
			})
		}
	}
}

// retryCompletion waits outside the run's operation lock so a stop or
// move can proceed while the worker is away. send names only the old VM.
func (d *acpDriver) retryCompletion(entry *supervised, r *acpRun, cid runtime.ID, send func(context.Context) error, err error) {
	s := d.s
	s.goMove(func() {
		wait := cmp.Or(s.cfg.workerRetry, workerRetryInitial)
		for err != nil && !errors.Is(err, runtime.ErrNotFound) && !errors.Is(err, guest.ErrVMNotRunning) {
			slog.Warn("scheduler: retry the background run's completion", "run", entry.runID, "error", err, "after", wait)
			select {
			case <-s.superCtx.Done():
				return
			case <-time.After(wait):
			}
			unlock := d.lockOp(entry.runID)
			s.mu.Lock()
			owned := s.runs[entry.runID] == entry && entry.containerID == cid && !entry.killRequested && !entry.finalizing && entry.end == nil && !entry.moving
			s.mu.Unlock()
			if now := d.current(entry.runID); !owned || now != nil && now != r || s.superCtx.Err() != nil {
				unlock()
				return
			}
			ctx, cancel := context.WithTimeout(s.superCtx, workerProofTimeout)
			err = send(ctx)
			cancel()
			unlock()
			wait = min(2*wait, workerRetryMax)
		}
	})
}

// reopenOnWorker starts opening entry's conversation again once its worker
// answers, unless that is under way.
func (s *Scheduler) reopenOnWorker(entry *supervised) {
	placements, ok := s.cfg.WorkerSessions.(WorkerPlacements)
	if !ok {
		return
	}
	s.mu.Lock()
	if entry.workerReopening {
		s.mu.Unlock()
		return
	}
	entry.workerReopening = true
	// A conversation that ends as soon as it is opened is opened less often.
	if time.Since(entry.workerReopened) > workerSettled {
		entry.workerReopenWait = 0
	} else {
		entry.workerReopenWait = min(max(2*entry.workerReopenWait, workerRetryInitial), workerRetryMax)
	}
	wait := entry.workerReopenWait
	s.mu.Unlock()
	s.goMove(func() {
		opened := false
		select {
		case <-time.After(wait):
			w := &workerRecovery{s: s, run: entry.runID, taken: entry}
			opened = w.retry(s.superCtx, placements, make(chan struct{}, 1))
		case <-s.superCtx.Done():
		}
		s.mu.Lock()
		entry.workerReopening = false
		if opened {
			entry.workerReopened = time.Now()
		}
		s.mu.Unlock()
		// The worker may have gone out of reach again before the mark went.
		if opened && errors.Is(s.acp.openError(entry.runID), errKeeperUnreached) {
			s.reopenOnWorker(entry)
		}
	})
}

// retry tries until one succeeds, which it reports, or none can.
func (w *workerRecovery) retry(ctx context.Context, placements WorkerPlacements, slots chan struct{}) bool {
	wait, said := cmp.Or(w.s.cfg.workerRetry, workerRetryInitial), ""
	for {
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			return false
		}
		err := w.try(ctx, placements)
		<-slots
		switch {
		case ctx.Err() != nil:
			return false
		case err == nil:
			slog.Info("scheduler: recovery: took up a session on a worker", "run", w.run)
			return true
		case errors.Is(err, errWorkerLeft):
			slog.Info("scheduler: recovery: a session on a worker is not taken up", "run", w.run, "reason", err)
			return false
		case err.Error() != said:
			said = err.Error()
			slog.Warn("scheduler: recovery: a session on a worker is not taken up yet; trying again", "run", w.run, "error", err)
		}
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return false
		}
		wait = min(2*wait, workerRetryMax)
	}
}

func (w *workerRecovery) try(ctx context.Context, placements WorkerPlacements) error {
	s := w.s
	if w.taken != nil {
		return w.reopen(ctx, placements)
	}
	r, err := s.cfg.Store.GetRun(ctx, w.run)
	if errors.Is(err, store.ErrNotFound) {
		return errWorkerLeft
	}
	if err != nil {
		return err
	}
	s.mu.Lock()
	owned := s.runs[r.ID] != nil || s.pending[r.ID] != nil
	s.mu.Unlock()
	if owned || !elsewhere(r) || r.Status != domain.RunRunning && r.Status != domain.RunNeedsAttention {
		return fmt.Errorf("%w: it is %s, and owned %v", errWorkerLeft, r.Status, owned)
	}
	sc, err := s.readSidecar(r.ID)
	if err != nil {
		return fmt.Errorf("%w: %w", errWorkerLeft, err)
	}
	if sc.Ending != nil && sc.Ending.WorkerEnd != nil && s.timedTarget() != nil {
		return s.recoverWorkerEnd(ctx, r.ID)
	}
	if sc.Ending != nil && sc.Ending.WorkerGit != nil {
		i := sc.Ending.WorkerGit.Intent
		if sc.RunID != string(r.ID) || sc.WorkspaceID != string(r.WorkspaceID) || sc.ContainerID == "" ||
			sc.DestroyPending || sc.Starting != nil || sc.AccountSwap != nil || sc.HelperHost != "" ||
			i.Run != r.ID || i.Worker != "" && (i.Worker != r.Machine || i.Generation != r.VMGeneration) {
			return errWorkerLeft
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.runs[r.ID] == nil && s.pending[r.ID] == nil {
			s.adoptEnding(r, sc)
		}
		return nil
	}
	asleep := sc.AsleepSince != nil
	// Each of these goes on from a step that may remove the sandbox.
	if sc.RunID != string(r.ID) || sc.DestroyPending || sc.ExitObserved ||
		sc.Starting != nil || sc.AccountSwap != nil || sc.Retained || sc.RetainedUntil != nil || sc.HelperHost != "" || asleep && sc.KillRequested {
		return fmt.Errorf("%w: a step of its start, move or end was under way", errWorkerLeft)
	}
	if sc.Ending != nil {
		if !asleep || sc.ContainerID == "" || sc.Ending.Kind != endKindReleasing || sc.Ending.Timed == nil || sc.Ending.Timed.Worker == nil {
			return errWorkerLeft
		}
		i := sc.Ending.Timed.Worker.Intent
		if i.Run != r.ID || i.Generation != r.VMGeneration || (r.Machine != i.Worker && r.Machine != store.WorkersNone) {
			return errWorkerLeft
		}
		s.mu.Lock()
		if s.runs[r.ID] == nil && s.pending[r.ID] == nil {
			s.adoptEnding(r, sc)
		}
		s.mu.Unlock()
		return nil
	}
	if sc.ContainerID == "" {
		if r.SandboxReleasedAt != nil && r.Machine == store.WorkersNone && s.recoverNoSandbox(ctx, r, &sc) {
			return nil
		}
		return errWorkerLeft
	}
	cid := runtime.ID(sc.ContainerID)
	agent := sc.AgentExec
	if sc.Paused || asleep {
		// A held guest answers nothing about its agent; its wake asks.
		agent = nil
	}
	held, err := w.prove(ctx, placements, cid, agent)
	if err != nil {
		return err
	}
	defer s.noteRecoveredConfinement(ctx, r.ID)()
	if asleep {
		return w.keepAsleep(ctx, placements, r, sc, held)
	}
	s.attachAndSupervise(ctx, r, sc, cid)
	s.mu.Lock()
	taken := s.runs[r.ID] != nil
	s.mu.Unlock()
	if !taken {
		return errors.New("its sandbox was not attached to")
	}
	// The server's initial terminal recovery may have run before this
	// session had an owner.
	termCtx, cancel := context.WithTimeout(ctx, recoveryStepTimeout)
	defer cancel()
	if err := s.RecoverDevelopmentTerminals(termCtx, r.ID); err != nil {
		slog.Warn("scheduler: recovery: session terminals unavailable", "run", r.ID, "error", err)
	}
	return nil
}

// sandboxOn is the worker and generation a proof was given for.
type sandboxOn struct {
	worker     string
	generation int64
}

// prove answers where the sandbox cid runs. Its worker must say so while the
// session's record names the same worker and generation before and after,
// and must say whether agent, if any, still runs.
func (w *workerRecovery) prove(ctx context.Context, placements WorkerPlacements, cid runtime.ID, agent *runtime.ExecIdentity) (sandboxOn, error) {
	ctx, cancel := context.WithTimeout(ctx, workerProofTimeout)
	defer cancel()
	worker, generation, err := placements.Placed(ctx, w.run)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return sandboxOn{}, fmt.Errorf("%w: it is not on workers", errWorkerLeft)
	case err != nil:
		return sandboxOn{}, err
	case worker == "":
		return sandboxOn{}, errors.New("no worker holds its sandbox now")
	}
	info, err := w.s.cfg.Runtime.Inspect(ctx, cid)
	if err != nil {
		return sandboxOn{}, fmt.Errorf("inspect its sandbox on worker %s: %w", worker, err)
	}
	if info.Exited {
		return sandboxOn{}, fmt.Errorf("%w: its sandbox on worker %s exited with code %d while no server ran", errWorkerLeft, worker, info.ExitCode)
	}
	if managed, ok := w.s.cfg.Runtime.(runtime.ManagedExecRuntime); ok && agent != nil {
		if _, err = managed.RecoverExec(ctx, *agent); unproved(err) || ctx.Err() != nil {
			return sandboxOn{}, fmt.Errorf("ask worker %s about its agent: %w", worker, errors.Join(err, ctx.Err()))
		}
	}
	held := sandboxOn{worker, generation}
	return held, w.stillOn(ctx, placements, held)
}

// stillOn is nil while the session's record names held.
func (w *workerRecovery) stillOn(ctx context.Context, placements WorkerPlacements, held sandboxOn) error {
	worker, generation, err := placements.Placed(ctx, w.run)
	if err != nil {
		return err
	}
	if now := (sandboxOn{worker, generation}); now != held {
		return fmt.Errorf("its sandbox went from worker %s at generation %d to worker %q at generation %d", held.worker, held.generation, worker, generation)
	}
	return nil
}

// keepAsleep takes up a session that sleeps, paused on held. The last
// server's pause may never have reached the worker, or a wake may have
// landed unanswered, so one not shown paused is paused again. The owner's
// lifecycle is held throughout: a wake waits, and finds no owner when this
// fails.
func (w *workerRecovery) keepAsleep(ctx context.Context, placements WorkerPlacements, r *domain.Run, sc sidecar, held sandboxOn) (err error) {
	s, cid := w.s, runtime.ID(sc.ContainerID)
	vms, ok := s.cfg.Runtime.(runtime.HaltRuntime)
	if !ok {
		return fmt.Errorf("%w: it sleeps, and this server's runtime pauses no sandbox", errWorkerLeft)
	}
	entry := s.installAsleep(r, sc, false, true)
	if entry == nil {
		return errWorkerLeft
	}
	defer entry.lifecycleMu.Unlock()
	defer func() {
		if err != nil {
			s.letGoOfRecovery(entry)
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, workerProofTimeout)
	defer cancel()
	if !vms.Halted(ctx, cid) {
		if err = w.stillOn(ctx, placements, held); err != nil {
			return err
		}
		if err = vms.Halt(ctx, cid); err != nil {
			return fmt.Errorf("pause it again on worker %s: %w", held.worker, err)
		}
		if !vms.Halted(ctx, cid) {
			return fmt.Errorf("worker %s does not show it paused", held.worker)
		}
	}
	if err = w.stillOn(ctx, placements, held); err != nil {
		return err
	}
	s.mu.Lock()
	entry.asleepRunning, entry.asleepHalted, entry.asleepOnWorker = true, true, true
	s.mu.Unlock()
	return nil
}

// reopen opens the conversation again when its worker went out of reach.
// The agent was not started again then, so the one it had may still run.
func (w *workerRecovery) reopen(ctx context.Context, placements WorkerPlacements) error {
	d := w.s.acp
	cid, agent, err := w.owes()
	if err != nil || cid == "" {
		return err
	}
	if _, err = w.prove(ctx, placements, cid, agent); err != nil {
		return err
	}
	defer d.lockOp(w.run)()
	// A person may have opened it, or it may sleep or end, since.
	now, _, err := w.owes()
	if err != nil || now == "" {
		return err
	}
	if now != cid {
		return errors.New("its sandbox changed")
	}
	defer d.needGuest(w.taken)()
	d.connectLocked(ctx, w.taken, openRestore)
	if err = d.openError(w.run); errors.Is(err, errKeeperUnreached) {
		return err
	}
	return nil
}

// owes is the sandbox and agent of a conversation still to be opened again,
// no sandbox once it is open, and errWorkerLeft when its session is no
// longer one a server opens on its own.
func (w *workerRecovery) owes() (runtime.ID, *runtime.ExecIdentity, error) {
	if !errors.Is(w.s.acp.openError(w.run), errKeeperUnreached) {
		return "", nil, nil
	}
	w.s.mu.Lock()
	defer w.s.mu.Unlock()
	e := w.taken
	if w.s.runs[w.run] != e || e.paused || e.sleeping || !e.asleepSince.IsZero() || e.killRequested || e.finalizing || e.end != nil || e.containerID == "" {
		return "", nil, fmt.Errorf("%w: it sleeps, ends or was opened elsewhere", errWorkerLeft)
	}
	return e.containerID, e.agentExec, nil
}

// letGoOfRecovery drops the owner a try to take up a session on a worker
// installed. Its sandbox and record stay for the next try. The caller holds
// entry.lifecycleMu.
func (s *Scheduler) letGoOfRecovery(entry *supervised) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.runs[entry.runID] != entry {
		return
	}
	s.closeDone(entry)
	delete(s.runs, entry.runID)
	s.syncRunUserReservationsLocked()
}
