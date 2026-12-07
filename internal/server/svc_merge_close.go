package server

import (
	"context"
	"log/slog"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/watch"
)

type mergeCloser struct {
	deps   Deps
	prs    *watch.PRs
	cancel context.CancelFunc
	done   chan struct{}
}

func (m *mergeCloser) Start(ctx context.Context) error {
	ctx, m.cancel = context.WithCancel(context.WithoutCancel(ctx))
	m.done = make(chan struct{})
	go func() {
		defer close(m.done)
		select {
		case <-ctx.Done():
			return
		case <-m.deps.Runs.RecoveryReady():
		}
		tick := time.NewTicker(watch.PRPollIdle)
		defer tick.Stop()
		for {
			if err := m.sweep(ctx); err != nil && ctx.Err() == nil {
				slog.Warn("auto-close merged sessions", "error", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	}()
	return nil
}

func (m *mergeCloser) Close() error {
	if m.cancel != nil {
		m.cancel()
		<-m.done
	}
	return nil
}

func (m *mergeCloser) sweep(ctx context.Context) error {
	runs, err := m.deps.Store.ListActiveRuns(ctx)
	if err != nil {
		return err
	}
	for _, run := range runs {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !run.AwaitsReview(false) || run.Review != domain.ReviewReady || run.Protected ||
			run.AdoptionNeeded || run.LastCommit == "" || len(run.Extras) != 0 ||
			!m.deps.Git.HostCheckout(run.ID) {
			continue
		}
		if err := m.check(ctx, run); err != nil && ctx.Err() == nil {
			slog.Warn("auto-close merged session", "run", run.ID, "error", err)
		}
	}
	return nil
}

func (m *mergeCloser) check(ctx context.Context, run *domain.Run) error {
	prs, err := m.deps.Store.RunPullRequests(ctx, run.ID)
	if err != nil {
		return err
	}
	matched := false
	for _, pr := range prs {
		if pr.RepoWorkspace != "" {
			continue
		}
		result, err := m.prs.Evaluate(ctx, watch.PRCheck{
			Member: run.MemberID,
			Target: protocol.WatchTarget{Kind: protocol.WatchTargetPR, RunID: string(run.ID), Repo: pr.Repository, Number: pr.Number},
		})
		if err != nil {
			return err
		}
		if result.Observed.PRState == "merged" && result.Observed.HeadSHA == run.LastCommit {
			matched = true
		}
	}
	if matched {
		clean, err := m.deps.Git.CleanCheckoutAt(ctx, run.ID, run.LastCommit)
		if !clean || err != nil {
			return err
		}
		return m.deps.SSHServer().CloseMergedReview(ctx, run, func(ctx context.Context, run *domain.Run) error {
			return m.deps.Runs.CloseMergedReview(ctx, run, m.deps.Git.CleanCheckoutAt)
		})
	}
	return nil
}
