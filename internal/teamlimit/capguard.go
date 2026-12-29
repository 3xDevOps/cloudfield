package teamlimit

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/teamslice"
)

// ErrPending is returned by a CapGuard while a team's slice is not yet
// known to hold less than the guard line of a cap, or while it could not
// finish. The caller changes nothing and asks again.
var ErrPending = errors.New("team limit: the memory cap waits")

// Slice is the part of teamslice.Manager a CapGuard reads.
type Slice interface {
	State(key teamkey.Key) (teamslice.State, error)
	Usage(key teamkey.Key) (teamslice.Usage, error)
}

// VMs is what a CapGuard needs of the runtime that owns a team's VMs. Each
// call is for one team and one VM of it, and the runtime checks both again:
// it refuses a VM that is no longer that team's or no longer as vm says.
type VMs interface {
	// List is the team's VMs on this machine now. Grew is not read. A VM
	// that Freeze stopped keeps the state it had: Paused is only a VM its
	// user paused, which the guard may stop. Use a generation-specific ID,
	// measured working set, durable pause time and current question status
	// (KeepPaused). Return an error if any required input is unknown.
	// Serialize each action with resume and recheck eligibility under that lock.
	List(ctx context.Context, key teamkey.Key) ([]teamslice.VM, error)
	// Stop ends a paused VM and keeps its disks.
	Stop(ctx context.Context, key teamkey.Key, vm teamslice.VM) error
	// Freeze stops a running VM where it is, and Thaw lets it run on.
	Freeze(ctx context.Context, key teamkey.Key, vm teamslice.VM) error
	Thaw(ctx context.Context, key teamkey.Key, id string) error
}

// CapGuard acts on what Settings.Guard decides, one team at a time. Every
// field is needed.
//
// Whoever sets a team's cap calls BeforeCap, sets the cap when that
// returns nil, and then calls AfterCap. A timer calls Check.
//
// A cap is guarded under the Settings of the call that reported it, so
// changing Settings moves no line until AfterCap is called.
type CapGuard struct {
	Settings Settings
	Slice    Slice
	VMs      VMs

	mu    sync.Mutex
	teams map[teamkey.Key]*guarded
}

// guarded is what a CapGuard remembers of one team between readings.
type guarded struct {
	// busy is set while a call acts for the team, so two never stop,
	// freeze or thaw its VMs at once. mu guards busy and caps; the rest
	// belongs to the call that holds busy.
	busy bool
	caps
	held   map[string]uint64
	frozen map[string]bool
	// owed is the VMs that grew and that no call has frozen yet: a freeze
	// failed or was not reached. They count as grown until a reading is
	// under the line.
	owed map[string]bool
}

// limit is a cap and the Settings it was reported under.
type limit struct {
	settings Settings
	bytes    int64
}

func (l limit) on() bool { return l.settings.MemoryCap && l.bytes != 0 }

func (l limit) validate() error { return l.settings.validate(Limits{MemoryBytes: l.bytes}) }

func (l limit) guard(key teamkey.Key, used uint64, vms []teamslice.VM) (Decision, error) {
	return l.settings.Guard(key, Limits{MemoryBytes: l.bytes}, used, vms)
}

type caps struct {
	// applied is the cap the slice has, as AfterCap was last told.
	applied limit
	// prepared is the cap BeforeCap was last asked about, until AfterCap
	// reports a cap. What was frozen for it stays frozen till then.
	prepared limit
}

// BeforeCap returns nil when team key's slice may be given a memory cap of
// capBytes: the cap is off, the slice is not there yet, or a reading taken
// in this call is under the cap's guard line. Otherwise it takes one step,
// the longest paused VM stopped or the VMs that grew since the last reading
// frozen, and returns an error that wraps ErrPending. A step never makes a
// call return nil: only the next call's reading does. It thaws nothing: the
// slice still has its old cap.
//
// Until AfterCap is called, Check thaws nothing that is over this cap's
// line. A caller that gives the cap up calls AfterCap with the cap the
// slice still has.
func (g *CapGuard) BeforeCap(ctx context.Context, key teamkey.Key, capBytes int64) error {
	prepared := limit{g.Settings, capBytes}
	if err := prepared.validate(); err != nil {
		return err
	}
	return g.run(ctx, key, func(team *guarded) { team.prepared = prepared }, func(c caps) limit { return c.prepared }, false)
}

// AfterCap is told that team key's slice now has a memory cap of capBytes,
// 0 for none. It thaws what the guard froze when the cap is off or a
// reading is under its guard line, and stops and freezes nothing. On an
// error the cap is still recorded, and Check finishes the thaw.
func (g *CapGuard) AfterCap(ctx context.Context, key teamkey.Key, capBytes int64) error {
	applied := limit{g.Settings, capBytes}
	return g.run(ctx, key, func(team *guarded) { team.caps = caps{applied: applied} }, nil, true)
}

// Check guards the cap AfterCap was last told of: a step as in BeforeCap
// when the slice is at its guard line, and a thaw of what the guard froze
// when it is under that line and under the line of a cap BeforeCap
// prepares.
func (g *CapGuard) Check(ctx context.Context, key teamkey.Key) error {
	return g.run(ctx, key, func(*guarded) {}, func(c caps) limit { return c.applied }, true)
}

