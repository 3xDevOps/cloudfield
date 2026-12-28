package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/coord"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func init() {
	h := guarded(protocol.MethodQuestionPicturesRequest, permissions.Steer, picturesRequestTarget, (*Server).questionPicturesRequest)
	registerMethod(protocol.MethodQuestionPicturesRequest, func(s *Server, ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
		out, perr := h(s, ctx, member, params)
		return out, picturesGuardRefusal(params, perr)
	})
}

// notAllowedData is a not_allowed refusal's data: the reason alone, so a
// caller who may not ask learns nothing of the question.
var notAllowedData = json.RawMessage(`{"reason":"` + protocol.ErrorReasonNotAllowed + `"}`)

// picturesGuardRefusal gives the capability check's refusals the reason
// not_allowed, and one not-found for a question that does not exist and
// one in a workspace the caller cannot reach.
func picturesGuardRefusal(params json.RawMessage, perr *protocol.Error) *protocol.Error {
	switch {
	case perr == nil:
		return nil
	case perr.Code == protocol.CodeNotFound:
		p, _ := decodeParams[protocol.QuestionPicturesRequestParams](params)
		return &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("%s: unknown question %s", protocol.MethodQuestionPicturesRequest, p.QuestionID)}
	case perr.Code == protocol.CodeDenied && perr.Data == nil:
		perr.Data = notAllowedData
	}
	return perr
}

// PicturesRequester asks a question's session for new pictures (the
// coordination service).
type PicturesRequester interface {
	RequestQuestionPictures(ctx context.Context, id string, version int, by domain.MemberID, byName, key string) (bool, *store.Question, error)
}

func picturesRequestTarget(s *Server, ctx context.Context, raw json.RawMessage) (permissions.Target, *protocol.Error) {
	p, perr := decodeParams[protocol.QuestionPicturesRequestParams](raw)
	if perr != nil {
		return permissions.Target{}, perr
	}
	q, perr := s.question(ctx, protocol.MethodQuestionPicturesRequest, p.QuestionID)
	if perr != nil {
		return permissions.Target{}, perr
	}
	target, err := resolveRunTarget(ctx, s.cfg.Store, q.RunID)
	if err != nil {
		return permissions.Target{}, rpcError(err)
	}
	return target, nil
}

// questionPicturesRequest is question.pictures.request, for whoever may
// answer the question now; never a connector or the Assistant.
func (s *Server) questionPicturesRequest(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	const method = protocol.MethodQuestionPicturesRequest
	p, perr := decodeParams[protocol.QuestionPicturesRequestParams](raw)
	if perr != nil {
		return nil, perr
	}
	switch {
	case p.Version < 1:
		return nil, invalidParams("version is required: the question version whose pictures you saw")
	case p.IdempotencyKey == "" || len(p.IdempotencyKey) > protocol.CoordMaxIdempotencyKeyBytes || strings.ContainsAny(p.IdempotencyKey, "\x00\r\n"):
		return nil, invalidParams("idempotency_key is required and must be valid")
	}
	q, perr := s.question(ctx, protocol.MethodQuestionPicturesRequest, p.QuestionID)
	if perr != nil {
		return nil, perr
	}
	if id, ok := ctx.Value(connIdentityKey{}).(connIdentity); ok && id.connector != "" {
		return nil, notAllowed(fmt.Sprintf("%s: only a person in the Cloudfield app or CLI may ask for new pictures, not %s", method, ConnectorLabel(id.connectorClient, id.connector)))
	}
	if fromAssistant(ctx) {
		return nil, notAllowed(fmt.Sprintf("%s: only a person in the Cloudfield app or CLI may ask for new pictures, not the Assistant", method))
	}
	svc, ok := s.cfg.Services.Questions.(PicturesRequester)
	if !ok {
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: method + ": this server keeps no questions"}
	}
	who, err := s.cfg.Store.GetMember(ctx, member)
	if err != nil {
		return nil, rpcError(err)
	}
	var (
		requested bool
		after     *store.Question
		admitted  bool
	)
	err = s.admitRecipient(ctx, member, q.RunID, method, func() error {
		admitted = true
		requested, after, err = svc.RequestQuestionPictures(ctx, q.ID, p.Version, member, who.DisplayName, p.IdempotencyKey)
		return err
	})
	if err != nil {
		return nil, s.picturesRequestError(method, q, after, admitted, err)
	}
	if !requested {
		return protocol.QuestionPicturesRequestResult{State: protocol.PicturesAlreadyRequested}, nil
	}
	return protocol.QuestionPicturesRequestResult{State: protocol.PicturesRequested}, nil
}

