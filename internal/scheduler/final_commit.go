package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
)

// A session's final commit and the publish after it each get their own
// budget, so a slow commit leaves the publish all of its own.
const (
	finalCommitTimeout  = time.Minute
	finalPublishTimeout = time.Minute
)

// finalRunning is commitAndPublish's answer to a person's call that
// stopped waiting while job, run's final commit and publish, still runs.
type finalRunning struct {
	run domain.RunID
	job *finalJob
}

func (f *finalRunning) Error() string {
	return fmt.Sprintf("scheduler: session %s: the final commit and publish are still running", f.run)
}

// finalDoneKey holds, for the kill or close endAfterFinal runs again, the
// finalResult of the final commit and publish it waited for.
type finalDoneKey struct{}

// endingNote is the timeline's note of a kill or close that answered
// before the final commit and publish ended, and finishes after them.
const endingNote = "Cloudfield is ending this session: its final commit and publish are still running, and the session ends once they do."

// finalJob is a run's final commit and publish under way; res is set
// before done closes.
type finalJob struct {
	done chan struct{}
	res  finalResult
}

type finalResult struct {
	committed, published  string
	commitErr, publishErr error
}

// commitAndPublish makes run's final commit with message and publishes its
// branch, off the caller's context, each on its budget, and keeps a
// failure of either as the run's row (recordFinal). A call while run's are
// under way waits for those. The caller waits until they are done, ctx
// ends or, for a call a person waits for (answering), it answers; the
// commit and publish go on either way, tracked by wg.
func (s *Scheduler) commitAndPublish(ctx context.Context, run domain.RunID, message string) (finalResult, error) {
	if res, ok := ctx.Value(finalDoneKey{}).(finalResult); ok {
		return res, nil
	}
	s.mu.Lock()
	job := s.finalJobs[run]
	if job == nil {
		job = &finalJob{done: make(chan struct{})}
		if s.finalJobs == nil {
			s.finalJobs = make(map[domain.RunID]*finalJob)
		}
		s.finalJobs[run] = job
		detached := context.WithoutCancel(ctx)
		s.wg.Go(func() {
			res := s.finalCommitPublish(detached, run, message)
			s.mu.Lock()
			delete(s.finalJobs, run)
			job.res = res
			s.mu.Unlock()
			close(job.done)
		})
	}
	s.mu.Unlock()
	var answer <-chan time.Time
	if at, ok := ctx.Value(answerKey{}).(time.Time); ok {
		timer := time.NewTimer(time.Until(at))
		defer timer.Stop()
		answer = timer.C
	}
	select {
	case <-job.done:
		return job.res, nil
	case <-ctx.Done():
		return finalResult{}, fmt.Errorf("scheduler: wait for the final commit and publish of session %s: %w", run, ctx.Err())
	case <-answer:
		return finalResult{}, &finalRunning{run: run, job: job}
	}
}

// endAfterFinal notes on the run's timeline that it is ending, and runs
// again, in the background, once running's final commit and publish end.
// again is the kill or close that answered running; it takes their result
// instead of committing again, and gets the time the steps after them have.
func (s *Scheduler) endAfterFinal(running *finalRunning, workspace domain.WorkspaceID, again func(context.Context) error) {
	s.publishTimeline(context.Background(), workspace, running.run, "", events.TimelineNote, endingNote)
	s.wg.Go(func() {
		<-running.job.done
		ctx, cancel := context.WithTimeout(context.WithValue(context.Background(), finalDoneKey{}, running.job.res), finalizeTimeout)
		defer cancel()
		if err := again(ctx); err != nil {
			slog.Warn("scheduler: end a session after its final commit and publish", "run", running.run, "error", err)
		}
	})
}

// finalCommitPublish makes run's final commit and publishes its branch,
// each on its budget, and records their outcome.
func (s *Scheduler) finalCommitPublish(ctx context.Context, run domain.RunID, message string) finalResult {
	var res finalResult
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
// refusal: once run has ended, or for its end. A commit that succeeded
// drops a failed one's row that the publish left. A checkout that is gone
// is not a failure.
func (s *Scheduler) recordFinal(ctx context.Context, run domain.RunID, res finalResult) {
	var failed *domain.PublishRefusal
	switch {
	case res.commitErr != nil && !errors.Is(res.commitErr, gitengine.ErrCheckoutNotFound):
		failed = &domain.PublishRefusal{Outcome: domain.PublishCommitFailed, Failure: boundedError(res.commitErr)}
	case res.commitErr == nil && res.publishErr != nil && !errors.Is(res.publishErr, gitengine.ErrCheckoutNotFound) &&
		len(gitengine.PublishRefusals(res.publishErr)) == 0:
		failed = &domain.PublishRefusal{Outcome: domain.PublishFailed, Head: res.committed, Failure: boundedError(res.publishErr)}
	}
	s.publishRefusedMu.Lock()
	defer s.publishRefusedMu.Unlock()
	r, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		slog.Warn("scheduler: record a failed final commit or publish", "run", run, "error", err)
		return
	}
	if failed != nil {
		failed.Run, failed.Key, failed.Workspace, failed.Branch = run, run, r.WorkspaceID, r.Branch
	}
	if !r.Status.Terminal() {
		if failed != nil {
			pending := slices.DeleteFunc(s.publishRefused[run], func(p domain.PublishRefusal) bool { return p.Key == run })
			s.publishRefused[run] = append(pending, *failed)
		}
		return
	}
	held, err := s.cfg.Store.ListPublishRefusals(ctx, run)
	if err != nil {
		slog.Warn("scheduler: read a session's refused publishes", "run", run, "error", err)
		return
	}
	i := slices.IndexFunc(held, func(h domain.PublishRefusal) bool { return h.Key == run })
	switch {
	case failed != nil:
		var was domain.PublishOutcome
		if i >= 0 {
			was = held[i].Outcome
		}
		s.setPublishRefusalLocked(ctx, r.WorkspaceID, run, was, *failed)
	case res.commitErr == nil && i >= 0 && held[i].Outcome.Failed():
		// recordPublish leaves a failed commit's row to this commit's outcome.
		refusals := gitengine.PublishRefusals(res.publishErr)
		if j := slices.IndexFunc(refusals, func(p domain.PublishRefusal) bool { return p.Key == run }); j >= 0 {
			s.setPublishRefusalLocked(ctx, r.WorkspaceID, run, held[i].Outcome, refusals[j])
		} else {
			s.dropPublishRefusalLocked(ctx, r.WorkspaceID, held[i], publishedNote)
		}
	}
}

// boundedError is err's text cut to domain.PublishErrorLimit bytes.
func boundedError(err error) string {
	msg := err.Error()
	if len(msg) <= domain.PublishErrorLimit {
		return msg
	}
	return strings.ToValidUTF8(msg[:domain.PublishErrorLimit], "")
}

// retryFailedCommit commits and publishes again the work of ended run,
// whose final commit failed, while its checkout is on the server; the row
// stays otherwise.
func (s *Scheduler) retryFailedCommit(ctx context.Context, r *domain.Run) {
	if !s.cfg.Git.HostCheckout(r.ID) {
		return
	}
	msg := "wip: "
	if r.Status == domain.RunCompleted || r.Status == domain.RunMerged {
		msg = completedCommitPrefix
	}
	if _, err := s.commitAndPublish(ctx, r.ID, msg+taskLine(r.Task)); err != nil {
		slog.Warn("scheduler: retry a failed final commit", "run", r.ID, "error", err)
	}
}
