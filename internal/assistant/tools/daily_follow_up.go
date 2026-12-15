package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/secretscreen"
)

func init() {
	for method, d := range map[string]struct {
		shape     secretscreen.Shape
		summarize summarizer
		facts     factReader
	}{
		protocol.MethodRunReview: {secretscreen.Shape{Params: protocol.RunReviewParams{}, Fields: []string{"run.id", "run.status", "run.review"}},
			(*Server).summarizeDailyReview, (*Server).reviewFacts},
		protocol.MethodQuestionDismiss: {secretscreen.Shape{Params: protocol.QuestionDismissParams{}, Fields: []string{"state"}},
			(*Server).summarizeDailyDismiss, (*Server).dismissFacts},
		protocol.MethodRunSideAsk: {secretscreen.Shape{Params: protocol.RunSideAskParams{}, Fields: []string{"side_question.id", "side_question.run_id", "side_question.state"}},
			(*Server).summarizeDailySideAsk, (*Server).sideAskFacts},
		protocol.MethodRunRoomResolve: {secretscreen.Shape{Params: protocol.RunRoomResolveParams{}, Fields: []string{"message.id", "message.resolution"}},
			(*Server).summarizeDailyResolve, noFacts},
		protocol.MethodRunRoomTakeBack: {secretscreen.Shape{Params: protocol.RunRoomTakeBackParams{}, Fields: []string{"message.id"}},
			(*Server).summarizeDailyTakeBack, noFacts},
	} {
		accessTiers[method], fields[method], dailyMethods[method] = tierConfirmed, d.shape, true
		actSummaries[method], dailyFacts[method] = d.summarize, d.facts
	}
}

func noFacts(*Server, context.Context, json.RawMessage) ([]protocol.DailyFact, *protocol.Error) {
	return []protocol.DailyFact{}, nil
}

var reviewWords = map[string]string{protocol.RunReviewComplete: "complete", protocol.RunReviewLater: "later", protocol.RunReviewNotYet: "not yet"}

// summarizeDailyReview is run.review's card. complete closes the session,
// so its card is refused unless the session's reported success awaits
// review, and lists the close warnings it reads; the server checks both
// again when it runs.
func (s *Server) summarizeDailyReview(ctx context.Context, req protocol.Request, c *protocol.AssistantConfirmation) *protocol.Error {
	p, err := protocol.DecodeParams[protocol.RunReviewParams](req.Params)
	word, known := reviewWords[p.Action]
	if err != nil || p.RunID == "" || !known {
		return &protocol.Error{Code: protocol.CodeInvalidParams, Message: req.Method + `: run_id and an action of "complete", "later" or "not-yet" are required`}
	}
	run, rpcErr := s.ownedRun(ctx, p.RunID, c)
	if rpcErr != nil {
		return rpcErr
	}
	if p.Action == protocol.RunReviewComplete && run.Review != string(domain.ReviewReady) {
		return &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf(
			"%s complete: session %s has no reported success awaiting review (review %q); the Assistant closes only a session that does", req.Method, run.ID, run.Review)}
	}
	return s.dailyCard(ctx, req, c, protocol.DailyCard{Title: truncate("Mark " + runLabel(run) + " reviewed: " + word),
		Target: protocol.DailyTarget{Kind: protocol.DailyTargetRun, ID: run.ID, Label: truncate(runLabel(run))},
		Lines:  []protocol.DailyLine{{Label: "Review", Value: word}}, Confirm: "Mark reviewed"})
}

// reviewFacts are the session's review state and, for complete, its close
// warnings.
func (s *Server) reviewFacts(ctx context.Context, params json.RawMessage) ([]protocol.DailyFact, *protocol.Error) {
	p, err := protocol.DecodeParams[protocol.RunReviewParams](params)
	if err != nil {
		return nil, &protocol.Error{Code: protocol.CodeInvalidParams, Message: protocol.MethodRunReview + ": " + err.Error()}
	}
	raw, _ := json.Marshal(protocol.RunIDParams{RunID: p.RunID})
	run, rpcErr := s.getRun(ctx, raw)
	if rpcErr != nil {
		return nil, rpcErr
	}
	facts := []protocol.DailyFact{{Name: "review", Label: "Review state", Value: run.Review}}
	if p.Action != protocol.RunReviewComplete {
		return facts, nil
	}
	var check protocol.RunCloseCheckResult
	if rpcErr := s.call(ctx, protocol.MethodRunCloseCheck, protocol.RunCloseCheckParams{RunIDs: []string{p.RunID}, Outcome: string(domain.RunCompleted)}, &check); rpcErr != nil {
		return nil, rpcErr
	}
	var warnings []string
	for _, r := range check.Runs {
		if r.Error != nil {
			return nil, r.Error
		}
		for _, w := range r.Warnings {
			warnings = append(warnings, w.Detail)
		}
	}
	value := "none"
	if len(warnings) > 0 {
		value = strings.Join(warnings, "\n")
	}
	return append(facts, protocol.DailyFact{Name: "close_warnings", Label: "Close warnings", Value: value}), nil
}

// summarizeDailyDismiss is question.dismiss's card: the whole question of
// an ended session.
func (s *Server) summarizeDailyDismiss(ctx context.Context, req protocol.Request, c *protocol.AssistantConfirmation) *protocol.Error {
	it, rpcErr := s.askItem(ctx, req)
	if rpcErr != nil {
		return rpcErr
	}
	run, rpcErr := s.ownedRun(ctx, it.RunID, c)
	if rpcErr != nil {
		return rpcErr
	}
	return s.dailyCard(ctx, req, c, protocol.DailyCard{Title: truncate("Dismiss " + runLabel(run) + "'s question"),
		Target: protocol.DailyTarget{Kind: protocol.DailyTargetQuestion, ID: it.Question.ID, Label: truncate(runLabel(run))},
		Lines:  []protocol.DailyLine{{Label: "Question", Value: it.Question.Text}}, Confirm: "Dismiss question"})
}

