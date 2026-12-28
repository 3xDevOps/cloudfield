package scheduler

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// helperMoveLimit bounds how long a handoff waits for its subsession to
// leave its session's VM, from before it takes the two lifecycle locks:
// the publish and the release after it share it.
const helperMoveLimit = 5 * time.Minute

const helperMovedReason = "its handoff to another member was asked for"

// ErrHelperMoving ends the refusal of a handoff whose subsession's release
// from its session's VM is recorded and not done. The release goes on
// without its caller.
var ErrHelperMoving = errors.New("hand it off again once it is out")

func helperMoving(run, beside domain.RunID) error {
	return fmt.Errorf("subsession %s is still being moved out of the sandbox of session %s; %w", run, beside, ErrHelperMoving)
}

// moveWaitsLocked refuses a handoff of entry while a release that takes it
// out of its session's VM is recorded and not done, with the error of its
// last try and when the next one is. The release closes the row of its
// place before it is done, and the row goes with its session, so the
// record is asked and not the row. The caller holds Scheduler.mu.
func (s *Scheduler) moveWaitsLocked(entry *supervised) error {
	end := entry.end
	if s.runs[entry.runID] != entry || entry.helper == nil || end == nil || end.Kind != endKindReleasing {
		return nil
	}
	beside := entry.helper.host
	why := end.waitReason()
	if entry.endDone != nil || why == "" {
		return helperMoving(entry.runID, beside)
	}
	// A resume of the session and its end make the next try due at once.
	next := "its next try is due now"
	if !end.RetryAt.IsZero() {
		next = "Cloudfield tries again from " + end.RetryAt.UTC().Format(time.RFC3339)
	}
	return fmt.Errorf("subsession %s is not out of the sandbox of session %s yet: %s; %s; %w", entry.runID, beside, why, next, ErrHelperMoving)
}

// moveHeldLocked says which hold keeps entry beside host: the release's
// end would wait for it to lift. The caller holds Scheduler.mu.
func (s *Scheduler) moveHeldLocked(entry, host *supervised) error {
	switch {
	case s.heldLocked(entry.runID) != nil:
		return s.heldLocked(entry.runID)
	case host.diskHeld || s.heldLocked(host.runID) != nil:
		return errors.New("that session is held")
	}
	return nil
}

// MoveHelperOut takes run out of the VM of the session it runs beside,
// before a handoff gives it to another member: it publishes what its tree
// holds and then releases it, as a cleanup does, so that run stays open
// with no sandbox and its next one is its own. A publish that fails, and
// a hold or a pause that lands while it publishes, leaves the subsession
// beside its session. While a release of run is recorded and not done it
// asks the guest for nothing and answers ErrHelperMoving. It does nothing
// for a run that is no live subsession beside a session, and nothing on a
// server that places none.
//
// The caller holds no lock that a session's change of account takes: the
// move takes the session's lifecycle lock and then the subsession's.
func (s *Scheduler) MoveHelperOut(ctx context.Context, run domain.RunID) error {
	slots := s.cfg.HelperSlots
	if !s.cfg.PlaceHelpers || s.cfg.Helpers == nil || slots == nil {
		return nil
	}
	// Until then a run whose release the last server left reads as none.
	if err := s.awaitRecovery(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	entry := s.runs[run]
	var waits error
	if entry != nil {
		waits = s.moveWaitsLocked(entry)
	}
	s.mu.Unlock()
	if entry == nil || waits != nil {
		return waits
	}
	slot, err := slots.GetHelperSlot(ctx, run)
	if errors.Is(err, store.ErrNotFound) || err == nil && slot.State == store.HelperRemoved {
		return nil
	}
	if err != nil {
		return fmt.Errorf("scheduler: read the place of subsession %s beside its session: %w", run, err)
	}
	beside := slot.Host
	s.mu.Lock()
	host := s.runs[beside]
	s.mu.Unlock()
	refused := func(why error) error {
		return fmt.Errorf("subsession %s could not be moved out of the sandbox of session %s, so it was not handed off: %w", run, beside, why)
	}
	if host == nil {
		return refused(errors.New("that session is not running"))
	}
	ctx, cancel := context.WithTimeout(ctx, helperMoveLimit)
	defer cancel()
	if err = lockPair(ctx, host, entry); err != nil {
		return refused(err)
	}
	thawed := sync.OnceFunc(host.lifecycleMu.Unlock)
	defer thawed()
	// The release's job lets go of the subsession's lock.
	released := false
	defer func() {
		if !released {
			entry.lifecycleMu.Unlock()
		}
	}()
	// An end or a release may have taken the helper while this waited.
	s.mu.Lock()
	waits = s.moveWaitsLocked(entry)
	held := s.moveHeldLocked(entry, host)
	s.mu.Unlock()
	if waits != nil {
		return waits
	}
	slot, err = slots.GetHelperSlot(ctx, run)
	if errors.Is(err, store.ErrNotFound) || err == nil && slot.State == store.HelperRemoved {
		return nil
	}
	if err != nil {
		return refused(err)
	}
	if held != nil {
		return refused(held)
	}
	if err = s.publishHelperLocked(ctx, entry, host, slot, "", commitPrefix(domain.RunRunning)+taskLine(entry.task), thawed); err != nil {
		return refused(err)
	}
	// The publish let go of the session's lock at its thaw, and a hold is
	// recorded without either lock.
	s.mu.Lock()
	held = s.moveHeldLocked(entry, host)
	switch {
	case s.runs[run] != entry || entry.helper == nil || entry.endingLocked() || !entry.status.Live() || s.superCtx.Err() != nil:
		held = errHelperTaken
	case held != nil:
	case s.runs[beside] != host || !host.runsHelpersLocked() || host.finalizing:
		held = errors.New("that session was paused or stopped running while the subsession's work was published")
	}
	if held != nil {
		s.mu.Unlock()
		return refused(held)
	}
	done, err := s.recordReleaseLocked(entry, endIntent{Reason: helperMovedReason, LastUsed: entry.lastUsed})
	if err != nil {
		return refused(err)
	}
	released = true
	select {
	case <-done:
	case <-ctx.Done():
		return helperMoving(run, beside)
	}
	// A release whose try failed stops its job and waits for the next.
	s.mu.Lock()
	waits = s.moveWaitsLocked(entry)
	s.mu.Unlock()
	if waits == nil && !s.helperPlaceGone(context.WithoutCancel(ctx), run) {
		return helperMoving(run, beside)
	}
	return waits
}
