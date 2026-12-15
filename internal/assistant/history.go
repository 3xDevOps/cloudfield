package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// Retention of closed conversations, and how long a hook may hold up a
// replacement. Tests shorten them.
var (
	historyMaxAge              = 90 * 24 * time.Hour
	historyMaxBytes      int64 = 100 << 20
	contextReplacedLimit       = 60 * time.Second
)

const previewBytes = 80

// ErrHistoryOff means this server keeps no conversation history.
var ErrHistoryOff = errors.New("assistant: conversation history is off on this server")

// ContextReplaceReason is why the Assistant's context is about to be
// replaced.
type ContextReplaceReason string

const (
	ReplaceNewConversation ContextReplaceReason = "new-conversation"
	ReplaceAgentSwitch     ContextReplaceReason = "agent-switch"
)

var replaceReasons = map[string]ContextReplaceReason{
	protocol.AssistantConversationNew:         ReplaceNewConversation,
	protocol.AssistantConversationAgentSwitch: ReplaceAgentSwitch,
}

// HistoryRemoved is told the generations of a member's conversations whose
// items were removed: by Delete history, retention or a temporary
// conversation's end.
type HistoryRemoved func(ctx context.Context, member domain.MemberID, generations []int64) error

// ContextLevels reads the level record of the Assistant's conversation
// contexts. Levels are person, server, own, team and outside.
type ContextLevels interface {
	// ConversationContext returns the context of the member's conversation
	// generation; found is false when it has no record.
	ConversationContext(ctx context.Context, member domain.MemberID, generation int64) (ContextRecord, bool, error)
}

// ContextRecord is the level a context opened at and the levels it dropped
// to, each with the time of the read that brought it there.
type ContextRecord struct {
	Start string
	Drops []ContextDrop
}

type ContextDrop struct {
	Level string
	At    time.Time
}

const levelOutside, levelServer = "outside", "server"

var levelRank = map[string]int{levelOutside: 1, "team": 2, "own": 3, levelServer: 4, "person": 5}

// at is the record's level at t: the lowest of its start and every drop at
// or before t's second.
func (r ContextRecord) at(t time.Time) string {
	level := r.Start
	for _, d := range r.Drops {
		if d.At.Unix() <= t.Unix() && levelRank[d.Level] < levelRank[level] {
			level = d.Level
		}
	}
	return level
}

func (r ContextRecord) lowest() string {
	level := r.Start
	for _, d := range r.Drops {
		if levelRank[d.Level] < levelRank[level] {
			level = d.Level
		}
	}
	return level
}

// HistoryReader reads a member's kept conversations.
type HistoryReader interface {
	Conversations(ctx context.Context, member domain.MemberID, before int64, limit int) ([]protocol.AssistantConversation, bool, error)
	Items(ctx context.Context, member domain.MemberID, generation int64) (iter.Seq2[acphost.Item, error], error)
	LevelAt(ctx context.Context, member domain.MemberID, it acphost.Item) (string, error)
}

var _ HistoryReader = (*Service)(nil)

type historyHooks struct {
	mu       sync.Mutex
	replaced []func(ctx context.Context, member domain.MemberID, reason ContextReplaceReason) error
	removed  []HistoryRemoved
}

// OnBeforeContextReplaced registers f, which New conversation and an agent
// switch call before the session stops, each under its own limit. Its error
// is logged; the replacement always proceeds.
func (s *Service) OnBeforeContextReplaced(f func(ctx context.Context, member domain.MemberID, reason ContextReplaceReason) error) {
	s.hooks.mu.Lock()
	defer s.hooks.mu.Unlock()
	s.hooks.replaced = append(s.hooks.replaced, f)
}

// OnHistoryRemoved registers f.
func (s *Service) OnHistoryRemoved(f HistoryRemoved) {
	s.hooks.mu.Lock()
	defer s.hooks.mu.Unlock()
	s.hooks.removed = append(s.hooks.removed, f)
}

