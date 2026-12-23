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

// LeaveMachine is scheduler's machineLeaver: run becomes a session of this
// server, once its machine is lost as joinedLoss has it. That machine is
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
	if _, err = (joinedLoss{fleet: s.fleet, db: s.db}).loss(ctx, WorkerCreate{Worker: machine, Session: string(run)}); err != nil {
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
	s.saved.pause(run, false)
	if err = s.streams.Released(ctx, run, p.Generation); err != nil {
		return fmt.Errorf("server: stop serving session %s to machine %s: %w", run, machine, err)
	}
	return s.packs.forget(string(run), p.Generation)
}
