package scheduler

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// Owned lists the runs the scheduler holds runtime state for: the ones it
// supervises and the ones whose sidecar it has yet to remove. A finished
// run among them still has a sandbox its end has not removed, or cleanup
// that waits. It reads names only, never a sidecar.
func (s *Scheduler) Owned() ([]domain.RunID, error) {
	entries, err := os.ReadDir(s.cfg.StateDir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("scheduler: list storage ownership: %w", err)
	}
	owned := make(map[domain.RunID]struct{}, len(entries))
	for _, entry := range entries {
		if name, ok := strings.CutSuffix(entry.Name(), ".json"); ok && !entry.IsDir() {
			owned[domain.RunID(name)] = struct{}{}
		}
	}
	s.mu.Lock()
	for id := range s.runs {
		owned[id] = struct{}{}
	}
	s.mu.Unlock()
	return slices.Collect(maps.Keys(owned)), nil
}

// StorageRetention says why the server still holds run's files, empty when
// nothing of its sandbox is left.
func (s *Scheduler) StorageRetention(ctx context.Context, run domain.RunID) (string, error) {
	r, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return "", err
	}
	return s.storageReason(r)
}

// storageReason uses the live owner first, because its latest sidecar write
// may have failed, and never probes or changes the runtime. Unreadable
// ownership is an error.
func (s *Scheduler) storageReason(run *domain.Run) (string, error) {
	if run == nil {
		return "", errors.New("scheduler: storage ownership requires a session")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var sc sidecar
	entry := s.runs[run.ID]
	if entry != nil {
		sc.RunID, sc.ContainerID = string(run.ID), string(entry.containerID)
		sc.DestroyPending, sc.EvidencePending, sc.Ending = entry.destroyPending, entry.evidencePending, entry.end
	} else {
		var err error
		sc, err = s.readSidecar(run.ID)
		if errors.Is(err, os.ErrNotExist) {
			if !run.Status.Terminal() {
				return "Active session", nil
			}
			return "", nil
		}
		if err != nil {
			return "", fmt.Errorf("scheduler: read storage ownership for %s: %w", run.ID, err)
		}
	}
	if sc.RunID != string(run.ID) {
		return "", fmt.Errorf("scheduler: storage ownership does not match session %s", run.ID)
	}
	switch {
	case entry != nil && entry.finalizing || sc.Ending != nil:
		return "Session ending: its work is saved before its sandbox is removed", nil
	case sc.EvidencePending:
		return "Evidence preservation pending; files protected", nil
	case sc.DestroyPending:
		return "Execution cleanup pending; files protected", nil
	case !run.Status.Terminal():
		return "Active session", nil
	case sc.ContainerID != "":
		return "Sandbox of an ended session; its work is saved before it is removed", nil
	default:
		return "", nil
	}
}
