package scheduler

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/control"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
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

// behindTurnAfter is how long a message may wait behind a turn the stall
// check parked as quiet before the run needs a member.
const behindTurnAfter = 30 * time.Minute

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
		parked                     time.Time
		cid                        runtime.ID
		mailWakes, saved, standing bool
	}
	quiet := map[domain.RunID]quietTurn{}
	for id, entry := range s.runs {
		if entry.status == domain.RunNeedsAttention && !entry.midTurn && s.mailWakesLocked(entry) &&
			(entry.stalled != "" || owedWakeShows(entry.activity)) {
			owed[id] = owedWake{turn: entry.turnStartedAt, parked: entry.parkedSince}
		}
		if entry.quietTurn() {
			quiet[id] = quietTurn{parked: entry.parkedSince, cid: entry.containerID, mailWakes: s.mailWakesLocked(entry),
				saved: entry.paused, standing: entry.behindTurn != ""}
		}
	}
	s.mu.Unlock()
	for id, q := range quiet {
		text, err := s.behindTurn(ctx, id, q.mailWakes, q.saved || s.vmFrozen(q.cid), q.standing, s.cfg.Now().UTC())
		if errors.Is(err, errTurnUnread) {
			continue
		}
		if err != nil {
			slog.Warn("scheduler: read what waits behind a session's turn", "run", id, "error", err)
			continue
		}
		s.mu.Lock()
		// While something still waits the reason keeps what it named,
		// unless the server took hold of the run or let it go: what to do
		// about it changed.
		heldNow := func(reason string) bool { return strings.HasSuffix(reason, domain.GoesOnWithMemory) }
		if entry := s.runs[id]; entry != nil && entry.quietTurn() && entry.parkedSince.Equal(q.parked) &&
			((text == "") != (entry.behindTurn == "") || text != "" && heldNow(text) != heldNow(entry.behindTurn)) {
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

// quietTurn reports an Enhanced run whose turn the stall check parked as
// quiet and has not released, a person not having paused it: the runs whose
// agent session is asked what waits behind the turn. A run saved to disk
// with its turn in flight is one: the server holds it. Caller holds s.mu.
func (e *supervised) quietTurn() bool {
	return e.status == domain.RunNeedsAttention && e.midTurn && e.acp && (!e.paused || !e.asleepSince.IsZero()) &&
		(strings.HasPrefix(e.reason, stalledReasonPrefix) || e.stalled == domain.StallMessageBehindTurn)
}

// errTurnUnread says what waits behind a run's turn could not be read this
// time: its control is busy, or its agent session is not open. What was
// read before stands.
var errTurnUnread = errors.New("scheduler: the session's turn could not be read")

// behindTurn names what has waited behindTurnAfter behind an Enhanced
// run's turn, empty when nothing has. It rests on what the agent session
// itself reports, never on the stall check's guess: a turn is in flight,
// its last progress is behindTurnAfter old, and a prompt its queue still
// holds or mail no inbox read has returned, not held by design (heldMail),
// has waited as long. A run the server holds for memory (held: its VM
// frozen or saved) reports nothing and cannot go on: what waits for it is
// named with that reason. The text holds a time, never an age.
//
// A stall that stands is announced once: it ends when the turn ends or
// nothing waits any more, not because a restart, an adopted session or a
// prompt not yet redelivered left a fact unread for a while.
func (s *Scheduler) behindTurn(ctx context.Context, run domain.RunID, mailWakes, held, standing bool, now time.Time) (string, error) {
	// Silence is counted in this connection only: an adopted session does
	// not say when its turn last made progress before the restart.
	var quietSince time.Time
	var turn time.Time
	prompts, known := 0, false
	sess := s.acp.session(run)
	switch {
	case sess != nil:
		st := sess.State()
		// A turn with a tool call open, a subagent at work or a compaction
		// under way is working, however long it says nothing.
		if !held && (!st.TurnInFlight || st.ToolsOpen || st.Compacting || st.Background || st.SubagentWorking) {
			return "", nil
		}
		turn = st.TurnStartedAt
		prompts, known = st.Queued, true
		for _, at := range []time.Time{st.TurnStartedAt, st.OpenedAt, st.LastProgress} {
			if at.After(quietSince) {
				quietSince = at
			}
		}
		// A turn that made progress since is no longer this rule's.
		if standing && !held && !st.LastProgress.IsZero() && now.Sub(st.LastProgress) < behindTurnAfter {
			return "", nil
		}
	case !held:
		return "", errTurnUnread
	}
	var oldest time.Time
	unread := false
	if mailWakes {
		// Mail from before the turn started is what the turn was started
		// for, not something behind it.
		mail, err := s.cfg.Store.OldestOwedMail(ctx, run, turn)
		if err != nil {
			return "", err
		}
		if mail != nil {
			byDesign, sure := s.heldMail(run, mail)
			unread = !sure
			if sure && !byDesign {
				oldest = mail.CreatedAt
			}
		}
	}
	// The store's mark outlives the queue for the prompt a turn took, so
	// only as many as the agent still holds are behind the turn. A run
	// with no open agent session, and a stall that stands over an empty
	// queue, go by every mark: the queue is empty until an adopted
	// session's prompts are delivered again.
	if !known || standing && prompts == 0 {
		known, prompts = false, 0
	}
	if prompts > 0 || !known {
		prompt, err := s.cfg.Store.OldestQueuedPrompt(ctx, run, prompts)
		if err != nil {
			return "", err
		}
		if !prompt.IsZero() && (oldest.IsZero() || prompt.Before(oldest)) {
			oldest = prompt
		}
	}
	switch {
	case oldest.IsZero() && unread:
		return "", errTurnUnread
	case oldest.IsZero():
		return "", nil
	case standing:
	case now.Sub(oldest) < behindTurnAfter, !held && now.Sub(quietSince) < behindTurnAfter:
		return "", nil
	}
	at := oldest.UTC().Format("2006-01-02 15:04 UTC")
	if held {
		return "the server holds this session for memory and a message has waited since " + at + domain.GoesOnWithMemory, nil
	}
	return "a message has waited since " + at + " behind a turn that shows no progress" + domain.InterruptOrWait, nil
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
	case e.paused && e.asleepSince.IsZero(), read && o.held && o.turn.Equal(e.turnStartedAt) && o.parked.Equal(e.parkedSince),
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
