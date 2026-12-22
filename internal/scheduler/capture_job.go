package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/3xDevOps/cloudfield/internal/contain"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// captureAnswerWait is how long a call waits for the capture boot it needs
// before it answers that the boot is still under way. The connector gives
// a call 40 seconds and the dashboard's gateway 60, and neither tells the
// server: a call cut off is only seen as cancelled, when no answer reaches
// the caller any more.
const captureAnswerWait = 20 * time.Second

// bootGate lets one boot of a VM for capture run on the server at a time,
// an urgent one, a person's end, ahead of every other that waits.
type bootGate struct {
	mu      sync.Mutex
	busy    bool
	urgent  int
	changed chan struct{}
}

func newBootGate() *bootGate { return &bootGate{changed: make(chan struct{})} }

// take waits for the gate until ctx ends.
func (g *bootGate) take(ctx context.Context, urgent bool) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if urgent {
		g.urgent++
		defer g.changeLocked(func() { g.urgent-- })
	}
	for g.busy || !urgent && g.urgent > 0 {
		changed := g.changed
		g.mu.Unlock()
		select {
		case <-changed:
			g.mu.Lock()
		case <-ctx.Done():
			g.mu.Lock()
			return ctx.Err()
		}
	}
	g.busy = true
	return nil
}

func (g *bootGate) give() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.changeLocked(func() { g.busy = false })
}

// changeLocked makes change and wakes every waiter. The caller holds g.mu.
func (g *bootGate) changeLocked(change func()) {
	change()
	close(g.changed)
	g.changed = make(chan struct{})
}

// captureJob is one boot of a stopped VM to commit its work. It runs on the
// server's context and holds its run (runHold) until it is done, so a
// caller that stops waiting leaves it to finish, and no other path acts on
// the run meanwhile.
type captureJob struct {
	done chan struct{}
	// answerBy is when its callers answer, whether or not it is done, and
	// bootBy when its boot gives up, zero for no limit.
	answerBy time.Time
	bootBy   time.Time
	// Guarded by Scheduler.mu: deadline is when the boot, or the commit
	// after it, gives up, zero while the boot has no limit; booted is set
	// once it booted, bootErr once its boot failed, and left once the path
	// that started it stopped waiting for it.
	booting  bool
	booted   bool
	bootErr  error
	left     bool
	deadline time.Time
	// Set before done closes: memory is set when it did not boot for want
	// of host memory, as reserveBoot measures it, and queued when it gave
	// up waiting for another session's capture boot.
	err    error
	memory bool
	queued bool
}

// outcome is the error of a capture that took job once it was done.
func (job *captureJob) outcome(cause error) error {
	switch {
	case job.memory:
		return fmt.Errorf("%w; Cloudfield boots the VM to commit it once the host has memory: %w", cause, job.err)
	case job.queued:
		return fmt.Errorf("%w; Cloudfield boots the VM to commit it once another session's capture boot ends: %w", cause, job.err)
	}
	return job.err
}

// bootToCapture boots run's stopped VM without its main command, makes the
// session's final commit, publishes its branch as a close does, stops the
// VM, and captures it. The caller's ctx holds run (holdRun), and the boot
// runs as a captureJob that holds it on, one on the server at a time; the
// caller waits for it until answerBy. A boot that fails backs off; one a
// shutdown cut short does not. A failed boot its starter stopped waiting
// for is the outcome of the next capture of the run (takeFailedCapture).
func (s *Scheduler) bootToCapture(ctx context.Context, booter runtime.CaptureRuntime, r *domain.Run, cid runtime.ID, cause error, capture func(context.Context) (protocol.EvidencePacket, error)) (protocol.EvidencePacket, error) {
	s.mu.Lock()
	tok := heldToken(ctx, r.ID)
	if tok == nil || tok.released {
		s.mu.Unlock()
		return protocol.EvidencePacket{}, fmt.Errorf("%w; scheduler: boot session %s to commit its work without holding it", cause, r.ID)
	}
	if pending := s.captureBootPendingLocked(r, cause); pending != nil {
		s.mu.Unlock()
		return protocol.EvidencePacket{}, pending
	}
	if err := s.superCtx.Err(); err != nil {
		s.mu.Unlock()
		return protocol.EvidencePacket{}, fmt.Errorf("%w; the server is stopping: %w", cause, err)
	}
	job := s.startCaptureJobLocked(tok.hold, booter, r, cid)
	s.mu.Unlock()
	if err := s.waitCaptureJob(ctx, job, cause); err != nil {
		return protocol.EvidencePacket{}, err
	}
	if err := job.outcome(cause); err != nil {
		return protocol.EvidencePacket{}, err
	}
	return capture(ctx)
}