// run reads team key's slice against its caps once record, called with
// g.mu held, has changed them. It steps against the cap that stepFor
// picks, or not at all without one, and thaws only with release, under
// both caps.
func (g *CapGuard) run(ctx context.Context, key teamkey.Key, record func(*guarded), stepFor func(caps) limit, release bool) error {
	if !key.Valid() {
		return fmt.Errorf("team limit: team key %q is not valid", key)
	}
	team, c, entered := g.enter(key, record)
	var act limit
	if stepFor != nil {
		act = stepFor(c)
	}
	var err error
	guarding := act.on()
	if release {
		err = errors.Join(c.applied.validate(), c.prepared.validate())
		guarding = c.applied.on() || c.prepared.on()
	}
	if err != nil {
		if entered {
			g.leave(team)
		}
		return err
	}
	if !entered {
		return fmt.Errorf("%w: another check of team %s is acting", ErrPending, key)
	}
	defer g.leave(team)

	if !guarding {
		if !release {
			return nil
		}
		if len(team.frozen) > 0 {
			vms, listErr := g.VMs.List(ctx, key)
			if listErr != nil {
				return fmt.Errorf("%w: list the VMs of team %s: %w", ErrPending, key, listErr)
			}
			// A VM that is gone has nothing to thaw, and the runtime may
			// refuse it.
			for id := range team.frozen {
				if !slices.ContainsFunc(vms, func(v teamslice.VM) bool { return v.Team == key && v.ID == id }) {
					delete(team.frozen, id)
				}
			}
		}
		return g.thaw(ctx, key, team, c)
	}
	state, err := g.Slice.State(key)
	if err != nil {
		return fmt.Errorf("%w: read the slice of team %s: %w", ErrPending, key, err)
	}
	if !state.Exists {
		team.held, team.frozen, team.owed = nil, nil, nil
		return nil
	}
	usage, err := g.Slice.Usage(key)
	if err != nil {
		return fmt.Errorf("%w: read what the slice of team %s holds: %w", ErrPending, key, err)
	}
	vms, err := g.VMs.List(ctx, key)
	if err != nil {
		return fmt.Errorf("%w: list the VMs of team %s: %w", ErrPending, key, err)
	}
	held, err := readings(key, vms)
	if err != nil {
		return err
	}
	for i, v := range vms {
		last, seen := team.held[v.ID]
		vms[i].Grew = seen && v.MemoryBytes > last || team.owed[v.ID]
	}
	team.held = held
	// A VM that is gone has nothing to freeze or thaw.
	for id := range team.frozen {
		if _, listed := team.held[id]; !listed {
			delete(team.frozen, id)
		}
	}
	for id := range team.owed {
		if _, listed := team.held[id]; !listed {
			delete(team.owed, id)
		}
	}
	if stepFor != nil {
		d, guardErr := act.guard(key, usage.MemoryBytes, vms)
		if guardErr != nil {
			return guardErr
		}
		if d.Over {
			return g.step(ctx, key, team, c, act, usage.MemoryBytes, d)
		}
	}
	below, guardErr := c.belowBoth(key, usage.MemoryBytes)
	// Only a call that releases has checked the cap it does not step for.
	if guardErr != nil && release {
		return guardErr
	}
	if !below {
		return nil
	}
	team.owed = nil
	if release {
		return g.thaw(ctx, key, team, c)
	}
	return nil
}

func (c caps) belowBoth(key teamkey.Key, used uint64) (bool, error) {
	for _, l := range []limit{c.applied, c.prepared} {
		d, err := l.guard(key, used, nil)
		if err != nil || d.Over {
			return false, err
		}
	}
	return true, nil
}

func readings(key teamkey.Key, vms []teamslice.VM) (map[string]uint64, error) {
	held := make(map[string]uint64, len(vms))
	for _, v := range vms {
		if v.Team != key {
			continue
		}
		_, duplicate := held[v.ID]
		if duplicate || v.ID == "" || v.State < teamslice.Paused || v.State > teamslice.AwakeWorking ||
			v.State == teamslice.Paused && !v.KeepPaused && v.PausedSince.IsZero() {
			return nil, fmt.Errorf("%w: ambiguous VM %q for team %s", ErrPending, v.ID, key)
		}
		held[v.ID] = v.MemoryBytes
	}
	return held, nil
}

