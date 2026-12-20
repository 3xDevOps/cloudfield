package scheduler

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// launchRun captures the base of a launch and returns the row it creates.
func (s *Scheduler) launchRun(ctx context.Context, workspace domain.WorkspaceID, member, account domain.MemberID, task, harness string, mode domain.LaunchMode, acp, perUse bool, extraRepos []domain.RunRepo, opts domain.LaunchOptions) (*domain.Run, error) {
	s.mu.Lock()
	bases := s.cfg.Bases
	s.mu.Unlock()
	if bases == nil {
		return nil, errors.New("scheduler: base capture is not configured")
	}
	prompts, err := s.launchPrompts(ctx, member, harness, opts)
	if err != nil {
		return nil, err
	}
	var extrasCh chan extraCapture
	if len(opts.ExtraWorkspaces) > 0 {
		extrasCh = make(chan extraCapture, 1)
		go func() {
			repos, captureErr := s.captureExtras(ctx, bases, extraRepos)
			extrasCh <- extraCapture{repos, captureErr}
		}()
	}
	var base domain.LaunchBase
	switch {
	case opts.Base != nil:
		base = *opts.Base
	case opts.FromCommit != "":
		base = domain.LaunchBase{Commit: opts.FromCommit, Branch: opts.FromBranch, Source: domain.BaseFromRun, CheckedAt: time.Now().UTC()}
	default:
		base, err = captureBase(ctx, bases, workspace, opts.CachedBase)
	}
	var extras extraCapture
	if extrasCh != nil {
		extras = <-extrasCh
	}
	runtime.Step(ctx, "base")
	if err != nil {
		return nil, err
	}
	if extras.err != nil {
		return nil, extras.err
	}
	source := base.Source
	run := &domain.Run{
		WorkspaceID:     workspace,
		MemberID:        member,
		AccountMemberID: account,
		Task:            task,
		Harness:         harness,
		Mode:            mode,
		Model:           opts.Model,
		Effort:          opts.Effort,
		Permission:      opts.Permission,
		PromptPolicy:    prompts,
		Limits:          opts.Limits,
		Via:             domain.ViaFrom(ctx),
		InPerson:        domain.InPersonFrom(ctx),
		ACP:             acp,
		Status:          domain.RunQueued,
		BaseCommit:      base.Commit,
		BaseBranch:      base.Branch,
		WorkingBranch:   base.WorkingBranch,
		StartPR:         base.StartPR,
		BaseSource:      source,
		BaseCheckedAt:   base.CheckedAt,
		Fallback:        opts.Fallback,
		AccountLogin:    opts.AccountLogin,
		Extras:          extras.repos,
		LinearIssueURL:  opts.LinearIssueURL,
	}
	run.AccountLoginPerUse = perUse
	if opts.RequestedAccount != account {
		run.RequestedAccountMemberID = opts.RequestedAccount
	}
	return run, nil
}

// launchBranch checks the branch name opts gives run's launch, before
// anything of the session exists, and returns opts with the name as run's
// repository takes it. A blank name lets the server name the branch.
func (s *Scheduler) launchBranch(ctx context.Context, run *domain.Run, opts domain.LaunchOptions) (domain.LaunchOptions, error) {
	if run.WorkingBranch != "" {
		run.BranchSource = domain.BranchLaunch
		return opts, nil
	}
	if strings.TrimSpace(opts.Branch) == "" {
		opts.Branch = ""
		return opts, nil
	}
	branch, err := s.cfg.Git.CheckLaunchBranch(ctx, run.WorkspaceID, run.BaseBranch, opts.Branch)
	if err != nil {
		return opts, launchBranchError(err)
	}
	opts.Branch, run.BranchSource = branch, domain.BranchLaunch
	return opts, nil
}

// captureBase captures workspace's base as a launch records it; cached is
// the mirror commit a retry of a failed capture accepts.
func captureBase(ctx context.Context, bases BaseCapture, workspace domain.WorkspaceID, cached string) (domain.LaunchBase, error) {
	captured, err := bases.Capture(ctx, workspace, cached)
	if err == nil && cached != "" && (!captured.Cached || captured.Commit != cached) {
		err = &gitengine.MirrorError{Kind: gitengine.MirrorErrorInvalidRequest, WorkspaceID: workspace, Base: cached, Observed: captured.Commit}
	}
	if err != nil {
		return domain.LaunchBase{}, &BaseCaptureError{Capture: captured, Err: err}
	}
	base := domain.LaunchBase{Commit: captured.Commit, Branch: captured.Branch, Source: captured.Source, CheckedAt: captured.CheckedAt}
	switch {
	case captured.Cached && base.Source != "":
		base.Source = "cached:" + base.Source
	case captured.Cached:
		base.Source = "cached"
	case !captured.Configured:
		base.Source = "local"
	}
	return base, nil
}

// CaptureLaunchBase captures workspace's base now, for a launch that
// starts from it once the server has room.
func (s *Scheduler) CaptureLaunchBase(ctx context.Context, workspace domain.WorkspaceID, cached string) (domain.LaunchBase, error) {
	s.mu.Lock()
	bases := s.cfg.Bases
	s.mu.Unlock()
	if bases == nil {
		return domain.LaunchBase{}, errors.New("scheduler: base capture is not configured")
	}
	return captureBase(ctx, bases, workspace, cached)
}
