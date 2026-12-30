package assistant

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"sync"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
)

type Stream struct {
	scheduler.ACPStream
	// Generation is the conversation the stream replays; ACPStream.Epoch
	// carries it, so a viewer of an earlier conversation starts over.
	Generation int64
	// Updates receives a value after each change of the status.
	Updates <-chan struct{}
}

// Epoch is the epoch a viewer sees for the log's epoch in a generation; it is
// never zero, which a viewer reports before it has seen any.
func Epoch(generation, logEpoch int64) int64 { return (generation+1)*EpochStride + logEpoch }

// Generation is the member's current conversation. It waits for a reset in
// progress, so a viewer whose stream ended with the session reads the new one.
func (s *Service) Generation(ctx context.Context, id domain.MemberID) (int64, error) {
	m := s.member(id)
	m.reset.RLock()
	defer m.reset.RUnlock()
	row, err := s.stored(ctx, id)
	if err != nil {
		return 0, err
	}
	return row.Generation, nil
}

// Subscribe replays the item log after afterSeq and, while a session is
// live, follows it. Started is closed when the session starts or ends or the
// conversation is reset, and the viewer resubscribes. A viewer that reports
// the epoch of an earlier conversation gets the whole log.
func (s *Service) Subscribe(ctx context.Context, id domain.MemberID, afterSeq, viewerEpoch int64) (Stream, error) {
	m := s.member(id)
	m.reset.RLock()
	defer m.reset.RUnlock()
	row, err := s.stored(ctx, id)
	if err != nil {
		return Stream{}, err
	}
	generation := row.Generation
	if viewerEpoch != 0 && viewerEpoch/EpochStride-1 != generation {
		afterSeq = 0
	}
	m.mu.Lock()
	live, changed := m.liveLocked(), m.changed
	m.mu.Unlock()
	updates, stopWatching := m.updates()
	out := Stream{Updates: updates, Generation: generation}
	out.Epoch = Epoch(generation, 0)
	out.Started, out.Cancel = changed, stopWatching
	if live != nil {
		replay, items, cancel, subErr := live.acp.Subscribe(afterSeq)
		if subErr == nil {
			if subErr = s.coverSeq(ctx, m, replay.Seq); subErr != nil {
				cancel()
				stopWatching()
				return Stream{}, subErr
			}
			stop := make(chan struct{})
			state := live.acp.State()
			out.ACPStream = scheduler.ACPStream{
				Replay: replay.Items, Reset: replay.Reset, TruncatedBefore: replay.TruncatedBefore, Epoch: Epoch(generation, replay.Epoch),
				Seq: replay.Seq, OldestSeq: olderThan(live.acp.Log(), replay.OldestSeq), Items: s.covered(m, items, stop), State: &state, Started: changed,
				Cancel: sync.OnceFunc(func() { close(stop); cancel(); stopWatching() }),
			}
			return out, nil
		}
		if !errors.Is(subErr, acphost.ErrClosed) {
			stopWatching()
			return Stream{}, itemReadError(id, subErr)
		}
		out.Started = live.ended
	}
	log, err := s.openLog(id)
	if err != nil {
		stopWatching()
		return Stream{}, err
	}
	if log == nil {
		return out, nil
	}
	defer func() { _ = log.Close() }()
	replay, err := log.Replay(afterSeq)
	if err == nil {
		err = s.coverSeq(ctx, m, replay.Seq)
	}
	if err != nil {
		stopWatching()
		return Stream{}, itemReadError(id, err)
	}
	out.Replay, out.Reset, out.TruncatedBefore = replay.Items, replay.Reset, replay.TruncatedBefore
	out.Epoch, out.Seq, out.OldestSeq = Epoch(generation, replay.Epoch), replay.Seq, olderThan(log, replay.OldestSeq)
	return out, nil
}

// olderThan keeps a replay's oldest seq only when the log holds an item
// before it: a conversation's seqs continue from the one before, so its first
// item is above 1 with nothing older to page. History before seq 0 reads no
// item, so its only error is a closed log, which still reports its first seq.
func olderThan(log *acphost.Log, oldest int64) int64 {
	if first, _ := log.History(0, 1); first.OldestSeq == oldest {
		return 0
	}
	return oldest
}

