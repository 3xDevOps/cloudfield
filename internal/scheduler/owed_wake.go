package scheduler

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// owedWakeAfter is how long mail may sit unread on a parked run, counted
// from the later of its arrival and the run's parking, before the run needs
// a member: a wake starts a turn within seconds, and its retries end within
// a minute.
const owedWakeAfter = 10 * time.Minute

// waitNoticeLead starts the mail that tells a run its wait resolved
// (watch.waitBody).
const waitNoticeLead = "Cloudfield: your wait "

// mailWakes reports a run whose idle agent mail starts a turn in. Caller
// holds s.mu.
func (e *supervised) mailWakes() bool {
	return e.launchMode == domain.LaunchACP || e.launchMode == domain.LaunchTUI && (e.idleWake || e.appServer)
}

// owedWake is one parked run's owed wake as read at turn and parked.
type owedWake struct {
	turn, parked time.Time
	text         string
}

// owedWakes reads, for every parked run mail wakes, the wake it is owed
// (owedText). It reads the store and the control service, so it takes s.mu
// only to list the runs: a wake's admission holds a run's control while it
// takes s.mu.
func (s *Scheduler) owedWakes(ctx context.Context) map[domain.RunID]owedWake {
	s.mu.Lock()
	owed := map[domain.RunID]owedWake{}
	for id, entry := range s.runs {
		if entry.status == domain.RunNeedsAttention && entry.mailWakes() {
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
		o.text = s.owedText(id, mail, o.parked, now)
		owed[id] = o
	}
	return owed
}

// owedText names the oldest mail a parked run was to be woken by, once
// owedWakeAfter has passed since the later of its arrival and the run's
// parking: the wake was owed and no turn started. It is empty for an
// attached subsession a member controls, whose mail waits by design. The
// text holds the mail's arrival, never its age, so the reason stays put
// while the run needs a member.
func (s *Scheduler) owedText(run domain.RunID, mail *store.OwedMail, parked, now time.Time) string {
	if mail == nil {
		return ""
	}
	owedSince := mail.CreatedAt
	if parked.After(owedSince) {
		owedSince = parked
	}
	if now.Sub(owedSince) < owedWakeAfter {
		return ""
	}
	if mail.Attached && s.cfg.Control != nil {
		if _, held := s.cfg.Control.Status(string(run)); held {
			return ""
		}
	}
	at := mail.CreatedAt.UTC().Format("2006-01-02 15:04 UTC")
	first, _, _ := strings.Cut(mail.Body, "\n")
	if wait, ok := strings.CutPrefix(first, waitNoticeLead); ok && mail.From == run && strings.HasPrefix(mail.Key, "wait:") {
		return strings.TrimSuffix(wait, ".") + "; the agent was told at " + at + " and started no turn"
	}
	return "mail from " + string(mail.From) + " has been unread since " + at + " and started no turn"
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
