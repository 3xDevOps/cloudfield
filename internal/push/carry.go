package push

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// carryChanged has each carry request of run read again by its watcher, or
// by a new one for a request with none: every request a carried session
// raises is pushed on its own, under its own topic, so a second never
// replaces the first on a device.
func (s *Service) carryChanged(ctx context.Context, run domain.RunID) {
	inputs, _ := s.runs.InputState(run)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.carryWatched == nil {
		s.carryWatched = map[domain.RunID]map[string]chan struct{}{}
	}
	watching := s.carryWatched[run]
	for _, in := range inputs {
		if in.SessionID != domain.CarrySessionID || watching[in.ID] != nil {
			continue
		}
		if watching == nil {
			watching = map[string]chan struct{}{}
			s.carryWatched[run] = watching
		}
		signal := make(chan struct{}, 1)
		watching[in.ID] = signal
		id := in.ID
		s.wg.Go(func() { s.watchCarry(ctx, run, id, signal) })
	}
	for _, signal := range watching {
		select {
		case signal <- struct{}{}:
		default:
		}
	}
}

// watchCarry pushes carry request id of run to the member it waits on once
// they are away from the dashboard and outside quiet hours, and clears it
// from their devices once it no longer waits.
func (s *Service) watchCarry(ctx context.Context, run domain.RunID, id string, signal chan struct{}) {
	var pushed domain.MemberID
	var title string
	for {
		r, in, err := s.readCarry(ctx, run, id)
		var wake <-chan time.Time
		switch {
		case err != nil:
			slog.Warn("push: read a carry request; trying again later", "run", run, "request", id, "in", retry, "error", err)
			wake = time.After(retry)
		case in == nil:
			if pushed != "" {
				if results, clearErr := s.Deliver(ctx, pushed, Message{Title: RunTitle(r), Run: run, Topic: id, Clear: true}); failed(results, clearErr) {
					slog.Warn("push: a device was not told a carry request ended; trying again later", "run", run, "request", id, "in", retry, "error", errors.Join(clearErr, deviceErrors(results)))
					wake = time.After(retry)
					break
				}
				pushed = ""
			}
			if s.unwatchCarry(run, id, signal) {
				return
			}
		case pushed == "" || in.Title != title:
			if at, dueErr := s.carryDue(ctx, in.For); dueErr != nil {
				slog.Warn("push: read notification settings for a carry request; trying again later", "member", in.For, "error", dueErr)
				wake = time.After(retry)
			} else if wait := at.Sub(s.now()); wait > 0 {
				wake = time.After(wait)
			} else if results, sendErr := s.Deliver(ctx, in.For, Message{Title: RunTitle(r), Body: in.Title, Run: run, Topic: id, Urgent: true}); sendErr != nil {
				slog.Warn("push: list subscriptions for a carry request; trying again later", "member", in.For, "error", sendErr)
				wake = time.After(retry)
			} else {
				if failed(results, nil) {
					slog.Warn("push: a carry request was not delivered", "member", in.For, "error", deviceErrors(results))
				}
				pushed, title = in.For, in.Title
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-signal:
		case <-wake:
		}
	}
}

// readCarry is run and its carry request id while it waits on a member who
// still reaches run; nil when it no longer does.
func (s *Service) readCarry(ctx context.Context, run domain.RunID, id string) (*domain.Run, *domain.RunInputRequest, error) {
	r, err := s.store.GetRun(ctx, run)
	if errors.Is(err, store.ErrNotFound) {
		return &domain.Run{ID: run}, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	inputs, held := s.runs.InputState(run)
	if held || r.Status.Terminal() {
		return r, nil, nil
	}
	for i := range inputs {
		if inputs[i].ID != id || inputs[i].SessionID != domain.CarrySessionID {
			continue
		}
		reaches, reachErr := s.reachesRun(ctx, inputs[i].For, r)
		if reachErr != nil || !reaches {
			return r, nil, reachErr
		}
		return r, &inputs[i], nil
	}
	return r, nil, nil
}

// carryDue is when a carry request may be pushed to member: once they left
// the dashboard and their quiet hours ended.
func (s *Service) carryDue(ctx context.Context, member domain.MemberID) (time.Time, error) {
	at := s.freeAt(member)
	prefs, err := s.store.GetNotifyPrefs(ctx, member)
	if err != nil {
		return time.Time{}, err
	}
	if until, quiet := QuietUntil(prefs, s.now()); quiet && until.After(at) {
		at = until
	}
	return at, nil
}

func (s *Service) unwatchCarry(run domain.RunID, id string, signal chan struct{}) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(signal) > 0 {
		return false
	}
	delete(s.carryWatched[run], id)
	if len(s.carryWatched[run]) == 0 {
		delete(s.carryWatched, run)
	}
	return true
}

// withoutCarry is inputs without a carried session's requests, which are
// needs of their own (watchCarry).
func withoutCarry(inputs []domain.RunInputRequest) []domain.RunInputRequest {
	return slices.DeleteFunc(slices.Clone(inputs), func(in domain.RunInputRequest) bool { return in.SessionID == domain.CarrySessionID })
}

// sinkClear is the sink's update for run, read needing nothing of its
// own. The sink keeps one message per run, so it shows the oldest carry
// request that waits, and is cleared when none does.
func (s *Service) sinkClear(ctx context.Context, run *domain.Run, id domain.RunID) error {
	if c := s.sinkCarry(run); c != nil {
		return s.sink.Need(ctx, run, *c)
	}
	return s.sink.Clear(ctx, id)
}

// sinkCarry is the sink's need for run while it needs nothing of its own:
// its oldest carry request that waits, nil when none does.
func (s *Service) sinkCarry(run *domain.Run) *Need {
	if run == nil {
		return nil
	}
	inputs, held := s.runs.InputState(run.ID)
	if held || run.Status.Terminal() {
		return nil
	}
	for i := range inputs {
		if inputs[i].SessionID == domain.CarrySessionID {
			return &Need{Key: string(inputs[i].For) + "|" + inputKey(&inputs[i]), Body: clip(inputs[i].Title, maxBodyRunes), Answer: inputs[i].ID, Member: inputs[i].For}
		}
	}
	return nil
}
