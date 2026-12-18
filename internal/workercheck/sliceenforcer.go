package workercheck

import (
	"context"
	"errors"
	"maps"
	"slices"
	"sync"

	"github.com/3xDevOps/cloudfield/internal/operator"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
	"github.com/3xDevOps/cloudfield/internal/teamslice"
)

// SliceEnforcer is the Enforcer of a machine that keeps each team in a slice of
// its own. Every field is needed.
type SliceEnforcer struct {
	Manager *teamslice.Manager
	// DataDir holds each team's folder.
	DataDir string
	// Base is the operator's values for this machine. A settings document
	// replaces the session CPU floor and the wake allowance in it.
	Base teamslice.Settings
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
	limits   map[teamkey.Key]operator.Limits
}

func (s *SliceEnforcer) apply(ctx context.Context, team teamkey.Key, l operator.Limits, set Settings) error {
	base := s.Base
	if set.CPUFloorMillicores != nil {
		base.SlotFloorMilliCores = *set.CPUFloorMillicores
	}
	if set.WakeAllowanceMilli != nil {
		base.WakeAllowance = *set.WakeAllowanceMilli
	}
	return s.Manager.Apply(ctx, team, teamslice.Shape{
		ReservedMilliCores: base.ReservedMilliCores(s.Team(team)),
		CPUQuotaMilliCores: int64(l.VCPUs) * 1000,
		MemoryMaxBytes:     l.MemoryBytes,
	})
}

func (s *SliceEnforcer) TeamLimits(ctx context.Context, team teamkey.Key, l operator.Limits) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.apply(ctx, team, l, s.settings); err != nil {
		return err
	}
	if s.limits == nil {
		s.limits = map[teamkey.Key]operator.Limits{}
	}
	s.limits[team] = l
	return nil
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
	if _, err := teamslice.RemoveTeam(s.DataDir, team, func(entry string) bool { return s.Receipt(team, entry) }); err != nil {
		return err
	}
	delete(s.limits, team)
	return nil
}
