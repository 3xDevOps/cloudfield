package scheduler

import (
	"context"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// returnWait is an open session's wait for a new sandbox that was refused
// for room: since when, and whether nobody asked for it. It is written with
// the session's record, so the next server takes the wait up with its
// place in the order. It ends when the sandbox is built, the session ends
// or a build fails for another reason, never for time.
type returnWait struct {
	Since      time.Time `json:"since"`
	Unattended bool      `json:"unattended,omitempty"`
}

// markReturn records whether entry's build, which ended with err, waits
// for room: a refusal for want of memory, CPU or an awake session does,
// from the first such refusal on; any other failure ends the wait. The
// caller writes the record.
func (s *Scheduler) markReturn(ctx context.Context, entry *supervised, err error) bool {
	waits := IsCapacityRefusal(err)
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	// A build a shutdown cut short has not failed: the next server tries.
	case !waits && entry.returnWaits != nil && s.superCtx.Err() != nil:
		return true
	case !waits:
		entry.returnWaits = nil
	case entry.returnWaits == nil:
		entry.returnWaits = &returnWait{Since: time.Now().UTC(), Unattended: ctx.Value(unattendedWake{}) != nil}
	}
	if waits {
		entry.returnRefused = time.Now().UTC()
	}
	return waits
}

// returnAsk is a new sandbox that waits, as the start it is in the order,
// and when it was last refused.
type returnAsk struct {
	ask     domain.StartAsk
	refused time.Time
}

// returnsWaiting lists the open sessions whose new sandbox waits for room
// and ends the wait of one whose sandbox has started.
func (s *Scheduler) returnsWaiting() []returnAsk {
	s.mu.Lock()
	defer s.mu.Unlock()
	var asks []returnAsk
	for _, e := range s.runs {
		switch {
		case e.returnWaits == nil || e.starting != nil:
		case !e.gone || e.status.Terminal():
			e.returnWaits = nil
		case e.personPaused || s.heldLocked(e.runID) != nil:
			// Nothing builds it until that ends, so it takes no place.
		default:
			asks = append(asks, returnAsk{
				ask:     domain.StartAsk{Run: e.runID, Member: e.memberID, OnMachine: e.onMachine, Unattended: e.returnWaits.Unattended, AskedAt: e.returnWaits.Since},
				refused: e.returnRefused,
			})
		}
	}
	return asks
}

// returnWaits reports whether run's new sandbox waits for room.
func (s *Scheduler) returnWaits(run domain.RunID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.runs[run]
	return entry != nil && entry.returnWaits != nil
}

// ReturnWaits reports whether a new sandbox for run that is refused for
// want of memory, CPU or an awake session waits its turn and is started by
// the scheduler, across a restart too: nil when it does, as for every open
// session.
func (s *Scheduler) ReturnWaits(_ context.Context, run domain.RunID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.runs[run]
	switch {
	case entry == nil:
		return fmt.Errorf("%w: %s is not open on this server, so nothing starts a sandbox for it", ErrNoLiveEnvironment, run)
	case entry.status.Terminal() || entry.endingLocked():
		return fmt.Errorf("%w: %s is ending, so nothing starts a sandbox for it", ErrNoLiveEnvironment, run)
	}
	return nil
}
