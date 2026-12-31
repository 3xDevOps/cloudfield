package sshd

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/collab"
	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	grants "github.com/cloudfield-ai/cloudfield/internal/grant"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func init() {
	registerMethod(protocol.MethodQuestionAnswer, questionMethod(protocol.MethodQuestionAnswer, (*Server).questionAnswer))
	registerMethod(protocol.MethodQuestionDismiss, questionMethod(protocol.MethodQuestionDismiss, (*Server).questionDismiss))
}

// questionMethod is h behind the steer check on the asking session. Until
// h runs, one not-found stands for a question that does not exist and one
// in a workspace the caller cannot reach; h's own refusals pass unchanged.
func questionMethod(method string, h methodHandler) methodHandler {
	return func(s *Server, ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
		ran := false
		out, perr := guarded(method, permissions.Steer, questionTarget, func(s *Server, ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
			ran = true
			return h(s, ctx, member, params)
		})(s, ctx, member, params)
		if perr != nil && perr.Code == protocol.CodeNotFound && !ran {
			var p struct {
				QuestionID string `json:"question_id"`
			}
			_ = json.Unmarshal(params, &p)
			return nil, unknownQuestion(method, p.QuestionID)
		}
		return out, perr
	}
}

// QuestionService keeps the questions sessions ask their owners (the
// coordination service).
type QuestionService interface {
	Question(ctx context.Context, id string) (*store.Question, error)
	AnswerQuestion(ctx context.Context, a store.QuestionAnswer) (*store.Question, error)
	ReopenQuestion(ctx context.Context, id string, by domain.MemberID) (string, error)
	DismissQuestion(ctx context.Context, id string, by domain.MemberID, device domain.DeviceID) (*store.Question, error)
	OpenQuestionsOwnedBy(ctx context.Context, ws domain.WorkspaceID, member domain.MemberID) ([]*store.Question, error)
	DefaultedQuestionsOwnedBy(ctx context.Context, ws domain.WorkspaceID, member domain.MemberID, since time.Time) ([]*store.Question, error)
	RunQuestions(ctx context.Context, runs []domain.RunID, defaultedSince time.Time) ([]*store.Question, error)
	QuestionSettled(ctx context.Context, q *store.Question)
	SupersedeNeedsInput(ctx context.Context, run domain.RunID, posted time.Time) error
}

func (s *Server) questionService() (QuestionService, *protocol.Error) {
	if s.cfg.Services.Questions == nil {
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: protocol.MethodQuestionAnswer + ": this server keeps no questions"}
	}
	return s.cfg.Services.Questions, nil
}

func unknownQuestion(method, id string) *protocol.Error {
	return &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("%s: unknown question %s", method, id)}
}

