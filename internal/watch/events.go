package watch

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/memberevent"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/push"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// Events records a member's events, closes their wake batches and says
// whose sessions are followed for them. Satisfied by *memberevent.Recorder.
type Events interface {
	Record(ctx context.Context, e memberevent.Event) error
	CloseBatches(ctx context.Context) error
	Members(ctx context.Context) ([]domain.MemberID, error)
	Follows(ctx context.Context, member domain.MemberID, ws domain.WorkspaceID) (bool, error)
	// Observes reports whether member's grant in ws lets their delegate
	// observe now.
	Observes(ctx context.Context, member domain.MemberID, ws domain.WorkspaceID) (bool, error)
	// Waking reports whether the assistant-wake server option is on.
	Waking() bool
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
		if stall := s.stalled(run); stall != "" {
			return s.stallEvent(member, run, stall), true
		}
		e.UsageLimit = s.runs.UsageLimited(run.ID)
	}
	return e, true
}

type stallEntry struct {
	stall domain.Stall
	key   string
}

// stalled is the stall run waits in as read, noted with the need key of
// the status sequence it entered it at: a run read in the stall it was
// last read in keeps that key, whatever was written since.
func (s *Service) stalled(run *domain.Run) domain.Stall {
	stall := s.runs.Stalled(run.ID, run.Activity)
	s.stallMu.Lock()
	defer s.stallMu.Unlock()
	switch {
	case stall == "":
		delete(s.stalls, run.ID)
	case s.stalls[run.ID].stall != stall:
		s.stalls[run.ID] = stallEntry{stall: stall, key: domain.StallNeed(run.ID, stall, run.StatusSeq)}
	}
	return stall
}

// seedStall notes run's stall, on its first reading since the service
// started, with the key of the open event of that stall, so a restart
// keeps the need key of a stall that goes on.
func (s *Service) seedStall(ctx context.Context, run *domain.Run) error {
	s.stallMu.Lock()
	_, noted := s.stalls[run.ID]
	s.stallMu.Unlock()
	stall := s.runs.Stalled(run.ID, run.Activity)
	if noted || stall == "" {
		return nil
	}
	key, err := s.store.OpenStallKey(ctx, run.ID, stall)
	if err != nil || key == "" {
		return err
	}
	s.stallMu.Lock()
	if _, noted = s.stalls[run.ID]; !noted {
		s.stalls[run.ID] = stallEntry{stall: stall, key: key}
	}
	s.stallMu.Unlock()
	return nil
}

// stallEvent is member's event of run's stall, keyed by the status
// sequence it entered the stall at.
func (s *Service) stallEvent(member domain.MemberID, run *domain.Run, stall domain.Stall) memberevent.Event {
	key := domain.StallNeed(run.ID, stall, run.StatusSeq)
	s.stallMu.Lock()
	if at, ok := s.stalls[run.ID]; ok && at.stall == stall {
		key = at.key
	}
	s.stallMu.Unlock()
	e := memberevent.Event{Member: member, Run: run, Kind: memberevent.KindStall, NeedKey: key,
		UsageLimit: s.runs.UsageLimited(run.ID)}
	e.Payload.Stall = stall
	return e
}

// quietStall is the stall run waits in when the push layer shows its need
// and does not announce it, as for a message behind a turn: no notice
// fires for it, and its event is recorded without one.
func (s *Service) quietStall(run *domain.Run) domain.Stall {
	if !run.Status.Live() || !run.NeedsAttention(false) || run.Review == domain.ReviewReady || push.AttentionBody(run) != "" {
		return ""
	}
	return s.stalled(run)
}

// recordQuietStall records the event of the stall r's run waits in with no
// notice, for a watch that records events.
func (s *Service) recordQuietStall(ctx context.Context, w *store.Watch, r reading) error {
	if s.events == nil || !s.events.Waking() || !followed(w) && !w.Held || r.run == nil || r.quiet == "" {
		return nil
	}
	if err := s.events.Record(ctx, s.stallEvent(w.MemberID, r.run, r.quiet)); err != nil {
		return fmt.Errorf("watch %s: %w", w.ID, err)
	}
	return nil
}

// settleGoneNeeds settles the events of w's run's requests and stalls that
// r, a reading with its needs not held, no longer finds, for a watch that
// records events: an answered request or a cleared stall needs no turn.
func (s *Service) settleGoneNeeds(ctx context.Context, w *store.Watch, r reading) error {
	if s.events == nil || !followed(w) && !w.Held || r.run == nil || r.held || !slices.Contains(w.Conditions, protocol.WatchNeedsYou) {
		return nil
	}
	var current []string
	for _, n := range r.notices {
		if e, ok := s.eventOf(w.MemberID, r, &store.WatchNotification{Condition: n.Condition, Key: n.Key}); ok {
			current = append(current, e.NeedKey)
		}
	}
	if r.quiet != "" {
		current = append(current, s.stallEvent(w.MemberID, r.run, r.quiet).NeedKey)
	}
	if err := s.store.SettleGoneRunNeeds(ctx, w.MemberID, r.run.ID, current, s.now()); err != nil {
		return fmt.Errorf("watch %s: %w", w.ID, err)
	}
	return nil
}
