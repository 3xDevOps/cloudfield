package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/collab"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/ptyhost"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

func (s *Scheduler) Kill(ctx context.Context, run domain.RunID, actor domain.MemberID) error {
	return s.kill(ctx, run, actor, "", nil)
}

// StopForParent stops a child run on its parent's say-so. The child ends
// completed with a reason naming the parent, not as an abandoned failure.
// attached is asked before the child's end is recorded, and again under
// the lifecycle lock of a child still starting or finishing; its error
// refuses the stop. Once recorded, the end goes on whatever its caller
// does.
func (s *Scheduler) StopForParent(ctx context.Context, run, parent domain.RunID, attached func() error) error {
	return s.kill(ctx, run, "", parent, attached)
}

type settleKey struct{}

// SettleForParent is StopForParent for the subsessions of an ended parent,
// which no one waits on: it does not wait for an end already under way.
func (s *Scheduler) SettleForParent(ctx context.Context, run, parent domain.RunID, attached func() error) error {
	return s.kill(context.WithValue(ctx, settleKey{}, true), run, "", parent, attached)
}

// lockLifecycle takes the lifecycle lock for a request or a wake, which
// stops waiting when ctx ends.
func (e *supervised) lockLifecycle(ctx context.Context) error {
	if err := e.lifecycleMu.LockContext(ctx); err != nil {
		return fmt.Errorf("wait for another operation on session %s to finish: %w", e.runID, err)
	}
	return nil
}

func (s *Scheduler) kill(ctx context.Context, run domain.RunID, actor domain.MemberID, by domain.RunID, allowed func() error) error {
	ctx = s.answering(ctx)
	if ended, err := s.endOnRemovedMachine(ctx, run, actor, by, allowed); ended || err != nil {
		return err
	}
	s.mu.Lock()
	entry := s.runs[run]
	if entry == nil {
		if pending := s.pending[run]; pending != nil {
			err := requestPendingKillLocked(run, pending, actor, by, allowed)
			s.mu.Unlock()
			return err
		}
		s.mu.Unlock()
		return s.killUnsupervised(ctx, run, actor, by, allowed)
	}
	s.mu.Unlock()
	if allowed != nil {
		if err := allowed(); err != nil {
			return err
		}
	}
	defer s.stopStart(entry)()
	s.mu.Lock()
	// A kill during a release is written onto it by startEnd.
	releasing := entry.releasingLocked()
	switch {
	case s.runs[run] != entry:
		s.mu.Unlock()
		return s.kill(ctx, run, actor, by, allowed)
	case entry.destroyPending:
		s.mu.Unlock()
		if err := entry.lockLifecycle(ctx); err != nil {
			return err
		}
		defer entry.lifecycleMu.Unlock()
		return s.retryDestroyPendingLocked(ctx, entry)
	case entry.end != nil && !releasing:
		done := entry.endDone
		resuming := entry.starting != nil && entry.starting.Step == protocol.SandboxStepSaveEarlier
		s.mu.Unlock()
		if by == "" || ctx.Value(settleKey{}) != nil {
			return s.dismissFinished(ctx, run, actor)
		}
		if done != nil {
			s.waitEnd(ctx, done)
		}
		if resuming {
			// The end waited on was a resume's save of its earlier work,
			// which reopens the session rather than ending it.
			s.mu.Lock()
			saving := entry.endDone == done
			s.mu.Unlock()
			if saving {
				return &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf(
					"session %s is resuming and still saving its earlier work; cancel it again in a few seconds", run)}
			}
			return s.kill(ctx, run, actor, by, allowed)
		}
		return s.endAnswer(entry)
	case !releasing && (entry.finalizing || entry.status == domain.RunProvisioning):
		s.mu.Unlock()
		again, err := s.stopOwned(ctx, entry, actor, by, allowed)
		if again {
			return s.kill(ctx, run, actor, by, allowed)
		}
		if err == nil && by != "" {
			return stillStarting(run)
		}
		return err
	}
	terminal, workspace := entry.status.Terminal(), entry.workspaceID
	intent := endIntent{Outcome: killedOutcome(by), Reason: killedReason(by), Actor: actor, Cause: memberCause(actor), Prefix: "wip: "}
	if terminal {
		// An ended session that still has a sandbox loses only the sandbox.
		intent = endIntent{Outcome: entry.status, Reason: entry.reason, Actor: actor, Prefix: commitPrefix(entry.status)}
	}
	s.mu.Unlock()
	done, err := s.startEnd(entry, intent, allowed)
	if errors.Is(err, errRecordGone) || errors.Is(err, errEnding) {
		return s.kill(ctx, run, actor, by, allowed)
	}
	if err != nil {
		return err
	}
	if terminal {
		s.waitEnd(ctx, done)
		if by != "" {
			return s.endAnswer(entry)
		}
		return s.dismissFinished(ctx, run, actor)
	}
	s.mu.Lock()
	entry.killRequested, entry.killActor, entry.killBy, entry.killAllowed, entry.killShown = true, actor, by, nil, true
	s.mu.Unlock()
	s.publishTimeline(ctx, workspace, run, actor, events.TimelineKill, "")
	s.waitEnd(ctx, done)
	if by != "" {
		return s.endAnswer(entry)
	}
	return nil
}

// stillStarting answers a parent's stop recorded on a session that has no
// end time yet.
func stillStarting(run domain.RunID) error {
	return &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf(
		"session %s is still starting or finishing: its stop is recorded and ends it once that step is done; list it again for its end time", run)}
}

// endAnswer is a parent's answer once it waited for the end of entry's
// session: nil once the end is done, and otherwise that it is still under
// way or why it waits to try again, so a parent is never told a subsession
// ended that has no end time.
func (s *Scheduler) endAnswer(entry *supervised) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.runs[entry.runID] != entry || entry.end == nil {
		return nil
	}
	end := entry.end
	if entry.endDone != nil || end.RetryAt.IsZero() {
		return &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf(
			"session %s is still ending: Cloudfield is saving its work and removing its sandbox; list it again for its end time", entry.runID)}
	}
	return &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf(
		"session %s did not finish ending: %s; Cloudfield tries again from %s", entry.runID, end.waitReason(), end.RetryAt.UTC().Format(time.RFC3339))}
}

// stopOwned records a stop on entry's session, which its launch, its exit
// or a move to another account ends with the stop's outcome, and stops its
// container. again is set when the session is no longer theirs to end.
func (s *Scheduler) stopOwned(ctx context.Context, entry *supervised, actor domain.MemberID, by domain.RunID, allowed func() error) (again bool, err error) {
	run := entry.runID
	if err = entry.lockLifecycle(ctx); err != nil {
		return false, err
	}
	defer entry.lifecycleMu.Unlock()
	ctx, release, err := s.holdRun(ctx, run)
	if err != nil {
		return false, err
	}
	defer release()
	if allowed != nil {
		if err = allowed(); err != nil {
			return false, err
		}
	}
	s.mu.Lock()
	if s.runs[run] != entry || entry.destroyPending || entry.end != nil || !entry.finalizing && entry.status != domain.RunProvisioning {
		s.mu.Unlock()
		return true, nil
	}
	if !entry.killRequested || entry.killAllowed != nil {
		entry.killAllowed, entry.killActor, entry.killBy = allowed, actor, by
	}
	entry.killRequested, entry.stopping = true, true
	defer func() {
		s.mu.Lock()
		entry.stopping = false
		s.mu.Unlock()
	}()
	workspace, cid := entry.workspaceID, entry.containerID
	// A move between containers fails on the stop without a launch step
	// that shows it, so the stop shows now and stands.
	moveShows := cid == "" && entry.moving && !entry.killShown
	if moveShows {
		entry.killAllowed, entry.killShown = nil, true
	}
	if werr := s.writeSidecar(entry.sidecar()); werr != nil {
		slog.Warn("scheduler: persist kill flag", "run", run, "error", werr)
	}
	s.mu.Unlock()
	if moveShows {
		s.publishTimeline(ctx, workspace, run, actor, events.TimelineKill, "")
	}
	// No container yet: the launch's checkpoints see the stop and end the
	// launch, and the one that ends it shows the stop.
	if cid == "" {
		return false, nil
	}
	if err = s.cfg.Runtime.Stop(ctx, cid, s.cfg.StopGrace); err != nil && !errors.Is(err, runtime.ErrNotFound) {
		return false, err
	}
	// The stop has acted on the container; a later handoff cannot take it back.
	s.mu.Lock()
	entry.killAllowed = nil
	shown := entry.killShown
	entry.killShown = true
	s.mu.Unlock()
	if !shown {
		s.publishTimeline(ctx, workspace, run, actor, events.TimelineKill, "")
	}
	return false, nil
}

