package resourcemap

import (
	"context"
	"errors"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/operator"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/workersample"
	workerv1 "github.com/cloudfield-ai/cloudfield/wire/worker/v1"
)

type VMKey struct {
	Team       teamkey.Key
	ID         string
	Generation int64
}

type Reading struct {
	At                 time.Time
	UnitInode, CPUUsec uint64
}

// Observe reads one team's inventory once. Pass the returned readings to
// the next observation only. Policy and local limits belong to that team.
func Observe(ctx context.Context, team teamkey.Key, policy *operator.Policy, local operator.Limits, inventory workersample.SessionInventory, previous map[VMKey]Reading, helpers map[VMKey][]HelperSample, at time.Time) (Map, map[VMKey]Reading, error) {
	if !team.Valid() || team == teamkey.Local {
		return Map{}, nil, errors.New("resource map: expected assigned team")
	}
	sessions, err := inventory.Sessions(ctx)
	if err != nil {
		return Map{}, nil, err
	}
	next := make(map[VMKey]Reading)
	seen := make(map[string]bool)
	var vms []VM
	for _, s := range sessions {
		if s.Team != team {
			continue
		}
		if err := workerv1.CheckID(s.ID); err != nil {
			return Map{}, nil, err
		}
		if seen[s.ID] || s.Generation < 1 || s.ReadUsage == nil || (s.State != workersample.Awake && s.State != workersample.Paused && s.State != workersample.Stopped) {
			return Map{}, nil, errors.New("resource map: invalid session inventory")
		}
		seen[s.ID] = true
		key := VMKey{team, s.ID, s.Generation}
		vm := VM{Run: domain.RunID(s.ID), State: State(s.State), CPU: Missing(NotMeasured), Memory: Missing(NotMeasured), Disk: Missing(NotMeasured)}
		use, err := s.ReadUsage(ctx)
		if err != nil {
			vm.CPU, vm.Memory, vm.Disk = Missing(ReadFailed), Missing(ReadFailed), Missing(ReadFailed)
			// A field error leaves the other measurements intact. A stale
			// generation invalidates the entire sample, including helpers.
			if errors.Is(err, workersample.ErrStale) || use == (workersample.Usage{}) {
				vms = append(vms, vm)
				continue
			}
		}
		vm.Helpers = helpers[key]
		if use.MemoryBytes != nil {
			vm.Memory = Known(float64(*use.MemoryBytes))
		}
		if use.DiskBytes != nil {
			vm.Disk = Known(float64(*use.DiskBytes))
		}
		if use.CPUUsec != nil {
			vm.CPU = Missing(NotMeasured)
			next[key] = Reading{at, use.UnitInode, *use.CPUUsec}
			old, ok := previous[key]
			if ok && old.UnitInode == use.UnitInode && *use.CPUUsec >= old.CPUUsec && at.After(old.At) {
				vm.CPUFrom, vm.CPUTo = old.At, at
				vm.CPU = Known(float64(*use.CPUUsec-old.CPUUsec) / 1e6 / at.Sub(old.At).Seconds())
			}
		}
		vms = append(vms, vm)
	}
	if err := ctx.Err(); err != nil {
		return Map{}, nil, err
	}
	l := policy.Lookup(local)
	return Build(vms, Limits{float64(l.VCPUs), float64(l.MemoryBytes), float64(l.DiskBytes)}, at), next, nil
}
