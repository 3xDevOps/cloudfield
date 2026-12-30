package collab

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

const agentDeliveryTimeout = 10 * time.Second

func (s *Service) deliverResult(ctx context.Context, msg *store.RoomMessage, actor *domain.Member, run *domain.Run, force bool, approver domain.MemberID, claimAdmission func(func() error) error, steer bool) (Result, error) {
	if msg.Via == domain.ViaAgentMail {
		return s.deliverWake(ctx, msg, approver, claimAdmission)
	}
	left, wakeErr := s.wakeHeld(ctx, msg, approver)
	if left {
		return s.stored(ctx, msg.ID)
	}
	admission := claimAdmission
	if admission == nil {
		admission = s.deliveryAdmission(run.ID)
	}
	var (
		claimed bool
		receipt Receipt
		outcome string
		failure *store.RoomMessageFailure
	)
	// The claim and the delivery share one admission, so protecting the
	// session finds the message still queued, or recorded as it left.
	if err := admission(func() error {
		var err error
		claimed, err = s.cfg.Store.ClaimRoomMessage(ctx, msg.ID, s.now(), force, string(approver))
		if err != nil || !claimed {
			return err
		}
		if wakeErr != nil {
			receipt, failure = ReceiptNotSent, wakeFailure(msg.ID, wakeErr)
			return nil
		}
		// Do not publish the uncertain claim before attempting PTY delivery.
		// A publication outage must never turn an otherwise unattempted
		// steer into a durable "uncertain" result.
		receipt, outcome, failure = s.deliver(ctx, msg, actor, run, func(fn func() error) error { return fn() }, steer)
		return nil
	}); err != nil {
		return Result{}, err
	}
	if !claimed {
		stored, err := s.cfg.Store.GetRoomMessage(ctx, msg.ID)
		if err != nil {
			return Result{}, err
		}
		return Result{Message: stored, Receipt: receiptForState(stored.State)}, nil
	}
	// The terminal may already hold the message, so recording it must not
	// depend on the caller staying connected.
	settleCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), agentDeliveryTimeout)
	defer cancel()
	return s.settleResult(settleCtx, msg, receipt, outcome, failure)
}

func (s *Service) settleResult(ctx context.Context, msg *store.RoomMessage, receipt Receipt, outcome string, failure *store.RoomMessageFailure) (Result, error) {
	if err := s.settleRoomMessage(ctx, msg, receipt, outcome == acphost.OutcomeQueued, failure); err != nil {
		if errors.Is(err, store.ErrConflict) {
			stored, getErr := s.cfg.Store.GetRoomMessage(ctx, msg.ID)
			if getErr != nil {
				return Result{}, getErr
			}
			return Result{Message: stored, Receipt: receiptForState(stored.State)}, nil
		}
		return Result{}, err
	}
	stored, err := s.cfg.Store.GetRoomMessage(ctx, msg.ID)
	if err != nil {
		return Result{}, err
	}
	if stored.State == store.RoomMessageCancelled {
		// The session was protected once the delivery's admission ended.
		return Result{Message: stored}, nil
	}
	return Result{Message: stored, Receipt: receipt, Outcome: outcome}, nil
}

// deliveryAdmission holds the same run admission lock used by controller
// takeover and fencing.
func (s *Service) deliveryAdmission(run domain.RunID) func(func() error) error {
	if s.cfg.Control == nil {
		return func(fn func() error) error { return fn() }
	}
	return func(fn func() error) error { return s.cfg.Control.Admit(string(run), fn) }
}

