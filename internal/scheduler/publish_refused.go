package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// refusalRecordingGit records what the workspace's bound refused of each
// publish of a run's branches (recordPublish).
type refusalRecordingGit struct {
	GitEngine
	s *Scheduler
}

func (g refusalRecordingGit) PublishRunBranch(ctx context.Context, run domain.RunID) (string, error) {
	commit, err := g.GitEngine.PublishRunBranch(ctx, run)
	g.s.recordPublish(ctx, run, err)
	return commit, err
}

// recordPublish keeps what the bound refused of run's publish, which ended
// with err: as the run's rows once it has ended, as a close of a running
// headless session ends it before its last publish, or for its end. A
// publish that succeeded drops the rows. One that failed otherwise changes
// nothing.
func (s *Scheduler) recordPublish(ctx context.Context, run domain.RunID, err error) {
	refusals := gitengine.PublishRefusals(err)
	if err != nil && len(refusals) == 0 {
		return
	}
	s.publishRefusedMu.Lock()
	defer s.publishRefusedMu.Unlock()
	r, getErr := s.cfg.Store.GetRun(ctx, run)
	if getErr != nil {
		slog.Warn("scheduler: record a refused publish", "run", run, "error", getErr)
		return
	}
	if !r.Status.Terminal() {
		s.publishRefused[run] = refusals
		return
	}
	s.storePublishRefusalsLocked(ctx, r.ID, r.WorkspaceID, refusals)
}

// takePublishRefusalsLocked writes, once run has ended, what its last
// publish recorded. The caller holds mu.
func (s *Scheduler) takePublishRefusalsLocked(ctx context.Context, run domain.RunID, workspace domain.WorkspaceID) {
	s.publishRefusedMu.Lock()
	defer s.publishRefusedMu.Unlock()
	refusals, ok := s.publishRefused[run]
	if !ok {
		return
	}
	delete(s.publishRefused, run)
	s.storePublishRefusalsLocked(ctx, run, workspace, refusals)
}

// storePublishRefusalsLocked makes refusals run's rows, never touching the
// run's own status or reason; with none, every row goes. The caller holds
// publishRefusedMu.
func (s *Scheduler) storePublishRefusalsLocked(ctx context.Context, run domain.RunID, workspace domain.WorkspaceID, refusals []domain.PublishRefusal) {
	held, err := s.cfg.Store.ListPublishRefusals(ctx, run)
	if err != nil {
		slog.Warn("scheduler: read a session's refused publishes", "run", run, "error", err)
		return
	}
	published := len(refusals) == 0
	// A failed final commit's row stays until a commit succeeds
	// (recordFinal): what was published is not that work.
	held = slices.DeleteFunc(held, func(h domain.PublishRefusal) bool {
		if h.Outcome != domain.PublishCommitFailed {
			return false
		}
		refusals = slices.DeleteFunc(refusals, func(r domain.PublishRefusal) bool { return r.Key == h.Key })
		return true
	})
	if published {
		for _, row := range held {
			s.dropPublishRefusalLocked(ctx, workspace, row, publishedNote)
		}
		return
	}
	for _, r := range refusals {
		var was domain.PublishOutcome
		if i := slices.IndexFunc(held, func(h domain.PublishRefusal) bool { return h.Key == r.Key }); i >= 0 {
			was = held[i].Outcome
		}
		s.setPublishRefusalLocked(ctx, workspace, run, was, r)
	}
}

// setPublishRefusalLocked records r, which was in outcome was ("" for a new
// row), and notes a new outcome on the session's timeline. The caller holds
// publishRefusedMu.
func (s *Scheduler) setPublishRefusalLocked(ctx context.Context, workspace domain.WorkspaceID, run domain.RunID, was domain.PublishOutcome, r domain.PublishRefusal) {
	r.Run, r.UpdatedAt = run, time.Now().UTC()
	if err := s.cfg.Store.SetPublishRefusal(ctx, r); err != nil {
		slog.Warn("scheduler: record a refused publish", "run", run, "repo", r.Key, "error", err)
		return
	}
	if r.Outcome != was {
		s.publishTimeline(ctx, workspace, run, "", events.TimelineNote, s.cfg.Git.PublishRefusalNote(r))
	}
}

