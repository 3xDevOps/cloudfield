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
	"github.com/3xDevOps/cloudfield/internal/contain"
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
		s.wg.Go(func() {
			contain.Run("push a carried session's request", string(run), func() { s.watchCarry(ctx, run, id, signal) }, func(error) {
				for !s.unwatchCarry(run, id, signal) {
					<-signal
				}
			})
		})
	}
	for _, signal := range watching {
		select {
		case signal <- struct{}{}:
		default:
		}
	}
}

// PrefsChanged has the watcher of every carry request read it again, so a
// push waiting out quiet hours that a member just changed is due by the
// hours they saved.
func (s *Service) PrefsChanged() {
	if s.carry.count.Load() == 0 {
		return
	}
	s.carry.mu.Lock()
	defer s.carry.mu.Unlock()
	for _, watching := range s.carry.watched {
		for _, signal := range watching {
			select {
			case signal <- struct{}{}:
			default:
			}
		}
	}
}

func isCarry(in domain.RunInputRequest) bool { return in.SessionID == domain.CarrySessionID }

// startAskSettle is how long after a session's status became a refused
// start it can only make carried that status waits for the request to
// start it, before it is pushed itself.
const startAskSettle = time.Minute

// startRepush is how long after a device first took a request to start a
// session it is pushed once more while it still waits.
const startRepush = 30 * time.Minute

// carryPushed is what the watcher of a carry request pushed: to whom, with
// which title, and, for a request to start a session, how often a device
// took it and when one first did.
type carryPushed struct {
	to    domain.MemberID
	title string
	sent  int
	first time.Time
}

// watchCarry pushes carry request id of run to the member it waits on once
// they are away from the dashboard and outside quiet hours, and clears it
// from their devices once it no longer waits.
func (s *Service) watchCarry(ctx context.Context, run domain.RunID, id string, signal chan struct{}) {
	var pushed carryPushed
	for {
		r, in, err := s.readCarry(ctx, run, id)
		var wake <-chan time.Time
		switch {
		case err != nil:
			slog.Warn("push: read a carry request; trying again later", "run", run, "request", id, "in", retry, "error", err)
			wake = time.After(retry)
		case in == nil:
			if pushed.to != "" {
				if results, clearErr := s.Deliver(ctx, pushed.to, Message{Title: RunTitle(r), Run: run, Topic: id, Clear: true}); failed(results, clearErr) {
					slog.Warn("push: a device was not told a carry request ended; trying again later", "run", run, "request", id, "in", retry, "error", errors.Join(clearErr, deviceErrors(results)))
					wake = time.After(retry)
					break
				}
				pushed.to = ""
			}
			if s.unwatchCarry(run, id, signal) {
				return
			}
		default:
			wake = s.pushCarry(ctx, r, in, &pushed)
		}
		select {
		case <-ctx.Done():
			return
		case <-signal:
		case <-wake:
		}
	}
}

