package push

import (
	"context"
	"log/slog"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// Holds is whether a need's push waits while the member's Assistant may
// answer it.
type Holds interface {
	// Hold decides once per member and need whether its push waits; the zero time means push
	// now. Any error means push now.
	Hold(ctx context.Context, member domain.MemberID, run *domain.Run, need HeldNeed) (time.Time, error)
	Pushed(ctx context.Context, member domain.MemberID, needKey string, at time.Time) error
	Owed(ctx context.Context, member domain.MemberID, needKey string) (bool, error)
	// OwedRuns lists the sessions of needs released and not yet pushed.
	OwedRuns(ctx context.Context) ([]domain.RunID, error)
}

// HeldNeed is a need Holds decides on.
type HeldNeed struct {
	Key      string // domain need key
	Question string // question id, "" for a request
	Request  *domain.RunInputRequest
	Since    time.Time
}

// Recheck has run read again by its watcher, or by a new one once the
// service started.
func (s *Service) Recheck(run domain.RunID) {
	s.mu.Lock()
	ctx, closed := s.loop, s.closed
	s.mu.Unlock()
	if ctx != nil && !closed {
		s.changed(ctx, run)
	}
}

// recheckOwed has every session owed a held push read again, once the
// scheduler recovered the runs a restart found.
func (s *Service) recheckOwed(ctx context.Context) {
	if s.recovered != nil {
		select {
		case <-ctx.Done():
			return
		case <-s.recovered:
		}
	}
	runs, err := s.holds.OwedRuns(ctx)
	if err != nil {
		slog.Warn("push: list the sessions owed a held push; each is pushed at its next change", "error", err)
		return
	}
	for _, run := range runs {
		s.changed(ctx, run)
	}
}

// heldNeed is n as Holds decides on it; false for a need that is neither
// a question nor a request.
func heldNeed(run domain.RunID, n *need) (HeldNeed, bool) {
	switch {
	case n.question != "":
		return HeldNeed{Key: domain.QuestionNeed(n.question), Question: n.question, Since: n.since}, true
	case n.request != nil:
		return HeldNeed{Key: domain.InputNeed(run, n.request.ID), Request: n.request, Since: n.since}, true
	}
	return HeldNeed{}, false
}

// holdFor is how long n's push still waits on its hold. A need whose push
// goes now is recorded in now, and not decided again by this watcher.
func (s *Service) holdFor(ctx context.Context, run *domain.Run, n *need, now map[string]bool) time.Duration {
	held, ok := heldNeed(run.ID, n)
	if s.holds == nil || !ok || now[n.key] {
		return 0
	}
	until, err := s.holds.Hold(ctx, n.member, run, held)
	if err != nil {
		slog.Warn("push: read the hold of a need; pushing at once", "run", run.ID, "need", held.Key, "error", err)
	}
	wait := until.Sub(s.now())
	if err != nil || wait <= 0 {
		now[n.key] = true
		return 0
	}
	return wait
}

// owed reports whether n's hold was released and its push not yet sent;
// one that cannot be read is owed.
func (s *Service) owed(ctx context.Context, run *domain.Run, n *need) bool {
	held, ok := heldNeed(run.ID, n)
	if s.holds == nil || !ok {
		return false
	}
	owed, err := s.holds.Owed(ctx, n.member, held.Key)
	if err != nil {
		slog.Warn("push: read whether a held need is owed; pushing it", "run", run.ID, "need", held.Key, "error", err)
		return true
	}
	return owed
}

// pushed records that n was announced.
func (s *Service) pushed(ctx context.Context, run *domain.Run, n *need) {
	held, ok := heldNeed(run.ID, n)
	if s.holds == nil || !ok {
		return
	}
	if err := s.holds.Pushed(ctx, n.member, held.Key, s.now()); err != nil {
		slog.Warn("push: record that a held need was pushed", "run", run.ID, "need", held.Key, "error", err)
	}
}
