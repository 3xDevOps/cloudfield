package workerlifecycle

import (
	"context"
	"errors"
	"fmt"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// End takes run's sandbox off its worker for good: it stops it, stores it
// whole on this controller and has the worker remove it. It is nil only
// once no worker holds a sandbox of run. After any error the same End goes
// on from what is kept.
//
// The release begins only once the stopped sandbox's state disk is stored
// as a point at the wake its worker lists it at. The release is of that
// point: its ID, time and wake are the same at every attempt, also after a
// restart of this controller.
func (l *Lifecycle) End(ctx context.Context, run domain.RunID) error {
	p, err := l.cfg.Records.WorkerPlacement(ctx, run)
	if err != nil {
		return err
	}
	note := ""
	if p.State == store.WorkerPlacing {
		finding, settleErr := l.reconcile(ctx, run, newWorkerLists())
		if settleErr != nil {
			return settleErr
		}
		note = finding.Note
	}
	ctx, release, err := l.hold(ctx, run)
	if err != nil {
		return err
	}
	defer release()
	if p, err = l.cfg.Records.WorkerPlacement(ctx, run); err != nil {
		return err
	}
	switch p.State {
	case store.WorkerUnplaced:
		return nil
	case store.WorkerPlacing:
		return l.unasked(ctx, run, p, note)
	}
	var discardErr error
	if p.State != store.WorkerReleasing {
		var gone bool
		if gone, discardErr = l.discardUnstarted(ctx, run, p); gone {
			return discardErr
		}
	}
	return l.endPlaced(ctx, run, p, discardErr)
}

// FinishTerminalReturn retries local cleanup after the worker's confirmed
// return. It cannot start a release or send anything to the worker.
func (l *Lifecycle) FinishTerminalReturn(ctx context.Context, run domain.RunID, worker string, generation int64) error {
	return l.endTerminal(ctx, run, worker, generation, true)
}

// endTerminal never reconciles a create or discards an unstarted sandbox.
// Only the ordinary release of this exact generation can satisfy the call.
func (l *Lifecycle) endTerminal(ctx context.Context, run domain.RunID, worker string, generation int64, returnedOnly bool) error {
	if run == "" || worker == "" || generation < 1 || l.cfg.BeforeRelease == nil {
		return ErrRefused
	}
	ctx, release, err := l.hold(ctx, run)
	if err != nil {
		return err
	}
	defer release()
	row, err := l.cfg.DB.GetRun(ctx, run)
	if err != nil {
		return err
	}
	if !row.Status.Terminal() || row.FinishedAt == nil || row.VMGeneration != generation || len(row.Extras) != 0 {
		return ErrRefused
	}
	p, err := l.cfg.Records.WorkerPlacement(ctx, run)
	if err != nil {
		return err
	}
	if p.Generation != generation {
		return ErrRefused
	}
	if p.State == store.WorkerUnplaced {
		src, err := l.cfg.Records.WorkerReturnOf(ctx, run)
		if err != nil {
			return err
		}
		if src.Generation != generation || src.Worker != worker || src.Operation != endID(run, generation, src.Wake) {
			return ErrRefused
		}
		op, answer, err := l.cfg.Kept.Delivered(src.Operation)
		if err != nil {
			return err
		}
		q := op.Request
		if op.Frozen != nil || op.Wake != src.Wake || q.Run != run || q.Generation != generation || q.Worker != worker ||
			q.Team != l.cfg.Scope.Team || q.Controller != l.cfg.Scope.Controller || answer.OperationDigest != src.Digest {
			return ErrRefused
		}
		return l.cfg.Released(ctx, run, generation)
	}
	if returnedOnly || p.Worker != worker || row.Machine != worker || (p.State != store.WorkerPlaced && p.State != store.WorkerReleasing) {
		return ErrRefused
	}
	if p.State == store.WorkerReleasing {
		// A paused capture may be waiting for its own approval, even
		// before there is a stored operation to distinguish the two.
		last, state, err := l.cfg.Records.WorkerCallStatus(ctx, run, generation)
		if err != nil {
			return err
		}
		if last.Op != "stop" || state != store.HostOpDone && state != store.HostOpRefused && state != store.HostOpFailed {
			return ErrRefused
		}
	}
	return l.endPlaced(ctx, run, p, nil)
}

func endID(run domain.RunID, generation int64, wake uint64) string {
	return fmt.Sprintf("end-%s-%d-%d", run, generation, wake)
}

func (l *Lifecycle) endPlaced(ctx context.Context, run domain.RunID, p store.WorkerPlacement, discardErr error) error {
	var point artifact.Point
	var err error
	if p.State == store.WorkerReleasing {
		point, err = l.newestPoint(ctx, run, p.Generation)
	} else {
		point, err = l.finish(ctx, run, p)
	}
	if err != nil {
		return errors.Join(err, discardErr)
	}
	// Only a sandbox that booted has a point, and its first boot made the
	// checkout readable in the guest.
	_, err = l.release(ctx, run, Work{
		ID: endID(run, p.Generation, point.Wake), At: point.At, Wake: point.Wake, Readable: true,
	})
	return err
}

// unasked unplaces a session whose create never left this controller: one
// that was prepared for no worker, or whose worker discards what was staged
// for it. Its caller holds run, and only the holder sends a create. Any
// other create stays placing.
func (l *Lifecycle) unasked(ctx context.Context, run domain.RunID, p store.WorkerPlacement, note string) error {
	r, reserved, err := l.cfg.Placer.Reservation(string(run), p.Generation)
	if err != nil {
		return err
	}
	if reserved && r.Create.State != "" {
		return fmt.Errorf("%w: end session %s generation %d: %s", ErrUnsettled, run, p.Generation, note)
	}
	if reserved {
		// Closed first, so that none leaves after the worker discarded, and
		// its room is free also where that worker cannot be reached.
		if r, err = l.cfg.Placer.Abandon(ctx, string(run), p.Generation); err != nil {
			return err
		}
	}
	if reserved && r.Worker != "" {
		if err = l.cfg.Unstage(ctx, run, r); err != nil {
			return fmt.Errorf("%w: discard what was staged for session %s generation %d: %w", ErrUnsettled, run, p.Generation, err)
		}
	}
	return l.cfg.Records.UnplaceRun(ctx, run, p.Generation, CauseNotMade, l.cfg.Now())
}

// GiveBack makes run this server's own session again. It is refused unless
// no worker ever made a sandbox of it and none can still: its create was
// never sent, or the worker refused it.
func (l *Lifecycle) GiveBack(ctx context.Context, run domain.RunID) error {
	ctx, release, err := l.hold(ctx, run)
	if err != nil {
		return err
	}
	defer release()
	p, err := l.cfg.Records.WorkerPlacement(ctx, run)
	if err != nil {
		return err
	}
	if p.State == store.WorkerPlacing {
		if err = l.unasked(ctx, run, p, "its create may have made a sandbox"); err != nil {
			return err
		}
	} else if p.State != store.WorkerUnplaced {
		return fmt.Errorf("%w: session %s is %s", ErrState, run, p.State)
	}
	return l.cfg.Records.ReturnRunToServer(ctx, run, l.cfg.Now())
}

// finish stops run's sandbox and stores its state disk at the wake it
// stopped at. A stop may itself wake a sandbox that was frozen, so the wake
// is the one its worker lists afterwards, never one known before.
func (l *Lifecycle) finish(ctx context.Context, run domain.RunID, p store.WorkerPlacement) (artifact.Point, error) {
	none := artifact.Point{}
	// Until a call with no answer is answered, the session's record takes
	// that call alone: it is asked again, whatever it was, before the stop.
	last, state, err := l.cfg.Records.WorkerCallStatus(ctx, run, p.Generation)
	if err != nil {
		return none, err
	}
	if last.Op != "stop" && (state == store.HostOpSent || state == store.HostOpInterrupted) {
		if _, err = l.call(ctx, run, last.Op); err != nil && !errors.Is(err, ErrRefused) {
			return none, err
		}
	}
	// A worker that refuses the stop, of a sandbox that is off, still lists it.
	_, stopErr := l.call(ctx, run, "stop")
	if stopErr != nil && !errors.Is(stopErr, ErrRefused) {
		return none, stopErr
	}
	worker, err := l.reach(ctx, p.Worker)
	if err != nil {
		return none, err
	}
	reply, err := worker.List(ctx)
	if err != nil {
		return none, fmt.Errorf("%w: list worker %s: %w", ErrUnsettled, p.Worker, err)
	}
	for _, vm := range reply.GetVms() {
		if vm.GetRunId() != string(run) || vm.GetGeneration() != p.Generation {
			continue
		}
		if !vm.GetExited() || vm.GetWake() == 0 {
			break
		}
		if err = l.cfg.Ended(ctx, run, p.Generation); err != nil {
			return none, fmt.Errorf("%w: stop the streams of session %s generation %d: %w", ErrUnsettled, run, p.Generation, err)
		}
		s, sessionErr := l.session(ctx, run, p)
		if sessionErr != nil {
			return none, sessionErr
		}
		return l.points.Finished(ctx, s, vm.GetWake())
	}
	return none, errors.Join(fmt.Errorf("%w: worker %s does not list the sandbox of session %s generation %d as stopped", ErrUnsettled, p.Worker, run, p.Generation), stopErr)
}

// discardUnstarted has run's worker remove a sandbox that was made and
// never started, of which there is nothing to store and which it releases
// to nobody. The worker decides from its own record: one that may have
// started is refused, and is stopped and released.
func (l *Lifecycle) discardUnstarted(ctx context.Context, run domain.RunID, p store.WorkerPlacement) (gone bool, err error) {
	r, ok, err := l.cfg.Placer.Reservation(string(run), p.Generation)
	if err != nil || !ok || r.Worker != p.Worker || r.Boot.State == hostcall.StatusDone {
		return false, err
	}
	if err = l.cfg.Unstage(ctx, run, r); err != nil {
		return false, fmt.Errorf("worker lifecycle: discard the sandbox of session %s generation %d, whose first boot is not recorded: %w", run, p.Generation, err)
	}
	if err = l.cfg.Records.UnplaceUnstartedRun(ctx, run, p.Generation, CauseNotStarted, l.cfg.Now()); err != nil {
		return true, err
	}
	return true, l.cfg.Released(ctx, run, p.Generation)
}

// newestPoint is the point a release under way is of.
func (l *Lifecycle) newestPoint(ctx context.Context, run domain.RunID, generation int64) (artifact.Point, error) {
	points, err := l.cfg.Points.StatePoints(ctx, run)
	if err != nil {
		return artifact.Point{}, fmt.Errorf("worker lifecycle: read the points of session %s: %w", run, err)
	}
	if len(points) == 0 || points[0].Generation != generation || points[0].Live {
		return artifact.Point{}, fmt.Errorf("%w: no stopped point is stored of session %s generation %d to release it from", ErrUnsettled, run, generation)
	}
	return points[0], nil
}
