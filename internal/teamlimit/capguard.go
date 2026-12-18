package teamlimit

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/3xDevOps/cloudfield/internal/teamkey"
	"github.com/3xDevOps/cloudfield/internal/teamslice"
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
	// List is the team's VMs on this machine now. Grew is not read.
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
	// freeze or thaw its VMs at once. mu guards busy, applied and
	// prepared; the rest belongs to the call that holds busy.
	busy bool
	// applied is the cap the slice has, as AfterCap was last told.
	applied int64
	// prepared is the cap BeforeCap was last asked about, until AfterCap
	// reports a cap. What was frozen for it stays frozen till then.
	prepared int64
	held     map[string]uint64
	frozen   map[string]bool
}

// caps is the cap a call steps against and the one it thaws under, 0 for
// none.
type caps struct{ act, release int64 }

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
	return g.run(ctx, key, func(team *guarded) caps {
		team.prepared = capBytes
		return caps{act: capBytes}
	}, true, false)
}

// AfterCap is told that team key's slice now has a memory cap of capBytes,
// 0 for none. It thaws what the guard froze when the cap is off or a
// reading is under its guard line, and stops and freezes nothing. On an
// error the cap is still recorded, and Check finishes the thaw.
func (g *CapGuard) AfterCap(ctx context.Context, key teamkey.Key, capBytes int64) error {
	return g.run(ctx, key, func(team *guarded) caps {
		team.applied, team.prepared = capBytes, 0
		return caps{release: capBytes}
	}, false, true)
}

// Check guards the cap AfterCap was last told of: a step as in BeforeCap
// when the slice is at its guard line, and a thaw of what the guard froze
// when it is under that line and under the line of a lower cap BeforeCap
// prepares. It steps only while that cap is still the one applied.
func (g *CapGuard) Check(ctx context.Context, key teamkey.Key) error {
	return g.run(ctx, key, func(team *guarded) caps {
		c := caps{act: team.applied, release: team.applied}
		if team.prepared > 0 && (c.release == 0 || team.prepared < c.release) {
			c.release = team.prepared
		}
		return c
	}, true, true)
}

// run reads team key's slice against the caps that capsOf gives, which it
// calls with g.mu held. It steps only with act and thaws only with release.
func (g *CapGuard) run(ctx context.Context, key teamkey.Key, capsOf func(*guarded) caps, act, release bool) error {
	if !key.Valid() {
		return fmt.Errorf("team limit: team key %q is not valid", key)
	}
	team, c, entered := g.enter(key, capsOf)
	if !g.Settings.MemoryCap {
		c = caps{}
	}
	err := errors.Join(g.Settings.validate(Limits{MemoryBytes: c.act}), g.Settings.validate(Limits{MemoryBytes: c.release}))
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

	if c.act == 0 && c.release == 0 {
		if release {
			return g.thaw(ctx, key, team)
		}
		return nil
	}
	state, err := g.Slice.State(key)
	if err != nil {
		return fmt.Errorf("%w: read the slice of team %s: %w", ErrPending, key, err)
	}
	if !state.Exists {
		team.held, team.frozen = nil, nil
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
	before := team.held
	team.held = make(map[string]uint64, len(vms))
	for i, v := range vms {
		last, seen := before[v.ID]
		vms[i].Grew = seen && v.MemoryBytes > last
		team.held[v.ID] = v.MemoryBytes
	}
	// A VM that is gone has nothing to thaw.
	for id := range team.frozen {
		if _, listed := team.held[id]; !listed {
			delete(team.frozen, id)
		}
	}
	if act {
		d, guardErr := g.Settings.Guard(key, Limits{MemoryBytes: c.act}, usage.MemoryBytes, vms)
		if guardErr != nil {
			return guardErr
		}
		if d.Over {
			return g.step(ctx, key, team, c.act, capsOf, usage.MemoryBytes, d)
		}
	}
	if release {
		d, guardErr := g.Settings.Guard(key, Limits{MemoryBytes: c.release}, usage.MemoryBytes, nil)
		if guardErr != nil {
			return guardErr
		}
		if !d.Over {
			return g.thaw(ctx, key, team)
		}
	}
	return nil
}

// step takes the one step d asks for and returns why the cap waits.
func (g *CapGuard) step(ctx context.Context, key teamkey.Key, team *guarded, capBytes int64, capsOf func(*guarded) caps, used uint64, d Decision) error {
	// The reading took time: a cap set meanwhile is another cap's line.
	g.mu.Lock()
	now := capsOf(team).act
	g.mu.Unlock()
	if g.Settings.MemoryCap && now != capBytes {
		return fmt.Errorf("%w: the cap of team %s changed from %d to %d bytes during the check", ErrPending, key, capBytes, now)
	}
	if len(d.Stop) > 0 {
		if err := g.VMs.Stop(ctx, key, d.Stop[0]); err != nil {
			return fmt.Errorf("%w: stop paused VM %s of team %s: %w", ErrPending, d.Stop[0].ID, key, err)
		}
		return fmt.Errorf("%w: team %s holds %d bytes, at its guard line of %d; stopped its longest paused VM %s", ErrPending, key, used, d.LineBytes, d.Stop[0].ID)
	}
	for _, v := range d.Freeze {
		if team.frozen[v.ID] {
			continue
		}
		if err := g.VMs.Freeze(ctx, key, v); err != nil {
			return fmt.Errorf("%w: freeze VM %s of team %s: %w", ErrPending, v.ID, key, err)
		}
		if team.frozen == nil {
			team.frozen = map[string]bool{}
		}
		team.frozen[v.ID] = true
	}
	return fmt.Errorf("%w: team %s holds %d bytes, at its guard line of %d, with no paused VM to stop; %d of its VMs are frozen", ErrPending, key, used, d.LineBytes, len(team.frozen))
}

func (g *CapGuard) thaw(ctx context.Context, key teamkey.Key, team *guarded) error {
	for id := range team.frozen {
		if err := g.VMs.Thaw(ctx, key, id); err != nil {
			return fmt.Errorf("%w: thaw VM %s of team %s: %w", ErrPending, id, key, err)
		}
		delete(team.frozen, id)
	}
	return nil
}

// enter gives the call team key, unless another call has it. capsOf runs
// either way, so a cap AfterCap reports is recorded even then.
func (g *CapGuard) enter(key teamkey.Key, capsOf func(*guarded) caps) (*guarded, caps, bool) {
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
	c := capsOf(team)
	if team.busy {
		return team, c, false
	}
	team.busy = true
	return team, c, true
}

func (g *CapGuard) leave(team *guarded) {
	g.mu.Lock()
	team.busy = false
	g.mu.Unlock()
}
