package workercheck

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
)

// FenceTimes are the fence's settings.
type FenceTimes struct {
	// BlockAfter is the silence after which a team's VMs open no new
	// connection.
	BlockAfter time.Duration
	// LinkGrace is the silence after which the team's slice is frozen.
	LinkGrace time.Duration
	// PlannedGap replaces LinkGrace after a controller said it restarts,
	// at most once per PlannedEvery.
	PlannedGap   time.Duration
	PlannedEvery time.Duration
	// HardAfter is how long a team may stay silent before its VMs are frozen
	// also with an operation in flight, which goes on once they are thawed.
	// With 0 a freeze waits for every operation to end.
	HardAfter time.Duration
}

// DefaultFenceTimes are the times of the design.
var DefaultFenceTimes = FenceTimes{
	BlockAfter:   10 * time.Second,
	LinkGrace:    30 * time.Second,
	PlannedGap:   60 * time.Second,
	PlannedEvery: 10 * time.Minute,
}

// Slices freezes and thaws one team's slice. Freeze returns an error when
// the slice does not read frozen in time. *teamslice.Manager is one.
type Slices interface {
	Freeze(ctx context.Context, key teamkey.Key) error
	Thaw(key teamkey.Key) error
}

// Taps acts on the network taps of one team's VMs and no other's.
type Taps interface {
	// BlockNew stops new connections; open ones go on.
	BlockNew(key teamkey.Key) error
	// Cut stops all traffic.
	Cut(key teamkey.Key) error
	// Restore lifts both.
	Restore(key teamkey.Key) error
}

// FenceState is where one team's fence stands.
type FenceState int

const (
	FenceOpen FenceState = iota
	// FenceBlocked: new connections are blocked, VMs run.
	FenceBlocked
	// FenceHeld: the team is fenced until its controller thaws it.
	FenceHeld
)

type teamFence struct {
	state       FenceState
	last        time.Time
	planned     bool
	lastPlanned time.Time
	ops         int
	// frozen is false while a held team's freeze is still owed: an
	// operation was in flight, or the freeze was not confirmed.
	frozen   bool
	freezing bool
	// thawed: the slice was thawed while a freeze was being confirmed, so
	// that freeze's answer does not say the slice is frozen.
	thawed bool
}

// Fence freezes one team's VMs when the worker loses that team's
// controller. Each team has its own timer; nothing here acts on two teams
// at once.
type Fence struct {
	times  FenceTimes
	slices Slices
	taps   Taps

	mu    sync.Mutex
	teams map[teamkey.Key]*teamFence
	// rises counts the rises of each team's epoch that Guard's worker
	// told of, and late keeps what a rise could not do until the next
	// Tick returns it.
	rises map[teamkey.Key]uint64
	late  []error
}

// Guard has w tell the fence of each rise of a team's epoch as it is
// stored, so that a team the rise leaves with a displaced VM is held, its
// taps cut and its freeze begun in that same call, whatever its
// controllers answer. The team stays held until none of its VMs is
// displaced. It is called before a link opens.
//
// w tells under its own lock, so the fence never asks w anything while it
// holds its own.
func (f *Fence) Guard(w *Worker) {
	w.onRise(f.rose)
}

// rose is told by the checks, under their lock, that team's epoch rose at
// now, and whether that left a VM of the team displaced.
func (f *Fence) rose(team teamkey.Key, displaced bool, now time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.rises == nil {
		f.rises = map[teamkey.Key]uint64{}
	}
	f.rises[team]++
	if !displaced {
		return
	}
	t := f.hold(team, now)
	if err := f.taps.Cut(team); err != nil {
		f.late = append(f.late, fmt.Errorf("fence %s: %w", team, err))
	}
	// With an operation in flight the freeze is owed to the next move.
	if t.ops > 0 || t.frozen || t.freezing {
		return
	}
	t.freezing = true
	go func() {
		// Its own wait: no other team's freeze holds this one up.
		ctx, cancel := context.WithTimeout(context.Background(), f.times.PlannedGap)
		defer cancel()
		err := f.slices.Freeze(ctx, team)
		f.mu.Lock()
		defer f.mu.Unlock()
		if err = f.froze(team, t, err); err != nil {
			f.late = append(f.late, fmt.Errorf("fence %s: %w", team, err))
		}
	}()
}

