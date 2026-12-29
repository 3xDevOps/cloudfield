package collab

import (
	"context"
	"slices"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// ApproveNow releases a queued steer request for immediate delivery, into
// the running turn as joinsTurn says. The injection stays attributed to the
// request author, not the approver.
func (s *Service) ApproveNow(ctx context.Context, id string, by domain.MemberID, session string, generation uint64) (Result, error) {
	msg, run, err := s.messageActorRun(ctx, id, by)
	if err != nil {
		return Result{}, err
	}
	if msg.Kind != store.RoomMessageSteerRequest || msg.State != store.RoomMessageQueued {
		return Result{Message: msg, Receipt: receiptForState(msg.State)}, nil
	}
	err = s.authorizeDecision(run.ID, by, session, generation)
	if err != nil {
		return Result{}, err
	}
	actor, err := s.cfg.Runs.GetMember(ctx, msg.ActorID)
	if err != nil {
		return Result{}, err
	}
	// The lease just checked still holds while it waits to reconnect: the wake
	// the delivery waits for ends the approver's stream.
	claimAdmission := func(fn func() error) error {
		return s.cfg.Control.AdmitSnapshot(string(run.ID), func(current control.Snapshot, controlled bool) error {
			if !controlled || current.MemberID != by || current.SessionID != session || current.Generation != generation {
				return control.ErrStale
			}
			return fn()
		})
	}
	steer, err := s.joinsTurn(ctx, msg)
	if err != nil {
		return Result{}, err
	}
	return s.deliverResult(ctx, msg, actor, run, true, by, claimAdmission, steer)
}

// joinsTurn reports whether msg, held for the member in control, goes into
// the agent's running turn once it is approved or its wait ends. A slash
// command waits for the turn to end: steered, /clear would drop the context
// of the work under way, and some agents read a command as text. What its
// sender wrote after a command that still waits stays behind it.
func (s *Service) joinsTurn(ctx context.Context, msg *store.RoomMessage) (bool, error) {
	if isCommand(msg) {
		return false, nil
	}
	queued, err := s.cfg.Store.ListAgentQueuedRoomMessages(ctx, s.now())
	if err != nil {
		return false, err
	}
	return !slices.ContainsFunc(queued, func(m *store.RoomMessage) bool {
		return m.RunID == msg.RunID && m.ActorID == msg.ActorID && isCommand(m)
	}), nil
}

func isCommand(msg *store.RoomMessage) bool {
	return strings.HasPrefix(strings.TrimSpace(msg.Body), "/")
}

// DeliverNow sends a steer request queued behind the agent's running turn
// into that turn for by, who controls the session and need not be its author.
func (s *Service) DeliverNow(ctx context.Context, id string, by domain.MemberID, session string, generation uint64) (Result, error) {
	msg, run, err := s.messageActorRun(ctx, id, by)
	if err != nil {
		return Result{}, err
	}
	if !behindTurn(msg) {
		return Result{Message: msg, Receipt: receiptForState(msg.State)}, nil
	}
	return s.deliverNow(ctx, MessageInput{
		WorkspaceID: run.WorkspaceID, RunID: run.ID, ActorID: by,
		ControllerSessionID: session, ControllerGeneration: generation,
	}, msg)
}

// behindTurn reports a steer request the session holds for its agent, or
// that another Deliver now is handing over.
func behindTurn(msg *store.RoomMessage) bool {
	return msg.Kind == store.RoomMessageSteerRequest && msg.State == store.RoomMessageSent &&
		(msg.AgentDelivery == store.AgentQueued || msg.AgentDelivery == store.AgentTaken)
}

// Deny atomically settles a queued steer request as denied. The caller must
// prove the current connected controller lease before the store CAS.
func (s *Service) Deny(ctx context.Context, id string, by domain.MemberID, session string, generation uint64) (*store.RoomMessage, error) {
	msg, run, err := s.messageActorRun(ctx, id, by)
	if err != nil {
		return nil, err
	}
	if msg.Kind != store.RoomMessageSteerRequest {
		return msg, nil
	}
	if msg.State != store.RoomMessageQueued && msg.State != store.RoomMessageDenied {
		return msg, nil
	}
	if err := s.authorizeDecision(run.ID, by, session, generation); err != nil {
		return nil, err
	}
	if msg.State == store.RoomMessageDenied {
		if err := s.publishMessage(ctx, msg); err != nil {
			return msg, err
		}
		return msg, nil
	}
	var won bool
	decide := func() error {
		var err error
		won, err = s.cfg.Store.DecideRoomMessage(ctx, id, store.RoomMessageQueued, store.RoomMessageDenied, string(by), s.now())
		if err != nil || !won {
			return err
		}
		msg, err = s.cfg.Store.GetRoomMessage(ctx, id)
		return err
	}
	if err := s.cfg.Control.AdmitMember(string(run.ID), by, session, generation, decide); err != nil {
		return nil, err
	}
	if won {
		if err := s.publishMessage(ctx, msg); err != nil {
			return msg, err
		}
	}
	return msg, nil
}

// Resolve lets a comment's author, the run's owner, or an admin complete or
// delete it. Retrying with the same outcome replays the stored result
// instead of erroring.
func (s *Service) Resolve(ctx context.Context, id string, by domain.MemberID, outcome store.RoomResolution) (*store.RoomMessage, error) {
	if id == "" || by == "" || !outcome.Valid() {
		return nil, ErrInvalidRequest
	}
	msg, err := s.cfg.Store.GetRoomMessage(ctx, id)
	if err != nil {
		return nil, err
	}
	if msg.Kind != store.RoomMessageComment {
		return nil, ErrInvalidRequest
	}
	run, actor, _, err := s.scope(ctx, msg.WorkspaceID, msg.RunID, by)
	if err != nil {
		return nil, err
	}
	if by != run.MemberID && by != msg.ActorID && permissions.Check(permissions.WorkspaceAdmin, permissions.ActorOf(actor), permissions.Target{Workspace: run.WorkspaceID}) != nil {
		return nil, ErrUnauthorizedDecision
	}
	resolved, err := s.cfg.Store.ResolveRoomMessage(ctx, id, outcome, by, s.now())
	if err != nil {
		return nil, err
	}
	s.publishMentions(ctx, resolved.Mentions)
	if err := s.publishMessage(ctx, resolved); err != nil {
		return resolved, err
	}
	return resolved, nil
}

func (s *Service) messageActorRun(ctx context.Context, id string, actorID domain.MemberID) (*store.RoomMessage, *domain.Run, error) {
	if id == "" || actorID == "" {
		return nil, nil, ErrInvalidRequest
	}
	msg, err := s.cfg.Store.GetRoomMessage(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	run, _, _, err := s.scope(ctx, msg.WorkspaceID, msg.RunID, actorID)
	return msg, run, err
}
