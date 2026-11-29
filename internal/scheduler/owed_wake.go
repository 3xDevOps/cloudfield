package scheduler

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/control"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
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

// turnShown reports the raw reason of a parked run whose turn is still in
// progress: a quiet turn the stall check parked, or a Standard Codex turn
// waiting for an answer in its terminal. An agent's waiting summary is never
// one: its raw reason starts with the kind of wait.
func turnShown(reason string) bool {
	return strings.HasPrefix(reason, stalledReasonPrefix) || reason == appServerAskingReason
}

// showsTurn reports a parked run whose turn is still in progress, from what
// chose its state: the reason alone could be an agent's waiting summary,
// and a turn that reported a wait before it ended is still a turn. Recovery
// restores no cause, so until the first refresh the reason decides. Caller
// holds s.mu.
func (e *supervised) showsTurn() bool {
	switch e.cause {
	case "":
		return turnShown(e.reason)
	case events.CauseStall:
		return true
	}
	return e.reason == appServerAskingReason && e.cause == events.CauseTurnEnd
}

// MailHoldChanged starts over the wait for a wake of a run not yet stalled:
// its protection or its controller changed, which is when a held wake is
// tried again.
func (s *Scheduler) MailHoldChanged(run domain.RunID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if entry := s.runs[run]; entry != nil && entry.owedWake == "" {
		entry.parkedSince = time.Now().UTC()
	}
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

// readOwedWakes reads, for every parked run mail wakes, the wake it is owed
// (owedText) and applies it at once, so that little can change between a
// run's read and what is published from it. It reads the store and the
// control service outside s.mu: a wake's admission holds a run's control
// while it takes s.mu. A run whose control is busy is left for the next
// read.
func (s *Scheduler) readOwedWakes(ctx context.Context) {
	s.mu.Lock()
	owed := map[domain.RunID]owedWake{}
	for id, entry := range s.runs {
		if entry.status == domain.RunNeedsAttention && !entry.showsTurn() && s.mailWakesLocked(entry) {
			owed[id] = owedWake{turn: entry.turnStartedAt, parked: entry.parkedSince}
		}
	}
	s.mu.Unlock()
	for id, o := range owed {
		mail, err := s.cfg.Store.OldestOwedMail(ctx, id, o.turn)
		if err != nil {
			slog.Warn("scheduler: read a session's unread mail", "run", id, "error", err)
			continue
		}
		now := time.Now().UTC()
		if mail != nil {
			o.held = mail.Protected || mail.NoticeHeld
			if !o.held && mail.Attached && s.cfg.Control != nil {
				if err := s.cfg.Control.TryAdmitSnapshot(string(id), func(_ control.Snapshot, held bool) error {
					o.held = held
					return nil
				}); err != nil {
					continue
				}
			}
			if !o.held {
				o.text = owedText(id, mail, o.parked, now)
			}
		}
		s.mu.Lock()
		if entry := s.runs[id]; entry != nil {
			was := entry.owedWake
			entry.applyOwedWake(o, true, now)
			if entry.owedWake != was {
				if err := s.refreshActivityLocked(ctx, entry); err != nil {
					slog.Warn("scheduler: refresh run activity", "run", id, "error", err)
				}
			}
		}
		s.mu.Unlock()
	}
}

// owedText names mail, the oldest a parked run was to be woken by, once
// owedWakeAfter has passed since the latest of its arrival, the run's
// parking and the typing of a wake notice a member held: the wake was owed
// and no turn started. The text holds the mail's
// arrival, never its age, so the reason stays put while the run needs a
// member.
func owedText(run domain.RunID, mail *store.OwedMail, parked, now time.Time) string {
	owedSince := mail.CreatedAt
	for _, at := range []time.Time{parked, mail.NoticeTypedAt} {
		if at.After(owedSince) {
			owedSince = at
		}
	}
	if now.Sub(owedSince) < owedWakeAfter {
		return ""
	}
	at := mail.CreatedAt.UTC().Format("2006-01-02 15:04 UTC")
	first, _, _ := strings.Cut(mail.Body, "\n")
	if wait, ok := strings.CutPrefix(first, domain.WaitNoticeLead); ok && mail.From == run && strings.HasPrefix(mail.Key, "wait:") {
		// How it ended came from its owner's GitHub login, and the reason
		// reaches every member of the workspace.
		ended, _, _ := strings.Cut(strings.TrimSuffix(wait, "."), ": ")
		return ended + "; the agent was told at " + at + " and started no turn"
	}
	// The reason reaches every member of the workspace, who may not reach
	// a sender in another one; a subsession is the run's own.
	switch {
	case mail.From == run:
		return "a Cloudfield notice arrived at " + at + " and started no turn"
	case mail.FromChild:
		return "mail from subsession " + string(mail.From) + " arrived at " + at + " and started no turn"
	}
	return "mail from another session arrived at " + at + " and started no turn"
}

// applyOwedWake records what owedWakes read for entry, unless a turn or a
// parking since made it stale. While its mail is held, or the run is
// paused, the wait for a wake starts over: the wake is retried when the
// hold ends. While mail stays owed the reason keeps the item it named, so
// reading that one alone announces nothing new, and what it says of that
// item stays true. Caller holds s.mu.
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
