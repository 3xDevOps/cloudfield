package assistant

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/domain"
)

// contextReplacedLimit bounds each hook before a replacement. Tests
// shorten it.
var contextReplacedLimit = 60 * time.Second

// ContextReplaceReason is why the Assistant's context is about to be
// replaced.
type ContextReplaceReason string

const (
	ReplaceNewConversation ContextReplaceReason = "new-conversation"
	ReplaceAgentSwitch     ContextReplaceReason = "agent-switch"
)

type replaceHooks struct {
	mu    sync.Mutex
	hooks []func(ctx context.Context, member domain.MemberID, reason ContextReplaceReason) error
}

// OnBeforeContextReplaced registers f, which New conversation and an agent
// switch call before the session stops, each under its own limit. Its error
// is logged; the replacement always proceeds. f runs while the replacement
// holds the member's operation lock, so it must not call Prompt or another
// method that waits for that lock.
func (s *Service) OnBeforeContextReplaced(f func(ctx context.Context, member domain.MemberID, reason ContextReplaceReason) error) {
	s.replaced.mu.Lock()
	defer s.replaced.mu.Unlock()
	s.replaced.hooks = append(s.replaced.hooks, f)
}

func (s *Service) contextReplaced(ctx context.Context, member domain.MemberID, reason ContextReplaceReason) {
	s.replaced.mu.Lock()
	hooks := slices.Clone(s.replaced.hooks)
	s.replaced.mu.Unlock()
	for _, f := range hooks {
		hctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), contextReplacedLimit)
		done := make(chan error, 1)
		go func() { done <- f(hctx, member, reason) }()
		select {
		case err := <-done:
			if err != nil {
				slog.Warn("assistant: a hook before the conversation is replaced failed; it is replaced all the same", "member", member, "error", err)
			}
		case <-hctx.Done():
			slog.Warn("assistant: a hook before the conversation is replaced did not finish in time; it is replaced all the same", "member", member,
				"limit", contextReplacedLimit)
		}
		cancel()
	}
}

// seqFloor is the highest seq the member's items used: the stored floor
// or the item log's last seq, whichever is higher.
func (s *Service) seqFloor(id domain.MemberID, stored int64) (int64, error) {
	l, err := acphost.OpenLogReadOnly(s.logPath(id))
	if errors.Is(err, fs.ErrNotExist) {
		return stored, nil
	}
	if err != nil {
		return 0, fmt.Errorf("assistant: read the item log's last seq: %w", err)
	}
	last := l.LastSeq()
	if err = l.Close(); err != nil {
		return 0, fmt.Errorf("assistant: read the item log's last seq: %w", err)
	}
	return max(stored, last), nil
}

// ensureLog creates the member's missing item log after the stored floor,
// so no writer starts one below it. The caller holds m.op.
func (s *Service) ensureLog(ctx context.Context, id domain.MemberID) error {
	row, err := s.stored(ctx, id)
	if err != nil {
		return err
	}
	if row.LastSeq == 0 {
		return nil
	}
	if err = acphost.CreateLogAfter(s.logPath(id), row.LastSeq); err != nil && !errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("assistant: start the item log: %w", err)
	}
	return nil
}
