package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
)

// ErrNotUnwindable is an unwind of a session whose agent cannot go back in
// its conversation.
var ErrNotUnwindable = errors.New("scheduler: this agent cannot unwind its conversation")

// owedUnwind is the unwind run's item log ends with; see acphost.OwedUnwind.
func (s *Scheduler) owedUnwind(run domain.RunID) (u *acphost.Unwind) {
	_ = s.withItemLog(run, func(log *acphost.Log) error {
		u = acphost.OwedUnwind(log)
		return nil
	})
	return u
}

// Unwind takes run's Enhanced conversation back to before the message of item
// seq, or with undo takes back the unwind of item seq. The agent's process
// stops, with everything it runs, and starts again on a copy of the
// conversation that ends there; the original stays for the undo. With files
// the checkout's files go back to what they were at the message too, and an
// undo always takes that back. admit is
// SwitchMode's. A conversation that cannot be copied leaves the agent
// running, and one that does not open puts the previous one back.
func (s *Scheduler) Unwind(ctx context.Context, run domain.RunID, actor domain.MemberID, seq int64, undo, files bool, admit func(begin func() error) error) error {
	r, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return err
	}
	profile, _, err := s.launchProfile(ctx, r.MemberID, r.AccountMember(), r.Harness)
	if err != nil {
		return err
	}
	if !profile.Capabilities.Unwind || s.AgentOverridden(r.Harness) {
		return fmt.Errorf("%w: %s", ErrNotUnwindable, profile.Label())
	}
	release, err := s.HoldRunAwake(ctx, run)
	if err != nil {
		return err
	}
	defer release()
	s.mu.Lock()
	entry := s.runs[run]
	s.mu.Unlock()
	if entry == nil {
		return fmt.Errorf("%w: the session has no live sandbox", ErrInvalidTransition)
	}
	if err = entry.lockLifecycle(ctx); err != nil {
		return err
	}
	defer entry.lifecycleMu.Unlock()
	if files && len(r.Extras) > 0 {
		return &gitengine.RestoreRefused{Reason: "the session has more than one repository"}
	}
	err = admit(func() error {
		s.mu.Lock()
		defer s.mu.Unlock()
		if refusal := s.agentReplaceableLocked(entry, "unwind"); refusal != nil {
			return refusal
		}
		switch {
		case entry.launchMode != domain.LaunchACP:
			return fmt.Errorf("%w: only an Enhanced session can unwind", ErrInvalidTransition)
		case entry.moving:
			return ErrMoving
		}
		entry.switching = domain.LaunchACP
		return nil
	})
	if err != nil {
		return err
	}
	defer func() {
		s.mu.Lock()
		entry.switching = ""
		s.mu.Unlock()
		s.acp.wakeIdle(run)
		s.unpark(run)
	}()
	var log *acphost.Log
	next := acphost.Unwind{}
	sess, err := s.acp.live(ctx, run)
	switch {
	case err == nil:
		if err = s.unwindIdle(run, sess); err != nil {
			return err
		}
		log, next.Previous = sess.Log(), sess.SessionID()
	case undo && errors.Is(err, ErrACPNotRunning):
		// The conversation of the unwind may be what does not open.
		if err = s.unwindIdle(run, nil); err != nil {
			return err
		}
		if log, err = s.openItemLog(run); err != nil {
			return err
		}
		if log == nil {
			return errNoItemLog
		}
		defer func() { _ = log.Close() }()
	default:
		return err
	}
	turn := log.TurnStartSeq()
	cost, known, err := s.cfg.Store.RunAgentCost(ctx, run)
	if err != nil {
		return fmt.Errorf("read the session's charged cost: %w", err)
	}
	if known {
		next.PreviousCost = &cost
	}
	// back takes next back, should its conversation not open.
	back := acphost.Unwind{Undo: true, Conversation: next.Previous}
	charged := new(float64)
	moved := &filesBack{}
	if files && !undo {
		moved = &filesBack{s: s, run: run}
	}
	if undo {
		undone, undoErr := acphost.UndoPoint(log, seq)
		if undoErr != nil {
			return undoErr
		}
		next.From, next.Undo, next.Conversation, charged = seq, true, undone.Previous, undone.PreviousCost
		if sess == nil {
			next.Previous = undone.Conversation
		}
		// The unwind again, which can still be undone.
		back = undone
		// An agent keeps no conversation without a message: that unwind's
		// new one is started again.
		if back.Conversation != "" {
			back.Conversation = next.Previous
		}
		if undone.Files != nil {
			moved = &filesBack{s: s, run: run, from: undone.Files.After, tree: undone.Files.Before}
			if _, _, err = s.cfg.Git.PlanRestore(ctx, run, moved.from, moved.tree); err != nil {
				return err
			}
		}
	} else if len(profile.CopyArgs) > 0 {
		at, findErr := acphost.FindSent(log, seq)
		if findErr != nil {
			return findErr
		}
		if err = moved.to(ctx, log, at.From); err != nil {
			return err
		}
		copying, cancel := context.WithTimeout(ctx, acpConnectTimeout)
		made, copyErr := s.copyConversation(copying, r, profile, sess.SessionID(), at)
		cancel()
		if copyErr != nil {
			return fmt.Errorf("copy the conversation: %w", copyErr)
		}
		next.From, next.Messages, next.Conversation = at.From, at.Messages, made.ID
		// Some of these agents count on from what the kept messages cost.
		charged = &made.Cost
	} else {
		points, pointsErr := acphost.UnwindPoints(log, seq)
		if pointsErr != nil {
			return pointsErr
		}
		at := points[0]
		if err = moved.to(ctx, log, at.From); err != nil {
			return err
		}
		if at.MessageID != "" {
			copying, cancel := context.WithTimeout(ctx, acpConnectTimeout)
			next.Conversation, at, err = sess.Fork(copying, points)
			cancel()
			if err != nil {
				return fmt.Errorf("copy the conversation: %w", err)
			}
		}
		next.From, next.Messages = at.From, at.Messages
	}
	// A message on its way when the unwind began may have started a turn.
	if log.TurnStartSeq() != turn {
		return fmt.Errorf("%w: a new message reached the agent meanwhile", ErrInvalidTransition)
	}

	ctx = context.WithoutCancel(ctx)
	if err = s.acp.stopAdapter(ctx, run); err != nil {
		return errors.Join(err, s.openUnwound(ctx, entry))
	}
	if moved.s != nil && !undo {
		// What the agent ran may have written until it stopped.
		if moved, err = moved.plan(ctx); err != nil {
			return errors.Join(err, s.openUnwound(ctx, entry))
		}
		next.Files = &acphost.Files{Before: moved.from, After: moved.tree}
	}
	logPath := s.cfg.PTY.ItemLogPath(run)
	if err = acphost.AppendUnwind(logPath, s.cfg.DurableHistory, next); err != nil {
		return errors.Join(err, s.openUnwound(ctx, entry))
	}
	s.recordUnwound(ctx, entry, next.Conversation)
	s.setAgentCost(ctx, run, charged)
	var stuck error
	if err = moved.restore(ctx); err == nil {
		if err = s.openUnwound(ctx, entry); err != nil {
			stuck = moved.undo(ctx)
		}
	} else if !errors.As(err, new(*gitengine.RestoreRefused)) {
		// It may have restored them, as when a VM's answer is lost.
		stuck = moved.undo(ctx)
	}
	if stuck != nil && !undo {
		// The unwind stays, so that an undo can bring the files back.
		return errors.Join(err, stuck, s.openUnwound(ctx, entry))
	}
	if err != nil {
		if back.Undo {
			back.From = s.lastUnwind(run)
		}
		if backErr := acphost.AppendUnwind(logPath, s.cfg.DurableHistory, back); backErr != nil {
			return errors.Join(err, backErr)
		}
		s.recordUnwound(ctx, entry, back.Conversation)
		s.publishAgentNote(ctx, r.WorkspaceID, run, actor, "stopped the agent to unwind the conversation, which failed: "+err.Error())
		s.setAgentCost(ctx, run, next.PreviousCost)
		return errors.Join(err, s.openUnwound(ctx, entry))
	}
	if c := s.coordinationSeam(); c != nil && c.enabled {
		c.svc.ConversationCleared(run)
	}
	note := fmt.Sprintf("unwound the conversation by %d messages", next.Messages)
	switch {
	case undo:
		note = "undid the unwind of the conversation"
	case next.Messages == 1:
		note = "unwound the conversation by 1 message"
	}
	if moved.s != nil {
		note += " and restored the files"
	}
	s.publishAgentNote(ctx, r.WorkspaceID, run, actor, note)
	return nil
}

