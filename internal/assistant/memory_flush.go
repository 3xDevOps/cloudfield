package assistant

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/domain"
)

// ContextReplaceReason is why a member's conversation context is about to
// be replaced.
type ContextReplaceReason int

const (
	ReplaceNewConversation ContextReplaceReason = iota
	ReplaceAgentSwitch
)

const (
	flushLimit  = 60 * time.Second
	flushPrompt = "The member is starting a new conversation. Save with the memory tools anything from this conversation worth keeping: lessons, procedures, context, promises. Save nothing else and do not reply to the member."
)

// memoryFlush runs one short turn before a conversation is replaced, in
// which the Assistant may only save to memory.
type memoryFlush struct {
	s *Service
	// live is the number of m's live session's current turn; ok is false
	// with no live session.
	live func(m *member) (turn int64, ok bool)
	// turn runs prompt as one turn of m's live session and returns when
	// the turn ends.
	turn func(ctx context.Context, m *member, prompt string) error
	// interrupt stops the turn running, as Interrupt does.
	interrupt func(ctx context.Context, m *member) error
	limit     time.Duration
}

// memoryFlush is the flush of s's members, whose turns turn runs.
func (s *Service) memoryFlush(turn func(ctx context.Context, m *member, prompt string) error) *memoryFlush {
	return &memoryFlush{s: s, live: liveTurn, turn: turn, limit: flushLimit,
		interrupt: func(ctx context.Context, m *member) error { return s.Cancel(ctx, m.id) }}
}

// flush is the hook run before member's context is replaced. It returns
// at the latest after its limit; its error is for the caller to show with
// memoryFlushNotice, never to stop the replacement.
func (f *memoryFlush) flush(ctx context.Context, member domain.MemberID, _ ContextReplaceReason) error {
	s := f.s
	if !s.cfg.Memory || s.cfg.MemoryStore == nil || s.cfg.Preferences == nil {
		return nil
	}
	m := s.member(member)
	turn, ok := f.live(m)
	if !ok {
		return nil
	}
	why, err := s.memoryOff(ctx, member)
	if err != nil {
		return err
	}
	if why != "" {
		return nil
	}
	conv := m.conversation()
	m.mem.mu.Lock()
	st := m.mem.in(conv)
	if turn == 0 || turn <= st.flushedTurn {
		m.mem.mu.Unlock()
		return nil
	}
	st.flushing = true
	m.mem.mu.Unlock()
	defer func() {
		m.mem.mu.Lock()
		if st := m.mem.in(conv); st.flushing {
			st.flushing = false
			st.flushedTurn, _ = f.live(m)
		}
		m.mem.mu.Unlock()
	}()
	tctx, cancel := context.WithTimeout(ctx, f.limit)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- f.turn(tctx, m, flushPrompt) }()
	select {
	case err = <-done:
		return err
	case <-tctx.Done():
		ierr := f.interrupt(context.WithoutCancel(ctx), m)
		return errors.Join(fmt.Errorf("stopped after %s: %w", f.limit, tctx.Err()), ierr)
	}
}

// memoryFlushNotice is the notice a failed flush leaves in the new
// conversation.
func memoryFlushNotice(err error) acphost.Notice {
	return acphost.Notice{Severity: "warning", Title: "Saving what I learned before the new conversation failed: " + err.Error()}
}

func liveTurn(m *member) (int64, bool) {
	live := m.live()
	if live == nil {
		return 0, false
	}
	return live.acp.Turn(), true
}
