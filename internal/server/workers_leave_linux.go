//go:build linux

package server

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/scheduler"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// fencedAfter is how long after its withdrawal a machine has frozen every VM
// of this server: it does so workercheck.DefaultFenceTimes.PlannedGap after its last heartbeat at the
// latest, once an operation that was under way on one of them has ended,
// which its closed link ends, and the freeze is confirmed.
const fencedAfter = 5 * time.Minute

// StoppedOnMachine is scheduler's machineLeaver. Only a person's removal
// says that a machine is gone: its assignment is withdrawn, which no
// machine that merely does not answer has. From then on nothing thaws a VM
// it froze. One that is not known to stand still is taken for running until
// the machine must have frozen it.
func (s *workerSessions) StoppedOnMachine(ctx context.Context, run domain.RunID, generation int64, machine domain.HostID) error {
	if !s.joined {
		return errors.New("server: its workers are not machines joined to this server")
	}
	at, withdrawn, err := s.fleet.Withdrawn(string(machine))
	if err != nil {
		return err
	}
	if !withdrawn {
		return fmt.Errorf("server: machine %s was not removed, and one that does not answer is not gone", machine)
	}
	p, err := s.db.WorkerPlacement(ctx, run)
	if errors.Is(err, store.ErrNotFound) || err == nil && p.State == store.WorkerUnplaced {
		return nil
	}
	if err != nil {
		return err
	}
	last, state, err := s.db.WorkerCallStatus(ctx, run, generation)
	if err != nil {
		return err
	}
	if p.State != store.WorkerPlacing && state == store.HostOpDone && (last.Op == "pause" || last.Op == "stop") {
		return nil
	}
	if until := at.Add(fencedAfter); time.Now().Before(until) {
		return fmt.Errorf("%w: the machine did not confirm that session %s stands still, so it may run there until %s; try again then",
			scheduler.ErrInvalidTransition, run, until.UTC().Format("15:04:05 UTC"))
	}
	return nil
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
