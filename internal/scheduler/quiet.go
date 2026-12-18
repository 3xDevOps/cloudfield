package scheduler

import (
	"context"
	"fmt"
	"time"
)

// SleepHolds reports what keeps this server from stopping while nothing
// uses it, one line each, empty when nothing does: a session or terminal
// that holds a container or VM, awake, paused in memory or spare, a start
// in flight, a session end still owed, or another restart under way.
// Sessions whose sandbox is stopped, saved to disk or gone hold nothing.
// Anything it cannot tell is a hold.
//
// With closeStarts and no hold it also refuses every start from then on,
// as CloseStarts does, in the same hold of admission that found nothing,
// and returns what admits starts again.
func (s *Scheduler) SleepHolds(ctx context.Context, closeStarts bool) ([]string, func()) {
	select {
	case <-s.RecoveryReady():
	default:
		return []string{"sessions from before this start are not recovered yet"}, nil
	}
	if s.rebooting.Load() {
		return []string{"the server is preparing to reboot"}, nil
	}
	s.mu.Lock()
	updates := s.updates
	s.mu.Unlock()
	if updates != nil && updates.Waiting(ctx) {
		return []string{"a server update is about to apply"}, nil
	}
	select {
	case s.capacityGate <- struct{}{}:
	case <-ctx.Done():
		return []string{"state unknown: " + ctx.Err().Error()}, nil
	case <-time.After(time.Second):
		return []string{"a session is starting or waking"}, nil
	}
	defer func() { <-s.capacityGate }()
	if s.startsClosed {
		return []string{"a server update has closed admission"}, nil
	}
	var holds []string
	hold := func(n int, one, many string) {
		switch {
		case n == 1:
			holds = append(holds, one)
		case n > 1:
			holds = append(holds, fmt.Sprintf(many, n))
		}
	}
	busy := s.working(ctx)
	if busy.Unknown {
		holds = append(holds, "state unknown: the active sessions could not be read")
	}
	hold(busy.Runs, "1 session is awake", "%d sessions are awake")
	hold(max(busy.Starting, s.admittedStarts()), "1 session is starting or waking", "%d sessions are starting or waking")
	hold(busy.Shells, "1 terminal is attached", "%d terminals are attached")
	var paused, spares, ends int
	s.mu.Lock()
	for _, e := range s.runs {
		switch {
		case e.end != nil || e.endDone != nil:
			ends++
		case e.noSandbox() && e.starting == nil:
		case e.spare != nil:
			spares++
		case e.sleeping || e.waking != nil || !e.asleepSince.IsZero() && e.asleepRunning:
			paused++
		}
	}
	spares = max(spares, int(s.sparesKept.Load()), len(s.sparesGoing), len(s.spareVMs))
	terminals := len(s.terminals)
	s.mu.Unlock()
	hold(paused, "1 session is paused in memory or changing state", "%d sessions are paused in memory or changing state")
	hold(spares, "1 spare session is kept", "%d spare sessions are kept")
	hold(ends, "1 session's end is not finished", "%d sessions' ends are not finished")
	hold(terminals, "1 member environment is running", "%d member environments are running")
	if len(holds) > 0 || !closeStarts {
		return holds, nil
	}
	s.startsClosed = true
	return nil, func() {
		s.capacityGate <- struct{}{}
		s.startsClosed = false
		<-s.capacityGate
	}
}
