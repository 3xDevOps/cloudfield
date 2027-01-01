package scheduler

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/ptyhost"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// endKindEnding is the kind of an end that ends the session.
const endKindEnding = "ending"

// endIntent is an end under way, recorded before the agent stops so the end
// finishes whatever its caller does, and after a restart. Kind is
// endKindEnding, or endKindReleasing for a release, which writes no status
// and leaves the session open: its Actor is the person who asked for it,
// Reason why the host sweep marked it due, and StartAfter is set once a
// person asked for a new sandbox while it ran, and LastUsed is the
// session's last use when it began, which its note names. Step is the
// protocol.SandboxStep it has reached, and Published the commit its publish
// made. Prefix starts its commit message. Accept is Mark complete's
// acceptance, written with the status. BootTries counts the boots for its
// commit that host memory refused, BootError is the last refusal's or
// failed boot's error. Unsaved counts the tries in which the guest refused
// to save the work of UnsavedOf, a subsession beside the session or the
// session itself where it is one. Failures counts other failed attempts,
// SlowSaves counts only timeouts while the machine answered. RemoveError
// holds the latest error and RetryAt sets the next try. Left marks the end
// of a sandbox an earlier server kept for a session that had ended.
type endIntent struct {
	Kind        string           `json:"kind"`
	Outcome     domain.RunStatus `json:"outcome"`
	Reason      string           `json:"reason,omitempty"`
	Actor       domain.MemberID  `json:"actor,omitempty"`
	Cause       finishCause      `json:"cause,omitempty"`
	Note        string           `json:"note,omitempty"`
	Accept      bool             `json:"accept,omitempty"`
	Prefix      string           `json:"prefix"`
	Step        string           `json:"step,omitempty"`
	Published   string           `json:"published,omitempty"`
	BootTries   int              `json:"boot_tries,omitempty"`
	BootError   string           `json:"boot_error,omitempty"`
	Unsaved     int              `json:"unsaved,omitempty"`
	UnsavedOf   domain.RunID     `json:"unsaved_of,omitempty"`
	Failures    int              `json:"failures,omitempty"`
	SlowSaves   int              `json:"slow_saves,omitempty"`
	RemoveError string           `json:"remove_error,omitempty"`
	RetryAt     time.Time        `json:"retry_at,omitzero"`
	Left        bool             `json:"left,omitempty"`
	StartAfter  bool             `json:"start_after,omitempty"`
	LastUsed    time.Time        `json:"last_used,omitzero"`
	// KeepPlace ends a subsession beside its session without ending its
	// helper: the place and the tree stay for that session's end.
	KeepPlace bool `json:"keep_place,omitempty"`
	// Timed marks a timed release (timed_release.go).
	Timed *timedIntent `json:"timed,omitempty"`
	// WorkerStopping records the last reversible check before the worker
	// powers down the frozen guest. Removal still needs verified receipts.
	WorkerStopping bool          `json:"worker_stopping,omitempty"`
	WorkerEnd      *workerEnd    `json:"worker_end,omitempty"`
	WorkerGit      *workerGitEnd `json:"worker_git,omitempty"`
	Park           *parkRequest  `json:"park,omitempty"`
	// Captured marks a timed release made from captured work
	// (captured_release.go).
	Captured *capturedRelease `json:"captured,omitempty"`
}

// The state manifest names a completed local capture. The matching tree
// and carry are candidates in the controller database, never permission
// to delete the source.
type workerGitEnd struct {
	timedWorker
	State     artifact.Digest `json:"state,omitzero"`
	Selection artifact.Digest `json:"selection,omitzero"`
	Staged    bool            `json:"staged,omitempty"`
	Exited    bool            `json:"exited,omitempty"`
}

func (end *endIntent) gitStaged() bool {
	return end.WorkerGit != nil && end.WorkerGit.Staged
}

// errEnding answers a call that would start, wake or change a sandbox, or
// end a session, while an end saves the session's work and removes its
// sandbox.
var errEnding = fmt.Errorf("%w: the session is ending: Cloudfield is saving its work and removing its sandbox", ErrInvalidTransition)

// errRecordGone sends a caller whose record went before its end was
// recorded back to look the session up again.
var errRecordGone = errors.New("scheduler: the session's record is gone")

const (
	leftNote        = "Cloudfield removed the sandbox this ended session kept: it no longer keeps the sandbox of a session that has ended. "
	leftSavedNote   = "The session's work is on branch %s. Files git ignores went with the sandbox. Resume starts a new sandbox."
	leftKeptNote    = "It keeps the session's checkout, which holds work branch %s lacks. Resume starts a new sandbox with that checkout."
	noBootNote      = "Cloudfield could not boot this session's VM before removing it, so it keeps the session's checkout: %s. Resume starts a new sandbox with that checkout, and Discard deletes it."
	machineOffNote  = "%s had switched this session's VM off, so its uncommitted files were not committed; they are kept, and Resume brings them back."
	endEvidenceNote = "The record of this session's final state could not be saved: "
)

// endingLocked reports an end of e's session under way or waiting to go on.
// The caller holds Scheduler.mu.
func (e *supervised) endingLocked() bool { return e.end != nil }

// commitPrefix starts the commit message of an end with outcome.
func commitPrefix(outcome domain.RunStatus) string {
	if outcome == domain.RunCompleted || outcome == domain.RunMerged {
		return completedCommitPrefix
	}
	return "wip: "
}

