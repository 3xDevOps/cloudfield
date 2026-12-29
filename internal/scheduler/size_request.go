package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// sizeRequestID names member's request for ask rev of operation op, so an
// answer to an earlier card is not one to the card shown now.
func sizeRequestID(op string, rev int, member domain.MemberID) string {
	return domain.SizeRequestPrefix + op + "-" + strconv.Itoa(rev) + "-" + string(member)
}

// ShowSizeRequest asks member to allow run's size operation op, ask
// rev, with card, the text sizeCard wrote: its first line is the request's
// title and the rest its body. Only to answers it.
func (s *Scheduler) ShowSizeRequest(ctx context.Context, run domain.RunID, op string, rev int, card string, to domain.MemberID, since time.Time) error {
	title, body, _ := strings.Cut(card, "\n")
	return s.showRequest(ctx, run, domain.RunInputRequest{
		ID: sizeRequestID(op, rev, to), SessionID: domain.SizeSessionID, Kind: "permission", Title: title, Body: body, For: to,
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
	if err == nil && sizeRequestID(op.ID, op.AskRev, member) != request {
		err = store.ErrNotFound
	}
	if err == nil {
		// The store takes the answer only while this ask is the operation's
		// latest, whatever happened since the read above.
		err = s.cfg.Store.SetSizeConsent(ctx, op.ID, op.AskRev, member, allow, s.cfg.Now())
	}
	if errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrConflict) {
		if hideErr := s.HideCarryRequest(ctx, run, request); hideErr != nil {
			return fmt.Errorf("scheduler: answer size request %s: %w", request, hideErr)
		}
		return fmt.Errorf("scheduler: answer size request %s: it asked about a size change that is no longer waiting: %w", request, store.ErrNotFound)
	}
	if err != nil {
		return fmt.Errorf("scheduler: answer size request %s: %w", request, err)
	}
	err = s.HideCarryRequest(ctx, run, request)
	s.mu.Lock()
	if e := s.runs[run]; e != nil && e.sizeAsk != nil && e.sizeAsk.op == op.ID {
		select {
		case e.sizeAsk.answered <- struct{}{}:
		default:
		}
	}
	s.mu.Unlock()
	return err
}

// sizeCardGrew reports whether a restart would stop anything the card
// shown did not cover. Several members can have identical connection lines.
func sizeCardGrew(shown, now string) bool {
	had := make(map[string]int)
	for line := range strings.SplitSeq(shown, "\n") {
		key, n := sizeCardLine(line)
		had[key] += n
	}
	for line := range strings.SplitSeq(now, "\n") {
		key, n := sizeCardLine(line)
		if id, exited := strings.CutSuffix(line, ", exited"); exited && strings.HasPrefix(id, "- Terminal ") && had[line] == 0 {
			key = id + ", running"
		}
		if had[key] < n {
			return true
		}
		had[key] -= n
	}
	return false
}

// Only the counts written by sizeStopLines can shrink within a line.
func sizeCardLine(line string) (string, int) {
	label, value, _ := strings.Cut(line, ": ")
	var noun string
	switch label {
	case "- Open cards":
		noun = "card"
	case "- Queued prompts":
		noun = "prompt"
	default:
		return line, 1
	}
	digits, _, _ := strings.Cut(value, " ")
	n, err := strconv.Atoi(digits)
	if err != nil || n < 1 || value != plural(n, noun) {
		return line, 1
	}
	return label + ": " + plural(1, noun), n
}

// askSize shows op's card to each of asked who has not answered it. A card
// that says more than the one last shown is asked afresh: every earlier
// answer is dropped and everyone sees the new card.
func (s *Scheduler) askSize(ctx context.Context, op *store.SizeOp, card string, asked []domain.MemberID) error {
	if op.Card == "" || sizeCardGrew(op.Card, card) {
		now := s.cfg.Now()
		rev, err := s.cfg.Store.AskSizeOp(ctx, op.ID, card, now)
		if err != nil {
			return fmt.Errorf("scheduler: ask about the size change of %s: %w", op.RunID, err)
		}
		op.Card, op.AskedAt, op.AskRev = card, &now, rev
		if err := s.HideSizeRequests(ctx, op.RunID); err != nil {
			return err
		}
	} else if err := s.keepSizeRequests(ctx, op.RunID, asked); err != nil {
		return err
	}
	answers, err := s.cfg.Store.SizeConsents(ctx, op.ID)
	if err != nil {
		return fmt.Errorf("scheduler: ask about the size change of %s: %w", op.RunID, err)
	}
	for _, member := range asked {
		if _, answered := answers[member]; answered {
			continue
		}
		if err := s.ShowSizeRequest(ctx, op.RunID, op.ID, op.AskRev, op.Card, member, *op.AskedAt); err != nil {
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
		return sizeConsentWaiting, nil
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
		return state, s.deferSize(ctx, op, until, now)
	}
	return state, s.HideSizeRequests(ctx, op.RunID)
}

func (s *Scheduler) deferSize(ctx context.Context, op *store.SizeOp, until, now time.Time) error {
	deferred, err := s.cfg.Store.DeferSizeOp(ctx, op.ID, "not allowed for now", until, now)
	if err != nil {
		return fmt.Errorf("scheduler: end the size change of %s: %w", op.RunID, err)
	}
	if deferred.ByAgent {
		s.tellSizeDeferred(ctx, deferred)
	}
	return s.HideSizeRequests(ctx, op.RunID)
}

func sizeDeferredNotice(op *store.SizeOp) string {
	return "Not allowed for now: the restart of this session's sandbox at " + op.ToSize + " did not happen. Nothing changed: it keeps " +
		op.FromSize + ".\nNext: ask again after " + op.DeferredUntil.UTC().Format(time.RFC3339) + ", not before."
}

// tellSizeDeferred mails op's session that its ask was not allowed and
// when it may ask again. A notice that cannot be written stays owed:
// retellSizeDeferrals writes it.
func (s *Scheduler) tellSizeDeferred(ctx context.Context, op *store.SizeOp) {
	err := carrySessions{s}.Message(ctx, op.RunID, sizeDeferredNotice(op), "size:"+op.ID+":deferred")
	if err == nil {
		err = s.cfg.Store.MarkSizeOpTold(ctx, op.ID, s.cfg.Now())
	}
	if err != nil {
		slog.Warn("scheduler: tell a session's agent its size change was not allowed", "run", op.RunID, "error", err)
	}
}

// retellSizeDeferrals writes the notices tellSizeDeferred could not, as
// after a server restart between the deferral and its notice.
func (s *Scheduler) retellSizeDeferrals(ctx context.Context) {
	untold, err := s.cfg.Store.UntoldDeferredSizeOps(ctx)
	if err != nil {
		slog.Warn("scheduler: list untold size deferrals", "error", err)
		return
	}
	for _, op := range untold {
		s.tellSizeDeferred(ctx, op)
	}
}

// HideSizeRequests takes down every request to allow a size change of run:
// its operation ended, or asks afresh.
func (s *Scheduler) HideSizeRequests(ctx context.Context, run domain.RunID) error {
	return s.keepSizeRequests(ctx, run, nil)
}

func (s *Scheduler) keepSizeRequests(ctx context.Context, run domain.RunID, asked []domain.MemberID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := slices.DeleteFunc(s.carry[run], func(c carryInput) bool {
		return c.input.SessionID == domain.SizeSessionID && !slices.Contains(asked, c.input.For)
	})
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