func (s *Server) question(ctx context.Context, method, id string) (*store.Question, *protocol.Error) {
	if id == "" {
		return nil, invalidParams("question_id is required")
	}
	svc, perr := s.questionService()
	if perr != nil {
		return nil, perr
	}
	q, err := svc.Question(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil, unknownQuestion(method, id)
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
	q, perr := s.question(ctx, protocol.MethodQuestionAnswer, p.QuestionID)
	if perr != nil {
		return permissions.Target{}, perr
	}
	target, err := resolveRunTarget(ctx, s.cfg.Store, q.RunID)
	if err != nil {
		return permissions.Target{}, rpcError(err)
	}
	return target, nil
}

// questionAnswer is question.answer, for the question's recipient. A
// needs-input question's answer is the session's next prompt, as
// run.inject delivers it; any other's is mail.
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
	case p.Version < 0:
		return nil, invalidParams("version must be a question version from 1")
	case len(p.IdempotencyKey) > protocol.CoordMaxIdempotencyKeyBytes || strings.ContainsAny(p.IdempotencyKey, "\x00\r\n"):
		return nil, invalidParams("idempotency_key is invalid")
	}
	q, perr := s.question(ctx, method, p.QuestionID)
	if perr != nil {
		return nil, perr
	}
	if p.RunID != "" && domain.RunID(p.RunID) != q.RunID {
		return nil, invalidParams(fmt.Sprintf("question %s is not a question of session %s", q.ID, p.RunID))
	}
	if p.ReplayOnly {
		return s.dailyAnswerReplay(ctx, member, q, p)
	}
	readBy, perr := s.dailyAnswerAuthority(ctx, member, raw, q)
	if perr != nil {
		return nil, perr
	}
	caller := notAPerson(ctx)
	if perr = personAnswersRefusal(caller, q); perr != nil {
		return nil, perr
	}
	answer := store.QuestionAnswer{ID: q.ID, OptionID: p.OptionID, Text: p.Text, Version: p.Version, Key: p.IdempotencyKey, By: member, Device: connDevice(ctx), ReadBy: readBy}
	if caller != "" {
		// No version means version 1. Pinned to the version judged here: a
		// replacement before the write raises the version, and the write
		// refuses it.
		if max(p.Version, 1) != q.Version {
			return nil, s.questionChangeError(ctx, method, q, q, store.ErrQuestionChanged)
		}
		answer.Version = q.Version
	}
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
	if perr = s.intendDelegateAnswer(ctx, member, q, &answer); perr != nil {
		return nil, perr
	}
	var answered *store.Question
	var expired *protocol.Error
	// The answer records the checkout its Needs you list showed, when the
	// server kept that reading, and reads none itself.
	act := func() error {
		var live []string
		if live, expired = s.judgePictures(ctx, svc, answer); expired != nil {
			return expired
		}
		if seen, ok := s.shownObservation(q.RunID, p.ShownCheckout); live != nil && ok {
			answer.Checkout, answer.CheckoutDirty, answer.CheckoutObservedAt = seen.Head, !seen.Clean, seen.at
			answer.PictureRevisions = live
		}
		answered, err = svc.AnswerQuestion(ctx, answer)
		return err
	}
	err = s.admitRecipient(ctx, member, q.RunID, method, act)
	if expired != nil {
		return nil, s.failDelegateAnswer(ctx, answer, expired)
	}
	if errors.Is(err, store.ErrAnswerReplayed) && answered != nil {
		// A needs-input answer's delivery is not recorded with it, so its
		// retry learns the question is answered, never that the prompt
		// arrived. The Assistant's answer never replays its own: one it
		// repeats is a person's, which landed instead.
		if q.Source == store.QuestionFromNeedsInput || answer.Delegate != nil {
			return nil, s.failDelegateAnswer(ctx, answer, s.questionClosed(ctx, answered))
		}
		return protocol.QuestionAnswerResult{State: answered.State, Version: answered.AnswerVersion}, nil
	}
	if perr = s.questionChangeError(ctx, method, q, answered, err); perr != nil {
		return nil, s.failDelegateAnswer(ctx, answer, perr)
	}
	// Delivered after admitRecipient released its locks: run.inject takes
	// the run's control admission itself.
	if q.Source == store.QuestionFromNeedsInput {
		var undo bool
		if perr, undo = s.deliverNeedsInputAnswer(ctx, member, answered, p.Text); perr != nil {
			if !undo {
				svc.QuestionSettled(ctx, answered)
				return nil, perr
			}
			perr = s.failDelegateAnswer(ctx, answer, perr)
			switch state, err := svc.ReopenQuestion(context.WithoutCancel(ctx), q.ID, member); {
			case err != nil:
				svc.QuestionSettled(ctx, answered)
				perr.Message += fmt.Sprintf("; question %s stays answered: %v", q.ID, err)
			case state == protocol.QuestionOpen:
				perr.Message += fmt.Sprintf("; question %s is open again", q.ID)
			default:
				perr.Message += fmt.Sprintf("; question %s is now %s", q.ID, state)
			}
			return nil, perr
		}
		svc.QuestionSettled(ctx, answered)
	}
	return protocol.QuestionAnswerResult{State: answered.State, Version: answered.AnswerVersion}, nil
}

