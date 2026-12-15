package watch

import (
	"context"
	"fmt"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/memberevent"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// Events records a member's events, closes their wake batches and says
// whose sessions are followed for them. Satisfied by *memberevent.Recorder.
type Events interface {
	Record(ctx context.Context, e memberevent.Event) error
	CloseBatches(ctx context.Context) error
	Members(ctx context.Context) ([]domain.MemberID, error)
	Follows(ctx context.Context, member domain.MemberID, ws domain.WorkspaceID) (bool, error)
}

// recordEvents records an event for each notice of notes that a watch
// Follow made, or one a grant holds, found on its run. It runs before the
// evaluation is saved, so an event that cannot be recorded fails the
// commit, which is tried again, and the notice is not taken as fired
// without its event.
func (s *Service) recordEvents(ctx context.Context, w *store.Watch, r reading, notes []*store.WatchNotification) error {
	if s.events == nil || !followed(w) && !w.Held || r.run == nil {
		return nil
	}
	for _, n := range notes {
		e, ok := s.eventOf(w.MemberID, r, n)
		if !ok {
			continue
		}
		if err := s.events.Record(ctx, e); err != nil {
			return fmt.Errorf("watch %s: %w", w.ID, err)
		}
	}
	return nil
}

func (s *Service) eventOf(member domain.MemberID, r reading, n *store.WatchNotification) (memberevent.Event, bool) {
	run := r.run
	e := memberevent.Event{Member: member, Run: run, Kind: memberevent.KindReport, NeedKey: domain.ReportNeed(run.ID, run.StatusSeq)}
	switch {
	case n.Condition == protocol.WatchFinished:
		e.Payload.Finished = true
	case n.Condition != protocol.WatchNeedsYou:
		return e, false
	case r.inputs[n.Key] != nil:
		in := r.inputs[n.Key]
		e.Kind, e.NeedKey, e.Payload.InputKind = memberevent.KindInput, domain.InputNeed(run.ID, in.ID), in.Kind
	case !strings.HasPrefix(n.Key, "status:"):
		return e, false
	default:
		e.UsageLimit = s.runs.UsageLimited(run.ID)
		if stall := s.runs.Stalled(run.ID, run.Activity); stall != "" {
			e.Kind, e.NeedKey, e.Payload.Stall = memberevent.KindStall, domain.StallNeed(run.ID, stall, run.StatusSeq), stall
		}
	}
	return e, true
}
