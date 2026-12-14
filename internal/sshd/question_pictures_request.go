package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/coord"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

func init() {
	registerGuarded(protocol.MethodQuestionPicturesRequest, permissions.Steer, picturesRequestTarget, (*Server).questionPicturesRequest)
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
	q, perr := s.question(ctx, p.QuestionID)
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
	q, perr := s.question(ctx, p.QuestionID)
	if perr != nil {
		return nil, perr
	}
	if id, ok := ctx.Value(connIdentityKey{}).(connIdentity); ok && id.connector != "" {
		return nil, picturesRefusal(protocol.CodeDenied, protocol.ErrorReasonNotAllowed, q, fmt.Sprintf(
			"%s: only a person in the Cloudfield app or CLI may ask for new pictures, not %s", method, ConnectorLabel(id.connectorClient, id.connector)))
	}
	if fromAssistant(ctx) {
		return nil, picturesRefusal(protocol.CodeDenied, protocol.ErrorReasonNotAllowed, q, fmt.Sprintf(
			"%s: only a person in the Cloudfield app or CLI may ask for new pictures, not the Assistant", method))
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
	)
	err = s.admitRecipient(ctx, member, q.RunID, method, func() error {
		requested, after, err = svc.RequestQuestionPictures(ctx, q.ID, p.Version, member, who.DisplayName, p.IdempotencyKey)
		return err
	})
	if err != nil {
		return nil, s.picturesRequestError(method, q, after, err)
	}
	if !requested {
		return protocol.QuestionPicturesRequestResult{State: protocol.PicturesAlreadyRequested}, nil
	}
	return protocol.QuestionPicturesRequestResult{State: protocol.PicturesRequested}, nil
}

// picturesRequestError is the caller's error for err from asking for new
// pictures for q; after is q as the store read it.
func (s *Server) picturesRequestError(method string, q, after *store.Question, err error) *protocol.Error {
	if after == nil {
		after = q
	}
	var perr *protocol.Error
	switch {
	case errors.Is(err, coord.ErrPicturesNotYet):
		return &protocol.Error{Code: protocol.CodeUnavailable, Message: method + ": " + err.Error()}
	case errors.Is(err, store.ErrQuestionsOff):
		return &protocol.Error{Code: protocol.CodeUnavailable, Message: fmt.Sprintf(
			"%s: workspace %s has the questions setting off (a workspace admin turns it on with `cloudfield workspace settings --questions on`)", method, q.WorkspaceID)}
	case errors.Is(err, store.ErrQuestionNeedsInput):
		return invalidParams(fmt.Sprintf("question %s is a needs-input report's and shows no pictures; answer it instead", q.ID))
	case errors.Is(err, store.ErrQuestionClosed):
		return picturesRefusal(protocol.CodeConflict, protocol.ErrorReasonQuestionClosed, after, fmt.Sprintf(
			"%s: question %s is already %s, so it takes no new pictures", method, q.ID, strings.ReplaceAll(after.State, "_", " ")))
	case errors.Is(err, store.ErrQuestionChanged):
		return picturesRefusal(protocol.CodeConflict, protocol.ErrorReasonVersionChanged, after, fmt.Sprintf(
			"%s: question %s changed: it is at version %d now; review it again", method, q.ID, after.Version))
	case errors.Is(err, store.ErrQuestionRunEnded):
		return picturesRefusal(protocol.CodeConflict, protocol.ErrorReasonSessionEnded, after, fmt.Sprintf(
			"%s: session %s has ended, so nothing would take new pictures for question %s", method, q.RunID, q.ID))
	case errors.Is(err, permissions.ErrDenied), errors.Is(err, permissions.ErrNoAccess):
		perr = checkError(method, err)
	case !errors.As(err, &perr):
		return acpError(err)
	}
	if perr.Code == protocol.CodeDenied {
		perr.Data, _ = json.Marshal(protocol.QuestionRefusal{Reason: protocol.ErrorReasonNotAllowed, Version: after.Version, State: after.State})
	}
	return perr
}

func picturesRefusal(code int, reason string, q *store.Question, message string) *protocol.Error {
	data, _ := json.Marshal(protocol.QuestionRefusal{Reason: reason, Version: q.Version, State: q.State})
	return &protocol.Error{Code: code, Message: message, Data: data}
}