// deliver rechecks mutable membership and workspace policy inside admit. The
// callback must not call back into Control.
func (s *Service) deliver(ctx context.Context, msg *store.RoomMessage, actor *domain.Member, run *domain.Run, admit func(func() error) error, steer bool) (Receipt, string, *store.RoomMessageFailure) {
	var attempted bool
	var revoked *store.RoomMessageFailure
	var outcome string
	accept := func() error {
		freshRun, freshActor, ws, err := s.scope(ctx, msg.WorkspaceID, msg.RunID, msg.ActorID)
		if err != nil {
			if errors.Is(err, ErrNotMember) || errors.Is(err, store.ErrNotFound) {
				revoked = &store.RoomMessageFailure{Code: "access_revoked", Message: err.Error()}
				return nil
			}
			return err
		}
		if denied := store.SteerFailure(permissions.ActorOf(freshActor), permissions.RunTarget(freshRun, ws.SteerOthers)); denied != nil {
			revoked = denied
			return nil
		}
		// The initial values are retained only for low-level test injectors;
		// production canonical injection receives the freshly authorized actor.
		actor, run = freshActor, freshRun
		// The agent takes a message only while it waits, so it is recorded
		// waiting before any holder of the session has it. One held before a
		// restart keeps why while it is held again.
		waits, err := s.cfg.Store.MarkRoomMessageWaiting(ctx, msg.ID, s.now(), msg.Cause)
		if err != nil {
			return err
		}
		if !waits {
			revoked = &store.RoomMessageFailure{Code: "prompt_not_sent", Message: "the message no longer waits to be sent"}
			return nil
		}
		attempted = true
		outcome, err = s.inject(ctx, msg, actor, run, steer)
		if err == nil && outcome == acphost.OutcomeQueued {
			// Inside the admission, so protecting the session finds the
			// message waiting and cancels it.
			err = s.recordQueued(ctx, msg)
		}
		return err
	}
	err := admit(accept)
	if revoked != nil {
		return ReceiptNotSent, "", revoked
	}
	if err != nil {
		if !attempted && errors.Is(err, control.ErrStale) {
			return ReceiptNotSent, "", &store.RoomMessageFailure{Code: "control_changed", Message: "control of the session changed before delivery: " + err.Error()}
		}
		if !attempted {
			// The message is claimed and nothing reached the agent.
			return ReceiptNotSent, "", &store.RoomMessageFailure{Code: "prompt_not_sent", Message: "the server did not get to deliver it: " + err.Error()}
		}
		if errors.Is(err, domain.ErrPromptRefused) {
			return ReceiptNotSent, "", &store.RoomMessageFailure{Code: "agent_refused", Message: err.Error()}
		}
		if ClassifyReceipt(err) != ReceiptNotSent {
			return ReceiptUncertain, "", nil
		}
		return ReceiptNotSent, "", handoffFailure(msg.ID, err)
	}
	return ReceiptSent, outcome, nil
}

// notHandedOver is what a person reads of a message the server did not hand
// to the agent.
const notHandedOver = "the server did not hand the message to the agent"

// handoffFailure is the failure of message id, which the server could not
// hand to the agent. A failed take is logged with its cause, which names
// the server's own state, and recorded without it.
func handoffFailure(id string, err error) *store.RoomMessageFailure {
	if errors.Is(err, store.ErrProtected) {
		protected := store.ProtectedFailure
		return &protected
	}
	var refused *store.SteerRefusedError
	if errors.As(err, &refused) {
		failure := refused.Failure
		return &failure
	}
	if errors.Is(err, acphost.ErrNotTaken) {
		slog.Warn("collab: hand a message to the agent", "message", id, "error", err)
		return &store.RoomMessageFailure{Code: "prompt_not_sent", Message: notHandedOver}
	}
	code := "session_unavailable"
	switch {
	case errors.Is(err, acphost.ErrUnsupportedImage):
		code = "unsupported_image"
	case errors.Is(err, domain.ErrPromptNotSent):
		code = "prompt_not_sent"
	}
	message := err.Error()
	// Every workspace viewer reads the failure; an attached file's error
	// names its host path.
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		message = strings.ReplaceAll(message, pathErr.Path, path.Base(pathErr.Path))
	}
	return &store.RoomMessageFailure{Code: code, Message: message}
}

func (s *Service) inject(ctx context.Context, msg *store.RoomMessage, actor *domain.Member, run *domain.Run, steer bool) (string, error) {
	prompt := domain.AgentPrompt{Text: msg.Body, Attachments: msg.Attachments, MessageID: msg.ID, Via: msg.Via}
	if s.cfg.Inject == nil {
		return "", ErrNoInjector
	}
	return s.cfg.Inject(ctx, run.ID, actor.ID, prompt, steer, func(deliveryErr error) {
		if err := s.agentDelivered(context.WithoutCancel(ctx), msg.ID, deliveryErr); err != nil {
			slog.Warn("collab: record the agent's delivery of a queued message", "message", msg.ID, "error", err)
		}
	})
}

