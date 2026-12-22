//go:build isolatedworker

package server

import (
	"context"
	"errors"

	"github.com/3xDevOps/cloudfield/internal/fleetlink"
	"github.com/3xDevOps/cloudfield/internal/workerpoint"
)

// CheckIsolatedBuild applies the runtime's build and layout checks before
// the isolated controller opens any persistent state.
func (cfg WorkerSessions) CheckIsolatedBuild(ctx context.Context) error {
	b := cfg.Build
	if b == nil || b.Artifact == "" || b.Fleet == nil || b.Worker == nil || len(b.Eligible) == 0 {
		return errors.New("controller: missing worker build evidence")
	}
	seen := make(map[string]bool, len(b.Eligible))
	for _, worker := range b.Eligible {
		if worker == "" || seen[worker] {
			return errors.New("controller: eligible workers must have distinct names")
		}
		seen[worker] = true
	}
	running, err := fleetlink.BinarySHA256()
	if err != nil {
		return err
	}
	s := &workerSessions{
		build: b, running: running,
		state: workerpoint.Mapping{Dir: cfg.StateDir, Target: cfg.StateTarget},
	}
	return (workerHosts{s: s}).SameBuild(ctx)
}