// intendDelegateAnswer refuses the Assistant a question for a person or
// one with pictures or a group, and one with a later version unless a card
// answers it while assistant-actions is on, and records its answer to
// any other in delegate_actions as intended before it runs, refusing a
// second one for the question, and marks a with it. An
// answer a grant passed names the grant in a.Through; one a person approved
// on a card stays theirs.
func (s *Server) intendDelegateAnswer(ctx context.Context, member domain.MemberID, q *store.Question, a *store.QuestionAnswer) *protocol.Error {
	const method = protocol.MethodQuestionAnswer
	if !fromAssistant(ctx) {
		return nil
	}
	pass, passed := grants.PassOf(ctx)
	switch {
	case q.Version > 1 && !s.assistantActions():
		return &protocol.Error{Code: protocol.CodeDenied, Message: fmt.Sprintf(
			"%s: question %s has a later version, so the Assistant cannot answer it, even on a card", method, q.ID)}
	case q.Version > 1 && passed:
		return &protocol.Error{Code: protocol.CodeDenied, Message: fmt.Sprintf(
			"%s: question %s has a later version, so only a card you approve answers it, never a grant", method, q.ID)}
	}
	// Pinned to the version judged here: a replacement before the answer
	// is written raises the version, and the write refuses it.
	a.Version = q.Version
	st, ok := s.cfg.Store.(store.DelegateActionStore)
	if !ok {
		return &protocol.Error{Code: protocol.CodeUnavailable, Message: method + ": this server keeps no record of the Assistant's answers, so the Assistant cannot answer"}
	}
	d := store.DelegateAction{Member: member, NeedKey: domain.QuestionNeed(q.ID), Call: method, At: time.Now()}
	if passed {
		d.GrantID, d.GrantVersion, a.OpenOnly = pass.GrantID, pass.GrantVersion, pass.Judged
		a.Through = fmt.Sprintf("Assistant under grant %s v%d", pass.GrantID, pass.GrantVersion)
	}
	held, err := st.IntendDelegateAction(ctx, d)
	if errors.Is(err, store.ErrDelegateActed) {
		return &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf(
			"%s: your Assistant's answer to question %s is already %s since %s; it answers a question once",
			method, q.ID, held.State, held.At.UTC().Format("2006-01-02 15:04:05 UTC"))}
	}
	if err != nil {
		return rpcError(err)
	}
	a.Delegate = &d
	return nil
}

// failDelegateAnswer marks the Assistant's intended answer a failed: perr
// says it did not land. A failure to record that is added to perr.
func (s *Server) failDelegateAnswer(ctx context.Context, a store.QuestionAnswer, perr *protocol.Error) *protocol.Error {
	if a.Delegate == nil {
		return perr
	}
	if err := s.cfg.Store.(store.DelegateActionStore).FailDelegateAction(context.WithoutCancel(ctx), a.Delegate.Member, a.Delegate.NeedKey, time.Now()); err != nil {
		perr.Message += "; recording your Assistant's answer as failed also failed: " + err.Error()
	}
	return perr
}

// deliverNeedsInputAnswer posts text as the run's next prompt the way
// run.inject does, and refuses when it was not sent; undo is whether the
// answer surely did not reach the agent. An internal error may come after
// the agent took the prompt (rooms publish after delivering), as may an
// uncertain receipt. Each answer is its own post: rooms replay a key's
// first receipt, so a reopened question's next answer would otherwise get
// the failed one back.
func (s *Server) deliverNeedsInputAnswer(ctx context.Context, member domain.MemberID, q *store.Question, text string) (perr *protocol.Error, undo bool) {
	rooms, perr := s.rooms()
	if perr != nil {
		return perr, true
	}
	posted, _, _, perr := s.inject(ctx, rooms, member, protocol.RunInjectParams{RunID: string(q.RunID), Message: text, IdempotencyKey: needsInputPromptKey(q)})
	if perr != nil {
		if perr.Code == protocol.CodeInternal {
			perr.Message += fmt.Sprintf("; the answer may have reached the session, so question %s stays answered: check the session before sending it again", q.ID)
			return perr, false
		}
		return perr, true
	}
	perr = needsInputReceipt(q, posted.Receipt, posted.Message.ID, posted.Message.Failure)
	return perr, posted.Receipt == string(collab.ReceiptNotSent)
}

// needsInputPromptKey is the idempotency key of the prompt that carries
// the answer q closed with.
func needsInputPromptKey(q *store.Question) string {
	return fmt.Sprintf("question:%s:%d", q.ID, q.ClosedAt.UnixNano())
}