func (s *Service) agentDelivered(ctx context.Context, id string, deliveryErr error) error {
	ctx, cancel := context.WithTimeout(ctx, agentDeliveryTimeout)
	defer cancel()
	var failure *store.RoomMessageFailure
	var notSent notSentError
	switch {
	case errors.As(deliveryErr, &notSent):
		failure = notSent.failure
	case errors.Is(deliveryErr, acphost.ErrClosed):
		failure = &store.RoomMessageFailure{Code: "agent_disconnected", Message: deliveryErr.Error()}
	// A message held while the agent started, which the server then could
	// not hand over.
	case deliveryErr != nil && ClassifyReceipt(deliveryErr) == ReceiptNotSent:
		failure = handoffFailure(id, deliveryErr)
	case deliveryErr != nil:
		failure = &store.RoomMessageFailure{Code: "agent_refused", Message: deliveryErr.Error()}
	}
	var changed, settled bool
	var err error
	if errors.Is(deliveryErr, acphost.ErrPromptUnaccepted) {
		if changed, err = s.cfg.Store.MarkRoomMessageAgentUncertain(ctx, id, failure); err == nil && !changed {
			// Deliver now may have stored the same doubt first. A row
			// uncertain without a failure is a send still being recorded.
			var stored *store.RoomMessage
			if stored, err = s.cfg.Store.GetRoomMessage(ctx, id); err == nil {
				settled = stored.State == store.RoomMessageUncertain && stored.Failure != nil
			}
		}
	}
	// A row the room has not recorded as queued yet would be overwritten by
	// that record, so it settles as before.
	if err == nil && !changed && !settled {
		changed, err = s.cfg.Store.SettleRoomMessageAgentDelivery(ctx, id, failure)
	}
	if err == nil && changed {
		var stored *store.RoomMessage
		if stored, err = s.cfg.Store.GetRoomMessage(ctx, id); err == nil {
			err = s.publishMessage(ctx, stored)
		}
	}
	if err != nil {
		return fmt.Errorf("collab: record the agent's delivery of message %s: %w", id, err)
	}
	return nil
}

// notSentError is a redelivery the server did not send, saved with its
// failure rather than as the agent's.
type notSentError struct{ failure *store.RoomMessageFailure }

func (e notSentError) Error() string { return e.failure.Message }

// unconfirm records each message an earlier server process took for its
// agent, but did not record written to it, as uncertain: its sender reads
// that the agent may not have it.
func (s *Service) unconfirm(ctx context.Context) error {
	ids, err := s.cfg.Store.UnconfirmRoomMessages(ctx, s.bootAt, &store.RoomMessageFailure{Code: "write_uncertain", Message: "the server stopped while handing the message to the agent, which may not have it", Retryable: true})
	if err != nil {
		return fmt.Errorf("collab: settle messages taken before the restart: %w", err)
	}
	return s.publishIDs(ctx, ids)
}

func (s *Service) dropAgentQueued(ctx context.Context) error {
	ids, err := s.cfg.Store.DropAgentQueuedRoomMessages(ctx, &store.RoomMessageFailure{Code: "agent_disconnected", Message: acphost.ErrClosed.Error()})
	if err != nil {
		return fmt.Errorf("collab: settle messages queued before the restart: %w", err)
	}
	return s.publishIDs(ctx, ids)
}

func (s *Service) publishIDs(ctx context.Context, ids []string) error {
	for _, id := range ids {
		msg, err := s.cfg.Store.GetRoomMessage(ctx, id)
		if err != nil {
			return fmt.Errorf("collab: read settled message %s: %w", id, err)
		}
		if err := s.publishMessage(ctx, msg); err != nil {
			return fmt.Errorf("collab: publish settled message %s: %w", id, err)
		}
	}
	return nil
}