func (s *Service) contextReplaced(ctx context.Context, member domain.MemberID, reason ContextReplaceReason) {
	s.hooks.mu.Lock()
	hooks := slices.Clone(s.hooks.replaced)
	s.hooks.mu.Unlock()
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

func (s *Service) historyRemoved(ctx context.Context, member domain.MemberID, generations []int64) error {
	s.hooks.mu.Lock()
	hooks := slices.Clone(s.hooks.removed)
	s.hooks.mu.Unlock()
	var errs []error
	for _, f := range hooks {
		errs = append(errs, f(ctx, member, generations))
	}
	return errors.Join(errs...)
}

func (s *Service) historyDir(id domain.MemberID) string {
	return filepath.Join(s.cfg.Dir, string(id), "history")
}

func (s *Service) segmentPath(id domain.MemberID, generation int64) string {
	return filepath.Join(s.historyDir(id), strconv.FormatInt(generation, 10)+".jsonl")
}

// conversationEnd is why the current conversation ends and the agent of the
// next; an empty agent keeps the current one.
type conversationEnd struct {
	reason string
	agent  string
}

// logBounds describes an item log on disk.
type logBounds struct {
	exists  bool
	first   int64
	started time.Time
	last    int64
	size    int64
}

func readBounds(path string) (logBounds, error) {
	l, err := acphost.OpenLogReadOnly(path)
	if errors.Is(err, os.ErrNotExist) {
		return logBounds{}, nil
	}
	if err != nil {
		return logBounds{}, err
	}
	defer func() { _ = l.Close() }()
	b := logBounds{exists: true, last: l.LastSeq()}
	first, err := l.ReadAfter(0, 1)
	if err != nil {
		return logBounds{}, err
	}
	if len(first) > 0 {
		b.first, b.started = first[0].Seq, first[0].Time
	}
	info, err := os.Stat(path)
	if err != nil {
		return logBounds{}, err
	}
	b.size = info.Size()
	return b, nil
}

// endConversation ends the member's current conversation and opens the
// next, whose log starts above every seq the member's logs used. With
// history kept the conversation moves to history/<generation>.jsonl;
// otherwise, or for a temporary conversation or Delete history, its log is
// removed. The floor is stored before any file changes. The caller holds
// m.op and m.reset. A Temporary switch that lands while it ends decides
// again whether the conversation is kept.
func (s *Service) endConversation(ctx context.Context, m *member, end conversationEnd) error {
	var err error
	for range endTries {
		if err = s.endConversationOnce(ctx, m, end); !errors.Is(err, store.ErrAssistantTemporaryChanged) {
			return err
		}
	}
	return err
}

// endTries bounds the Temporary switches one end follows.
const endTries = 3

func (s *Service) endConversationOnce(ctx context.Context, m *member, end conversationEnd) error {
	id := m.id
	row, err := s.stored(ctx, id)
	if err != nil {
		return err
	}
	if end.agent == "" {
		end.agent = row.Agent
	}
	live, err := readBounds(s.logPath(id))
	if err != nil {
		return fmt.Errorf("assistant: keep the conversation: read items.jsonl: %w", err)
	}
	kept, err := readBounds(s.segmentPath(id, row.Generation))
	if err != nil {
		return fmt.Errorf("assistant: keep the conversation: read its history: %w", err)
	}
	floor := max(row.LastSeq, live.last, kept.last)
	if err = s.cfg.Store.RaiseAssistantSeqFloor(ctx, id, floor); err != nil {
		return fmt.Errorf("assistant: keep the conversation: store the last seq: %w", err)
	}
	if err = s.writeEnd(id, endRecord{Seq: floor, Generation: row.Generation, Reason: end.reason, Agent: end.agent,
		Deleting: end.reason == protocol.AssistantConversationDeleted}); err != nil {
		return fmt.Errorf("assistant: keep the conversation: store the last seq: %w", err)
	}
	if !s.cfg.Wake {
		if err = errors.Join(removeFile(s.logPath(id)), removeFile(s.segmentPath(id, row.Generation))); err != nil {
			return fmt.Errorf("assistant: remove the item log: %w", err)
		}
		if _, err = s.cfg.Store.ResetAssistantSession(ctx, id); err != nil {
			return fmt.Errorf("assistant: %w", err)
		}
		s.retireConversation(m)
		return s.continueLog(id, floor, nil)
	}
	removed := ""
	switch {
	case end.reason == protocol.AssistantConversationDeleted:
		removed = protocol.AssistantRemovedByPerson
	case row.Temporary:
		removed = protocol.AssistantRemovedByTemporary
	}
	bounds, size := live, kept.size
	if !live.exists || live.first == 0 {
		bounds = kept
	}
	switch {
	case removed != "":
		err = errors.Join(removeFile(s.logPath(id)), removeFile(s.segmentPath(id, row.Generation)))
		size = 0
	case live.exists:
		size, err = s.keep(id, row.Generation)
	}
	if err != nil {
		return fmt.Errorf("assistant: keep the conversation: move it to history: %w", err)
	}
	started := bounds.started
	if started.IsZero() {
		started = s.now()
	}
	first := bounds.first
	if first == 0 {
		first = floor + 1
	}
	// Only a switch knows the next conversation's agent; after New
	// conversation the next start chooses it.
	next := ""
	if end.reason == protocol.AssistantConversationAgentSwitch {
		next = end.agent
	}
	generation, err := s.cfg.Store.EndAssistantConversation(ctx, id, store.AssistantConversationEnd{
		Generation: row.Generation, Agent: row.Agent, FirstSeq: first, StartedAt: started, LastSeq: floor, Bytes: size,
		Reason: end.reason, Removed: removed, Temporary: row.Temporary, At: s.now(), NextAgent: next, NextFirstSeq: floor + 1,
	})
	if err != nil {
		return fmt.Errorf("assistant: keep the conversation: record it: %w", err)
	}
	s.retireConversation(m)
	mark := &protocol.AssistantConversationMark{V: protocol.AssistantHistoryVersion, Generation: generation, Agent: next, Reason: end.reason}
	if removed == protocol.AssistantRemovedByTemporary {
		mark.Removed = removed
		if err = s.historyRemoved(ctx, id, []int64{row.Generation}); err != nil {
			slog.Warn("assistant: tell what reads the history that a temporary conversation ended", "member", id, "error", err)
		}
	}
	return s.continueLog(id, floor, mark)
}

// endRecord is the member's seq floor and the end in progress, kept in a
// synced file beside their item log before any log is removed. The store
// keeps the floor too; the file keeps it through a host crash that loses
// the store's last commit, and lets a start finish an end a stop
// interrupted: one whose generation is still current, or a Delete history
// whose files and rows were not yet removed.
type endRecord struct {
	Seq        int64  `json:"seq"`
	Generation int64  `json:"generation"`
	Reason     string `json:"reason,omitempty"`
	Agent      string `json:"agent,omitempty"`
	Deleting   bool   `json:"deleting,omitempty"`
}

func (s *Service) endPath(id domain.MemberID) string {
	return filepath.Join(s.cfg.Dir, string(id), "conversation_end.json")
}

func (s *Service) writeEnd(id domain.MemberID, rec endRecord) error {
	b, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	path := s.endPath(id)
	if err = os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		return errors.Join(err, removeFile(tmp))
	}
	return acphost.SyncDir(filepath.Dir(path))
}

