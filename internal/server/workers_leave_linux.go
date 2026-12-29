//go:build linux

package server

import (
	"context"
	"errors"
	"fmt"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// A machine paused by its host can wake with its clock still at the
// moment it lost contact. Silence cannot establish that its VMs stopped.
func (s *workerSessions) StoppedOnMachine(ctx context.Context, run domain.RunID, generation int64, machine domain.HostID) error {
	if !s.joined {
		return errors.New("server: its workers are not machines joined to this server")
	}
	_, allStopped, withdrawn, err := s.fleet.Withdrawn(string(machine))
	if err != nil {
		return err
	}
	if !withdrawn {
		return fmt.Errorf("server: machine %s was not removed, and one that does not answer is not gone", machine)
	}
	if allStopped {
		return nil
	}
	stopped, err := s.confirmedStop(ctx, run, machine, generation)
	if err != nil {
		return err
	}
	if !stopped {
		return fmt.Errorf("%w: machine %s did not confirm that session %s stopped", scheduler.ErrInvalidTransition, machine, run)
	}
	return nil
}

func (s *workerSessions) confirmedStop(ctx context.Context, run domain.RunID, machine domain.HostID, generation int64) (bool, error) {
	p, err := s.db.WorkerPlacement(ctx, run)
	if errors.Is(err, store.ErrNotFound) || err == nil && p.State == store.WorkerUnplaced {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	if p.State == store.WorkerPlacing || p.Worker != string(machine) || generation != 0 && p.Generation != generation || s.lifecycle.Busy(run) {
		return false, nil
	}
	last, state, err := s.db.WorkerCallStatus(ctx, run, p.Generation)
	return state == store.HostOpDone && (last.Op == "pause" || last.Op == "stop"), err
}

// LeftMachine is scheduler's machineLeaver.
func (s *workerSessions) LeftMachine(ctx context.Context, run domain.RunID, generation int64, machine domain.HostID) error {
	s.saved.set(run, "")
	if generation == 0 {
		// It never had a sandbox.
		return nil
	}
	if err := s.streams.Released(ctx, run, generation); err != nil {
		return fmt.Errorf("server: stop serving session %s to machine %s: %w", run, machine, err)
	}
	return s.packs.forget(string(run), generation)
}

func (s *workerSessions) reached(ctx context.Context, host domain.HostID) bool {
	_, _, err := s.reach(ctx, string(host))
	return err == nil
}
