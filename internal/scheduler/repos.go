package scheduler

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"sync"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/mirror"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

type extraCapture struct {
	repos []domain.RunRepo
	err   error
}

func (s *Scheduler) resolveExtras(ctx context.Context, ids []domain.WorkspaceID) ([]domain.RunRepo, error) {
	taken := make(map[string]bool, len(ids))
	repos := make([]domain.RunRepo, len(ids))
	for i, id := range ids {
		ws, err := s.cfg.Store.GetWorkspace(ctx, id)
		if err != nil {
			return nil, fmt.Errorf("repo workspace %s: %w", id, err)
		}
		dir := domain.RepoDirName(ws.Name)
		for n := 2; taken[dir]; n++ {
			dir = fmt.Sprintf("%s-%d", domain.RepoDirName(ws.Name), n)
		}
		taken[dir] = true
		repos[i] = domain.RunRepo{WorkspaceID: id, Name: ws.Name, Path: path.Join(domain.ExtraReposRoot, dir)}
	}
	return repos, nil
}

func (s *Scheduler) captureExtras(ctx context.Context, bases BaseCapture, repos []domain.RunRepo) ([]domain.RunRepo, error) {
	captured := slices.Clone(repos)
	errs := make([]error, len(captured))
	var wg sync.WaitGroup
	for i := range captured {
		wg.Go(func() {
			var base mirror.CaptureResult
			base, errs[i] = bases.Capture(ctx, captured[i].WorkspaceID, "")
			captured[i].BaseBranch, captured[i].BaseCommit = base.Branch, base.Commit
		})
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			return nil, fmt.Errorf("repo %q (workspace %s): %v", captured[i].Name, captured[i].WorkspaceID, err)
		}
	}
	return captured, nil
}

// A PR head can have the very same name as the upstream default branch.
// Don't give Git a default push destination for it unless the workspace
// already points at the head repository. Let the user choose a remote.
func checkoutOrigin(run *domain.Run, ws *domain.Workspace, confined bool) string {
	if pr := run.StartPR; pr != nil && !confined {
		repo, ok := carry.GitHubRepository(ws.Origin)
		if !ok || !protocol.SameRepository(repo, pr.HeadRepository) {
			return gitengine.NoCheckoutOrigin
		}
	}
	return carry.Origin(ws, confined)
}

// createCheckouts removes the checkouts it made, and the branches they made, when any fails, so a refused launch leaves none.
// A non-empty named is the primary checkout's branch, as a person gave it.
func (s *Scheduler) createCheckouts(ctx context.Context, run *domain.Run, ws *domain.Workspace, named string) (checkout, branch string, err error) {
	// On a server that is not root, sessions run as the server's own user, so
	// isolated checkouts get their own object copy too.
	copyObjects := run.Permission != domain.PermissionIsolated || serverUnprivileged
	confined := s.sandboxConfined(run.ID)
	errs := make([]error, 1+len(run.Extras))
	var wg sync.WaitGroup
	wg.Go(func() {
		if run.Spare {
			checkout, branch, errs[0] = s.cfg.Git.CreateSpareCheckoutAt(ctx, ws.ID, run.ID, run.BaseCommit, run.BaseBranch, ws.BranchPrefix, ws.Origin, copyObjects)
			return
		}
		if run.WorkingBranch != "" {
			if confined {
				errs[0] = errors.New("a carried session can push only its own new branch; choose New branch instead of continuing an existing branch")
				return
			}
			checkout, branch, errs[0] = s.cfg.Git.CreateContinuingCheckout(ctx, ws.ID, run.ID, run.BaseCommit, run.BaseBranch, ws.BranchPrefix, run.WorkingBranch, checkoutOrigin(run, ws, confined), copyObjects)
			return
		}
		if named != "" {
			checkout, branch, errs[0] = s.cfg.Git.CreateNamedRunCheckoutAt(ctx, ws.ID, run.ID, run.BaseCommit, run.BaseBranch, named, carry.Origin(ws, confined), copyObjects)
			return
		}
		checkout, branch, errs[0] = s.cfg.Git.CreateRunCheckoutAt(ctx, ws.ID, run.ID, run.BaseCommit, run.BaseBranch, ws.BranchPrefix, run.Task, carry.Origin(ws, confined), copyObjects)
	})
	for i := range run.Extras {
		extra := &run.Extras[i]
		wg.Go(func() {
			extraWS, extraErr := s.cfg.Store.GetWorkspace(ctx, extra.WorkspaceID)
			if extraErr == nil {
				extra.Worktree, extra.Branch, extraErr = s.cfg.Git.CreateRunCheckoutAt(ctx, extra.WorkspaceID, extra.Key, extra.BaseCommit, extra.BaseBranch, extraWS.BranchPrefix, run.Task, carry.Origin(extraWS, confined), copyObjects)
			}
			if extraErr != nil {
				extraErr = fmt.Errorf("repo %q (workspace %s): %w", extra.Name, extra.WorkspaceID, extraErr)
			}
			errs[i+1] = extraErr
		})
	}
	wg.Wait()
	for _, e := range errs {
		if e != nil {
			err = e
			break
		}
	}
	if err != nil {
		var made gitengine.Reopened
		for i, e := range errs {
			key, base := run.ID, run.BaseCommit
			if i > 0 {
				key, base = run.Extras[i-1].Key, run.Extras[i-1].BaseCommit
			}
			if e == nil {
				made = append(made, gitengine.ReopenedCheckout{Key: key, How: gitengine.ReopenRecreated, At: base})
			}
		}
		rmErr := errors.Join(s.cfg.Git.DropReopenedCheckout(context.WithoutCancel(ctx), made), s.cfg.Git.RemoveRunCheckout(context.WithoutCancel(ctx), run.ID))
		if rmErr != nil {
			err = fmt.Errorf("%w (and removing the checkouts failed: %v)", err, rmErr)
		}
		return "", "", err
	}
	return checkout, branch, nil
}
