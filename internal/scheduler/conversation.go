package scheduler

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
)

// setConversationError records why entry's conversation is not open, empty
// once one is, and publishes the change with the session's sleep state. A
// session that is ending publishes none: the Activity feed would list it as
// awake.
func (s *Scheduler) setConversationError(entry *supervised, why string) {
	s.mu.Lock()
	changed := entry.conversationErr != why && s.runs[entry.runID] == entry
	ending := entry.closing || entry.killRequested || entry.status.Terminal()
	var err error
	if changed {
		entry.conversationErr = why
		err = s.writeSidecar(entry.sidecar())
	}
	s.mu.Unlock()
	if err != nil {
		slog.Warn("scheduler: record why the conversation is not open", "run", entry.runID, "error", err)
	}
	if changed && !ending {
		s.publishSleep(entry)
	}
}

// conversationWaits reports whether run's conversation is not open for want
// of a person's choice.
func (s *Scheduler) conversationWaits(run domain.RunID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.runs[run]
	return entry != nil && entry.conversationErr != ""
}

// moving reports whether a move to another account holds run.
func (s *Scheduler) moving(run domain.RunID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.runs[run]
	return entry != nil && entry.moving
}

// neverPrompted reports whether conversation, which entry records, was sent
// no prompt, so the agent stored nothing a new one would lose: the Enhanced
// host started it, the agent's terminal never held it, and the item log
// shows no turn since. A log that cannot be read says nothing.
func (s *Scheduler) neverPrompted(entry *supervised, conversation string) bool {
	s.mu.Lock()
	own := entry.ownConversation == conversation
	s.mu.Unlock()
	if !own {
		return false
	}
	log, err := s.openItemLog(entry.runID)
	if err != nil || log == nil {
		return false
	}
	defer func() { _ = log.Close() }()
	return acphost.Unprompted(log)
}

// forgetConversation clears the conversation entry records, for the person
// who chose to start a new one. The timeline holds the one it was from the
// moment the session's record no longer does.
func (s *Scheduler) forgetConversation(ctx context.Context, entry *supervised, actor domain.MemberID) error {
	run, err := s.cfg.Store.GetRun(ctx, entry.runID)
	if err != nil {
		return fmt.Errorf("load session: %w", err)
	}
	s.mu.Lock()
	old := cmp.Or(run.HarnessSessionID, entry.agentSessionID)
	s.mu.Unlock()
	if err = s.cfg.Store.SetRunAgentSession(ctx, entry.runID, ""); err != nil {
		return fmt.Errorf("clear the recorded conversation: %w", err)
	}
	note := "started a new conversation"
	if old != "" {
		note += "; the earlier one was " + old
	}
	s.publishTimeline(ctx, run.WorkspaceID, run.ID, actor, events.TimelineNote, note)
	if err = s.acp.persist(entry, func() { entry.agentSessionID, entry.conversationLeft, entry.conversationChosen = "", true, true }); err != nil {
		return fmt.Errorf("clear the recorded conversation: %w", err)
	}
	return nil
}

// OpenConversation opens the conversation of a live session that has none
// open: it restores the one the session records, or, anew, starts another
// in its place with a brief of the earlier one, as it also does when the
// session records none. Neither touches the sandbox. It reports whether the
// recorded one was restored, or why no conversation opened.
func (s *Scheduler) OpenConversation(ctx context.Context, run domain.RunID, actor domain.MemberID, anew bool) (restored bool, err error) {
	s.mu.Lock()
	entry := s.runs[run]
	s.mu.Unlock()
	if entry == nil {
		return false, fmt.Errorf("%w: session has no live sandbox", ErrInvalidTransition)
	}
	if err = entry.lockLifecycle(ctx); err != nil {
		return false, err
	}
	defer entry.lifecycleMu.Unlock()
	s.mu.Lock()
	var refusal error
	switch {
	case s.runs[run] != entry || entry.containerID == "" || entry.status.Terminal() || entry.retained || entry.destroyPending || entry.finalizing:
		refusal = fmt.Errorf("%w: session has no live sandbox", ErrInvalidTransition)
	case !entry.asleepSince.IsZero():
		refusal = fmt.Errorf("%w: session is asleep; wake it first", ErrInvalidTransition)
	case entry.paused:
		refusal = fmt.Errorf("%w: session is paused; resume it first", ErrInvalidTransition)
	case entry.switching != "":
		refusal = ErrSwitching
	case entry.moving:
		refusal = ErrMoving
	case entry.launchMode != domain.LaunchACP || entry.spare != nil:
		refusal = fmt.Errorf("%w: only an Enhanced session's conversation opens this way", ErrInvalidTransition)
	}
	s.mu.Unlock()
	if refusal != nil {
		return false, refusal
	}
	return s.acp.reopen(ctx, entry, actor, anew)
}