// readEnd reads what writeEnd stored; the zero record when there is none.
func (s *Service) readEnd(id domain.MemberID) (endRecord, error) {
	var rec endRecord
	b, err := os.ReadFile(s.endPath(id))
	if errors.Is(err, os.ErrNotExist) {
		return rec, nil
	}
	if err == nil {
		err = json.Unmarshal(b, &rec)
	}
	if err != nil {
		return endRecord{}, fmt.Errorf("assistant: read the conversation end: %w", err)
	}
	return rec, nil
}

func removeFile(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// continueLog creates the member's item log after floor and writes the
// divider that opens the conversation.
func (s *Service) continueLog(id domain.MemberID, floor int64, mark *protocol.AssistantConversationMark) error {
	l, err := acphost.CreateLogAfter(s.logPath(id), floor)
	if err != nil {
		return fmt.Errorf("assistant: open the next conversation's log: %w", err)
	}
	if mark != nil {
		err = l.Append(&acphost.Item{Kind: acphost.KindReset, Time: s.now().UTC(), Conversation: mark})
	}
	if err = errors.Join(err, l.Close()); err != nil {
		return fmt.Errorf("assistant: open the next conversation's log: %w", err)
	}
	return nil
}

// keep writes the live log, after anything an interrupted attempt already
// kept, to the generation's history file without tool result bodies, then
// removes the live log. It returns the history file's size.
func (s *Service) keep(id domain.MemberID, generation int64) (int64, error) {
	dir, dst := s.historyDir(id), s.segmentPath(id, generation)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return 0, err
	}
	tmp := dst + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return 0, err
	}
	var last int64
	copyLog := func(path string) error {
		for it, err := range logItems(path) {
			if err != nil {
				return err
			}
			if it.Seq <= last {
				continue
			}
			last = it.Seq
			b, err := json.Marshal(it.Closed())
			if err != nil {
				return err
			}
			if _, err = f.Write(append(b, '\n')); err != nil {
				return err
			}
		}
		return nil
	}
	err = errors.Join(copyLog(dst), copyLog(s.logPath(id)))
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return 0, errors.Join(err, removeFile(tmp))
	}
	if err = os.Rename(tmp, dst); err != nil {
		return 0, errors.Join(err, removeFile(tmp))
	}
	if err = acphost.SyncDir(dir); err != nil {
		return 0, err
	}
	info, err := os.Stat(dst)
	if err != nil {
		return 0, err
	}
	return info.Size(), removeFile(s.logPath(id))
}

