package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	githubservice "github.com/cloudfield-ai/cloudfield/internal/github"
	mirrorservice "github.com/cloudfield-ai/cloudfield/internal/mirror"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func init() {
	registerGuarded(protocol.MethodWorkspaceBranches, permissions.Launch, workspaceTarget, (*Server).workspaceBranches)
}

type branchSource interface {
	Branches(context.Context, domain.WorkspaceID, string, int) (mirrorservice.BranchPage, error)
	CaptureBranch(context.Context, domain.WorkspaceID, mirrorservice.BranchSelection) (domain.LaunchBase, error)
}

type branchPulls interface {
	PullHead(context.Context, domain.MemberID, string, int) (domain.BranchPR, string, error)
	OpenPulls(context.Context, domain.MemberID, string, string, int) ([]domain.BranchPR, bool, error)
}

var _ branchSource = (*mirrorservice.Service)(nil)
var _ branchPulls = (*githubservice.Service)(nil)

func (s *Server) workspaceBranches(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	id, _ := ctx.Value(connIdentityKey{}).(connIdentity)
	if fromAssistant(ctx) || id.connector != "" {
		return nil, denied("choose a starting branch or pull request from the dashboard or `cfd session`")
	}
	p, perr := decodeParams[protocol.WorkspaceBranchesParams](raw)
	if perr != nil {
		return nil, perr
	}
	if p.Page < 0 || len(p.Query) > 1024 {
		return nil, invalidParams("page must be non-negative and query at most 1024 bytes")
	}
	source, ok := s.cfg.Services.Mirrors.(branchSource)
	if !ok {
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: "workspace branches are unavailable"}
	}
	ws := domain.WorkspaceID(p.WorkspaceID)
	page, query := max(1, p.Page), strings.TrimSpace(p.Query)
	got, err := source.Branches(ctx, ws, query, page)
	result := protocol.WorkspaceBranchesResult{Branches: make([]protocol.WorkspaceBranch, 0, len(got.Branches)+len(got.Workspace))}
	for _, name := range got.Branches {
		result.Branches = append(result.Branches, protocol.WorkspaceBranch{Name: name})
	}
	for _, name := range got.Workspace {
		result.Branches = append(result.Branches, protocol.WorkspaceBranch{Name: name, Workspace: true})
	}
	var more bool
	if got.GitHubRepository != "" {
		if perr := s.requireIn(ctx, member, permissions.Launch, ws, protocol.MethodWorkspaceBranches); perr != nil {
			return nil, perr
		}
		var pullErr error
		result.PullRequests, more, pullErr = s.listBranchPulls(ctx, member, got.GitHubRepository, query, page)
		err = errors.Join(err, pullErr)
	}
	if got.More || more {
		result.NextPage = page + 1
	}
	if err != nil {
		result.Error = err.Error()
	}
	if perr := s.requireIn(ctx, member, permissions.Launch, ws, protocol.MethodWorkspaceBranches); perr != nil {
		return nil, perr
	}
	return result, nil
}

func (s *Server) listBranchPulls(ctx context.Context, member domain.MemberID, repo, query string, page int) ([]domain.BranchPR, bool, error) {
	github, ok := s.cfg.Services.GitHub.(branchPulls)
	if !ok {
		return nil, false, errors.New("GitHub pull requests are unavailable")
	}
	if n, err := strconv.Atoi(strings.TrimPrefix(query, "#")); err == nil && n > 0 && strings.HasPrefix(query, "#") {
		if page > 1 {
			return nil, false, nil
		}
		pr, _, err := github.PullHead(ctx, member, repo, n)
		if err != nil {
			return nil, false, err
		}
		return []domain.BranchPR{pr}, false, nil
	}
	return github.OpenPulls(ctx, member, repo, query, page)
}

func (s *Server) captureBranchStart(ctx context.Context, member domain.MemberID, p protocol.RunLaunchParams) (domain.LaunchBase, error) {
	source, ok := s.cfg.Services.Mirrors.(branchSource)
	if !ok {
		return domain.LaunchBase{}, errors.New("workspace branches are unavailable")
	}
	ws := domain.WorkspaceID(p.WorkspaceID)
	if p.PullRequest == 0 {
		return source.CaptureBranch(ctx, ws, mirrorservice.BranchSelection{Branch: p.FromBranch, Workspace: p.FromWorkspace, Continue: p.ContinueBranch})
	}
	state, err := s.cfg.Services.Mirrors.Status(ctx, ws)
	if err != nil {
		return domain.LaunchBase{}, err
	}
	repo := mirrorservice.GitHubSource(state.Mirror)
	if p.PullRequestRepository != "" && !strings.EqualFold(repo, p.PullRequestRepository) {
		return domain.LaunchBase{}, &protocol.Error{Code: protocol.CodeConflict, Message: "The workspace source changed. Choose the pull request again."}
	}
	if repo == "" {
		return domain.LaunchBase{}, errors.New("starting from a pull request requires an adopted GitHub source mirror")
	}
	github, ok := s.cfg.Services.GitHub.(branchPulls)
	if !ok {
		return domain.LaunchBase{}, errors.New("GitHub pull requests are unavailable")
	}
	pr, sha, err := github.PullHead(ctx, member, repo, p.PullRequest)
	if err != nil {
		return domain.LaunchBase{}, err
	}
	if err = checkIn(ctx, s.cfg.Store, member, permissions.Launch, ws); err != nil {
		return domain.LaunchBase{}, err
	}
	return source.CaptureBranch(ctx, ws, mirrorservice.BranchSelection{PR: &pr, ExpectedHead: sha})
}
