package scheduler

import (
	"context"
	"fmt"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// Only a recorded ordinary end may continue on restart. A terminal row
// alone never authorizes work on a worker.
func (s *Scheduler) recoverWorkerEnd(ctx context.Context, run domain.RunID) error {
	if s.timedTarget() == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.runs[run] != nil || s.pending[run] != nil {
		return nil
	}
	sc, err := s.readSidecar(run)
	if err != nil || sc.Ending == nil || sc.Ending.WorkerEnd == nil {
		return err
	}
	r, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return err
	}
	return s.adoptWorkerEndLocked(ctx, r, sc)
}

func (s *Scheduler) adoptWorkerEndLocked(ctx context.Context, r *domain.Run, sc sidecar) error {
	if s.timedTarget() == nil {
		return store.ErrConflict
	}
	db, run := s.cfg.StatePoints.(*store.DB), r.ID
	end, at := sc.Ending, sc.Ending.WorkerEnd
	// The intent is durable before the final status. An interrupted
	// transition must finish through writeEnd before any worker release.
	committed := r.Status.Terminal() && r.FinishedAt != nil
	pending := (r.Status == domain.RunRunning || r.Status == domain.RunNeedsAttention) && r.FinishedAt == nil
	if sc.RunID != string(run) || sc.WorkspaceID != string(r.WorkspaceID) || sc.HelperHost != "" || sc.TerminalMember != "" ||
		sc.Starting != nil || end.Kind != endKindEnding || end.Step != protocol.SandboxStepRemove || end.Timed != nil ||
		(!committed && !pending) || !end.Outcome.Terminal() || r.Status != end.Outcome && !legalTransition(r.Status, end.Outcome) ||
		r.VMGeneration != at.Generation ||
		at.Generation < 1 || at.Worker == "" || at.Worker == store.WorkersNone {
		return store.ErrConflict
	}
	p, err := db.WorkerPlacement(ctx, run)
	if err != nil {
		return err
	}
	if p.Generation != at.Generation || pending && p.State != store.WorkerPlaced {
		return store.ErrConflict
	}
	switch p.State {
	case store.WorkerPlaced, store.WorkerReleasing:
		if p.Worker != at.Worker || r.Machine != at.Worker || sc.ContainerID == "" {
			return store.ErrConflict
		}
		cid, err := s.cfg.Runtime.FindByCreationKey(ctx, string(run))
		if err != nil {
			return err
		}
		if string(cid) != sc.ContainerID {
			return store.ErrConflict
		}
	case store.WorkerUnplaced:
		// A crash after the confirmed return leaves no remote VM in the
		// runtime. Never send its old ID to a local runtime.
		src, err := db.WorkerReturnOf(ctx, run)
		if err != nil {
			return err
		}
		if r.Machine != store.WorkersNone || src.Worker != at.Worker || src.Generation != at.Generation || src.Digest == ([32]byte{}) ||
			src.Wake == 0 || src.Operation != fmt.Sprintf("end-%s-%d-%d", run, at.Generation, src.Wake) {
			return store.ErrConflict
		}
		sc.ContainerID = ""
	default:
		return store.ErrConflict
	}
	entry := s.adoptEnding(r, sc)
	entry.gone = p.State == store.WorkerUnplaced
	return nil
}
