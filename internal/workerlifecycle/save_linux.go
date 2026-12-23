package workerlifecycle

import (
	"context"
	"errors"
	"fmt"

	"github.com/3xDevOps/cloudfield/internal/artifact"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/workerrecovery"
)

// Copy copies a session's checkout under the capture it is given. The
// sandbox's git service answers it also while the session is paused.
type Copy func(ctx context.Context, c artifact.Capture) error

// Pause is one pause of a session: the generation of its sandbox and the
// number of the call. The zero Pause is none.
type Pause struct {
	Generation int64 `json:"generation"`
	Call       int64 `json:"call"`
}

// Save stores what run's sandbox holds: the point of its state disk, and
// then its checkout, which work copies. Its worker says whether the session
// runs or is paused. It is refused while another operation holds the
// session, and any other operation ends it: a person who pauses, wakes or
// stops the session never waits for a save to cross the link.
//
// paused is the pause the session is saved under, and none for one that
// runs. A paused session changes nothing, so both halves are then
// kept as they stay until it is resumed.
//
// workerrecovery.ErrTooSoon is a running session's state disk that changed
// within two minutes of its newest point: the checkout is then copied under
// that point's time, and the disk is as of it. Only nil says both are kept.
func (l *Lifecycle) Save(ctx context.Context, run domain.RunID, work Copy) (paused Pause, err error) {
	ctx, giveUp := context.WithCancel(ctx)
	defer giveUp()
	held, release := l.take(run, giveUp)
	if held != nil {
		return Pause{}, fmt.Errorf("%w: session %s has another operation under way", ErrState, run)
	}
	defer release()
	ctx = context.WithValue(ctx, heldKey{}, run)
	p, err := l.placed(ctx, run)
	if err != nil {
		return Pause{}, err
	}
	still, err := l.observedPause(ctx, run, p)
	if err != nil {
		return Pause{}, err
	}
	if still {
		if err = l.savePaused(ctx, run, p, work); err != nil {
			return Pause{}, err
		}
		call, callErr := l.cfg.Records.LastWorkerCall(ctx, run, p.Generation)
		return Pause{p.Generation, call}, callErr
	}
	at := l.cfg.Now()
	point, err := l.takePoint(ctx, run, p, l.points.Live)
	tooSoon := errors.Is(err, workerrecovery.ErrTooSoon)
	switch {
	case tooSoon:
		points, readErr := l.cfg.Points.StatePoints(ctx, run)
		if readErr != nil || len(points) == 0 || points[0].Generation != p.Generation {
			// Neither half is kept: this is no save that came too soon.
			return Pause{}, fmt.Errorf("worker lifecycle: session %s has no point to save its checkout with: %s", run, errors.Join(err, readErr).Error())
		}
		point, at = points[0], points[0].At
	case err != nil:
		return Pause{}, err
	}
	if err = work(ctx, artifact.Capture{Run: run, Generation: p.Generation, Wake: point.Wake, At: at, Live: true}); err != nil {
		return Pause{}, err
	}
	if tooSoon {
		return Pause{}, workerrecovery.ErrTooSoon
	}
	return Pause{}, nil
}

// Busy reports whether an operation holds run now.
func (l *Lifecycle) Busy(run domain.RunID) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.busy[run] != nil
}

func (l *Lifecycle) savePaused(ctx context.Context, run domain.RunID, p store.WorkerPlacement, work Copy) error {
	at := l.cfg.Now()
	point, err := l.takePoint(ctx, run, p, l.points.Paused)
	if err != nil {
		return err
	}
	return work(ctx, artifact.Capture{Run: run, Generation: p.Generation, Wake: point.Wake, At: at, Live: true})
}

