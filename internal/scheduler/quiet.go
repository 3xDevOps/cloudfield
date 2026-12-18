package scheduler

import (
	"context"
	"fmt"
	"time"
)

// SleepHolds reports what keeps this server from stopping while nothing
// uses it, one line each, empty when nothing does: a session or terminal
// that holds a container or VM, awake, paused in memory or spare, a
// working session the server saved to make room and wakes by itself, a
// start in flight, a session end still owed, or another restart under way.
// Sessions whose sandbox is stopped, saved to disk or gone hold nothing,
// until a sandbox nobody used is due for release (NextRelease).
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
	if s.startsClosed > 0 {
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
	var paused, saved, spares, ends int
	s.mu.Lock()
	for _, e := range s.runs {
		switch {
		case e.end != nil || e.endDone != nil:
			ends++
		case e.noSandbox() && e.starting == nil:
		case e.spare != nil:
			spares++
		case e.memorySaved > 0:
			saved++
		case e.sleeping || e.waking != nil || e.memorySaving > 0 || e.pausedAwake() || !e.asleepSince.IsZero() && e.asleepRunning:
			paused++
		}
	}
	spares = max(spares, int(s.sparesKept.Load()), len(s.sparesGoing), len(s.spareVMs))
	terminals := len(s.terminals)
	s.mu.Unlock()
	hold(paused, "1 session is paused in memory or changing state", "%d sessions are paused in memory or changing state")
	hold(saved, "1 working session waits for memory", "%d working sessions wait for memory")
	hold(spares, "1 spare session is kept", "%d spare sessions are kept")
	hold(ends, "1 session's end is not finished", "%d sessions' ends are not finished")
	hold(terminals, "1 member environment is running", "%d member environments are running")
	due, _ := s.NextRelease(time.Now().UTC())
	hold(due, "1 unused session's sandbox is due for release", "%d unused sessions' sandboxes are due for release")
	if len(holds) > 0 || !closeStarts {
		return holds, nil
	}
	return nil, s.closeStartsLocked()
}

// NextRelease reports how many sandboxes of open sessions nobody uses are
// due for release at now, and when the next one after them is, zero when
// none will be. Only a running server releases them. It leaves out every
// sandbox no release takes whatever its clock says (releaseHold).
func (s *Scheduler) NextRelease(now time.Time) (due int, next time.Time) {
	type candidate struct {
		e  *supervised
		at time.Time
	}
	var candidates []candidate
	s.mu.Lock()
	for _, e := range s.runs {
		switch {
		case e.gone || e.end != nil || e.endDone != nil || e.releaseHoldLocked() != "":
		case e.releaseDue != "" && !e.asleepSince.IsZero():
			candidates = append(candidates, candidate{e, now})
		case s.cfg.RunReleaseAfter > 0 && !e.lastUsed.IsZero():
			candidates = append(candidates, candidate{e, e.lastUsed.Add(s.cfg.RunReleaseAfter)})
		}
	}
	s.mu.Unlock()
	for _, c := range candidates {
		switch {
		case s.agentAtWork(c.e):
		case !c.at.After(now):
			due++
		case next.IsZero() || c.at.Before(next):
			next = c.at
		}
	}
	return due, next
}