// picturesRequestError is the caller's error for err from asking for new
// pictures for q; after is q as the store read it. Only a caller admitted
// as the recipient learns the question's version and state.
func (s *Server) picturesRequestError(method string, q, after *store.Question, admitted bool, err error) *protocol.Error {
	if after == nil {
		after = q
	}
	var perr *protocol.Error
	switch {
	case !admitted:
		if errors.As(err, &perr) && perr.Code == protocol.CodeConflict {
			return perr
		}
		if errors.As(err, &perr) || errors.Is(err, permissions.ErrDenied) {
			return notAllowed(fmt.Sprintf("%s: only the person who answers question %s now may ask for new pictures", method, q.ID))
		}
		if errors.Is(err, permissions.ErrNoAccess) {
			return &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("%s: unknown question %s", method, q.ID)}
		}
		return acpError(err)
	case errors.Is(err, coord.ErrPicturesNotYet):
		return &protocol.Error{Code: protocol.CodeUnavailable, Message: method + ": " + err.Error()}
	case errors.Is(err, store.ErrQuestionsOff):
		return &protocol.Error{Code: protocol.CodeUnavailable, Message: fmt.Sprintf(
			"%s: workspace %s has the questions setting off (a workspace admin turns it on with `cloudfield workspace settings --questions on`)", method, q.WorkspaceID)}
	case errors.Is(err, store.ErrQuestionNeedsInput):
		return invalidParams(fmt.Sprintf("question %s is a needs-input report's and shows no pictures; answer it instead", q.ID))
	case errors.Is(err, store.ErrQuestionClosed):
		return picturesRefusal(protocol.ErrorReasonQuestionClosed, after, fmt.Sprintf(
			"%s: question %s is already %s, so it takes no new pictures", method, q.ID, strings.ReplaceAll(after.State, "_", " ")))
	case errors.Is(err, store.ErrQuestionChanged):
		return picturesRefusal(protocol.ErrorReasonVersionChanged, after, fmt.Sprintf(
			"%s: question %s changed: it is at version %d now; review it again", method, q.ID, after.Version))
	case errors.Is(err, store.ErrQuestionNoPictures):
		return picturesRefusal(protocol.ErrorReasonNoPictures, after, fmt.Sprintf(
			"%s: question %s shows no pictures, so there are none to take again; answer it, in words if no option fits", method, q.ID))
	case errors.Is(err, store.ErrQuestionAnswerFirst):
		return picturesRefusal(protocol.ErrorReasonAnswerFirst, after, fmt.Sprintf(
			"%s: session %s waits on a needs-input question; answer that first, then ask for new pictures for question %s", method, q.RunID, q.ID))
	case errors.Is(err, store.ErrQuestionRunEnded):
		return picturesRefusal(protocol.ErrorReasonSessionEnded, after, fmt.Sprintf(
			"%s: session %s has ended, so nothing would take new pictures for question %s", method, q.RunID, q.ID))
	case errors.As(err, &perr):
		return perr
	}
	return acpError(err)
}

func notAllowed(message string) *protocol.Error {
	return &protocol.Error{Code: protocol.CodeDenied, Message: message, Data: notAllowedData}
}

func picturesRefusal(reason string, q *store.Question, message string) *protocol.Error {
	data, _ := json.Marshal(protocol.QuestionRefusal{Reason: reason, Version: q.Version, State: q.State})
	return &protocol.Error{Code: protocol.CodeConflict, Message: message, Data: data}
}
