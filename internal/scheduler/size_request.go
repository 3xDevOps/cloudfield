package scheduler

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/store"
)

func sizeRequestID(op string, member domain.MemberID) string {
	return domain.SizeRequestPrefix + op + "-" + string(member)
}

// ShowSizeRequest asks member to to allow run's size operation op with
// card, the text sizeCard wrote: its first line is the request's title and
// the rest its body. Only to answers it.
func (s *Scheduler) ShowSizeRequest(ctx context.Context, run domain.RunID, op, card string, to domain.MemberID, since time.Time) error {
	title, body, _ := strings.Cut(card, "\n")
	return s.showRequest(ctx, run, domain.RunInputRequest{
		ID: sizeRequestID(op, to), SessionID: domain.SizeSessionID, Kind: "permission", Title: title, Body: body, For: to,
	}, since)
}

// AnswerSizeRequest records member's answer to request, which asks them to
// allow run's open size operation, and takes the request down. Nobody
// answers for another member, whatever their role.
func (s *Scheduler) AnswerSizeRequest(ctx context.Context, run domain.RunID, request string, member domain.MemberID, allow bool) error {
	s.mu.Lock()
	i := slices.IndexFunc(s.carry[run], func(c carryInput) bool {
		return c.input.ID == request && c.input.SessionID == domain.SizeSessionID
	})
	var to domain.MemberID
	if i >= 0 {
		to = s.carry[run][i].input.For
	}
	s.mu.Unlock()
	if i < 0 {
		return fmt.Errorf("scheduler: answer size request %s: it no longer waits: %w", request, store.ErrNotFound)
	}
	if to != member {
		return fmt.Errorf("scheduler: answer size request %s: %w: only the member it asks answers it", request, permissions.ErrDenied)
	}
	op, err := s.cfg.Store.OpenSizeOp(ctx, run)
	if err == nil && (op.State != store.SizeOpPending || sizeRequestID(op.ID, member) != request) {
		err = store.ErrNotFound
	}
	if errors.Is(err, store.ErrNotFound) {
		if hideErr := s.HideCarryRequest(ctx, run, request); hideErr != nil {
			return fmt.Errorf("scheduler: answer size request %s: %w", request, hideErr)
		}
		return fmt.Errorf("scheduler: answer size request %s: it asked about a size change that is no longer waiting: %w", request, store.ErrNotFound)
	}
	if err != nil {
		return fmt.Errorf("scheduler: answer size request %s: %w", request, err)
	}
	if err := s.cfg.Store.SetSizeConsent(ctx, op.ID, member, allow, s.cfg.Now()); err != nil {
		return fmt.Errorf("scheduler: answer size request %s: %w", request, err)
	}
	return s.HideCarryRequest(ctx, run, request)
}

// sizeCardGrew reports whether card now says anything card shown did not:
// a person who allowed shown did not allow that.
func sizeCardGrew(shown, now string) bool {
	had := strings.Split(shown, "\n")
	return slices.ContainsFunc(strings.Split(now, "\n"), func(line string) bool { return !slices.Contains(had, line) })
}

// askSize shows op's card to each of asked who has not answered it. A card
// that says more than the one last shown is asked afresh: every earlier
// answer is dropped and everyone sees the new card.
func (s *Scheduler) askSize(ctx context.Context, op *store.SizeOp, card string, asked []domain.MemberID) error {
	if op.Card == "" || sizeCardGrew(op.Card, card) {
		now := s.cfg.Now()
		if err := s.cfg.Store.AskSizeOp(ctx, op.ID, card, now); err != nil {
			return fmt.Errorf("scheduler: ask about the size change of %s: %w", op.RunID, err)
		}
		op.Card, op.AskedAt = card, &now
		if err := s.HideSizeRequests(ctx, op.RunID); err != nil {
			return err
		}
	}
	answers, err := s.cfg.Store.SizeConsents(ctx, op.ID)
	if err != nil {
		return fmt.Errorf("scheduler: ask about the size change of %s: %w", op.RunID, err)
	}
	for _, member := range asked {
		if _, answered := answers[member]; answered {
			continue
		}
		if err := s.ShowSizeRequest(ctx, op.RunID, op.ID, op.Card, member, *op.AskedAt); err != nil {
			return err
		}
	}
	return nil
}

// settleSizeAsk asks op's card of asked and judges their answers. Ready,
// the restart may happen. A "not now", or sizeAskDefers with an answer
// missing, ends op as dropped and takes its requests down: whoever asked
// may ask again later.
func (s *Scheduler) settleSizeAsk(ctx context.Context, op *store.SizeOp, card string, asked []domain.MemberID) (sizeConsentState, error) {
	if len(asked) == 0 {
		return sizeConsentReady, nil
	}
	if err := s.askSize(ctx, op, card, asked); err != nil {
		return sizeConsentWaiting, err
	}
	answers, err := s.cfg.Store.SizeConsents(ctx, op.ID)
	if err != nil {
		return sizeConsentWaiting, fmt.Errorf("scheduler: answers about the size change of %s: %w", op.RunID, err)
	}
	now := s.cfg.Now()
	state, until, _ := sizeConsent(now, *op.AskedAt, asked, answers)
	if state == sizeConsentWaiting {
		return state, nil
	}
	if state == sizeConsentDeferred {
		detail := "not allowed for now; ask again after " + until.UTC().Format("15:04 UTC")
		if _, err := s.cfg.Store.AdvanceSizeOp(ctx, op.ID, store.SizeOpPending, store.SizeOpDropped, detail, now); err != nil {
			return state, fmt.Errorf("scheduler: end the size change of %s: %w", op.RunID, err)
		}
	}
	return state, s.HideSizeRequests(ctx, op.RunID)
}

// HideSizeRequests takes down every request to allow a size change of run:
// its operation ended, or asks afresh.
func (s *Scheduler) HideSizeRequests(ctx context.Context, run domain.RunID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := slices.DeleteFunc(slices.Clone(s.carry[run]), func(c carryInput) bool { return c.input.SessionID == domain.SizeSessionID })
	if len(kept) == len(s.carry[run]) {
		return nil
	}
	if len(kept) == 0 {
		delete(s.carry, run)
	} else {
		s.carry[run] = kept
	}
	return s.carryChangedLocked(ctx, run)
}