// covered passes on each item of in once the member's seq floor covers it,
// until in closes or stop does.
func (s *Service) covered(m *member, in <-chan acphost.Item, stop <-chan struct{}) <-chan acphost.Item {
	out := make(chan acphost.Item)
	go func() {
		defer close(out)
		for it := range in {
			if err := s.coverSeq(s.ctx, m, it.Seq); err != nil {
				slog.Warn("assistant: store the seq floor before an item goes to a viewer; the viewer resubscribes", "member", m.id, "error", err)
				return
			}
			select {
			case out <- it:
			case <-stop:
				return
			}
		}
	}()
	return out
}

// History is a page of the member's items for a client: every seq it
// returns, in any field, is covered by the stored floor first.
func (s *Service) History(id domain.MemberID, beforeSeq int64, limit int) (acphost.HistoryPage, error) {
	m := s.member(id)
	page, err := s.history(m, beforeSeq, limit)
	if err != nil {
		return acphost.HistoryPage{}, itemReadError(id, err)
	}
	high := page.OldestSeq
	if len(page.Items) > 0 {
		high = max(high, page.Items[len(page.Items)-1].Seq)
	}
	if err = s.coverSeq(s.ctx, m, high); err != nil {
		return acphost.HistoryPage{}, err
	}
	return page, nil
}

// history is a page of the member's items for the service's own reads,
// which store nothing.
func (s *Service) history(m *member, beforeSeq int64, limit int) (acphost.HistoryPage, error) {
	if beforeSeq <= 0 {
		beforeSeq = math.MaxInt64
	}
	if live := m.live(); live != nil {
		if p, lerr := live.acp.Log().History(beforeSeq, limit); !errors.Is(lerr, acphost.ErrLogClosed) {
			return p, lerr
		}
	}
	log, err := s.openLog(m.id)
	if err != nil || log == nil {
		return acphost.HistoryPage{}, err
	}
	defer func() { _ = log.Close() }()
	return log.History(beforeSeq, limit)
}

// openLog opens the member's item log to read, nil when there is none. A
// log it cannot read is errUnreadableLog, its cause in the server log: the
// cause names the log's path and what it holds.
func (s *Service) openLog(id domain.MemberID) (*acphost.Log, error) {
	log, err := acphost.OpenLogReadOnly(s.logPath(id))
	switch {
	case errors.Is(err, os.ErrNotExist):
		return nil, nil
	case err != nil:
		slog.Warn("assistant: read the item log", "member", id, "error", err)
		return nil, errUnreadableLog
	}
	return log, nil
}

func itemReadError(id domain.MemberID, err error) error {
	if errors.Is(err, acphost.ErrItemDecode) {
		slog.Warn("assistant: read a conversation item", "member", id, "error", err)
		return errUnreadableLog
	}
	return err
}

// Opening a log checks only the headers. Before discarding a conversation,
// check the payloads again in case another device has replaced it.
func (s *Service) logReadable(id domain.MemberID) bool {
	log, err := s.openLog(id)
	if log == nil {
		return err == nil
	}
	defer func() { _ = log.Close() }()
	return !errors.Is(checkItemPayloads(log), acphost.ErrItemDecode)
}

func checkItemPayloads(log *acphost.Log) error {
	for before := int64(math.MaxInt64); ; {
		page, err := log.History(before, 64)
		if err != nil {
			return err
		}
		if len(page.Items) == 0 {
			return nil
		}
		before = page.Items[0].Seq
	}
}

func (s *Service) Item(id domain.MemberID, seq int64) (acphost.Item, error) {
	m := s.member(id)
	read := func(log *acphost.Log) (acphost.Item, error) {
		it, found, err := log.Item(seq)
		switch {
		case err != nil:
			return acphost.Item{}, itemReadError(id, err)
		case !found:
			return acphost.Item{}, fmt.Errorf("%w: %d", scheduler.ErrACPItemNotFound, seq)
		}
		if err = s.coverSeq(s.ctx, m, it.Seq); err != nil {
			return acphost.Item{}, err
		}
		return it, nil
	}
	if live := m.live(); live != nil {
		it, err := read(live.acp.Log())
		if !errors.Is(err, acphost.ErrLogClosed) {
			return it, err
		}
	}
	log, err := s.openLog(id)
	if err != nil {
		return acphost.Item{}, err
	}
	if log == nil {
		return acphost.Item{}, fmt.Errorf("%w: %d", scheduler.ErrACPItemNotFound, seq)
	}
	defer func() { _ = log.Close() }()
	return read(log)
}
