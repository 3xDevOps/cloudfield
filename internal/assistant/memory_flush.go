package assistant

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// flushStopGrace bounds stopping a flush turn past its limit. The limit and
// the grace end before contextReplacedLimit, so the notice is recorded
// even when the stop stalls.
const flushStopGrace = 5 * time.Second

const flushPrompt = "The member is starting a new conversation. Save with the memory tools anything from this conversation worth keeping: lessons, procedures, context, promises. Save nothing else and do not reply to the member."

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
	return &memoryFlush{s: s, live: liveTurn, turn: turn, limit: protocol.AssistantMemoryFlushTimeout,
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
	m.mu.Lock()
	if m.replaced == nil {
		m.replaced = make(chan struct{})
	}
	m.mu.Unlock()
	m.flushRuns.Store(true)
	defer m.flushRuns.Store(false)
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
	defer context.AfterFunc(s.ctx, cancel)()
	done := make(chan error, 1)
	go func() { done <- f.turn(tctx, m, flushPrompt) }()
	returned := false
	select {
	case err = <-done:
		if err == nil || tctx.Err() == nil {
			return err
		}
		returned = true
	case <-tctx.Done():
	}
	sctx, scancel := context.WithTimeout(ctx, flushStopGrace)
	defer scancel()
	stopped := make(chan error, 1)
	go func() { stopped <- f.interrupt(sctx, m) }()
	// The turn puts back m's running entry as it returns, which must come
	// before the replacement drops the queue.
	if !returned {
		select {
		case <-done:
		case <-sctx.Done():
		}
	}
	var ierr error
	select {
	case ierr = <-stopped:
	default:
	}
	return errors.Join(fmt.Errorf("%w: stopped after %s: %w", errFlushTimedOut, f.limit, tctx.Err()), ierr)
}

// hook is flush as a hook before a replacement, whose failure the
// replacement records in the new conversation.
func (f *memoryFlush) hook(ctx context.Context, member domain.MemberID, reason ContextReplaceReason) error {
	if err := f.flush(ctx, member, reason); err != nil {
		return &noticeError{notice: memoryFlushNotice(err), err: err}
	}
	return nil
}

// The reasons a flush notice gives; the cause stays in the server log.
var (
	errFlushTimedOut     = errors.New("it ran out of time")
	errFlushStopped      = errors.New("it was stopped")
	errFlushSessionEnded = errors.New("the Assistant's session ended")
	errFlushNotFinished  = errors.New("it did not finish")
)

// memoryFlushNotice is the notice a failed flush leaves in the new
// conversation.
func memoryFlushNotice(err error) acphost.Notice {
	why := errFlushNotFinished
	switch {
	case errors.Is(err, errFlushTimedOut):
		why = errFlushTimedOut
	case errors.Is(err, errFlushStopped):
		why = errFlushStopped
	case errors.Is(err, errSessionEndedInTurn), errors.Is(err, acphost.ErrClosed), errors.Is(err, ErrNotRunning):
		why = errFlushSessionEnded
	}
	return acphost.Notice{Severity: "warning", Title: "Saving what I learned before the new conversation failed: " + why.Error()}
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
		// A flush that gave up on this turn left the replacement to drop
		// the queue; what it dropped stays dropped.
		if m.running == flushEntry {
			m.running, m.sentOn, m.origin = running, sentOn, origin
		}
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

// turnFailure is why turn did not finish, as the end sess recorded for it
// says; nil for a turn that ended normally.
func turnFailure(sess *acphost.Session, turn int64) error {
	items, err := sess.Log().ReadBefore(math.MaxInt64, protocol.ACPHistoryMaxLimit)
	if err != nil {
		return err
	}
	var failed error
	for _, it := range items {
		if it.Turn != turn {
			continue
		}
		switch {
		case it.Kind == acphost.KindNotice && it.Notice != nil && it.Notice.Severity == "error":
			failed = errors.New(it.Notice.Title + ": " + it.Notice.Description)
		case it.Kind == acphost.KindTurnEnd:
			switch it.StopReason {
			case string(acp.StopReasonEndTurn):
				return nil
			case string(acp.StopReasonCancelled):
				return errFlushStopped
			case "interrupted":
				return errors.Join(errSessionEndedInTurn, failed)
			}
			return errors.Join(fmt.Errorf("the turn ended with %q", it.StopReason), failed)
		}
	}
	return errors.New("the turn's end is not recorded")
}

func liveTurn(m *member) (int64, bool) {
	live := m.live()
	if live == nil {
		return 0, false
	}
	return live.acp.Turn(), true
}