// requestPendingKillLocked records a stop for a launch still being admitted,
// unless allowed refuses it; a parent is told the session has not ended yet.
// The caller holds s.mu.
func requestPendingKillLocked(run domain.RunID, pending *pendingRun, actor domain.MemberID, by domain.RunID, allowed func() error) error {
	if allowed != nil {
		if err := allowed(); err != nil {
			return err
		}
	}
	if !pending.killRequested || pending.killAllowed != nil {
		pending.killAllowed, pending.killActor, pending.killBy = allowed, actor, by
	}
	pending.killRequested = true
	if by != "" {
		return stillStarting(run)
	}
	return nil
}

// killStandsLocked reports whether the stop recorded on e still ends its
// launch: a parent's stop is asked again, and one it now denies, as for a
// detached child, is forgotten. Any other error, or a stop still acting on
// the container, leaves the stop standing: the parent was told it stopped.
// The caller holds Scheduler.mu.
func (e *supervised) killStandsLocked() bool {
	if !e.killRequested {
		return false
	}
	var denied *protocol.Error
	if e.killAllowed == nil || e.stopping || !errors.As(e.killAllowed(), &denied) || denied.Code != protocol.CodeDenied {
		return true
	}
	e.killRequested, e.killActor, e.killBy, e.killAllowed = false, "", "", nil
	return false
}

// reconcileActiveDestroyPending admits a durable destroy-pending sidecar for
// an active row before an unsupervised Kill can terminalize it. The sidecar is
// an ownership record even when it has no container ID yet: the admitted owner
// keeps the row and checkout protected while creation-key cleanup is retried.
func (s *Scheduler) reconcileActiveDestroyPending(ctx context.Context, id domain.RunID) (bool, error) {
	s.mu.Lock()
	if s.runs[id] != nil || s.pending[id] != nil {
		s.mu.Unlock()
		return true, nil
	}
	r, err := s.cfg.Store.GetRun(ctx, id)
	if err != nil {
		s.mu.Unlock()
		return false, err
	}
	if r.Status.Terminal() {
		s.mu.Unlock()
		return false, nil
	}
	sc, err := s.readSidecar(id)
	// A restart can leave the launch without a sidecar, even after its
	// machine received the create. The same cleanup owns both cases.
	if s.joinedLaunch(r) && (err == nil || os.IsNotExist(err)) {
		err = nil
		sc.DestroyPending = true
		if sc.RunID == "" {
			sc.RunID = string(id)
		}
	}
	if err != nil {
		s.mu.Unlock()
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, fmt.Errorf("scheduler: inspect destroy-pending sidecar: %w", err)
	}
	if sc.RunID != "" && sc.RunID != string(id) {
		s.mu.Unlock()
		return false, fmt.Errorf("scheduler: destroy-pending sidecar session ID mismatch")
	}
	if !sc.DestroyPending {
		s.mu.Unlock()
		return false, nil
	}
	s.mu.Unlock()

	s.recoverDestroyMetadata(ctx, runtime.ID(sc.ContainerID), &sc)
	owner, admitted := s.admitDestroyPendingOwner(ctx, r, sc, runtime.ID(sc.ContainerID))
	if admitted {
		// Kill reacquires the owner's lifecycle lock for the physical
		// cleanup; releasing here keeps this helper non-blocking.
		owner.lifecycleMu.Unlock()
		return true, nil
	}

	// Admission may lose to recovery or another steering call, but a durable
	// pending marker must never fall through to an ordinary row transition.
	s.mu.Lock()
	owned := s.runs[id] != nil || s.pending[id] != nil
	s.mu.Unlock()
	if owned {
		return true, nil
	}
	current, readErr := s.readSidecar(id)
	if readErr != nil {
		if os.IsNotExist(readErr) && !s.joinedLaunch(r) {
			return false, nil
		}
		return false, fmt.Errorf("scheduler: recheck destroy-pending sidecar: %w", readErr)
	}
	if current.DestroyPending || s.joinedLaunch(r) {
		return false, errors.New("scheduler: destroy-pending owner admission failed")
	}
	return true, nil
}

