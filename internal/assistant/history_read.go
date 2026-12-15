package assistant

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"iter"
	"math"
	"os"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// HistoryPage is a page of the member's items across conversations, oldest
// first, with each item's context level.
type HistoryPage struct {
	Items []acphost.Item
	// Levels holds the context level of each item.
	Levels []string
	// OldestSeq is the oldest retained seq across every kept conversation;
	// TruncatedBefore says items before it were removed.
	OldestSeq       int64
	TruncatedBefore bool
	// Conversations are those the page's items belong to, oldest first,
	// after the removed ones directly before them.
	Conversations []protocol.AssistantConversation
}

// History pages back from beforeSeq through the current conversation and,
// with history kept, every kept one before it.
func (s *Service) History(ctx context.Context, id domain.MemberID, beforeSeq int64, limit int) (HistoryPage, error) {
	m := s.member(id)
	m.reset.RLock()
	defer m.reset.RUnlock()
	if beforeSeq <= 0 {
		beforeSeq = math.MaxInt64
	}
	cur, err := s.currentHistory(id, beforeSeq, limit)
	if err != nil {
		return HistoryPage{}, err
	}
	row, err := s.stored(ctx, id)
	if err != nil {
		return HistoryPage{}, err
	}
	page := HistoryPage{Items: cur.Items, OldestSeq: cur.OldestSeq, TruncatedBefore: cur.TruncatedBefore}
	gens := make([]int64, len(cur.Items))
	for i := range gens {
		gens[i] = row.Generation
	}
	var rows []store.AssistantConversation
	if s.cfg.Wake {
		if rows, _, err = s.cfg.Store.AssistantConversations(ctx, id, 0, 0); err != nil {
			return HistoryPage{}, fmt.Errorf("assistant: read the conversations: %w", err)
		}
	}
	oldestKept := row.Generation
	for _, r := range rows {
		if r.State == protocol.AssistantConversationClosed && r.Generation < oldestKept {
			oldestKept, page.OldestSeq = r.Generation, r.FirstSeq
		}
	}
	for _, r := range rows {
		if r.State == protocol.AssistantConversationRemoved && r.Generation < oldestKept && r.LastSeq >= r.FirstSeq {
			page.TruncatedBefore = true
		}
		if r.State != protocol.AssistantConversationClosed || r.Generation >= row.Generation || r.FirstSeq >= beforeSeq || len(page.Items) >= limit {
			continue
		}
		items, segErr := segmentHistory(s.segmentPath(id, r.Generation), beforeSeq, limit-len(page.Items))
		if segErr != nil {
			return HistoryPage{}, segErr
		}
		page.Items = append(items, page.Items...)
		gens = append(slices.Repeat([]int64{r.Generation}, len(items)), gens...)
	}
	level := s.leveler(ctx, id)
	page.Levels = make([]string, len(page.Items))
	for i, it := range page.Items {
		if page.Levels[i], err = level(gens[i], it); err != nil {
			return HistoryPage{}, err
		}
	}
	page.Conversations, err = s.pageConversations(ctx, id, rows, gens)
	return page, err
}

func (s *Service) currentHistory(id domain.MemberID, beforeSeq int64, limit int) (acphost.HistoryPage, error) {
	if live := s.member(id).live(); live != nil {
		page, err := live.acp.Log().History(beforeSeq, limit)
		if !errors.Is(err, acphost.ErrLogClosed) {
			return page, err
		}
	}
	log, err := s.openLog(id)
	if err != nil || log == nil {
		return acphost.HistoryPage{}, err
	}
	defer func() { _ = log.Close() }()
	return log.History(beforeSeq, limit)
}

func segmentHistory(path string, beforeSeq int64, limit int) ([]acphost.Item, error) {
	l, err := acphost.OpenLogReadOnly(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("assistant: read a kept conversation: %w", err)
	}
	defer func() { _ = l.Close() }()
	page, err := l.History(beforeSeq, limit)
	if err != nil {
		return nil, fmt.Errorf("assistant: read a kept conversation: %w", err)
	}
	return page.Items, nil
}

