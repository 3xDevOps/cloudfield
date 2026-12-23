//go:build linux

package server

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// machineRemoved is nil only once a person removed the joined machine: its
// assignment is withdrawn and its row says it is gone. Neither follows from
// a link that does not answer, however long.
func (s *workerSessions) machineRemoved(ctx context.Context, machine string) error {
	_, withdrawn, err := s.fleet.Withdrawn(machine)
	if err != nil {
		return err
	}
	h, err := s.db.GetHost(ctx, domain.HostID(machine))
	if err != nil {
		return fmt.Errorf("server: read machine %s: %w", machine, err)
	}
	if !withdrawn || h.RemovedAt == nil && h.LostAt == nil {
		return fmt.Errorf("server: machine %s was not removed, and one that does not answer is not gone", machine)
	}
	return nil
}

// LeaveMachine is scheduler's machineLeaver: run becomes a session of this
// server, once its machine was removed. That machine is
// asked nothing. Its VM of the session stays frozen, since only this
// server's thaw lifts that and the machine's assignment is withdrawn.
func (s *workerSessions) LeaveMachine(ctx context.Context, run domain.RunID) error {
	machine, err := s.db.PlacedMachine(ctx, run)
	if err != nil || machine == "" {
		return err
	}
	if !s.joined {
		return errors.New("server: its workers are not machines joined to this server")
	}
	if err = s.machineRemoved(ctx, machine); err != nil {
		return err
	}
	p, err := s.db.WorkerPlacement(ctx, run)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	if err = s.db.LeaveMachine(ctx, run, domain.HostID(machine), time.Now()); err != nil {
		return err
	}
	s.saved.set(run, "")
	if err = s.streams.Released(ctx, run, p.Generation); err != nil {
		return fmt.Errorf("server: stop serving session %s to machine %s: %w", run, machine, err)
	}
	return s.packs.forget(string(run), p.Generation)
}