// dropPublishRefusalLocked removes row and notes why on the session's
// timeline: note, given the branch, says so. The caller holds
// publishRefusedMu.
func (s *Scheduler) dropPublishRefusalLocked(ctx context.Context, workspace domain.WorkspaceID, row domain.PublishRefusal, note string) {
	if err := s.cfg.Store.DeletePublishRefusal(ctx, row.Run, row.Key); err != nil {
		slog.Warn("scheduler: drop a refused publish", "run", row.Run, "repo", row.Key, "error", err)
		return
	}
	s.publishTimeline(ctx, workspace, row.Run, "", events.TimelineNote, fmt.Sprintf(note, row.Branch))
}

// recordKeptCheckouts makes kept, the repositories of ended r whose
// checkouts its last cleanup kept for their unpublished commits, r's
// checkout-kept rows; with none, as once cleanup removed the checkouts,
// every such row goes, with keptRemovedNote. A repository with a row of
// another outcome keeps it, and its retry. The note of a kept checkout is
// cleanupFailed's.
func (s *Scheduler) recordKeptCheckouts(ctx context.Context, r *domain.Run, kept []domain.PublishRefusal) {
	s.publishRefusedMu.Lock()
	defer s.publishRefusedMu.Unlock()
	held, err := s.cfg.Store.ListPublishRefusals(ctx, r.ID)
	if err != nil {
		slog.Warn("scheduler: read a session's refused publishes", "run", r.ID, "error", err)
		return
	}
	for _, h := range held {
		if h.Outcome != domain.PublishCheckoutKept || slices.ContainsFunc(kept, func(k domain.PublishRefusal) bool { return k.Key == h.Key }) {
			continue
		}
		s.dropPublishRefusalLocked(ctx, r.WorkspaceID, h, keptRemovedNote)
	}
	for _, k := range kept {
		if i := slices.IndexFunc(held, func(h domain.PublishRefusal) bool { return h.Key == k.Key }); i >= 0 &&
			(held[i].Outcome != domain.PublishCheckoutKept || held[i].Failure == k.Failure) {
			continue
		}
		ofRun(r, &k)
		k.UpdatedAt = time.Now().UTC()
		if err := s.cfg.Store.SetPublishRefusal(ctx, k); err != nil {
			slog.Warn("scheduler: record a kept checkout", "run", r.ID, "repo", k.Key, "error", err)
		}
	}
}

// publishedNote is the timeline's note once a refused branch is published,
// goneNote once nothing of the session is kept to publish it from, and
// keptRemovedNote once cleanup removed a checkout it had kept.
const (
	publishedNote   = "Cloudfield published branch %s, which it did not publish when the session ended."
	goneNote        = "Cloudfield no longer tries to publish branch %s: the session's checkout or its workspace repository is gone."
	keptRemovedNote = "Cloudfield removed the checkout it kept for branch %s."
)

// goRetryRefusedPublishes retries, off the supervisor's loop, the refused
// publishes of ended sessions, one retry at a time, unless a pass is still
// retrying them. Shutdown cancels it.
func (s *Scheduler) goRetryRefusedPublishes(ctx context.Context) {
	rows, err := s.cfg.Store.ListPublishRefusals(ctx, "")
	if err != nil {
		slog.Warn("scheduler: list refused publishes", "error", err)
		return
	}
	s.publishRefusedMu.Lock()
	busy := s.publishRetrying
	s.publishRetrying = len(rows) > 0 || busy
	s.publishRefusedMu.Unlock()
	if busy || len(rows) == 0 {
		return
	}
	s.wg.Go(func() {
		defer func() {
			s.publishRefusedMu.Lock()
			s.publishRetrying = false
			s.publishRefusedMu.Unlock()
		}()
		for len(rows) > 0 && s.superCtx.Err() == nil {
			n := 1
			for n < len(rows) && rows[n].Run == rows[0].Run {
				n++
			}
			if err := s.retryHeldPublishes(s.superCtx, rows[0].Run, rows[:n:n]); err != nil {
				slog.Warn("scheduler: retry a refused publish", "run", rows[0].Run, "error", err)
			}
			rows = rows[n:]
		}
	})
}

