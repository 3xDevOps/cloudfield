package assistant

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/scheduler"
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
			state := live.acp.State()
			out.ACPStream = scheduler.ACPStream{
				Replay: replay.Items, Reset: replay.Reset, TruncatedBefore: replay.TruncatedBefore, Epoch: Epoch(generation, replay.Epoch),
				Seq: replay.Seq, OldestSeq: replay.OldestSeq, Items: items, State: &state, Started: changed,
				Cancel: func() { cancel(); stopWatching() },
			}
			if out.OldestSeq, err = s.earlierSeq(ctx, id, live.acp.Log(), replay.OldestSeq); err != nil {
				out.Cancel()
				return Stream{}, err
			}
			return out, nil
		}
		if !errors.Is(subErr, acphost.ErrClosed) {
			stopWatching()
			return Stream{}, subErr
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
	if err != nil {
		stopWatching()
		return Stream{}, err
	}
	out.Replay, out.Reset, out.TruncatedBefore = replay.Items, replay.Reset, replay.TruncatedBefore
	out.Epoch, out.Seq = Epoch(generation, replay.Epoch), replay.Seq
	if out.OldestSeq, err = s.earlierSeq(ctx, id, log, replay.OldestSeq); err != nil {
		stopWatching()
		return Stream{}, err
	}
	return out, nil
}

// earlierSeq is the oldest seq a replay reports: zero when its oldest is
// the current log's first item and no kept conversation precedes it, as a
// log that starts after an ended conversation's seqs holds all there is.
func (s *Service) earlierSeq(ctx context.Context, id domain.MemberID, log *acphost.Log, oldest int64) (int64, error) {
	if oldest == 0 {
		return 0, nil
	}
	first, err := log.History(math.MaxInt64, 1)
	if err != nil {
		return 0, err
	}
	if first.OldestSeq != oldest || first.TruncatedBefore {
		return oldest, nil
	}
	if s.cfg.Wake {
		rows, _, err := s.cfg.Store.AssistantConversations(ctx, id, 0, 0)
		if err != nil {
			return 0, fmt.Errorf("assistant: read the conversations: %w", err)
		}
		for _, r := range rows {
			if r.State == protocol.AssistantConversationClosed {
				return oldest, nil
			}
		}
	}
	return 0, nil
}

func (s *Service) openLog(id domain.MemberID) (*acphost.Log, error) {
	log, err := acphost.OpenLogReadOnly(s.logPath(id))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return log, err
}

// Item reads item seq of the member's current or kept conversations and
// its context level, both of one generation: no reset moves it meanwhile.
func (s *Service) Item(ctx context.Context, id domain.MemberID, seq int64) (acphost.Item, string, error) {
	m := s.member(id)
	m.reset.RLock()
	defer m.reset.RUnlock()
	it, found, err := s.currentItem(id, seq)
	if err != nil {
		return acphost.Item{}, "", err
	}
	var generation int64
	if found {
		row, serr := s.stored(ctx, id)
		if serr != nil {
			return acphost.Item{}, "", serr
		}
		generation = row.Generation
	} else if it, generation, found, err = s.keptItem(ctx, id, seq); err != nil {
		return acphost.Item{}, "", err
	}
	if !found {
		return acphost.Item{}, "", fmt.Errorf("%w: %d", scheduler.ErrACPItemNotFound, seq)
	}
	level, err := s.FrameLevel(ctx, id, generation, it)
	if err != nil {
		return acphost.Item{}, "", err
	}
	return it, level, nil
}

func (s *Service) currentItem(id domain.MemberID, seq int64) (acphost.Item, bool, error) {
	if live := s.member(id).live(); live != nil {
		it, found, err := live.acp.Log().Item(seq)
		if !errors.Is(err, acphost.ErrLogClosed) {
			return it, found, err
		}
	}
	log, err := s.openLog(id)
	if err != nil || log == nil {
		return acphost.Item{}, false, err
	}
	defer func() { _ = log.Close() }()
	return log.Item(seq)
}
