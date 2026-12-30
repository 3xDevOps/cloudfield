package workercheck

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
)

// An attempt this machine never recorded stays spent for spentSignInLife,
// far past the last second a create stated for it can be taken
// (placementv1.Life), and a team has at most maxSpentSignIns.
const (
	spentSignInLife = 24 * time.Hour
	maxSpentSignIns = 1024
)

// ErrSpentFull is a removal of an attempt this machine has no record of
// while its team has as many as are kept.
var ErrSpentFull = errors.New("too many attempts were removed that this machine never made")

// SpendAttempt has no VM ever made for the attempt of l's team called
// name, which this machine has no record of: a create of it still on its
// way is refused, also after a restart. The caller has found that the
// machine holds no VM of that name, and keeps creates of it off
// meanwhile. A name with a record, whoever's, is ErrNoSuchSession.
func (w *Worker) SpendAttempt(l *Link, name string, now time.Time) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.live(l); err != nil {
		return err
	}
	team := l.Team.String()
	if vmkind.WorkerAttempt(name) == "" || slices.ContainsFunc(w.state.VMs, func(v VMRecord) bool { return v.Team == team && v.Session == name }) {
		return ErrNoSuchSession
	}
	key := team + "/" + name
	// One that had a record has its generation used for good.
	if _, spent := w.state.SpentSignIns[key]; spent || w.state.Generations[key] > 0 {
		return nil
	}
	old := func(_ string, at time.Time) bool { return now.After(at.Add(spentSignInLife)) }
	kept := 0
	for of, at := range w.state.SpentSignIns {
		if strings.HasPrefix(of, team+"/") && !old(of, at) {
			kept++
		}
	}
	if kept >= maxSpentSignIns {
		return ErrSpentFull
	}
	return w.update(func(s *State) {
		maps.DeleteFunc(s.SpentSignIns, old)
		put(&s.SpentSignIns, key, now.UTC())
	})
}

// ExpiredAttempts is the record of every attempt here, of every team, whose
// end has come at now. It reads no link.
func (w *Worker) ExpiredAttempts(now time.Time) []VMRecord {
	w.mu.Lock()
	defer w.mu.Unlock()
	var expired []VMRecord
	for _, r := range w.state.VMs {
		if kind := vmkind.WorkerAttempt(r.Session); kind != "" && r.Kind == string(kind) && !r.EndsAt.IsZero() && !now.Before(r.EndsAt) {
			expired = append(expired, r)
		}
	}
	return expired
}

// EndAttempt forgets the attempt r is the record of, once the caller has
// removed its VM. It asks for no link: an attempt ends when its time comes,
// whoever its controller is by then. A record that is no longer of that
// create is ErrNoSuchSession, and one an order is putting aside is kept.
func (w *Worker) EndAttempt(r VMRecord) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	kind := vmkind.WorkerAttempt(r.Session)
	at := slices.IndexFunc(w.state.VMs, func(v VMRecord) bool {
		return kind != "" && v.Kind == string(kind) && v.Kind == r.Kind && v.Team == r.Team && v.Session == r.Session && v.Controller == r.Controller &&
			v.Generation == r.Generation && v.Grant == r.Grant
	})
	if at < 0 {
		return ErrNoSuchSession
	}
	if bound, begun := w.state.Retiring[r.Team]; begun && bound.Session == r.Session {
		return fmt.Errorf("%w: attempt %s", ErrRetiring, r.Session)
	}
	return w.end(at)
}