// retryHeldPublishes retries those of rows, run's unpublished branches,
// that it still holds unchanged, or all it holds when rows is nil. One
// retry of run runs at a time, so a person's and the hourly pass's never
// publish the same branch together nor act on a row the other changed.
func (s *Scheduler) retryHeldPublishes(ctx context.Context, run domain.RunID, rows []domain.PublishRefusal) error {
	unlock, err := s.lockPublishRetry(ctx, run)
	if err != nil {
		return err
	}
	defer unlock()
	held, err := s.cfg.Store.ListPublishRefusals(ctx, run)
	if err != nil {
		return fmt.Errorf("read session %s's unpublished branches: %w", run, err)
	}
	if rows != nil {
		held = slices.DeleteFunc(held, func(h domain.PublishRefusal) bool {
			return !slices.ContainsFunc(rows, func(r domain.PublishRefusal) bool { return r.Key == h.Key && r.UpdatedAt.Equal(h.UpdatedAt) })
		})
	}
	if len(held) > 0 {
		s.retryRefusedPublish(ctx, run, held)
	}
	return nil
}

// lockPublishRetry waits, until ctx ends, for the retry of run's
// unpublished branches under way to end, and makes the caller's the one
// under way until unlock.
func (s *Scheduler) lockPublishRetry(ctx context.Context, run domain.RunID) (unlock func(), err error) {
	for {
		s.publishRefusedMu.Lock()
		busy, ok := s.publishRetries[run]
		if !ok {
			done := make(chan struct{})
			if s.publishRetries == nil {
				s.publishRetries = make(map[domain.RunID]chan struct{})
			}
			s.publishRetries[run] = done
			s.publishRefusedMu.Unlock()
			return func() {
				s.publishRefusedMu.Lock()
				delete(s.publishRetries, run)
				s.publishRefusedMu.Unlock()
				close(done)
			}, nil
		}
		s.publishRefusedMu.Unlock()
		select {
		case <-busy:
		case <-ctx.Done():
			return nil, fmt.Errorf("wait for the other try to publish session %s's branches: %w", run, ctx.Err())
		}
	}
}

// RetryPublish retries now, as the hourly pass does, every unpublished
// branch of run, which has ended on this server, and answers them as its
// page shows them after the try. The try runs to its end, for at most
// protocol.RunRepublishTimeout or until shutdown, whether or not the caller
// waits.
func (s *Scheduler) RetryPublish(ctx context.Context, run *domain.Run) ([]protocol.PublishRefusal, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), protocol.RunRepublishTimeout)
	defer cancel()
	defer context.AfterFunc(s.superCtx, cancel)()
	err := s.retryHeldPublishes(ctx, run.ID, nil)
	if ctx.Err() != nil {
		return nil, fmt.Errorf("publish session %s's branches again: the try did not end within %s; the server tries again within the hour", run.ID, protocol.RunRepublishTimeout)
	}
	if err != nil {
		return nil, err
	}
	r, err := s.cfg.Store.GetRun(ctx, run.ID)
	if err != nil {
		return nil, fmt.Errorf("read session %s after publishing its branches again: %w", run.ID, err)
	}
	if !r.Status.Terminal() {
		return nil, &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf("session %s is %s again; Cloudfield publishes its branch as it ends", r.ID, r.Status)}
	}
	return s.publishRefusals(ctx, r)
}