// killUnsupervised writes status under s.mu: every scheduler status write
// holds the lock, so a concurrent terminal transition cannot be overwritten.
func (s *Scheduler) killUnsupervised(ctx context.Context, id domain.RunID, actor domain.MemberID, by domain.RunID, allowed func() error) (err error) {
	r, err := s.cfg.Store.GetRun(ctx, id)
	if err != nil {
		return err
	}
	if !s.joinedLaunch(r) && s.heldElsewhere(ctx, r) {
		return fmt.Errorf("stop session %s: it is on machine %q, and this server cannot stop a session on another machine", id, r.Machine)
	}
	s.mu.Lock()
	if s.runs[id] != nil {
		// A launch registered the run meanwhile: route through the
		// supervised path.
		s.mu.Unlock()
		return s.kill(ctx, id, actor, by, allowed)
	}
	if pending := s.pending[id]; pending != nil {
		err = requestPendingKillLocked(id, pending, actor, by, allowed)
		s.mu.Unlock()
		return err
	}
	s.mu.Unlock()

	if r.Status.Terminal() {
		if allowed != nil {
			if err = allowed(); err != nil {
				return err
			}
		}
		if sc, serr := s.readSidecar(id); serr == nil && sc.EvidencePending {
			if resolveErr := s.resolveEvidencePending(ctx, id, r.Status, sc.EvidenceIdentity); resolveErr != nil {
				logEvidenceFailure(id, resolveErr)
				return resolveErr
			}
		}
		// A terminal row can still own a retained container right after
		// startup, before recoverRuns adopts its sidecar. Reuse DeleteRun's
		// reconciliation so Kill does not treat it as a no-op and leak it.
		retainedEntry, retry, reconcileErr := s.reconcileRetainedSidecarForDelete(ctx, id)
		if reconcileErr != nil {
			return reconcileErr
		}
		if retainedEntry != nil || retry {
			// Let Kill reacquire an entry's lifecycle lock before deciding
			// between expiry and a terminal no-op. A retry with no owner
			// means a pending launch or a row that moved back to active;
			// route it through Kill as well so that state is not discarded.
			return s.kill(ctx, id, actor, by, allowed)
		}
		return s.dismissFinished(ctx, id, actor)
	}

	if s.joinedLaunch(r) && allowed != nil {
		if err = allowed(); err != nil {
			return err
		}
	}
	// Resolve an active durable cleanup owner before committing/publishing
	// the ordinary kill transition. This is needed when a process rebooted
	// after recording DestroyPending but before recoverRuns admitted it.
	if handled, reconcileErr := s.reconcileActiveDestroyPending(ctx, id); reconcileErr != nil {
		return reconcileErr
	} else if handled {
		return s.kill(ctx, id, actor, by, allowed)
	}

	identity := "none"
	if r.Worktree != "" && !r.Spare {
		if allowed != nil {
			if err = allowed(); err != nil {
				return err
			}
		}
		res := s.commitAndPublish(ctx, id, "wip: "+taskLine(r.Task))
		identity = evidenceCommitIdentity(res.published, res.committed, 137)
		// The commit came before the stop, so a stop that fails leaves the
		// agent running past it.
		defer func() {
			if err != nil {
				err = errors.Join(err, s.cfg.Git.ForgetFinalTrees(id))
			}
		}()
	}

	ctx, release, err := s.holdRun(ctx, id)
	if err != nil {
		return err
	}
	defer release()
	s.mu.Lock()
	if s.runs[id] != nil {
		// A launch registered the run meanwhile: route through the
		// supervised path.
		s.mu.Unlock()
		release()
		return s.kill(ctx, id, actor, by, allowed)
	}
	if pending := s.pending[id]; pending != nil {
		err = requestPendingKillLocked(id, pending, actor, by, allowed)
		s.mu.Unlock()
		return err
	}
	r, err = s.cfg.Store.GetRun(ctx, id)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	if r.Status.Terminal() {
		s.mu.Unlock()
		return s.killUnsupervised(ctx, id, actor, by, allowed)
	}
	// Sidecar writes are serialized by s.mu. Recheck immediately before the
	// status write so a pending marker installed after the first probe still
	// owns cleanup and cannot be bypassed by this transition.
	if sc, serr := s.readSidecar(id); serr == nil && sc.DestroyPending {
		s.mu.Unlock()
		return s.killUnsupervised(ctx, id, actor, by, allowed)
	} else if serr != nil && !os.IsNotExist(serr) {
		s.mu.Unlock()
		return fmt.Errorf("scheduler: inspect destroy-pending sidecar: %w", serr)
	}
	if allowed != nil {
		if err = allowed(); err != nil {
			s.mu.Unlock()
			return err
		}
	}
	if err = s.persistEvidencePendingErr(id, identity, ""); err != nil {
		s.mu.Unlock()
		return err
	}
	err = s.transitionOutcomeLocked(ctx, id, r.WorkspaceID, r.Status, domain.RunAbandoned, killedReason(by), actor, memberCause(actor))
	s.mu.Unlock()
	if err != nil {
		return err
	}
	if captureErr := s.captureFinishEvidence(ctx, id, domain.RunAbandoned, identity); captureErr != nil {
		logEvidenceFailure(id, captureErr)
		s.persistEvidencePending(id, identity, captureErr)
		return captureErr
	}
	if cid := s.developmentContainer(id); cid != "" {
		if err := s.destroyDevelopmentContainer(ctx, id, cid); err != nil {
			s.recordRunCleanupError(id, cleanupRuntimeError)
			return err
		}
	}
	s.touchRunCache(r.HomeMember(), id, r.WorkspaceID)
	s.removeSidecar(id)
	s.publishTimeline(ctx, r.WorkspaceID, id, actor, events.TimelineKill, "")
	return nil
}

// DeleteRun stops a live run if necessary, waits for supervision to release
// its checkout, removes the checkout and transcripts, and then removes the
// durable run record and its dependent data. The published branch remains.
// Terminal runs are deleted directly; deleting never leaves a live container.
func (s *Scheduler) DeleteRun(ctx context.Context, run domain.RunID, actor domain.MemberID) error {
	var extras []domain.WorkspaceID
	workspace, err := s.teardownRun(ctx, run, actor, func(ctx context.Context) error {
		current, err := s.cfg.Store.GetRun(ctx, run)
		if err != nil {
			return fmt.Errorf("scheduler: read session %s before deleting it: %w", run, err)
		}
		extras = current.ExtraWorkspaces()
		return s.cfg.Store.DeleteRun(ctx, run)
	})
	if err != nil {
		slog.Warn("scheduler: delete session", "run", run, "actor", actor, "error", err)
		return err
	}
	// Deleting the session purged the packs that named it.
	s.ClearWithdrawnPacks(ctx, "")
	s.publish(ctx, events.Event{
		WorkspaceID: workspace,
		RunID:       run,
		ActorID:     actor,
		Payload:     events.RunDeletedPayload{ExtraWorkspaceIDs: extras},
	})
	return nil
}

// TeardownRun does everything DeleteRun does except remove the run's rows,
// so a caller can delete them in its own transaction. Repeating it is safe.
func (s *Scheduler) TeardownRun(ctx context.Context, run domain.RunID, actor domain.MemberID) error {
	_, err := s.teardownRun(ctx, run, actor, nil)
	return err
}

func (s *Scheduler) teardownRun(ctx context.Context, run domain.RunID, actor domain.MemberID, deleteRows func(context.Context) error) (domain.WorkspaceID, error) {
	ctx = s.answering(ctx)
	if err := s.saveBeforeDelete(ctx, run, actor); err != nil {
		return "", err
	}
	var workspace domain.WorkspaceID
	for {
		s.mu.Lock()
		entry := s.runs[run]
		pending := s.pending[run]
		pendingDestroy := entry != nil && entry.destroyPending
		terminal := entry != nil && entry.status.Terminal()
		ending := entry != nil && entry.end != nil
		// Only a person retries a removal early. A boot would spend a try.
		var backingOff error
		if ending && (actor == "" || entry.end.RemoveError == "") && s.cfg.Now().Before(entry.end.RetryAt) {
			backingOff = s.endWaitsLocked(entry)
		}
		var done <-chan struct{}
		if entry != nil {
			done = entry.done
			workspace = entry.workspaceID
		}
		s.mu.Unlock()

		if entry == nil && pending != nil {
			if err := s.waitPending(ctx, run); err != nil {
				return "", err
			}
			continue
		}
		if entry != nil {
			if pendingDestroy {
				if err := s.deleteUncaptured(entry, s.Kill(ctx, run, actor)); err != nil {
					return "", err
				}
				continue
			}
			switch {
			case backingOff != nil:
				return "", backingOff
			case ending:
				s.runEnd(entry)
			case !terminal:
				if err := s.Kill(ctx, run, actor); err != nil && !errors.Is(err, errEnding) {
					return "", err
				}
			}
			if done != nil {
				s.mu.Lock()
				jobDone, waits := entry.endDone, s.endWaitsLocked(entry)
				s.mu.Unlock()
				if waits != nil {
					return "", waits
				}
				select {
				case <-done:
				case <-jobDone:
					continue
				case <-ctx.Done():
					return "", ctx.Err()
				}
			}
			break
		}

		current, err := s.cfg.Store.GetRun(ctx, run)
		if err != nil {
			return "", err
		}
		workspace = current.WorkspaceID
		if !current.Status.Terminal() {
			if killErr := s.Kill(ctx, run, actor); killErr != nil {
				return "", killErr
			}
			continue
		}
		adopted, retry, err := s.reconcileRetainedSidecarForDelete(ctx, run)
		if err != nil {
			return "", err
		}
		if retry || adopted != nil {
			continue
		}
		break
	}
	// A build that had it as the delete began has ended since.
	if err := s.saveBeforeDelete(ctx, run, actor); err != nil {
		return "", err
	}
	if err := s.endHelperOfEnded(ctx, run); err != nil {
		return "", err
	}
	ctx, release, err := s.holdRun(ctx, run)
	if err != nil {
		return "", err
	}
	defer release()
	s.mu.Lock()
	owned := s.runs[run] != nil || s.pending[run] != nil
	s.mu.Unlock()
	if owned {
		release()
		return s.teardownRun(ctx, run, actor, deleteRows)
	}

	removeSources := func(cleanupCtx context.Context) error {
		if err := s.deleteDevelopment(cleanupCtx, run); err != nil {
			return err
		}
		if err := s.cfg.Git.RemoveRunHistory(cleanupCtx, run); err != nil {
			return fmt.Errorf("scheduler: delete session history: %w", err)
		}
		// Before the transcripts, whose item log names those of its unwinds.
		if err := s.removeConversations(cleanupCtx, run); err != nil {
			return fmt.Errorf("scheduler: delete the session's conversation: %w", err)
		}
		if err := s.cfg.PTY.RemoveRunTranscripts(cleanupCtx, run); err != nil {
			return fmt.Errorf("scheduler: delete session transcripts: %w", err)
		}
		if err := os.Remove(s.sidecarPath(run)); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("scheduler: delete session sidecar: %w", err)
		}
		if err := s.removeInterruption(run); err != nil {
			return fmt.Errorf("scheduler: delete session diagnostics: %w", err)
		}
		if err := s.removeNativeProfiles(run); err != nil {
			return fmt.Errorf("scheduler: delete the session's native profiles: %w", err)
		}
		if err := s.removeVMDatabases(run); err != nil {
			return err
		}
		if deleteRows == nil {
			return nil
		}
		return deleteRows(cleanupCtx)
	}
	s.mu.Lock()
	service := s.evidence
	s.mu.Unlock()
	if purger, ok := service.(EvidencePurger); ok {
		if err := purger.PurgeRun(ctx, workspace, run, removeSources); err != nil {
			return "", fmt.Errorf("scheduler: purge session evidence: %w", err)
		}
	} else if err := removeSources(ctx); err != nil {
		return "", err
	}
	s.mu.Lock()
	delete(s.captureBoots, run)
	delete(s.captureFailed, run)
	if deleteRows != nil {
		delete(s.operatorHolds, run)
		s.holdEvictions++
	}
	s.mu.Unlock()
	return workspace, nil
}