func (s *Server) dismissFacts(ctx context.Context, params json.RawMessage) ([]protocol.DailyFact, *protocol.Error) {
	it, rpcErr := s.askItem(ctx, protocol.Request{Method: protocol.MethodQuestionDismiss, Params: params})
	if rpcErr != nil {
		return nil, rpcErr
	}
	return []protocol.DailyFact{{Name: "question_state", Label: "Question", Value: it.Question.State}}, nil
}

// askItem is the Needs you item of the question params name.
func (s *Server) askItem(ctx context.Context, req protocol.Request) (protocol.AttentionItem, *protocol.Error) {
	p, err := protocol.DecodeParams[protocol.QuestionDismissParams](req.Params)
	if err != nil || p.QuestionID == "" {
		return protocol.AttentionItem{}, &protocol.Error{Code: protocol.CodeInvalidParams, Message: req.Method + ": question_id is required"}
	}
	var res protocol.AttentionListResult
	if rpcErr := s.call(ctx, protocol.MethodAttentionList, protocol.AttentionListParams{}, &res); rpcErr != nil {
		return protocol.AttentionItem{}, rpcErr
	}
	for _, it := range res.Items {
		if it.Kind == protocol.AttentionKindAsk && it.Question != nil && it.Question.ID == p.QuestionID {
			return it, nil
		}
	}
	return protocol.AttentionItem{}, &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("%s: question %s is not open in Needs you", req.Method, p.QuestionID)}
}

// summarizeDailySideAsk is run.side.ask's card: the whole question, asked
// of the session's own agent on the session's account.
func (s *Server) summarizeDailySideAsk(ctx context.Context, req protocol.Request, c *protocol.AssistantConfirmation) *protocol.Error {
	p, err := protocol.DecodeParams[protocol.RunSideAskParams](req.Params)
	if err != nil || p.RunID == "" {
		return &protocol.Error{Code: protocol.CodeInvalidParams, Message: req.Method + ": run_id is required"}
	}
	if p.UseAssistant {
		return &protocol.Error{Code: protocol.CodeDenied, Message: req.Method + ": use_assistant is not accepted from the Assistant"}
	}
	run, rpcErr := s.ownedRun(ctx, p.RunID, c)
	if rpcErr != nil {
		return rpcErr
	}
	return s.dailyCard(ctx, req, c, protocol.DailyCard{Title: truncate("Ask " + runLabel(run) + " a side question"),
		Target: protocol.DailyTarget{Kind: protocol.DailyTargetRun, ID: run.ID, Label: truncate(runLabel(run))},
		Lines:  []protocol.DailyLine{{Label: "Account", Value: "Uses the session's account"}},
		Body:   &protocol.DailyBody{Kind: protocol.DailyBodyText, Label: "Question", Text: p.Question}, Confirm: "Ask"})
}

func (s *Server) sideAskFacts(ctx context.Context, params json.RawMessage) ([]protocol.DailyFact, *protocol.Error) {
	p, err := protocol.DecodeParams[protocol.RunSideAskParams](params)
	if err != nil {
		return nil, &protocol.Error{Code: protocol.CodeInvalidParams, Message: protocol.MethodRunSideAsk + ": " + err.Error()}
	}
	raw, _ := json.Marshal(protocol.RunIDParams{RunID: p.RunID})
	run, rpcErr := s.getRun(ctx, raw)
	if rpcErr != nil {
		return nil, rpcErr
	}
	return []protocol.DailyFact{{Name: "owner", Label: "Session owner", Value: run.MemberID}}, nil
}

// summarizeDailyResolve is run.room.resolve's card.
func (s *Server) summarizeDailyResolve(ctx context.Context, req protocol.Request, c *protocol.AssistantConfirmation) *protocol.Error {
	p, err := protocol.DecodeParams[protocol.RunRoomResolveParams](req.Params)
	if err != nil || p.MessageID == "" || p.Outcome != protocol.RoomResolutionDone && p.Outcome != protocol.RoomResolutionDeleted {
		return &protocol.Error{Code: protocol.CodeInvalidParams, Message: req.Method + `: message_id and an outcome of "done" or "deleted" are required`}
	}
	return s.dailyCard(ctx, req, c, protocol.DailyCard{Title: "Mark message resolved: " + string(p.Outcome),
		Target: protocol.DailyTarget{Label: "message " + truncate(p.MessageID)},
		Lines:  []protocol.DailyLine{{Label: "Message", Value: p.MessageID}, {Label: "Outcome", Value: string(p.Outcome)}}, Confirm: "Mark resolved"})
}

// summarizeDailyTakeBack is run.room.take_back's card: the server takes
// back only a message the member posted.
func (s *Server) summarizeDailyTakeBack(ctx context.Context, req protocol.Request, c *protocol.AssistantConfirmation) *protocol.Error {
	p, err := protocol.DecodeParams[protocol.RunRoomTakeBackParams](req.Params)
	if err != nil || p.MessageID == "" {
		return &protocol.Error{Code: protocol.CodeInvalidParams, Message: req.Method + ": message_id is required"}
	}
	return s.dailyCard(ctx, req, c, protocol.DailyCard{Title: "Take back your message",
		Target: protocol.DailyTarget{Label: "message " + truncate(p.MessageID)},
		Lines:  []protocol.DailyLine{{Label: "Message", Value: p.MessageID}}, Confirm: "Take back"})
}