// froze takes the answer err of a freeze of team's slice that was being
// confirmed, and returns what is left to report. mu is held.
func (f *Fence) froze(team teamkey.Key, t *teamFence, err error) error {
	t.freezing = false
	thawed := t.thawed
	t.thawed = false
	switch {
	case t.state != FenceHeld:
		// Thawed while the freeze was being confirmed.
		return f.slices.Thaw(team)
	case err != nil:
		return errors.Join(err, f.taps.Cut(team))
	case !thawed:
		t.frozen = true
	}
	return nil
}

// Frozen reports whether team is held with its slice's freeze confirmed
// and nothing of it in flight: no operation, no freeze being confirmed
// and no thaw since. A thaw waits for the caller's read to end, and is
// refused while the team has a displaced VM.
func (f *Fence) Frozen(team teamkey.Key) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.teams[team]
	return ok && t.state == FenceHeld && t.frozen && !t.freezing && !t.thawed && t.ops == 0
}

// FrozenRead is Frozen of team, and whether the fence knows it. It knows
// a team it holds frozen, and one it does not hold with no freeze of it
// being confirmed. It does not know a team it never watched, or a held
// team whose freeze is owed, failed, is being confirmed or was thawed
// meanwhile: frozen is then false and says nothing.
func (f *Fence) FrozenRead(team teamkey.Key) (frozen, known bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.teams[team]
	if !ok {
		return false, false
	}
	frozen = t.state == FenceHeld && t.frozen && !t.freezing && !t.thawed && t.ops == 0
	return frozen, frozen || t.state != FenceHeld && !t.freezing
}

func NewFence(times FenceTimes, slices Slices, taps Taps) (*Fence, error) {
	if times.BlockAfter <= 0 || times.LinkGrace < times.BlockAfter || times.PlannedGap < times.LinkGrace || times.PlannedEvery <= 0 || times.HardAfter != 0 && times.HardAfter < times.PlannedGap {
		return nil, fmt.Errorf("workercheck: fence times %+v are not in order", times)
	}
	return &Fence{times: times, slices: slices, taps: taps, teams: map[teamkey.Key]*teamFence{}}, nil
}

// Watch starts team's timer at now, when its controller's first link
// opens. A team already watched keeps its timer.
func (f *Fence) Watch(team teamkey.Key, now time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.teams[team]; !ok {
		f.teams[team] = &teamFence{last: now}
	}
}

// Recover is the first call of a restarted worker, made while the slice
// above every team is still frozen. It holds and freezes each team in
// teams, so that lifting the freeze above them lets none run. The caller
// lifts that freeze only after a nil error.
func (f *Fence) Recover(ctx context.Context, teams []teamkey.Key, now time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	var errs []error
	for _, team := range teams {
		t := &teamFence{state: FenceHeld, last: now}
		f.teams[team] = t
		if err := f.taps.Cut(team); err != nil {
			errs = append(errs, err)
		}
		if err := f.slices.Freeze(ctx, team); err != nil {
			errs = append(errs, err)
			continue
		}
		t.frozen = true
	}
	return errors.Join(errs...)
}

// Heartbeat records an answered heartbeat from team's controller.
// restarting is the controller saying it restarts on purpose. A held team
// stays held: only Thaw lifts a fence.
func (f *Fence) Heartbeat(team teamkey.Key, now time.Time, restarting bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.teams[team]
	if !ok || t.state == FenceHeld {
		return nil
	}
	t.last = now
	t.planned = false
	if restarting && (t.lastPlanned.IsZero() || now.Sub(t.lastPlanned) >= f.times.PlannedEvery) {
		t.planned = true
		t.lastPlanned = now
	}
	if t.state == FenceBlocked {
		if err := f.taps.Restore(team); err != nil {
			return err
		}
		t.state = FenceOpen
	}
	return nil
}

// Begin marks an operation on one of team's VMs as in flight. It is
// refused while the team is held. The caller calls done when it ends.
func (f *Fence) Begin(team teamkey.Key) (done func(), err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.teams[team]
	if !ok {
		return nil, fmt.Errorf("workercheck: team %s is not watched", team)
	}
	if t.state == FenceHeld {
		return nil, fmt.Errorf("workercheck: team %s is fenced", team)
	}
	t.ops++
	return sync.OnceFunc(func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		t.ops--
	}), nil
}