// removeConversations deletes the files of the conversation run records and
// of those its unwinds left, from the home its agent kept them in.
func (s *Scheduler) removeConversations(ctx context.Context, run domain.RunID) error {
	r, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return err
	}
	ids := []string{r.HarnessSessionID}
	err = s.withItemLog(run, func(log *acphost.Log) error {
		left, logErr := acphost.UnwoundConversations(log)
		ids = append(ids, left...)
		return logErr
	})
	if err != nil && !errors.Is(err, errNoItemLog) {
		// A damaged log must not keep the session from being deleted.
		slog.Warn("scheduler: read the conversations a deleted session's unwinds left", "run", run, "error", err)
	}
	slices.Sort(ids)
	for _, id := range slices.Compact(ids) {
		if err = s.removeConversation(ctx, r, r.Harness, id, r.CreatedAt); err != nil {
			return err
		}
	}
	return nil
}

// removeConversation deletes the files of agent's conversation id, which it
// had in r, unless it is older than since.
func (s *Scheduler) removeConversation(ctx context.Context, r *domain.Run, agent, id string, since time.Time) error {
	profile, _ := harness.Lookup(agent)
	// An isolated session's agent wrote a throwaway copy of the home, so
	// the ids it reported name nothing there that is its own.
	if s.cfg.Homes == nil || r.Permission == domain.PermissionIsolated || len(profile.ConversationFiles) == 0 || !domain.ValidAgentSessionID(id) {
		return nil
	}
	// A CLI's picker can open one session's conversation in another.
	if shared, err := s.cfg.Store.AgentSessionRecordedElsewhere(ctx, r.ID, id); err != nil || shared {
		return err
	}
	if agent == "codex" && r.AccountLogin.Added() {
		if s.cfg.Logins == nil {
			return ErrNoAddedLogins
		}
		return s.cfg.Logins.RemoveConversation(r.Account(), profile, id, since)
	}
	home := r.HomeMember()
	// As loginMounts: on Docker the account owner's whole omp directory,
	// conversations included, is mounted over the launcher's.
	if profile.LoginBroker && s.ompFront == nil && !r.AccountLogin.Added() {
		home = r.AccountMember()
	}
	return s.cfg.Homes.RemoveConversation(home, profile, id, since)
}

// reconcileRetainedSidecarForDelete atomically checks for a concurrently
// installed owner and, when none exists, adopts a durable destroy-pending
// sidecar, or the sidecar of an ended session that names a sandbox as an
// end that waits. Destroy-pending ownership is returned with pending
// precedence so callers retry physical cleanup. The adopted entry is
// deliberately not given a Wait owner.
func (s *Scheduler) reconcileRetainedSidecarForDelete(ctx context.Context, run domain.RunID) (*supervised, bool, error) {
	s.mu.Lock()
	if entry := s.runs[run]; entry != nil {
		s.mu.Unlock()
		return entry, true, nil
	}
	if s.pending[run] != nil {
		s.mu.Unlock()
		return nil, true, nil
	}
	current, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		s.mu.Unlock()
		return nil, false, err
	}
	if !current.Status.Terminal() {
		s.mu.Unlock()
		return nil, true, nil
	}
	sc, err := s.readSidecar(run)
	if err != nil {
		s.mu.Unlock()
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("scheduler: inspect retained sidecar: %w", err)
	}
	if sc.Ending != nil && sc.Ending.WorkerEnd != nil {
		err = s.adoptWorkerEndLocked(ctx, current, sc)
		entry := s.runs[run]
		s.mu.Unlock()
		return entry, true, err
	}
	if sc.DestroyPending {
		s.mu.Unlock()
		s.recoverDestroyMetadata(ctx, runtime.ID(sc.ContainerID), &sc)
		entry, admitted := s.admitDestroyPendingOwner(ctx, current, sc, runtime.ID(sc.ContainerID))
		if admitted {
			entry.lifecycleMu.Unlock()
			return entry, true, nil
		}
		// Another lifecycle path may have won while metadata was being
		// inspected. Never fall through to destructive row deletion while
		// a pending marker remains durable.
		s.mu.Lock()
		entry = s.runs[run]
		pending := s.pending[run] != nil
		s.mu.Unlock()
		if entry != nil || pending {
			return entry, true, nil
		}
		return nil, true, nil
	}
	mode := sc.Mode
	if mode == "" {
		mode = current.Mode
	}
	if sc.RunID != string(run) || sc.ContainerID == "" ||
		mode == "" || (!sc.Retained && sc.RetainedUntil == nil && sc.Ending == nil) {
		s.mu.Unlock()
		return nil, false, nil
	}
	entry := s.adoptEnding(current, sc)
	s.mu.Unlock()
	return entry, false, nil

}

