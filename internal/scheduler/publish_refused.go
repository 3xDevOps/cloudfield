package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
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

// ObserveRun passes a checkout read through to an engine that can read
// one; any other engine's checkout is unknown.
func (g refusalRecordingGit) ObserveRun(ctx context.Context, run domain.RunID) (gitengine.CheckoutObservation, error) {
	observer, ok := g.GitEngine.(checkoutObserver)
	if !ok {
		return gitengine.CheckoutObservation{}, errors.New("scheduler: the git engine cannot read a checkout")
	}
	return observer.ObserveRun(ctx, run)
}

func (g refusalRecordingGit) PublishRunBranch(ctx context.Context, run domain.RunID) (string, error) {
	commit, err := g.GitEngine.PublishRunBranch(ctx, run)
	g.s.recordPublish(ctx, run, err)
	return commit, err
}

// recordPublish keeps what the bound refused of run's publish, which ended
// with err: as the run's rows once it has ended or while it ends, as a
// close of a running headless session ends it before its last publish; in
// memory for its end while it runs. A publish that succeeded drops the
// rows. One that failed otherwise changes nothing.
func (s *Scheduler) recordPublish(ctx context.Context, run domain.RunID, err error) {
	refusals := gitengine.PublishRefusals(err)
	if err != nil && len(refusals) == 0 {
		return
	}
	ending := s.endUnderWay(run)
	s.publishRefusedMu.Lock()
	defer s.publishRefusedMu.Unlock()
	r, getErr := s.cfg.Store.GetRun(ctx, run)
	if getErr != nil {
		slog.Warn("scheduler: record a refused publish", "run", run, "error", getErr)
		return
	}
	if !r.Status.Terminal() && !ending {
		s.publishRefused[run] = refusals
		return
	}
	s.storePublishRefusalsLocked(ctx, r.ID, r.WorkspaceID, refusals)
}

// endUnderWay reports whether run's session is ending: what its last commit
// and publish leave is then its rows, there before its checkout may go.
func (s *Scheduler) endUnderWay(run domain.RunID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.runs[run]
	return entry != nil && entry.endingLocked()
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
		_, hourly := ctx.Value(hourlyPassKey{}).(bool)
		for _, row := range held {
			if !hourly || row.Outcome != domain.PublishCheckoutKept {
				s.dropPublishRefusalLocked(ctx, workspace, row, publishedNote)
			}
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
		s.publishAgentNote(ctx, workspace, run, "", s.cfg.Git.PublishRefusalNote(r))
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
	s.publishAgentNote(ctx, workspace, row.Run, "", fmt.Sprintf(note, row.Branch))
}

// recordKeptCheckouts makes kept, the repositories of r whose checkouts its
// last removal kept, r's checkout-kept rows, each noted on the session's
// timeline when it is new; every other such row goes, with
// keptRemovedNote. A repository with a row of another outcome keeps it,
// and its retry.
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
	var changed []domain.PublishRefusal
	fresh := map[domain.RunID]bool{}
	for _, k := range kept {
		var was domain.PublishOutcome
		if i := slices.IndexFunc(held, func(h domain.PublishRefusal) bool { return h.Key == k.Key }); i >= 0 {
			if held[i].Outcome != domain.PublishCheckoutKept || held[i].Failure == k.Failure && held[i].Whole {
				continue
			}
			was = held[i].Outcome
		}
		ofRun(r, &k)
		// Nothing writes to a kept checkout, so this one walk of it holds
		// for as long as it is listed.
		k.Size, k.Whole = s.cfg.Git.CheckoutBytes(ctx, k.Key)
		k.UpdatedAt = time.Now().UTC()
		changed, fresh[k.Key] = append(changed, k), k.Outcome != was
	}
	// Together, so that the session's parent and its owner are told of all
	// of them at once.
	if err = s.cfg.Store.SetPublishRefusals(ctx, changed); err != nil {
		slog.Warn("scheduler: record kept checkouts", "run", r.ID, "error", err)
		return
	}
	for _, k := range changed {
		if fresh[k.Key] {
			s.publishAgentNote(ctx, r.WorkspaceID, r.ID, "", s.cfg.Git.PublishRefusalNote(k))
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

// retryHeld retries every unpublished branch of r's session, which the
// caller holds (holdKept).
func (s *Scheduler) retryHeld(ctx context.Context, r *domain.Run) error {
	held, err := s.cfg.Store.ListPublishRefusals(ctx, r.ID)
	if err != nil {
		return fmt.Errorf("read session %s's unpublished branches: %w", r.ID, err)
	}
	if len(held) > 0 {
		s.retryRefusedPublish(ctx, r.ID, held)
	}
	return nil
}

// RetryPublish retries now, as the hourly pass does, every unpublished
// branch of run, which has no sandbox on this server and none starting or
// ending, and answers them as its page shows them after the try. The try
// runs to its end, for at most protocol.RunRepublishTimeout or until
// shutdown, whether or not the caller waits.
func (s *Scheduler) RetryPublish(ctx context.Context, run *domain.Run) ([]protocol.PublishRefusal, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), protocol.RunRepublishTimeout)
	defer cancel()
	defer context.AfterFunc(s.superCtx, cancel)()
	r, release, err := s.holdKept(ctx, run.ID)
	if err == nil {
		err = s.retryHeld(ctx, r)
		release()
	}
	if ctx.Err() != nil {
		return nil, fmt.Errorf("publish session %s's branches again: the try did not end within %s; the server tries again within the hour", run.ID, protocol.RunRepublishTimeout)
	}
	if err != nil {
		return nil, err
	}
	if r, err = s.cfg.Store.GetRun(ctx, run.ID); err != nil {
		return nil, fmt.Errorf("read session %s after publishing its branches again: %w", run.ID, err)
	}
	return s.publishRefusals(ctx, r)
}

// retryRefusedPublish publishes again each of rows, the unpublished
// branches of run, whose session has no sandbox: a failed publish's at the
// commit it recorded, and a failed final commit's after committing again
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
	if elsewhere(r) {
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
			row.Failure = boundedError(gitengine.ReasonText(err))
			s.setPublishRefusalLocked(ctx, r.WorkspaceID, run, row.Outcome, row)
			slog.Warn("scheduler: retry a failed publish", "run", run, "repo", row.Key, "error", err)
		default:
			slog.Warn("scheduler: retry a refused publish", "run", run, "repo", row.Key, "error", err)
		}
		s.publishRefusedMu.Unlock()
	}
}

