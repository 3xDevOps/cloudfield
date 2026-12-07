package sshd

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

func (s *Server) closeAfterPRMerge(ctx context.Context, member domain.MemberID, call runRepoCall, pr *protocol.RunPullRequest, expectedHead string) error {
	run := &call.run
	if call.repoOwner() != "" || len(run.Extras) != 0 || pr.HeadOID == "" ||
		pr.HeadOID != expectedHead || pr.HeadOID != run.LastCommit || pr.HeadBranch != run.Branch {
		return errors.New("the merged PR does not match the session's published primary checkout")
	}
	if !run.AwaitsReview(false) || !run.Status.Live() ||
		run.Protected || run.AdoptionNeeded {
		return errors.New("the session is not ready for automatic close")
	}
	git, gitOK := s.cfg.Git.(interface {
		CleanCheckoutAt(context.Context, domain.RunID, string) (bool, error)
	})
	runs, runsOK := s.cfg.Runs.(interface {
		CloseMergedReview(context.Context, *domain.Run, domain.MemberID, func(context.Context, domain.RunID, string) (bool, error)) error
	})
	if !gitOK || !runsOK {
		return errors.New("merge and close is unavailable")
	}
	s.authorizationMu.Lock()
	defer s.authorizationMu.Unlock()
	if s.cfg.Control != nil {
		if _, held := s.cfg.Control.Status(string(run.ID)); held {
			return errors.New("a controller is attached to the session")
		}
	}
	actor, err := resolveActor(ctx, s.cfg.Store, member)
	if err != nil {
		return err
	}
	target, err := resolveRunTarget(ctx, s.cfg.Store, run.ID)
	if err != nil {
		return err
	}
	if err := permissions.Check(permissions.Kill, actor, target); err != nil {
		return err
	}
	prs, err := s.cfg.Store.RunPullRequests(ctx, run.ID)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(prs, func(recorded *store.RunPullRequest) bool {
		return recorded.RepoWorkspace == "" && recorded.State == "merged" && recorded.Number == pr.Number &&
			strings.EqualFold(recorded.Repository, pr.Repository)
	}) {
		return errors.New("the merged PR is not recorded for the session")
	}
	warnings, merged, perr := s.closeWarnings(ctx, actor, run.ID, domain.RunMerged)
	if perr != nil {
		return perr
	}
	if len(warnings) != 0 {
		details := make([]string, 0, len(warnings))
		for _, warning := range warnings {
			details = append(details, warning.Detail)
		}
		return fmt.Errorf("close check: %s", strings.Join(details, "; "))
	}
	if !merged {
		return errors.New("no qualifying merge is recorded for the session")
	}
	clean, err := git.CleanCheckoutAt(ctx, run.ID, pr.HeadOID)
	if err != nil {
		return err
	}
	if !clean {
		return errors.New("the checkout is unavailable, has changes or no longer matches the merged commit")
	}
	return runs.CloseMergedReview(ctx, run, member, git.CleanCheckoutAt)
}