func (s *Service) beginReplay(queued []*store.RoomMessage, settled map[string]bool) map[domain.RunID]string {
	last := make(map[domain.RunID]string)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.replaying == nil {
		s.replaying = make(map[domain.RunID]chan struct{})
	}
	for _, msg := range queued {
		if msg.Cause == "" || settled[msg.ID] {
			continue
		}
		last[msg.RunID] = msg.ID
		if s.replaying[msg.RunID] == nil {
			s.replaying[msg.RunID] = make(chan struct{})
		}
	}
	for id, ch := range s.replaying {
		if last[id] == "" {
			close(ch)
			delete(s.replaying, id)
		}
	}
	return last
}

// settleAgentQueued settles the steers an earlier server process left queued
// behind an agent turn: delivered when the agent's keeper reported they
// reached the agent, sent again when the session was adopted and they did
// not, and not sent when the session was restored. One the session itself
// held, which has a cause, never reached an agent: it is sent again, and a
// session that still cannot take it holds it again. It leaves those of a
// paused run queued. A sleeping run is woken first for one that is to be sent
// again, and a later call sends it. settled holds the steers earlier calls
// settled, which a redelivery can leave queued; unsaved holds those whose
// settlement failed to save, with the delivery error to save again, so none
// is sent twice. It reports whether a later call has any left to settle.
func (s *Service) settleAgentQueued(ctx context.Context, settled map[string]bool, unsaved map[string]error) (bool, error) {
	var errs []error
	for id, deliveryErr := range unsaved {
		if err := s.agentDelivered(ctx, id, deliveryErr); err != nil {
			errs = append(errs, err)
			continue
		}
		delete(unsaved, id)
	}
	queued, err := s.cfg.Store.ListAgentQueuedRoomMessages(ctx, s.bootAt)
	if err != nil {
		return true, errors.Join(append(errs, fmt.Errorf("collab: list messages queued before the restart: %w", err))...)
	}
	// A run's later messages wait behind one left undecided, to keep their
	// order.
	undecided := map[domain.RunID]bool{}
	last := s.beginReplay(queued, settled)
	var finishedRun domain.RunID
	release := func() {
		if finishedRun != "" {
			s.mu.Lock()
			close(s.replaying[finishedRun])
			delete(s.replaying, finishedRun)
			s.mu.Unlock()
			finishedRun = ""
		}
	}
	defer release()
	for _, msg := range queued {
		release()
		if settled[msg.ID] {
			continue
		}
		if last[msg.RunID] == msg.ID {
			// Release at the next iteration, after this delivery, including
			// a paused session that needs a new prompt to wake.
			finishedRun = msg.RunID
		}
		delivered, state := s.cfg.Reattached(msg.RunID)
		var sends bool
		switch state {
		case Adopted:
			sends = !slices.Contains(delivered, msg.ID)
		case Restored:
			sends = msg.Cause != ""
		case Undecided:
			// Its wake decides a sleeping run, and nothing else wakes the
			// run for a message that waited for one.
			sends = msg.Cause == store.CauseSandbox
		}
		if sends && s.wakeAsleep(ctx, msg) || state == Undecided || undecided[msg.RunID] {
			undecided[msg.RunID] = true
			continue
		}
		settled[msg.ID] = true
		var deliveryErr error
		switch {
		case state == Restored && !sends:
			deliveryErr = acphost.ErrClosed
		case sends:
			var settle bool
			if settle, deliveryErr = s.redeliver(ctx, msg); !settle {
				continue
			}
		}
		if err := s.agentDelivered(ctx, msg.ID, deliveryErr); err != nil {
			unsaved[msg.ID] = deliveryErr
			errs = append(errs, err)
		}
	}
	return len(undecided) > 0 || len(unsaved) > 0, errors.Join(errs...)
}

// redeliver sends a steer that never reached the agent to its adopted
// session again, as the next prompt. It reports whether the steer is
// settled now, and with what delivery error; a steer queued behind the
// agent's turn settles when the agent takes it.
func (s *Service) redeliver(ctx context.Context, msg *store.RoomMessage) (bool, error) {
	run, err := s.cfg.Runs.GetRun(ctx, msg.RunID)
	var actor *domain.Member
	if err == nil {
		actor, err = s.cfg.Runs.GetMember(ctx, msg.ActorID)
	}
	var receipt Receipt
	var outcome string
	var failure *store.RoomMessageFailure
	if err == nil {
		receipt, outcome, failure = s.deliver(withRedelivery(ctx), msg, actor, run, s.deliveryAdmission(run.ID), false)
	}
	switch {
	case err != nil:
		return true, fmt.Errorf("collab: send again after the restart: %w", err)
	case failure != nil:
		return true, notSentError{failure}
	case receipt == ReceiptUncertain:
		return true, acphost.ErrPromptUnaccepted
	case receipt != ReceiptSent:
		return true, acphost.ErrClosed
	case outcome != acphost.OutcomeQueued:
		return true, nil
	}
	return false, nil
}

