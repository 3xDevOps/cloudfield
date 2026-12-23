package workerlifecycle

import (
	"context"
	"errors"
	"fmt"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/runtime/vm"
	"github.com/3xDevOps/cloudfield/internal/store"
)

var _ vm.SessionSleeper = Hosts{}

// holdSession compares the VM the scheduler knows with the placement
// under the same hold that excludes release and replacement.
func (h Hosts) holdSession(ctx context.Context, at vm.HostRun) (context.Context, func(), error) {
	run := domain.RunID(at.Run)
	ctx, release, err := h.Life.hold(ctx, run)
	if err != nil {
		return nil, nil, err
	}
	p, err := h.Life.placed(ctx, run)
	if err == nil && (p.Worker != string(at.Host) || p.Generation != at.Generation) {
		err = fmt.Errorf("%w: session %s is no longer on %s at generation %d", ErrState, run, at.Host, at.Generation)
	}
	if err != nil {
		release()
		return nil, nil, err
	}
	return ctx, release, nil
}

// SleepSession keeps the guest and its streams in place. Once the pause
// may have landed only a wake can settle it and take up those streams.
func (h Hosts) SleepSession(ctx context.Context, at vm.HostRun) (int64, error) {
	ctx, release, err := h.holdSession(ctx, at)
	if err != nil {
		return 0, err
	}
	defer release()
	l, run := h.Life, domain.RunID(at.Run)
	p, err := l.call(ctx, run, "pause")
	if err != nil && !errors.Is(err, ErrUnsettled) {
		return 0, err
	}
	if err == nil {
		_, err = l.takePoint(ctx, run, p, l.points.Paused)
	}
	if err != nil {
		return 0, fmt.Errorf("%w: %w", runtime.ErrHaltPending, err)
	}
	seq, err := l.cfg.Records.LastWorkerCall(ctx, run, p.Generation)
	if err != nil {
		return 0, fmt.Errorf("%w: %w", runtime.ErrHaltPending, err)
	}
	return seq, nil
}

// WakeSession retries an unanswered pause with its own call number before
// taking the point. If the controller restarted, Paused checks the kept
// disk again and asks for bytes only if needed. An unanswered resume is
// retried directly: the worker may already have thawed the guest.
func (h Hosts) WakeSession(ctx context.Context, at vm.HostRun, saved int64) error {
	ctx, release, err := h.holdSession(ctx, at)
	if err != nil {
		return err
	}
	defer release()
	l, run := h.Life, domain.RunID(at.Run)
	last, state, err := l.cfg.DB.WorkerCallStatus(ctx, run, at.Generation)
	if err != nil {
		return err
	}
	if last.Op != "pause" && last.Op != "resume" {
		return fmt.Errorf("%w: session %s has no pause at generation %d", ErrState, run, at.Generation)
	}
	if last.Op == "pause" && (last.Seq != saved || state != store.HostOpDone) {
		var p store.WorkerPlacement
		switch state {
		case store.HostOpSent, store.HostOpInterrupted:
			p, err = l.call(ctx, run, "pause")
		case store.HostOpDone:
			p, err = l.placed(ctx, run)
		default:
			return fmt.Errorf("%w: the pause of session %s was %s", ErrState, run, state)
		}
		if err != nil {
			return err
		}
		if _, err = l.takePoint(ctx, run, p, l.points.Paused); err != nil {
			return err
		}
	}
	_, err = l.call(ctx, run, "resume")
	return err
}
