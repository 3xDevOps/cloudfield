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
	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// commitInHelper commits what the tree of helper id holds, as a process of
// that helper.
func (s *Scheduler) commitInHelper(ctx context.Context, id runtime.ID, message string) error {
	// The runtime stops a commit this limit cuts short before Exec returns:
	// the guest asks its git to end, which removes the index's lock, and
	// kills what is left. In a paused session it kills nothing, the error
	// says the stop is not confirmed, and git removes the lock once the
	// session is resumed. The next try commits from the beginning.
	ctx, cancel := context.WithTimeout(ctx, defaultHelperLimits.Commit)
	defer cancel()
	code, _, errOut, err := s.cfg.Runtime.Exec(ctx, id, []string{"/bin/sh", "-c", helperCommitScript, "commit", message}, s.cfg.WorktreeMount)
	if err == nil && code != 0 {
		err = fmt.Errorf("%w: git exited %d: %s", errUnsaved, code, strings.TrimSpace(errOut))
	}
	if errors.Is(err, runtime.ErrValuesChanged) {
		// No later try starts a process in this helper either.
		err = fmt.Errorf("%w: %w", errUnsaved, err)
	}
	return err
}

// errHelperTaken is a publish that found its helper ended or ending: that
// end parks and publishes what the helper holds.
var errHelperTaken = errors.New("the subsession is ending or has ended")

// PublishHelper publishes the commits of run where run is a subsession
// beside its session, which has no checkout the git engine could publish
// from, and reports whether it is one. It commits nothing: the agent may be
// at work in the tree.
func (s *Scheduler) PublishHelper(ctx context.Context, run domain.RunID) (bool, error) {
	s.mu.Lock()
	entry := s.runs[run]
	beside := entry != nil && entry.helper != nil
	s.mu.Unlock()
	if !beside {
		return false, nil
	}
	err := s.publishHelper(ctx, entry, "", "")
	if errors.Is(err, errHelperTaken) {
		// A cleanup that removed its tree while this waited published its
		// work and left a session with no sandbox.
		s.mu.Lock()
		beside = s.runs[run] != entry || entry.helper != nil
		s.mu.Unlock()
		if !beside {
			return false, nil
		}
	}
	return true, err
}