// startEnd records intent on entry's record, durably, unless check, asked
// under Scheduler.mu, refuses, and starts the job. A session already ending
// is answered errEnding. An end asked for during a release is written onto
// the release, whose job ends the session from the step it reached; one
// asked for once the release removed the sandbox, while its job finishes,
// is started by that job as it stops.
func (s *Scheduler) startEnd(entry *supervised, intent endIntent, check func() error) (<-chan struct{}, error) {
	intent.Kind, intent.Step = endKindEnding, protocol.SandboxStepSave
	s.mu.Lock()
	recorded := entry.end
	releasing := recorded != nil && recorded.Kind == endKindReleasing
	switch {
	case s.runs[entry.runID] != entry:
		s.mu.Unlock()
		return nil, errRecordGone
	case releasing && recorded.Timed != nil && recorded.Timed.Worker != nil:
		s.mu.Unlock()
		return nil, errReleasing
	case !releasing && (recorded != nil || entry.finalizing):
		s.mu.Unlock()
		return nil, errEnding
	case s.superCtx.Err() != nil:
		s.mu.Unlock()
		return nil, fmt.Errorf("end session %s: the server is stopping: %w", entry.runID, s.superCtx.Err())
	}
	if check != nil {
		if err := check(); err != nil {
			s.mu.Unlock()
			return nil, err
		}
	}
	if releasing {
		next := *recorded
		next.Timed = nil
		next.Kind, next.Outcome, next.Reason, next.Actor, next.Cause = endKindEnding, intent.Outcome, intent.Reason, intent.Actor, intent.Cause
		next.Note, next.Accept, next.Prefix, next.StartAfter = intent.Note, intent.Accept, intent.Prefix, false
		intent = next
	}
	s.markWorkerGitLocked(entry, &intent)
	entry.end, entry.finalizing = &intent, true
	err := s.writeSidecar(entry.sidecar())
	if err == nil {
		err = fsyncDir(s.cfg.StateDir)
	}
	if err != nil {
		entry.end, entry.finalizing = recorded, releasing
		s.mu.Unlock()
		return nil, fmt.Errorf("scheduler: record the end of session %s: %w", entry.runID, err)
	}
	if releasing || entry.endDone != nil {
		done := s.goEndLocked(entry)
		s.mu.Unlock()
		s.publishSleep(entry)
		return done, nil
	}
	done := s.claimEndLocked(entry)
	s.wg.Add(1)
	s.mu.Unlock()
	s.publishSleep(entry)
	go func() {
		defer s.wg.Done()
		s.endJob(entry, done)
	}()
	return done, nil
}

// waitEnd waits for an end job until done, the answer time ctx carries or
// the end of ctx.
func (s *Scheduler) waitEnd(ctx context.Context, done <-chan struct{}) {
	at, _ := ctx.Value(answerKey{}).(time.Time)
	answer := time.NewTimer(time.Until(at))
	defer answer.Stop()
	select {
	case <-done:
	case <-answer.C:
	case <-ctx.Done():
	}
}

// claimEndLocked marks entry's end job running, and returns what closes as
// it stops; nil while one runs or no end is recorded. The caller holds
// Scheduler.mu.
func (s *Scheduler) claimEndLocked(entry *supervised) chan struct{} {
	if s.runs[entry.runID] != entry || entry.end == nil || entry.endDone != nil {
		return nil
	}
	entry.endDone = make(chan struct{})
	return entry.endDone
}

// runEnd runs entry's recorded end unless its job runs already, and returns
// once the job stops: done, or waiting to go on.
func (s *Scheduler) runEnd(entry *supervised) {
	s.mu.Lock()
	done := s.claimEndLocked(entry)
	s.mu.Unlock()
	if done != nil {
		s.endJob(entry, done)
	}
}

// The sandbox status and delete response are shared. Only the owner
// sees why a checkout needed parking.
func (end *endIntent) waitReason() string {
	reason := cmp.Or(end.RemoveError, end.BootError)
	if end.Park != nil && reason != "" {
		return "the server could not finish removing the sandbox"
	}
	return reason
}

// endWaitsLocked answers a delete of entry's session while its end waits
// to go on, after a failed step or a boot host memory refused; nil while
// its job runs or no end is recorded. The caller holds Scheduler.mu.
func (s *Scheduler) endWaitsLocked(entry *supervised) error {
	if s.runs[entry.runID] != entry || entry.end == nil || entry.endDone != nil {
		return nil
	}
	end := entry.end
	return fmt.Errorf("%w; it tries again from %s: %s; delete session %s again once its end is done",
		errEnding, end.RetryAt.UTC().Format(time.RFC3339), end.waitReason(), entry.runID)
}

// updateEnd changes entry's recorded end and publishes the sandbox state.
func (s *Scheduler) updateEnd(entry *supervised, change func(*endIntent)) {
	s.mu.Lock()
	s.updateEndLocked(entry, change)
	s.mu.Unlock()
	s.publishSleep(entry)
}

func (s *Scheduler) updateEndLocked(entry *supervised, change func(*endIntent)) {
	if s.runs[entry.runID] == entry && entry.end != nil {
		next := *entry.end
		change(&next)
		entry.end = &next
		if err := s.writeSidecar(entry.sidecar()); err != nil {
			slog.Warn("scheduler: record how far the end got", "run", entry.runID, "error", err)
		}
	}
}

// persistEnd is updateEnd for a change that must be on disk before the
// end goes on.
func (s *Scheduler) persistEnd(entry *supervised, change func(*endIntent)) error {
	s.mu.Lock()
	err := s.persistEndLocked(entry, change)
	s.mu.Unlock()
	s.publishSleep(entry)
	return err
}

func (s *Scheduler) persistEndLocked(entry *supervised, change func(*endIntent)) error {
	if s.runs[entry.runID] != entry || entry.end == nil {
		return errors.New("scheduler: the end is no longer recorded")
	}
	next := *entry.end
	change(&next)
	sc := entry.sidecar()
	sc.Ending = &next
	if err := s.writeSidecar(sc); err != nil {
		return err
	}
	if err := fsyncDir(s.cfg.StateDir); err != nil {
		return err
	}
	entry.end = &next
	return nil
}

