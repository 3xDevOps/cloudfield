package workerlifecycle

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/workerpoint"
	"github.com/cloudfield-ai/cloudfield/internal/workerrelease"
)

// StoppedRelease is the controller's durable intent for one paused
// checkout. Epoch is the link's current epoch, not the original admission's.
// Keep the same intent, including At, through retries and restarts.
type StoppedRelease struct {
	Worker, CreateID  string
	Generation, Epoch int64
	Wake              uint64
	At                time.Time
	// Stage records the original guest's tree and carry candidates under
	// the writer fence. It must finish before that guest is powered off.
	Stage func(context.Context, artifact.Capture) error
	// Approve rechecks the decision to release and commits the candidates
	// with the verified state point. It must recover them on retry.
	Approve workerpoint.Approval
}

// ReleaseStopped holds the session across capture, shutdown and delivery.
// An ordinary stop can unpause the writers and is never used here.
func (l *Lifecycle) ReleaseStopped(ctx context.Context, run domain.RunID, t StoppedRelease) (store.WorkerReturn, error) {
	var none store.WorkerReturn
	if run == "" || t.Worker == "" || t.Generation < 1 || t.Wake == 0 || t.CreateID == "" || t.Epoch != l.cfg.Scope.Epoch || t.At.IsZero() || t.Stage == nil || t.Approve == nil {
		return none, fmt.Errorf("%w: incomplete stopped release", ErrState)
	}
	ctx, release, err := l.hold(ctx, run)
	if err != nil {
		return none, err
	}
	defer release()
	p, err := l.cfg.Records.WorkerPlacement(ctx, run)
	if err != nil {
		return none, err
	}
	if p.Generation != t.Generation {
		return none, ErrState
	}
	work := Work{ID: fmt.Sprintf("stopped-%s-%d-%d", run, t.Generation, t.Wake), At: t.At.UTC(), Wake: t.Wake, Readable: true}
	if p.State != store.WorkerUnplaced {
		if p.Worker != t.Worker || (p.State != store.WorkerPlaced && p.State != store.WorkerReleasing) {
			return none, ErrState
		}
		s, readErr := l.releasing(run, p)
		if readErr != nil {
			return none, readErr
		}
		if s.CreateID != t.CreateID {
			return none, ErrState
		}
		if p.State == store.WorkerPlaced {
			// A save since the intent was recorded may have occupied
			// this time or a later one. Restage before powering off.
			points, pointErr := l.cfg.Points.StatePoints(ctx, run)
			if pointErr != nil {
				return none, pointErr
			}
			if len(points) > 0 && points[0].Generation == t.Generation && !t.At.After(points[0].At) {
				return none, fmt.Errorf("%w: a state point requires a newer release intent", ErrState)
			}
			if err = l.stagePaused(ctx, run, p, t); err != nil {
				return none, err
			}
		} else if err = l.confirmedPause(ctx, run, p.Generation); err != nil {
			return none, err
		}
		approve := func(ctx context.Context, op workerrelease.Operation, point artifact.Point, park artifact.Park) (artifact.Digest, error) {
			if endErr := l.cfg.Ended(ctx, run, p.Generation); endErr != nil {
				return artifact.Digest{}, endErr
			}
			return t.Approve(ctx, op, point, park)
		}
		if _, err = l.releaseWith(ctx, run, work, approve); err != nil {
			return none, err
		}
	}
	src, err := l.cfg.Records.WorkerReturnOf(ctx, run)
	if err != nil {
		return none, err
	}
	if src.Worker != t.Worker || src.Generation != t.Generation || src.Operation != work.ID || src.Wake != t.Wake {
		return none, ErrState
	}
	op, confirmation, err := l.cfg.Kept.Delivered(src.Operation)
	if err != nil {
		return none, err
	}
	q := op.Request
	if op.Frozen == nil || op.Epoch != t.Epoch || op.Wake != t.Wake || q.Run != run || q.Generation != t.Generation ||
		q.Team != l.cfg.Scope.Team || q.Controller != l.cfg.Scope.Controller || q.Worker != t.Worker || q.CreateID != t.CreateID ||
		confirmation.OperationDigest != src.Digest || len(q.Receipts) == 0 || !q.Receipts[0].At.Equal(work.At) {
		return none, ErrState
	}
	return src, nil
}

