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

// observedPause distinguishes a failed freeze that rolled back from one
// that left the guest paused. Only the current placement can answer.
func (h Hosts) observedPause(ctx context.Context, at vm.HostRun) (bool, error) {
	list, err := h.List(ctx, at.Host)
	if err != nil {
		return false, err
	}
	for _, st := range list.GetVms() {
		if st.GetRunId() != at.Run || st.GetGeneration() != at.Generation {
			continue
		}
		if list.GetGroupFrozen() || st.GetFrozen() || len(st.GetHolds()) != 0 || st.GetPartial() || !st.GetBooted() || !st.GetUnitActive() || st.GetExited() || st.GetSaved() {
			break
		}
		return st.GetPaused(), nil
	}
	return false, fmt.Errorf("%w: cannot confirm the running guest of session %s generation %d", ErrState, at.Run, at.Generation)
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
	// A lost resume reply can leave the guest running. Settle that
	// numbered call before issuing the pause under the same hold.
	last, state, err := l.cfg.DB.WorkerCallStatus(ctx, run, at.Generation)
	if err != nil {
		return 0, err
	}
	if last.Op == "resume" && (state == store.HostOpSent || state == store.HostOpInterrupted) {
		if _, err = l.call(ctx, run, "resume"); err != nil && !errors.Is(err, ErrRefused) {
			return 0, errors.Join(runtime.ErrHaltPending, err)
		}
	}
	p, err := l.call(ctx, run, "pause")
	if errors.Is(err, ErrRefused) {
		if paused, check := h.observedPause(ctx, at); check != nil || paused {
			return 0, errors.Join(runtime.ErrHaltPending, err, check)
		}
	}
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
	if last.Op == "pause" && (state == store.HostOpSent || state == store.HostOpInterrupted) {
		_, err = l.call(ctx, run, "pause")
		switch {
		case errors.Is(err, ErrRefused):
			state = store.HostOpRefused
		case err != nil:
			return err
		default:
			state = store.HostOpDone
		}
		saved = 0
	}
	// A failed pause can have thawed itself, and a server may have
	// stopped before sending the pause or after recording the resume.
	if last.Op == "" || state == store.HostOpFailed || state == store.HostOpRefused || last.Op == "resume" && state == store.HostOpDone {
		paused, check := h.observedPause(ctx, at)
		if check != nil {
			return check
		}
		if !paused {
			return nil
		}
	}
	if last.Op != "pause" && last.Op != "resume" {
		return fmt.Errorf("%w: session %s has no pause at generation %d", ErrState, run, at.Generation)
	}
	if last.Op == "pause" && (last.Seq != saved || state != store.HostOpDone) {
		p, pointErr := l.placed(ctx, run)
		if pointErr != nil {
			return pointErr
		}
		if _, pointErr = l.takePoint(ctx, run, p, l.points.Paused); pointErr != nil {
			return pointErr
		}
	}
	_, err = l.call(ctx, run, "resume")
	return err
}