// unwindIdle refuses an unwind while run's agent works or a message waits for
// it: the message would land in a conversation its author did not see. sess is
// nil for an agent that does not run.
func (s *Scheduler) unwindIdle(run domain.RunID, sess *acphost.Session) error {
	s.parkedMu.Lock()
	held := s.parked[run] != nil
	s.parkedMu.Unlock()
	var state acphost.State
	if sess != nil {
		state = sess.State()
	}
	switch {
	case state.TurnInFlight:
		return fmt.Errorf("%w: the agent is working; interrupt it first", ErrInvalidTransition)
	case len(state.Pending) > 0:
		return fmt.Errorf("%w: the agent waits for an answer; answer or dismiss it first", ErrInvalidTransition)
	case held || state.Queued > 0:
		return fmt.Errorf("%w: a message waits for the agent; take it back or let it be sent first", ErrInvalidTransition)
	}
	return nil
}

// recordUnwound has every later open of entry's session, and not only one that
// finds the unwind last in the log, take conversation, empty for a new one.
func (s *Scheduler) recordUnwound(ctx context.Context, entry *supervised, conversation string) {
	err := s.cfg.Store.SetRunAgentSession(ctx, entry.runID, conversation)
	err = errors.Join(err, s.acp.persist(entry, func() { entry.agentSessionID = conversation }))
	if err != nil {
		slog.Warn("scheduler: record the unwound conversation", "run", entry.runID, "error", err)
	}
}

