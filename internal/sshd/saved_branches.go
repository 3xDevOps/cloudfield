package sshd

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func init() {
	registerGuarded(protocol.MethodRunSavedBranches, permissions.View, runTarget, (*Server).runSavedBranches)
	registerGuarded(protocol.MethodRunRestoreBranch, permissions.Push, runTarget, (*Server).runRestoreBranch)
}

type branchRecovery interface {
	SavedBranches(context.Context, domain.WorkspaceID, domain.RunID) ([]gitengine.SavedBranch, error)
	RestoreBranch(context.Context, domain.WorkspaceID, domain.RunID, gitengine.SavedBranch, string) error
}

// Saved tips are private to the session owner, not to everyone who can
// view (or even steer) the session. No running sandbox or login is needed.
func (s *Server) recoveryRepo(ctx context.Context, member domain.MemberID, id, repo string, restore bool) (branchRecovery, domain.Run, error) {
	identity, _ := ctx.Value(connIdentityKey{}).(connIdentity)
	if fromAssistant(ctx) || identity.connector != "" {
		return nil, domain.Run{}, denied("access saved branches directly as the session owner")
	}
	var view domain.Run
	err := s.lockAuthorization(func() error {
		if err := s.checkMember(ctx, member); err != nil {
			return err
		}
		run, err := s.cfg.Store.GetRun(ctx, domain.RunID(id))
		if err != nil {
			return err
		}
		if run.MemberID != member {
			return denied("only the session owner can access saved branches")
		}
		view, err = repoView(run, repo)
		if err != nil {
			return err
		}
		if !restore {
			return checkRunView(ctx, s.cfg.Store, member, run.ID)
		}
		if err = checkSteer(ctx, s.cfg.Store, member, run.ID); err != nil {
			return err
		}
		return s.checkPush(ctx, member, view.WorkspaceID)
	})
	if err != nil {
		return nil, domain.Run{}, err
	}
	git, ok := s.cfg.Git.(branchRecovery)
	if !ok {
		return nil, domain.Run{}, &protocol.Error{Code: protocol.CodeUnavailable, Message: "saved branches unavailable"}
	}
	return git, view, nil
}

func (s *Server) runSavedBranches(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	var p protocol.RunSavedBranchesParams
	if err := decodeRunRepo(raw, &p); err != nil {
		return nil, err
	}
	git, repo, err := s.recoveryRepo(ctx, member, p.RunID, p.Repo, false)
	if err != nil {
		return nil, rpcError(err)
	}
	saved, err := git.SavedBranches(ctx, repo.WorkspaceID, repo.ID)
	if err != nil {
		return nil, rpcError(err)
	}
	result := protocol.RunSavedBranchesResult{Branches: make([]protocol.SavedBranch, len(saved))}
	for i, b := range saved {
		result.Branches[i] = protocol.SavedBranch(b)
	}
	return result, nil
}

func (s *Server) runRestoreBranch(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	var p protocol.RunRestoreBranchParams
	if err := decodeRunRepo(raw, &p); err != nil {
		return nil, err
	}
	if p.Branch == "" || p.Commit == "" || p.Name == "" {
		return nil, invalidParams("branch, commit and name are required")
	}
	git, repo, err := s.recoveryRepo(ctx, member, p.RunID, p.Repo, true)
	if err != nil {
		return nil, rpcError(err)
	}
	err = git.RestoreBranch(ctx, repo.WorkspaceID, repo.ID, gitengine.SavedBranch{Branch: p.Branch, Commit: p.Commit}, p.Name)
	switch {
	case errors.Is(err, gitengine.ErrSavedBranchNotFound):
		return nil, &protocol.Error{Code: protocol.CodeNotFound, Message: err.Error()}
	case errors.Is(err, gitengine.ErrBranchName):
		return nil, invalidParams(err.Error())
	case err != nil:
		return nil, rpcError(err)
	}
	return protocol.SavedBranch{Branch: p.Name, Commit: p.Commit}, nil
}
