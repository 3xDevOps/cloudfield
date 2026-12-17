package mirror

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/store"
)

type branchGit interface {
	BranchNames(context.Context, domain.WorkspaceID, *gitengine.MirrorRequest, string, string, int) ([]string, bool, error)
	SourceTip(context.Context, domain.WorkspaceID, gitengine.MirrorRequest, string, int) (string, error)
}

var _ branchGit = (*gitengine.Engine)(nil)

type BranchPage struct {
	Branches, Workspace []string
	GitHubRepository    string
	More                bool
}

// GitHubSource returns only the configured source, never the independently
// editable publish destination. No code is shared before adoption.
func GitHubSource(m domain.WorkspaceMirror) string {
	if repo, ok := strings.CutPrefix(m.SourceIdentity, "github.com/"); ok && m.AcceptedCommit != "" && m.Status != domain.MirrorStatusDisabling {
		return repo
	}
	return ""
}

func (s *Service) branchRequest(ctx context.Context, m domain.WorkspaceMirror) (*gitengine.MirrorRequest, error) {
	req, err := s.mirrorRequest(ctx, m, captureFresh)
	if err != nil {
		return nil, &gitengine.MirrorError{Kind: gitengine.MirrorErrorAuthFailed, WorkspaceID: m.WorkspaceID, Branch: m.Branch, Cause: err}
	}
	return &req, nil
}

// Branches pages the two namespaces independently so a large source does
// not bury workspace sessions. A source error leaves local choices intact.
func (s *Service) Branches(ctx context.Context, ws domain.WorkspaceID, query string, page int) (BranchPage, error) {
	git, ok := s.git.(branchGit)
	if !ok {
		return BranchPage{}, errors.New("mirror: branch discovery unavailable")
	}
	unlock := s.workspaceLock(ws)
	defer unlock()
	m, err := s.store.GetWorkspaceMirror(ctx, ws)
	if errors.Is(err, store.ErrNotFound) {
		names, more, err := git.BranchNames(ctx, ws, nil, query, "", page)
		return BranchPage{Branches: names, More: more}, err
	}
	if err != nil {
		return BranchPage{}, err
	}
	if m.Status == domain.MirrorStatusDisabling {
		return BranchPage{}, disablingMirrorError(ws)
	}
	if m.AcceptedCommit == "" {
		return BranchPage{}, &gitengine.MirrorError{Kind: gitengine.MirrorErrorNoCandidate, WorkspaceID: ws, Generation: m.Generation, Observed: m.ObservedCommit, Branch: m.Branch}
	}
	local, more, err := git.BranchNames(ctx, ws, nil, query, m.Branch, page)
	if err != nil {
		return BranchPage{}, err
	}
	result := BranchPage{Workspace: local, More: more, GitHubRepository: GitHubSource(*m)}
	req, err := s.branchRequest(ctx, *m)
	if err != nil {
		return result, err
	}
	result.Branches, more, err = git.BranchNames(ctx, ws, req, query, "", page)
	result.More = result.More || more
	return result, err
}

// CaptureBranch observes the same adoption and freshness rules as Capture.
// Keep the configuration locked from that check through the selected fetch.
func (s *Service) CaptureBranch(ctx context.Context, ws domain.WorkspaceID, branch string, local bool, pr *domain.BranchPR, expected string) (domain.LaunchBase, error) {
	if !domain.ValidMirrorBranch(branch) || branch == "HEAD" || strings.HasPrefix(branch, "refs/") {
		return domain.LaunchBase{}, fmt.Errorf("invalid start branch %q", branch)
	}
	unlock := s.workspaceLock(ws)
	defer unlock()
	m, err := s.store.GetWorkspaceMirror(ctx, ws)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return domain.LaunchBase{}, err
	}
	if pr != nil && (m == nil || pr.Number <= 0 || expected == "" || pr.Repository == "" || !strings.EqualFold(GitHubSource(*m), pr.Repository)) {
		return domain.LaunchBase{}, errors.New("mirror: the pull request's source changed; choose the pull request again")
	}
	if m != nil {
		base, err := s.captureMirrorLocked(ctx, ws, m, "")
		if err != nil {
			return domain.LaunchBase{}, err
		}
		if pr == nil && branch == m.Branch {
			return domain.LaunchBase{Commit: base.Commit, Branch: branch, Source: base.Source, CheckedAt: base.CheckedAt}, nil
		}
	}
	if m == nil || local {
		sha, err := s.git.WorkspaceBranchCommit(ctx, ws, branch)
		if err != nil {
			return domain.LaunchBase{}, err
		}
		return domain.LaunchBase{Commit: sha, Branch: branch, Source: "workspace", CheckedAt: s.now().UTC()}, nil
	}
	git, ok := s.git.(branchGit)
	if !ok {
		return domain.LaunchBase{}, errors.New("mirror: source branch fetch unavailable")
	}
	req, err := s.branchRequest(ctx, *m)
	if err != nil {
		return domain.LaunchBase{}, err
	}
	var number int
	if pr != nil {
		number = pr.Number
	}
	sha, err := git.SourceTip(ctx, ws, *req, branch, number)
	if err != nil {
		return domain.LaunchBase{}, err
	}
	if pr != nil && sha != expected {
		return domain.LaunchBase{}, fmt.Errorf("pull request #%d moved during fetch; review the new head and try again", number)
	}
	return domain.LaunchBase{Commit: sha, Branch: branch, Source: m.SourceURL, CheckedAt: s.now().UTC()}, nil
}
