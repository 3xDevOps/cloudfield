package workerlifecycle

import (
	"context"
	"errors"
	"fmt"

	"github.com/3xDevOps/cloudfield/internal/artifact"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/workerpoint"
)

// End takes run's sandbox off its worker for good: it stops it, stores it
// whole on this controller and has the worker remove it. It is nil only
// once no worker holds a sandbox of run. After any error the same End goes
// on from what is kept, with the same release: its ID, time and wake are
// those of the session's newest point, which is stored before the release
// begins and does not change while the sandbox is not woken.
func (l *Lifecycle) End(ctx context.Context, run domain.RunID) error {
	p, err := l.cfg.Records.WorkerPlacement(ctx, run)
	if err != nil {
		return err
	}
	if p.State == store.WorkerPlacing {
		finding, settleErr := l.reconcile(ctx, run, newWorkerLists())
		if settleErr != nil {
			return settleErr
		}
		if p = finding.Now; p.State == store.WorkerPlacing {
			return fmt.Errorf("%w: end session %s generation %d: %s", ErrUnsettled, run, p.Generation, finding.Note)
		}
	}
	if p.State == store.WorkerUnplaced {
		return nil
	}
	var stopped error
	if p.State == store.WorkerPlaced {
		// A sandbox that exited and stays up for its checkout is stopped by
		// the release itself. Its point is taken as of one that runs, or is
		// the one kept moments ago.
		if _, stopped = l.Stop(ctx, run); stopped != nil {
			_, live := l.Point(ctx, run, workerpoint.Points.Live)
			stopped = errors.Join(stopped, live)
		}
	}
	point, err := l.newestPoint(ctx, run, p.Generation)
	if err != nil {
		return errors.Join(err, stopped)
	}
	// Its first boot made the checkout readable in the guest, and only a
	// sandbox that booted has a point.
	_, err = l.Release(ctx, run, Work{
		ID: fmt.Sprintf("end-%s-%d-%d", run, p.Generation, point.Wake), At: point.At, Wake: point.Wake, Readable: true,
	})
	return err
}

func (l *Lifecycle) newestPoint(ctx context.Context, run domain.RunID, generation int64) (artifact.Point, error) {
	points, err := l.cfg.Points.StatePoints(ctx, run)
	if err != nil {
		return artifact.Point{}, fmt.Errorf("worker lifecycle: read the points of session %s: %w", run, err)
	}
	if len(points) == 0 || points[0].Generation != generation {
		return artifact.Point{}, fmt.Errorf("%w: nothing is stored of session %s generation %d to release it from", ErrUnsettled, run, generation)
	}
	return points[0], nil
}
