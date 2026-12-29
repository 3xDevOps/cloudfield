package workerlifecycle

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/workercapture"
	"github.com/cloudfield-ai/cloudfield/internal/workerpoint"
	"github.com/cloudfield-ai/cloudfield/internal/workerrecovery"
	"github.com/cloudfield-ai/cloudfield/internal/workerrelease"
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
//
// A release whose operation is kept is sent again as it was kept, before
// the sandbox's create is read: a worker that carried the operation out,
// with its answer lost, has removed the sandbox and keeps no record of
// that create, and answers the same operation with its confirmation.
func (l *Lifecycle) Release(ctx context.Context, run domain.RunID, work Work) (workerrelease.Confirmation, error) {
	ctx, release, err := l.hold(ctx, run)
	if err != nil {
		return workerrelease.Confirmation{}, err
	}
	defer release()
	return l.release(ctx, run, work)
}

// release is Release for a caller that holds run.
func (l *Lifecycle) release(ctx context.Context, run domain.RunID, work Work) (workerrelease.Confirmation, error) {
	none := workerrelease.Confirmation{}
	p, err := l.cfg.Records.WorkerPlacement(ctx, run)
	if err != nil {
		return none, err
	}
	if (p.State != store.WorkerPlaced && p.State != store.WorkerReleasing) || p.Worker == "" || p.Generation < 1 {
		return none, fmt.Errorf("%w: session %s is %s", ErrState, run, p.State)
	}
	send := func(sendCtx context.Context, op workerrelease.Operation) (workerrelease.Confirmation, error) {
		worker, reachErr := l.reach(sendCtx, p.Worker)
		if reachErr != nil {
			return workerrelease.Confirmation{}, reachErr
		}
		return worker.Release(sendCtx, op)
	}
	// A release whose operation is kept goes on from it before anything
	// is asked of the sandbox: its worker may have carried the operation
	// out with the answer lost, and then keeps no record of the create.
	var (
		confirmation workerrelease.Confirmation
		resumed      bool
	)
	if p.State == store.WorkerReleasing {
		var kept workerpoint.Session
		if kept, err = l.releasing(run, p); err != nil {
			return none, err
		}
		confirmation, resumed, err = l.points.Resume(ctx, kept, workerpoint.Stored{ID: work.ID, Wake: work.Wake, Kept: l.cfg.Kept, Send: send})
		if err != nil {
			return none, err
		}
	}
	if !resumed {
		var (
			s        workerpoint.Session
			admitted workercapture.Admitted
		)
		if s, err = l.session(ctx, run, p); err != nil {
			return none, err
		}
		if admitted, err = l.cfg.Admitted(ctx, run, p.Generation); err != nil {
			return none, fmt.Errorf("worker lifecycle: the create kept for session %s generation %d: %w", run, p.Generation, err)
		}
		if err = l.cfg.Records.BeginWorkerRelease(ctx, run, p.Generation, l.cfg.Now()); err != nil {
			return none, err
		}
		confirmation, err = l.points.Release(ctx, s, workerpoint.Stored{
			ID: work.ID, Admitted: admitted, At: work.At, Wake: work.Wake, Readable: work.Readable,
			DB: l.cfg.DB, Objects: l.cfg.Objects, Kept: l.cfg.Kept, Send: send,
		})
		if err != nil {
			return none, err
		}
	}
	if confirmation.ID != work.ID {
		return none, fmt.Errorf("worker lifecycle: the confirmation kept for session %s is of operation %q, not %q", run, confirmation.ID, work.ID)
	}
	// What the session's next sandbox is made from is the operation the
	// worker confirmed, kept with the unplace itself: its digest binds
	// the wake and every receipt, whatever a caller says later.
	src := store.WorkerReturn{
		Generation: p.Generation, Worker: p.Worker, Operation: confirmation.ID, Digest: confirmation.OperationDigest, Wake: work.Wake,
	}
	if err = l.cfg.Records.UnplaceReleasedRun(ctx, run, src, l.cfg.Now()); err != nil {
		return none, fmt.Errorf("worker lifecycle: record the confirmed release of session %s generation %d: %w", run, p.Generation, err)
	}
	// The sandbox is gone and recorded so; what the controller kept to
	// serve its streams goes too. A failure is returned with the
	// confirmation: the release stands.
	if err = l.cfg.Released(ctx, run, p.Generation); err != nil {
		return confirmation, fmt.Errorf("%w: end the streams of released session %s generation %d: %w", ErrUnsettled, run, p.Generation, err)
	}
	return confirmation, nil
}