func (s *Scheduler) Pause(ctx context.Context, run domain.RunID, actor domain.MemberID) error {
	s.mu.Lock()
	entry := s.runs[run]
	s.mu.Unlock()
	if entry == nil {
		return fmt.Errorf("%w: session has no live sandbox", ErrInvalidTransition)
	}
	if actor != "" {
		s.mu.Lock()
		entry.memberPausing++
		s.mu.Unlock()
		defer func() {
			s.mu.Lock()
			entry.memberPausing--
			s.mu.Unlock()
		}()
	}
	defer s.noteAwake("paused")
	s.mu.Lock()
	var refused error
	switch {
	case entry.endingLocked():
		refused = entry.endingErrLocked()
	case entry.starting != nil:
		refused = errStarting
	}
	s.mu.Unlock()
	if refused != nil {
		return refused
	}
	caller := ctx
	ctx, unlock, lockErr := s.lockBeside(ctx, entry)
	if lockErr != nil {
		return lockErr
	}
	defer unlock()
	s.mu.Lock()
	// With no sandbox to freeze, the pause is the record's alone.
	if s.runs[run] == entry && entry.gone && entry.starting == nil && !entry.status.Terminal() && !entry.finalizing {
		if entry.personPaused {
			s.mu.Unlock()
			return fmt.Errorf("%w: session is already paused", ErrInvalidTransition)
		}
		entry.personPaused, entry.pauseNote = true, ""
		err := s.writeSidecar(entry.sidecar())
		if err != nil {
			entry.personPaused = false
		}
		workspace := entry.workspaceID
		s.mu.Unlock()
		if err != nil {
			return fmt.Errorf("record the pause: %w", err)
		}
		s.publishTimeline(caller, workspace, run, actor, events.TimelinePause, "")
		return nil
	}
	if s.runs[run] != entry || entry.containerID == "" ||
		entry.status.Terminal() || entry.destroyPending || entry.finalizing {
		s.mu.Unlock()
		return fmt.Errorf("%w: session cannot be paused in its current state", ErrInvalidTransition)
	}
	if !entry.asleepSince.IsZero() {
		s.mu.Unlock()
		return fmt.Errorf("%w: session is asleep and its container is already stopped", ErrInvalidTransition)
	}
	if err := s.hostPausedLocked(entry); err != nil {
		s.mu.Unlock()
		return err
	}
	if entry.paused {
		s.mu.Unlock()
		return fmt.Errorf("%w: session is already paused", ErrInvalidTransition)
	}
	workspace, cid, standard := entry.workspaceID, entry.containerID, entry.launchMode == domain.LaunchTUI
	s.mu.Unlock()
	if standard {
		// A frozen terminal cannot be read, so the record a message is
		// held or typed by is brought in step first.
		if _, err := s.syncTerminal(ctx, entry); err != nil {
			slog.Warn("scheduler: read the terminal before the pause", "run", run, "error", err)
		}
	}
	if s.cfg.Control != nil {
		if _, err := s.cfg.Control.RevokeRunSurfaces(string(run), func() error { s.markPausing(entry); return nil }); err != nil {
			return err
		}
	} else {
		s.markPausing(entry)
	}
	if err := s.pauseDevelopmentBrowser(ctx, run, cid); err != nil {
		s.setPaused(entry, false)
		return err
	}
	if err := s.cfg.Runtime.Pause(ctx, cid); err != nil {
		s.setPaused(entry, false)
		return errors.Join(err, s.resumeDevelopmentBrowser(context.WithoutCancel(ctx), run, cid))
	}
	// The disk guard pauses with no actor, and thaws on its own.
	s.mu.Lock()
	entry.personPaused, entry.pauseNote, entry.pausing = actor != "", "", false
	s.mu.Unlock()
	s.setPaused(entry, true)
	s.publishTimeline(caller, workspace, run, actor, events.TimelinePause, "")
	return nil
}

// markPausing records entry as paused before the runtime freezes its
// sandbox, so nothing uses it meanwhile, and as not yet confirmed.
func (s *Scheduler) markPausing(entry *supervised) {
	s.mu.Lock()
	entry.pausing = true
	s.mu.Unlock()
	s.setPaused(entry, true)
}

// confirmPauses proves frozen each sandbox whose record says paused
// without the runtime's answer, as a restart inside a pause leaves it. One
// another operation works on is left to that operation.
func (s *Scheduler) confirmPauses(ctx context.Context) {
	s.mu.Lock()
	var unproved []*supervised
	for _, e := range s.runs {
		if e.pausing {
			unproved = append(unproved, e)
		}
	}
	s.mu.Unlock()
	for _, e := range unproved {
		if !e.lifecycleMu.TryLock() {
			continue
		}
		bounded, stop := context.WithTimeout(ctx, holdRuntimeWait)
		err := s.confirmPause(bounded, e)
		stop()
		e.lifecycleMu.Unlock()
		if err != nil {
			slog.Warn("scheduler: the pause of a sandbox is not proved; trying again", "run", e.runID, "error", err)
		}
	}
}

// confirmPause proves entry's sandbox frozen when its record says paused
// without the runtime's answer: the runtime reports it frozen, or freezes
// it now. It never runs the sandbox to find out, so a pause that is
// refused stays unproved for the next try. The caller holds entry's
// lifecycle lock.
func (s *Scheduler) confirmPause(ctx context.Context, entry *supervised) error {
	s.mu.Lock()
	cid, unproved := entry.containerID, s.runs[entry.runID] == entry && entry.pausing
	// The runtime answers for the VM a helper runs in, not for the helper,
	// and a freeze of one that is frozen changes nothing.
	helper := entry.helper != nil
	s.mu.Unlock()
	if !unproved {
		return nil
	}
	if info, err := s.cfg.Runtime.Inspect(ctx, cid); helper || err != nil || !info.Paused {
		if err = s.cfg.Runtime.Pause(ctx, cid); err != nil {
			return err
		}
	}
	s.mu.Lock()
	entry.pausing = false
	s.mu.Unlock()
	s.setPaused(entry, true)
	return nil
}

var errNotPaused = fmt.Errorf("%w: session is not paused", ErrInvalidTransition)

// errNoReturn refuses to bring back a conversation Cloudfield cannot
// reopen by itself.
var errNoReturn = errors.New("the agent is not running and Cloudfield cannot bring its conversation back")

// Resume brings a run back to work: it wakes one that sleeps, thaws a paused
// one and builds a sandbox for one that has none, then starts the agent of a
// Standard session whose terminal runs a shell on the conversation the
// session records, when Cloudfield can bring that back. An agent that runs
// is left alone. An ended session reopens only through ResumeSession, whose
// caller's checks it takes.
func (s *Scheduler) Resume(ctx context.Context, run domain.RunID, actor domain.MemberID) error {
	began := time.Now()
	s.mu.Lock()
	entry := s.runs[run]
	if entry != nil {
		noteUseLocked(entry, began.UTC())
	}
	waited := entry != nil && entry.shellLocked()
	gone := entry != nil && entry.gone && !entry.status.Terminal()
	s.mu.Unlock()
	if entry == nil {
		return fmt.Errorf("%w: session has no live sandbox", ErrInvalidTransition)
	}
	if err := s.startDuringEnd(run, true); err != nil {
		return err
	}
	if gone {
		// The boot of the new sandbox starts the agent or a shell.
		return s.WakeRun(context.WithValue(ctx, resuming{}, true), run, actor)
	}
	err := s.thaw(ctx, entry, actor)
	thawed := err == nil
	if err != nil && !errors.Is(err, errNotPaused) {
		return err
	}
	if lockErr := entry.lockLifecycle(ctx); lockErr != nil {
		return lockErr
	}
	defer entry.lifecycleMu.Unlock()
	s.mu.Lock()
	standard := s.runs[run] == entry && entry.launchMode == domain.LaunchTUI && entry.spare == nil
	// This call's wake started the agent from the sandbox's disk; one that
	// exited since is not started a second time.
	booted := thawed && entry.agentStartedAt.After(began)
	s.mu.Unlock()
	if !standard || booted {
		return err
	}
	runs, syncErr := s.syncTerminal(ctx, entry)
	switch {
	case syncErr != nil && waited && !thawed:
		return fmt.Errorf("%w: %w", ErrInvalidTransition, syncErr)
	case syncErr != nil:
		return err
	case runs && waited && !thawed:
		return fmt.Errorf("%w: the agent is running", ErrInvalidTransition)
	case runs:
		return err
	}
	if startErr := s.startAgent(ctx, entry, actor, false); !thawed || !errors.Is(startErr, errNoReturn) {
		return startErr
	}
	return nil
}

