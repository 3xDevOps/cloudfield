//go:build !linux

package scheduler

import (
	"context"
	"errors"
	"os"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// applyRunOwnership needs Unix ownership semantics (hardlink inodes,
// chown); the server only ships for Linux. Root runs (user == "") need no
// pass and keep non-Linux development hosts working.
func (s *Scheduler) applyRunOwnership(_ *domain.Workspace, _ *domain.Run, _ domain.MemberID, _ []runtime.Mount, user string) error {
	if user == "" {
		return nil
	}
	return errors.New("scheduler: non-root session users require a linux host")
}

// restoreHomeRoot has nothing to restore: applyRunOwnership refused a
// non-root user.
func (s *Scheduler) restoreHomeRoot(_ context.Context, _ *supervised) (string, error) {
	return "", nil
}

// giveRootOwner has nothing to hand over: applyRunOwnership refused a
// non-root user.
func giveRootOwner(*os.Root, ...string) error {
	return nil
}
