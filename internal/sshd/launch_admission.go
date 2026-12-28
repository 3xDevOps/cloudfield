package sshd

import (
	"context"
	"fmt"

	"github.com/cloudfield-ai/cloudfield/internal/ctxlock"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/fallback"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// LaunchAdmission identifies the caller authorized to launch the run.
type LaunchAdmission struct {
	Account *domain.Member
}

// AuthorizeLaunch resolves and checks every mutable fact required before a
// run in workspaces, its primary and extra workspaces, can be admitted.
// Callers that launch a run must hold the shared authorization mutex across
// this check and the scheduler's durable launch boundary.
func AuthorizeLaunch(ctx context.Context, st store.Store, actorID domain.MemberID, requestedAccount string, workspaces []domain.WorkspaceID) (LaunchAdmission, error) {
	if st == nil {
		return LaunchAdmission{}, fmt.Errorf("sshd: launch admission requires a store")
	}
	actor, err := st.GetMember(ctx, actorID)
	if err != nil {
		return LaunchAdmission{}, err
	}
	if actor.Pending {
		return LaunchAdmission{}, fmt.Errorf("%w: membership pending, never admitted", permissions.ErrDenied)
	}
	if err = permissions.Check(permissions.Launch, permissions.ActorOf(actor), permissions.Target{}); err != nil {
		return LaunchAdmission{}, err
	}
	if err = checkLaunchIn(permissions.ActorOf(actor), workspaces); err != nil {
		return LaunchAdmission{}, err
	}
	_, err = fallback.ResolveLaunchAccountIn(ctx, st, actor.ID, requestedAccount, workspaces)
	if err != nil {
		return LaunchAdmission{}, err
	}
	return LaunchAdmission{Account: actor}, nil
}

// checkLaunchIn is Launch in every one of workspaces: a run reads and
// writes the repository of each.
func checkLaunchIn(actor permissions.Actor, workspaces []domain.WorkspaceID) error {
	for _, ws := range workspaces {
		if err := permissions.Check(permissions.Launch, actor, permissions.Target{Workspace: ws}); err != nil {
			return err
		}
	}
	return nil
}

func runWorkspaces(run *domain.Run) []domain.WorkspaceID {
	out := []domain.WorkspaceID{run.WorkspaceID}
	for _, repo := range run.Extras {
		out = append(out, repo.WorkspaceID)
	}
	return out
}

// lockAuthorization runs the admission callback under the process-wide
// credential authorization mutex. The pointer is allocated by sshd.New and
// shared with the child run service.
func (s *Server) lockAuthorization(fn func() error) error {
	if fn == nil {
		return fmt.Errorf("sshd: nil launch admission callback")
	}
	if s.authorizationMu == nil {
		s.authorizationMu = &ctxlock.Mutex{}
	}
	s.authorizationMu.Lock()
	defer s.authorizationMu.Unlock()
	return fn()
}