// endJob ends entry's session under its lifecycle lock, held for the whole
// length: it stops the agent, saves the work, writes the status, removes
// the sandbox and asks rule 5 for the checkout, then removes the record. A
// removal it cannot confirm leaves the record ending, for the job to run
// again; every step is safe to repeat.
func (s *Scheduler) endJob(entry *supervised, done chan struct{}) {
	if s.endLeft(entry, done) {
		return
	}
	entry.lifecycleMu.Lock()
	s.runJob(entry, done)
}

// runJob is endJob for a caller that holds entry's lifecycle lock, which
// runJob lets go of. A release keeps the messages held for the session and
// its record, which says the session has no sandbox, unless an end was
// written onto it; an end recorded once it left the session with no
// sandbox runs as the job stops.
func (s *Scheduler) runJob(entry *supervised, done chan struct{}) {
	began := time.Now()
	var released, startAfter bool
	defer func() {
		s.mu.Lock()
		entry.endDone = nil
		waits := s.runs[entry.runID] == entry && entry.end != nil
		s.mu.Unlock()
		// The sandbox reads as waiting, with why, only once the job stopped.
		if waits {
			s.publishSleep(entry)
		}
		close(done)
		switch {
		case released && waits:
			s.runEnd(entry)
		case startAfter:
			s.startAfterRelease(entry)
		case !waits && s.moves != nil:
			// One that ended as its first build after a removed machine ran.
			s.finishMoves(map[domain.RunID]string{entry.runID: store.TransferPublishing})
		}
	}()
	defer entry.lifecycleMu.Unlock()
	ctx := runtime.ForCapture(context.WithoutCancel(s.superCtx))
	ctx, release, ok := s.holdForEnd(ctx, entry.runID)
	if !ok {
		return
	}
	defer release()
	s.mu.Lock()
	if s.runs[entry.runID] != entry || entry.end == nil {
		s.mu.Unlock()
		return
	}
	intent := *entry.end
	if intent.Timed == nil {
		s.timedOffLocked(entry)
	}
	releasing := intent.Kind == endKindReleasing
	cid, asleep := entry.containerID, !entry.asleepSince.IsZero()
	frozen := entry.paused || entry.exitObserved
	exited, code, interactive := entry.exitObserved, entry.exitCode, entry.launchMode.Interactive()
	spare, gone, conns, enhanced := entry.spare != nil, entry.gone, entry.conns, entry.acp
	// A helper has no sandbox to freeze or look for: its session's VM is
	// not its own.
	helper := entry.helper != nil
	gone = gone || helper
	// The guest of a VM that does not run answers nothing: the helpers
	// beside its session are ended once the save has booted it.
	down := asleep || entry.exitObserved
	paused := entry.paused
	shares := entry.sharesVMLocked()
	// A hold that is live now: the disk guard's or an operator's.
	held := entry.diskHeld || s.heldLocked(entry.runID) != nil
	s.mu.Unlock()
	if heldGit, wake := s.holdWorkerGit(ctx, entry, &intent); heldGit {
		startAfter = wake
		return
	}
	if releasing && intent.Timed != nil && intent.Timed.Worker != nil {
		released, startAfter = s.runTimedWorker(ctx, entry, &intent, releaseResult{began: began, conns: conns})
		return
	}
	if shares && !down && (!paused || !held) && cid != "" && intent.Failures+intent.Unsaved > 0 {
		// A VM that stopped while this end waited for its next try left
		// no exit on record: the run was the end's by then. A stop the
		// runtime confirms sends the end through the boot, as the end of
		// any session whose VM stopped. A paused VM is asked too, as the
		// resume of one that stopped fails for ever.
		probe, cancel := context.WithTimeout(ctx, s.cfg.ExitProbeTimeout)
		st, err := s.cfg.Runtime.Wait(probe, cid)
		cancel()
		if err == nil {
			s.recordExitObserved(entry, st.Code)
			down, frozen = true, true
		}
	}
	if !helper && !spare && !down && !s.endHelpersBeside(ctx, entry, &intent, cid, paused, held) {
		return
	}
	if cid == "" && !gone {
		// A record from before its sandbox's ID was known names it by key.
		found, err := s.cfg.Runtime.FindByCreationKey(ctx, string(entry.runID))
		switch {
		case err == nil:
			cid = found
			s.mu.Lock()
			entry.containerID = found
			s.mu.Unlock()
		case !errors.Is(err, runtime.ErrNotFound):
			s.retryEnd(entry, fmt.Errorf("find the sandbox: %w", err))
			return
		}
	}

	var withdrew string
	if releasing {
		withdrew = s.withdrawRequests(ctx, entry)
	}
	wasFinal := s.stopForEnd(ctx, entry, cid, asleep || frozen, spare)
	if !helper && !spare && !down {
		s.liftDiskBudget(ctx, entry, cid)
	}
	if exited && !helper && !spare && !releasing && intent.Step == protocol.SandboxStepSave &&
		(intent.Reason == exitedCompletedReason || strings.HasPrefix(intent.Reason, exitedFailedReasonPrefix)) &&
		(interactive || code > 128 || code < 0) {
		if why := s.sandboxExit(ctx, entry, code); why != "" {
			if _, output, ok := strings.Cut(intent.Reason, ": "); ok {
				why += " " + output
			}
			intent.Reason = why
			s.updateEnd(entry, func(i *endIntent) { i.Reason = why })
		}
	}
	if withdrew != "" && enhanced {
		s.acp.switchNotice(entry.runID, "info", "Request withdrawn", fmt.Sprintf(withdrawnNoticeNote, withdrew))
	}
	freeVM, saved := func() {}, true
	defer func() { freeVM() }()
	if helper {
		if !s.endHelperSandbox(ctx, entry, &intent) {
			return
		}
		if releasing {
			// The agent kept its conversation in the helper's home, which
			// was copied into the session's: the next sandbox, the
			// subsession's own, starts a new one unless a handoff's move
			// kept the conversation's files for it.
			run, err := s.cfg.Store.GetRun(ctx, entry.runID)
			if err != nil {
				s.retryEnd(entry, fmt.Errorf("read the subsession whose tree was removed: %w", err))
				return
			}
			s.mu.Lock()
			session := cmp.Or(run.HarnessSessionID, entry.agentSessionID)
			s.mu.Unlock()
			if session != "" && !s.conversationKept(run, session) {
				if err = s.forgetLost(ctx, entry, run, session, fmt.Sprintf(helperCleanedConversation, entry.helper.host)); err != nil {
					s.retryEnd(entry, err)
					return
				}
			}
			// The next sandbox, the subsession's own, starts from the
			// published branch.
			if err = s.cfg.Git.DiscardRunCheckout(ctx, entry.runID); err != nil {
				slog.Warn("scheduler: remove the checkout record of a subsession whose tree was removed", "run", entry.runID, "error", err)
			}
			if released, startAfter = s.releaseDone(ctx, entry, nil, releaseResult{began: began, conns: conns, removed: true, saved: true}); released {
				return
			}
		}
		if !s.writeEnd(ctx, entry) {
			return
		}
		// A place that stays is published from by its session's end, which
		// needs the record and discards it. That end takes this run's
		// lifecycle lock, so it ran before this job or runs after it: one
		// that has closed the place leaves the discard to this job.
		if !intent.KeepPlace || s.helperPlaceGone(ctx, entry.runID) {
			s.discardHelperCheckout(ctx, entry.runID)
		}
		s.dropRecord(ctx, entry)
		return
	}
	var rescuedPark *needsPark
	if intent.Step == protocol.SandboxStepSave {
		var stopped bool
		var unanswered error
		captured := (intent.Captured != nil || asleep && !spare) && s.releaseCaptured(ctx, entry, &intent, cid)
		if !captured {
			if freeVM, saved, stopped, unanswered = s.saveForEnd(ctx, entry, &intent, cid, asleep, spare, down); stopped {
				return
			}
		}
		if unanswered != nil {
			var rescueErr error
			captured, rescuedPark, rescueErr = s.rescueRelease(ctx, entry, &intent, cid)
			switch {
			case captured || rescuedPark != nil:
				saved = true
			case rescueErr == nil:
				s.noBoot(ctx, entry, unanswered)
			case intent.Timed == nil:
				// A timed release is taken back below. An explicit one
				// must retry before it can remove the source.
				s.retryEnd(entry, errors.New("scheduler: waiting to recover the stopped sandbox's checkouts"))
				return
			}
		}
		switch {
		case intent.Timed != nil:
		case rescuedPark != nil:
			// The park, like a publish, follows only a removal on disk.
			req := rescuedPark.request(s.cfg.Now())
			if err := s.persistEnd(entry, func(i *endIntent) { i.Park, i.Step = req, protocol.SandboxStepRemove }); err != nil {
				s.retryEnd(entry, fmt.Errorf("record the park: %w", err))
				return
			}
			intent.Park, intent.Step = req, protocol.SandboxStepRemove
		case captured:
			// The publish may move branches: past it the VM never boots.
			if err := s.persistEnd(entry, func(i *endIntent) { i.Step = protocol.SandboxStepRemove }); err != nil {
				s.retryEnd(entry, fmt.Errorf("record the removal: %w", err))
				return
			}
		default:
			s.updateEnd(entry, func(i *endIntent) { i.Step = protocol.SandboxStepRemove })
		}
	}
	// A captured release recorded past its last check is not taken back.
	committed := intent.Captured != nil && intent.Step == protocol.SandboxStepRemove
	removedBeforeRestart := false
	if intent.Timed != nil && intent.Step == protocol.SandboxStepRemove {
		// A crash can leave only the release record to finish. A missing
		// VM cannot supply a second proof of the work already verified.
		_, err := s.cfg.Runtime.Inspect(ctx, cid)
		switch {
		case errors.Is(err, runtime.ErrNotFound):
			removedBeforeRestart = true
		case err != nil:
			s.retryEnd(entry, fmt.Errorf("check the sandbox after removal: %w", err))
			return
		}
	}
	if intent.Park != nil && intent.Step == protocol.SandboxStepRemove {
		gone := removedBeforeRestart || intent.Timed == nil && cid == ""
		if intent.Timed == nil && cid != "" {
			_, err := s.cfg.Runtime.Inspect(ctx, cid)
			switch {
			case errors.Is(err, runtime.ErrNotFound):
				gone = true
			case err != nil:
				s.retryEnd(entry, fmt.Errorf("check the sandbox before parking: %w", err))
				return
			}
		}
		if gone {
			// Without the VM an incomplete park can never finish. Only
			// fall back to the ordinary checkout check after a successful
			// read, so a read failure keeps the recorded park for retry.
			err := s.checkParkSelection(ctx, entry.runID, *intent.Park)
			switch {
			case errors.Is(err, errIncompletePark):
				s.updateEnd(entry, func(i *endIntent) { i.Park = nil })
				intent.Park = nil
			case err != nil:
				s.retryEnd(entry, err)
				return
			}
		}
	}
	if intent.Timed != nil && !removedBeforeRestart && intent.Park == nil && !committed {
		var proven bool
		if proven, startAfter = s.proveTimed(ctx, entry, *intent.Timed, cid, saved, rescuedPark); !proven {
			// A close can take over this job while the proof runs.
			s.mu.Lock()
			ending := s.runs[entry.runID] == entry && entry.end != nil && entry.end.Kind == endKindEnding
			s.mu.Unlock()
			if !ending {
				s.putBackTaken(ctx, entry, cid, wasFinal)
				return
			}
			// Nothing captured was published: the close goes on as one
			// with no capture, whose checkout rule keeps unsaved work.
			releasing, intent.Captured = false, nil
			s.updateEnd(entry, func(i *endIntent) { i.Step, i.Captured = protocol.SandboxStepRemove, nil })
		}
	}
	// What no boot saved goes with the VM.
	if down && !spare && !s.endHelpersOf(ctx, entry, &intent, true) {
		return
	}
	if intent.Captured != nil && !s.publishCaptured(ctx, entry, &intent, cid) {
		return
	}
	if !s.writeEnd(ctx, entry) {
		return
	}
	evidenceKey := s.endEvidenceKey(entry)
	if !s.releasing(entry) {
		s.captureEndEvidence(ctx, entry, evidenceKey, saved)
	}
	if at := intent.WorkerEnd; at != nil && cid == "" {
		workers, ok := s.cfg.WorkerSessions.(workerEndFinisher)
		if !ok {
			s.retryEnd(entry, errors.New("scheduler: the recorded worker return is unavailable"))
			return
		}
		if err := workers.FinishWorkerEnd(ctx, entry.runID, at.Worker, at.Generation); err != nil {
			s.retryEnd(entry, fmt.Errorf("finish worker return: %w", err))
			return
		}
	}
	if !removedBeforeRestart && !s.removeSandbox(ctx, entry, cid) {
		return
	}
	freeVM()
	freeVM = func() {}
	s.forgetTies(entry.runID)
	s.sizeLost(context.WithoutCancel(ctx), entry.runID, cid)
	// A spare's checkout is the spare's own to give back.
	if !spare {
		r, removed := s.dropCheckout(ctx, entry, evidenceKey)
		if intent.Left && r != nil {
			said := leftKeptNote
			if removed {
				said = leftSavedNote
			}
			s.publishAgentNote(ctx, entry.workspaceID, entry.runID, "", leftNote+fmt.Sprintf(said, r.Branch))
		}
		if releasing {
			result := releaseResult{began: began, conns: conns, removed: removed, saved: saved}
			if released, startAfter = s.releaseDone(ctx, entry, r, result); released {
				return
			}
			// The end written onto the release after its status step.
			if !s.writeEnd(ctx, entry) {
				return
			}
			s.acp.ended(entry.runID)
		}
	}
	s.dropRecord(ctx, entry)
}