// A stale freeze candidate skips only that VM. A change to the team's
// pressure, caps or stop order ends the whole step.
func (g *CapGuard) confirm(ctx context.Context, key teamkey.Key, team *guarded, c caps, l limit, target teamslice.VM) (bool, error) {
	vms, err := g.VMs.List(ctx, key)
	if err != nil {
		return false, fmt.Errorf("%w: refresh team %s: %w", ErrPending, key, err)
	}
	if _, err = readings(key, vms); err != nil {
		return false, err
	}
	for i, v := range vms {
		vms[i].Grew = v.ID == target.ID && v.MemoryBytes >= target.MemoryBytes
	}
	usage, err := g.Slice.Usage(key)
	if err != nil {
		return false, fmt.Errorf("%w: refresh usage of team %s: %w", ErrPending, key, err)
	}
	d, err := l.guard(key, usage.MemoryBytes, vms)
	if err != nil {
		return false, err
	}
	if err = ctx.Err(); err != nil {
		return false, errors.Join(ErrPending, err)
	}
	if err = g.unchanged(key, team, c); err != nil {
		return false, err
	}
	if !d.Over {
		below, guardErr := c.belowBoth(key, usage.MemoryBytes)
		if below {
			team.owed = nil
		}
		return false, errors.Join(fmt.Errorf("%w: pressure fell for team %s", ErrPending, key), guardErr)
	}
	if target.State == teamslice.Paused {
		if len(d.Stop) == 0 || d.Stop[0].ID != target.ID || !d.Stop[0].PausedSince.Equal(target.PausedSince) {
			return false, fmt.Errorf("%w: stop decision changed for team %s", ErrPending, key)
		}
		return true, nil
	}
	if len(d.Stop) > 0 {
		return false, fmt.Errorf("%w: stop decision changed for team %s", ErrPending, key)
	}
	return len(d.Freeze) > 0 && d.Freeze[0].State == target.State, nil
}

// step takes the one step d asks for and returns why the cap waits.
func (g *CapGuard) step(ctx context.Context, key teamkey.Key, team *guarded, c caps, act limit, used uint64, d Decision) error {
	for _, v := range d.Freeze {
		if team.frozen[v.ID] {
			continue
		}
		if team.owed == nil {
			team.owed = map[string]bool{}
		}
		team.owed[v.ID] = true
	}
	if len(d.Stop) > 0 {
		if _, err := g.confirm(ctx, key, team, c, act, d.Stop[0]); err != nil {
			return err
		}
		if err := g.VMs.Stop(ctx, key, d.Stop[0]); err != nil {
			return fmt.Errorf("%w: stop paused VM %s of team %s: %w", ErrPending, d.Stop[0].ID, key, err)
		}
		return fmt.Errorf("%w: team %s holds %d bytes, at its guard line of %d; stopped its longest paused VM %s", ErrPending, key, used, d.LineBytes, d.Stop[0].ID)
	}
	var failed []error
	for _, v := range d.Freeze {
		if team.frozen[v.ID] {
			continue
		}
		freeze, err := g.confirm(ctx, key, team, c, act, v)
		if err != nil {
			return errors.Join(append(failed, err)...)
		}
		if !freeze {
			continue
		}
		if err = g.VMs.Freeze(ctx, key, v); err != nil {
			failed = append(failed, fmt.Errorf("%w: freeze VM %s of team %s: %w", ErrPending, v.ID, key, err))
			continue
		}
		if team.frozen == nil {
			team.frozen = map[string]bool{}
		}
		team.frozen[v.ID] = true
		delete(team.owed, v.ID)
	}
	if len(failed) > 0 {
		return errors.Join(failed...)
	}
	return fmt.Errorf("%w: team %s holds %d bytes, at its guard line of %d, with no paused VM to stop; %d of its VMs are frozen", ErrPending, key, used, d.LineBytes, len(team.frozen))
}

// thaw runs only after a reading under every line, or with no cap.
func (g *CapGuard) thaw(ctx context.Context, key teamkey.Key, team *guarded, c caps) error {
	team.owed = nil
	for id := range team.frozen {
		if err := g.unchanged(key, team, c); err != nil {
			return err
		}
		if err := g.VMs.Thaw(ctx, key, id); err != nil {
			return fmt.Errorf("%w: thaw VM %s of team %s: %w", ErrPending, id, key, err)
		}
		delete(team.frozen, id)
	}
	return nil
}

// unchanged is asked before each stop, freeze and thaw. The reading and
// every callback took time: a cap prepared or reported meanwhile is another
// line, and the call that read under c does nothing more.
func (g *CapGuard) unchanged(key teamkey.Key, team *guarded, c caps) error {
	g.mu.Lock()
	now := team.caps
	g.mu.Unlock()
	if now != c {
		return fmt.Errorf("%w: a cap of team %s changed during the check, from %d applied and %d prepared to %d and %d bytes", ErrPending, key, c.applied.bytes, c.prepared.bytes, now.applied.bytes, now.prepared.bytes)
	}
	return nil
}

// enter gives the call team key, unless another call has it. record runs
// either way, so a cap AfterCap reports is recorded even then.
func (g *CapGuard) enter(key teamkey.Key, record func(*guarded)) (*guarded, caps, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.teams == nil {
		g.teams = map[teamkey.Key]*guarded{}
	}
	team := g.teams[key]
	if team == nil {
		team = &guarded{}
		g.teams[key] = team
	}
	record(team)
	if team.busy {
		return team, team.caps, false
	}
	team.busy = true
	return team, team.caps, true
}

func (g *CapGuard) leave(team *guarded) {
	g.mu.Lock()
	team.busy = false
	g.mu.Unlock()
}