// thaw wakes a sleeping run or thaws a paused one. A run that is neither
// gets errNotPaused.
func (s *Scheduler) thaw(ctx context.Context, entry *supervised, actor domain.MemberID) error {
	if err := s.checkCompute(); err != nil {
		return err
	}
	run := entry.runID
	s.mu.Lock()
	asleep := !entry.asleepSince.IsZero()
	s.mu.Unlock()
	if asleep {
		return s.WakeRun(ctx, run, actor)
	}
	caller := ctx
	ctx, unlock, lockErr := s.lockBeside(ctx, entry)
	if lockErr != nil {
		return lockErr
	}
	s.mu.Lock()
	// A sleep that held the lifecycle lock may have finished meanwhile.
	if !entry.asleepSince.IsZero() {
		s.mu.Unlock()
		unlock()
		return s.WakeRun(ctx, run, actor)
	}
	defer unlock()
	if held := s.heldForLocked(ctx, run); held != nil {
		s.mu.Unlock()
		return held
	}
	if s.runs[run] != entry || entry.containerID == "" ||
		entry.status.Terminal() || entry.destroyPending || entry.finalizing {
		s.mu.Unlock()
		return fmt.Errorf("%w: retained or terminal sessions must use Relaunch", ErrInvalidTransition)
	}
	if err := s.hostPausedLocked(entry); err != nil {
		s.mu.Unlock()
		return err
	}
	if !entry.paused {
		s.mu.Unlock()
		return errNotPaused
	}
	workspace, cid, acp, appServer := entry.workspaceID, entry.containerID, entry.acp, entry.appServer
	named, home := entry.harness == "codex" && entry.account.Login.Added(), entry.home
	member := entry.memberID
	s.mu.Unlock()
	// A frozen sandbox holds no awake session, so its thaw takes one.
	awake, err := s.admitAwake(ctx, domain.StartAsk{Run: run, Member: member, Unattended: actor == ""})
	if err != nil {
		return err
	}
	defer s.noteAwake("resumed")
	defer awake.release()
	var selected *domain.Run
	if named {
		var err error
		if selected, err = s.cfg.Store.GetRun(ctx, run); err != nil {
			return err
		}
		if err = s.checkCodexReuse(ctx, selected); err != nil {
			return err
		}
	}
	// The agent runs again only on files that hold its owner's pack; a
	// session whose files cannot be set right stays paused.
	if err := s.clearForeignPack(ctx, entry); err != nil {
		return fmt.Errorf("the session stays paused: %w", err)
	}
	if !acp {
		if err := s.packStandardSurviving(ctx, entry); err != nil {
			return fmt.Errorf("the session stays paused: %w", err)
		}
	}
	if err := s.cfg.Runtime.Resume(ctx, cid); err != nil {
		return err
	}
	if named {
		if err := s.checkMountedCodex(ctx, selected, cid, home); err != nil {
			return errors.Join(err, s.cfg.Runtime.Pause(context.WithoutCancel(ctx), cid))
		}
	}
	if err := s.resumeDevelopmentBrowser(ctx, run, cid); err != nil {
		return errors.Join(err, s.cfg.Runtime.Pause(context.WithoutCancel(ctx), cid))
	}
	s.mu.Lock()
	entry.resuming = acp
	s.mu.Unlock()
	s.setPaused(entry, false)
	// The limit of the steps to here does not cut short what records and
	// tells of a resume that is done.
	ctx = caller
	s.mu.Lock()
	if strings.HasPrefix(entry.reason, domain.DiskLimitReasonPrefix) {
		if err := s.endServerReasonLocked(ctx, entry); err != nil {
			slog.Warn("scheduler: take a resumed session off its disk limit's reason", "run", run, "error", err)
		}
	}
	s.mu.Unlock()
	s.helperEndsDue(ctx, run)
	terminalsErr := s.RecoverDevelopmentTerminals(ctx, run)
	var packErr error
	if acp {
		packErr = s.acp.resumeAfterPause(ctx, entry)
		s.mu.Lock()
		entry.resuming = false
		s.mu.Unlock()
	}
	if appServer {
		s.appServer.resumeAfterPause(entry)
	}
	// An admin's resume of a held session shows as resumed once it has
	// ended the hold.
	if _, held := s.OperatorHold(run); !held {
		s.publishTimeline(ctx, workspace, run, actor, events.TimelineResume, "")
	}
	if terminalsErr != nil {
		terminalsErr = fmt.Errorf("the session resumed, but its terminals were not recovered: %w", terminalsErr)
	}
	if packErr != nil {
		packErr = fmt.Errorf("the session resumed, but its context pack was not recorded as not given: %w", packErr)
	}
	return errors.Join(terminalsErr, packErr)
}

func (s *Scheduler) setPaused(entry *supervised, paused bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry.paused = paused
	if !paused {
		entry.personPaused, entry.pausing = false, false
		entry.quietFrom = time.Now().UTC()
		entry.diskHeld, entry.diskOverrunFrom = false, 0
		// The resume retries the wake its mail is owed.
		entry.parkedSince, entry.owedWake = entry.quietFrom, ""
	}
	if s.runs[entry.runID] != entry {
		// Finalized concurrently: the sidecar is gone and must stay gone.
		return
	}
	if err := s.writeSidecar(entry.sidecar()); err != nil {
		slog.Warn("scheduler: persist paused flag", "run", entry.runID, "error", err)
	}
}

// Paused reports a frozen container, or a session a person paused that has
// no sandbox; a sleeping one is asleep instead.
func (s *Scheduler) Paused(run domain.RunID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pausedLocked(run)
}

// pausedLocked is Paused for a caller that holds s.mu.
func (s *Scheduler) pausedLocked(run domain.RunID) bool {
	entry := s.runs[run]
	if entry == nil {
		return false
	}
	if _, held := s.operatorHolds[run]; held {
		return true
	}
	if entry.gone || entry.releasingLocked() {
		return entry.personPaused
	}
	return entry.pausedAwake()
}

// pausedAwake reports a frozen sandbox; the caller holds s.mu.
func (e *supervised) pausedAwake() bool {
	return e.paused && e.asleepSince.IsZero() && !e.gone
}

// Cause is what chose activity for the live run, empty for an unknown or
// finished run or one whose activity has since changed.
func (s *Scheduler) Cause(run domain.RunID, activity domain.RunActivity) events.RunStatusCause {
	s.mu.Lock()
	defer s.mu.Unlock()
	if entry := s.runs[run]; entry != nil && entry.activity == activity {
		return entry.cause
	}
	return ""
}

// errWaitsInTerminal refuses a person's message while the agent's terminal
// shows a request the message would answer.
var errWaitsInTerminal = fmt.Errorf("%w: the agent is waiting for an answer in its terminal; answer it there, then send the message again", domain.ErrPromptNotSent)

// ErrMoving refuses a message to a session moving to another account or
// login.
var ErrMoving = errors.New("scheduler: the session is moving")