type redelivery struct{}

func withRedelivery(ctx context.Context) context.Context {
	return context.WithValue(ctx, redelivery{}, true)
}

// Redelivered reports the context of a message sent again after a restart:
// the session recorded who sent it the first time.
func Redelivered(ctx context.Context) bool { return ctx.Value(redelivery{}) != nil }

// recordQueued records msg, which the session holds for its agent, as sent
// and waiting for the agent, with why the session holds it, in one write.
// One sent again after a restart was sent already; one the session settled
// first keeps what it settled. When the write fails the session lets go of
// msg, which then never reached the agent.
func (s *Service) recordQueued(ctx context.Context, msg *store.RoomMessage) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), agentDeliveryTimeout)
	defer cancel()
	var cause string
	if s.cfg.Awaiting != nil {
		s.heldMu.Lock()
		defer s.heldMu.Unlock()
		cause = s.cfg.Awaiting(msg.RunID, msg.ID)
	}
	_, err := s.cfg.Store.MarkRoomMessageWaiting(ctx, msg.ID, s.now(), cause)
	if err != nil && s.cfg.LetGo != nil && s.cfg.LetGo(msg.RunID, []string{msg.ID}) {
		return fmt.Errorf("%w: %w", domain.ErrPromptNotSent, err)
	}
	return err
}

// HoldChanged stores why run's session holds each of messages now, after
// the session let them go or holds them for another reason, and publishes
// each that changed: one let go has no cause, and one taken for the agent
// is published as it reads. A message not recorded as queued yet is left
// to recordQueued.
func (s *Service) HoldChanged(run domain.RunID, messages []string) error {
	held, ok := s.cfg.Store.(store.OpenRoomRequestStore)
	if !ok || s.cfg.Awaiting == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), agentDeliveryTimeout)
	defer cancel()
	s.heldMu.Lock()
	defer s.heldMu.Unlock()
	var errs []error
	for _, id := range messages {
		msg, err := s.cfg.Store.GetRoomMessage(ctx, id)
		if err != nil {
			errs = append(errs, fmt.Errorf("collab: read held message %s: %w", id, err))
			continue
		}
		if msg.State == store.RoomMessageSent && msg.AgentDelivery == store.AgentTaken {
			if err = s.publishMessage(ctx, msg); err != nil {
				errs = append(errs, fmt.Errorf("collab: publish message %s taken for the agent: %w", id, err))
			}
			continue
		}
		cause := s.cfg.Awaiting(run, id)
		if msg.State != store.RoomMessageSent || msg.AgentDelivery != store.AgentQueued || msg.Cause == cause {
			continue
		}
		changed, err := held.MarkRoomMessageAwaiting(ctx, id, cause)
		if err == nil && changed {
			if msg, err = s.cfg.Store.GetRoomMessage(ctx, id); err == nil {
				err = s.publishMessage(ctx, msg)
			}
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("collab: record why message %s is held: %w", id, err))
		}
	}
	return errors.Join(errs...)
}

