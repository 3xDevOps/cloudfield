package scheduler

import (
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// keepsCardLocked reports whether a sleep of e keeps a request its agent
// waits on: an Enhanced session on the ACP driver in a VM that halts in
// memory, where the agent's connection stays attached and the request stays
// pending on it. A save or a stop would end that connection, so every other
// session with a request stays awake. Caller holds s.mu.
func (s *Scheduler) keepsCardLocked(e *supervised) bool {
	if !s.cfg.SleepWaiting || !e.acp || e.appServer || e.launchMode != domain.LaunchACP {
		return false
	}
	_, halts := s.cfg.Runtime.(runtime.HaltRuntime)
	_, saving := s.saver(e.containerID)
	return halts && saving && s.vmUnloadAfter() > 0
}

func (s *Scheduler) keepsCard(run domain.RunID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.runs[run]
	return entry != nil && s.keepsCardLocked(entry)
}

// holdsCardLocked reports a session whose agent waits on a request that its
// sleep keeps, or kept. Mail does not wake it: its turn is still in flight.
// Caller holds s.mu.
func (s *Scheduler) holdsCardLocked(e *supervised) bool {
	return len(e.pendingInputs) > 0 && s.keepsCardLocked(e)
}

// cardWaits is holdsCardLocked, read from the agent's session too: it holds
// the request of a VM a restart took up before the run records it again. No
// clock saves or stops such a session, and its answer wakes it first.
func (s *Scheduler) cardWaits(run domain.RunID) bool {
	s.mu.Lock()
	entry := s.runs[run]
	held := entry != nil && s.holdsCardLocked(entry)
	s.mu.Unlock()
	if held {
		return true
	}
	sess := s.acp.session(run)
	return sess != nil && len(sess.State().Pending) > 0 && s.keepsCard(run)
}

// sleepsDisconnected reports whether run's VM may sleep with no agent
// session: its last open failed, and nothing opens or stops its agent now.
func (s *Scheduler) sleepsDisconnected(run domain.RunID) bool {
	if !s.cfg.SleepWaiting {
		return false
	}
	d := s.acp
	d.mu.Lock()
	defer d.mu.Unlock()
	r := d.runs[run]
	return r != nil && r.session == nil && r.err != nil && !r.ended && d.ops[run] == nil && d.opening[run] == nil
}