// openUnwound starts entry's stopped agent on the conversation its item log
// or record names.
func (s *Scheduler) openUnwound(ctx context.Context, entry *supervised) error {
	s.acp.connect(ctx, entry, openSwitch)
	if _, err := s.acp.live(ctx, entry.runID); err != nil {
		return fmt.Errorf("open the agent's conversation: %w", err)
	}
	return nil
}

// unwoundFrom is what unwinds removed from run's conversation.
func (s *Scheduler) unwoundFrom(run domain.RunID) (removed acphost.Removed, err error) {
	err = s.withItemLog(run, func(log *acphost.Log) error {
		removed, err = acphost.RemovedFrom(log)
		return err
	})
	if errors.Is(err, errNoItemLog) {
		err = nil
	}
	return removed, err
}

// lastUnwind is the Seq of run's newest unwind.
func (s *Scheduler) lastUnwind(run domain.RunID) (seq int64) {
	_ = s.withItemLog(run, func(log *acphost.Log) error {
		seq = acphost.LastItem(log, acphost.KindUnwind).Seq
		return nil
	})
	return seq
}

// setAgentCost has run charged from cost on: a new conversation counts its
// cost from zero, and the original from what it was charged. nil leaves a
// cost the server never knew.
func (s *Scheduler) setAgentCost(ctx context.Context, run domain.RunID, cost *float64) {
	if cost == nil {
		return
	}
	if err := s.cfg.Store.SetRunAgentCost(ctx, run, *cost); err != nil {
		slog.Warn("scheduler: record the agent's charged cost", "run", run, "error", err)
	}
}