// holdForEnd holds run for the end, waiting while a capture holds it.
func (s *Scheduler) holdForEnd(ctx context.Context, run domain.RunID) (context.Context, func(), bool) {
	for {
		held, release, changed, _ := s.takeHold(ctx, run)
		if held != nil {
			return held, release, true
		}
		select {
		case <-changed:
		case <-s.superCtx.Done():
			return nil, nil, false
		}
	}
}

// stopForEnd stops what runs in entry's sandbox and freezes the sandbox
// unless it stands still already, so nothing changes its files while the
// end saves them. A spare's sandbox ends first, without a word from its
// guest, whose vCPUs are stopped while it waits: nothing of it is kept. A
// release keeps the messages held for the session, and a terminal
// session's record that its agent is not running. It returns whether the
// branch's name was final before.
func (s *Scheduler) stopForEnd(ctx context.Context, entry *supervised, cid runtime.ID, still, spare bool) (wasFinal bool) {
	run := entry.runID
	if spare {
		if ender, ok := s.cfg.Runtime.(runtime.EndRuntime); ok && cid != "" {
			if err := ender.End(ctx, cid); err != nil && !errors.Is(err, runtime.ErrNotFound) {
				slog.Warn("scheduler: end a spare's sandbox", "run", run, "error", err)
			}
		}
		still = true
	}
	// A rename of the branch in flight ends before the final publish, and
	// none starts after it: it runs git in the sandbox frozen below and
	// starts again the watch stopped below.
	entry.branchMu.Lock()
	wasFinal, entry.branchFinal = entry.branchFinal, true
	entry.branchMu.Unlock()
	s.cfg.Git.StopDiffWatch(run)
	// A sandbox that stands still runs nothing to stop, and the guest of a
	// VM that does not run answers nothing: the stops wait for it briefly.
	bound := recoveryStepTimeout
	if still {
		bound = s.cfg.ExitProbeTimeout
	}
	stopCtx, cancel := context.WithTimeout(ctx, bound)
	defer cancel()
	stop := func() {
		if err := s.entryDriver(entry).Stop(stopCtx, run); err != nil {
			slog.Warn("scheduler: stop the agent of an ending session", "run", run, "error", err)
		}
	}
	if s.releasing(entry) {
		s.keepingHeld(run, stop)
	} else {
		stop()
		s.acp.ended(run)
	}
	s.cfg.PTY.StopSessionsWithPrefix(ctx, string(ptyhost.RunShellSession(run, "")))
	if err := s.prepareDevelopmentClose(stopCtx, run); err != nil {
		slog.Warn("scheduler: stop the terminals of an ending session", "run", run, "error", err)
	}
	if cid == "" || still || entry.helper != nil {
		return
	}
	if err := s.cfg.Runtime.Pause(ctx, cid); err != nil {
		if !errors.Is(err, runtime.ErrNotFound) {
			slog.Warn("scheduler: freeze an ending session's sandbox", "run", run, "error", err)
		}
		return
	}
	s.setPaused(entry, true)
	return wasFinal
}

