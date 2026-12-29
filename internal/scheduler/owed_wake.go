package scheduler

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/agentstatus"
	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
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

// behindTurnAfter is how long a message may wait behind a turn the stall
// check parked as quiet before the run needs a member.
const behindTurnAfter = 10 * time.Minute

// mailWakesLocked reports a run whose idle agent mail starts a turn in:
// coordination is on and its agent takes a wake, which a Standard session
// whose agent is not running has none to, and a session whose sandbox did
// not start has no sandbox for. One whose provider keeps refusing takes none.
// Caller holds s.mu.
func (s *Scheduler) mailWakesLocked(e *supervised) bool {
	return !e.refusedStop() && s.takesWakesLocked(e)
}

// takesWakesLocked is mailWakesLocked but for the provider's refusals.
func (s *Scheduler) takesWakesLocked(e *supervised) bool {
	return s.coordination != nil && s.coordination.enabled && (!e.gone || e.startErr == "") &&
		(e.launchMode == domain.LaunchACP || e.launchMode == domain.LaunchTUI && (e.idleWake || e.appServer) && !e.shellLocked())
}

// MailWakes reports whether mail starts a turn in run's idle agent. A turn
// in flight that asks was not refused, and its end takes the session off
// its earlier refusals.
func (s *Scheduler) MailWakes(run domain.RunID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.runs[run]
	if entry == nil {
		return false
	}
	inTurn := entry.agentReport.State == agentstatus.Working && !entry.betweenTurns
	return s.mailWakesLocked(entry) || inTurn && s.takesWakesLocked(entry)
}

