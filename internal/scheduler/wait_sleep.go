package scheduler

import (
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// keepsCardLocked reports whether a sleep of e would keep a request its
// agent waits on: an Enhanced session on the ACP driver in a VM that halts
// in memory, where the agent's connection stays attached and the request
// stays pending on it. A save or a stop would end that connection, so every
// other session with a request stays awake. Caller holds s.mu.
func (s *Scheduler) keepsCardLocked(e *supervised) bool {
	if !s.cfg.SleepWaiting || !e.acp || e.appServer || e.launchMode != domain.LaunchACP {
		return false
	}
	_, halts := s.cfg.Runtime.(runtime.HaltRuntime)
	_, saving := s.saver(e.containerID)
	return halts && saving && s.vmUnloadAfter() > 0
}

// holdsCardLocked reports a session that sleeps with a request its agent
// waits on. No clock saves it, a shortage of memory saves it last, mail
// does not wake it, as its turn is still in flight, and its answer wakes it
// first. Caller holds s.mu.
func holdsCardLocked(e *supervised) bool {
	return e.asleepCard && !e.asleepSince.IsZero()
}

func (s *Scheduler) holdsCard(run domain.RunID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.runs[run]
	return e != nil && holdsCardLocked(e)
}

// keepsCard reports whether run's agent may wait on a request asleep: one
// that sleeps does as it fell asleep, one falling asleep as the settings
// say now.
func (s *Scheduler) keepsCard(run domain.RunID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.runs[run]
	switch {
	case e == nil:
		return false
	case !e.asleepSince.IsZero() && !e.sleeping:
		return holdsCardLocked(e)
	}
	return s.keepsCardLocked(e)
}

// sleepsDisconnected reports whether run's VM may sleep with no agent
// session: its last open failed, and nothing opens or stops its agent now.
// Its wake opens the agent again.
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