// saveForEnd commits and publishes entry's work and records what a commit
// cannot carry, booting a VM that does not run for it. down is a VM that
// did not run when the end began, whose helpers are ended here. freeVM lets go of
// that boot once the VM is removed. saved is false when the VM did not
// boot: the no-boot exit, which keeps the checkout. stopped is set when the
// boot waits for host memory, the machine is unreachable or the server
// stopped. unanswered is the failure of a released VM to boot or answer,
// which the caller notes once no rescue VM saved the work (rescueRelease).
func (s *Scheduler) saveForEnd(ctx context.Context, entry *supervised, intent *endIntent, cid runtime.ID, asleep, spare, down bool) (freeVM func(), saved, stopped bool, unanswered error) {
	freeVM, saved = func() {}, true
	if spare {
		return freeVM, saved, false, nil
	}
	run := entry.runID
	vmCheckout := s.cfg.Git.IsVMCheckout(run)
	booter, canBoot := s.cfg.Runtime.(runtime.CaptureRuntime)
	canBoot = canBoot && cid != "" && vmCheckout
	booted := false
	// boot boots the VM unless it runs or did not boot, and reports whether
	// it runs.
	boot := func() bool {
		if booted || !saved {
			return booted
		}
		// A held VM is not run again, even to save its work: the end
		// keeps its checkout.
		if held := s.checkOperatorHold(ctx, run); held != nil {
			saved = false
			s.noBoot(ctx, entry, held)
			return false
		}
		release, err := s.bootForEnd(entry, booter, cid)
		switch {
		case err == nil:
			freeVM, booted = release, true
			// A VM restored from its saved memory holds the budget it slept with.
			s.liftDiskBudget(ctx, entry, cid)
		case errors.Is(err, errEndWaits) || s.superCtx.Err() != nil:
			stopped = true
		case intent.Timed == nil && s.retryMachineSave(ctx, entry, cid, intent.SlowSaves, err):
			saved, stopped = false, true
		case intent.Kind == endKindReleasing && errors.As(err, new(*captureBootFailure)):
			saved, unanswered = false, err
		default:
			saved = false
			s.noBoot(ctx, entry, err)
		}
		return booted
	}
	if canBoot && asleep {
		boot()
	}
	if down && canBoot {
		// The boot places the helpers again, from the guest's records, and
		// each is ended as beside a session that runs.
		slots, err := s.helpersOf(ctx, run)
		if err != nil {
			s.retryEnd(entry, err)
			return freeVM, saved, true, unanswered
		}
		if len(slots) > 0 && boot() && !s.endHelpersOf(ctx, entry, intent, false) {
			return freeVM, saved, true, unanswered
		}
	}
	// A VM checkout with no VM left is kept as it is: nothing can commit it.
	if intent.Published == "" && saved && !stopped && (cid != "" || !vmCheckout) {
		// Probe before any repository can publish. A commit or publish
		// error afterwards may already have moved some of the branches.
		if rescuer := s.checkoutRescuer(); canBoot && rescuer != nil && intent.Kind == endKindReleasing &&
			s.releasing(entry) && s.checkOperatorHold(ctx, run) == nil {
			if err := rescuer.CheckReleaseGuest(ctx, cid); err != nil {
				return freeVM, false, false, err
			}
		}
		msg := intent.Prefix + taskLine(entry.task)
		res := s.finalCommitPublish(ctx, run, msg)
		if errors.Is(res.commitErr, guest.ErrVMNotRunning) && canBoot && boot() {
			res = s.finalCommitPublish(ctx, run, msg)
		}
		if intent.Timed != nil && (res.commitErr != nil || res.publishErr != nil) {
			return freeVM, false, stopped, unanswered
		}
		// Even a successful publish can be the previous tip if the commit
		// never reached the guest. Retry both before recording that tip.
		if stopped && !saved || s.retryMachineSave(ctx, entry, cid, intent.SlowSaves, res.commitErr, res.publishErr) {
			return freeVM, false, true, nil
		}
		intent.Published = res.published
		s.mu.Lock()
		if s.runs[run] == entry {
			entry.evidenceIdentity = finishCaptureIdentity(entry.evidenceIdentity, res.published, res.committed, entry.exitCode)
		}
		s.mu.Unlock()
		s.updateEnd(entry, func(i *endIntent) { i.Published = res.published })
	}
	if stopped {
		return freeVM, saved, true, unanswered
	}
	err := s.checkUncarried(ctx, run)
	if errors.Is(err, guest.ErrVMNotRunning) && canBoot && boot() {
		err = s.checkUncarried(ctx, run)
	}
	if errors.Is(err, guest.ErrGuestCheckOutdated) && canBoot && saved && !stopped {
		// The guest's helper predates the check: a boot from the VM's disks
		// runs the server's.
		freeVM()
		freeVM, booted = func() {}, false
		if stopErr := s.cfg.Runtime.Stop(ctx, cid, s.cfg.StopGrace); stopErr != nil && !errors.Is(stopErr, runtime.ErrNotFound) {
			slog.Warn("scheduler: stop a VM whose guest is too old for the check", "run", run, "error", stopErr)
		}
		if boot() {
			err = s.checkUncarried(ctx, run)
		}
	}
	if err != nil {
		slog.Warn("scheduler: check what a commit cannot carry", "run", run, "error", err)
	} else if intent.Timed == nil && saved && cid != "" && s.parks != nil && s.cfg.WorkProof != nil {
		// A nil from the carry check proves nothing of a checkout it did
		// not list. Only the work proof a timed release takes lets this
		// carry drop the images it replaced.
		var kept bool
		kept, err = s.parks.HasParkedCheckouts(ctx, run)
		if err == nil && kept {
			err = s.cfg.WorkProof.Prove(ctx, run, cid)
		}
		if err != nil {
			slog.Info("scheduler: keep the parked checkout images", "run", run, "error", err)
		}
	}
	return freeVM, saved, stopped, unanswered
}

