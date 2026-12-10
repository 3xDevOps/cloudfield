package scheduler

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
)

// setConversationError records why entry's conversation is not open, empty
// once one is, and whether Cloudfield can bring a Standard session's back
// by itself, and publishes the change with the session's sleep state.
func (s *Scheduler) setConversationError(entry *supervised, why string, returns bool) {
	returns = returns && why != ""
	s.mu.Lock()
	changed := (entry.conversationErr != why || entry.resumable != returns) && s.runs[entry.runID] == entry
	var err error
	if changed {
		entry.conversationErr, entry.resumable = why, returns
		err = s.writeSidecar(entry.sidecar())
	}
	s.mu.Unlock()
	if err != nil {
		slog.Warn("scheduler: record why the conversation is not open", "run", entry.runID, "error", err)
	}
	if changed {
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
	if err = s.acp.persist(entry, func() { entry.agentSessionID, entry.conversationLeft = "", true }); err != nil {
		return fmt.Errorf("clear the recorded conversation: %w", err)
	}
	return nil
}

// OpenConversation opens the conversation of a live session that has none
// open. An Enhanced session restores the one it records, or, anew, starts
// another in its place with a brief of the earlier one; neither touches
// the sandbox. A Standard session, woken first when it sleeps, starts its
// agent in place of the shell its terminal runs: on the conversation it
// records, or, anew, on a new one. It returns why no conversation opened.
func (s *Scheduler) OpenConversation(ctx context.Context, run domain.RunID, actor domain.MemberID, anew bool) error {
	s.mu.Lock()
	entry := s.runs[run]
	asleep := entry != nil && entry.launchMode == domain.LaunchTUI && entry.spare == nil && !entry.asleepSince.IsZero() && !entry.retained
	s.mu.Unlock()
	if entry == nil {
		return fmt.Errorf("%w: session has no live sandbox", ErrInvalidTransition)
	}
	if asleep {
		wakeCtx := ctx
		if anew {
			// A start from the sandbox's disk would reopen the recorded
			// conversation, which the start below then refuses to replace.
			wakeCtx = context.WithValue(ctx, shellWake{}, true)
		}
		if err := s.WakeRun(wakeCtx, run, actor); err != nil {
			return err
		}
	}
	if err := entry.lockLifecycle(ctx); err != nil {
		return err
	}
	defer entry.lifecycleMu.Unlock()
	s.mu.Lock()
	var refusal error
	standard := false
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
	case entry.spare != nil || !entry.launchMode.Interactive():
		refusal = fmt.Errorf("%w: only an Enhanced or a Standard session's conversation opens this way", ErrInvalidTransition)
	case entry.launchMode == domain.LaunchTUI:
		standard = true
	}
	s.mu.Unlock()
	switch {
	case refusal != nil:
		return refusal
	case standard:
		return s.startAgent(ctx, entry, actor, anew)
	}
	return s.acp.reopen(ctx, entry, actor, anew)
}