// Forwarding reports whether anything from team's VMs may go to a
// controller.
func (f *Fence) Forwarding(team teamkey.Key) bool {
	return f.State(team) != FenceHeld
}

func (f *Fence) State(team teamkey.Key) FenceState {
	f.mu.Lock()
	defer f.mu.Unlock()
	if t, ok := f.teams[team]; ok {
		return t.state
	}
	return FenceOpen
}

// Tick moves every team's fence to where now puts it. One team's error
// does not stop the others, and a freeze that is slow to confirm holds up
// no other team's: Tick may be called again while one is still waiting.
func (f *Fence) Tick(ctx context.Context, now time.Time) error {
	var (
		wg   sync.WaitGroup
		errs []error
	)
	fail := func(team teamkey.Key, err error) {
		if err != nil {
			errs = append(errs, fmt.Errorf("fence %s: %w", team, err))
		}
	}
	f.mu.Lock()
	errs, f.late = append(errs, f.late...), nil
	for team, t := range f.teams {
		freeze, err := f.tick(team, t, now)
		fail(team, err)
		if !freeze {
			continue
		}
		t.freezing = true
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := f.slices.Freeze(ctx, team)
			f.mu.Lock()
			defer f.mu.Unlock()
			fail(team, f.froze(team, t, err))
		}()
	}
	f.mu.Unlock()
	wg.Wait()
	f.mu.Lock()
	defer f.mu.Unlock()
	return errors.Join(errs...)
}

// hold holds team from now on, watched or not. mu is held.
func (f *Fence) hold(team teamkey.Key, now time.Time) *teamFence {
	t, ok := f.teams[team]
	if !ok {
		t = &teamFence{last: now}
		f.teams[team] = t
	}
	t.state = FenceHeld
	return t
}

// tick moves one team's state and reports whether its slice is to be
// frozen now.
func (f *Fence) tick(team teamkey.Key, t *teamFence, now time.Time) (freeze bool, err error) {
	silent := now.Sub(t.last)
	grace := f.times.LinkGrace
	if t.planned {
		grace = f.times.PlannedGap
	}
	if t.state == FenceOpen && silent >= f.times.BlockAfter {
		if err = f.taps.BlockNew(team); err == nil {
			t.state = FenceBlocked
		}
	}
	// A team whose taps did not take the block is held all the same.
	if t.state != FenceHeld && silent >= grace {
		t.state = FenceHeld
	}
	if t.state != FenceHeld || t.frozen || t.freezing {
		return false, err
	}
	if t.ops > 0 && (f.times.HardAfter == 0 || silent < f.times.HardAfter) {
		return false, errors.Join(err, f.taps.Cut(team))
	}
	return true, err
}

// Thaw lifts the fence of l's team, for a thaw that arrived on l. Only a
// live link at the team's current epoch lifts it, and only for its own
// team. While w reads a VM of the team as displaced nothing is lifted and
// the team is held: a thaw would run a VM no linked controller stops.
func (f *Fence) Thaw(w *Worker, l *Link, now time.Time) error {
	if l == nil {
		return fmt.Errorf("workercheck: thaw: %w", ErrLinkClosed)
	}
	team := l.Team
	f.mu.Lock()
	rises := f.rises[team]
	f.mu.Unlock()
	// The checks are read with the fence's lock free, since they tell of a
	// rise under their own. A rise stored after this read is counted.
	live := w.Current(l)
	displaced := slices.ContainsFunc(w.Displaced(), func(d Displaced) bool { return d.Team == team })
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case !live || f.rises[team] != rises:
		return fmt.Errorf("workercheck: thaw: %w", ErrLinkClosed)
	case displaced:
		f.hold(team, now)
		return fmt.Errorf("workercheck: thaw team %s: %w", team, ErrDisplaced)
	}
	t, ok := f.teams[team]
	if !ok || t.state != FenceHeld {
		return nil
	}
	if err := f.slices.Thaw(team); err != nil {
		return err
	}
	// The slice runs again: a team the taps leave held owes its freeze.
	t.frozen = false
	t.thawed = t.freezing
	if err := f.taps.Restore(team); err != nil {
		return err
	}
	*t = teamFence{last: now, lastPlanned: t.lastPlanned, ops: t.ops, freezing: t.freezing, thawed: t.thawed}
	return nil
}
