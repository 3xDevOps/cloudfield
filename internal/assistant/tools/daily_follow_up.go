package tools

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/secretscreen"
)

func init() {
	for method, d := range map[string]struct {
		shape     secretscreen.Shape
		summarize summarizer
		facts     factReader
	}{
		protocol.MethodQuestionDismiss: {secretscreen.Shape{Params: protocol.QuestionDismissParams{}, Fields: []string{"state"}},
			(*Server).summarizeDailyDismiss, (*Server).dismissFacts},
		protocol.MethodRunSideAsk: {secretscreen.Shape{Params: protocol.RunSideAskParams{}, Fields: []string{"side_question.id", "side_question.run_id", "side_question.state"}},
			(*Server).summarizeDailySideAsk, (*Server).sideAskFacts},
		protocol.MethodRunRoomResolve: {secretscreen.Shape{Params: protocol.RunRoomResolveParams{}, Fields: []string{"message.id", "message.resolution"}},
			(*Server).summarizeDailyResolve, (*Server).roomFacts},
		protocol.MethodRunRoomTakeBack: {secretscreen.Shape{Params: protocol.RunRoomTakeBackParams{}, Fields: []string{"message.id"}},
			(*Server).summarizeDailyTakeBack, (*Server).roomFacts},
	} {
		accessTiers[method], fields[method], dailyMethods[method] = tierConfirmed, d.shape, true
		actSummaries[method], dailyFacts[method] = d.summarize, d.facts
	}
}

// summarizeDailyDismiss is question.dismiss's card: the whole question of
// an ended session.
func (s *Server) summarizeDailyDismiss(ctx context.Context, req protocol.Request, c *protocol.AssistantConfirmation) *protocol.Error {
	it, rpcErr := s.askItem(ctx, req)
	if rpcErr != nil {
		return rpcErr
	}
	if it.Question.InPerson {
		return &protocol.Error{Code: protocol.CodeDenied, Message: personOnly(req.Method, "dismiss", it.Question.ID)}
	}
	run, rpcErr := s.ownedRun(ctx, it.RunID, c)
	if rpcErr != nil {
		return rpcErr
	}
	return s.dailyCard(ctx, req, c, protocol.DailyCard{Title: truncate("Dismiss " + runCardLabel(run) + "'s question"),
		Target: protocol.DailyTarget{Kind: protocol.DailyTargetQuestion, ID: it.Question.ID, Label: runCardLabel(run)},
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
	return s.dailyCard(ctx, req, c, protocol.DailyCard{Title: truncate("Ask " + runCardLabel(run) + " a side question"),
		Target: protocol.DailyTarget{Kind: protocol.DailyTargetRun, ID: run.ID, Label: runCardLabel(run)},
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

// summarizeDailyResolve is run.room.resolve's card: the message whole, who
// wrote it and the session it is on, named when it is a teammate's.
func (s *Server) summarizeDailyResolve(ctx context.Context, req protocol.Request, c *protocol.AssistantConfirmation) *protocol.Error {
	p, err := protocol.DecodeParams[protocol.RunRoomResolveParams](req.Params)
	if err != nil || p.MessageID == "" || p.Outcome != protocol.RoomResolutionDone && p.Outcome != protocol.RoomResolutionDeleted {
		return &protocol.Error{Code: protocol.CodeInvalidParams, Message: req.Method + `: message_id and an outcome of "done" or "deleted" are required`}
	}
	msg, run, rpcErr := s.roomMessage(ctx, p.MessageID, c)
	if rpcErr != nil {
		return rpcErr
	}
	return s.dailyCard(ctx, req, c, protocol.DailyCard{Title: "Mark message resolved: " + string(p.Outcome),
		Target: protocol.DailyTarget{Kind: protocol.DailyTargetRun, ID: run.ID, Label: runCardLabel(run)},
		Lines:  []protocol.DailyLine{{Label: "By", Value: messageAuthor(msg)}, {Label: "Outcome", Value: string(p.Outcome)}},
		Body:   &protocol.DailyBody{Kind: protocol.DailyBodyText, Label: "Message", Text: msg.Body}, Confirm: "Mark resolved"})
}

// summarizeDailyTakeBack is run.room.take_back's card: the member's own
// message whole and the session it is on.
func (s *Server) summarizeDailyTakeBack(ctx context.Context, req protocol.Request, c *protocol.AssistantConfirmation) *protocol.Error {
	p, err := protocol.DecodeParams[protocol.RunRoomTakeBackParams](req.Params)
	if err != nil || p.MessageID == "" {
		return &protocol.Error{Code: protocol.CodeInvalidParams, Message: req.Method + ": message_id is required"}
	}
	msg, run, rpcErr := s.roomMessage(ctx, p.MessageID, c)
	if rpcErr != nil {
		return rpcErr
	}
	if msg.ActorID != s.Member {
		return &protocol.Error{Code: protocol.CodeDenied, Message: fmt.Sprintf("%s: message %s is %s's; only its author takes it back", req.Method, msg.ID, messageAuthor(msg))}
	}
	return s.dailyCard(ctx, req, c, protocol.DailyCard{Title: "Take back your message",
		Target: protocol.DailyTarget{Kind: protocol.DailyTargetRun, ID: run.ID, Label: runCardLabel(run)},
		Body:   &protocol.DailyBody{Kind: protocol.DailyBodyText, Label: "Message", Text: msg.Body}, Confirm: "Take back"})
}

// roomMessage reads message id whole and the session it is on.
func (s *Server) roomMessage(ctx context.Context, id string, c *protocol.AssistantConfirmation) (protocol.RoomMessage, protocol.Run, *protocol.Error) {
	var got protocol.DailyRoomMessageResult
	if rpcErr := s.call(ctx, protocol.MethodDailyRoomMessage, protocol.DailyRoomMessageParams{MessageID: id}, &got); rpcErr != nil {
		return protocol.RoomMessage{}, protocol.Run{}, rpcErr
	}
	run, rpcErr := s.ownedRun(ctx, got.Message.RunID, c)
	return got.Message, run, rpcErr
}

// roomFacts are what a room card acts on: the message's author, its text and
// whether it is resolved.
func (s *Server) roomFacts(ctx context.Context, params json.RawMessage) ([]protocol.DailyFact, *protocol.Error) {
	p, err := protocol.DecodeParams[protocol.RunRoomTakeBackParams](params)
	if err != nil || p.MessageID == "" {
		return nil, &protocol.Error{Code: protocol.CodeInvalidParams, Message: "message_id is required"}
	}
	var got protocol.DailyRoomMessageResult
	if rpcErr := s.call(ctx, protocol.MethodDailyRoomMessage, protocol.DailyRoomMessageParams(p), &got); rpcErr != nil {
		return nil, rpcErr
	}
	m := got.Message
	text := sha256.Sum256([]byte(m.Body))
	return []protocol.DailyFact{{Name: "message_author", Label: "By", Value: m.ActorID},
		{Name: "message_text", Label: "Message", Value: hex.EncodeToString(text[:8])},
		{Name: "message_resolution", Label: "Resolved", Value: cmp.Or(string(m.Resolution), "no")}}, nil
}

func messageAuthor(m protocol.RoomMessage) string {
	return truncate(cmp.Or(m.ActorDisplayName, m.ActorID))
}

// runCardLabel is run's name on one short line, for a card's title and
// target.
func runCardLabel(run protocol.Run) string {
	return cardLabel(firstLine(runLabel(run)))
}