// needsInputReceipt is the refusal for an answer to q whose prompt,
// room message id, has receipt; nil when it was sent.
func needsInputReceipt(q *store.Question, receipt, id string, failure *protocol.RoomMessageFailure) *protocol.Error {
	why := ""
	if failure != nil {
		why = failure.Code + ": " + failure.Message
	}
	switch receipt {
	case string(collab.ReceiptNotSent):
		return &protocol.Error{Code: protocol.CodeUnavailable, Message: fmt.Sprintf(
			"%s: the answer did not reach session %s: %s", protocol.MethodQuestionAnswer, q.RunID, cmp.Or(why, "it was not sent"))}
	case string(collab.ReceiptUncertain):
		return &protocol.Error{Code: protocol.CodeUnavailable, Message: fmt.Sprintf(
			"%s: the answer may have reached session %s, so question %s stays answered: its delivery, room message %s, is uncertain (%s); check the session before sending it again",
			protocol.MethodQuestionAnswer, q.RunID, q.ID, id, cmp.Or(why, "no failure recorded"))}
	}
	return nil
}

// admitRecipient runs act for the question's recipient: the member in
// control of run while one is, else run's current owner, who must still
// have Steer. It holds authorizationMu, which a handoff takes, and the
// run's control admission lock, so neither changes before act lands.
func (s *Server) admitRecipient(ctx context.Context, member domain.MemberID, run domain.RunID, method string, act func() error) error {
	entered := false
	admitted := func(holder control.Snapshot, held bool) error {
		entered = true
		if perr := s.transcriptRefusal(ctx, member, run); perr != nil {
			return perr
		}
		if held && holder.MemberID != member {
			return s.controlRefusal(ctx, &controlHeldError{holder: holder.MemberID}, method, run, "the question is theirs to answer")
		}
		if !held {
			r, err := s.cfg.Store.GetRun(ctx, run)
			if err != nil {
				return err
			}
			if r.MemberID != member {
				name := string(r.MemberID)
				if owner, getErr := s.cfg.Store.GetMember(ctx, r.MemberID); getErr == nil {
					name = owner.DisplayName
				}
				return &protocol.Error{Code: protocol.CodeDenied, Message: fmt.Sprintf(
					"%s: session %s belongs to %s and nobody controls it, so its questions are theirs to answer; ask them, or take control in the dashboard", method, run, name)}
			}
		}
		if err := checkSteer(ctx, s.cfg.Store, member, run); err != nil {
			return err
		}
		return act()
	}
	try := func() error {
		if err := s.authorizationMu.LockContext(ctx); err != nil {
			return err
		}
		defer s.authorizationMu.Unlock()
		if s.cfg.Control == nil {
			return admitted(control.Snapshot{}, false)
		}
		return s.cfg.Control.TryAdmitSnapshot(string(run), admitted)
	}
	for {
		err := try()
		if entered || !errors.Is(err, control.ErrAdmissionBusy) {
			return err
		}
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-time.After(recheckPause):
		}
	}
}

// questionChangeError is the caller's error for err from changing q: nil
// when it took effect; after is q as the change left it.
func (s *Server) questionChangeError(ctx context.Context, method string, q, after *store.Question, err error) *protocol.Error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, store.ErrUnknownOption), errors.Is(err, store.ErrAnswerTooLong), errors.Is(err, store.ErrQuestionVersionRequired):
		return invalidParams(err.Error())
	case errors.Is(err, store.ErrQuestionChanged) && after != nil:
		data, _ := json.Marshal(protocol.QuestionRefusal{Reason: protocol.ErrorReasonVersionChanged, Version: after.Version, State: after.State})
		return &protocol.Error{Code: protocol.CodeConflict, Data: data, Message: fmt.Sprintf(
			"%s: question %s changed: it is at version %d now; review it again and answer that version", method, q.ID, after.Version)}
	case errors.Is(err, store.ErrAnswerKeyConflict):
		return &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf(
			"%s: idempotency_key already answered question %s with another answer; use a new key for a new answer", method, q.ID)}
	case errors.Is(err, store.ErrQuestionsOff):
		return &protocol.Error{Code: protocol.CodeUnavailable, Message: fmt.Sprintf(
			"%s: workspace %s has the questions setting off (a workspace admin turns it on with `cloudfield workspace settings --questions on`)", method, q.WorkspaceID)}
	case errors.Is(err, store.ErrQuestionRunLive):
		return &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf(
			"%s: session %s is live, so question %s may still be answered; answer it instead", method, q.RunID, q.ID)}
	case errors.Is(err, store.ErrQuestionReaderChanged):
		return &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf(
			"Nothing was run: the session that reads an answer to question %s changed after the card was made; ask again for a new card", q.ID)}
	case errors.Is(err, store.ErrQuestionNoReader):
		return &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf(
			"%s: session %s ended and no session it reports to is live, so nothing would read an answer to question %s; launch a follow-up session with your answer, or dismiss the question", method, q.RunID, q.ID)}
	case errors.Is(err, store.ErrQuestionClosed) && after != nil:
		return s.questionClosed(ctx, after)
	case errors.Is(err, store.ErrNotFound), errors.Is(err, permissions.ErrNoAccess):
		return unknownQuestion(method, q.ID)
	case errors.Is(err, permissions.ErrDenied):
		return checkError(method, err)
	}
	return acpError(err)
}

