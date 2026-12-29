package watch

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memberevent"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// keepEvents closes the wake batches that are due, follows the runs
// events are recorded for, and once every sweepEvery records the needs
// that have no event yet.
func (s *Service) keepEvents(ctx context.Context) {
	if s.events == nil {
		return
	}
	if err := s.events.CloseBatches(ctx); err != nil && ctx.Err() == nil {
		slog.Warn("watch: close due wake batches", "error", err)
	}
	if err := s.followGranted(ctx); err != nil && ctx.Err() == nil {
		slog.Warn("watch: follow the sessions grants cover", "error", err)
	}
	if now := s.now(); now.Sub(s.swept) >= sweepEvery {
		s.swept = now
		if err := s.sweep(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("watch: sweep for needs with no event", "error", err)
		}
	}
}

// granted is run id as read, and whether it is member's own live run, not
// one they received and have not adopted, in a workspace where its events
// are recorded (Events.Follows).
func (s *Service) granted(ctx context.Context, member domain.MemberID, id domain.RunID) (*domain.Run, bool, error) {
	if s.events == nil {
		return nil, false, nil
	}
	run, err := s.store.GetRun(ctx, id)
	if err != nil {
		return nil, false, fmt.Errorf("session %s: %w", id, err)
	}
	ok, err := s.covers(ctx, member, run, s.events.Follows)
	return run, ok, err
}

type observer func(ctx context.Context, member domain.MemberID, ws domain.WorkspaceID) (bool, error)

func (s *Service) covers(ctx context.Context, member domain.MemberID, run *domain.Run, observes observer) (bool, error) {
	if run.MemberID != member || run.AdoptionNeeded || run.Status.Terminal() {
		return false, nil
	}
	return observes(ctx, member, run.WorkspaceID)
}

// followGranted moves each held watch's expiry to DefaultExpiry from now,
// so it shows when the watch would end if the grant stopped; releases each
// held watch whose run is no longer followed for events; and follows every
// run that is and has no held watch.
func (s *Service) followGranted(ctx context.Context) error {
	type scope struct {
		member domain.MemberID
		ws     domain.WorkspaceID
	}
	seen := map[scope]bool{}
	observes := func(ctx context.Context, member domain.MemberID, ws domain.WorkspaceID) (bool, error) {
		k := scope{member, ws}
		if ok, read := seen[k]; read {
			return ok, nil
		}
		ok, err := s.events.Follows(ctx, member, ws)
		if err == nil {
			seen[k] = ok
		}
		return ok, err
	}
	held, err := s.store.HeldWatches(ctx)
	if err != nil {
		return err
	}
	type follow struct {
		member domain.MemberID
		run    domain.RunID
	}
	kept := map[follow]bool{}
	var errs []error
	for _, w := range held {
		run, rerr := s.store.GetRun(ctx, w.RunID)
		ok := false
		switch {
		case errors.Is(rerr, store.ErrNotFound):
		case rerr != nil:
			errs = append(errs, fmt.Errorf("session %s: %w", w.RunID, rerr))
			continue
		default:
			if ok, rerr = s.covers(ctx, w.MemberID, run, observes); rerr != nil {
				errs = append(errs, rerr)
				continue
			}
		}
		expires := s.now().Add(DefaultExpiry)
		if !ok {
			if _, rerr = s.store.ReleaseWatch(ctx, w.ID, expires); rerr != nil {
				errs = append(errs, rerr)
			}
			continue
		}
		kept[follow{w.MemberID, w.RunID}] = true
		if expires.Sub(w.ExpiresAt) > heldStep {
			if rerr = s.store.ExtendHeldWatch(ctx, w.ID, expires); rerr != nil {
				errs = append(errs, rerr)
			}
		}
		// A paused watch is not evaluated and one without needs_you reads
		// no need, so the needs of its run are recorded here.
		if w.State == protocol.WatchPaused || !slices.Contains(w.Conditions, protocol.WatchNeedsYou) {
			if rerr = s.recordNeeds(ctx, w.MemberID, run); rerr != nil {
				errs = append(errs, rerr)
			}
		}
	}
	members, err := s.events.Members(ctx)
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	for _, m := range members {
		runs, err := s.store.ListLiveRunsOwnedBy(ctx, m)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for _, run := range runs {
			if kept[follow{m, run.ID}] {
				continue
			}
			ok, err := observes(ctx, m, run.WorkspaceID)
			if err == nil && ok {
				_, err = s.Follow(ctx, m, run.ID)
			}
			if errors.Is(err, store.ErrNotOwned) {
				continue
			}
			if err != nil {
				errs = append(errs, fmt.Errorf("follow session %s for %s: %w", run.ID, m, err))
			}
		}
	}
	return errors.Join(errs...)
}

// sweep records, for each member whose sessions are followed for events,
// an event for each open question of theirs and each need of their own
// live runs that has none, through the recorder and need keys the watch
// path and coord use, so the two cannot make two events of one need.
func (s *Service) sweep(ctx context.Context) error {
	members, err := s.events.Members(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, m := range members {
		questions, err := s.store.MemberOpenQuestions(ctx, m)
		if err != nil {
			errs = append(errs, err)
		}
		for _, q := range questions {
			if err = s.events.Record(ctx, memberevent.QuestionEvent(q)); err != nil {
				errs = append(errs, err)
			}
		}
		runs, err := s.store.ListLiveRunsOwnedBy(ctx, m)
		if err != nil {
			errs = append(errs, err)
		}
		for _, run := range runs {
			if err = s.recordNeeds(ctx, m, run); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

// recordNeeds records member's event for each need run stands in now, as
// the watch path would for its notices, and, with its needs not held,
// settles the events of its requests and stalls it no longer stands in.
func (s *Service) recordNeeds(ctx context.Context, member domain.MemberID, run *domain.Run) error {
	if err := s.seedStall(ctx, run); err != nil {
		return err
	}
	run, needs, held, err := s.matchedNeeds(ctx, run)
	if err != nil {
		return err
	}
	var events []memberevent.Event
	if len(needs) == 0 && !held && s.events.Waking() {
		if stall := s.quietStall(run); stall != "" {
			events = append(events, s.stallEvent(member, run, stall))
		}
	}
	r := reading{run: run, inputs: map[string]*domain.RunInputRequest{}}
	for _, n := range needs {
		if n.input != nil {
			r.inputs[n.key] = n.input
		}
		if e, ok := s.eventOf(member, r, &store.WatchNotification{Condition: protocol.WatchNeedsYou, Key: n.key}); ok {
			events = append(events, e)
		}
	}
	var errs []error
	current := make([]string, 0, len(events))
	for _, e := range events {
		current = append(current, e.NeedKey)
		if err = s.events.Record(ctx, e); err != nil {
			errs = append(errs, err)
		}
	}
	if !held {
		if err = s.store.SettleGoneRunNeeds(ctx, member, run.ID, current, s.now()); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
