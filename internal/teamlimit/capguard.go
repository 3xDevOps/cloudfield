package teamlimit

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/3xDevOps/cloudfield/internal/teamkey"
	"github.com/3xDevOps/cloudfield/internal/teamslice"
)

// ErrPending is returned by CapGuard.BeforeCap while a team's slice is not
// yet known to hold less than the guard line of a cap. The caller keeps the
// cap it has and asks again.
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
type CapGuard struct {
	Settings Settings
	Slice    Slice
	VMs      VMs

	mu    sync.Mutex
	teams map[teamkey.Key]*guarded
}

// guarded is what a CapGuard remembers of one team between readings.
type guarded struct {
	// busy is set while a call acts for the team, so two never stop or
	// freeze its VMs at once.
	busy   bool
	held   map[string]uint64
	frozen map[string]bool
}

// BeforeCap returns nil when team key's slice may be given a memory cap of
// capBytes: the cap is off, the slice is not there yet, or a reading taken
// in this call is under the guard line. Otherwise it takes one step, the
// longest paused VM stopped or the VMs that grew since the last call
// frozen, and returns an error that wraps ErrPending. A step never makes a
// call return nil: only the next call's reading does.
//
// Called on a timer with the cap a slice already has, it is the guard of
// that cap. It thaws what it froze once a reading is under the line.
func (g *CapGuard) BeforeCap(ctx context.Context, key teamkey.Key, capBytes int64) error {
	limits := Limits{MemoryBytes: capBytes}
	if err := g.Settings.validate(limits); err != nil {
		return err
	}
	if !key.Valid() {
		return fmt.Errorf("team limit: team key %q is not valid", key)
	}
	if !g.Settings.MemoryCap || capBytes == 0 {
		return nil
	}
	team, ok := g.enter(key)
	if !ok {
		return fmt.Errorf("%w: another check of team %s is acting", ErrPending, key)
	}
	defer g.leave(team)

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
	d, err := g.Settings.Guard(key, limits, usage.MemoryBytes, vms)
	if err != nil {
		return err
	}
	if !d.Over {
		for id := range team.frozen {
			if err = g.VMs.Thaw(ctx, key, id); err != nil {
				return fmt.Errorf("%w: thaw VM %s of team %s: %w", ErrPending, id, key, err)
			}
			delete(team.frozen, id)
		}
		return nil
	}
	if len(d.Stop) > 0 {
		if err = g.VMs.Stop(ctx, key, d.Stop[0]); err != nil {
			return fmt.Errorf("%w: stop paused VM %s of team %s: %w", ErrPending, d.Stop[0].ID, key, err)
		}
		return fmt.Errorf("%w: team %s holds %d bytes, at its guard line of %d; stopped its longest paused VM %s", ErrPending, key, usage.MemoryBytes, d.LineBytes, d.Stop[0].ID)
	}
	for _, v := range d.Freeze {
		if team.frozen[v.ID] {
			continue
		}
		if err = g.VMs.Freeze(ctx, key, v); err != nil {
			return fmt.Errorf("%w: freeze VM %s of team %s: %w", ErrPending, v.ID, key, err)
		}
		if team.frozen == nil {
			team.frozen = map[string]bool{}
		}
		team.frozen[v.ID] = true
	}
	return fmt.Errorf("%w: team %s holds %d bytes, at its guard line of %d, with no paused VM to stop; %d of its VMs are frozen", ErrPending, key, usage.MemoryBytes, d.LineBytes, len(team.frozen))
}

func (g *CapGuard) enter(key teamkey.Key) (*guarded, bool) {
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
	if team.busy {
		return nil, false
	}
	team.busy = true
	return team, true
}

func (g *CapGuard) leave(team *guarded) {
	g.mu.Lock()
	team.busy = false
	g.mu.Unlock()
}