// questionDismiss is question.dismiss: a person closes an open question of
// a session that ended, which nothing will answer.
func (s *Server) questionDismiss(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	const method = protocol.MethodQuestionDismiss
	p, perr := decodeParams[protocol.QuestionDismissParams](raw)
	if perr != nil {
		return nil, perr
	}
	q, perr := s.question(ctx, method, p.QuestionID)
	if perr != nil {
		return nil, perr
	}
	if q.InPerson && fromAssistant(ctx) {
		return nil, &protocol.Error{Code: protocol.CodeDenied, Message: method + ": question " + q.ID + " is for a person, so the Assistant cannot dismiss it, even on a card; open it in Needs you"}
	}
	svc, perr := s.questionService()
	if perr != nil {
		return nil, perr
	}
	var dismissed *store.Question
	var err error
	act := func() error {
		dismissed, err = svc.DismissQuestion(ctx, q.ID, member, connDevice(ctx))
		return err
	}
	err = s.admitRecipient(ctx, member, q.RunID, method, act)
	if perr = s.questionChangeError(ctx, method, q, dismissed, err); perr != nil {
		return nil, perr
	}
	return protocol.QuestionAnswerResult{State: dismissed.State}, nil
}

// questionClosed refuses an answer that lost to an earlier change of q.
func (s *Server) questionClosed(ctx context.Context, q *store.Question) *protocol.Error {
	msg := fmt.Sprintf("question %s is already %s", q.ID, q.State)
	refusal := protocol.QuestionRefusal{Reason: protocol.ErrorReasonAlreadyAnswered, Version: q.Version, State: q.State,
		AnsweredBy: string(q.AnsweredBy), AnsweredThrough: q.AnsweredThrough}
	if q.ClosedAt != nil {
		msg += " since " + q.ClosedAt.UTC().Format("2006-01-02 15:04 UTC")
		refusal.ClosedAt = q.ClosedAt.UTC().Format(time.RFC3339)
	}
	if q.AnsweredBy != "" {
		name := string(q.AnsweredBy)
		if m, err := s.cfg.Store.GetMember(ctx, q.AnsweredBy); err == nil {
			name = m.DisplayName
		}
		refusal.AnsweredByName = name
		msg += " by " + name
		if q.AnsweredThrough != "" {
			msg += " through " + q.AnsweredThrough
		}
	}
	switch q.State {
	case protocol.QuestionDefaulted:
		if run, err := s.cfg.Store.GetRun(ctx, q.RunID); err == nil && !run.Status.Terminal() {
			msg = fmt.Sprintf("question %s took its default", q.ID)
			if q.ClosedAt != nil {
				msg += " at " + q.ClosedAt.UTC().Format("2006-01-02 15:04:05 UTC")
			}
			msg += "; answering again sends your answer to the session as a late answer"
		} else {
			msg += " and its session has ended, so the default stands"
		}
	case protocol.QuestionSuperseded:
		msg += ": the session reported again, or a prompt sent to it took its place"
	case protocol.QuestionWithdrawn:
		msg += ": the session withdrew it"
	}
	if q.State != protocol.QuestionAnswered && q.State != protocol.QuestionAnsweredLate {
		return &protocol.Error{Code: protocol.CodeConflict, Message: msg}
	}
	data, _ := json.Marshal(refusal)
	return &protocol.Error{Code: protocol.CodeConflict, Message: msg, Data: data}
}