// Inject delivers a steering message to the live run's agent through its
// driver; the tui driver ends it with the harness's submit sequence so the
// text reaches the agent's conversation rather than sitting in its input box.
func (s *Scheduler) Inject(ctx context.Context, run domain.RunID, actor domain.MemberID, prompt domain.AgentPrompt, steer bool, delivered func(error)) (string, error) {
	sent := time.Now().UTC()
	s.mu.Lock()
	entry := s.runs[run]
	// A message sent again after a restart was a use when it was first sent.
	if entry != nil && !collab.Redelivered(ctx) {
		noteUseLocked(entry, time.Now().UTC())
	}
	if entry != nil && entry.switching != "" {
		s.mu.Unlock()
		return "", fmt.Errorf("%w: %w; send the message when it finishes", ptyhost.ErrNoSession, ErrSwitching)
	}
	// The agent a move replaces would take the message, and the move would
	// stop it mid-turn.
	if entry != nil && entry.moving {
		s.mu.Unlock()
		return "", s.movingError(ctx, run)
	}
	live := entry != nil && (entry.status == domain.RunRunning || entry.status == domain.RunNeedsAttention)
	// A shell takes no message, and none wakes the sandbox it runs in. A
	// session with no sandbox keeps one for the agent its next sandbox
	// starts; the sender's call starts that sandbox, not the message. A
	// release starts one once it is done.
	if live && (entry.gone || entry.shellLocked() || entry.releasingLocked()) {
		if entry.releasingLocked() {
			if err := s.recordStartAfterLocked(entry, false); err != nil {
				s.mu.Unlock()
				return "", fmt.Errorf("%w: %w", domain.ErrPromptNotSent, err)
			}
		}
		s.mu.Unlock()
		if held, err := s.holdPrompt(ctx, entry, actor, prompt, steer, delivered); held || err != nil {
			if err == nil {
				s.promptTaken(run, sent)
			}
			return acphost.OutcomeQueued, err
		}
		// The agent started meanwhile.
		return s.Inject(ctx, run, actor, prompt, steer, delivered)
	}
	// A terminal showing a dialog takes the typed message as its answer.
	if entry != nil && !entry.acp && len(entry.pendingInputs) != 0 && !entry.status.Terminal() {
		s.mu.Unlock()
		return "", errWaitsInTerminal
	}
	if live {
		workspace := entry.workspaceID
		s.mu.Unlock()
		outcome, err := s.injectLive(ctx, entry, workspace, actor, prompt, steer, delivered)
		if err == nil {
			s.promptTaken(run, sent)
			// Nothing else tells when a Standard agent has a typed message.
			if entry.launchMode == domain.LaunchTUI {
				s.mu.Lock()
				if sent.After(entry.injectedAt) {
					entry.injectedAt = sent
				}
				s.mu.Unlock()
				if reopenErr := s.Reopen(run, sent); reopenErr != nil {
					slog.Warn("scheduler: a member's message reached the agent", "run", run, "error", reopenErr)
				}
			}
		}
		return outcome, err
	}
	s.mu.Unlock()

	_, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return "", fmt.Errorf("%w: %w", domain.ErrPromptNotSent, err)
	}
	return "", fmt.Errorf("%w: inject requires a running or needs-attention session", ptyhost.ErrNoSession)
}

// MessageWakes reports whether Inject would wait for run to wake: it
// sleeps, falls asleep or wakes, and Inject does not hold the message or
// refuse it instead. Inject runs within the run's control admission, which
// a wake must not hold, so its caller wakes such a run first.
func (s *Scheduler) MessageWakes(run domain.RunID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.runs[run]
	return entry != nil && (entry.status == domain.RunRunning || entry.status == domain.RunNeedsAttention) &&
		!entry.gone && !entry.shellLocked() && !entry.endingLocked() &&
		(entry.sleeping || !entry.asleepSince.IsZero() || entry.waking != nil)
}

// movingError refuses a message to run, which a move holds.
func (s *Scheduler) movingError(ctx context.Context, run domain.RunID) error {
	var to domain.MemberID
	s.mu.Lock()
	if entry := s.runs[run]; entry != nil && entry.accountSwap != nil {
		to = entry.accountSwap.To
	}
	s.mu.Unlock()
	// Members of a move where nobody keeps added logins never see the word.
	where := "another account"
	if r, err := s.cfg.Store.GetRun(ctx, run); err == nil {
		for _, member := range []domain.MemberID{r.MemberID, r.HomeMember(), r.AccountMember(), to} {
			if logins, listErr := s.cfg.Store.ListAgentLogins(ctx, member, r.Harness); member != "" && listErr == nil && len(logins) > 0 {
				where += " or login"
				break
			}
		}
	}
	return fmt.Errorf("%w: %w to %s; send the message when it finishes", ptyhost.ErrNoSession, ErrMoving, where)
}

const steerRecordTimeout = 10 * time.Second

func (s *Scheduler) injectLive(ctx context.Context, entry *supervised, workspace domain.WorkspaceID, actor domain.MemberID, prompt domain.AgentPrompt, steer bool, delivered func(error)) (string, error) {
	run := entry.runID
	awake, err := s.holdAwake(ctx, run)
	if err != nil {
		return "", fmt.Errorf("%w: %w", domain.ErrPromptNotSent, err)
	}
	defer awake()
	// A failure before the driver has the prompt is one before the agent
	// does.
	m, err := s.cfg.Store.GetMember(ctx, actor)
	if err != nil {
		return "", fmt.Errorf("%w: %w", domain.ErrPromptNotSent, err)
	}
	r, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return "", fmt.Errorf("%w: %w", domain.ErrPromptNotSent, err)
	}
	// A Codex message held before a restart, and credited then, is held
	// again until the wait that began at the agent's start ends.
	if collab.Redelivered(ctx) && s.codexWaits(run) {
		s.park(parkedPrompt{ctx: context.WithoutCancel(ctx), run: r, member: m, prompt: prompt, steer: steer, delivered: delivered}, func() bool { return true })
		s.unpark(run)
		return acphost.OutcomeQueued, nil
	}
	// Before the hand-off: after it, the snapshot would hold the agent's
	// first edits in answer too.
	s.cfg.Git.SnapshotNow(ctx, run)
	outcome, err := s.entryDriver(entry).Deliver(ctx, r, m, prompt, steer, delivered)
	if err != nil {
		return "", err
	}
	s.creditSteer(ctx, workspace, run, actor, prompt)
	return outcome, nil
}

// creditSteer records a message the server took for run's agent. The agent
// has it or the server holds it, so crediting the steerer must not depend
// on the caller staying connected.
func (s *Scheduler) creditSteer(ctx context.Context, workspace domain.WorkspaceID, run domain.RunID, actor domain.MemberID, prompt domain.AgentPrompt) {
	recordCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), steerRecordTimeout)
	defer cancel()
	s.publish(recordCtx, events.Event{WorkspaceID: workspace, RunID: run, ActorID: actor,
		Payload: events.TimelinePayload{Kind: events.TimelineSteer, Message: prompt.Text, Via: prompt.Via}})
	s.RecordSteer(recordCtx, run, actor)
}

// holdPrompt keeps a person's prompt for a session with no sandbox, or a
// Standard one whose agent is not running, until its agent can take it,
// without waking or starting a sandbox, and reports whether it did.
func (s *Scheduler) holdPrompt(ctx context.Context, entry *supervised, actor domain.MemberID, prompt domain.AgentPrompt, steer bool, delivered func(error)) (bool, error) {
	m, err := s.cfg.Store.GetMember(ctx, actor)
	if err != nil {
		return false, fmt.Errorf("%w: %w", domain.ErrPromptNotSent, err)
	}
	r, err := s.cfg.Store.GetRun(ctx, entry.runID)
	if err != nil {
		return false, fmt.Errorf("%w: %w", domain.ErrPromptNotSent, err)
	}
	s.cfg.Git.SnapshotNow(ctx, r.ID)
	p := parkedPrompt{ctx: context.WithoutCancel(ctx), run: r, member: m, prompt: prompt, steer: steer, delivered: delivered}
	if !s.park(p, func() bool { return s.awaits(r.ID) != "" }) {
		return false, nil
	}
	if !collab.Redelivered(ctx) {
		s.creditSteer(ctx, r.WorkspaceID, r.ID, actor, prompt)
	}
	return true, nil
}

// persistRetainedSidecar makes both the sidecar contents and its directory
// entry durable. CloseRun calls it before writing the terminal row, so a
// reboot can never see the retained promise without the ownership marker.
func (s *Scheduler) persistRetainedSidecar(sc sidecar) error {
	if err := s.writeSidecar(sc); err != nil {
		return fmt.Errorf("scheduler: persist retained close: %w", err)
	}
	if err := fsyncDir(s.cfg.StateDir); err != nil {
		return fmt.Errorf("scheduler: persist retained close: %w", err)
	}
	return nil
}

// CloseRun resolves a run's outcome on a human's say-so: the end job saves
// its work and removes its sandbox.
func (s *Scheduler) CloseRun(ctx context.Context, run domain.RunID, actor domain.MemberID, outcome domain.RunStatus) error {
	return s.closeByMember(ctx, run, humanClose(outcome, actor))
}

