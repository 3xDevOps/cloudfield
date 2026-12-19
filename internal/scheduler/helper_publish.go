package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// commitInHelper commits what the tree of helper id holds, as a process of
// that helper.
func (s *Scheduler) commitInHelper(ctx context.Context, id runtime.ID, message string) error {
	// The runtime sends a kill to a commit this limit cuts short. A git of
	// it that still runs holds the index's lock, on which the next try's
	// commit fails and repeats.
	ctx, cancel := context.WithTimeout(ctx, defaultHelperLimits.Commit)
	defer cancel()
	code, _, errOut, err := s.cfg.Runtime.Exec(ctx, id, []string{"/bin/sh", "-c", helperCommitScript, "commit", message}, s.cfg.WorktreeMount)
	if err == nil && code != 0 {
		err = fmt.Errorf("%w: git exited %d: %s", errUnsaved, code, strings.TrimSpace(errOut))
	}
	return err
}

// PublishHelper publishes the commits of run where run is a subsession
// beside its session, which has no checkout the git engine could publish
// from, and reports whether it is one. It commits nothing: the agent may be
// at work in the tree.
func (s *Scheduler) PublishHelper(ctx context.Context, run domain.RunID) (bool, error) {
	s.mu.Lock()
	entry := s.runs[run]
	s.mu.Unlock()
	if entry == nil || entry.helper == nil {
		return false, nil
	}
	_, err := s.publishHelper(ctx, entry, "")
	return true, err
}

// publishReportedHelper publishes what entry's helper holds when its
// subsession reports an outcome, and says so on the subsession when it
// could not: the report stands either way.
func (s *Scheduler) publishReportedHelper(entry *supervised, outcome domain.RunStatus) {
	defer s.wg.Done()
	ctx := s.superCtx
	_, err := s.publishHelper(ctx, entry, commitPrefix(outcome)+taskLine(entry.task))
	if err == nil || ctx.Err() != nil {
		return
	}
	slog.Warn("scheduler: publish a subsession's work at its report", "run", entry.runID, "error", err)
	s.publishAgentNote(ctx, entry.workspaceID, entry.runID, "", fmt.Sprintf(
		"This subsession's work was not published when it reported: %v. It stays in the subsession's tree, and its next report or its end publishes it.", err))
}

// publishHelper commits what the tree of entry's helper holds, parks it in
// its session's checkout and publishes its branch from there. With no
// commit message it commits nothing and parks the branch as it is: the
// guest's park changes nothing of a tree, so the files no commit holds
// stay in it. The helper runs on: it is held still for the park alone and
// thawed whatever the park answered. One that an end has taken, or that
// has no place, is left to that end.
func (s *Scheduler) publishHelper(ctx context.Context, entry *supervised, commit string) (string, error) {
	if err := entry.lockLifecycle(ctx); err != nil {
		return "", err
	}
	defer entry.lifecycleMu.Unlock()
	return s.publishHelperLocked(ctx, entry, commit)
}

// publishHelperLocked is publishHelper for a caller that holds entry's
// lifecycle lock. It returns the commit it published, empty when it
// published none.
func (s *Scheduler) publishHelperLocked(ctx context.Context, entry *supervised, commit string) (string, error) {
	hr, slots := s.cfg.Helpers, s.cfg.HelperSlots
	if hr == nil || slots == nil {
		return "", nil
	}
	slot, err := slots.GetHelperSlot(ctx, entry.runID)
	if errors.Is(err, store.ErrNotFound) || err == nil && slot.State != store.HelperPlaced {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	host := s.runs[slot.Host]
	var hostVM runtime.ID
	if host != nil && host.runsHelpersLocked() {
		hostVM = host.containerID
	}
	s.mu.Unlock()
	if hostVM == "" {
		return "", fmt.Errorf("session %s, which it runs beside, is not running", slot.Host)
	}
	defer s.needGuest(hostVM)()
	g, err := hr.HelperGuest(ctx, slot.Host)
	if err != nil {
		return "", err
	}
	git, err := hr.HelperGit(ctx, slot.Host)
	if err != nil {
		return "", err
	}
	ref := guest.HelperRef{Run: string(slot.Run), Generation: slot.Generation, Incarnation: slot.Incarnation}
	id := hr.HelperID(slot.Host, ref)
	// Nothing is started in a helper whose environment the VM's record does
	// not hold: what it committed itself is parked.
	kept, err := hr.HelperEnvKept(id)
	if err != nil {
		return "", err
	}
	if kept && commit != "" {
		if err = s.commitInHelper(ctx, id, commit); err != nil {
			return "", fmt.Errorf("commit the subsession's work in its tree: %w", err)
		}
	}
	ender := helperEnder{guest: g, git: git, slots: slots, limits: defaultHelperLimits, now: func() time.Time { return time.Now().UTC() }}
	var parked guest.Parked
	err = ender.call(ctx, ender.limits.Quiesce, func(ctx context.Context) error { return g.QuiesceHelper(ctx, ref) })
	if err == nil {
		parked, _, err = ender.park(ctx, ref, string(slot.Run), commit == "")
	}
	if thawErr := ender.call(ctx, ender.limits.Thaw, func(ctx context.Context) error { return g.FreezeHelper(ctx, ref, false) }); thawErr != nil {
		// A helper left held still answers no prompt, so its subsession
		// ends. Its place and tree stay for its session's end.
		if ctx.Err() == nil {
			_, endErr := s.startEnd(entry, endIntent{Outcome: domain.RunInterrupted, Reason: "the subsession was held still to publish its work and did not start again", Prefix: commitPrefix(domain.RunInterrupted), KeepPlace: true}, nil)
			thawErr = errors.Join(thawErr, endErr)
		}
		return "", errors.Join(err, fmt.Errorf("let the subsession run on: %w", thawErr))
	}
	if err != nil || parked.Head == "" {
		return "", err
	}
	if err = slots.SetHelperSlotParked(ctx, slot.Run, slot.Incarnation, parked.Head, parked.Kept, false, ender.now()); err != nil {
		return "", err
	}
	if _, err = s.cfg.Git.PublishHelperBranch(ctx, slot.Run, slot.Host, parked.Head); err != nil {
		return "", err
	}
	slog.Info("scheduler: published the branch of the subsession beside its session", "run", slot.Run, "session", slot.Host, "head", parked.Head)
	return parked.Head, nil
}
