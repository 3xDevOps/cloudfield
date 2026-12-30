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

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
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

// errUnreadableReset is what the person reads when New conversation over
// an item log that cannot be read fails before the next generation is
// committed; the cause goes to the server log.
var errUnreadableReset = &protocol.Error{Code: protocol.CodeInternal,
	Message: "The previous conversation could not be read, and New conversation did not finish. Try again.",
	Data:    protocol.ReasonData(protocol.ErrorReasonNewConversationUnfinished)}

// errUnreadableLog is what the person reads when their conversation's item
// log cannot be read; the cause goes to the server log.
var errUnreadableLog = &protocol.Error{Code: protocol.CodeInternal, Message: "This conversation could not be read. Start a new conversation.",
	Data: protocol.ReasonData(protocol.ErrorReasonConversationUnreadable)}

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

// noticeError is a hook's error whose notice the replacement records in
// the new conversation.
type noticeError struct {
	notice acphost.Notice
	err    error
}

func (e *noticeError) Error() string { return e.err.Error() }
func (e *noticeError) Unwrap() error { return e.err }

// OnBeforeContextReplaced registers f, which New conversation and an agent
// switch call before the session stops, each under its own limit. Its error
// is logged, and a *noticeError's notice opens the new conversation; the
// replacement always proceeds. f runs while the replacement holds the
// member's operation lock, so it must not call Prompt or another method
// that waits for that lock.
func (s *Service) OnBeforeContextReplaced(f func(ctx context.Context, member domain.MemberID, reason ContextReplaceReason) error) {
	s.replaced.mu.Lock()
	defer s.replaced.mu.Unlock()
	s.replaced.hooks = append(s.replaced.hooks, f)
}

// contextReplaced runs the hooks and returns the notices their errors
// carry.
func (s *Service) contextReplaced(ctx context.Context, member domain.MemberID, reason ContextReplaceReason) []acphost.Notice {
	s.replaced.mu.Lock()
	hooks := slices.Clone(s.replaced.hooks)
	s.replaced.mu.Unlock()
	var notices []acphost.Notice
	for _, f := range hooks {
		hctx, cancel := hookLimit(context.WithoutCancel(ctx))
		done := make(chan error, 1)
		go func() { done <- f(hctx, member, reason) }()
		select {
		case err := <-done:
			if err != nil {
				slog.Warn("assistant: a hook before the conversation is replaced failed; it is replaced all the same", "member", member, "error", err)
			}
			if ne, ok := errors.AsType[*noticeError](err); ok {
				notices = append(notices, ne.notice)
			}
		case <-hctx.Done():
			slog.Warn("assistant: a hook before the conversation is replaced did not finish in time; it is replaced all the same", "member", member,
				"limit", contextReplacedLimit)
		}
		cancel()
	}
	return notices
}

// seqBlock is how many seqs one floor write reserves ahead.
const seqBlock = 256

// coverSeq has the stored seq floor at or above seq before a number up to
// seq leaves the service, so no later conversation numbers an item at or
// below it. A write reserves seqBlock more, so a stream writes once a
// block; the seqs it skips are never used.
func (s *Service) coverSeq(ctx context.Context, m *member, seq int64) error {
	m.floorMu.Lock()
	defer m.floorMu.Unlock()
	if seq <= m.floor {
		return nil
	}
	if err := s.cfg.Store.RaiseAssistantSeqFloor(ctx, m.id, seq+seqBlock); err != nil {
		return fmt.Errorf("assistant: %w", err)
	}
	m.floor = seq + seqBlock
	return nil
}

// minItemLine is at most the bytes of any line acphost.Log.Append writes:
// each holds the seq, epoch, time, turn and kind keys and a newline.
const minItemLine = 64

// seqFloor is the highest seq the member's items used: the stored floor
// or the item log's last seq, whichever is higher. Over a log it cannot
// read, unreadable is the read error and the floor counts one seq for
// every minItemLine bytes of the log above the stored floor: the log
// started at or below that floor (ensureLog), never compacted, and only
// Append adds seqs, one more per line.
func (s *Service) seqFloor(id domain.MemberID, stored int64) (floor int64, unreadable, err error) {
	path := s.logPath(id)
	l, unreadable := acphost.OpenLogReadOnly(path)
	if errors.Is(unreadable, fs.ErrNotExist) {
		return stored, nil, nil
	}
	if unreadable != nil {
		info, statErr := os.Stat(path)
		if statErr != nil {
			return 0, unreadable, fmt.Errorf("assistant: measure the item log: %w", statErr)
		}
		return stored + info.Size()/minItemLine, unreadable, nil
	}
	last := l.LastSeq()
	if s.cfg.Sandbox || s.cfg.Wake {
		if readErr := checkItemPayloads(l); errors.Is(readErr, acphost.ErrItemDecode) {
			unreadable = readErr
		}
	}
	if err = l.Close(); err != nil {
		return 0, nil, fmt.Errorf("assistant: read the item log's last seq: %w", err)
	}
	return max(stored, last), unreadable, nil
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

// discardedLocked tells the person, with an Assistant option on, that the
// conversation whose unreadable log kept holds was discarded, unless the
// item log already holds that notice, and then removes kept. Kept stays
// while the notice is owed, so the next start writes it. It runs once the
// next generation is committed. The caller holds m.op.
func (s *Service) discardedLocked(ctx context.Context, m *member, kept string) error {
	if s.cfg.Sandbox || s.cfg.Wake {
		told, err := s.toldDiscarded(m.id)
		if err == nil && !told {
			err = s.recordLocked(ctx, m, acphost.Notice{Severity: "warning", Title: unreadableConversation, Description: "Your new conversation starts empty."})
		}
		if err != nil {
			return err
		}
	}
	return removeKept(kept)
}

// toldDiscarded reports whether the member's item log, which each New
// conversation starts again, holds the notice that the previous
// conversation was discarded.
func (s *Service) toldDiscarded(id domain.MemberID) (bool, error) {
	l, err := s.openLog(id)
	if err != nil || l == nil {
		return false, err
	}
	defer func() { _ = l.Close() }()
	for after := int64(0); ; {
		page, err := l.ReadAfter(after, protocol.ACPHistoryMaxLimit)
		if err != nil || len(page) == 0 {
			return false, err
		}
		for _, it := range page {
			if it.Kind == acphost.KindNotice && it.Notice != nil && it.Notice.Title == unreadableConversation {
				return true, nil
			}
		}
		after = page[len(page)-1].Seq
	}
}

// unparsable reports whether err, from opening an item log, is about what
// the log holds rather than a failure to read it.
func unparsable(err error) bool {
	var pathErr *fs.PathError
	return err != nil && !errors.As(err, &pathErr)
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
	if row.Generation != generation+1 {
		return removeKept(kept)
	}
	l, err := acphost.OpenLogReadOnly(kept)
	if err == nil && (s.cfg.Sandbox || s.cfg.Wake) {
		if readErr := checkItemPayloads(l); readErr != nil {
			err = errors.Join(readErr, l.Close())
		}
	}
	switch {
	case err == nil:
		return errors.Join(l.Close(), removeKept(kept))
	case !errors.Is(err, acphost.ErrItemDecode) && !unparsable(err):
		slog.Warn("assistant: read the ended item log; the next start reads it again", "member", id, "error", err)
		return nil
	}
	m := s.member(id)
	m.op.Lock()
	defer m.op.Unlock()
	if err = s.discardedLocked(ctx, m, kept); err != nil {
		slog.Warn("assistant: finish New conversation over an unreadable item log", "member", id, "error", err)
	}
	return nil
}
