package workercheck

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"

	"github.com/cloudfield-ai/cloudfield/internal/operator"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/teamlimit"
	"github.com/cloudfield-ai/cloudfield/internal/teamslice"
)

// SliceEnforcer is the Enforcer of a machine that keeps each team in a
// slice of its own.
type SliceEnforcer struct {
	Manager *teamslice.Manager
	// DataDir holds each team's folder.
	DataDir string
	// Base is the operator's values for this machine. A settings document
	// replaces the session CPU floor and the wake allowance in it.
	Base teamslice.Settings
	// Limit switches the CPU quota and the memory cap on. The zero value
	// sets neither.
	Limit teamlimit.Settings
	// BeforeCap is called with a team's memory cap in bytes each time,
	// before the cap is set on its slice, and refuses a cap the team's
	// memory is not ready for. A machine that sets caps needs it.
	BeforeCap func(ctx context.Context, team teamkey.Key, capBytes int64) error
	// AfterCap, when set, is called each time a team's slice was set,
	// with the cap it now has, 0 for none, and with 0 once the slice is
	// removed.
	AfterCap func(ctx context.Context, team teamkey.Key, capBytes int64) error
	// Team is what a team has on this machine now.
	Team func(teamkey.Key) teamslice.Team
	// Receipt reports whether team's server has confirmed that the bytes
	// of one entry of its folder are durable elsewhere.
	Receipt func(team teamkey.Key, entry string) bool
	// Lifecycle takes the settings no slice carries: when a VM is
	// unloaded and whether a controller may sleep.
	Lifecycle func(ctx context.Context, s Settings) error

	mu       sync.Mutex
	settings Settings
	// limits is what each team was last asked to be held to, set on its
	// slice yet or not: setting every slice again never goes back to a
	// limit from before.
	limits map[teamkey.Key]operator.Limits
}

func (s *SliceEnforcer) apply(ctx context.Context, team teamkey.Key, l operator.Limits, set Settings) error {
	base := s.Base
	if set.CPUFloorMillicores != nil {
		base.SlotFloorMilliCores = *set.CPUFloorMillicores
	}
	if set.WakeAllowanceMilli != nil {
		base.WakeAllowance = *set.WakeAllowanceMilli
	}
	cpu, err := teamlimit.MilliCores(int64(l.VCPUs))
	if err != nil {
		return err
	}
	shape, err := s.Limit.Shape(base.ReservedMilliCores(s.Team(team)), teamlimit.Limits{CPUMilliCores: cpu, MemoryBytes: l.MemoryBytes})
	if err != nil {
		return err
	}
	if shape.MemoryMaxBytes > 0 {
		if s.BeforeCap == nil {
			return fmt.Errorf("team %s: nothing checks a memory cap of %d bytes before it is set", team, shape.MemoryMaxBytes)
		}
		if err := s.BeforeCap(ctx, team, shape.MemoryMaxBytes); err != nil {
			return err
		}
	}
	if err := s.Manager.Apply(ctx, team, shape); err != nil {
		return err
	}
	return s.after(ctx, team, shape.MemoryMaxBytes)
}

func (s *SliceEnforcer) after(ctx context.Context, team teamkey.Key, capBytes int64) error {
	if s.AfterCap == nil {
		return nil
	}
	return s.AfterCap(ctx, team, capBytes)
}

func (s *SliceEnforcer) TeamLimits(ctx context.Context, team teamkey.Key, l operator.Limits) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.limits == nil {
		s.limits = map[teamkey.Key]operator.Limits{}
	}
	s.limits[team] = l
	return s.apply(ctx, team, l, s.settings)
}

// CellSettings sets every slice again: a slice's weight follows the
// session CPU floor and the wake allowance.
func (s *SliceEnforcer) CellSettings(ctx context.Context, set Settings) error {
	if err := s.Lifecycle(ctx, set); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var failed []error
	for _, team := range slices.Sorted(maps.Keys(s.limits)) {
		failed = append(failed, s.apply(ctx, team, s.limits[team], set))
	}
	if err := errors.Join(failed...); err != nil {
		return err
	}
	s.settings = set
	return nil
}

// TeamRemoved stops the team's slice, which refuses while a unit is in it,
// and then clears the team's folder. What has no receipt is kept in the
// folder's quarantine.
func (s *SliceEnforcer) TeamRemoved(ctx context.Context, team teamkey.Key) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.Manager.Remove(ctx, team); err != nil {
		return err
	}
	if err := s.after(ctx, team, 0); err != nil {
		return err
	}
	if _, err := teamslice.RemoveTeam(s.DataDir, team, func(entry string) bool { return s.Receipt(team, entry) }); err != nil {
		return err
	}
	delete(s.limits, team)
	return nil
}