// TakeBack withdraws message id, which by sent to run and the session still
// holds for its agent, so its author can change it and send it again. Only
// the author may, and only while the session holds it: store.ErrConflict
// otherwise.
func (s *Service) TakeBack(ctx context.Context, workspace domain.WorkspaceID, run domain.RunID, id string, by domain.MemberID) (*store.RoomMessage, error) {
	held, ok := s.cfg.Store.(store.OpenRoomRequestStore)
	if !ok || s.cfg.TakeBackHeld == nil {
		return nil, fmt.Errorf("%w: this server cannot take a message back", ErrInvalidRequest)
	}
	if _, _, _, err := s.scope(ctx, workspace, run, by); err != nil {
		return nil, err
	}
	// Held from the read to the write, so no change of the hold lands between
	// the session letting the message go and its row saying so.
	s.heldMu.Lock()
	defer s.heldMu.Unlock()
	msg, err := s.cfg.Store.GetRoomMessage(ctx, id)
	if err != nil {
		return nil, err
	}
	// The session holds none that waits for its wake.
	_, waking := s.waking.Load(id)
	waking = waking || msg.Cause == store.CauseSandbox && s.asleep(run)
	switch {
	case msg.RunID != run || msg.WorkspaceID != workspace:
		return nil, fmt.Errorf("collab: take back message %s: %w", id, store.ErrNotFound)
	case msg.ActorID != by:
		return nil, fmt.Errorf("collab: take back message %s: only its author may: %w", id, store.ErrConflict)
	case msg.State != store.RoomMessageSent || msg.AgentDelivery != store.AgentQueued || msg.Cause == "":
		return nil, fmt.Errorf("collab: take back message %s: it no longer waits for the agent: %w", id, store.ErrConflict)
	case !s.cfg.TakeBackHeld(run, id) && !waking:
		if msg.UpdatedAt.Before(s.bootAt) {
			return nil, fmt.Errorf("collab: take back message %s: the session is recovering messages after a restart, try again: %w", id, store.ErrConflict)
		}
		return nil, fmt.Errorf("collab: take back message %s: it no longer waits for the agent: %w", id, store.ErrConflict)
	}
	// The session no longer holds it, so the row must say so whether or not
	// the caller stays connected.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), agentDeliveryTimeout)
	defer cancel()
	if err = held.TakeBackRoomMessage(ctx, id, by, s.now()); err != nil {
		return nil, err
	}
	if msg, err = s.cfg.Store.GetRoomMessage(ctx, id); err != nil {
		return nil, err
	}
	s.publishMentions(ctx, msg.Mentions)
	return msg, s.publishMessage(ctx, msg)
}

// DeliverDue delivers every bounded page of overdue steer requests. It is
// safe to call on every process restart because queued rows remain durable.
func (s *Service) DeliverDue(ctx context.Context, limit int) (int, error) {
	if limit <= 0 || limit > store.MaxCollaborationPageSize {
		limit = store.MaxCollaborationPageSize
	}
	workspaces := s.cfg.Workspaces
	if workspaces == nil {
		if ws, ok := s.cfg.Runs.(Workspaces); ok {
			workspaces = ws
		}
	}
	if workspaces == nil {
		return 0, nil
	}
	list, err := workspaces.ListWorkspaces(ctx)
	if err != nil {
		return 0, fmt.Errorf("list workspaces for overdue delivery: %w", err)
	}
	total := 0
	var sweepErrs []error
	for _, ws := range list {
		before := ""
		for {
			page, err := s.cfg.Store.ListDueSteerRequests(ctx, ws.ID, s.now(), before, limit)
			if err != nil {
				return total, fmt.Errorf("list overdue room messages for workspace %q: %w", ws.ID, err)
			}
			// A page lists the newest first; the agent gets them as written.
			for _, msg := range slices.Backward(page.Items) {
				run, err := s.cfg.Runs.GetRun(ctx, msg.RunID)
				if err != nil {
					sweepErrs = append(sweepErrs, fmt.Errorf("load overdue session %q for message %q: %w", msg.RunID, msg.ID, err))
					continue
				}
				steer, err := s.joinsTurn(ctx, msg)
				if err != nil {
					sweepErrs = append(sweepErrs, fmt.Errorf("deliver overdue message %q: %w", msg.ID, err))
					continue
				}
				if _, err := s.deliverResult(ctx, msg, nil, run, false, "", nil, steer); err != nil {
					sweepErrs = append(sweepErrs, fmt.Errorf("deliver overdue message %q: %w", msg.ID, err))
					continue
				}
				total++
			}
			if page.NextBefore == "" || len(page.Items) == 0 {
				break
			}
			before = page.NextBefore
		}
	}
	if len(sweepErrs) != 0 {
		return total, errors.Join(sweepErrs...)
	}
	return total, nil
}
