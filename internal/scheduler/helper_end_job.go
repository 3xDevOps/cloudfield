package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// heldEndRetry is how long the end of a held session waits before it
// looks at the hold again.
const heldEndRetry = 30 * time.Second

// endHelpersBeside ends the helpers in the VM of entry's session, which
// runs. A pause of the session holds its helpers still with it, and a
// helper's work is committed by a process in it: a paused VM that holds a
// helper is resumed for as long as their ends take, and paused again for
// the session's own.
func (s *Scheduler) endHelpersBeside(ctx context.Context, entry *supervised, intent *endIntent, cid runtime.ID, paused, held bool) bool {
	if paused && cid != "" {
		slots, err := s.helpersOf(ctx, entry.runID)
		if err != nil {
			s.retryEnd(entry, err)
			return false
		}
		if len(slots) == 0 {
			return true
		}
		if held {
			// A pause is lifted for the ends unless a hold is live now. A
			// session that an operator, its provider or the disk guard
			// holds stays as it is, and its end waits for the hold to
			// lift. A hold that was dropped keeps no end.
			s.updateEnd(entry, func(i *endIntent) {
				i.RemoveError = "The session is on hold, and the subsessions beside it are ended in its sandbox, which would run for that: its end waits for the hold to lift."
				i.RetryAt = s.cfg.Now().Add(heldEndRetry)
			})
			return false
		}
		// As a person's resume: the agent runs again only on files that
		// hold its owner's pack.
		if err = s.clearForeignPack(ctx, entry); err != nil {
			s.retryEnd(entry, fmt.Errorf("the session stays paused: %w", err))
			return false
		}
		if err = s.cfg.Runtime.Resume(ctx, cid); err != nil {
			s.retryEnd(entry, fmt.Errorf("resume the paused sandbox to end the subsessions beside the session: %w", err))
			return false
		}
		ended := s.endHelpersOf(ctx, entry, intent, false)
		if err = s.cfg.Runtime.Pause(ctx, cid); err != nil {
			// A sandbox that runs is not recorded as paused. A freeze that
			// failed and could not be undone leaves one its VM's record
			// reads as paused: the entry stays paused for the next try,
			// which resumes it.
			if hr := s.cfg.Helpers; hr == nil {
				s.setPaused(entry, false)
			} else if frozen, readErr := hr.HostFrozen(entry.runID); readErr != nil || !frozen {
				s.setPaused(entry, false)
			}
			if ended {
				s.retryEnd(entry, fmt.Errorf("pause the sandbox again after the ends of the subsessions beside the session: %w", err))
			}
			return false
		}
		return ended
	}
	return s.endHelpersOf(ctx, entry, intent, false)
}

// countUnsaved counts, on entry's end, a try in which the guest refused to
// save the work of helper. Only these spend the tries after which an end
// leaves uncommitted files behind: a try that waited on anything else
// does not. Each helper has its own tries.
func (s *Scheduler) countUnsaved(entry *supervised, helper domain.RunID, err error) {
	if errors.Is(err, errUnsaved) {
		s.updateEnd(entry, func(i *endIntent) {
			if i.UnsavedOf != helper {
				i.UnsavedOf, i.Unsaved = helper, 0
			}
			i.Unsaved++
		})
	}
}

// unsavedSpent reports that the end has spent its tries to save the work
// of helper.
func (i *endIntent) unsavedSpent(helper domain.RunID) bool {
	return i.UnsavedOf == helper && cleanupRetry{attempts: i.Unsaved}.spent()
}

// helperEndsDue makes the ends of the helpers beside host that wait to try
// again due now: what they waited on, a host that was paused, has changed.
func (s *Scheduler) helperEndsDue(ctx context.Context, host domain.RunID) {
	slots, err := s.helpersOf(ctx, host)
	if err != nil {
		slog.Warn("scheduler: read the subsessions beside a resumed session", "run", host, "error", err)
		return
	}
	for _, slot := range slots {
		s.mu.Lock()
		helper := s.runs[slot.Run]
		s.mu.Unlock()
		if helper != nil {
			s.updateEnd(helper, func(i *endIntent) { i.RetryAt = time.Time{} })
		}
	}
}

// endHelperSandbox is, for a run that runs beside its session, what saving
// its work and removing its sandbox is for any other: it ends the helper,
// which leaves its commits on its branch in the session's checkout, and
// says on the run what that left. False means the end waits for its next
// try.
func (s *Scheduler) endHelperSandbox(ctx context.Context, entry *supervised, intent *endIntent) bool {
	if intent.KeepPlace {
		s.publishAgentNote(ctx, entry.workspaceID, entry.runID, "", fmt.Sprintf(helperPlaceKeptNote, entry.helper.host))
		return true
	}
	var commit string
	if intent.Step == protocol.SandboxStepSave {
		commit = intent.Prefix + taskLine(entry.task)
	}
	// A cleanup removes the tree of a subsession that stays open: it never
	// leaves work behind, so it counts no tries.
	cleanup := intent.Kind == endKindReleasing
	// Only the reason says that a handoff's move recorded the release.
	var keep func(context.Context, HelperGuest, guest.HelperRef)
	if cleanup && intent.Reason == helperMovedReason && s.cfg.PlaceHelpers {
		keep = func(ctx context.Context, g HelperGuest, ref guest.HelperRef) { s.keepConversation(ctx, entry, g, ref) }
	}
	ended, up, err := s.endHelperWhere(ctx, entry.runID, commit, false, !cleanup && intent.unsavedSpent(entry.runID), cleanup, keep)
	if err != nil {
		if !cleanup {
			s.countUnsaved(entry, entry.runID, err)
		}
		s.retryEnd(entry, fmt.Errorf("end the subsession beside session %s: %w", entry.helper.host, err))
		return false
	}
	if note := helperEndNote(entry.helper.host, ended, up); note != "" {
		s.publishAgentNote(ctx, entry.workspaceID, entry.runID, "", note)
	}
	return true
}

