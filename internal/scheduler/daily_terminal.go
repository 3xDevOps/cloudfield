package scheduler

import (
	"context"
	"errors"
	"fmt"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// ErrTerminalReplaced refuses a stop or reset meant for one environment
// container once another has replaced it.
var ErrTerminalReplaced = errors.New("scheduler: the environment's container changed")

// terminalContainer is the container member's terminal runs or keeps: the
// supervised one, else the stored row's, else the sidecar's. Empty for
// none.
func (s *Scheduler) terminalContainer(ctx context.Context, member domain.MemberID) (string, error) {
	row, err := s.cfg.Store.GetTerminal(ctx, member)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return "", fmt.Errorf("scheduler: get terminal: %w", err)
	}
	s.mu.Lock()
	sup := s.terminals[member]
	s.mu.Unlock()
	switch {
	case sup != nil:
		return string(sup.containerID), nil
	case row != nil && row.ContainerID != "":
		return row.ContainerID, nil
	}
	if sc, sidecarErr := s.readTerminalSidecar(member); sidecarErr == nil {
		return sc.ContainerID, nil
	}
	return "", nil
}

// sameTerminal refuses, under member's terminal lock, once the terminal's
// container is no longer container.
func (s *Scheduler) sameTerminal(ctx context.Context, member domain.MemberID, container string) error {
	current, err := s.terminalContainer(ctx, member)
	if err != nil {
		return err
	}
	if current != container {
		return ErrTerminalReplaced
	}
	return nil
}

// StopTerminalOf is StopTerminal while member's terminal is still
// container.
func (s *Scheduler) StopTerminalOf(ctx context.Context, member domain.MemberID, container string) error {
	lock := s.terminalLock(member)
	lock.Lock()
	defer lock.Unlock()
	if err := s.sameTerminal(ctx, member, container); err != nil {
		return err
	}
	if err := s.stopTerminalLocked(ctx, member); err != nil {
		return err
	}
	s.touchTerminalCache(member)
	return nil
}

// ResetEnvironmentOf is ResetEnvironment while member's terminal is still
// container.
func (s *Scheduler) ResetEnvironmentOf(ctx context.Context, member domain.MemberID, container string) error {
	lock := s.terminalLock(member)
	lock.Lock()
	defer lock.Unlock()
	if err := s.sameTerminal(ctx, member, container); err != nil {
		return err
	}
	return s.resetEnvironmentLocked(ctx, member)
}
