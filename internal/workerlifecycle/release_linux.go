package workerlifecycle

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/3xDevOps/cloudfield/internal/artifact"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/workerpoint"
	"github.com/3xDevOps/cloudfield/internal/workerrecovery"
	"github.com/3xDevOps/cloudfield/internal/workerrelease"
)

// Work is what the controller's own records say of the work it did on a
// session's checkout before a release. Every field is set, chosen once
// for the sandbox and given again on every retry (workerpoint.Stored).
type Work struct {
	// ID tells the release from every other.
	ID string
	// At is the capture time: that of the point Stop returned for the
	// sandbox, where there is one.
	At time.Time
	// Wake is the wake of the sandbox at which that work was done.
	Wake uint64
	// Readable says whether a guest could read the checkout.
	Readable bool
}

// Release stores run's stopped sandbox whole on this controller and has
// its worker remove it. The session is Releasing from before the worker is
// asked until the worker's confirmation is kept, and unplaced only then.
//
// Any error leaves the session releasing, or placed where the create kept
// for it could not be read, with its sandbox taken to be on the worker
// still: the same
// Release, with the same Work, goes on from what was kept. No error, no
// silence and no time passed unplaces a session.
func (l *Lifecycle) Release(ctx context.Context, run domain.RunID, work Work) (workerrelease.Confirmation, error) {
	none := workerrelease.Confirmation{}
	ctx, release, err := l.hold(ctx, run)
	if err != nil {
		return none, err
	}
	defer release()
	p, err := l.cfg.Records.WorkerPlacement(ctx, run)
	if err != nil {
		return none, err
	}
	if (p.State != store.WorkerPlaced && p.State != store.WorkerReleasing) || p.Worker == "" || p.Generation < 1 {
		return none, fmt.Errorf("%w: session %s is %s", ErrState, run, p.State)
	}
	s, err := l.session(run, p)
	if err != nil {
		return none, err
	}
	admitted, err := l.cfg.Admitted(ctx, run, p.Generation)
	if err != nil {
		return none, fmt.Errorf("worker lifecycle: the create kept for session %s generation %d: %w", run, p.Generation, err)
	}
	if err = l.cfg.Records.BeginWorkerRelease(ctx, run, p.Generation, l.cfg.Now()); err != nil {
		return none, err
	}
	confirmation, err := l.points.Release(ctx, s, workerpoint.Stored{
		ID: work.ID, Admitted: admitted, At: work.At, Wake: work.Wake, Readable: work.Readable,
		DB: l.cfg.DB, Objects: l.cfg.Objects, Kept: l.cfg.Kept,
		Send: func(sendCtx context.Context, op workerrelease.Operation) (workerrelease.Confirmation, error) {
			worker, reachErr := l.reach(sendCtx, p.Worker)
			if reachErr != nil {
				return workerrelease.Confirmation{}, reachErr
			}
			return worker.Release(sendCtx, op)
		},
	})
	if err != nil {
		return none, err
	}
	if err = l.cfg.Records.UnplaceRun(ctx, run, p.Generation, CauseReleased, l.cfg.Now()); err != nil {
		return none, fmt.Errorf("worker lifecycle: record the confirmed release of session %s generation %d: %w", run, p.Generation, err)
	}
	return confirmation, nil
}

// Replace restores run, whose worker is lost, on the machine its
// Replacement names and hands the session over to it: the new sandbox is
// up with its agent held (workerreplace.Replacement.Replace). It begins
// only on the proof that the worker is lost and fenced, which the
// replacement asks for again before it hands the session over. A worker
// that does not answer is not lost.
//
// After an error that does not wrap workerreplace.ErrUnknown the session
// is where it was.
func (l *Lifecycle) Replace(ctx context.Context, run domain.RunID) (artifact.Point, error) {
	ctx, release, err := l.hold(ctx, run)
	if err != nil {
		return artifact.Point{}, err
	}
	defer release()
	p, err := l.placed(ctx, run)
	if err != nil {
		return artifact.Point{}, err
	}
	src := workerrecovery.Session{Team: l.cfg.Scope.Team, Worker: p.Worker, Run: run, Generation: p.Generation}
	lostAt, err := l.cfg.Lost(ctx, src)
	if err == nil && lostAt.IsZero() {
		err = errors.New("the loss has no time")
	}
	if err != nil {
		return artifact.Point{}, fmt.Errorf("%w: session %s on %s: %w", ErrNotLost, run, p.Worker, err)
	}
	dst, replacement, err := l.cfg.Replacement(ctx, src)
	if err != nil {
		return artifact.Point{}, fmt.Errorf("worker lifecycle: the replacement of session %s: %w", run, err)
	}
	if dst.Source != src {
		return artifact.Point{}, fmt.Errorf("worker lifecycle: the replacement given for session %s is of another sandbox", run)
	}
	replacement.Fenced = l.cfg.Lost
	return replacement.Replace(ctx, dst)
}