func (s *Scheduler) retryMachineSave(ctx context.Context, entry *supervised, cid runtime.ID, slowSaves int, errs ...error) bool {
	if s.cfg.Machines == nil {
		return false
	}
	unreachable := errors.As(errors.Join(errs...), new(*runtime.MachineListError))
	if !unreachable && !slices.ContainsFunc(errs, cutShort) {
		return false
	}
	machine, readErr := s.placedMachine(ctx, entry.runID)
	if readErr == nil && machine == "" {
		return false
	}
	// A timeout spends a save attempt only when the machine still
	// answers for the VM. Link failures affect only the retry delay.
	slow := false
	if readErr == nil && !unreachable {
		probe, cancel := context.WithTimeout(ctx, s.cfg.ExitProbeTimeout)
		_, probeErr := s.cfg.Runtime.Inspect(probe, cid)
		cancel()
		slow = probeErr == nil
		if slow && slowSaves+1 >= captureTries {
			return false
		}
	}
	s.scheduleEndRetry(entry, errors.New("the machine did not answer while saving the session"), slow)
	return true
}

var errBootHeld = errors.New("scheduler: capture boot on hold")
var errEndWaits = errors.New("scheduler: the end waits for a capture boot")

// bootForEnd boots entry's VM, which does not run, for the end to save its
// work. Short of memory, it makes room as a wake does: it removes the
// spares, then saves session VMs nobody uses. A refusal for host memory is
// errEndWaits, backing off as a capture boot does, until the tries are
// spent.
func (s *Scheduler) bootForEnd(entry *supervised, booter runtime.CaptureRuntime, cid runtime.ID) (func(), error) {
	s.mu.Lock()
	urgent := entry.end != nil && entry.end.Actor != ""
	s.mu.Unlock()
	release, err := s.bootOnce(booter, entry.runID, cid, urgent)
	var short *memoryShortage
	if errors.As(err, &short) && s.dropSpares(s.superCtx, true, nil) {
		release, err = s.bootOnce(booter, entry.runID, cid, urgent)
	}
	if errors.As(err, &short) {
		s.vmMemoryMu.Lock()
		saved := s.saveIdleVMs(s.superCtx, short.need+short.claimed)
		s.vmMemoryMu.Unlock()
		if saved {
			release, err = s.bootOnce(booter, entry.runID, cid, urgent)
		}
	}
	// A hold can outlast any retry budget. Keep the VM and the pending
	// commit until compute returns, without spending a memory retry.
	if errors.Is(err, errBootHeld) {
		s.updateEnd(entry, func(i *endIntent) {
			i.BootError, i.RetryAt = publicRunStatusReason(err.Error()), s.cfg.Now().Add(30*time.Second)
		})
		return nil, errEndWaits
	}
	if err == nil || s.superCtx.Err() != nil ||
		!errors.Is(err, ErrMemoryPressure) && !errors.Is(err, ErrCapacityUnknown) && !errors.Is(err, ErrServerUpdating) {
		return release, err
	}
	var retry cleanupRetry
	s.updateEnd(entry, func(i *endIntent) {
		retry = cleanupRetry{attempts: i.BootTries}.failed(time.Time{}, s.cfg.Now())
		i.RemoveError = ""
		i.BootTries, i.BootError, i.RetryAt = retry.attempts, publicRunStatusReason(err.Error()), retry.next
	})
	if retry.spent() {
		return nil, err
	}
	slog.Info("scheduler: the host refused the boot an end needs; trying again", "run", entry.runID, "retry_at", retry.next, "error", err)
	return nil, errEndWaits
}