// endHelperOfEnded ends the helper of a run whose start beside its session
// a restart left unfinished, or of an ended run before it is deleted: no
// row goes while the guest holds the helper. Nothing is saved: no
// subsession worked in the tree of an unfinished start, and nothing of a
// deleted run is kept.
func (s *Scheduler) endHelperOfEnded(ctx context.Context, run domain.RunID) error {
	if s.cfg.HelperSlots == nil {
		return nil
	}
	slot, err := s.cfg.HelperSlots.GetHelperSlot(ctx, run)
	if errors.Is(err, store.ErrNotFound) || err == nil && slot.State == store.HelperRemoved {
		return nil
	}
	if err != nil {
		return fmt.Errorf("scheduler: read the place of subsession %s beside its session: %w", run, err)
	}
	s.mu.Lock()
	host := s.runs[slot.Host]
	s.mu.Unlock()
	if host != nil {
		// The session's own end, which ends the helper too, does not run
		// beside this.
		if err = host.lockLifecycle(ctx); err != nil {
			return err
		}
		defer host.lifecycleMu.Unlock()
		s.mu.Lock()
		cid := host.containerID
		s.mu.Unlock()
		defer s.needGuest(cid)()
	}
	s.mu.Lock()
	own := s.runs[run]
	s.mu.Unlock()
	if own != nil {
		// Nor does the run's own end. The session's lock is taken first,
		// as in the session's end.
		if err = own.lockLifecycle(ctx); err != nil {
			return err
		}
		defer own.lifecycleMu.Unlock()
	}
	if err = s.endHelper(ctx, run); err != nil {
		return fmt.Errorf("%w: subsession %s still has a place in the VM of session %s, which could not be ended: %v. Try again while that session runs, or end that session", ErrInvalidTransition, run, slot.Host, err)
	}
	return nil
}

// discardHelperCheckout removes what the git engine holds of run, an ended
// subsession that ran beside its session: the record its branch was
// published by.
func (s *Scheduler) discardHelperCheckout(ctx context.Context, run domain.RunID) {
	if err := s.cfg.Git.DiscardRunCheckout(ctx, run); err != nil {
		slog.Warn("scheduler: remove the checkout record of an ended subsession", "run", run, "error", err)
	}
}

// helperPlaceGone reports that run has no place beside a session any more.
// A place that cannot be read counts as there.
func (s *Scheduler) helperPlaceGone(ctx context.Context, run domain.RunID) bool {
	slot, err := s.cfg.HelperSlots.GetHelperSlot(ctx, run)
	return errors.Is(err, store.ErrNotFound) || err == nil && slot.State == store.HelperRemoved
}

// helperPlaceKeptNote is the note on a subsession that ended while its
// helper was held still: nothing of its tree was touched.
const helperPlaceKeptNote = "This subsession's tree stays in the sandbox of session %s, which it ran beside. That session's end commits what the tree holds and leaves it on the subsession's branch in its checkout."

// helperKeptNote is the note on a subsession whose session ended with a VM
// that did not boot: the end keeps that session's checkout, and the
// helper's tree is on it.
const helperKeptNote = "The VM of session %s, which this subsession ran beside, could not boot when that session ended, so this subsession's work was not committed or parked. Its files stay with the checkout Cloudfield keeps for that session."

// helperEndNote says where an ended helper's work is, and which files of
// its conversations did not reach the home.
func helperEndNote(host domain.RunID, ended helperEnded, up bool) string {
	var lines []string
	switch {
	case !up:
		lines = append(lines, fmt.Sprintf("Session %s, which this subsession ran beside, had no sandbox any more when it ended: what it had not committed and parked went with that sandbox.", host))
	case ended.NoVM:
		lines = append(lines, fmt.Sprintf("This server reaches no VM, so this subsession's work was not committed or parked. Files its tree held stay on the checkout disk of session %s, which it ran beside.", host))
	case ended.NoRecord:
		lines = append(lines, fmt.Sprintf("The VM of session %s held no record of this subsession's helper, so nothing of it was committed or parked. Files its tree held stay on that session's checkout disk.", host))
	case len(ended.Dropped) > 0:
		lines = append(lines, fmt.Sprintf("The checkout of session %s could not take this subsession's work, which was left behind.", host))
	case ended.KeptRef != "":
		lines = append(lines, fmt.Sprintf("Session %s had moved or removed this subsession's branch, so its work, commit %s, is in that session's checkout under %s.", host, ended.Head, ended.KeptRef))
	case ended.Head != "":
		lines = append(lines, fmt.Sprintf("This subsession's work, commit %s, is on its branch in the checkout of session %s.", ended.Head, host))
	}
	if ended.Uncommitted {
		lines = append(lines, "What this subsession's tree held beyond its branch was not kept: files it had not committed, and commits its branch did not hold. The tree could not be parked with them.")
	}
	switch {
	case !up || ended.Head == "":
	case ended.Unpublished != nil:
		lines = append(lines, fmt.Sprintf("It was not published to the workspace's repository: %v.", ended.Unpublished))
	default:
		lines = append(lines, "It is published on this subsession's branch in the workspace's repository.")
	}
	if len(ended.Kept) > 0 {
		lines = append(lines, "The home already held these files of its conversations from another session and kept its own: "+strings.Join(ended.Kept, ", ")+".")
	}
	for _, file := range slices.Sorted(maps.Keys(ended.Refused)) {
		lines = append(lines, fmt.Sprintf("Not copied into the home: %s (%s).", file, ended.Refused[file]))
	}
	return strings.Join(lines, "\n")
}
