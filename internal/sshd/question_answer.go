package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

func init() {
	registerGuarded(protocol.MethodQuestionAnswer, permissions.Steer, questionTarget, (*Server).questionAnswer)
	registerGuarded(protocol.MethodQuestionDismiss, permissions.Steer, questionTarget, (*Server).questionDismiss)
}

// QuestionService keeps the questions sessions ask their owners (the
// coordination service).
type QuestionService interface {
	Question(ctx context.Context, id string) (*store.Question, error)
	AnswerQuestion(ctx context.Context, a store.QuestionAnswer) (*store.Question, error)
	ReopenQuestion(ctx context.Context, id string, by domain.MemberID) error
	DismissQuestion(ctx context.Context, id string, by domain.MemberID) (*store.Question, error)
}

func (s *Server) questionService() (QuestionService, *protocol.Error) {
	if s.cfg.Services.Questions == nil {
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: protocol.MethodQuestionAnswer + ": this server keeps no questions"}
	}
	return s.cfg.Services.Questions, nil
}

func (s *Server) question(ctx context.Context, id string) (*store.Question, *protocol.Error) {
	if id == "" {
		return nil, invalidParams("question_id is required")
	}
	svc, perr := s.questionService()
	if perr != nil {
		return nil, perr
	}
	q, err := svc.Question(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil, &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("%s: unknown question %s", protocol.MethodQuestionAnswer, id)}
	}
	if err != nil {
		return nil, rpcError(err)
	}
	return q, nil
}

// questionTarget is the session that asked the question.
func questionTarget(s *Server, ctx context.Context, raw json.RawMessage) (permissions.Target, *protocol.Error) {
	p, perr := decodeParams[protocol.QuestionAnswerParams](raw)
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

// questionAnswer is question.answer. A needs-input question's answer is
// the session's next prompt, as run.inject delivers it; any other's is
// mail, under the control admission run.input.respond uses.
func (s *Server) questionAnswer(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	const method = protocol.MethodQuestionAnswer
	p, perr := decodeParams[protocol.QuestionAnswerParams](raw)
	if perr != nil {
		return nil, perr
	}
	switch {
	case (p.OptionID == "") == (p.Text == ""):
		return nil, invalidParams("one of option_id and text is required")
	case len(p.Text) > protocol.CoordMaxBodyBytes:
		return nil, invalidParams(fmt.Sprintf("text exceeds %d bytes", protocol.CoordMaxBodyBytes))
	}
	q, perr := s.question(ctx, p.QuestionID)
	if perr != nil {
		return nil, perr
	}
	answer := store.QuestionAnswer{ID: q.ID, OptionID: p.OptionID, Text: p.Text, By: member}
	if perr = s.connectorQuestionRefusal(ctx, q, &answer); perr != nil {
		return nil, perr
	}
	who, err := s.cfg.Store.GetMember(ctx, member)
	if err != nil {
		return nil, rpcError(err)
	}
	answer.ByName = who.DisplayName
	svc, perr := s.questionService()
	if perr != nil {
		return nil, perr
	}
	var answered *store.Question
	act := func() error {
		answered, err = svc.AnswerQuestion(ctx, answer)
		return err
	}
	if q.Source == store.QuestionFromNeedsInput {
		err = act()
	} else {
		perr = s.admitWithoutLease(ctx, member, q.RunID, method, "the question is theirs to answer", func() error {
			if aerr := act(); !errors.Is(aerr, store.ErrQuestionClosed) && !errors.Is(aerr, store.ErrUnknownOption) {
				return aerr
			}
			return nil
		})
		if perr != nil {
			return nil, perr
		}
	}
	switch {
	case errors.Is(err, store.ErrUnknownOption):
		return nil, invalidParams(fmt.Sprintf("option_id %q is not one of question %s's options", p.OptionID, q.ID))
	case errors.Is(err, store.ErrQuestionClosed):
		return nil, s.questionClosed(ctx, answered)
	case err != nil:
		return nil, rpcError(err)
	}
	if q.Source == store.QuestionFromNeedsInput {
		inject, _ := json.Marshal(protocol.RunInjectParams{RunID: string(q.RunID), Message: p.Text, IdempotencyKey: "question:" + q.ID})
		if _, perr = s.runInject(ctx, member, inject); perr != nil {
			if err := svc.ReopenQuestion(context.WithoutCancel(ctx), q.ID, member); err != nil {
				perr.Message += fmt.Sprintf("; question %s stays answered: %v", q.ID, err)
			}
			return nil, perr
		}
	}
	return protocol.QuestionAnswerResult{State: answered.State}, nil
}

// questionDismiss is question.dismiss: a person closes an open question of
// a session that ended, which nothing will answer.
func (s *Server) questionDismiss(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.QuestionDismissParams](raw)
	if perr != nil {
		return nil, perr
	}
	svc, perr := s.questionService()
	if perr != nil {
		return nil, perr
	}
	q, err := svc.DismissQuestion(ctx, p.QuestionID, member)
	switch {
	case errors.Is(err, store.ErrQuestionRunLive):
		return nil, &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf(
			"%s: session %s is live, so question %s may still be answered; answer it instead", protocol.MethodQuestionDismiss, q.RunID, q.ID)}
	case errors.Is(err, store.ErrQuestionClosed):
		return nil, s.questionClosed(ctx, q)
	case err != nil:
		return nil, rpcError(err)
	}
	return protocol.QuestionAnswerResult{State: q.State}, nil
}

// questionClosed refuses an answer that lost to an earlier change of q.
func (s *Server) questionClosed(ctx context.Context, q *store.Question) *protocol.Error {
	msg := fmt.Sprintf("question %s is already %s", q.ID, q.State)
	if q.ClosedAt != nil {
		msg += " since " + q.ClosedAt.UTC().Format("2006-01-02 15:04 UTC")
	}
	if q.AnsweredBy != "" {
		name := string(q.AnsweredBy)
		if m, err := s.cfg.Store.GetMember(ctx, q.AnsweredBy); err == nil {
			name = m.DisplayName
		}
		msg += " by " + name
	}
	switch q.State {
	case protocol.QuestionDefaulted:
		msg += " and its session has ended, so the default stands"
	case protocol.QuestionSuperseded:
		msg += ": the session reported again"
	}
	return &protocol.Error{Code: protocol.CodeConflict, Message: msg}
}

// connectorQuestionRefusal refuses a connector's answer to an in-person
// question, and to a question it lacks the scope for: write for one a
// needs-input report asked, as for that report today, control for any
// other blocking one, as for a permission request. It names the
// connector in a's Through.
func (s *Server) connectorQuestionRefusal(ctx context.Context, q *store.Question, a *store.QuestionAnswer) *protocol.Error {
	id, ok := ctx.Value(connIdentityKey{}).(connIdentity)
	if !ok || id.connector == "" {
		return nil
	}
	label := ConnectorLabel(id.connectorClient, id.connector)
	if q.InPerson {
		return &protocol.Error{Code: protocol.CodeDenied, Message: fmt.Sprintf(
			"%s: question %s is for a person in the Cloudfield app or CLI, so %s cannot answer it", protocol.MethodQuestionAnswer, q.ID, label)}
	}
	need := scopeWrite
	if q.Source != store.QuestionFromNeedsInput && q.Urgency == protocol.QuestionUrgencyBlocking {
		need = scopeControl
	}
	a.Through = label
	return scopeRefusal(id, protocol.MethodQuestionAnswer, need)
}
