package assistant

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

const (
	// flushLimit ends before contextReplacedLimit, which leaves the
	// interrupt time to finish within the hook's limit.
	flushLimit  = 50 * time.Second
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

// hook is flush as a hook before a replacement, whose failure the
// replacement records in the new conversation.
func (f *memoryFlush) hook(ctx context.Context, member domain.MemberID, reason ContextReplaceReason) error {
	if err := f.flush(ctx, member, reason); err != nil {
		return &noticeError{notice: memoryFlushNotice(err), err: err}
	}
	return nil
}

// memoryFlushNotice is the notice a failed flush leaves in the new
// conversation.
func memoryFlushNotice(err error) acphost.Notice {
	return acphost.Notice{Severity: "warning", Title: "Saving what I learned before the new conversation failed: " + err.Error()}
}

// flushEntry is the running entry of a flush turn: with the dashboard door
// as its origin, its memory calls pass as a turn the member started.
const flushEntry = "memory-flush"

// flushTurn runs prompt as one turn of m's live session, after stopping
// the turn that runs, and returns when it ends. It runs while a
// replacement holds m.op.
func (s *Service) flushTurn(ctx context.Context, m *member, prompt string) error {
	live := m.live()
	if live == nil {
		return ErrNotRunning
	}
	if st := live.acp.State(); st.TurnInFlight {
		if err := s.Cancel(ctx, m.id); err != nil {
			return err
		}
		if err := waitTurn(ctx, live, st.Turn); err != nil {
			return err
		}
	}
	m.mu.Lock()
	running, sentOn, origin := m.running, m.sentOn, m.origin
	m.running, m.sentOn, m.origin = flushEntry, nil, Door(protocol.AssistantDoorDashboard)
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		m.running, m.sentOn, m.origin = running, sentOn, origin
		m.mu.Unlock()
	}()
	started, err := promptLive(ctx, live, prompt, nil, nil, nil)
	if err != nil {
		return err
	}
	if !started {
		return ErrTurnRunning
	}
	turn := live.acp.Turn()
	if err = waitTurn(ctx, live, turn); err != nil {
		return err
	}
	return turnFailure(live.acp, turn)
}

// waitTurn returns once live's turn numbered turn has ended.
func waitTurn(ctx context.Context, live *session, turn int64) error {
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		st := live.acp.State()
		switch {
		case st.Closed:
			return errSessionEndedInTurn
		case !st.TurnInFlight || st.Turn > turn:
			return nil
		}
		select {
		case <-live.acp.Done():
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
}

// turnFailure is the failure turn ended with, as the error notice sess
// recorded in it says; nil for a turn with none.
func turnFailure(sess *acphost.Session, turn int64) error {
	items, err := sess.Log().ReadBefore(math.MaxInt64, protocol.ACPHistoryMaxLimit)
	if err != nil {
		return err
	}
	for _, it := range slices.Backward(items) {
		if it.Turn == turn && it.Kind == acphost.KindNotice && it.Notice != nil && it.Notice.Severity == "error" {
			return errors.New(it.Notice.Title + ": " + it.Notice.Description)
		}
	}
	return nil
}

func liveTurn(m *member) (int64, bool) {
	live := m.live()
	if live == nil {
		return 0, false
	}
	return live.acp.Turn(), true
}
