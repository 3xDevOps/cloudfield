package scheduler

import (
	"context"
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
	if err != nil {
		return fmt.Errorf("scheduler: answer size request %s: %w", request, err)
	}
	if sizeRequestID(op.ID, member) != request {
		return fmt.Errorf("scheduler: answer size request %s: it asked about a size change that has ended: %w", request, store.ErrNotFound)
	}
	if err := s.cfg.Store.SetSizeConsent(ctx, op.ID, member, allow, s.cfg.Now()); err != nil {
		return fmt.Errorf("scheduler: answer size request %s: %w", request, err)
	}
	return s.HideCarryRequest(ctx, run, request)
}
