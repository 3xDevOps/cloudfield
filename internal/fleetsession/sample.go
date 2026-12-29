package fleetsession

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/cloudfield-ai/cloudfield/internal/hostvm"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	"github.com/cloudfield-ai/cloudfield/internal/workersample"
)

// SampleTeams is Sources.AssignedTeams. An outstanding deny list may
// name any team. Reading a sample never retries an outstanding write.
func (s *Sessions) SampleTeams() []teamkey.Key {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.denyPending || s.denyOwed {
		return nil
	}
	return s.worker.SampleTeams()
}

// SampleInventory binds Sources.Inventory to the machine's checks and
// vm.Host.SessionMeters. Only ReadUsage measures an individual VM.
func (r *Residents) SampleInventory(list func(context.Context) ([]vm.SessionMeter, error)) workersample.SessionInventory {
	return sampleInventory{r, list}
}

type sampleInventory struct {
	r    *Residents
	list func(context.Context) ([]vm.SessionMeter, error)
}

func (i sampleInventory) Sessions(ctx context.Context) ([]workersample.Session, error) {
	meters := map[string]vm.SessionMeter{}
	census := i.r.Census(func(ctx context.Context) ([]vm.VM, error) {
		all, err := i.list(ctx)
		if err != nil {
			return nil, err
		}
		vms := make([]vm.VM, 0, len(all))
		for _, m := range all {
			if _, seen := meters[m.VM.Key]; seen || m.Read == nil {
				return nil, fmt.Errorf("fleet sessions: duplicate or unreadable VM %q", m.VM.Key)
			}
			meters[m.VM.Key] = m
			vms = append(vms, m.VM)
		}
		return vms, nil
	}, nil)
	found, err := census(ctx)
	if err != nil {
		return nil, err
	}
	sessions := make([]workersample.Session, 0, len(meters))
	for _, v := range found.Sessions {
		team, run := v.ID.Team, v.ID.Session
		key := team.String() + "-" + run
		m, made := meters[key]
		if !made {
			// Accounts also count a create record that made no VM.
			continue
		}
		record := workercheck.Resident{Team: team.String(), Session: run, Generation: int64(v.Generation)}
		state := workersample.Stopped
		switch v.State {
		case VMAwake:
			state = workersample.Awake
		case VMPaused:
			state = workersample.Paused
		}
		// The wire ID stays stable across generations. Neither the local
		// run name nor the generation goes on the wire.
		sum := sha256.Sum256([]byte(key))
		sessions = append(sessions, workersample.Session{
			Team: team, ID: hex.EncodeToString(sum[:16]), Generation: record.Generation, State: state,
			ReadUsage: func(ctx context.Context) (workersample.Usage, error) {
				return i.r.sampleUsage(ctx, record, m)
			},
		})
	}
	return sessions, ctx.Err()
}

func (r *Residents) sampleUsage(ctx context.Context, v workercheck.Resident, m vm.SessionMeter) (workersample.Usage, error) {
	current := func() error {
		if !r.sessions.worker.HasSession(v) {
			return workersample.ErrStale
		}
		if err := r.teams.CheckGeneration(teamkey.Key(v.Team), v.Session, v.Generation); err != nil {
			var stale *hostvm.StaleGenerationError
			if errors.As(err, &stale) {
				return fmt.Errorf("%w: %w", workersample.ErrStale, err)
			}
			return err
		}
		return ctx.Err()
	}
	if err := current(); err != nil {
		return workersample.Usage{}, err
	}
	use, err := m.Read(ctx)
	if after := current(); after != nil {
		return workersample.Usage{}, after
	}
	if errors.Is(err, runtime.ErrNotFound) {
		return workersample.Usage{}, workersample.ErrStale
	}
	if err != nil {
		return workersample.Usage{}, err
	}
	return workersample.Usage(use), nil
}
