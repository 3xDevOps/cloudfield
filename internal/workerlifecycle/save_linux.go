package workerlifecycle

import (
	"context"
	"errors"
	"fmt"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// Copy copies a session's checkout under the capture it is given, to go
// with the state disk of the point state. The sandbox's git service answers
// it also while the session is paused.
type Copy func(ctx context.Context, c artifact.Capture, state artifact.Digest) error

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
// within two minutes of its newest point: nothing is copied then. Only nil
// says both halves are kept.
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
	if err != nil {
		return Pause{}, err
	}
	return Pause{}, work(ctx, artifact.Capture{Run: run, Generation: p.Generation, Wake: point.Wake, At: at, Live: true}, point.Manifest)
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
	return work(ctx, artifact.Capture{Run: run, Generation: p.Generation, Wake: point.Wake, At: at, Live: true}, point.Manifest)
}

// Hold pauses run's session, unless it is paused, stores both halves of it
// as Save does, and keeps every other operation on it out until let is
// called: nothing wakes, resumes or releases it meanwhile. Pausing is told
// the pause before it is sent, and its error sends none. Let with again resumes a session Hold paused.
//
// After an error let is nil and the session is held no longer, and is
// resumed if Hold paused it, unless the session stands still as it should
// and only its save failed: let is then given with that error.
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
	if err != nil {
		// A prior pause or stop is evidence only while we exclude a resume.
		last, state, readErr := l.cfg.Records.WorkerCallStatus(ctx, run, p.Generation)
		if readErr == nil && state == store.HostOpDone && (last.Op == "pause" || last.Op == "stop") {
			return let, err
		}
		return nil, errors.Join(err, readErr, let(context.WithoutCancel(ctx), false))
	}
	if !paused {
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
	if err != nil {
		return nil, errors.Join(err, let(context.WithoutCancel(ctx), true))
	}
	return let, l.savePaused(ctx, run, p, work)
}

// ResumeFrom resumes run's session where held, the pause a Hold sent and
// did not end, is still the last pause asked of its sandbox, and is nil only
// once its worker answered so. A session that was paused again since, or
// has another sandbox, is left as it is.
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
	if err == nil && last.Op == "resume" && last.Seq > held.Call && state != store.HostOpDone {
		// A resume with no answer is the same call when it is sent again.
		// One the worker refused is owed only while the session is paused.
		if state != store.HostOpSent && state != store.HostOpInterrupted {
			if paused, observeErr := l.observedPause(ctx, run, p); observeErr != nil || !paused {
				return observeErr
			}
		}
		_, err = l.call(ctx, run, "resume")
		return err
	}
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
	return l.pauseAt(ctx, run, p, 0)
}

func (l *Lifecycle) pauseAt(ctx context.Context, run domain.RunID, p store.WorkerPlacement, wake uint64) (bool, error) {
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
		if wake != 0 && st.GetWake() != wake || list.GetGroupFrozen() || st.GetFrozen() || len(st.GetHolds()) != 0 || st.GetPartial() || !st.GetBooted() || !st.GetUnitActive() || st.GetExited() || st.GetSaved() {
			break
		}
		return st.GetPaused(), nil
	}
	return false, fmt.Errorf("%w: cannot confirm the running guest of session %s generation %d", ErrState, run, p.Generation)
}