// Hold pauses run's session, unless it is paused, stores both halves of it
// as Save does, and keeps every other operation on it out until let is
// called: nothing wakes, resumes or releases it meanwhile. Pausing is told
// the pause before it is sent, and its error sends none. Let with again resumes a session Hold paused. After an error the
// session is held no longer, and is resumed if Hold paused it.
func (l *Lifecycle) Hold(ctx context.Context, run domain.RunID, pausing func(Pause) error, work Copy) (let func(ctx context.Context, again bool) error, err error) {
	ctx, release, err := l.hold(ctx, run)
	if err != nil {
		return nil, err
	}
	p, err := l.placed(ctx, run)
	if err != nil {
		release()
		return nil, err
	}
	mine := false
	let = func(ctx context.Context, again bool) error {
		defer release()
		if !again || !mine {
			return nil
		}
		_, resumeErr := l.call(ctx, run, "resume")
		return resumeErr
	}
	paused, err := l.observedPause(ctx, run, p)
	if err == nil && !paused {
		// The call is numbered, and kept so, before it is told and sent.
		r, _, reserveErr := l.cfg.Placer.Reservation(string(run), p.Generation)
		if err = reserveErr; err == nil {
			var c store.WorkerCall
			if c, err = l.cfg.Records.NextWorkerCall(ctx, run, p.Generation, r.Boot.Seq, "pause", l.cfg.Now()); err == nil {
				err = pausing(Pause{p.Generation, c.Seq})
			}
		}
		if err == nil {
			// What became of a pause that failed is the worker's to say.
			mine = true
			_, err = l.call(ctx, run, "pause")
			if paused, observeErr := l.observedPause(ctx, run, p); err == nil || paused {
				err = observeErr
				if err == nil && !paused {
					err = fmt.Errorf("%w: worker %s does not show session %s as paused", ErrUnsettled, p.Worker, run)
				}
			}
		}
	}
	if err == nil {
		err = l.savePaused(ctx, run, p, work)
	}
	if err != nil {
		return nil, errors.Join(err, let(context.WithoutCancel(ctx), true))
	}
	return let, nil
}

// ResumeFrom resumes run's session where held, the pause a Hold sent that
// this controller did not live to end, is still the last thing asked of its
// sandbox. A session that was paused again since, or has another sandbox,
// is left as it is.
func (l *Lifecycle) ResumeFrom(ctx context.Context, run domain.RunID, held Pause) error {
	ctx, release, err := l.hold(ctx, run)
	if err != nil {
		return err
	}
	defer release()
	p, err := l.placed(ctx, run)
	if errors.Is(err, ErrState) || errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil || p.Generation != held.Generation {
		return err
	}
	last, state, err := l.cfg.Records.WorkerCallStatus(ctx, run, p.Generation)
	// A pause its worker was interrupted in is sent once more under the next
	// number. Any later pause comes after a resume, which takes one too.
	if err != nil || last.Op != "pause" || last.Seq < held.Call || last.Seq > held.Call+1 {
		return err
	}
	// A pause whose answer is not known is asked again before it is undone.
	if state == store.HostOpSent || state == store.HostOpInterrupted {
		if _, err = l.call(ctx, run, "pause"); err != nil && !errors.Is(err, ErrRefused) {
			return err
		}
	}
	paused, err := l.observedPause(ctx, run, p)
	if err != nil || !paused {
		return err
	}
	_, err = l.call(ctx, run, "resume")
	return err
}

// observedPause is whether p's worker shows run's guest up and paused, and
// an error where it does not show one that is up.
func (l *Lifecycle) observedPause(ctx context.Context, run domain.RunID, p store.WorkerPlacement) (bool, error) {
	w, err := l.reach(ctx, p.Worker)
	if err != nil {
		return false, err
	}
	list, err := w.List(ctx)
	if err != nil {
		return false, err
	}
	for _, st := range list.GetVms() {
		if st.GetRunId() != string(run) || st.GetGeneration() != p.Generation {
			continue
		}
		if list.GetGroupFrozen() || st.GetFrozen() || len(st.GetHolds()) != 0 || st.GetPartial() || !st.GetBooted() || !st.GetUnitActive() || st.GetExited() || st.GetSaved() {
			break
		}
		return st.GetPaused(), nil
	}
	return false, fmt.Errorf("%w: cannot confirm the running guest of session %s generation %d", ErrState, run, p.Generation)
}