// retryReason is why neither the hourly pass nor a person's retry tries
// row of r again, or "" when they do.
func (s *Scheduler) retryReason(r *domain.Run, row domain.PublishRefusal) string {
	switch {
	case row.Outcome == domain.PublishCheckoutKept:
		return "Cloudfield keeps the session's checkout for what it holds, and publishing again does not change that. Resume the session to work in the checkout, or discard it."
	case row.Outcome == domain.PublishCommitFailed && s.cfg.Git.IsVMCheckout(r.ID):
		return "The changes are on the session VM's disk, which the server keeps until a commit of them succeeds or the checkout is discarded; publishing again does not commit a VM's changes. Resume the session to start a VM from that disk."
	}
	return ""
}

// PublishRefusals are the branches Cloudfield has not published of a
// session that has ended, or is open with no sandbox or one ending, as its
// page shows them; none while its sandbox is up or starting, or when they
// cannot be read.
func (s *Scheduler) PublishRefusals(ctx context.Context, run *domain.Run) []protocol.PublishRefusal {
	out, err := s.ReadPublishRefusals(ctx, run)
	if err != nil {
		slog.Warn("scheduler: read a session's refused publishes", "run", run.ID, "error", err)
	}
	return out
}

// ReadPublishRefusals is PublishRefusals with the error of a failed read.
func (s *Scheduler) ReadPublishRefusals(ctx context.Context, run *domain.Run) ([]protocol.PublishRefusal, error) {
	if state := s.Sandbox(run.ID).State; !run.Status.Terminal() && state != protocol.SandboxNone && state != protocol.SandboxEnding {
		return nil, nil
	}
	return s.publishRefusals(ctx, run)
}

// publishRefusals are the branches of run Cloudfield has not published,
// as its page shows them. Each is kept, for Resume and Discard, while the
// session has its checkout and no sandbox, and none starting or ending.
func (s *Scheduler) publishRefusals(ctx context.Context, run *domain.Run) ([]protocol.PublishRefusal, error) {
	rows, err := s.cfg.Store.ListPublishRefusals(ctx, run.ID)
	if err != nil {
		return nil, fmt.Errorf("read session %s's unpublished branches: %w", run.ID, err)
	}
	kept := run.Worktree != "" && s.Sandbox(run.ID).State == protocol.SandboxNone
	var out []protocol.PublishRefusal
	for _, r := range rows {
		shown := protocol.PublishRefusal{
			Branch: r.Branch, Outcome: string(r.Outcome), Head: r.Head, Size: r.Size, Whole: r.Whole, Bound: r.Bound, Error: r.Failure,
			Note: s.cfg.Git.PublishRefusalNote(r), RetryReason: s.retryReason(run, r), Kept: kept,
		}
		shown.Retry = shown.RetryReason == ""
		if r.Outcome == domain.PublishRefused {
			shown.Command = s.cfg.Git.PublishRefusalCommand(r)
		}
		out = append(out, shown)
	}
	return out, nil
}