// QuestionAnswerScopes are the connector scopes, any one of which lets a
// connector answer q: write for one a needs-input report asked, as for
// that report today, control for any other blocking one, as for a
// permission request.
func QuestionAnswerScopes(q *store.Question) []string {
	if q.Source != store.QuestionFromNeedsInput && q.Urgency == protocol.QuestionUrgencyBlocking {
		return slices.Clone(scopeControl)
	}
	return slices.Clone(scopeWrite)
}

// connectorQuestionRefusal refuses a connector's answer to an in-person
// question, and to a question it lacks the scope for (QuestionAnswerScopes).
// It names the connector in a's Through.
func (s *Server) connectorQuestionRefusal(ctx context.Context, q *store.Question, a *store.QuestionAnswer) *protocol.Error {
	id, ok := ctx.Value(connIdentityKey{}).(connIdentity)
	if !ok || id.connector == "" {
		return nil
	}
	a.Through = ConnectorLabel(id.connectorClient, id.connector)
	return scopeRefusal(id, protocol.MethodQuestionAnswer, QuestionAnswerScopes(q))
}

// notAPerson names the connector or the Assistant the call behind ctx
// comes from, "" for a person's own client.
func notAPerson(ctx context.Context) string {
	if id, ok := ctx.Value(connIdentityKey{}).(connIdentity); ok && id.connector != "" {
		return ConnectorLabel(id.connectorClient, id.connector)
	}
	if fromAssistant(ctx) {
		return "the Assistant"
	}
	return ""
}

// personAnswersRefusal refuses an answer from caller, a connector or the
// Assistant, to a question only a person answers: one with pictures, in a
// group, or marked in_person. Scopes, grants and always-allow do not
// change it.
func personAnswersRefusal(caller string, q *store.Question) *protocol.Error {
	if caller == "" {
		return nil
	}
	var why string
	switch {
	case q.InPerson:
		why = "is marked for a person"
	case q.GroupID != "":
		why = "is part of a group"
	case slices.ContainsFunc(q.Options, func(o store.QuestionOption) bool { return len(o.Pictures) > 0 }):
		why = "has pictures"
	default:
		return nil
	}
	return &protocol.Error{Code: protocol.CodeDenied, Message: fmt.Sprintf(
		"%s: question %s %s, so only a person answers it, on their own signed-in device; %s cannot answer it. "+
			"Answer it under Needs you in the Cloudfield dashboard, or with `cloudfield answer`",
		protocol.MethodQuestionAnswer, q.ID, why, caller)}
}

// connDevice is the device the call behind ctx came from, "" when the
// connection names none.
func connDevice(ctx context.Context) domain.DeviceID {
	id, _ := ctx.Value(connIdentityKey{}).(connIdentity)
	return id.device
}

// promptAnswersInput marks run's open needs-input questions filed by the
// time the prompt was posted superseded once it reached the session, in a
// workspace with the questions setting on: the prompt was the input they
// waited on, so an answer from a page that still shows one is refused, and
// it no longer counts toward the cap. A question filed during delivery is
// the agent's reply to the prompt, and stays.
func (s *Server) promptAnswersInput(ctx context.Context, run *domain.Run, posted time.Time) *protocol.Error {
	svc := s.cfg.Services.Questions
	if svc == nil {
		return nil
	}
	ws, err := s.cfg.Store.GetWorkspace(ctx, run.WorkspaceID)
	if err != nil {
		return rpcError(fmt.Errorf("the prompt reached session %s; read its workspace to settle its needs-input question: %w", run.ID, err))
	}
	if !ws.Questions {
		return nil
	}
	if err = svc.SupersedeNeedsInput(ctx, run.ID, posted); err != nil {
		return rpcError(fmt.Errorf("the prompt reached session %s; settle its needs-input question: %w", run.ID, err))
	}
	return nil
}
