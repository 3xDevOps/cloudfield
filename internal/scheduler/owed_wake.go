package scheduler

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/control"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// owedWakeAfter is how long mail may sit unread on a parked run, counted
// from the latest of its arrival, the run's parking and the end of a hold,
// before the run needs a member: a wake starts a turn within seconds, and
// its retries end within a minute.
const owedWakeAfter = 10 * time.Minute

// restartWakeGrace is how long after a restart a parked run's mail is not
// yet owed: the new process tries every wake again, and what held the mail
// before the restart is not recorded.
const restartWakeGrace = 2 * time.Minute

// mailWakesLocked reports a run whose idle agent mail starts a turn in:
// coordination is on and its agent takes a wake. Caller holds s.mu.
func (s *Scheduler) mailWakesLocked(e *supervised) bool {
	return s.coordination != nil && s.coordination.enabled &&
		(e.launchMode == domain.LaunchACP || e.launchMode == domain.LaunchTUI && (e.idleWake || e.appServer))
}

// turnShown reports the public reason of a parked run whose turn is still
// in progress: a quiet turn the stall check parked, or a Standard Codex turn
// waiting for an answer in its terminal.
func turnShown(reason string) bool {
	return strings.HasPrefix(reason, stalledReasonPrefix) || reason == appServerAskingReason
}

// owedWakeShows reports an activity an owed wake replaces: a wait or a turn
// that ended. A reported success or failure keeps its own state, which
// carries the review a new reason would clear.
func owedWakeShows(activity domain.RunActivity) bool {
	switch activity {
	case domain.ActivityWaiting, domain.ActivityWaitingAgents, domain.ActivityWaitingCI, domain.ActivityWaitingTools, domain.ActivityAnswered:
		return true
	}
	return false
}

// owedWake is one parked run's owed wake as read at turn and parked. held
// says its mail waits by design: the run is protected, a member holds its
// wake notice, or it is an attached subsession a member controls.
type owedWake struct {
	turn, parked time.Time
	text         string
	held         bool
}

// owedWakes reads, for every parked run mail wakes, the wake it is owed
// (owedText). It reads the store and the control service, so it takes s.mu
// only to list the runs: a wake's admission holds a run's control while it
// takes s.mu. A run whose control is busy is left for the next read.
func (s *Scheduler) owedWakes(ctx context.Context) map[domain.RunID]owedWake {
	s.mu.Lock()
	owed := map[domain.RunID]owedWake{}
	for id, entry := range s.runs {
		if entry.status == domain.RunNeedsAttention && !turnShown(entry.reason) && s.mailWakesLocked(entry) {
			owed[id] = owedWake{turn: entry.turnStartedAt, parked: entry.parkedSince}
		}
	}
	s.mu.Unlock()
	now := time.Now().UTC()
	for id, o := range owed {
		mail, err := s.cfg.Store.OldestOwedMail(ctx, id, o.turn)
		if err != nil {
			slog.Warn("scheduler: read a session's unread mail", "run", id, "error", err)
			delete(owed, id)
			continue
		}
		if mail != nil {
			o.held = mail.Protected || mail.NoticeHeld
			if !o.held && mail.Attached && s.cfg.Control != nil {
				if err := s.cfg.Control.TryAdmitSnapshot(string(id), func(_ control.Snapshot, held bool) error {
					o.held = held
					return nil
				}); err != nil {
					delete(owed, id)
					continue
				}
			}
			if !o.held {
				o.text = owedText(id, mail, o.parked, now)
			}
		}
		owed[id] = o
	}
	return owed
}

// owedText names mail, the oldest a parked run was to be woken by, once
// owedWakeAfter has passed since the later of its arrival and the run's
// parking: the wake was owed and no turn started. The text holds the mail's
// arrival, never its age, so the reason stays put while the run needs a
// member.
func owedText(run domain.RunID, mail *store.OwedMail, parked, now time.Time) string {
	owedSince := mail.CreatedAt
	if parked.After(owedSince) {
		owedSince = parked
	}
	if now.Sub(owedSince) < owedWakeAfter {
		return ""
	}
	at := mail.CreatedAt.UTC().Format("2006-01-02 15:04 UTC")
	first, _, _ := strings.Cut(mail.Body, "\n")
	if wait, ok := strings.CutPrefix(first, domain.WaitNoticeLead); ok && mail.From == run && strings.HasPrefix(mail.Key, "wait:") {
		return strings.TrimSuffix(wait, ".") + "; the agent was told at " + at + " and started no turn"
	}
	return "mail from " + string(mail.From) + " has been unread since " + at + " and started no turn"
}

// applyOwedWake records what owedWakes read for entry, unless a turn or a
// parking since made it stale. While its mail is held, or the run is
// paused, the wait for a wake starts over: the wake is retried when the
// hold ends. While mail stays owed the reason keeps the item it named, so
// reading that one alone announces nothing new. Caller holds s.mu.
func (e *supervised) applyOwedWake(o owedWake, read bool, now time.Time) {
	switch {
	case e.paused && e.asleepSince.IsZero(), read && o.held && o.turn.Equal(e.turnStartedAt) && o.parked.Equal(e.parkedSince):
		e.parkedSince, e.owedWake = now, ""
	case read && o.turn.Equal(e.turnStartedAt) && o.parked.Equal(e.parkedSince) && (o.text == "" || e.owedWake == ""):
		e.owedWake = o.text
	}
}

// Stalled names the fact that makes run stalled while it shows activity,
// empty when it is not.
func (s *Scheduler) Stalled(run domain.RunID, activity domain.RunActivity) domain.Stall {
	s.mu.Lock()
	defer s.mu.Unlock()
	if entry := s.runs[run]; entry != nil && entry.activity == activity {
		return entry.stalled
	}
	return ""
}
