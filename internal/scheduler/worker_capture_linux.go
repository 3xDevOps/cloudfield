package scheduler

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/workercapture"
	"github.com/cloudfield-ai/cloudfield/internal/workerrelease"
)

// The worker keeps the session excluded throughout Stage and Approve. The
// controller keeps the frozen work across a stop and a lost release reply.
type workerCapture struct {
	s        *Scheduler
	intent   store.WorkerCaptureIntent
	at       time.Time
	eligible func(context.Context) error
}

type workerCaptureGit interface {
	workCapturer
	VerifyCaptured(context.Context, *domain.Run, []artifact.Receipt) error
}

func (w workerCapture) storage() (*store.DB, workerCaptureGit, error) {
	db, _ := w.s.cfg.StatePoints.(*store.DB)
	git, _ := w.s.capture.(workerCaptureGit)
	if db == nil || git == nil || w.s.cfg.StateObjects == nil || w.eligible == nil {
		return nil, nil, errors.New("scheduler: cannot verify captured work on a worker")
	}
	return db, git, nil
}

func (w workerCapture) current(ctx context.Context, db *store.DB, c artifact.Capture, placement string) (*domain.Run, error) {
	i := w.intent
	if c.Live || c.Run != i.Run || c.Generation != i.Generation || c.Wake == 0 || c.Wake != i.Wake || c.At.IsZero() || !c.At.Equal(w.at) {
		return nil, errors.New("scheduler: the capture is not of the sandbox being released")
	}
	if err := w.eligible(ctx); err != nil {
		return nil, err
	}
	p, err := db.WorkerPlacement(ctx, i.Run)
	if err != nil {
		return nil, err
	}
	if p.Worker != i.Worker || p.Generation != i.Generation || p.State != placement {
		return nil, errors.New("scheduler: the sandbox's worker placement changed")
	}
	r, err := db.GetRun(ctx, i.Run)
	if err != nil {
		return nil, err
	}
	if r.Machine != i.Worker || r.VMGeneration != i.Generation || r.Spare || len(r.Extras) != 0 || !w.s.cfg.Git.IsVMCheckout(i.Run) {
		return nil, errors.New("scheduler: the worker does not hold the session's single VM checkout")
	}
	return r, nil
}

// Stage reads the original guest while the worker holds its processes
// frozen. A new attempt may read it again while placed. A replay at the
// original time checks the archive the first try pinned.
func (w workerCapture) Stage(ctx context.Context, c artifact.Capture) error {
	return w.stage(ctx, c, nil, artifact.Point{})
}

func (w workerCapture) stage(ctx context.Context, c artifact.Capture, counts *gitengine.CaptureBytes, point artifact.Point) error {
	db, git, err := w.storage()
	if err != nil {
		return err
	}
	r, err := w.current(ctx, db, c, store.WorkerPlaced)
	if err != nil {
		return err
	}
	frozen, candidates, decision, err := db.WorkerCapture(ctx, w.intent)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	switch {
	case decision != (artifact.Digest{}):
		return errors.New("scheduler: the worker release already has a decision")
	case err != nil || c.At.After(frozen.At):
		if counts == nil {
			candidates, err = git.CaptureWork(ctx, r, c)
		} else {
			measured, ok := git.(interface {
				CaptureWorkMeasured(context.Context, *domain.Run, artifact.Capture) ([]artifact.Receipt, gitengine.CaptureBytes, error)
			})
			if !ok {
				return errors.New("scheduler: Git capture cannot measure the transfer")
			}
			candidates, *counts, err = measured.CaptureWorkMeasured(ctx, r, c)
		}
	case c.At.Before(frozen.At) || frozen.Clean != c.Clean:
		return errors.New("scheduler: the frozen checkout changed since this capture")
	default:
		err = git.VerifyCaptured(ctx, r, candidates)
	}
	if err != nil {
		return fmt.Errorf("scheduler: stage the frozen checkout: %w", err)
	}
	if _, err = w.current(ctx, db, c, store.WorkerPlaced); err != nil {
		return err
	}
	ref, err := w.s.captureNative(ctx, db, r, w.intent, artifact.Point{}, artifact.Digest{})
	// A paused disk can still need journal replay. Only a clean point
	// can complete the reservation for a VM-backed conversation.
	if err == nil && ref != nil && ref.Scope.CodexVM && point.Clean {
		_, prior, readErr := db.NativeSelection(ctx, r.ID)
		if readErr != nil {
			return readErr
		}
		err = w.s.withNative(ctx, db, r, w.intent, point, ref, prior, false)
	}
	if err != nil {
		err = fmt.Errorf("scheduler: stage native session: %w", err)
	} else {
		err = db.StageWorkerProfile(ctx, w.intent, c, checkoutKeys(r), candidates, ref)
	}
	return errors.Join(err, w.pruneNative(ctx, db))
}

// Approve checks the operation and both copies of the checkout before
// every send. Only the durable decision makes the candidates receipts.
func (w workerCapture) Approve(ctx context.Context, op workerrelease.Operation, point artifact.Point, park artifact.Park) (artifact.Digest, error) {
	var none artifact.Digest
	db, git, err := w.storage()
	if err != nil {
		return none, err
	}
	i, q := w.intent, op.Request
	if op.Frozen == nil || op.Frozen.Instance == "" || op.Frozen.Checkout != park.Disk ||
		op.ID != i.ID || op.Epoch != i.Epoch || op.Wake != i.Wake || q.Run != i.Run || q.Generation != i.Generation ||
		q.Worker != i.Worker || q.Team != i.Team || q.Controller != i.Controller || q.CreateID != i.CreateID {
		return none, errors.New("scheduler: the stopped release does not match the session's intent")
	}
	r, err := w.current(ctx, db, point.Capture, store.WorkerReleasing)
	if err != nil {
		return none, err
	}
	digest, err := workerrelease.OperationDigest(op)
	if err != nil {
		return none, err
	}
	frozen, candidates, decision, err := db.WorkerCapture(ctx, i)
	if err != nil {
		return none, err
	}
	if !frozen.At.Equal(w.at) || decision != none && decision != digest {
		return none, errors.New("scheduler: the staged work belongs to a different release")
	}
	if err = git.VerifyCaptured(ctx, r, candidates); err != nil {
		return none, fmt.Errorf("scheduler: check the frozen checkout: %w", err)
	}
	if err = workercapture.VerifyStored(ctx, db, w.s.cfg.StateObjects, op); err != nil {
		return none, err
	}
	if _, err = w.current(ctx, db, point.Capture, store.WorkerReleasing); err != nil {
		return none, err
	}
	head, selected, err := workercapture.Stored(ctx, db, op)
	if err != nil {
		return none, err
	}
	if point != head || park != selected {
		return none, errors.New("scheduler: the stopped point or parked checkout changed")
	}
	ref, err := w.s.captureNative(ctx, db, r, i, point, decision)
	if err != nil {
		err = fmt.Errorf("scheduler: verify native session: %w", err)
	} else {
		err = db.DecideWorkerProfile(ctx, i, q.Receipts[0], candidates, digest, ref)
	}
	if err = errors.Join(err, w.pruneNative(ctx, db)); err != nil {
		return none, err
	}
	return digest, nil
}