// bootOnce boots cid for capture, one boot on the server at a time and an
// urgent one first, and returns the release of what the boot holds.
func (s *Scheduler) bootOnce(booter runtime.CaptureRuntime, run domain.RunID, cid runtime.ID, urgent bool) (func(), error) {
	if err := s.captureBootGate.take(s.superCtx, urgent); err != nil {
		return nil, fmt.Errorf("scheduler: wait for another capture boot: %w", err)
	}
	bootCtx, cancel := context.WithCancel(s.superCtx)
	if limit := s.cfg.CaptureBootLimit; limit > 0 {
		bootCtx, cancel = context.WithTimeout(s.superCtx, limit)
	}
	defer cancel()
	reserved, err := s.reserveBoot(bootCtx, run, cid)
	if err != nil {
		s.captureBootGate.give()
		return nil, err
	}
	needed := s.needGuest(cid)
	free := func() {
		booter.EndCapture(cid)
		needed()
		reserved()
		s.captureBootGate.give()
	}
	if err = booter.BootForCapture(bootCtx, cid); err != nil {
		free()
		err = fmt.Errorf("scheduler: "+domain.CaptureBootFailed+"%w", err)
		if s.superCtx.Err() != nil {
			return nil, err
		}
		return nil, &captureBootFailure{err}
	}
	return free, nil
}

// noBoot records why entry's VM did not boot to save its work, and says on
// the timeline what is kept.
func (s *Scheduler) noBoot(ctx context.Context, entry *supervised, err error) {
	text := captureErrorText(err)
	note := fmt.Sprintf(noBootNote, text)
	if machine, readErr := s.placedMachine(ctx, entry.runID); errors.Is(err, guest.ErrVMNotRunning) && readErr == nil && machine != "" {
		note = fmt.Sprintf(machineOffNote, s.machineName(ctx, machine))
		text = note
	}
	slog.Warn("scheduler: the VM of an ending session did not boot; keeping its checkout", "run", entry.runID, "error", err)
	s.updateEnd(entry, func(i *endIntent) { i.BootError = text })
	s.publishTimeline(ctx, entry.workspaceID, entry.runID, "", events.TimelineNote, note)
}

const endDockerUnreachable = "the server could not reach Docker (the server log has the full error); the server's operator can check Docker with: sudo systemctl status docker."

func (s *Scheduler) retryEnd(entry *supervised, err error) {
	s.scheduleEndRetry(entry, err, false)
}

func (s *Scheduler) scheduleEndRetry(entry *supervised, err error, slowSave bool) {
	public := publicRunStatusReason(err.Error())
	if runtime.DockerUnreachable(err) {
		public = endDockerUnreachable
	}
	var retry cleanupRetry
	s.updateEnd(entry, func(i *endIntent) {
		if slowSave {
			i.SlowSaves++
		}
		retry = cleanupRetry{attempts: i.Failures}.failed(time.Time{}, s.cfg.Now())
		i.Failures, i.RemoveError, i.RetryAt = retry.attempts, public, retry.next
	})
	slog.Warn("scheduler: session end will retry", "run", entry.runID, "attempt", retry.attempts, "retry_at", retry.next, "error", err)
}

