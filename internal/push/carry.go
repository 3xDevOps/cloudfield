package push

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// carryWatch holds the watcher of each carry request, by run, and the
// signal that has it read the request again. count is how many there are,
// so a run with no carry request and none watched takes no lock.
type carryWatch struct {
	mu      sync.Mutex
	watched map[domain.RunID]map[string]chan struct{}
	count   atomic.Int64
}

// carrySeen has each carry request of run read again by its watcher, or
// by a new one for a request in inputs with none: every request a carried
// session raises is pushed on its own, under its own topic, so a second
// never replaces the first on a device. inputs is what the run's own watch
// just read.
func (s *Service) carrySeen(ctx context.Context, run domain.RunID, inputs []domain.RunInputRequest) {
	if s.carry.count.Load() == 0 && !slices.ContainsFunc(inputs, isCarry) {
		return
	}
	s.carry.mu.Lock()
	defer s.carry.mu.Unlock()
	if s.carry.watched == nil {
		s.carry.watched = map[domain.RunID]map[string]chan struct{}{}
	}
	watching := s.carry.watched[run]
	for _, in := range inputs {
		if !isCarry(in) || watching[in.ID] != nil {
			continue
		}
		if watching == nil {
			watching = map[string]chan struct{}{}
			s.carry.watched[run] = watching
		}
		signal := make(chan struct{}, 1)
		watching[in.ID] = signal
		s.carry.count.Add(1)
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

func isCarry(in domain.RunInputRequest) bool { return in.SessionID == domain.CarrySessionID }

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
			} else if answer, answerErr := s.carryAnswer(ctx, run, id); answerErr != nil {
				slog.Warn("push: read a carry request; trying again later", "run", run, "request", id, "in", retry, "error", answerErr)
				wake = time.After(retry)
			} else if results, sendErr := s.Deliver(ctx, in.For, Message{Title: RunTitle(r), Body: in.Title, Run: run, Topic: id, Urgent: true, Answer: answer}); sendErr != nil {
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

// carryAnswer is the answers a device offers for carry request id of run;
// nil for every kind but a request to start the session.
func (s *Service) carryAnswer(ctx context.Context, run domain.RunID, id string) (*Answer, error) {
	r, err := s.store.GetCarryRequest(ctx, id)
	if errors.Is(err, store.ErrNotFound) || err == nil && carry.RequestKind(r.Kind) != carry.RequestStart {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	allow, deny := carry.Answers(carry.RequestStart)
	return &Answer{Run: string(run), Request: id, Allow: allow, Deny: deny}, nil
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
	s.carry.mu.Lock()
	defer s.carry.mu.Unlock()
	if len(signal) > 0 {
		return false
	}
	delete(s.carry.watched[run], id)
	if len(s.carry.watched[run]) == 0 {
		delete(s.carry.watched, run)
	}
	s.carry.count.Add(-1)
	return true
}

// withoutCarry is inputs without a carried session's requests, which are
// needs of their own (watchCarry).
func withoutCarry(inputs []domain.RunInputRequest) []domain.RunInputRequest {
	if !slices.ContainsFunc(inputs, isCarry) {
		return inputs
	}
	return slices.DeleteFunc(slices.Clone(inputs), isCarry)
}

// sinkClear is the sink's update for run, read needing nothing of its
// own with inputs and held. The sink keeps one message per run, so it
// shows the oldest carry request that waits, and is cleared when none does.
func (s *Service) sinkClear(ctx context.Context, run *domain.Run, id domain.RunID, inputs []domain.RunInputRequest, held bool) error {
	if c := sinkCarry(run, inputs, held); c != nil {
		return s.sink.Need(ctx, run, *c)
	}
	return s.sink.Clear(ctx, id)
}

// sinkCarry is the sink's need for run while it needs nothing of its own:
// its oldest carry request in inputs that waits, nil when none does.
func sinkCarry(run *domain.Run, inputs []domain.RunInputRequest, held bool) *Need {
	if run == nil || held || run.Status.Terminal() {
		return nil
	}
	for i := range inputs {
		if inputs[i].SessionID == domain.CarrySessionID {
			return &Need{Key: string(inputs[i].For) + "|" + inputKey(&inputs[i]), Body: clip(inputs[i].Title, maxBodyRunes), Answer: inputs[i].ID, Member: inputs[i].For}
		}
	}
	return nil
}