// pageConversations are the rows of the generations gens holds, after the
// removed rows directly before the oldest of them, oldest first.
func (s *Service) pageConversations(ctx context.Context, id domain.MemberID, rows []store.AssistantConversation, gens []int64) ([]protocol.AssistantConversation, error) {
	if len(gens) == 0 {
		return nil, nil
	}
	var out []protocol.AssistantConversation
	for _, r := range slices.Backward(rows) {
		if !slices.Contains(gens, r.Generation) {
			if r.State != protocol.AssistantConversationRemoved || r.Generation > gens[0] {
				continue
			}
			if slices.ContainsFunc(rows, func(o store.AssistantConversation) bool {
				return o.Generation > r.Generation && o.Generation < gens[0] && o.State != protocol.AssistantConversationRemoved
			}) {
				continue
			}
		}
		c, err := s.conversation(ctx, id, r, false)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}

// Conversations lists the member's conversations below generation before,
// newest first.
func (s *Service) Conversations(ctx context.Context, id domain.MemberID, before int64, limit int) ([]protocol.AssistantConversation, bool, error) {
	if !s.cfg.Wake {
		return nil, false, ErrHistoryOff
	}
	if limit <= 0 || limit > protocol.AssistantConversationsMaxLimit {
		limit = protocol.AssistantConversationsMaxLimit
	}
	if err := s.ensureOpenRow(ctx, id); err != nil {
		return nil, false, err
	}
	rows, more, err := s.cfg.Store.AssistantConversations(ctx, id, before, limit)
	if err != nil {
		return nil, false, fmt.Errorf("assistant: read the conversations: %w", err)
	}
	out := make([]protocol.AssistantConversation, 0, len(rows))
	for _, r := range rows {
		c, err := s.conversation(ctx, id, r, true)
		if err != nil {
			return nil, false, err
		}
		out = append(out, c)
	}
	return out, more, nil
}

func (s *Service) conversation(ctx context.Context, id domain.MemberID, r store.AssistantConversation, preview bool) (protocol.AssistantConversation, error) {
	c := protocol.AssistantConversation{V: protocol.AssistantHistoryVersion, Generation: r.Generation, Agent: r.Agent, FirstSeq: r.FirstSeq,
		StartedAt: r.StartedAt, EndedAt: r.EndedAt, End: r.EndReason, State: r.State, RemovedBy: r.RemovedBy, Temporary: r.Temporary, Bytes: r.Bytes,
		Level: levelOutside}
	if r.State != protocol.AssistantConversationOpen {
		c.LastSeq = r.LastSeq
	}
	if rec, found, err := s.contextRecord(ctx, id, r.Generation); err != nil {
		return protocol.AssistantConversation{}, err
	} else if found {
		c.Level = rec.lowest()
	}
	path := s.segmentPath(id, r.Generation)
	switch r.State {
	case protocol.AssistantConversationRemoved:
		return c, nil
	case protocol.AssistantConversationOpen:
		path = s.logPath(id)
	}
	for it, err := range logItems(path) {
		if err != nil {
			return protocol.AssistantConversation{}, fmt.Errorf("assistant: read conversation %d: %w", r.Generation, err)
		}
		c.Items++
		if preview && c.Preview == "" && it.Message != nil && it.Message.Role == "user" && it.Message.ParentID == "" {
			c.Preview = cutPreview(it.Message.Text)
		}
	}
	if r.State == protocol.AssistantConversationOpen {
		if info, err := os.Stat(path); err == nil {
			c.Bytes = info.Size()
		}
	}
	return c, nil
}

func cutPreview(s string) string {
	s = strings.TrimSpace(s)
	if len(s) <= previewBytes {
		return s
	}
	n := previewBytes
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func (s *Service) contextRecord(ctx context.Context, id domain.MemberID, generation int64) (ContextRecord, bool, error) {
	if s.cfg.Levels == nil {
		return ContextRecord{}, false, nil
	}
	rec, found, err := s.cfg.Levels.ConversationContext(ctx, id, generation)
	if err != nil {
		return ContextRecord{}, false, fmt.Errorf("assistant: read the context level of conversation %d: %w", generation, err)
	}
	return rec, found, nil
}

// leveler returns the context level of an item of a generation: server for
// what the server wrote, else the conversation's context level at the
// item's time, outside with no record.
func (s *Service) leveler(ctx context.Context, id domain.MemberID) func(generation int64, it acphost.Item) (string, error) {
	type cached struct {
		rec   ContextRecord
		found bool
	}
	seen := map[int64]cached{}
	return func(generation int64, it acphost.Item) (string, error) {
		if it.Kind == acphost.KindNotice || it.Kind == acphost.KindReset {
			return levelServer, nil
		}
		c, ok := seen[generation]
		if !ok {
			rec, found, err := s.contextRecord(ctx, id, generation)
			if err != nil {
				return "", err
			}
			c = cached{rec, found}
			seen[generation] = c
		}
		if !c.found {
			return levelOutside, nil
		}
		return c.rec.at(it.Time), nil
	}
}

// FrameLevel is the context level of an item of the member's conversation
// generation.
func (s *Service) FrameLevel(ctx context.Context, id domain.MemberID, generation int64, it acphost.Item) (string, error) {
	return s.leveler(ctx, id)(generation, it)
}

// LevelAt is the context level of an item of any of the member's
// conversations.
func (s *Service) LevelAt(ctx context.Context, id domain.MemberID, it acphost.Item) (string, error) {
	row, err := s.stored(ctx, id)
	if err != nil {
		return "", err
	}
	generation := row.Generation
	if it.Seq < row.LastSeq+1 && s.cfg.Wake {
		rows, _, err := s.cfg.Store.AssistantConversations(ctx, id, 0, 0)
		if err != nil {
			return "", fmt.Errorf("assistant: read the conversations: %w", err)
		}
		for _, r := range rows {
			if r.FirstSeq <= it.Seq {
				generation = r.Generation
				break
			}
		}
	}
	return s.FrameLevel(ctx, id, generation, it)
}

// Items reads every kept item of the member's conversation generation.
func (s *Service) Items(ctx context.Context, id domain.MemberID, generation int64) (iter.Seq2[acphost.Item, error], error) {
	if !s.cfg.Wake {
		return nil, ErrHistoryOff
	}
	m := s.member(id)
	return openedItems(func() (*acphost.Log, error) {
		// Which file holds the generation is decided when the iteration
		// starts, with no reset moving it meanwhile.
		m.reset.RLock()
		defer m.reset.RUnlock()
		row, err := s.stored(ctx, id)
		if err != nil {
			return nil, err
		}
		if generation == row.Generation {
			return acphost.OpenLogReadOnly(s.logPath(id))
		}
		return acphost.OpenLogReadOnly(s.segmentPath(id, generation))
	}), nil
}

// keptItem finds the item seq in the member's kept conversations and
// returns it with its conversation's generation.
func (s *Service) keptItem(ctx context.Context, id domain.MemberID, seq int64) (acphost.Item, int64, bool, error) {
	if !s.cfg.Wake {
		return acphost.Item{}, 0, false, nil
	}
	rows, _, err := s.cfg.Store.AssistantConversations(ctx, id, 0, 0)
	if err != nil {
		return acphost.Item{}, 0, false, fmt.Errorf("assistant: read the conversations: %w", err)
	}
	for _, r := range rows {
		if r.State != protocol.AssistantConversationClosed || seq < r.FirstSeq || seq > r.LastSeq {
			continue
		}
		l, err := acphost.OpenLogReadOnly(s.segmentPath(id, r.Generation))
		if errors.Is(err, fs.ErrNotExist) {
			return acphost.Item{}, 0, false, nil
		}
		if err != nil {
			return acphost.Item{}, 0, false, fmt.Errorf("assistant: read a kept conversation: %w", err)
		}
		defer func() { _ = l.Close() }()
		it, found, err := l.Item(seq)
		return it, r.Generation, found, err
	}
	return acphost.Item{}, 0, false, nil
}

// ensureOpenRow records the member's current conversation once its log
// holds an item, for one that began before any end recorded it.
func (s *Service) ensureOpenRow(ctx context.Context, id domain.MemberID) error {
	row, err := s.stored(ctx, id)
	if err != nil {
		return err
	}
	rows, _, err := s.cfg.Store.AssistantConversations(ctx, id, row.Generation+1, 1)
	if err != nil {
		return fmt.Errorf("assistant: read the conversations: %w", err)
	}
	if len(rows) > 0 && rows[0].Generation == row.Generation {
		return nil
	}
	live, err := readBounds(s.logPath(id))
	if err != nil {
		return fmt.Errorf("assistant: read the conversation: %w", err)
	}
	if live.first == 0 {
		return nil
	}
	if err = s.cfg.Store.OpenAssistantConversation(ctx, id, row.Generation, row.Agent, live.first, live.started); err != nil {
		return fmt.Errorf("assistant: %w", err)
	}
	return nil
}

// historyInfo is what the status says of the member's history.
func (s *Service) historyInfo(ctx context.Context, id domain.MemberID) (*protocol.AssistantHistoryInfo, error) {
	info := &protocol.AssistantHistoryInfo{V: protocol.AssistantHistoryVersion, On: s.cfg.Wake}
	if !s.cfg.Wake {
		return info, nil
	}
	if err := s.ensureOpenRow(ctx, id); err != nil {
		return nil, err
	}
	rows, _, err := s.cfg.Store.AssistantConversations(ctx, id, 0, 0)
	if err != nil {
		return nil, fmt.Errorf("assistant: read the conversations: %w", err)
	}
	for _, r := range rows {
		if r.State == protocol.AssistantConversationRemoved {
			continue
		}
		info.Conversations++
		info.Bytes += r.Bytes
		info.OldestAt = r.StartedAt
	}
	if fi, err := os.Stat(s.logPath(id)); err == nil {
		info.Bytes += fi.Size()
	}
	return info, nil
}