// waitCaptureJob waits for job until it is done, the caller's answerBy
// passes or ctx ends. Past answerBy it is the error that says what job
// does; nil once job is done.
func (s *Scheduler) waitCaptureJob(ctx context.Context, job *captureJob, cause error) error {
	answer := time.NewTimer(time.Until(answerBy(ctx, job)))
	defer answer.Stop()
	var ended error
	select {
	case <-job.done:
		return nil
	case <-ctx.Done():
		ended = ctx.Err()
	case <-answer.C:
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	err := s.captureJobWaitLocked(job, cause)
	if err == nil {
		return nil
	}
	job.left = true
	if ended != nil {
		return fmt.Errorf("%w; waiting for the boot that commits it: %w", cause, ended)
	}
	return err
}

// takeFailedCapture is the outcome of run's last capture job when it
// failed after its starter stopped waiting, which it takes. Caller holds
// run.
func (s *Scheduler) takeFailedCapture(run domain.RunID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	err := s.captureFailed[run]
	delete(s.captureFailed, run)
	return err
}

// startCaptureJobLocked starts run's capture boot, which takes a reference
// to h, run's hold. Caller holds s.mu, with s.superCtx not ended.
func (s *Scheduler) startCaptureJobLocked(h *runHold, booter runtime.CaptureRuntime, r *domain.Run, cid runtime.ID) *captureJob {
	job := &captureJob{done: make(chan struct{}), answerBy: time.Now().Add(s.cfg.captureAnswer)}
	if limit := s.cfg.CaptureBootLimit; limit > 0 {
		job.bootBy, job.deadline = time.Now().Add(limit), s.cfg.Now().Add(limit)
	}
	h.refs++
	h.job = job
	close(h.changed)
	h.changed = make(chan struct{})
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.endCaptureJob(h, job, r, contain.Call("commit a stopped session's work", string(r.ID), func() error {
			return s.runCaptureJob(job, booter, r, cid)
		}))
	}()
	return job
}

// runCaptureJob's boot, from its wait for another capture boot to its
// helper's answer, ends at CaptureBootLimit, the collect, commit and
// publication after it each at their own budget, and the stop after them at
// terminalCleanupTimeout.
func (s *Scheduler) runCaptureJob(job *captureJob, booter runtime.CaptureRuntime, r *domain.Run, cid runtime.ID) error {
	ctx := s.superCtx
	bootCtx, cancel := ctx, context.CancelFunc(func() {})
	if !job.bootBy.IsZero() {
		bootCtx, cancel = context.WithDeadline(ctx, job.bootBy)
	}
	defer cancel()
	if err := s.captureBootGate.take(bootCtx, false); err != nil {
		if ctx.Err() == nil {
			job.queued = true
		}
		return fmt.Errorf("scheduler: wait for another capture boot: %w", err)
	}
	defer s.captureBootGate.give()
	s.setCaptureBooting(job)
	defer s.setCaptureBooting(nil)
	release, err := s.reserveBoot(bootCtx, r.ID, cid)
	if err != nil {
		job.memory = ctx.Err() == nil
		return err
	}
	defer release()
	defer s.needGuest(cid)()
	msg := "wip: "
	if r.Status == domain.RunCompleted || r.Status == domain.RunMerged {
		msg = completedCommitPrefix
	}
	// The VM is removed with the session; one left running only waits for
	// that.
	defer func() {
		stopCtx, stopCancel := context.WithTimeout(context.WithoutCancel(ctx), terminalCleanupTimeout)
		defer stopCancel()
		if stopErr := s.cfg.Runtime.Stop(stopCtx, cid, s.cfg.StopGrace); stopErr != nil && !errors.Is(stopErr, runtime.ErrNotFound) {
			slog.Warn("scheduler: stop the VM booted to commit its work", "run", r.ID, "error", stopErr)
		}
		booter.EndCapture(cid)
	}()
	s.mu.Lock()
	job.booting = true
	s.mu.Unlock()
	bootErr := booter.BootForCapture(bootCtx, cid)
	cancel()
	if bootErr != nil {
		bootErr = fmt.Errorf("scheduler: "+domain.CaptureBootFailed+"%w", bootErr)
	}
	// A guest can stop answering after its boot; the collect of its working
	// copies, the commit and the publication get what a finishing session's
	// do.
	s.mu.Lock()
	job.booting, job.booted, job.bootErr, job.deadline = false, bootErr == nil, bootErr, s.cfg.Now().Add(copyCollectTimeout+finalCommitTimeout+finalPublishTimeout)
	s.mu.Unlock()
	if bootErr != nil {
		if ctx.Err() != nil {
			return bootErr
		}
		return &captureBootFailure{bootErr}
	}
	res := s.finalCommitPublish(runtime.ForCapture(ctx), r.ID, msg+taskLine(r.Task))
	if res.commitErr != nil {
		return fmt.Errorf("scheduler: commit the stopped VM's work: %w", res.commitErr)
	}
	if res.publishErr != nil {
		return fmt.Errorf("scheduler: publish the stopped VM's work: %w", res.publishErr)
	}
	return nil
}

