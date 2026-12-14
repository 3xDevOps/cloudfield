package scheduler

import (
	"context"
	"log/slog"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/ptyhost"
)

// noteUseLocked moves e's last use up to at. Caller holds s.mu.
func noteUseLocked(e *supervised, at time.Time) {
	if at.After(e.lastUsed) {
		e.lastUsed = at
	}
}

// NoteUse records that a person used run just now.
func (s *Scheduler) NoteUse(run domain.RunID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e := s.runs[run]; e != nil {
		noteUseLocked(e, time.Now().UTC())
	}
}

// seedLastUsed is the last use the record of r starts from: the row's, or,
// for an open row a server before the clock wrote, when its sandbox fell
// asleep or went, else now. An ended row has none.
func seedLastUsed(r *domain.Run, sc sidecar) time.Time {
	switch {
	case r.LastUsedAt != nil:
		return *r.LastUsedAt
	case r.Status.Terminal():
		return time.Time{}
	case sc.AsleepSince != nil:
		return *sc.AsleepSince
	case r.SandboxReleasedAt != nil:
		return *r.SandboxReleasedAt
	}
	return time.Now().UTC()
}

// agentAtWork reports whether e's agent works: the part of releaseHold that
// is the agent's turn, its queued prompts and the background work it waits
// for, and not the server's own work on the sandbox. A turn is known only
// from the agent's reports: an agent that reports nothing reads as working
// from its terminal's output alone. A person's pause froze the agent.
func (s *Scheduler) agentAtWork(e *supervised) bool {
	s.mu.Lock()
	paused := e.personPaused
	// A turn a shown question holds through still reports working.
	working := e.memorySaved > 0 || e.reporter != harness.ReporterNone &&
		(e.activity == domain.ActivityWorking || e.questionHeld(e.agentReport, false)) ||
		e.activity == domain.ActivityWaitingTools || e.betweenTurns
	s.mu.Unlock()
	if paused {
		return false
	}
	s.acp.mu.Lock()
	behind := len(s.acp.behind[e.runID])
	s.acp.mu.Unlock()
	if working || behind > 0 {
		return true
	}
	sess := s.acp.session(e.runID)
	if sess == nil {
		return false
	}
	st := sess.State()
	return st.TurnInFlight && len(st.Pending) == 0 || st.Compacting || st.Queued > 0 || st.Background || st.SubagentWorking || st.WakeupPending
}

// flushLastUsed moves each open session's last use up to the last input on
// its terminals and the last work its agent reported, which a turn shorter
// than a pass leaves, and to now while its agent works, then writes every
// last use that moved. A session launched since the last pass starts its
// clock here.
func (s *Scheduler) flushLastUsed(ctx context.Context) {
	now := time.Now().UTC()
	s.mu.Lock()
	var open []*supervised
	for _, e := range s.runs {
		if !e.status.Terminal() {
			open = append(open, e)
		}
	}
	s.mu.Unlock()
	for _, e := range open {
		var seen []time.Time
		for _, key := range append(s.cfg.PTY.ActiveSessions(string(ptyhost.RunShellSession(e.runID, ""))), ptyhost.RunSession(e.runID)) {
			if t, ok := s.cfg.PTY.LastInput(key); ok {
				seen = append(seen, t)
			}
		}
		if sess := s.acp.session(e.runID); sess != nil {
			seen = append(seen, sess.State().LastProgress)
		}
		working := s.agentAtWork(e)
		s.mu.Lock()
		for _, t := range append(seen, e.lastWorking) {
			noteUseLocked(e, t)
		}
		if working || e.lastUsed.IsZero() {
			noteUseLocked(e, now)
		}
		s.mu.Unlock()
	}
	moved := make(map[domain.RunID]time.Time)
	s.mu.Lock()
	for id, e := range s.runs {
		if e.lastUsed.After(e.lastUsedSaved) {
			moved[id] = e.lastUsed
		}
	}
	s.mu.Unlock()
	if err := s.cfg.Store.SetRunsLastUsed(ctx, moved); err != nil {
		slog.Warn("scheduler: record when sessions were last used", "error", err)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, at := range moved {
		if e := s.runs[id]; e != nil && at.After(e.lastUsedSaved) {
			e.lastUsedSaved = at
		}
	}
}