// logItems reads the log at path oldest first; a missing log has none.
func logItems(path string) iter.Seq2[acphost.Item, error] {
	return openedItems(func() (*acphost.Log, error) { return acphost.OpenLogReadOnly(path) })
}

// openedItems reads the log open returns, oldest first, opening it once the
// iteration starts; a missing log has none.
func openedItems(open func() (*acphost.Log, error)) iter.Seq2[acphost.Item, error] {
	return func(yield func(acphost.Item, error) bool) {
		l, err := open()
		if errors.Is(err, os.ErrNotExist) {
			return
		}
		if err != nil {
			yield(acphost.Item{}, err)
			return
		}
		defer func() { _ = l.Close() }()
		for after := int64(0); ; {
			items, err := l.ReadAfter(after, 512)
			if err != nil {
				yield(acphost.Item{}, err)
				return
			}
			if len(items) == 0 {
				return
			}
			for _, it := range items {
				if !yield(it, nil) {
					return
				}
			}
			after = items[len(items)-1].Seq
		}
	}
}

// openItemLog opens the member's item log for appending, creating it above
// the seq floor when it is missing.
func (s *Service) openItemLog(ctx context.Context, id domain.MemberID) (*acphost.Log, error) {
	if err := s.ensureItemLog(ctx, id); err != nil {
		return nil, err
	}
	return acphost.OpenLog(s.logPath(id))
}