func (s *Scheduler) setCaptureBooting(job *captureJob) {
	s.mu.Lock()
	s.captureBooting = job
	s.mu.Unlock()
}

// endCaptureJob records job's outcome err, then lets go of h, run's hold:
// no path acts on the run before the outcome is recorded. A boot that was
// tried and failed backs off and becomes the cleanup error of a session
// whose capture is pending; one whose starter stopped waiting stays for
// the next capture of the run to take. One that made the commit leaves no
// boot error standing.
func (s *Scheduler) endCaptureJob(h *runHold, job *captureJob, r *domain.Run, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	job.err = err
	switch {
	case err == nil:
		delete(s.captureBoots, r.ID)
		s.recordCaptureCauseLocked(r.ID, func(was string) string {
			if strings.HasPrefix(was, domain.WorkNotCapturedPrefix) {
				return cleanupEvidenceError
			}
			return was
		})
	case job.memory || job.queued || s.superCtx.Err() != nil:
	default:
		slog.Warn("scheduler: the boot to commit a stopped VM's work failed", "run", r.ID, "error", err)
		if s.captureBoots == nil {
			s.captureBoots = make(map[domain.RunID]cleanupRetry)
		}
		s.captureBoots[r.ID] = s.captureBoots[r.ID].failed(finishedAt(r), s.cfg.Now())
		if job.left {
			if s.captureFailed == nil {
				s.captureFailed = make(map[domain.RunID]error)
			}
			s.captureFailed[r.ID] = err
		}
		s.recordCaptureCauseLocked(r.ID, func(was string) string { return captureCause(err, was) })
	}
	h.job = nil
	s.letGoLocked(r.ID, h)
	close(job.done)
}

// recordCaptureCauseLocked sets the cleanup error of run's pending capture
// to cause of the one it has, on its owner or, with none, on its sidecar.
// Caller holds s.mu.
func (s *Scheduler) recordCaptureCauseLocked(run domain.RunID, cause func(was string) string) {
	if entry := s.runs[run]; entry != nil {
		if !entry.evidencePending {
			return
		}
		next := entry.evidenceCause(cause(entry.cleanupError))
		if next == entry.cleanupError {
			return
		}
		entry.cleanupError = next
		if err := s.writeSidecar(entry.sidecar()); err != nil {
			slog.Warn("scheduler: persist the capture boot's outcome", "run", run, "error", err)
		}
		return
	}
	sc, err := s.readSidecar(run)
	if err != nil || sc.RunID != string(run) || !sc.EvidencePending {
		return
	}
	next := publicCleanupError(cause(sc.CleanupError))
	if next == sc.CleanupError {
		return
	}
	sc.CleanupError = next
	if err := s.writeSidecar(sc); err != nil {
		slog.Warn("scheduler: persist the capture boot's outcome", "run", run, "error", err)
	}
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
	case job.bootErr != nil:
		failed, _, _ := strings.Cut(job.bootErr.Error(), "\n")
		wait.running = "the boot failed: " + failed + "; Cloudfield is stopping the VM"
	case job.booted:
		wait.running = "Cloudfield booted the VM and is committing its work, and gives up by " + job.deadline.Format(time.RFC3339)
	case job.booting && !job.deadline.IsZero():
		wait.running = "Cloudfield is booting the VM to commit its work, and gives up by " + job.deadline.Format(time.RFC3339)
	case job.booting:
		wait.running = "Cloudfield is booting the VM to commit its work"
	case s.captureBooting != nil && s.captureBooting != job && !s.captureBooting.deadline.IsZero():
		wait.at = s.captureBooting.deadline
		wait.running = "Cloudfield boots the VM to commit its work after another session's capture boot, which gives up by " + wait.at.Format(time.RFC3339)
	case !job.deadline.IsZero():
		wait.running = "Cloudfield is about to boot the VM to commit its work, and gives up by " + job.deadline.Format(time.RFC3339)
	default:
		wait.running = "Cloudfield is about to boot the VM to commit its work"
	}
	return wait
}