// CancelRelease takes back a release of run that was begun and has not
// stopped the sandbox, and leaves the session placed. It goes on only on
// the worker's own answer, now, that the sandbox of the session's
// generation is up and has not exited, with no call on it unanswered: a
// release reads only a stopped sandbox, so nothing of it has reached the
// worker. A worker that does not answer, a sandbox it does not list, one
// that exited and a call whose outcome is not known all leave the session
// releasing.
func (l *Lifecycle) CancelRelease(ctx context.Context, run domain.RunID) error {
	ctx, release, err := l.hold(ctx, run)
	if err != nil {
		return err
	}
	defer release()
	p, err := l.cfg.Records.WorkerPlacement(ctx, run)
	if err != nil {
		return err
	}
	if p.State != store.WorkerReleasing || p.Worker == "" {
		return fmt.Errorf("%w: session %s is %s", ErrState, run, p.State)
	}
	open, err := l.cfg.Records.WorkerCallOpen(ctx, run, p.Generation)
	if err != nil {
		return err
	}
	if open {
		return fmt.Errorf("%w: a call on session %s generation %d has no answer", ErrUnsettled, run, p.Generation)
	}
	worker, err := l.reach(ctx, p.Worker)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnsettled, err)
	}
	reply, err := worker.List(ctx)
	if err != nil {
		return fmt.Errorf("%w: list worker %s: %w", ErrUnsettled, p.Worker, err)
	}
	for _, vm := range reply.GetVms() {
		if vm.GetRunId() == string(run) && vm.GetGeneration() == p.Generation && vm.GetBooted() && vm.GetUnitActive() && !vm.GetExited() {
			return l.cfg.Records.CancelWorkerRelease(ctx, run, p.Generation, l.cfg.Now())
		}
	}
	return fmt.Errorf("%w: worker %s does not list the sandbox of session %s generation %d as up", ErrUnsettled, p.Worker, run, p.Generation)
}

// Replace restores run, whose worker is lost, on the machine its
// Replacement names and hands the session over to it: the new sandbox is
// up with its agent held (workerreplace.Replacement.Replace). It begins
// only on the proof that the worker is lost and fenced, which the
// replacement asks for again before it hands the session over. A worker
// that does not answer is not lost.
//
// After an error that wraps neither workerreplace.ErrUnknown nor
// ErrUnsettled the session is where it was. ErrUnsettled is a handover
// that was kept and whose destination's streams could not be taken: the
// agent stays held until Route succeeds, and Replace is not called again.
func (l *Lifecycle) Replace(ctx context.Context, run domain.RunID) (artifact.Point, error) {
	return l.replace(ctx, run, nil)
}

// ReplaceExact replaces only the placement named by src.
func (l *Lifecycle) ReplaceExact(ctx context.Context, src workerrecovery.Session) (artifact.Point, error) {
	return l.replace(ctx, src.Run, &src)
}

func (l *Lifecycle) replace(ctx context.Context, run domain.RunID, expected *workerrecovery.Session) (artifact.Point, error) {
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
	if expected != nil && *expected != src {
		return artifact.Point{}, fmt.Errorf("%w: session %s has a different placement", ErrState, run)
	}
	lostAt, err := l.cfg.Lost(ctx, src)
	if err == nil && lostAt.IsZero() {
		err = errors.New("the loss has no time")
	}
	if err != nil {
		return artifact.Point{}, fmt.Errorf("%w: session %s on %s: %w", ErrNotLost, run, p.Worker, err)
	}
	dst, replacement, err := l.cfg.Replacement(ctx, src, lostAt)
	if err != nil {
		return artifact.Point{}, fmt.Errorf("worker lifecycle: the replacement of session %s: %w", run, err)
	}
	if dst.Source != src {
		return artifact.Point{}, fmt.Errorf("worker lifecycle: the replacement given for session %s is of another sandbox", run)
	}
	// A session's row never names a worker by a joined machine's ID.
	if _, err = l.cfg.Records.GetHost(ctx, domain.HostID(dst.Worker)); !errors.Is(err, store.ErrNotFound) {
		if err == nil {
			err = store.ErrConflict
		}
		return artifact.Point{}, fmt.Errorf("worker lifecycle: replace session %s on %s: a joined machine has that name as its ID: %w", run, dst.Worker, err)
	}
	// The loss the replacement goes on is the one it began on: a later
	// answer with another time is not that loss.
	replacement.Fenced = func(ctx context.Context, s workerrecovery.Session) (time.Time, error) {
		again, lostErr := l.cfg.Lost(ctx, s)
		if lostErr == nil && !again.Equal(lostAt) {
			lostErr = errors.New("worker lifecycle: the loss is not the one the replacement began on")
		}
		return again, lostErr
	}
	point, err := replacement.Replace(ctx, dst)
	if err != nil {
		return point, err
	}
	// The session's row names the destination now. Its streams are taken
	// before its held agent may run: a failure here is returned with the
	// handover kept, and Route takes them later, from the store's record
	// of the handover, without another Replace. What the left generation
	// kept is the destination's only source, so it is not ended here.
	return point, l.handedOver(ctx, run, src.Generation, store.WorkerPlacement{State: store.WorkerPlaced, Worker: dst.Worker, Generation: dst.Generation})
}