// ensureItemLog creates a missing item log after the highest of the stored
// floor and every history file's last seq, so its items never reuse one.
// An empty log, which holds neither a continuation record nor an item,
// counts as missing.
func (s *Service) ensureItemLog(ctx context.Context, id domain.MemberID) error {
	info, err := os.Stat(s.logPath(id))
	if err == nil && info.Size() > 0 {
		return nil
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	row, err := s.stored(ctx, id)
	if err != nil {
		return err
	}
	rec, err := s.readEnd(id)
	if err != nil {
		return err
	}
	floor := max(rec.Seq, row.LastSeq)
	segments, err := filepath.Glob(filepath.Join(s.historyDir(id), "*.jsonl"))
	if err != nil {
		return fmt.Errorf("assistant: list the kept conversations: %w", err)
	}
	for _, path := range segments {
		b, err := readBounds(path)
		if err != nil {
			return fmt.Errorf("assistant: read a kept conversation: %w", err)
		}
		floor = max(floor, b.last)
	}
	if floor == 0 {
		return nil
	}
	if err = removeFile(s.logPath(id)); err != nil {
		return fmt.Errorf("assistant: remove an empty item log: %w", err)
	}
	return s.continueLog(id, floor, nil)
}

// recoverHistory removes the staging files a stop left, then finishes each
// end a stop interrupted: the end record names a generation still current,
// or the current conversation's history file exists, or a Delete history
// did not remove its files and rows. With history off the end removes
// the file.
func (s *Service) recoverHistory(ctx context.Context) error {
	dirs, err := os.ReadDir(s.cfg.Dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("assistant: list the members' directories: %w", err)
	}
	for _, d := range dirs {
		id := domain.MemberID(d.Name())
		if !d.IsDir() {
			continue
		}
		staged, err := filepath.Glob(s.logPath(id) + acphost.LogTempPattern)
		if err != nil {
			return fmt.Errorf("assistant: list staged item logs: %w", err)
		}
		copies, err := filepath.Glob(filepath.Join(s.historyDir(id), "*.tmp"))
		if err != nil {
			return fmt.Errorf("assistant: list staged history copies: %w", err)
		}
		for _, path := range append(staged, copies...) {
			if err = removeFile(path); err != nil {
				return fmt.Errorf("assistant: remove a staged file: %w", err)
			}
		}
		row, err := s.stored(ctx, id)
		if err != nil {
			return err
		}
		rec, err := s.readEnd(id)
		if err != nil {
			return err
		}
		end := conversationEnd{reason: protocol.AssistantConversationNew}
		pending := rec.Reason != "" && rec.Generation == row.Generation
		if pending {
			end = conversationEnd{reason: rec.Reason, agent: rec.Agent}
		} else if _, err = os.Stat(s.segmentPath(id, row.Generation)); err == nil {
			pending = true
		} else if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("assistant: finish ending a conversation: %w", err)
		}
		if !pending && !rec.Deleting {
			continue
		}
		m := s.member(id)
		m.op.Lock()
		m.reset.Lock()
		err = nil
		if pending {
			err = s.endConversation(ctx, m, end)
		}
		if err == nil && (rec.Deleting || end.reason == protocol.AssistantConversationDeleted) {
			err = s.finishDelete(ctx, id)
		}
		m.reset.Unlock()
		m.op.Unlock()
		if err != nil {
			slog.Warn("assistant: finish ending a conversation; the next New conversation or Delete history tries again", "member", id, "error", err)
		}
	}
	return nil
}

// retain removes closed conversations past their age, then the oldest
// while the rest are over their size, each whole.
func (s *Service) retain(ctx context.Context, id domain.MemberID) error {
	if !s.cfg.Wake {
		return nil
	}
	rows, _, err := s.cfg.Store.AssistantConversations(ctx, id, 0, 0)
	if err != nil {
		return fmt.Errorf("assistant: remove old conversations: %w", err)
	}
	cutoff := s.now().Add(-historyMaxAge)
	var gone []int64
	var kept []store.AssistantConversation
	var total int64
	for _, r := range slices.Backward(rows) {
		switch {
		case r.State != protocol.AssistantConversationClosed:
		case r.EndedAt.Before(cutoff):
			gone = append(gone, r.Generation)
		default:
			kept, total = append(kept, r), total+r.Bytes
		}
	}
	for _, r := range kept {
		if total <= historyMaxBytes {
			break
		}
		gone, total = append(gone, r.Generation), total-r.Bytes
	}
	if len(gone) == 0 {
		return nil
	}
	for _, g := range gone {
		if err = removeFile(s.segmentPath(id, g)); err != nil {
			return fmt.Errorf("assistant: remove old conversations: %w", err)
		}
	}
	if err = s.cfg.Store.RemoveAssistantConversations(ctx, id, gone, protocol.AssistantRemovedByRetention); err != nil {
		return fmt.Errorf("assistant: remove old conversations: %w", err)
	}
	if err = s.historyRemoved(ctx, id, gone); err != nil {
		return fmt.Errorf("assistant: remove old conversations: %w", err)
	}
	return nil
}

