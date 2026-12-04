package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// captureAnswerWait is how long a call waits for the capture boot, or the
// wake of a sleeping VM, it needs before it answers that the boot or wake
// is still under way. The connector gives a call 40 seconds and the
// dashboard's gateway 60, and neither tells the server: a call cut off is
// only seen as cancelled, when no answer reaches the caller any more.
const captureAnswerWait = 20 * time.Second

// captureJob is one boot of a stopped VM to commit its work. It runs on the
// server's context, so a caller that stops waiting leaves it to finish, and
// each caller for the run while it runs waits for the same job.
type captureJob struct {
	done chan struct{}
	// answerBy is when its callers answer, whether or not it is done.
	answerBy time.Time
	// Guarded by Scheduler.mu: deadline is when the boot, or the commit
	// after it, gives up, zero while neither runs or the boot has no limit;
	// booted is set once it booted.
	booting  bool
	booted   bool
	deadline time.Time
	// Set before done closes: memory is set when it did not boot for want
	// of host memory, as reserveBoot measures it.
	err    error
	memory bool
}

// outcome is the error of a capture that took job once it was done.
func (job *captureJob) outcome(cause error) error {
	if job.memory {
		return fmt.Errorf("%w; Cloudfield boots the VM to commit it once the host has memory: %w", cause, job.err)
	}
	return job.err
}

// bootToCapture boots run's stopped VM without its main command, makes the
// session's final commit, publishes its branch as a close does, stops the
// VM, and captures it. The boot runs as a captureJob, one per run at a time
// and one on the server at a time; the caller waits for it until its
// answerBy. A boot that fails backs off; one a shutdown cut short does not.
// A failed boot no caller waited for is the outcome of the next capture of
// the run (captureJobPending).
func (s *Scheduler) bootToCapture(ctx context.Context, booter runtime.CaptureRuntime, r *domain.Run, cid runtime.ID, cause error, capture func(context.Context) (protocol.EvidencePacket, error)) (protocol.EvidencePacket, error) {
	s.mu.Lock()
	job := s.captureJobs[r.ID]
	if job == nil {
		if pending := s.captureBootPendingLocked(r, cause); pending != nil {
			s.mu.Unlock()
			return protocol.EvidencePacket{}, pending
		}
		if err := s.superCtx.Err(); err != nil {
			s.mu.Unlock()
			return protocol.EvidencePacket{}, fmt.Errorf("%w; the server is stopping: %w", cause, err)
		}
		job = s.startCaptureJobLocked(booter, r, cid)
	}
	s.mu.Unlock()
	if err := s.waitCaptureJob(ctx, job, cause); err != nil {
		return protocol.EvidencePacket{}, err
	}
	s.mu.Lock()
	if s.captureJobs[r.ID] == job {
		delete(s.captureJobs, r.ID)
	}
	s.mu.Unlock()
	if err := job.outcome(cause); err != nil {
		return protocol.EvidencePacket{}, err
	}
	return capture(ctx)
}

