package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

const briefWindow = 24 * time.Hour

var (
	// ErrBriefOff means this server serves no brief.
	ErrBriefOff = errors.New("assistant: the brief is off on this server")
	// ErrBriefSeenAhead refuses a seen time later than the server's.
	ErrBriefSeenAhead = errors.New("assistant.brief.seen: at is after the server's time")
)

// BriefCount counts one of a brief's numbers for a member since a time.
type BriefCount func(ctx context.Context, member domain.MemberID, since time.Time) (int, error)

type briefRegistry struct {
	mu     sync.Mutex
	counts map[string][]BriefCount
}

func (r *briefRegistry) of(name string) []BriefCount {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]BriefCount(nil), r.counts[name]...)
}

var briefCounts briefRegistry

// RegisterBriefCount adds f to the brief's count name: handled, prepared
// or at_limit.
func RegisterBriefCount(name string, f BriefCount) {
	briefCounts.mu.Lock()
	defer briefCounts.mu.Unlock()
	if briefCounts.counts == nil {
		briefCounts.counts = map[string][]BriefCount{}
	}
	briefCounts.counts[name] = append(briefCounts.counts[name], f)
}

// Brief counts, from the server's records, what changed for the member
// since they last saw the brief and what waits for them now. It works with
// the member's Assistant off.
func (s *Service) Brief(ctx context.Context, id domain.MemberID, now time.Time) (protocol.AssistantBrief, error) {
	if !s.cfg.Wake {
		return protocol.AssistantBrief{}, ErrBriefOff
	}
	since, err := s.cfg.Store.AssistantBriefSeen(ctx, id)
	if err != nil {
		return protocol.AssistantBrief{}, fmt.Errorf("assistant: %w", err)
	}
	if since.IsZero() {
		since = now.Add(-briefWindow)
	}
	reach, err := s.reach(ctx, s.member(id))
	if err != nil {
		return protocol.AssistantBrief{}, err
	}
	finished, limited, err := s.cfg.Store.AssistantBriefRuns(ctx, id, since, reach)
	if err != nil {
		return protocol.AssistantBrief{}, fmt.Errorf("assistant: %w", err)
	}
	waiting, err := s.waiting(ctx, id)
	if err != nil {
		return protocol.AssistantBrief{}, err
	}
	b := protocol.AssistantBrief{V: protocol.AssistantBriefVersion, Since: since, Finished: finished, Waiting: waiting, AtLimit: len(limited),
		Lists: map[string]protocol.AssistantRoute{
			protocol.AssistantBriefFinished: {Page: "timeline"},
			protocol.AssistantBriefWaiting:  {Page: "needs-you"},
			protocol.AssistantBriefAtLimit:  {Page: "sessions"},
		}}
	for name, into := range map[string]*int{protocol.AssistantBriefHandled: &b.Handled, protocol.AssistantBriefPrepared: &b.Prepared,
		protocol.AssistantBriefAtLimit: &b.AtLimit} {
		for _, f := range briefCounts.of(name) {
			n, cerr := f(ctx, id, since)
			if cerr != nil {
				return protocol.AssistantBrief{}, fmt.Errorf("assistant: count %s for the brief: %w", name, cerr)
			}
			*into += n
		}
	}
	if len(limited) == 1 && b.AtLimit == 1 {
		b.Lists[protocol.AssistantBriefAtLimit] = protocol.AssistantRoute{Page: "run", Run: string(limited[0])}
	}
	if b.Handled > 0 {
		b.Lists[protocol.AssistantBriefHandled] = protocol.AssistantRoute{Page: "timeline", Tab: protocol.AssistantBriefHandled}
	}
	return b, nil
}

// waiting counts the member's Needs you items, read as the member reads
// them.
func (s *Service) waiting(ctx context.Context, id domain.MemberID) (int, error) {
	raw, perr := s.cfg.Caller(id).Call(ctx, protocol.MethodAttentionList, json.RawMessage("{}"))
	if perr != nil {
		return 0, fmt.Errorf("assistant: count what waits for you: %w", perr)
	}
	var res protocol.AttentionListResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return 0, fmt.Errorf("assistant: decode what waits for you: %w", err)
	}
	return len(res.Items), nil
}

// BriefSeen records that the member saw the brief at at; an earlier at
// than the stored one changes nothing. Like Brief, it needs the wake
// option.
func (s *Service) BriefSeen(ctx context.Context, id domain.MemberID, at, now time.Time) error {
	if !s.cfg.Wake {
		return ErrBriefOff
	}
	if at.After(now) {
		return ErrBriefSeenAhead
	}
	if err := s.cfg.Store.SetAssistantBriefSeen(ctx, id, at); err != nil {
		return fmt.Errorf("assistant: %w", err)
	}
	return nil
}
