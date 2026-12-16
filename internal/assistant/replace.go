package assistant

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/domain"
)

// contextReplacedLimit bounds each hook before a replacement.
const contextReplacedLimit = 60 * time.Second

// hookLimit is the context a hook before a replacement runs under; the
// replacement stops waiting for the hook when it is done. Tests end it
// themselves.
var hookLimit = func(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, contextReplacedLimit)
}

// unreadableConversation opens a conversation that replaced one whose item
// log could not be read.
const unreadableConversation = "The previous conversation could not be read and was discarded"

// removeLog is os.Remove; tests make it fail.
var removeLog = os.Remove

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
		hctx, cancel := hookLimit(context.WithoutCancel(ctx))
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

// coverSeq stores seq as the member's seq floor before an item with it
// leaves the service, so a conversation that starts over an item log that
// cannot be read numbers no item at or below it.
func (s *Service) coverSeq(ctx context.Context, m *member, seq int64) error {
	m.floorMu.Lock()
	defer m.floorMu.Unlock()
	if seq <= m.floor {
		return nil
	}
	if err := s.cfg.Store.RaiseAssistantSeqFloor(ctx, m.id, seq); err != nil {
		return fmt.Errorf("assistant: %w", err)
	}
	m.floor = seq
	return nil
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
	path := s.logPath(id)
	if _, err = os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		if err != nil {
			return fmt.Errorf("assistant: find the item log: %w", err)
		}
		return nil
	}
	if err = acphost.CreateLogAfter(path, row.LastSeq); err != nil && !errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("assistant: start the item log: %w", err)
	}
	return nil
}

const logName = "items.jsonl"

// keptSuffix, after the item log's path and a generation, names the ended
// log of that generation while a replacement may still put it back.
const keptSuffix = ".ended-"

// keepLog gives the member's item log of generation a second name, and
// returns it; empty when there is no log.
func (s *Service) keepLog(id domain.MemberID, generation int64) (string, error) {
	path := s.logPath(id)
	kept := path + keptSuffix + strconv.FormatInt(generation, 10)
	if err := removeKept(kept); err != nil {
		return "", err
	}
	if err := os.Link(path, kept); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", nil
		}
		return "", fmt.Errorf("assistant: keep the ended item log: %w", err)
	}
	return kept, nil
}

// restoreLog puts the kept log back in place of the member's item log.
func (s *Service) restoreLog(id domain.MemberID, kept string) error {
	if kept == "" {
		return nil
	}
	if err := os.Rename(kept, s.logPath(id)); err != nil {
		return fmt.Errorf("assistant: put the item log back: %w", err)
	}
	// A rename onto another name of the same file leaves both names.
	return removeKept(kept)
}

func removeKept(kept string) error {
	if kept == "" {
		return nil
	}
	if err := os.Remove(kept); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("assistant: remove the ended item log: %w", err)
	}
	return nil
}

// recoverLogs finishes each replacement a stop interrupted: the kept log
// goes back when its generation is still current, and goes when the next
// one started.
func (s *Service) recoverLogs(ctx context.Context) error {
	kept, err := filepath.Glob(filepath.Join(s.cfg.Dir, "*", logName+keptSuffix+"*"))
	if err != nil {
		return fmt.Errorf("assistant: find the ended item logs: %w", err)
	}
	for _, path := range kept {
		id := domain.MemberID(filepath.Base(filepath.Dir(path)))
		if err = s.recoverLog(ctx, id, path); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) recoverLog(ctx context.Context, id domain.MemberID, kept string) error {
	generation, err := strconv.ParseInt(kept[strings.LastIndex(kept, keptSuffix)+len(keptSuffix):], 10, 64)
	if err != nil {
		return fmt.Errorf("assistant: read the ended item log %s: %w", filepath.Base(kept), err)
	}
	row, err := s.stored(ctx, id)
	if err != nil {
		return err
	}
	if row.Generation == generation {
		return s.restoreLog(id, kept)
	}
	return removeKept(kept)
}