func (s *Scheduler) writeEnd(ctx context.Context, entry *supervised) bool {
	err := s.writeEndOnce(ctx, entry)
	if err == nil {
		return true
	}
	slog.Warn("scheduler: retry the final status in one second", "run", entry.runID, "error", err)
	select {
	case <-s.superCtx.Done():
		return false
	case <-time.After(time.Second):
	}
	if err = s.writeEndOnce(ctx, entry); err != nil {
		s.retryEnd(entry, fmt.Errorf("write the final status: %w", err))
		return false
	}
	return true
}

func (s *Scheduler) writeEndOnce(ctx context.Context, entry *supervised) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	run := entry.runID
	if s.runs[run] != entry || entry.end == nil || entry.end.Kind == endKindReleasing {
		return nil
	}
	intent := *entry.end
	if intent.WorkerEnd == nil && entry.containerID != "" && entry.helper == nil && s.timedTarget() != nil {
		r, err := s.cfg.Store.GetRun(ctx, run)
		if err != nil {
			return err
		}
		if elsewhere(r) && r.Machine != store.WorkersNone {
			// Keep the exact placement before the status becomes terminal.
			// A restart must never pick up an end against a later sandbox.
			if err := s.persistEndLocked(entry, func(e *endIntent) {
				e.WorkerEnd = &workerEnd{Worker: r.Machine, Generation: r.VMGeneration}
			}); err != nil {
				return err
			}
		}
	}
	if from := entry.status; from != intent.Outcome && legalTransition(from, intent.Outcome) {
		err := s.transitionOutcomeLocked(ctx, run, entry.workspaceID, from, intent.Outcome, intent.Reason, intent.Actor, intent.Cause)
		// Once the agent stopped, a parent's end stands though the child
		// was detached meanwhile.
		if intent.Cause == causeParent && errors.Is(err, store.ErrConflict) {
			err = s.transitionOutcomeLocked(ctx, run, entry.workspaceID, from, intent.Outcome, intent.Reason, intent.Actor, causeUnattended)
		}
		if err != nil {
			return err
		}
		if intent.Note != "" {
			s.publishTimeline(ctx, entry.workspaceID, run, "", events.TimelineNote, intent.Note)
		}
	}
	if intent.Accept && entry.status == domain.RunCompleted {
		if _, err := s.setReviewLocked(ctx, run, intent.Actor, nil, domain.ReviewAccepted, "", domain.ReviewReady, domain.ReviewLater); err != nil {
			return err
		}
	}
	return nil
}

// endEvidenceKey is the idempotency key of the capture of the session's
// state as its end or release leaves it.
func (s *Scheduler) endEvidenceKey(entry *supervised) string {
	s.mu.Lock()
	status, identity := entry.status, entry.evidenceIdentity
	s.mu.Unlock()
	if identity == "" {
		identity = evidenceCommitIdentity("", "", entry.exitCode)
	}
	return finishEvidenceKey(entry.runID, status, identity)
}

// captureEndEvidence captures, under key, the session's final state once its
// status is written. A failure is a note on the timeline: it never keeps the
// sandbox.
func (s *Scheduler) captureEndEvidence(ctx context.Context, entry *supervised, key string, saved bool) {
	err := errors.New("the session's VM did not boot")
	if saved {
		err = s.captureEvidence(ctx, entry.runID, store.EvidenceFinish, key, nil)
	}
	if err != nil {
		logEvidenceFailure(entry.runID, err)
		s.publishTimeline(ctx, entry.workspaceID, entry.runID, "", events.TimelineNote, endEvidenceNote+captureErrorText(err))
	}
}

// removeSandbox stops and removes entry's sandbox. A removal it cannot
// confirm leaves the end waiting to try again.
func (s *Scheduler) removeSandbox(ctx context.Context, entry *supervised, cid runtime.ID) bool {
	run := entry.runID
	if err := s.StopDevelopmentRun(ctx, run); err != nil {
		slog.Warn("scheduler: stop the development resources of an ending session", "run", run, "error", err)
	}
	if cid == "" {
		return true
	}
	if err := s.destroyDevelopmentContainer(ctx, run, cid); err != nil {
		s.retryEnd(entry, fmt.Errorf("remove the sandbox: %w", err))
		return false
	}
	return true
}

// dropCheckout deletes entry's checkout where rule 5 passes; one it keeps
// is listed with its reason and tried again by the hourly pass. It returns
// the session's row, nil when it could not be read, and whether no checkout
// of the session is kept.
func (s *Scheduler) dropCheckout(ctx context.Context, entry *supervised, evidenceKey string) (*domain.Run, bool) {
	if s.releasing(entry) {
		// Not the end's key: the session stays open. A close before its next
		// sandbox has no checkout to capture, and finds this packet instead.
		evidenceKey = "cleanup:" + strings.TrimPrefix(evidenceKey, "finish:")
	}
	r, err := s.cfg.Store.GetRun(ctx, entry.runID)
	if err == nil {
		err = s.removeCheckoutByRule(ctx, r, evidenceKey)
	}
	if err != nil {
		slog.Warn("scheduler: remove the checkout of an ended session", "run", entry.runID, "error", err)
	}
	return r, err == nil
}

// dropRecord records that entry's session has no sandbox and removes its
// record.
func (s *Scheduler) dropRecord(ctx context.Context, entry *supervised) {
	run := entry.runID
	if err := s.cfg.Store.SetRunSandboxReleased(ctx, run, time.Now().UTC()); err != nil {
		slog.Warn("scheduler: record that the ended session has no sandbox", "run", run, "error", err)
	}
	s.touchRunCache(entry.memberID, entry.runID, entry.workspaceID)
	s.removeSidecar(run)
	s.closeDone(entry)
	s.mu.Lock()
	if s.runs[run] == entry {
		if entry.userReservation != nil {
			delete(s.credentialUsers, entry.userReservation)
			entry.userReservation = nil
		}
		delete(s.runs, run)
		s.refused.Delete(run)
		s.syncRunUserReservationsLocked()
	}
	s.mu.Unlock()
	s.noteAwake("ended")
	s.publishSleep(entry)
}