// pushCarry pushes waiting carry request in of run r once it is due, and
// returns when to look again, nil for at the next signal. A request is
// pushed when it is first seen, when its title changes and when it waits
// on another member than the one it was pushed to; a request to
// start a session once more startRepush after a device first took it, and
// to a member it moved to as if first seen. A push of a request to start a
// session counts only once a device took it, and is tried again after
// retry until one does; its pushes are stored, counted for the member it
// waits on, whose move by a member merge sets them to none, so a restart
// pushes it no more often.
func (s *Service) pushCarry(ctx context.Context, r *domain.Run, in *domain.RunInputRequest, pushed *carryPushed) <-chan time.Time {
	start, err := s.startRequest(ctx, in.ID)
	if err != nil {
		slog.Warn("push: read a carry request; trying again later", "run", r.ID, "request", in.ID, "in", retry, "error", err)
		return time.After(retry)
	}
	if pushed.to != "" && pushed.to != in.For {
		*pushed = carryPushed{}
	} else if start != nil && pushed.sent < start.Pushes {
		pushed.to, pushed.title, pushed.sent, pushed.first = in.For, in.Title, start.Pushes, start.FirstPushedAt
	}
	again := start != nil && pushed.sent == 1 && pushed.to != "" && in.Title == pushed.title
	if pushed.to != "" && in.Title == pushed.title && !again {
		return nil
	}
	at, err := s.carryDue(ctx, in.For)
	if err != nil {
		slog.Warn("push: read notification settings for a carry request; trying again later", "member", in.For, "error", err)
		return time.After(retry)
	}
	if again && pushed.first.Add(startRepush).After(at) {
		at = pushed.first.Add(startRepush)
	}
	if wait := at.Sub(s.now()); wait > 0 {
		return time.After(wait)
	}
	var answer *Answer
	if start != nil {
		allow, deny := carry.Answers(carry.RequestStart)
		answer = &Answer{Run: string(r.ID), Request: in.ID, Allow: allow, Deny: deny}
	}
	waits := func(ctx context.Context) bool {
		_, still, readErr := s.readCarry(ctx, r.ID, in.ID)
		return readErr == nil && still != nil
	}
	results, err := s.Deliver(ctx, in.For, Message{Title: RunTitle(r), Body: in.Title, URL: RequestLink(in.ID), Run: r.ID, Topic: in.ID, Urgent: true, Answer: answer, Still: waits})
	if err != nil {
		slog.Warn("push: list subscriptions for a carry request; trying again later", "member", in.For, "error", err)
		return time.After(retry)
	}
	if failed(results, nil) {
		slog.Warn("push: a carry request was not delivered", "member", in.For, "error", deviceErrors(results))
	}
	if start == nil {
		pushed.to, pushed.title = in.For, in.Title
		return nil
	}
	if !slices.ContainsFunc(results, func(d DeviceResult) bool { return d.Status == DeviceDelivered }) {
		slog.Warn("push: no device took a start request; trying again later", "run", r.ID, "request", in.ID, "in", retry)
		return time.After(retry)
	}
	pushed.to, pushed.title = in.For, in.Title
	pushed.sent++
	if pushed.sent == 1 {
		pushed.first = s.now()
	}
	// A device took it: the count is kept though the service is closing.
	if err = s.store.SetCarryRequestPushes(context.WithoutCancel(ctx), in.ID, pushed.sent, pushed.first); err != nil {
		slog.Warn("push: record that a carry request was pushed", "run", r.ID, "request", in.ID, "error", err)
	}
	if pushed.sent > 1 {
		return nil
	}
	return time.After(pushed.first.Add(startRepush).Sub(s.now()))
}

// startRequest is carry request id when it asks to start a session; nil
// for every other kind.
func (s *Service) startRequest(ctx context.Context, id string) (*store.CarryRequest, error) {
	r, err := s.store.GetCarryRequest(ctx, id)
	if errors.Is(err, store.ErrNotFound) || err == nil && carry.RequestKind(r.Kind) != carry.RequestStart {
		return nil, nil
	}
	return r, err
}

// startWaits reports whether a request to start run that waits on run's
// member is among inputs.
func (s *Service) startWaits(ctx context.Context, run *domain.Run, inputs []domain.RunInputRequest) (bool, error) {
	for _, in := range inputs {
		if !isCarry(in) || in.For != run.MemberID {
			continue
		}
		start, err := s.startRequest(ctx, in.ID)
		if err != nil || start != nil {
			return start != nil, err
		}
	}
	return false, nil
}

// keptStopped reports whether the owner of run answered the request to
// start its held start by keeping it stopped: run's newest start request
// was denied and belongs to its current hold (carry.ForHold).
func (s *Service) keptStopped(ctx context.Context, run *domain.Run) (bool, error) {
	r, err := s.store.NewestCarryStart(ctx, run.ID, time.Time{})
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return r.State == string(carry.RequestDenied) && carry.ForHold(r, *run), nil
}

// readCarry is run and its carry request id while it waits on a member who
// still reaches run and its stored row waits; nil when it no longer does.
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
		stored, getErr := s.store.GetCarryRequest(ctx, id)
		if getErr == nil && carry.RequestState(stored.State) != carry.RequestWaiting {
			return r, nil, nil
		}
		if getErr != nil && !errors.Is(getErr, store.ErrNotFound) {
			return nil, nil, getErr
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
func (s *Service) sinkClear(ctx context.Context, run *domain.Run, id domain.RunID, inputs []domain.RunInputRequest, held bool, stays string) error {
	if c := sinkCarry(run, inputs, held); c != nil {
		return s.sink.Need(ctx, run, *c)
	}
	return s.sink.Clear(ctx, id, stays)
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
