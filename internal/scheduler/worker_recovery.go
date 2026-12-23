package scheduler

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
)

const (
	// workerRetryInitial and workerRetryMax bound the waits between tries
	// to take up a session whose worker did not answer.
	workerRetryInitial = time.Second
	workerRetryMax     = 30 * time.Second
	// workerProofTimeout bounds what one try asks a worker.
	workerProofTimeout = 30 * time.Second
)

// errWorkerLeft ends the tries to take a session up: it stays as its
// record has it.
var errWorkerLeft = errors.New("the session is left as its record has it")

// workerRecovery takes up one session on workers after a restart. Its
// worker connects in its own time, so each try first proves the sandbox,
// its generation and its agent, and a try that proves nothing changes
// nothing. No try destroys a sandbox or ends a session.
type workerRecovery struct {
	s   *Scheduler
	run domain.RunID
	// taken is the owner a try installed.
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
			s.goMove(func() { w.retry(s.superCtx, placements, slots) })
		}
	}
}

func (w *workerRecovery) retry(ctx context.Context, placements WorkerPlacements, slots chan struct{}) {
	wait, said := cmp.Or(w.s.cfg.workerRetry, workerRetryInitial), ""
	for {
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			return
		}
		err := w.try(ctx, placements)
		<-slots
		switch {
		case ctx.Err() != nil:
			return
		case err == nil:
			slog.Info("scheduler: recovery: took up a session on a worker", "run", w.run)
			return
		case errors.Is(err, errWorkerLeft):
			slog.Info("scheduler: recovery: a session on a worker is not taken up", "run", w.run, "reason", err)
			return
		case err.Error() != said:
			said = err.Error()
			slog.Warn("scheduler: recovery: a session on a worker is not taken up yet; trying again", "run", w.run, "error", err)
		}
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return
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
	// Each of these goes on from a step that may remove the sandbox.
	if sc.RunID != string(r.ID) || sc.ContainerID == "" || sc.Ending != nil || sc.DestroyPending || sc.ExitObserved ||
		sc.Starting != nil || sc.AccountSwap != nil || sc.Retained || sc.RetainedUntil != nil || sc.HelperHost != "" {
		return fmt.Errorf("%w: a step of its start, move or end was under way", errWorkerLeft)
	}
	cid := runtime.ID(sc.ContainerID)
	agent := sc.AgentExec
	if sc.Paused || sc.AsleepSince != nil {
		// A held guest answers nothing about its agent; its wake asks.
		agent = nil
	}
	if err = w.prove(ctx, placements, cid, sc.AsleepSince != nil, agent); err != nil {
		return err
	}
	defer s.noteRecoveredConfinement(ctx, r.ID)()
	if sc.AsleepSince != nil {
		s.installAsleep(r, sc, true)
		return nil
	}
	s.attachAndSupervise(ctx, r, sc, cid)
	s.mu.Lock()
	w.taken = s.runs[r.ID]
	s.mu.Unlock()
	if w.taken == nil {
		return errors.New("its sandbox was not attached to")
	}
	return w.reopen(ctx, placements)
}

// prove is nil only when the worker the session's record names answers, at
// the same generation before and after, that the sandbox cid runs, that it
// is paused when asleep is set, and whether agent, if any, still runs.
func (w *workerRecovery) prove(ctx context.Context, placements WorkerPlacements, cid runtime.ID, asleep bool, agent *runtime.ExecIdentity) error {
	ctx, cancel := context.WithTimeout(ctx, workerProofTimeout)
	defer cancel()
	worker, generation, err := placements.Placed(ctx, w.run)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return fmt.Errorf("%w: it is not on workers", errWorkerLeft)
	case err != nil:
		return err
	case worker == "":
		return errors.New("no worker holds its sandbox now")
	}
	info, err := w.s.cfg.Runtime.Inspect(ctx, cid)
	if err != nil {
		return fmt.Errorf("inspect its sandbox on worker %s: %w", worker, err)
	}
	if info.Exited {
		return fmt.Errorf("%w: its sandbox on worker %s exited with code %d while no server ran", errWorkerLeft, worker, info.ExitCode)
	}
	if asleep {
		if vms, ok := w.s.cfg.Runtime.(runtime.HaltRuntime); !ok || !vms.Halted(ctx, cid) {
			return fmt.Errorf("it sleeps, and worker %s does not show its sandbox paused", worker)
		}
	}
	if managed, ok := w.s.cfg.Runtime.(runtime.ManagedExecRuntime); ok && agent != nil {
		if _, err = managed.RecoverExec(ctx, *agent); w.s.unproved(err) || ctx.Err() != nil {
			return fmt.Errorf("ask worker %s about its agent: %w", worker, errors.Join(err, ctx.Err()))
		}
	}
	now, at, err := placements.Placed(ctx, w.run)
	if err != nil {
		return err
	}
	if now != worker || at != generation {
		return fmt.Errorf("its sandbox went from worker %s at generation %d to worker %q at generation %d", worker, generation, now, at)
	}
	return nil
}

// reopen opens the conversation again when the worker went out of reach
// between the proof and the open. The agent was not started again then, so
// the one it had may still run.
func (w *workerRecovery) reopen(ctx context.Context, placements WorkerPlacements) error {
	s, d := w.s, w.s.acp
	if !errors.Is(d.openError(w.run), errKeeperUnreached) {
		return nil
	}
	s.mu.Lock()
	cid, agent := w.taken.containerID, w.taken.agentExec
	s.mu.Unlock()
	if err := w.prove(ctx, placements, cid, false, agent); err != nil {
		return err
	}
	defer d.lockOp(w.run)()
	s.mu.Lock()
	e := w.taken
	current := s.runs[w.run] == e && e.containerID == cid && !e.paused && !e.sleeping && e.asleepSince.IsZero() && !e.killRequested && !e.finalizing && e.end == nil
	s.mu.Unlock()
	// A person may have opened it, or it may sleep or end, since.
	if !current || !errors.Is(d.openError(w.run), errKeeperUnreached) {
		return nil
	}
	d.connectLocked(ctx, e, openRestore)
	if err := d.openError(w.run); errors.Is(err, errKeeperUnreached) {
		return err
	}
	return nil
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
