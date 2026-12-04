package scheduler

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
)

func (s *Scheduler) workspaceLock(id domain.WorkspaceID) *sync.RWMutex {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.workspaceLocks == nil {
		s.workspaceLocks = make(map[domain.WorkspaceID]*sync.RWMutex)
	}
	lock := s.workspaceLocks[id]
	if lock == nil {
		lock = &sync.RWMutex{}
		s.workspaceLocks[id] = lock
	}
	return lock
}

// WorkspaceIdle reports whether no session uses ws's repository, so the git
// engine may compact it: no launch or relaunch of ws is starting, and none
// of its sessions, nor any that mounts it as an extra repository, is
// queued, provisioning, running or needing attention (a sleeping session
// keeps one of those), or still finishing.
func (s *Scheduler) WorkspaceIdle(ctx context.Context, ws domain.WorkspaceID) (bool, error) {
	lock := s.workspaceLock(ws)
	if !lock.TryLock() {
		return false, nil
	}
	lock.Unlock()
	runs, err := s.cfg.Store.ListRunsByWorkspace(ctx, ws)
	if err != nil {
		return false, err
	}
	extras, err := s.cfg.Store.RunsWithExtraRepo(ctx, ws)
	if err != nil {
		return false, err
	}
	for _, id := range extras {
		run, getErr := s.cfg.Store.GetRun(ctx, id)
		if errors.Is(getErr, store.ErrNotFound) {
			continue
		}
		if getErr != nil {
			return false, getErr
		}
		runs = append(runs, run)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, run := range runs {
		entry := s.runs[run.ID]
		if !run.Status.Terminal() || s.pending[run.ID] != nil || (entry != nil && (!entry.status.Terminal() || entry.finalizing)) {
			return false, nil
		}
	}
	return true, nil
}

// WithInactiveWorkspace fences launch/relaunch for the full cleanup, including
// launch preflight before a run row exists. It never stops unfinished work.
func (s *Scheduler) WithInactiveWorkspace(ctx context.Context, id domain.WorkspaceID, cleanup func([]*domain.Run) error) error {
	// Before the lock, which a spare's own launch and removal take.
	s.removeWorkspaceSpares(ctx, id)
	lock := s.workspaceLock(id)
	if !lock.TryLock() {
		return fmt.Errorf("%w: workspace has a launch or relaunch in progress", ErrInvalidTransition)
	}
	defer lock.Unlock()
	if _, err := s.cfg.Store.GetWorkspace(ctx, id); err != nil {
		return err
	}
	runs, err := s.cfg.Store.ListRunsByWorkspace(ctx, id)
	if err != nil {
		return err
	}
	for _, run := range runs {
		if !run.Status.Terminal() {
			return fmt.Errorf("%w: session %s is %s; close or stop unfinished sessions before deleting the workspace", ErrInvalidTransition, run.ID, run.Status)
		}
		s.mu.Lock()
		entry := s.runs[run.ID]
		busy := s.pending[run.ID] != nil || (entry != nil && (!entry.status.Terminal() || entry.finalizing || entry.destroyPending || !entry.retained))
		s.mu.Unlock()
		if busy {
			return fmt.Errorf("%w: session %s is still active or cleaning up", ErrInvalidTransition, run.ID)
		}
		sc, err := s.readSidecar(run.ID)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if err == nil && (sc.DestroyPending || sc.EvidencePending || (sc.ContainerID != "" && !sc.Retained && sc.RetainedUntil == nil)) {
			return fmt.Errorf("%w: session %s has pending runtime cleanup", ErrInvalidTransition, run.ID)
		}
	}
	mounting, mountErr := s.cfg.Store.RunsWithExtraRepo(ctx, id)
	if mountErr != nil {
		return mountErr
	}
	for _, run := range mounting {
		sc, scErr := s.readSidecar(run)
		if scErr != nil && !os.IsNotExist(scErr) {
			return scErr
		}
		if scErr == nil && sc.ContainerID != "" {
			return fmt.Errorf("%w: session %s still has a sandbox mounting this workspace as an extra repository; delete that session first", ErrInvalidTransition, run)
		}
	}
	return cleanup(runs)
}
