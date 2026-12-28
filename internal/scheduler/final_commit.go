package scheduler

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
)

// A session's final commit and the publish after it each get their own
// budget, so a slow commit leaves the publish all of its own, and so does
// the collect of its working copies before them. The commit
// before a cleanup removes a checkout gets the commit's. Each check for
// work a commit cannot carry gets its own too: git over the files a
// session wrote can run for ever.
const (
	copyCollectTimeout    = time.Minute
	finalCommitTimeout    = time.Minute
	finalPublishTimeout   = time.Minute
	uncarriedCheckTimeout = time.Minute
)

type finalResult struct {
	committed, published  string
	commitErr, publishErr error
}

// commitAndPublish is finalCommitPublish off the caller's context: a
// caller that goes away neither cancels the commit and publish nor keeps
// their outcome from being recorded.
func (s *Scheduler) commitAndPublish(ctx context.Context, run domain.RunID, message string) finalResult {
	return s.finalCommitPublish(context.WithoutCancel(ctx), run, message)
}

// finalCommitPublish makes run's final commit and publishes its branch,
// each on its budget, and records their outcome.
func (s *Scheduler) finalCommitPublish(ctx context.Context, run domain.RunID, message string) finalResult {
	var res finalResult
	collectCtx, cancel := context.WithTimeout(ctx, copyCollectTimeout)
	s.collectCopies(collectCtx, run, message)
	cancel()
	commitCtx, cancel := context.WithTimeout(ctx, finalCommitTimeout)
	res.committed, res.commitErr = s.commitAll(commitCtx, run, message)
	cancel()
	if res.commitErr != nil {
		slog.Warn("scheduler: final commit", "run", run, "error", res.commitErr)
	}
	publishCtx, cancel := context.WithTimeout(ctx, finalPublishTimeout)
	res.published, res.publishErr = s.cfg.Git.PublishRunBranch(publishCtx, run)
	cancel()
	if res.publishErr != nil {
		slog.Warn("scheduler: publish run branch", "run", run, "error", res.publishErr)
	}
	recordCtx, cancel := context.WithTimeout(ctx, finalizeTimeout)
	defer cancel()
	s.recordFinal(recordCtx, run, res)
	return res
}

// recordFinal keeps a failed final commit, or a failed publish other than
// a refusal, as run's row with git's error, as recordPublish keeps a
// refusal: once run has ended or while it ends, else for its end. A commit
// that succeeded drops a failed one's row that the publish left. A checkout
// that is gone is not a failure.
func (s *Scheduler) recordFinal(ctx context.Context, run domain.RunID, res finalResult) {
	commitFailed := finalFailures(domain.PublishRefusal{Key: run, Outcome: domain.PublishCommitFailed}, res.commitErr)
	publishFailed := finalFailures(domain.PublishRefusal{Key: run, Outcome: domain.PublishFailed, Head: res.committed}, res.publishErr)
	failed := commitFailed
	for _, f := range publishFailed {
		if !slices.ContainsFunc(commitFailed, func(c domain.PublishRefusal) bool { return c.Key == f.Key }) {
			failed = append(failed, f)
		}
	}
	// A repository without its own failure committed what it had to, unless
	// no commit was made; a failed publish of the main repository publishes
	// no other.
	committed := res.commitErr == nil || len(gitengine.FinalFailures(res.commitErr)) > 0
	extrasPublished := !slices.ContainsFunc(publishFailed, func(f domain.PublishRefusal) bool { return f.Key == run })
	ending := s.endUnderWay(run)
	s.publishRefusedMu.Lock()
	defer s.publishRefusedMu.Unlock()
	r, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		slog.Warn("scheduler: record a failed final commit or publish", "run", run, "error", err)
		return
	}
	for i := range failed {
		ofRun(r, &failed[i])
	}
	if !r.Status.Terminal() && !ending {
		for _, f := range failed {
			pending := slices.DeleteFunc(s.publishRefused[run], func(p domain.PublishRefusal) bool { return p.Key == f.Key })
			s.publishRefused[run] = append(pending, f)
		}
		return
	}
	delete(s.publishRefused, run)
	held, err := s.cfg.Store.ListPublishRefusals(ctx, run)
	if err != nil {
		slog.Warn("scheduler: read a session's refused publishes", "run", run, "error", err)
		return
	}
	outcome := func(key domain.RunID) domain.PublishOutcome {
		if i := slices.IndexFunc(held, func(h domain.PublishRefusal) bool { return h.Key == key }); i >= 0 {
			return held[i].Outcome
		}
		return ""
	}
	for _, f := range failed {
		s.setPublishRefusalLocked(ctx, r.WorkspaceID, run, outcome(f.Key), f)
	}
	if !committed {
		return
	}
	// recordPublish leaves a failed commit's row to this commit's outcome.
	refusals := gitengine.PublishRefusals(res.publishErr)
	for _, h := range held {
		if !h.Outcome.Failed() || h.Key != run && !extrasPublished ||
			slices.ContainsFunc(failed, func(f domain.PublishRefusal) bool { return f.Key == h.Key }) {
			continue
		}
		if j := slices.IndexFunc(refusals, func(p domain.PublishRefusal) bool { return p.Key == h.Key }); j >= 0 {
			s.setPublishRefusalLocked(ctx, r.WorkspaceID, run, h.Outcome, refusals[j])
		} else {
			s.dropPublishRefusalLocked(ctx, r.WorkspaceID, h, publishedNote)
		}
	}
}

// ofRun makes row, of a repository of r, r's: with the repository's
// workspace, and r's branch when row names none.
func ofRun(r *domain.Run, row *domain.PublishRefusal) {
	row.Run, row.Workspace = r.ID, r.WorkspaceID
	if j := slices.IndexFunc(r.Extras, func(x domain.RunRepo) bool { return x.Key == row.Key }); j >= 0 {
		row.Workspace = r.Extras[j].WorkspaceID
	}
	if row.Branch == "" {
		row.Branch = r.Branch
	}
}

// finalFailures are the rows of err, a run's final commit or publish, one
// per repository that failed other than by a refusal; an error no
// repository claims is main's, the main repository's row.
func finalFailures(main domain.PublishRefusal, err error) []domain.PublishRefusal {
	if err == nil || errors.Is(err, gitengine.ErrCheckoutNotFound) && len(gitengine.FinalFailures(err)) == 0 {
		return nil
	}
	var rows []domain.PublishRefusal
	for _, f := range gitengine.FinalFailures(err) {
		row := f.PublishRefusal
		row.Failure = boundedError(gitengine.ReasonText(f.Err))
		rows = append(rows, row)
	}
	if len(rows) == 0 && len(gitengine.PublishRefusals(err)) == 0 {
		main.Failure = boundedError(gitengine.ReasonText(err))
		rows = append(rows, main)
	}
	return rows
}

// boundedError is msg, why a row's commit, publish or checkout failed, cut
// to domain.PublishErrorLimit bytes.
func boundedError(msg string) string {
	if len(msg) <= domain.PublishErrorLimit {
		return msg
	}
	return strings.ToValidUTF8(msg[:domain.PublishErrorLimit], "")
}

// retryFailedCommit commits and publishes again the work of r, whose final
// commit failed and whose checkout is on the server.
func (s *Scheduler) retryFailedCommit(ctx context.Context, r *domain.Run) {
	msg := "wip: "
	if r.Status == domain.RunCompleted || r.Status == domain.RunMerged {
		msg = completedCommitPrefix
	}
	s.finalCommitPublish(ctx, r.ID, msg+taskLine(r.Task))
}