// DeleteHistory deletes every conversation of the member, the current one
// included, their queued prompts and decided cards, and keeps each
// conversation's counts and dates. It returns how many conversations it
// deleted and their size. A failed step leaves the rest for a repeat.
func (s *Service) DeleteHistory(ctx context.Context, id domain.MemberID) (int, int64, error) {
	m := s.member(id)
	defer m.blockSideQuestions(ErrNotRunning)()
	m.op.Lock()
	n, size, gens, err := s.deleteHistoryLocked(ctx, m)
	m.op.Unlock()
	if err == nil && len(gens) > 0 {
		if hookErr := s.historyRemoved(ctx, id, gens); hookErr != nil {
			err = fmt.Errorf("tell what reads the history: %w", hookErr)
		}
	}
	if err != nil {
		return 0, 0, fmt.Errorf("assistant: delete history: %w; run Delete history again to finish", err)
	}
	return n, size, nil
}

// deleteHistoryLocked deletes every conversation. The generations it
// returns for the removal hooks name every removed one again, so a hook
// that failed before gets them on the next Delete history.
func (s *Service) deleteHistoryLocked(ctx context.Context, m *member) (int, int64, []int64, error) {
	if s.cfg.Wake {
		if err := s.ensureOpenRow(ctx, m.id); err != nil {
			return 0, 0, nil, fmt.Errorf("count the conversations: %w", err)
		}
	}
	rows, _, err := s.cfg.Store.AssistantConversations(ctx, m.id, 0, 0)
	if err != nil {
		return 0, 0, nil, fmt.Errorf("count the conversations: %w", err)
	}
	live, err := readBounds(s.logPath(m.id))
	if err != nil {
		return 0, 0, nil, fmt.Errorf("count the conversations: %w", err)
	}
	n, size := 0, live.size
	gens := make([]int64, 0, len(rows))
	for _, r := range rows {
		gens = append(gens, r.Generation)
		if r.State != protocol.AssistantConversationRemoved {
			n, size = n+1, size+r.Bytes
		}
	}
	if len(rows) == 0 && live.first > 0 {
		n = 1
	}
	slices.Sort(gens)
	if err = s.resetLocked(ctx, m, conversationEnd{reason: protocol.AssistantConversationDeleted}); err != nil {
		return 0, 0, nil, fmt.Errorf("end the conversation: %w", err)
	}
	if err = s.finishDelete(ctx, m.id); err != nil {
		return 0, 0, nil, err
	}
	return n, size, gens, nil
}

// finishDelete removes the history files and what the store keeps of the
// deleted conversations, then records the delete done.
func (s *Service) finishDelete(ctx context.Context, id domain.MemberID) error {
	if err := os.RemoveAll(s.historyDir(id)); err != nil {
		return fmt.Errorf("remove the history files: %w", err)
	}
	if err := s.cfg.Store.DeleteAssistantHistory(ctx, id); err != nil {
		return fmt.Errorf("remove the queued prompts and decided cards: %w", err)
	}
	rec, err := s.readEnd(id)
	if err != nil {
		return err
	}
	rec.Deleting = false
	return s.writeEnd(id, rec)
}