// CapturePaused keeps one writer fence around the state point and the
// Git service in the original guest. Neither a capture nor a retry sends
// a stop or a release. An interrupted attempt stays paused.
func (l *Lifecycle) CapturePaused(ctx context.Context, i store.WorkerCaptureIntent, stage func(context.Context, artifact.Point) error) error {
	if i.Team != l.cfg.Scope.Team || i.Controller != l.cfg.Scope.Controller || i.Epoch != l.cfg.Scope.Epoch ||
		i.Run == "" || i.Generation < 1 || i.Wake == 0 || stage == nil {
		return ErrState
	}
	ctx, release, err := l.hold(ctx, i.Run)
	if err != nil {
		return err
	}
	defer release()
	p, err := l.placed(ctx, i.Run)
	if err != nil {
		return err
	}
	if p.Worker != i.Worker || p.Generation != i.Generation {
		return ErrState
	}
	s, err := l.session(ctx, i.Run, p)
	if err != nil {
		return err
	}
	if s.CreateID != i.CreateID {
		return ErrState
	}
	if _, err = l.pauseForCapture(ctx, i.Run, p, i.Wake); err != nil {
		return err
	}
	point, err := l.points.Paused(ctx, s)
	if err != nil {
		return err
	}
	if point.Live || point.Wake != i.Wake {
		return ErrState
	}
	if err = stage(ctx, point); err != nil {
		return err
	}
	still, err := l.pauseAt(ctx, i.Run, p, i.Wake)
	if err != nil {
		return err
	}
	if !still {
		return ErrState
	}
	return l.confirmedPause(ctx, i.Run, p.Generation)
}

func (l *Lifecycle) stagePaused(ctx context.Context, run domain.RunID, p store.WorkerPlacement, t StoppedRelease) error {
	paused, err := l.pauseForCapture(ctx, run, p, t.Wake)
	if err != nil {
		return err
	}
	err = t.Stage(ctx, artifact.Capture{Run: run, Generation: p.Generation, Wake: t.Wake, At: t.At.UTC()})
	if err != nil && !paused {
		_, resumeErr := l.call(context.WithoutCancel(ctx), run, "resume")
		return errors.Join(err, resumeErr)
	}
	return err
}

func (l *Lifecycle) pauseForCapture(ctx context.Context, run domain.RunID, p store.WorkerPlacement, wake uint64) (bool, error) {
	paused, err := l.pauseAt(ctx, run, p, wake)
	if err != nil {
		return false, err
	}
	last, state, err := l.cfg.Records.WorkerCallStatus(ctx, run, p.Generation)
	if err != nil {
		return false, err
	}
	// A paused guest alone cannot settle an unanswered pause. Reuse
	// the call on record to get its answer from the worker's journal.
	if !paused || last.Op == "pause" && (state == store.HostOpSent || state == store.HostOpInterrupted) {
		if _, err = l.call(ctx, run, "pause"); err != nil {
			return false, err
		}
	}
	if err = l.confirmedPause(ctx, run, p.Generation); err != nil {
		return false, err
	}
	still, err := l.pauseAt(ctx, run, p, wake)
	if err != nil {
		return false, err
	}
	if !still {
		return false, ErrState
	}
	return paused, nil
}

func (l *Lifecycle) confirmedPause(ctx context.Context, run domain.RunID, generation int64) error {
	last, state, err := l.cfg.Records.WorkerCallStatus(ctx, run, generation)
	if err != nil {
		return err
	}
	if last.Op != "pause" || state != store.HostOpDone {
		return fmt.Errorf("%w: no confirmed pause", ErrState)
	}
	return nil
}