// turnShown reports the raw reason of a parked run whose turn is still in
// progress: a quiet turn the stall check parked, or a Standard Codex turn
// waiting for an answer in its terminal. An agent's waiting summary is never
// one: its raw reason starts with the kind of wait.
func turnShown(reason string) bool {
	return strings.HasPrefix(reason, stalledReasonPrefix) || reason == appServerAskingReason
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
	type quietTurn struct {
		cid      runtime.ID
		standing bool
	}
	quiet := map[domain.RunID]quietTurn{}
	for id, entry := range s.runs {
		if entry.status == domain.RunNeedsAttention && !entry.midTurn && s.mailWakesLocked(entry) &&
			(entry.stalled != "" || owedWakeShows(entry.activity)) {
			owed[id] = owedWake{turn: entry.turnStartedAt, parked: entry.parkedSince}
		}
		if entry.quietTurn() {
			quiet[id] = quietTurn{cid: entry.containerID, standing: entry.behindTurn != ""}
		}
	}
	s.mu.Unlock()
	for id, q := range quiet {
		// A VM the memory brake holds frozen cannot make progress, and is
		// not this rule's: what was read before stands until it thaws.
		if s.vmFrozen(q.cid) {
			continue
		}
		text, err := s.behindTurn(ctx, id, q.standing, s.cfg.Now().UTC())
		if errors.Is(err, errTurnUnread) {
			continue
		}
		if err != nil {
			slog.Warn("scheduler: read what waits behind a session's turn", "run", id, "error", err)
			continue
		}
		s.mu.Lock()
		// While a prompt still waits the reason keeps the one it named.
		if entry := s.runs[id]; entry != nil && entry.quietTurn() && (text == "") != (entry.behindTurn == "") {
			entry.behindTurn = text
			if err := s.refreshActivityLocked(ctx, entry); err != nil {
				slog.Warn("scheduler: refresh run activity", "run", id, "error", err)
			}
		}
		s.mu.Unlock()
	}
	for id, o := range owed {
		mail, err := s.cfg.Store.OldestOwedMail(ctx, id, o.turn)
		if err != nil {
			slog.Warn("scheduler: read a session's unread mail", "run", id, "error", err)
			continue
		}
		now := time.Now().UTC()
		if mail != nil {
			known := false
			if o.held, known = s.heldMail(id, mail); !known {
				continue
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

// quietTurn reports an Enhanced run, not paused, whose turn the stall check
// parked as quiet and has not released: the runs whose agent session is
// asked what waits behind the turn. Caller holds s.mu.
func (e *supervised) quietTurn() bool {
	return e.status == domain.RunNeedsAttention && e.midTurn && e.acp && !e.paused &&
		(strings.HasPrefix(e.reason, stalledReasonPrefix) || e.stalled == domain.StallMessageBehindTurn)
}

// errTurnUnread says a run's agent session could not be asked this time.
// What was read before stands.
var errTurnUnread = errors.New("scheduler: the session's turn could not be read")

// behindTurn is the reason naming the prompt that has waited
// behindTurnAfter behind an Enhanced run's turn, empty when none has. The stall check's parking of
// the turn only says which runs to ask; the rule rests on what the agent
// session itself reports: a turn is in
// flight with no tool call open, no subagent or background task at work
// and no compaction under way; it has been silent for behindTurnAfter in this connection
// (an adopted session does not say when its turn last made progress before
// a restart); and its own queue holds a prompt, or mail not held by design
// waits unread, that has waited as long. The text holds a time, never an age.
//
// A stall that stands (standing) skips the two ages. It ends when the turn
// ends, works or makes progress, or nothing waits, except just after a
// reconnect, when the queue is empty until its prompts are delivered again.
func (s *Scheduler) behindTurn(ctx context.Context, run domain.RunID, standing bool, now time.Time) (string, error) {
	sess := s.acp.session(run)
	if sess == nil {
		return "", errTurnUnread
	}
	st := sess.State()
	if !st.TurnInFlight || st.ToolsOpen || st.Compacting || st.Background || st.SubagentWorking {
		return "", nil
	}
	mail, err := s.cfg.Store.OldestOwedMail(ctx, run, time.Time{})
	if err != nil {
		return "", err
	}
	if mail != nil {
		held, known := s.heldMail(run, mail)
		if !known {
			return "", errTurnUnread
		}
		if held {
			mail = nil
		}
	}
	if st.Queued == 0 && mail == nil {
		if standing && now.Sub(st.OpenedAt) < restartWakeGrace {
			return "", errTurnUnread
		}
		return "", nil
	}
	quietSince := st.TurnStartedAt
	for _, at := range []time.Time{st.OpenedAt, st.LastProgress} {
		if at.After(quietSince) {
			quietSince = at
		}
	}
	if standing && !st.LastProgress.IsZero() && now.Sub(st.LastProgress) < behindTurnAfter {
		return "", nil
	}
	// The store's mark outlives the queue for the prompt a turn took, so
	// only as many as the agent still holds are behind the turn.
	var oldest time.Time
	if st.Queued > 0 {
		if oldest, err = s.cfg.Store.OldestQueuedPrompt(ctx, run, st.Queued); err != nil {
			return "", err
		}
	}
	if mail != nil && (oldest.IsZero() || mail.CreatedAt.Before(oldest)) {
		oldest = mail.CreatedAt
	}
	if oldest.IsZero() || !standing && (now.Sub(oldest) < behindTurnAfter || now.Sub(quietSince) < behindTurnAfter) {
		return "", nil
	}
	var parts []string
	switch {
	case st.Queued == 1:
		parts = append(parts, "a queued message")
	case st.Queued > 1:
		parts = append(parts, fmt.Sprintf("%d queued messages", st.Queued))
	}
	plural := st.Queued > 1
	if mail != nil {
		from := mailSender(run, mail)
		if mail.Unread > 1 {
			from = fmt.Sprintf("%d unread mail items (the oldest: %s)", mail.Unread, from)
		}
		parts = append(parts, from)
		plural = plural || st.Queued > 0 || mail.Unread > 1
	}
	verb := " has"
	if plural {
		verb = " have"
	}
	return domain.BehindTurnReasonPrefix + strings.Join(parts, " and ") + verb + " waited since " + oldest.UTC().Format("2006-01-02 15:04 UTC") +
		" behind a turn that shows no progress" + domain.InterruptOrWait, nil
}

// mailSender names who sent mail to run in a reason every member of the
// workspace reads, who may not reach a sender in another one; a subsession
// is the run's own.
func mailSender(run domain.RunID, mail *store.OwedMail) string {
	switch {
	case mail.From == run:
		return "a Cloudfield notice"
	case mail.FromChild:
		return "mail from subsession " + string(mail.From)
	}
	return "mail from another session"
}

// heldMail reports mail that waits by design: its run is protected, a member
// holds its wake notice, or the run is an attached subsession a member
// controls. known is false when the run's control is busy.
func (s *Scheduler) heldMail(run domain.RunID, mail *store.OwedMail) (held, known bool) {
	if mail.Protected || mail.NoticeHeld {
		return true, true
	}
	if !mail.Attached || s.cfg.Control == nil {
		return false, true
	}
	err := s.cfg.Control.TryAdmitSnapshot(string(run), func(_ control.Snapshot, controlled bool) error {
		held = controlled
		return nil
	})
	return held, err == nil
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
		// The reason reaches every member of the workspace, so it says
		// neither what the condition names nor how it ended.
		spec, state, _ := strings.Cut(strings.TrimSuffix(wait, "."), " ")
		state, _, _ = strings.Cut(state, ": ")
		condition, _ := protocol.ParseWaitSpec(spec)
		return cmp.Or(waitName[condition.Kind], "a condition") + " " + state + "; the agent was told at " + at + " and started no turn"
	}
	return mailSender(run, mail) + " arrived at " + at + " and started no turn"
}

// applyOwedWake records what owedWakes read for entry, unless a turn or a
// parking since made it stale. While its mail is held, or the run is
// paused, the wait for a wake starts over: the wake is retried when the
// hold ends. While mail stays owed the reason keeps the item it named, so
// reading that one alone announces nothing new, and what it says of that
// item stays true. Caller holds s.mu.
func (e *supervised) applyOwedWake(o owedWake, read bool, now time.Time) {
	switch {
	case e.paused && e.asleepSince.IsZero(), e.personPaused, read && o.held && o.turn.Equal(e.turnStartedAt) && o.parked.Equal(e.parkedSince),
		// A state the rule does not replace, such as a disconnected agent,
		// is one no wake reaches: leaving it is when a wake is tried.
		e.stalled == "" && !owedWakeShows(e.activity):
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

// Warning is the Enhanced session's warning run shows beside its reason
// while it shows activity, empty when it shows none.
func (s *Scheduler) Warning(run domain.RunID, activity domain.RunActivity) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.runs[run]
	if note := s.operatorNoteLocked(run, entry); note != "" {
		return note
	}
	if entry != nil && entry.activity == activity {
		return entry.warned
	}
	return ""
}
