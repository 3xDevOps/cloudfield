package scheduler

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/cloudfield-ai/cloudfield/internal/agentstatus"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// refusedTurnsStop is how many turns in a row the model provider refuses
// before mail starts no more turns in the session.
const refusedTurnsStop = 3

// refusedStop reports an Enhanced session no mail starts a turn in, because
// the provider keeps refusing its conversation. Caller holds s.mu.
func (e *supervised) refusedStop() bool {
	return e.launchMode == domain.LaunchACP && e.refusedTurns >= refusedTurnsStop
}

// refusedReason must be called with s.mu held.
func (e *supervised) refusedReason() string {
	return domain.ProviderRefusedReasonPrefix + strconv.Itoa(e.refusedTurns) + " turns in a row"
}

// refusals are what ProviderRefused answers for a run.
type refusals struct {
	turns int
	since time.Time
}

// noteRefusals has ProviderRefused answer for entry as it is now. The caller
// holds s.mu, or has not published entry yet.
func (s *Scheduler) noteRefusals(entry *supervised) {
	if entry.refusedStop() {
		s.refused.Store(entry.runID, refusals{entry.refusedTurns, entry.refusedSince})
	} else {
		s.refused.Delete(entry.runID)
	}
}

// ProviderRefused is how many turns in a row the model provider refused in
// run and when mail stopped starting turns in it for that, zero while mail
// still does. A receipt asks it for every session, so it takes no lock that
// a write to disk is made under.
func (s *Scheduler) ProviderRefused(run domain.RunID) (turns int, since time.Time) {
	r, _ := s.refused.Load(run)
	now, _ := r.(refusals)
	return now.turns, now.since
}

// turnEnded counts the prompt turns the provider refused in a row. The
// session calls it for every prompt turn, also one a queued prompt follows
// at once, whose end turnState never sees, and one a close cut off.
func (d *acpDriver) turnEnded(entry *supervised, stop string) {
	if acp.StopReason(stop) != acp.StopReasonRefusal {
		d.s.endRefusals(entry)
		return
	}
	since := time.Now().UTC()
	d.s.mu.Lock()
	if d.s.runs[entry.runID] != entry {
		d.s.mu.Unlock()
		return
	}
	entry.refusedTurns++
	turns := entry.refusedTurns
	if turns == refusedTurnsStop {
		entry.refusedSince = since
	}
	d.s.noteRefusals(entry)
	d.s.saveRefusalsLocked(entry)
	err := d.s.writeSidecar(entry.sidecar())
	d.s.mu.Unlock()
	if err != nil {
		slog.Warn("scheduler: record the refused turn", "run", entry.runID, "error", err)
	}
	c := d.s.coordinationSeam()
	if turns != refusedTurnsStop || c == nil || !c.enabled {
		return
	}
	d.s.goMove(func() {
		ctx, cancel := context.WithTimeout(d.s.superCtx, acpSteerTimeout)
		defer cancel()
		if err := c.svc.TellRefusedSenders(ctx, entry.runID, turns, since); err != nil {
			slog.Warn("scheduler: tell senders their mail was not read", "run", entry.runID, "error", err)
		}
	})
}

// saveRefusalsLocked records entry's refused turns on its row, where a
// resume of the session finds them once it has ended.
func (s *Scheduler) saveRefusalsLocked(entry *supervised) {
	ctx, cancel := context.WithTimeout(context.Background(), acpSteerTimeout)
	defer cancel()
	if err := s.cfg.Store.SetRunRefusals(ctx, entry.runID, entry.agentSessionID, entry.refusedTurns, entry.refusedSince); err != nil && !errors.Is(err, store.ErrNotFound) {
		slog.Warn("scheduler: record the session's refused turns", "run", entry.runID, "error", err)
	}
}

// clearRefusalsLocked has entry count refused turns from zero.
func (s *Scheduler) clearRefusalsLocked(entry *supervised) {
	entry.refusedTurns, entry.refusedSince = 0, time.Time{}
	entry.parkedSince, entry.owedWake = time.Now().UTC(), ""
	s.noteRefusals(entry)
	s.saveRefusalsLocked(entry)
	if err := s.writeSidecar(entry.sidecar()); err != nil {
		slog.Warn("scheduler: record the end of the refused turns", "run", entry.runID, "error", err)
	}
}

// endRefusals starts the count of refused turns over, and reports whether
// there was one: the mail whose wakes were refused is owed again then.
func (s *Scheduler) endRefusals(entry *supervised) bool {
	s.mu.Lock()
	// A stopped agent's callback can outlast the session's record.
	if entry.refusedTurns == 0 || s.runs[entry.runID] != entry {
		s.mu.Unlock()
		return false
	}
	s.clearRefusalsLocked(entry)
	s.mu.Unlock()
	if c := s.coordinationSeam(); c != nil && c.enabled {
		c.svc.MailOwedAgain(entry.runID)
	}
	return true
}

// refusalsOver is endRefusals for a change between turns: a new
// conversation, another model, login or mode.
func (s *Scheduler) refusalsOver(entry *supervised) {
	if s.endRefusals(entry) {
		s.showRefusalsOver(entry)
	}
}

// showRefusalsOver takes entry off the refusals' reason and offers its mail.
func (s *Scheduler) showRefusalsOver(entry *supervised) {
	s.acp.reportIf(entry.runID, agentstatus.Report{State: agentstatus.Idle, Reason: agentstatus.ReasonIdle}, func(e *supervised) bool {
		return e == entry && e.agentReport.State == agentstatus.Idle && strings.HasPrefix(e.agentReport.Reason, domain.ProviderRefusedReasonPrefix)
	})
	s.acp.wakeIdle(entry.runID)
}
