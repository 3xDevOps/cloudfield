package scheduler

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// ErrEnvironmentChanged refuses a stop or reset meant for one generation
// of the environment once it was opened, stopped, saved or reset again,
// or a terminal tab was opened in it.
var ErrEnvironmentChanged = errors.New("scheduler: the environment changed")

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

// environmentGeneration names member's environment as it is now. It is
// read before what it names, and changes after any change, so a reader
// never pairs an old view with a new generation. A server restart starts
// every generation anew.
func (s *Scheduler) environmentGeneration(member domain.MemberID) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.environments == nil {
		s.environments = make(map[domain.MemberID]string)
	}
	if s.environments[member] == "" {
		s.environments[member] = rand.Text()
	}
	return s.environments[member]
}

func (s *Scheduler) changeEnvironment(member domain.MemberID) {
	s.mu.Lock()
	delete(s.environments, member)
	s.mu.Unlock()
}

// sameEnvironment refuses, under member's terminal lock, once the
// environment is no longer generation.
func (s *Scheduler) sameEnvironment(member domain.MemberID, generation string) error {
	if generation == "" || s.environmentGeneration(member) != generation {
		return ErrEnvironmentChanged
	}
	return nil
}

// StopTerminalOf is StopTerminal while member's environment is still
// generation.
func (s *Scheduler) StopTerminalOf(ctx context.Context, member domain.MemberID, generation string) error {
	lock := s.terminalLock(member)
	lock.Lock()
	defer lock.Unlock()
	if err := s.sameEnvironment(member, generation); err != nil {
		return err
	}
	if err := s.stopTerminalLocked(ctx, member); err != nil {
		return err
	}
	s.touchTerminalCache(member)
	return nil
}

// ResetEnvironmentOf is ResetEnvironment while member's environment is
// still generation. A save in flight holds the same lock, so it finishes
// and changes the generation first.
func (s *Scheduler) ResetEnvironmentOf(ctx context.Context, member domain.MemberID, generation string) error {
	lock := s.terminalLock(member)
	lock.Lock()
	defer lock.Unlock()
	if err := s.sameEnvironment(member, generation); err != nil {
		return err
	}
	return s.resetEnvironmentLocked(ctx, member)
}