func (s *Scheduler) closeByMember(ctx context.Context, run domain.RunID, spec closeSpec) error {
	if spec.outcome != domain.RunMerged && spec.outcome != domain.RunAbandoned {
		return fmt.Errorf("%w: close outcome must be merged or abandoned, got %q", ErrInvalidTransition, spec.outcome)
	}
	if err := s.closeRun(ctx, run, spec); err != nil {
		return err
	}
	return s.dismissFinished(ctx, run, spec.actor)
}

// closeRefusalLocked refuses a close its spec's allowed or confirmed
// refuses, and an awaiting close of a run that is neither live with its review one of spec.awaiting nor already
// completed, as by a concurrent complete, whose acceptance setReview checks.
// The caller holds s.mu, under which setReview moves the review, and the
// run's lifecycle lock when it has an owner, under which Relaunch reopens it.
func (s *Scheduler) closeRefusalLocked(ctx context.Context, run domain.RunID, spec closeSpec) error {
	if spec.allowed != nil {
		if err := spec.allowed(); err != nil {
			return err
		}
	}
	if spec.confirmed != nil {
		if err := spec.confirmed(s.pausedLocked(run)); err != nil {
			return err
		}
	}
	if spec.awaiting == nil {
		return nil
	}
	current, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return err
	}
	if current.Status == domain.RunCompleted {
		return nil
	}
	if !current.Status.Live() || !slices.Contains(spec.awaiting, current.Review) {
		return fmt.Errorf("%w: session %s", ErrReviewNotReported, run)
	}
	return nil
}

// closeRun is every way a session is closed: one with a record through the
// end job, one with none by a status write.
func (s *Scheduler) closeRun(ctx context.Context, run domain.RunID, spec closeSpec) error {
	outcome, actor := spec.outcome, spec.actor
	ctx = s.answering(ctx)
	if err := s.closeOnRemovedMachine(ctx, run, &spec); err != nil {
		return err
	}

	s.mu.Lock()
	if pending := s.pending[run]; pending != nil {
		s.mu.Unlock()
		return fmt.Errorf("%w: session %s is still provisioning", ErrInvalidTransition, run)
	}
	entry := s.runs[run]
	s.mu.Unlock()
	if entry == nil {
		// The hold is let go before an owner adopted here is locked.
		heldCtx, release, err := s.holdRun(ctx, run)
		if err != nil {
			return err
		}
		defer release()
		// Recovery deliberately leaves an inconclusive active probe
		// unsupervised. Before closing such a row, reconcile its durable
		// sidecar so a live harness cannot keep mutating the checkout after
		// the terminal status is published.
		r, err := s.cfg.Store.GetRun(heldCtx, run)
		if err != nil {
			return err
		}
		if r.Status == domain.RunQueued {
			return fmt.Errorf("%w: session %s is still provisioning", ErrInvalidTransition, run)
		}
		sc, serr := s.readSidecar(run)
		if serr != nil && !os.IsNotExist(serr) {
			return fmt.Errorf("scheduler: reconcile close sidecar: %w", serr)
		}
		if serr == nil && sc.EvidencePending && sc.ContainerID == "" {
			identity := sc.EvidenceIdentity
			if resolveErr := s.resolveEvidencePending(heldCtx, run, r.Status, identity); resolveErr != nil {
				logEvidenceFailure(run, resolveErr)
				return resolveErr
			}
			sc.EvidencePending = false
		}
		if serr == nil && sc.ContainerID != "" {
			if sc.RunID != "" && sc.RunID != string(run) {
				return fmt.Errorf("scheduler: reconcile close sidecar: session ID mismatch")
			}
			if r.Status.Terminal() {
				// An ended session's sandbox goes with its end.
				s.mu.Lock()
				if entry = s.runs[run]; entry == nil {
					entry = s.adoptEnding(r, sc)
				}
				s.mu.Unlock()
			} else if entry = s.adoptLiveSidecar(r, sc); entry != nil {
				// A single Wait owner is required even though recovery's
				// short probe did not establish liveness.
				s.startSupervision(entry)
			}
		}
		if entry == nil {
			// No durable container owner exists, so this is an ordinary
			// unsupervised terminal transition.
			if r.Status == outcome {
				return nil
			}
			s.mu.Lock()
			err = s.closeRefusalLocked(heldCtx, run, spec)
			if err == nil {
				err = s.transitionOutcomeLocked(heldCtx, run, r.WorkspaceID, r.Status, outcome, "closed", actor, spec.cause())
			}
			s.mu.Unlock()
			if err != nil {
				return err
			}
			spec.written()
			identity := r.LastCommit
			if sc.EvidenceIdentity != "" {
				identity = sc.EvidenceIdentity
			}
			if identity == "" {
				identity = "none"
			}
			if captureErr := s.captureFinishEvidence(heldCtx, run, outcome, identity); captureErr != nil {
				logEvidenceFailure(run, captureErr)
				s.persistEvidencePending(run, identity, captureErr)
				return captureErr
			}
			return nil
		}
		release()
	}

	if spec.allowed != nil {
		if err := spec.allowed(); err != nil {
			return err
		}
	}
	defer s.stopStart(entry)()
	s.mu.Lock()
	reopened := entry.endedBefore != nil
	s.mu.Unlock()
	if reopened {
		if done, err := s.closeAsBefore(ctx, entry, spec); done {
			return err
		}
	}
	if handled, err := s.relabelEnded(ctx, entry, spec); handled {
		return err
	}
	intent := endIntent{Outcome: outcome, Reason: spec.reason, Actor: actor, Cause: spec.cause(), Note: spec.note, Accept: spec.accept, Prefix: commitPrefix(outcome)}
	done, err := s.startEnd(entry, intent, func() error {
		if entry.status == domain.RunProvisioning {
			return fmt.Errorf("%w: session %s is still provisioning", ErrInvalidTransition, run)
		}
		return s.closeRefusalLocked(ctx, run, spec)
	})
	if errors.Is(err, errRecordGone) {
		return s.closeRun(ctx, run, spec)
	}
	if errors.Is(err, errEnding) {
		s.mu.Lock()
		end, current, ended := entry.end, s.runs[run] == entry, entry.status.Terminal()
		s.mu.Unlock()
		switch {
		case !current || end != nil && ended:
			return s.closeRun(ctx, run, spec)
		case end != nil && end.Outcome == outcome && !spec.accept:
			return nil
		case end != nil:
			return fmt.Errorf("%w; it ends %s: close it as %s once it has ended", err, end.Outcome, outcome)
		}
	}
	if err != nil {
		return err
	}
	if spec.ending != nil {
		*spec.ending = true
	}
	s.waitEnd(ctx, done)
	return nil
}

// relabelEnded writes spec's outcome on entry's session, and reports
// whether it did, once its end has written the status: the removal of its
// sandbox goes on.
func (s *Scheduler) relabelEnded(ctx context.Context, entry *supervised, spec closeSpec) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.runs[entry.runID] != entry || entry.end == nil || !entry.status.Terminal() {
		return false, nil
	}
	if err := s.closeRefusalLocked(ctx, entry.runID, spec); err != nil {
		return true, err
	}
	// The end writes the outcome it records whenever it runs again.
	recorded, end := entry.end, *entry.end
	end.Outcome, end.Reason, end.Actor, end.Cause, end.Note, end.Accept, end.Prefix = spec.outcome, spec.reason, spec.actor, spec.cause(), "", false, commitPrefix(spec.outcome)
	entry.end = &end
	if err := s.writeSidecar(entry.sidecar()); err != nil {
		entry.end = recorded
		return true, fmt.Errorf("scheduler: record the close of session %s: %w", entry.runID, err)
	}
	if entry.status != spec.outcome {
		if err := s.transitionOutcomeLocked(ctx, entry.runID, entry.workspaceID, entry.status, spec.outcome, spec.reason, spec.actor, spec.cause()); err != nil {
			return true, err
		}
	}
	spec.written()
	return true, nil
}
