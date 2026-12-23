package scheduler

import (
	"context"
	"log/slog"
	"strconv"
	"strings"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/3xDevOps/cloudfield/internal/agentstatus"
	"github.com/3xDevOps/cloudfield/internal/domain"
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

// ProviderRefused is how many turns in a row the model provider refused in
// run and when mail stopped starting turns in it for that, zero while mail
// still does.
func (s *Scheduler) ProviderRefused(run domain.RunID) (turns int, since time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if entry := s.runs[run]; entry != nil && entry.refusedStop() {
		return entry.refusedTurns, entry.refusedSince
	}
	return 0, time.Time{}
}

// turnEnded counts the prompt turns the provider refused in a row. The
// session calls it for every prompt turn, also one a queued prompt follows
// at once, whose end turnState never sees.
func (d *acpDriver) turnEnded(entry *supervised, stop string) {
	if acp.StopReason(stop) != acp.StopReasonRefusal {
		d.s.endRefusals(entry)
		return
	}
	turns, since := 0, time.Now().UTC()
	d.record(entry, func() {
		entry.refusedTurns++
		if turns = entry.refusedTurns; turns == refusedTurnsStop {
			entry.refusedSince = since
		}
	})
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

// endRefusals starts the count of refused turns over, and reports whether
// mail had stopped starting turns: it is owed again then.
func (s *Scheduler) endRefusals(entry *supervised) bool {
	s.mu.Lock()
	stopped := entry.refusedTurns >= refusedTurnsStop
	if entry.refusedTurns == 0 {
		s.mu.Unlock()
		return false
	}
	entry.refusedTurns, entry.refusedSince = 0, time.Time{}
	if stopped {
		entry.parkedSince, entry.owedWake = time.Now().UTC(), ""
	}
	err := s.writeSidecar(entry.sidecar())
	s.mu.Unlock()
	if err != nil {
		slog.Warn("scheduler: record the end of the refused turns", "run", entry.runID, "error", err)
	}
	if c := s.coordinationSeam(); stopped && c != nil && c.enabled {
		c.svc.MailOwedAgain(entry.runID)
	}
	return stopped
}

// refusalsOver is endRefusals for a change a person made between turns: a
// new conversation, another model, login or mode.
func (s *Scheduler) refusalsOver(entry *supervised) {
	if !s.endRefusals(entry) {
		return
	}
	s.acp.reportIf(entry.runID, agentstatus.Report{State: agentstatus.Idle, Reason: agentstatus.ReasonIdle}, func(e *supervised) bool {
		return e == entry && e.agentReport.State == agentstatus.Idle && strings.HasPrefix(e.agentReport.Reason, domain.ProviderRefusedReasonPrefix)
	})
	s.acp.wakeIdle(entry.runID)
}
