package scheduler

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
)

// setConversationError records why entry's conversation is not open, empty
// once one is, and whether Cloudfield can bring a Standard session's back
// by itself, and publishes the change with the session's sleep state. A
// session that is ending publishes none: the Activity feed would list it as
// awake.
func (s *Scheduler) setConversationError(entry *supervised, why string, returns bool) {
	returns = returns && why != ""
	s.mu.Lock()
	changed := (entry.conversationErr != why || entry.resumable != returns) && s.runs[entry.runID] == entry
	ending := entry.end != nil || entry.killRequested || entry.status.Terminal()
	// Not an Enhanced agent taking the conversation in a switch.
	agent := ""
	if changed && why == "" && entry.launchMode == domain.LaunchTUI && entry.switching == "" {
		agent = events.AgentRunning
	}
	var err error
	if changed {
		entry.conversationErr, entry.resumable = why, returns
		err = s.writeSidecar(entry.sidecar())
	}
	s.mu.Unlock()
	if err != nil {
		slog.Warn("scheduler: record why the conversation is not open", "run", entry.runID, "error", err)
	}
	if changed && !ending {
		s.publishSleepAgent(entry, agent, false)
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
	s.publishAgentNote(ctx, run.WorkspaceID, run.ID, actor, note)
	if err = s.acp.persist(entry, func() { entry.agentSessionID, entry.conversationLeft, entry.conversationChosen = "", true, true }); err != nil {
		return fmt.Errorf("clear the recorded conversation: %w", err)
	}
	return nil
}

// OpenConversation opens the conversation of a live session that has none
// open. An Enhanced session restores the one it records, or, anew, starts
// another in its place with a brief of the earlier one, as it also does
// when the session records none; neither touches the sandbox. A Standard
// session, woken first when it sleeps, starts its agent in place of the
// shell its terminal runs: on the conversation it records, or, anew, on a
// new one. An Enhanced session that sleeps while its conversation waits for
// this choice, or while its provider keeps refusing the one it has open, is
// woken first too; anew ends that open one, unless another member controls
// the session. It reports whether the recorded
// one was restored, or why no conversation opened.
func (s *Scheduler) OpenConversation(ctx context.Context, run domain.RunID, actor domain.MemberID, anew bool) (restored bool, err error) {
	began := time.Now()
	s.mu.Lock()
	entry := s.runs[run]
	asleep := entry != nil && entry.spare == nil && !entry.asleepSince.IsZero()
	terminal := entry != nil && entry.launchMode == domain.LaunchTUI
	waits := entry != nil && entry.acp && entry.launchMode == domain.LaunchACP && entry.conversationErr != ""
	refused := entry != nil && anew && entry.refusedStop()
	replaces := refused && !waits
	before := ""
	if entry != nil {
		before = entry.agentSessionID
	}
	var refusal error
	if entry != nil {
		refusal = entry.noSandboxRefusal()
	}
	s.mu.Unlock()
	if entry == nil {
		return false, fmt.Errorf("%w: session has no live sandbox", ErrInvalidTransition)
	}
	// Answered before the wait for the lock a build holds.
	if refusal != nil {
		return false, refusal
	}
	if refused {
		// Before the wake, which would be for nothing.
		if err = s.uncontrolled(run, actor); err != nil {
			return false, err
		}
	}
	if asleep && (terminal || waits || replaces) {
		wakeCtx := ctx
		if !replaces && (anew || waits) {
			// A start from the sandbox's disk would reopen the recorded
			// conversation, which the start below then refuses to replace,
			// or, for an Enhanced session, to open again.
			wakeCtx = context.WithValue(ctx, shellWake{}, true)
		}
		if err = s.WakeRun(wakeCtx, run, actor); err != nil {
			return false, err
		}
	}
	if err = entry.lockLifecycle(ctx); err != nil {
		return false, err
	}
	defer entry.lifecycleMu.Unlock()
	s.mu.Lock()
	standard := false
	switch {
	case s.runs[run] == entry && entry.noSandbox():
		refusal = entry.noSandboxRefusal()
	case s.runs[run] != entry || entry.containerID == "" || entry.status.Terminal() || entry.destroyPending || entry.finalizing:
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
	// This call's wake started the agent on the recorded conversation from
	// the sandbox's disk, as Resume's does: that was the retry.
	booted := !anew && entry.agentStartedAt.After(began)
	// The wake's agent restores no conversation and started a new one.
	renewed := asleep && replaces && entry.agentSessionID != before
	s.mu.Unlock()
	switch {
	case refusal != nil:
		return false, refusal
	case renewed:
		return false, nil
	case standard && booted:
		runs, syncErr := s.syncTerminal(ctx, entry)
		switch {
		case syncErr != nil:
			return false, fmt.Errorf("%w: %w", ErrInvalidTransition, syncErr)
		case !runs:
			return false, fmt.Errorf("%w: %s%s", ErrInvalidTransition, domain.ConversationFromDisk, s.Sleep(run).ConversationError)
		}
		return true, nil
	case standard:
		if err = s.startAgent(ctx, entry, actor, anew); err != nil {
			return false, err
		}
		return !anew, nil
	}
	return s.acp.reopen(ctx, entry, actor, anew)
}