// waitCaptureJob waits for job until it is done, its answerBy passes or ctx
// ends. Past answerBy it is the error that says what job does; nil once job
// is done.
func (s *Scheduler) waitCaptureJob(ctx context.Context, job *captureJob, cause error) error {
	answer := time.NewTimer(time.Until(job.answerBy))
	defer answer.Stop()
	select {
	case <-job.done:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("%w; waiting for the boot that commits it: %w", cause, ctx.Err())
	case <-answer.C:
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.captureJobWaitLocked(job, cause)
}

// awaitCaptureJob waits for run's capture job, if one runs, as
// waitCaptureJob does. Every path that would read run's guest git, or
// remove its VM, checkout, sidecar or history, calls it first: none touches
// the run while its job does.
func (s *Scheduler) awaitCaptureJob(ctx context.Context, run domain.RunID) error {
	s.mu.Lock()
	job := s.captureJobs[run]
	s.mu.Unlock()
	if job == nil {
		return nil
	}
	return s.waitCaptureJob(ctx, job, fmt.Errorf("scheduler: session %s: %w", run, guest.ErrVMNotRunning))
}

// captureJobPending is the error a capture of run gives before it reads
// anything: that of awaitCaptureJob, then the outcome of a capture job
// that failed with no caller waiting, which it takes, then that of a boot
// backing off.
func (s *Scheduler) captureJobPending(ctx context.Context, r *domain.Run, cause error) error {
	s.mu.Lock()
	job := s.captureJobs[r.ID]
	s.mu.Unlock()
	if job != nil {
		if err := s.waitCaptureJob(ctx, job, cause); err != nil {
			return err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if job := s.captureJobs[r.ID]; job != nil {
		delete(s.captureJobs, r.ID)
		return job.outcome(cause)
	}
	return s.captureBootPendingLocked(r, cause)
}

// startCaptureJobLocked starts run's capture boot. Caller holds s.mu, with
// s.superCtx not ended.
func (s *Scheduler) startCaptureJobLocked(booter runtime.CaptureRuntime, r *domain.Run, cid runtime.ID) *captureJob {
	job := &captureJob{done: make(chan struct{}), answerBy: time.Now().Add(s.cfg.captureAnswer)}
	if s.captureJobs == nil {
		s.captureJobs = make(map[domain.RunID]*captureJob)
	}
	s.captureJobs[r.ID] = job
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.endCaptureJob(job, r, s.runCaptureJob(job, booter, r, cid))
	}()
	return job
}

func (s *Scheduler) runCaptureJob(job *captureJob, booter runtime.CaptureRuntime, r *domain.Run, cid runtime.ID) error {
	ctx := s.superCtx
	select {
	case s.captureBootGate <- struct{}{}:
	case <-ctx.Done():
		return fmt.Errorf("scheduler: wait for another capture boot: %w", ctx.Err())
	}
	defer func() { <-s.captureBootGate }()
	s.setCaptureBooting(job)
	defer s.setCaptureBooting(nil)
	release, err := s.reserveBoot(ctx, r.ID, cid)
	if err != nil {
		job.memory = true
		return err
	}
	defer release()
	msg := "wip: "
	if r.Status == domain.RunCompleted || r.Status == domain.RunMerged {
		msg = "aether: "
	}
	// The VM is removed with the session; one left running only waits for
	// that.
	defer func() {
		stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), terminalCleanupTimeout)
		defer cancel()
		if stopErr := s.cfg.Runtime.Stop(stopCtx, cid, s.cfg.StopGrace); stopErr != nil && !errors.Is(stopErr, runtime.ErrNotFound) {
			slog.Warn("scheduler: stop the VM booted to commit its work", "run", r.ID, "error", stopErr)
		}
	}()
	bootCtx, cancel := ctx, context.CancelFunc(func() {})
	s.mu.Lock()
	if limit := s.cfg.CaptureBootLimit; limit > 0 {
		bootCtx, cancel = context.WithTimeout(ctx, limit)
		job.deadline = s.cfg.Now().Add(limit)
	}
	job.booting = true
	s.mu.Unlock()
	bootErr := booter.BootForCapture(bootCtx, cid)
	cancel()
	// A guest can stop answering after its boot; the commit and publication
	// get what a finishing session's do.
	commitCtx, cancel := context.WithTimeout(ctx, finalizeTimeout)
	defer cancel()
	s.mu.Lock()
	job.booting, job.booted, job.deadline = false, bootErr == nil, s.cfg.Now().Add(finalizeTimeout)
	s.mu.Unlock()
	if bootErr != nil {
		bootErr = fmt.Errorf("scheduler: boot the stopped VM to commit its work: %w", bootErr)
		if ctx.Err() != nil {
			return bootErr
		}
		return &captureBootFailure{bootErr}
	}
	if _, commitErr := s.commitAll(commitCtx, r.ID, msg+taskLine(r.Task)); commitErr != nil {
		return fmt.Errorf("scheduler: commit the stopped VM's work: %w", commitErr)
	}
	if _, publishErr := s.cfg.Git.PublishRunBranch(commitCtx, r.ID); publishErr != nil {
		return fmt.Errorf("scheduler: publish the stopped VM's work: %w", publishErr)
	}
	return nil
}

func (s *Scheduler) setCaptureBooting(job *captureJob) {
	s.mu.Lock()
	s.captureBooting = job
	s.mu.Unlock()
}

// endCaptureJob records job's outcome err. A boot that was tried and failed
// backs off, becomes the cleanup error of a session whose capture is
// pending, and stays for the next capture of the run to take.
func (s *Scheduler) endCaptureJob(job *captureJob, r *domain.Run, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	job.err = err
	switch {
	case err == nil:
		delete(s.captureBoots, r.ID)
		delete(s.captureJobs, r.ID)
	case job.memory || s.superCtx.Err() != nil:
		delete(s.captureJobs, r.ID)
	default:
		slog.Warn("scheduler: the boot to commit a stopped VM's work failed", "run", r.ID, "error", err)
		if s.captureBoots == nil {
			s.captureBoots = make(map[domain.RunID]cleanupRetry)
		}
		s.captureBoots[r.ID] = s.captureBoots[r.ID].failed(finishedAt(r), s.cfg.Now())
		if entry := s.runs[r.ID]; entry != nil && entry.evidencePending {
			entry.cleanupError = entry.evidenceCause(captureCause(err, entry.cleanupError))
			if werr := s.writeSidecar(entry.sidecar()); werr != nil {
				slog.Warn("scheduler: persist the capture boot's error", "run", r.ID, "error", werr)
			}
			s.publishRetentionLocked(r.ID)
		}
	}
	close(job.done)
}

// captureJobWaitLocked is the error of a capture that waits for job, nil
// once job is done. Caller holds s.mu.
func (s *Scheduler) captureJobWaitLocked(job *captureJob, cause error) error {
	select {
	case <-job.done:
		return nil
	default:
	}
	wait := &captureBootWait{cause: cause, at: job.deadline}
	switch {
	case job.booted:
		wait.running = "Cloudfield booted the VM and is committing its work, and gives up by " + job.deadline.Format(time.RFC3339)
	case job.booting && !job.deadline.IsZero():
		wait.running = "Cloudfield is booting the VM to commit its work, and gives up by " + job.deadline.Format(time.RFC3339)
	case job.booting:
		wait.running = "Cloudfield is booting the VM to commit its work"
	case s.captureBooting != nil && s.captureBooting != job && !s.captureBooting.deadline.IsZero():
		wait.at = s.captureBooting.deadline
		wait.running = "Cloudfield boots the VM to commit its work after another session's capture boot, which gives up by " + wait.at.Format(time.RFC3339)
	default:
		wait.running = "Cloudfield is about to boot the VM to commit its work"
	}
	return wait
}

// dropFailedCaptureLocked forgets run's failed capture boot that no caller
// waited for. Caller holds s.mu.
func (s *Scheduler) dropFailedCaptureLocked(run domain.RunID) {
	job := s.captureJobs[run]
	if job == nil {
		return
	}
	select {
	case <-job.done:
		delete(s.captureJobs, run)
	default:
	}
}
