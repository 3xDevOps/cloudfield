package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// returnWait is an open session's wait for a new sandbox that was refused
// for room: since when, and whether nobody asked for it. It is written with
// the session's record, so the next server takes the wait up.
type returnWait struct {
	Since      time.Time `json:"since"`
	Unattended bool      `json:"unattended,omitempty"`
}

// returnsWait reports whether this server keeps a refused new sandbox
// waiting: it does once a limit on awake sessions or a CPU floor is set,
// and without one a refused build fails as it always has.
func (s *Scheduler) returnsWait(ctx context.Context) (bool, error) {
	settings, err := s.cfg.Store.AwakeSettings(ctx)
	if err != nil {
		return false, fmt.Errorf("scheduler: read the awake settings: %w", err)
	}
	return awakeLimit(settings) > 0 || settings.CPUFloor > 0, nil
}

// markReturn records whether entry's build, which ended with err, waits
// for room: a refusal for want of memory, CPU or an awake session does,
// from the first such refusal on; any other failure ends the wait. The
// caller writes the record.
func (s *Scheduler) markReturn(ctx context.Context, entry *supervised, err error) bool {
	waits := IsCapacityRefusal(err)
	if waits {
		var readErr error
		if waits, readErr = s.returnsWait(context.WithoutCancel(ctx)); readErr != nil {
			slog.Warn("scheduler: a refused sandbox does not wait for room", "run", entry.runID, "error", readErr)
		}
	}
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
	return waits
}

// returnsWaiting lists the open sessions whose new sandbox waits for room,
// as the starts they are in the order, and ends the wait of one whose
// sandbox has started.
func (s *Scheduler) returnsWaiting() []domain.StartAsk {
	s.mu.Lock()
	defer s.mu.Unlock()
	var asks []domain.StartAsk
	for _, e := range s.runs {
		switch {
		case e.returnWaits == nil || e.starting != nil:
		case !e.gone || e.status.Terminal():
			e.returnWaits = nil
		default:
			asks = append(asks, domain.StartAsk{Run: e.runID, Member: e.memberID, Unattended: e.returnWaits.Unattended, AskedAt: e.returnWaits.Since})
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

// expireReturns ends the wait of each session whose new sandbox found no
// room within wait: it shows that its sandbox did not start, and a person
// resumes it, as after any other failed start.
func (s *Scheduler) expireReturns(now time.Time, wait time.Duration) {
	var over []*supervised
	s.mu.Lock()
	for _, e := range s.runs {
		if e.returnWaits == nil || e.starting != nil || now.Sub(e.returnWaits.Since) <= wait {
			continue
		}
		e.returnWaits = nil
		if err := s.writeSidecar(e.sidecar()); err != nil {
			slog.Warn("scheduler: record that a session no longer waits for a sandbox", "run", e.runID, "error", err)
		}
		over = append(over, e)
	}
	s.mu.Unlock()
	for _, e := range over {
		slog.Info("scheduler: a session found no room for a new sandbox within the start wait", "run", e.runID, "waited", wait)
		s.showNotStarted(s.superCtx, e)
	}
}

// ReturnWaits reports whether a new sandbox for run that is refused for
// want of memory, CPU or an awake session waits its turn and is started by
// the scheduler, across a restart too: nil when it does, as for every
// session open on a server with a limit on awake sessions or a CPU floor.
func (s *Scheduler) ReturnWaits(ctx context.Context, run domain.RunID) error {
	switch on, err := s.returnsWait(ctx); {
	case err != nil:
		return err
	case !on:
		return errors.New("scheduler: a refused sandbox does not wait on this server: neither max_awake_sessions nor cpu_floor is set")
	}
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