// publishReportedHelper publishes what entry's helper holds when its
// subsession made report with outcome, and says so on the subsession when
// it could not: the report stands either way.
func (s *Scheduler) publishReportedHelper(entry *supervised, report string, outcome domain.RunStatus) {
	defer s.wg.Done()
	ctx := s.superCtx
	err := contain.Call("publish a subsession's work", string(entry.runID), func() error {
		return s.publishHelper(ctx, entry, report, commitPrefix(outcome)+taskLine(entry.task))
	})
	if err == nil || ctx.Err() != nil || errors.Is(err, errHelperTaken) {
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
// stay in it. The commit is that of report's turn: once the subsession has
// another report or a new turn, none is made. The helper runs on: it is
// held still for the park alone and thawed whatever the park answered, and
// whatever became of the caller. One that an end has taken, or that has no
// place, is left to that end with errHelperTaken.
func (s *Scheduler) publishHelper(ctx context.Context, entry *supervised, report, commit string) error {
	hr, slots := s.cfg.Helpers, s.cfg.HelperSlots
	if hr == nil || slots == nil {
		return errors.New("this server runs no subsession beside its session")
	}
	was, err := slots.GetHelperSlot(ctx, entry.runID)
	if errors.Is(err, store.ErrNotFound) || err == nil && was.State != store.HelperPlaced {
		return errHelperTaken
	}
	if err != nil {
		return err
	}
	s.mu.Lock()
	host := s.runs[was.Host]
	s.mu.Unlock()
	if host == nil {
		return fmt.Errorf("session %s, which it runs beside, is not running", was.Host)
	}
	// A pause of the session holds its helpers still with it, so it waits
	// until the helper is thawed: the session's lock is taken before the
	// helper's, as in the session's end.
	if err = host.lockLifecycle(ctx); err != nil {
		return err
	}
	thawed := sync.OnceFunc(host.lifecycleMu.Unlock)
	defer thawed()
	// An earlier publish keeps the helper's lock until the workspace's
	// repository has its commit, and this one holds the session's.
	wait, cancel := context.WithTimeout(ctx, defaultHelperLimits.Reach)
	err = entry.lifecycleMu.LockContext(wait)
	cancel()
	if err != nil && ctx.Err() == nil {
		return fmt.Errorf("another operation on subsession %s, as an earlier publish whose commit is still being received, did not finish in %s: ask again", entry.runID, defaultHelperLimits.Reach)
	}
	if err != nil {
		return fmt.Errorf("wait for another operation on subsession %s to finish: %w", entry.runID, err)
	}
	defer entry.lifecycleMu.Unlock()
	// An end may have taken the helper while this waited.
	slot, err := slots.GetHelperSlot(ctx, entry.runID)
	if errors.Is(err, store.ErrNotFound) || err == nil && slot.Incarnation != was.Incarnation {
		return errHelperTaken
	}
	if err != nil {
		return err
	}
	return s.publishHelperLocked(ctx, entry, host, slot, report, commit, thawed)
}

// publishHelperLocked is publishHelper for a caller that holds the
// lifecycle lock of host, the session, and then entry's, and read slot
// under them. thawed lets the session's lock go, once.
func (s *Scheduler) publishHelperLocked(ctx context.Context, entry, host *supervised, slot *store.HelperSlot, report, commit string, thawed func()) error {
	hr, slots := s.cfg.Helpers, s.cfg.HelperSlots
	s.mu.Lock()
	taken := slot.State != store.HelperPlaced ||
		s.runs[entry.runID] != entry || entry.helper == nil || entry.endingLocked() || entry.status.Terminal()
	paused, own := host.paused, entry.paused
	var hostVM runtime.ID
	if s.runs[slot.Host] == host && host.runsHelpersLocked() {
		hostVM = host.containerID
	}
	// The caller holds s.mu.
	ownTurn := func() bool {
		return report == "" || entry.idleReportID == report && reportedIdleReason(entry.idleReason)
	}
	if !ownTurn() {
		commit = ""
	}
	s.mu.Unlock()
	switch {
	case taken:
		return errHelperTaken
	case own:
		// A publish ends with a thaw, which would undo the pause.
		return errors.New("the subsession is paused: its work is published once it is resumed and reports, or when it ends")
	case hostVM == "" && paused:
		return fmt.Errorf("session %s, which it runs beside, is paused", slot.Host)
	case hostVM == "":
		return fmt.Errorf("session %s, which it runs beside, is not running", slot.Host)
	}
	defer s.needGuest(hostVM)()
	var git HelperGit
	reach, cancel := context.WithTimeout(ctx, defaultHelperLimits.Reach)
	g, err := hr.HelperGuest(reach, slot.Host)
	if err == nil {
		git, err = hr.HelperGit(reach, slot.Host)
	}
	cancel()
	if err != nil {
		return err
	}
	ref := guest.HelperRef{Run: string(slot.Run), Generation: slot.Generation, Incarnation: slot.Incarnation}
	id := hr.HelperID(slot.Host, ref)
	// Nothing is started in a helper whose environment the VM's record does
	// not hold: what it committed itself is parked.
	kept, err := hr.HelperEnvKept(id)
	if err != nil {
		return err
	}
	// Finding the guest took time in which a turn may have come and gone.
	s.mu.Lock()
	if !ownTurn() {
		commit = ""
	}
	s.mu.Unlock()
	if kept && commit != "" {
		if err = s.commitInHelper(ctx, id, commit); err != nil {
			return fmt.Errorf("commit the subsession's work in its tree: %w", err)
		}
	}
	ender := helperEnder{guest: g, git: git, slots: slots, limits: defaultHelperLimits, now: func() time.Time { return time.Now().UTC() }}
	// A pause of the session and whatever else takes its lifecycle lock
	// wait behind this, so the quiesce and the park are asked for once:
	// the next report or the end publishes. The thaw keeps its tries, as a
	// helper it leaves held still is ended.
	once := ender
	once.limits.Tries = 1
	err = once.call(ctx, once.limits.Quiesce, func(ctx context.Context) error { return g.QuiesceHelper(ctx, ref) })
	// A caller that goes away leaves no helper held still.
	held := context.WithoutCancel(ctx)
	var parked guest.Parked
	var discarded bool
	if err == nil {
		// A stop of the server waits for this, so it ends the park. The
		// thaw goes on: the next server publishes the report again.
		parking, stop := context.WithCancel(held)
		ended := context.AfterFunc(s.superCtx, stop)
		parked, discarded, err = once.park(parking, ref, string(slot.Run), commit == "")
		ended()
		stop()
	}
	if thawErr := ender.call(held, ender.limits.Thaw, func(ctx context.Context) error { return g.FreezeHelper(ctx, ref, false) }); thawErr != nil {
		// A helper left held still answers no prompt, so its subsession
		// ends. Its place and tree stay for its session's end. The row
		// records what this park left behind.
		if discarded {
			record, written := context.WithTimeout(held, ender.limits.Reach)
			err = errors.Join(err, slots.SetHelperSlotParked(record, slot.Run, slot.Incarnation, parked.Head, parked.Kept, true, ender.now()))
			written()
		}
		_, endErr := s.startEnd(entry, endIntent{Outcome: domain.RunInterrupted, Reason: "the subsession was held still to publish its work and did not start again", Prefix: commitPrefix(domain.RunInterrupted), KeepPlace: true}, nil)
		return errors.Join(err, fmt.Errorf("let the subsession run on: %w", errors.Join(thawErr, endErr)))
	}
	thawed()
	if err != nil {
		return err
	}
	if parked.Dropped || parked.Head == "" {
		return fmt.Errorf("the checkout of session %s did not take the subsession's branch", slot.Host)
	}
	record, cancel := context.WithTimeout(held, ender.limits.Reach)
	err = slots.SetHelperSlotParked(record, slot.Run, slot.Incarnation, parked.Head, parked.Kept, false, ender.now())
	cancel()
	if err != nil {
		return err
	}
	if _, err = s.cfg.Git.PublishHelperBranch(ctx, slot.Run, slot.Host, parked.Head); err != nil {
		return err
	}
	slog.Info("scheduler: published the branch of the subsession beside its session", "run", slot.Run, "session", slot.Host, "head", parked.Head)
	return nil
}
