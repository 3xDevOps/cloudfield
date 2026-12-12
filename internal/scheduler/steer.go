package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/collab"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/ptyhost"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

func (s *Scheduler) Kill(ctx context.Context, run domain.RunID, actor domain.MemberID) error {
	return s.kill(ctx, run, actor, "", nil)
}

// StopForParent stops a child run on its parent's say-so. The child ends
// completed with a reason naming the parent, not as an abandoned failure.
// The stop may wait for the child's other operations or its git work, so
// attached is asked before the child's final commit and again just before
// the child is stopped, and its error refuses the stop.
func (s *Scheduler) StopForParent(ctx context.Context, run, parent domain.RunID, attached func() error) error {
	return s.kill(ctx, run, "", parent, attached)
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
	s.mu.Lock()
	entry := s.runs[run]
	if entry == nil {
		if pending := s.pending[run]; pending != nil {
			err := requestPendingKillLocked(pending, actor, by, allowed)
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
	if err := s.lockToEnd(ctx, entry, actor, ""); err != nil {
		return err
	}
	defer entry.lifecycleMu.Unlock()
	ctx, release, err := s.holdRun(ctx, run)
	if err != nil {
		return err
	}
	defer release()
	if allowed != nil {
		if err := allowed(); err != nil {
			return err
		}
	}
	s.mu.Lock()
	if s.runs[run] != entry {
		s.mu.Unlock()
		release()
		return s.killUnsupervised(ctx, run, actor, by, allowed)
	}
	if entry.destroyPending {
		s.mu.Unlock()
		return s.retryDestroyPendingLocked(ctx, entry)
	}
	if entry.status.Terminal() {
		retained := entry.retained
		s.mu.Unlock()
		if retained {
			if err := s.expireRetainedLocked(ctx, entry, actor); err != nil {
				return err
			}
		}
		return s.dismissFinished(ctx, run, actor)
	}
	if !entry.killRequested || entry.killAllowed != nil {
		entry.killAllowed, entry.killActor, entry.killBy = allowed, actor, by
	}
	entry.killRequested = true
	entry.stopping = true
	defer func() {
		s.mu.Lock()
		entry.stopping = false
		s.mu.Unlock()
	}()
	workspace, cid, spare := entry.workspaceID, entry.containerID, entry.spare != nil
	// A move between containers fails on the stop without a launch step
	// that shows it, so the stop shows now and stands.
	moveShows := cid == "" && entry.moving && !entry.killShown
	if moveShows {
		entry.killAllowed = nil
		entry.killShown = true
	}
	if err := s.writeSidecar(entry.sidecar()); err != nil {
		slog.Warn("scheduler: persist kill flag", "run", run, "error", err)
	}
	s.mu.Unlock()
	if moveShows {
		s.publishTimeline(ctx, workspace, run, actor, events.TimelineKill, "")
	}
	// No container yet (still provisioning): the provisioning checkpoints
	// see killRequested and abort, and the one that ends the launch shows
	// the stop. Not-found means the desired state is gone.
	if cid != "" {
		// Nothing of a spare is kept, so its sandbox ends without a word
		// from its guest, whose vCPUs are stopped while it waits.
		if ender, ok := s.cfg.Runtime.(runtime.EndRuntime); ok && spare {
			if err := ender.End(ctx, cid); err != nil && !errors.Is(err, runtime.ErrNotFound) {
				return err
			}
		}
		if err := s.endAsleepVM(ctx, entry); err != nil {
			return err
		}
		if err := s.prepareDevelopmentClose(ctx, run); err != nil {
			return err
		}
		if err := s.cfg.Runtime.Stop(ctx, cid, s.cfg.StopGrace); err != nil && !errors.Is(err, runtime.ErrNotFound) {
			return err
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
	}
	s.finalizeAsleep(entry, 137)
	return nil
}

// requestPendingKillLocked records a stop for a launch still being admitted,
// unless allowed refuses it. The caller holds s.mu.
func requestPendingKillLocked(pending *pendingRun, actor domain.MemberID, by domain.RunID, allowed func() error) error {
	if allowed != nil {
		if err := allowed(); err != nil {
			return err
		}
	}
	if !pending.killRequested || pending.killAllowed != nil {
		pending.killAllowed, pending.killActor, pending.killBy = allowed, actor, by
	}
	pending.killRequested = true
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
		if os.IsNotExist(readErr) {
			return false, nil
		}
		return false, fmt.Errorf("scheduler: recheck destroy-pending sidecar: %w", readErr)
	}
	if current.DestroyPending {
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
	if elsewhere(r) {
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
		err = requestPendingKillLocked(pending, actor, by, allowed)
		s.mu.Unlock()
		return err
	}
	s.mu.Unlock()

	if r.Status.Terminal() {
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
		err = requestPendingKillLocked(pending, actor, by, allowed)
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
	s.touchRunCache(r.HomeMember())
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
	var workspace domain.WorkspaceID
	for {
		s.mu.Lock()
		entry := s.runs[run]
		pending := s.pending[run]
		pendingDestroy := entry != nil && entry.destroyPending
		terminal := entry != nil && entry.status.Terminal()
		retained := entry != nil && entry.retained
		var done, kept <-chan struct{}
		if entry != nil {
			done = entry.done
			workspace = entry.workspaceID
			if entry.kept == nil {
				entry.kept = make(chan struct{})
			}
			kept = entry.kept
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
			if retained {
				if err := s.deleteUncaptured(entry, s.expireRetained(ctx, entry)); err != nil {
					return "", err
				}
				continue
			}
			if !terminal {
				if err := s.Kill(ctx, run, actor); err != nil {
					return "", err
				}
			}
			if done != nil {
				// An exit whose capture fails keeps the sandbox instead of
				// releasing it.
				select {
				case <-done:
				case <-kept:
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
		retainedEntry, retry, err := s.reconcileRetainedSidecarForDelete(ctx, run)
		if err != nil {
			return "", err
		}
		if retry {
			continue
		}
		if retainedEntry != nil {
			if err := s.deleteUncaptured(retainedEntry, s.expireRetained(ctx, retainedEntry)); err != nil {
				return "", err
			}
			continue
		}
		break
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
		if err := s.cfg.PTY.RemoveRunTranscripts(cleanupCtx, run); err != nil {
			return fmt.Errorf("scheduler: delete session transcripts: %w", err)
		}
		if err := os.Remove(s.sidecarPath(run)); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("scheduler: delete session sidecar: %w", err)
		}
		if err := s.removeVMDatabases(run); err != nil {
			return err
		}
		r, err := s.cfg.Store.GetRun(cleanupCtx, run)
		if err != nil {
			return fmt.Errorf("scheduler: read session %s before deleting its conversation: %w", run, err)
		}
		profile, _ := harness.Lookup(r.Harness)
		// An isolated session's agent wrote a throwaway copy of the home, so
		// the id it reported names nothing there that is its own.
		if id := r.HarnessSessionID; s.cfg.Homes != nil && r.Permission != domain.PermissionIsolated && len(profile.ConversationFiles) > 0 && domain.ValidAgentSessionID(id) {
			// A CLI's picker can open one session's conversation in another.
			shared, err := s.cfg.Store.AgentSessionRecordedElsewhere(cleanupCtx, run, id)
			if err != nil {
				return fmt.Errorf("scheduler: delete the session's conversation: %w", err)
			}
			if !shared {
				home := r.HomeMember()
				// As loginMounts: on Docker the account owner's whole omp
				// directory, conversations included, is mounted over the
				// launcher's.
				if profile.LoginBroker && s.ompFront == nil && !r.AccountLogin.Added() {
					home = r.AccountMember()
				}
				if r.Harness == "codex" && r.AccountLogin.Added() {
					if s.cfg.Logins == nil {
						return ErrNoAddedLogins
					}
					err = s.cfg.Logins.RemoveConversation(r.Account(), profile, id, r.CreatedAt)
				} else {
					err = s.cfg.Homes.RemoveConversation(home, profile, id, r.CreatedAt)
				}
				if err != nil {
					return fmt.Errorf("scheduler: delete the session's conversation: %w", err)
				}
			}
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
	s.mu.Unlock()
	return workspace, nil
}

// reconcileRetainedSidecarForDelete atomically checks for a concurrently
// installed owner and adopts a durable retained or destroy-pending sidecar
// when no owner exists. Destroy-pending ownership is returned with pending
// precedence so callers retry physical cleanup rather than retained expiry.
// The adopted entry is deliberately not given a Wait owner: DeleteRun owns
// the lifecycle until destruction is confirmed.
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
		mode == "" || (!sc.Retained && sc.RetainedUntil == nil) {
		s.mu.Unlock()
		return nil, false, nil
	}
	entry := s.entryFromSidecar(current, sc)
	entry.retained = true
	s.runs[run] = entry
	s.syncRunUserReservationsLocked()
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
	s.mu.Lock()
	starting := entry.starting != nil
	s.mu.Unlock()
	if starting {
		return errStarting
	}
	if err := entry.lockLifecycle(ctx); err != nil {
		return err
	}
	defer entry.lifecycleMu.Unlock()
	s.mu.Lock()
	// With no sandbox to freeze, the pause is the record's alone.
	if s.runs[run] == entry && entry.gone && entry.starting == nil && !entry.status.Terminal() && !entry.finalizing {
		if entry.personPaused {
			s.mu.Unlock()
			return fmt.Errorf("%w: session is already paused", ErrInvalidTransition)
		}
		entry.personPaused = true
		err := s.writeSidecar(entry.sidecar())
		if err != nil {
			entry.personPaused = false
		}
		workspace := entry.workspaceID
		s.mu.Unlock()
		if err != nil {
			return fmt.Errorf("record the pause: %w", err)
		}
		s.publishTimeline(ctx, workspace, run, actor, events.TimelinePause, "")
		return nil
	}
	if s.runs[run] != entry || entry.containerID == "" ||
		entry.status.Terminal() || entry.retained || entry.destroyPending || entry.finalizing {
		s.mu.Unlock()
		return fmt.Errorf("%w: session cannot be paused in its current state", ErrInvalidTransition)
	}
	if !entry.asleepSince.IsZero() {
		s.mu.Unlock()
		return fmt.Errorf("%w: session is asleep and its container is already stopped", ErrInvalidTransition)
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
		if _, err := s.cfg.Control.RevokeRunSurfaces(string(run), func() error { s.setPaused(entry, true); return nil }); err != nil {
			return err
		}
	} else {
		s.setPaused(entry, true)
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
	entry.personPaused = actor != ""
	s.mu.Unlock()
	s.setPaused(entry, true)
	s.publishTimeline(ctx, workspace, run, actor, events.TimelinePause, "")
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
	waited := entry != nil && entry.shellLocked()
	gone := entry != nil && entry.gone && !entry.status.Terminal()
	s.mu.Unlock()
	if entry == nil {
		return fmt.Errorf("%w: session has no live sandbox", ErrInvalidTransition)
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
	run := entry.runID
	s.mu.Lock()
	asleep := !entry.asleepSince.IsZero() && !entry.retained
	s.mu.Unlock()
	if asleep {
		return s.WakeRun(ctx, run, actor)
	}
	if err := entry.lockLifecycle(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	// A sleep that held the lifecycle lock may have finished meanwhile.
	if !entry.asleepSince.IsZero() && !entry.retained {
		s.mu.Unlock()
		entry.lifecycleMu.Unlock()
		return s.WakeRun(ctx, run, actor)
	}
	defer entry.lifecycleMu.Unlock()
	if s.runs[run] != entry || entry.containerID == "" ||
		entry.status.Terminal() || entry.retained || entry.destroyPending || entry.finalizing {
		s.mu.Unlock()
		return fmt.Errorf("%w: retained or terminal sessions must use Relaunch", ErrInvalidTransition)
	}
	if !entry.paused {
		s.mu.Unlock()
		return errNotPaused
	}
	workspace, cid, acp, appServer := entry.workspaceID, entry.containerID, entry.acp, entry.appServer
	named, home := entry.harness == "codex" && entry.account.Login.Added(), entry.home
	s.mu.Unlock()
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
	s.publishTimeline(ctx, workspace, run, actor, events.TimelineResume, "")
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
		entry.personPaused = false
		entry.quietFrom = time.Now().UTC()
		entry.diskHeld = false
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
	entry := s.runs[run]
	return entry != nil && (entry.pausedAwake() || entry.gone && entry.personPaused)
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

// ErrMoving refuses a message to a session moving to another account or
// login.
var ErrMoving = errors.New("scheduler: the session is moving")

// Inject delivers a steering message to the live run's agent through its
// driver; the tui driver ends it with the harness's submit sequence so the
// text reaches the agent's conversation rather than sitting in its input box.
func (s *Scheduler) Inject(ctx context.Context, run domain.RunID, actor domain.MemberID, prompt domain.AgentPrompt, steer bool, delivered func(error)) (string, error) {
	s.mu.Lock()
	entry := s.runs[run]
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
	// starts; the sender's call starts that sandbox, not the message.
	if live && (entry.gone || entry.shellLocked()) {
		s.mu.Unlock()
		if held, err := s.holdPrompt(ctx, entry, actor, prompt, steer, delivered); held || err != nil {
			return acphost.OutcomeQueued, err
		}
		// The agent started meanwhile.
		return s.Inject(ctx, run, actor, prompt, steer, delivered)
	}
	// A terminal showing a dialog takes the typed message as its answer.
	if entry != nil && !entry.acp && len(entry.pendingInputs) != 0 && !entry.status.Terminal() {
		s.mu.Unlock()
		return "", fmt.Errorf("%w: the agent is waiting for an answer in its terminal; answer it there, then send the message again", domain.ErrPromptNotSent)
	}
	if live {
		workspace := entry.workspaceID
		s.mu.Unlock()
		return s.injectLive(ctx, entry, workspace, actor, prompt, steer, delivered)
	}
	s.mu.Unlock()

	_, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return "", fmt.Errorf("%w: %w", domain.ErrPromptNotSent, err)
	}
	return "", fmt.Errorf("%w: inject requires a running or needs-attention session", ptyhost.ErrNoSession)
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
	// The run stops waiting before the prompt reaches it, so a condition it
	// registers in answer stays.
	if err = s.endRunWaits(ctx, run, "a person sent a new prompt"); err != nil {
		return "", fmt.Errorf("%w: %w", domain.ErrPromptNotSent, err)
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

// CloseRun resolves a run's outcome on a human's say-so. Live TUI runs are
// detached, paused, committed, published, and retained in their exact
// container; ordinary headless runs stop immediately.
func (s *Scheduler) CloseRun(ctx context.Context, run domain.RunID, actor domain.MemberID, outcome domain.RunStatus) error {
	return s.closeByMember(ctx, run, humanClose(outcome, actor))
}

func (s *Scheduler) CloseMergedReview(ctx context.Context, run *domain.Run, actor domain.MemberID, clean func(context.Context, domain.RunID, string) (bool, error)) error {
	spec := humanClose(domain.RunMerged, actor)
	spec.mergedReview = run
	spec.cleanCheckout = clean
	return s.closeByMember(ctx, run.ID, spec)
}

// CloseRunAnyway is CloseRun for a person shown bootError, the session's
// cleanup error naming a failed boot of its stopped VM to commit its work,
// or a sleeping session's loadErr. While the session still holds that
// error, the close gives the capture up without booting again
// (giveUpCapture), or discards the saved memory it could not load, and
// goes ahead; otherwise it is CloseRun.
func (s *Scheduler) CloseRunAnyway(ctx context.Context, run domain.RunID, actor domain.MemberID, outcome domain.RunStatus, bootError string) error {
	spec := humanClose(outcome, actor)
	spec.acknowledged = bootError
	return s.closeByMember(ctx, run, spec)
}

// closesOverBootError reports that a close acknowledging e's cleanup error
// gives the capture up: a kept sandbox whose VM failed to boot to commit its
// work, and whose removal is not pending. Caller holds Scheduler.mu.
func (e *supervised) closesOverBootError() bool {
	return e.retained && !e.destroyPending && strings.HasPrefix(e.cleanupError, domain.WorkNotCapturedPrefix)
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

// closeRefusalLocked refuses a close its spec's allowed refuses, and a
// reportedOnly close of a run that is
// neither live with its reported success awaiting review nor already
// completed, as by a concurrent complete, whose acceptance setReview checks.
// The caller holds s.mu, under which setReview moves the review, and the
// run's lifecycle lock when it has an owner, under which Relaunch reopens it.
func (s *Scheduler) closeRefusalLocked(ctx context.Context, run domain.RunID, spec closeSpec) error {
	if spec.allowed != nil {
		if err := spec.allowed(); err != nil {
			return err
		}
	}
	if expected := spec.mergedReview; expected != nil {
		current, err := s.cfg.Store.GetRun(ctx, run)
		if err != nil {
			return err
		}
		if !current.Status.Live() || !current.AwaitsReview(false) || current.Review != expected.Review ||
			current.NeedKey() != expected.NeedKey() || current.MemberID != expected.MemberID ||
			current.Protected || current.AdoptionNeeded || current.LastCommit != expected.LastCommit ||
			len(current.Extras) != 0 {
			return ErrReviewNotReported
		}
		return nil
	}
	if !spec.reportedOnly {
		return nil
	}
	current, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return err
	}
	if current.Status == domain.RunCompleted {
		return nil
	}
	if !current.Status.Live() || current.Review != domain.ReviewReady {
		return fmt.Errorf("%w: session %s", ErrReviewNotReported, run)
	}
	return nil
}

// closeRun shares exact-container retention between every way a run is closed.
func (s *Scheduler) closeRun(ctx context.Context, run domain.RunID, spec closeSpec) error {
	outcome, actor := spec.outcome, spec.actor
	closeReason := spec.retained
	ctx = context.WithValue(s.answering(ctx), closing{}, true)

	s.mu.Lock()
	if pending := s.pending[run]; pending != nil {
		s.mu.Unlock()
		return fmt.Errorf("%w: session %s is still provisioning", ErrInvalidTransition, run)
	}
	entry := s.runs[run]
	s.mu.Unlock()
	if entry == nil {
		if spec.mergedReview != nil {
			return ErrReviewNotReported
		}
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
			s.mu.Lock()
			if r.Status.Terminal() {
				entry = s.adoptRetainedOwnerLocked(r, sc)
			}
			s.mu.Unlock()
			if !r.Status.Terminal() {
				entry = s.adoptLiveSidecar(r, sc)
			}
			if entry != nil {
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
	if err := s.lockToEnd(ctx, entry, actor, spec.acknowledged); err != nil {
		return err
	}
	defer entry.lifecycleMu.Unlock()
	ctx, release, err := s.holdRun(ctx, run)
	if err != nil {
		return err
	}
	defer release()
	s.mu.Lock()
	if err := s.closeRefusalLocked(ctx, run, spec); err != nil {
		s.mu.Unlock()
		return err
	}
	if s.runs[run] == entry && entry.gone && !entry.status.Terminal() && !entry.finalizing {
		return s.closeNoSandboxLocked(ctx, entry, spec)
	}
	status, workspace := entry.status, entry.workspaceID
	live := s.runs[run] == entry
	if !live {
		// Exit cleanup can release the owner after CloseRun snapshots it.
		// A finished row is still closable, but a replacement owner or an
		// active row belongs to another lifecycle and must not be touched.
		if s.runs[run] != nil || s.pending[run] != nil {
			s.mu.Unlock()
			return retainedTransitionError()
		}
		fresh, err := s.cfg.Store.GetRun(ctx, run)
		if err != nil {
			s.mu.Unlock()
			return err
		}
		if !fresh.Status.Terminal() {
			s.mu.Unlock()
			return retainedTransitionError()
		}
		status, workspace = fresh.Status, fresh.WorkspaceID
	}
	if spec.mergedReview != nil && (!live || !status.Live() || entry.retained || !entry.launchMode.Interactive() || entry.paused || entry.destroyPending || entry.finalizing) {
		s.mu.Unlock()
		return ErrReviewNotReported
	}
	if live && entry.closesOverBootError() && spec.acknowledged == entry.cleanupError {
		s.mu.Unlock()
		if err := s.giveUpCapture(ctx, entry); err != nil {
			return err
		}
		if status == outcome {
			return nil
		}
		s.mu.Lock()
	}
	if live && entry.destroyPending {
		s.mu.Unlock()
		if status == outcome {
			return s.retryDestroyPendingLocked(ctx, entry)
		}
		return fmt.Errorf("%w: session cleanup is pending", ErrInvalidTransition)
	}
	if !live || (entry.finalizing && !entry.retained) {
		identity := entry.evidenceIdentity
		if !status.Terminal() {
			s.mu.Unlock()
			return fmt.Errorf("%w: session finalization is in progress", ErrInvalidTransition)
		}
		if status == outcome {
			pending := entry.evidencePending
			s.mu.Unlock()
			if !pending {
				return nil
			}
			if err := s.resolveEvidencePending(ctx, run, outcome, identity); err != nil {
				logEvidenceFailure(run, err)
				return err
			}
			return nil
		}
		err := s.transitionOutcomeLocked(ctx, run, workspace, status, outcome, "closed", actor, spec.cause())
		s.mu.Unlock()
		if err != nil {
			return err
		}
		spec.written()
		if identity == "" {
			identity = "none"
		}
		if captureErr := s.captureFinishEvidence(ctx, run, outcome, identity); captureErr != nil {
			logEvidenceFailure(run, captureErr)
			return captureErr
		}
		return nil
	}
	status, workspace, cid := entry.status, entry.workspaceID, entry.containerID
	mode, retained, alreadyPaused := entry.launchMode, entry.retained, entry.paused
	if status == outcome {
		s.mu.Unlock()
		if !retained {
			return nil
		}
	} else {
		s.mu.Unlock()
	}

	if retained && status == outcome {
		if err := s.settleRetainedCompletion(ctx, entry); err != nil {
			return err
		}
		if s.cfg.RunContainerTTL < 0 {
			return s.expireRetainedLocked(ctx, entry, actor)
		}
		return nil
	}
	if retained {
		// Re-labeling an already closed retained run keeps the same deadline
		// and container; no agent or checkout operation is repeated. Verify
		// the ownership marker is durable before changing the row again.
		s.mu.Lock()
		retainedSidecar := entry.sidecar()
		s.mu.Unlock()
		if err := s.persistRetainedSidecar(retainedSidecar); err != nil {
			s.recordCleanupError(entry, cleanupStateError)
			return err
		}
		s.mu.Lock()
		if s.runs[run] != entry {
			s.mu.Unlock()
			return retainedTransitionError()
		}
		err := s.transitionOutcomeLocked(ctx, run, workspace, status, outcome, closeReason, actor, spec.cause())
		s.mu.Unlock()
		if err == nil {
			spec.written()
		}
		return err
	}

	return s.closeLiveLocked(ctx, entry, status, workspace, cid, mode, alreadyPaused, spec)
}

func (s *Scheduler) resumeAfterMergeCheck(ctx context.Context, entry *supervised, checkErr error) error {
	s.mu.Lock()
	paused := entry.paused
	s.mu.Unlock()
	if !paused {
		return checkErr
	}
	if err := s.cfg.Runtime.Resume(context.WithoutCancel(ctx), entry.containerID); err != nil {
		return errors.Join(checkErr, fmt.Errorf("scheduler: resume session after merge check: %w", err))
	}
	s.setPaused(entry, false)
	return checkErr
}

// closeLiveLocked: a TUI pause failure takes the headless stop-and-destroy
// path. The caller holds entry.lifecycleMu and passes the status, container
// and pause state it read under s.mu.
func (s *Scheduler) closeLiveLocked(ctx context.Context, entry *supervised, status domain.RunStatus, workspace domain.WorkspaceID, cid runtime.ID, mode domain.LaunchMode, alreadyPaused bool, spec closeSpec) error {
	run, outcome, actor := entry.runID, spec.outcome, spec.actor
	closeReason := spec.retained
	s.mu.Lock()
	entry.closing = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		entry.closing = false
		s.mu.Unlock()
	}()
	if mode.Interactive() && !status.Terminal() {
		if err := s.endAsleepVM(ctx, entry); err != nil {
			return err
		}
		pausedForMerge := false
		if spec.mergedReview != nil {
			if err := s.cfg.Runtime.Pause(ctx, cid); err != nil {
				return fmt.Errorf("scheduler: pause session for merge check: %w", err)
			}
			// Marked paused so the terminal stop below resumes the container
			// first: a process in a frozen container cannot be signalled.
			s.setPaused(entry, true)
			pausedForMerge = true
			clean, err := spec.cleanCheckout(ctx, run, spec.mergedReview.LastCommit)
			if !clean || err != nil {
				if err == nil {
					err = fmt.Errorf("%w: checkout has changes or no longer matches the merged commit", ErrInvalidTransition)
				}
				return s.resumeAfterMergeCheck(ctx, entry, err)
			}
		}
		if err := s.prepareDevelopmentClose(ctx, run); err != nil {
			if pausedForMerge {
				reopenCtx := context.WithoutCancel(ctx)
				return errors.Join(s.resumeAfterMergeCheck(ctx, entry, err),
					s.reopenDevelopment(reopenCtx, run), s.resumeDevelopmentBrowser(reopenCtx, run, cid))
			}
			return err
		}
		// Detach before committing so no PTY client can continue typing while
		// the close operation snapshots the worktree.
		s.cfg.Git.StopDiffWatch(run)
		_ = s.entryDriver(entry).Stop(context.WithoutCancel(ctx), run)
		// A Standard session keeps its held messages and "agent not
		// running" through a sleep, which stops its driver too.
		s.acp.ended(run)
		s.cfg.PTY.StopSessionsWithPrefix(context.WithoutCancel(ctx), string(ptyhost.RunShellSession(run, "")))
		paused := alreadyPaused || pausedForMerge
		if !paused {
			if err := s.cfg.Runtime.Pause(ctx, cid); err != nil && !errors.Is(err, runtime.ErrNotFound) {
				slog.Warn("scheduler: pause closed TUI run", "run", run, "error", err)
			} else if err == nil {
				paused = true
			}
		}
		if paused {
			if spec.allowed != nil {
				if err := spec.allowed(); err != nil {
					return errors.Join(err, s.restoreAfterCloseFailure(ctx, entry, alreadyPaused))
				}
			}
			var identity string
			if spec.mergedReview != nil {
				identity = spec.mergedReview.LastCommit
			} else {
				msg := "wip: "
				if outcome == domain.RunMerged || outcome == domain.RunCompleted {
					msg = completedCommitPrefix
				}
				res := s.commitAndPublish(ctx, run, msg+taskLine(entry.task))
				identity = finishCaptureIdentity(entry.evidenceIdentity, res.published, res.committed, 0)
			}
			s.mu.Lock()
			if s.runs[run] == entry {
				entry.evidenceIdentity = identity
			}
			s.mu.Unlock()
			// A VM, or a container created for Enhanced, whose main process
			// is a bare shell, stops below and keeps only its disks. Docker
			// starts any other container only with its launch command, with
			// the task, so it stays frozen with its memory, which nothing
			// reclaims, and is kept for frozenTTL.
			_, saving := s.saver(cid)
			s.mu.Lock()
			enhanced := entry.acp && mode == domain.LaunchACP
			s.mu.Unlock()
			stops := saving || enhanced && s.launchedEnhanced(ctx, entry)
			ttl := s.cfg.RunContainerTTL
			if !stops {
				ttl = s.frozenTTL
			}
			deadline := time.Now().UTC().Add(ttl)
			retentionReason := closeReason
			if ttl < 0 {
				retentionReason = spec.reason
			}
			s.mu.Lock()
			if s.runs[run] != entry {
				s.mu.Unlock()
				return retainedTransitionError()
			}
			// Install the retained ownership marker before the terminal
			// row. If the process dies between these writes, recovery sees
			// an active row and clears the stale marker rather than
			// destroying the container; once the row is terminal, the
			// marker is already durable and protects the promise.
			preCloseSidecar := entry.sidecar()
			rollbackSidecar := preCloseSidecar
			rollbackSidecar.Paused = true
			rollbackSidecar.Retained = false
			rollbackSidecar.RetainedUntil = nil
			retainedSidecar := preCloseSidecar
			retainedSidecar.Paused = true
			retainedSidecar.Retained = true
			retainedSidecar.RetainedUntil = &deadline
			retainedSidecar.EvidencePending = true
			persistErr := s.persistRetainedSidecar(retainedSidecar)
			if persistErr != nil {
				rollbackErr := s.persistRetainedSidecar(rollbackSidecar)
				s.mu.Unlock()
				restoreErr := s.restoreAfterCloseFailure(ctx, entry, alreadyPaused)
				if rollbackErr != nil || restoreErr != nil {
					return errors.Join(persistErr, rollbackErr, restoreErr)
				}
				return persistErr
			}
			transitionErr := s.transitionOutcomeLocked(ctx, run, workspace, status, outcome, retentionReason, actor, spec.cause())
			if transitionErr == nil {
				entry.status = outcome
				entry.paused = true
				entry.retained = true
				entry.retainedUntil = &deadline
				entry.evidencePending = true
			}
			s.mu.Unlock()
			if transitionErr != nil {
				// A failed row write leaves entry in its pre-close
				// state. The rollback restores that state, including
				// replacing this marker before reattaching the session.
				if rollbackErr := s.restoreAfterCloseFailure(ctx, entry, alreadyPaused); rollbackErr != nil {
					return errors.Join(transitionErr, rollbackErr)
				}
				return transitionErr
			}
			spec.written()
			if spec.note != "" {
				s.publishTimeline(ctx, workspace, run, "", events.TimelineNote, spec.note)
			}
			if err := s.settleRetainedCompletion(ctx, entry); err != nil {
				return err
			}
			if ttl < 0 {
				s.stopCloseContainer(ctx, cid)
				s.destroyClosedRetained(ctx, entry)
				return nil
			}
			// Relaunch starts it from its disks. One this could not stop
			// stays paused, for the sleep sweep, where sleep is on, or for a
			// VM the memory guard to stop.
			if stops {
				if err := s.sleepClosedLocked(ctx, entry); err != nil && !errors.Is(err, errStayAwake) {
					slog.Warn("scheduler: stop a closed session's sandbox", "run", run, "error", err)
				}
			}
			return nil
		}
	}
	// Headless runs and TUI pause failures are immediate. Capture the
	// terminal work before stopping the runtime; a failed capture retains the
	// owner for the bounded retry sweep.
	s.mu.Lock()
	err := s.transitionOutcomeLocked(ctx, run, workspace, status, outcome, spec.reason, actor, spec.cause())
	if err == nil && entry != nil {
		entry.evidenceIdentity = "none"
		if sidecarErr := s.writeSidecar(entry.sidecar()); sidecarErr != nil {
			slog.Warn("scheduler: persist close evidence identity", "run", run, "error", sidecarErr)
		}
	}
	s.mu.Unlock()
	if err != nil {
		// A refused write after a failed pause puts back what the
		// preparation above stopped; the container is still running.
		if mode.Interactive() && !status.Terminal() && spec.allowed != nil && spec.allowed() != nil {
			return errors.Join(err, s.reattachAfterClose(ctx, entry, false))
		}
		return err
	}
	spec.written()
	if captureErr := s.captureFinishEvidence(ctx, run, outcome, "none"); captureErr != nil {
		logEvidenceFailure(run, captureErr)
		if entry != nil {
			s.retainAfterEvidenceFailure(entry, captureErr)
		} else {
			s.persistEvidencePending(run, "none", captureErr)
		}
		return captureErr
	}
	if err := s.StopDevelopmentRun(ctx, run); err != nil {
		s.retainAfterEvidenceFailure(entry, nil)
		s.recordCleanupError(entry, cleanupRuntimeError)
		return err
	}
	s.stopCloseContainer(ctx, cid)
	return nil
}

// settleRetainedCompletion leaves the pending bit set until evidence and
// development-resource cleanup are both durable. Callers own lifecycleMu.
func (s *Scheduler) settleRetainedCompletion(ctx context.Context, entry *supervised) (resultErr error) {
	s.mu.Lock()
	if s.runs[entry.runID] != entry || !entry.retained || !entry.status.Terminal() {
		s.mu.Unlock()
		return retainedTransitionError()
	}
	pending, outcome, identity := entry.evidencePending, entry.status, entry.evidenceIdentity
	paused := entry.paused
	exited := entry.exitObserved
	was := entry.cleanupError
	s.mu.Unlock()
	if !pending {
		return nil
	}
	cause := cleanupRuntimeError
	defer func() {
		if resultErr != nil {
			s.recordCleanupError(entry, cause)
		}
	}()
	if !paused && !exited {
		if err := s.cfg.Runtime.Pause(ctx, entry.containerID); err != nil {
			return fmt.Errorf("scheduler: quiesce retained session: %w", err)
		}
		s.setPaused(entry, true)
	}
	cause = cleanupEvidenceError
	if err := s.captureRetained(ctx, entry, outcome, identity); err != nil {
		cause = captureCause(err, was)
		return err
	}
	cause = cleanupRuntimeError
	if exited {
		if err := s.MarkDevelopmentContainerEnded(ctx, entry.runID); err != nil {
			return err
		}
	}
	if err := s.StopDevelopmentRun(ctx, entry.runID); err != nil {
		return err
	}
	cause = cleanupStateError
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.runs[entry.runID] != entry {
		return retainedTransitionError()
	}
	sc := entry.sidecar()
	sc.EvidencePending = false
	sc.CleanupError = ""
	if err := s.persistRetainedSidecar(sc); err != nil {
		return err
	}
	entry.evidencePending = false
	entry.cleanupError = ""
	entry.finalizing = false
	s.publishRetentionLocked(entry.runID)
	return nil
}

// restoreAfterCloseFailure returns a detached TUI run to its exact
// pre-close interaction state after a retained close step failed. The
// container is paused while the restoration is in progress, so every
// confirmed runtime state is persisted before the next potentially failing
// step.
func (s *Scheduler) restoreAfterCloseFailure(ctx context.Context, entry *supervised, alreadyPaused bool) error {
	// CloseRun paused every formerly-running run before reaching the store
	// transition. Keep the in-memory and sidecar state truthful until Resume
	// confirms that the container is running again.
	s.setPaused(entry, true)

	if !alreadyPaused {
		if err := s.cfg.Runtime.Resume(ctx, entry.containerID); err != nil {
			return fmt.Errorf("scheduler: restore closed session: resume: %w", err)
		}
		s.setPaused(entry, false)
	}
	return s.reattachAfterClose(ctx, entry, alreadyPaused)
}

// reattachAfterClose is restoreAfterCloseFailure once the container is back
// in its pre-close state, running unless alreadyPaused.
func (s *Scheduler) reattachAfterClose(ctx context.Context, entry *supervised, alreadyPaused bool) error {
	resumed := !alreadyPaused
	att, err := s.cfg.Runtime.Attach(ctx, entry.containerID)
	if err != nil {
		return s.closeRollbackFailure(ctx, entry, alreadyPaused, resumed,
			fmt.Errorf("scheduler: restore closed session: attach: %w", err))
	}
	driver := s.entryDriver(entry)
	if err := driver.Resume(ctx, entry, att); err != nil {
		_ = att.Close()
		_ = driver.Stop(context.WithoutCancel(ctx), entry.runID)
		return s.closeRollbackFailure(ctx, entry, alreadyPaused, resumed,
			fmt.Errorf("scheduler: restore closed session: pty: %w", err))
	}
	if err := s.cfg.Git.StartDiffWatch(ctx, entry.workspaceID, entry.runID); err != nil {
		s.cfg.Git.StopDiffWatch(entry.runID)
		_ = driver.Stop(context.WithoutCancel(ctx), entry.runID)
		return s.closeRollbackFailure(ctx, entry, alreadyPaused, resumed,
			fmt.Errorf("scheduler: restore closed session: diff watch: %w", err))
	}
	if err := s.reopenDevelopment(ctx, entry.runID); err != nil {
		return s.closeRollbackFailure(ctx, entry, alreadyPaused, resumed, err)
	}
	if !alreadyPaused {
		if err := s.resumeDevelopmentBrowser(ctx, entry.runID, entry.containerID); err != nil {
			return s.closeRollbackFailure(ctx, entry, alreadyPaused, resumed, err)
		}
	}
	// For an originally paused run, Attach/PTY/watch do not thaw the
	// container, so the confirmed state remains paused. For an originally
	// running run, Resume already established the running state.
	s.setPaused(entry, alreadyPaused)
	return nil
}

// closeRollbackFailure cleans up resources created by a partial rollback and
// compensates a confirmed Resume. A failed compensating Pause leaves the last
// confirmed state (running) in memory and in the sidecar rather than claiming
// that the container is paused.
func (s *Scheduler) closeRollbackFailure(ctx context.Context, entry *supervised, alreadyPaused, resumed bool, cause error) error {
	if alreadyPaused || !resumed {
		s.setPaused(entry, true)
		return cause
	}
	if err := s.cfg.Runtime.Pause(context.WithoutCancel(ctx), entry.containerID); err != nil {
		s.setPaused(entry, false)
		return errors.Join(cause, fmt.Errorf("scheduler: restore closed session: pause: %w", err))
	}
	s.setPaused(entry, true)
	return cause
}

func (s *Scheduler) stopCloseContainer(ctx context.Context, cid runtime.ID) {
	if cid == "" {
		return
	}
	if err := s.cfg.Runtime.Stop(ctx, cid, s.cfg.StopGrace); err != nil && !errors.Is(err, runtime.ErrNotFound) {
		slog.Warn("scheduler: stop container behind closed run", "container", cid, "error", err)
	}
}

// destroyClosedRetained completes a negative-TTL TUI close while the caller
// holds lifecycleMu. Marking the owner retained before stopping the container
// keeps superviseWait from committing the already-snapshotted checkout again.
func (s *Scheduler) destroyClosedRetained(ctx context.Context, entry *supervised) {
	if entry == nil {
		return
	}
	if err := s.destroyDevelopmentContainer(ctx, entry.runID, entry.containerID); err != nil && !errors.Is(err, runtime.ErrNotFound) {
		s.mu.Lock()
		entry.cleanupError = cleanupRuntimeError
		s.markRetainedDestroyDueLocked(entry)
		s.mu.Unlock()
		slog.Warn("scheduler: destroy container behind closed run", "run", entry.runID, "error", err)
		return
	}
	s.touchRunCache(entry.memberID)
	s.removeSidecar(entry.runID)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.runs[entry.runID] != entry {
		return
	}
	entry.retained = false
	entry.retainedUntil = nil
	entry.destroyPending = false
	entry.evidencePending = false
	entry.cleanupError = ""
	if entry.userReservation != nil {
		delete(s.credentialUsers, entry.userReservation)
		entry.userReservation = nil
	}
	s.closeDone(entry)
	delete(s.runs, entry.runID)
	s.syncRunUserReservationsLocked()
	s.publishRetentionLocked(entry.runID)
}
