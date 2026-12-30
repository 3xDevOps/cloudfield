package scheduler

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
)

// carryInput is one request a carried session raised to a person, shown
// with the run's pending inputs until the carry service hides it. It
// outlives the run's sandboxes: a carried session goes on working while it
// waits.
type carryInput struct {
	input  domain.RunInputRequest
	opened time.Time
}

// SetCarryLoginWorked sets what closes a member's GitHub login requests
// once they connect GitHub: the carry service's LoginWorked.
func (s *Scheduler) SetCarryLoginWorked(f func(context.Context, domain.MemberID) error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.carryLogin = f
}

func (s *Scheduler) carryLoginWorked(member domain.MemberID) {
	s.mu.Lock()
	f := s.carryLogin
	s.mu.Unlock()
	if f == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := f(ctx, member); err != nil {
		slog.Warn("scheduler: tell carried sessions GitHub is connected again", "member", member, "error", err)
	}
}

// CarrySessions is how the carry service reaches sessions through s.
func (s *Scheduler) CarrySessions() carry.Sessions { return carrySessions{s} }

type carrySessions struct{ s *Scheduler }

func (c carrySessions) Run(ctx context.Context, run domain.RunID) (*domain.Run, error) {
	return c.s.cfg.Store.GetRun(ctx, run)
}

func (c carrySessions) Name(ctx context.Context, member domain.MemberID) (string, error) {
	m, err := c.s.cfg.Store.GetMember(ctx, member)
	if err != nil {
		return "", err
	}
	return m.DisplayName, nil
}

func (c carrySessions) ShowRequest(ctx context.Context, run domain.RunID, id, title string, to domain.MemberID, since time.Time) error {
	return c.s.ShowCarryRequest(ctx, run, id, title, to, since)
}

func (c carrySessions) HideRequest(ctx context.Context, run domain.RunID, id string) error {
	return c.s.HideCarryRequest(ctx, run, id)
}

func (c carrySessions) Message(ctx context.Context, run domain.RunID, text, key string) error {
	coord, err := c.s.RequireCoordination()
	if err != nil {
		return fmt.Errorf("scheduler: message session %s: %w", run, err)
	}
	inbox, ok := coord.(interface {
		NotifyRun(ctx context.Context, from, to, source domain.RunID, body, correlation, key string) (bool, error)
	})
	if !ok {
		return fmt.Errorf("scheduler: message session %s: coordination cannot deliver a notice", run)
	}
	if _, err := inbox.NotifyRun(ctx, run, run, "", text, "", key); err != nil {
		return fmt.Errorf("scheduler: message session %s: %w", run, err)
	}
	return nil
}

func (c carrySessions) Note(ctx context.Context, run domain.RunID, by domain.MemberID, text string, agentNamed bool) error {
	r, err := c.s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return fmt.Errorf("scheduler: note on session %s: %w", run, err)
	}
	c.s.publish(ctx, events.Event{WorkspaceID: r.WorkspaceID, RunID: run, ActorID: by,
		Payload: events.TimelinePayload{Kind: events.TimelineNote, Message: text, AgentNamed: agentNamed}})
	return nil
}

// ShowCarryRequest adds request id, waiting since since, to run's pending
// inputs for member to, who may allow it, and publishes them. Showing one
// already shown to to changes nothing; showing it to another member moves
// it to them.
func (s *Scheduler) ShowCarryRequest(ctx context.Context, run domain.RunID, id, title string, to domain.MemberID, since time.Time) error {
	return s.showRequest(ctx, run, domain.RunInputRequest{ID: id, SessionID: domain.CarrySessionID, Kind: "permission", Title: title, For: to}, since)
}

func (s *Scheduler) showRequest(ctx context.Context, run domain.RunID, input domain.RunInputRequest, since time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := slices.IndexFunc(s.carry[run], func(c carryInput) bool { return c.input.ID == input.ID }); i >= 0 {
		if s.carry[run][i].input.For == input.For {
			return nil
		}
		s.carry[run][i].input.For = input.For
		return s.carryChangedLocked(ctx, run)
	}
	if s.carry == nil {
		s.carry = map[domain.RunID][]carryInput{}
	}
	s.carry[run] = append(s.carry[run], carryInput{input: input, opened: since.UTC()})
	return s.carryChangedLocked(ctx, run)
}

// HideCarryRequest removes request id from run's pending inputs.
func (s *Scheduler) HideCarryRequest(ctx context.Context, run domain.RunID, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.carry[run], func(c carryInput) bool { return c.input.ID == id })
	if i < 0 {
		return nil
	}
	s.carry[run] = slices.Delete(s.carry[run], i, i+1)
	if len(s.carry[run]) == 0 {
		delete(s.carry, run)
	}
	return s.carryChangedLocked(ctx, run)
}

// carryChangedLocked publishes run's pending inputs after its carry
// requests changed. A run with no live entry publishes nothing: it shows
// them when it next publishes. The caller holds s.mu.
func (s *Scheduler) carryChangedLocked(ctx context.Context, run domain.RunID) error {
	entry := s.runs[run]
	if entry == nil || entry.status.Terminal() {
		return nil
	}
	entry.inputPublishPending = true
	return s.publishPendingInputLocked(ctx, entry)
}

// inputsLocked is entry's sudo and agent requests, then its carry
// requests. The caller holds s.mu.
func (s *Scheduler) inputsLocked(entry *supervised) []domain.RunInputRequest {
	out := entry.inputs()
	for _, c := range s.carry[entry.runID] {
		out = append(out, c.input)
	}
	return out
}