// retryRefusedPublish publishes again each of rows, the unpublished
// branches of run, while it stays ended: a failed publish's at the commit
// it recorded, and a failed final commit's after committing again
// (retryFailedCommit) while the checkout is on the server; once it is
// gone, the failed commit's row goes. A branch a member moved or deleted
// gets its own outcome, logged when it is first found; a failed one that
// fails again keeps the new error.
func (s *Scheduler) retryRefusedPublish(ctx context.Context, run domain.RunID, rows []domain.PublishRefusal) {
	r, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			slog.Warn("scheduler: retry a refused publish", "run", run, "error", err)
		}
		return
	}
	if !r.Status.Terminal() || elsewhere(r) {
		return
	}
	if slices.ContainsFunc(rows, func(row domain.PublishRefusal) bool {
		return row.Outcome == domain.PublishCommitFailed && s.cfg.Git.HostCheckout(row.Key)
	}) {
		// One commit and publish covers every repository of the run and
		// records its outcome; only the rows it left untouched remain.
		s.retryFailedCommit(ctx, r)
		if ctx.Err() != nil {
			return
		}
		held, err := s.cfg.Store.ListPublishRefusals(ctx, run)
		if err != nil {
			slog.Warn("scheduler: read a session's refused publishes", "run", run, "error", err)
			return
		}
		rows = slices.DeleteFunc(slices.Clone(rows), func(row domain.PublishRefusal) bool {
			return row.Outcome == domain.PublishCommitFailed || !slices.ContainsFunc(held, func(h domain.PublishRefusal) bool {
				return h.Key == row.Key && h.UpdatedAt.Equal(row.UpdatedAt)
			})
		})
	}
	for _, row := range rows {
		if s.retryReason(r, row) != "" {
			continue
		}
		err := s.cfg.Git.RetryRefusedPublish(ctx, row, r.WorkspaceID)
		if ctx.Err() != nil {
			return
		}
		found := gitengine.PublishRefusals(err)
		s.publishRefusedMu.Lock()
		switch {
		case err == nil:
			s.dropPublishRefusalLocked(ctx, r.WorkspaceID, row, publishedNote)
		case errors.Is(err, gitengine.ErrNothingToPublish):
			s.dropPublishRefusalLocked(ctx, r.WorkspaceID, row, goneNote)
		case row.Outcome == domain.PublishCommitFailed:
			slog.Warn("scheduler: retry a failed commit", "run", run, "repo", row.Key, "error", err)
		case len(found) == 1 && found[0].Key == row.Key:
			if found[0].Outcome != row.Outcome && found[0].Outcome != domain.PublishRefused {
				slog.Info("scheduler: a member moved or deleted the branch of a refused publish; it stays unpublished",
					"run", run, "repo", row.Key, "branch", row.Branch, "outcome", found[0].Outcome)
			}
			s.setPublishRefusalLocked(ctx, r.WorkspaceID, run, row.Outcome, found[0])
		case row.Outcome.Failed() && len(found) == 0:
			row.Failure = boundedError(err)
			s.setPublishRefusalLocked(ctx, r.WorkspaceID, run, row.Outcome, row)
			slog.Warn("scheduler: retry a failed publish", "run", run, "repo", row.Key, "error", err)
		default:
			slog.Warn("scheduler: retry a refused publish", "run", run, "repo", row.Key, "error", err)
		}
		s.publishRefusedMu.Unlock()
	}
}

// retryReason is why neither the hourly pass nor a person's retry tries
// row of ended r again, or "" when they do.
func (s *Scheduler) retryReason(r *domain.Run, row domain.PublishRefusal) string {
	switch {
	case row.Outcome == domain.PublishCheckoutKept:
		return "Cloudfield keeps the session's checkout, since its commits are not published, and tries again when it next cleans up checkouts, not when asked to publish again."
	case row.Outcome == domain.PublishCommitFailed && s.cfg.Git.IsVMCheckout(r.ID):
		return "The changes are on the session VM's disk, which the server keeps until a commit of them succeeds or the session is deleted; publishing again does not commit a VM's changes. Relaunch, or cfd reopen <session-id>, starts its VM from that disk."
	}
	return ""
}

// PublishRefusals are the branches of an ended session Cloudfield has not
// published, as its page shows them; none while it runs, or when they
// cannot be read.
func (s *Scheduler) PublishRefusals(ctx context.Context, run *domain.Run) []protocol.PublishRefusal {
	if !run.Status.Terminal() {
		return nil
	}
	out, err := s.publishRefusals(ctx, run)
	if err != nil {
		slog.Warn("scheduler: read a session's refused publishes", "run", run.ID, "error", err)
	}
	return out
}

// publishRefusals are the branches of ended run Cloudfield has not
// published, as its page shows them.
func (s *Scheduler) publishRefusals(ctx context.Context, run *domain.Run) ([]protocol.PublishRefusal, error) {
	rows, err := s.cfg.Store.ListPublishRefusals(ctx, run.ID)
	if err != nil {
		return nil, fmt.Errorf("read session %s's unpublished branches: %w", run.ID, err)
	}
	var out []protocol.PublishRefusal
	for _, r := range rows {
		shown := protocol.PublishRefusal{
			Branch: r.Branch, Outcome: string(r.Outcome), Head: r.Head, Size: r.Size, Whole: r.Whole, Bound: r.Bound, Error: r.Failure,
			Note: s.cfg.Git.PublishRefusalNote(r), RetryReason: s.retryReason(run, r),
		}
		shown.Retry = shown.RetryReason == ""
		if r.Outcome == domain.PublishRefused {
			shown.Command = s.cfg.Git.PublishRefusalCommand(r)
		}
		out = append(out, shown)
	}
	return out, nil
}
