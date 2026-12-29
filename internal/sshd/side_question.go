package sshd

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// sideQuestionHistory is how many earlier answered side questions the agent
// is given with the next, as Claude Code's /btw gives it.
const sideQuestionHistory = 20

func init() {
	registerGuarded(protocol.MethodRunSideAsk, permissions.Steer, runTarget, (*Server).runSideAsk)
	registerGuarded(protocol.MethodRunSideList, permissions.View, runTarget, (*Server).runSideList)
}

func (s *Server) sideQuestionStore() (store.SideQuestionStore, *protocol.Error) {
	sides, ok := s.cfg.Store.(store.SideQuestionStore)
	if !ok {
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: "this server keeps no side questions"}
	}
	return sides, nil
}

// runSideAsk stores the question pending and answers it after it returns:
// the answer takes seconds, longer than a call may wait. A repeat under its
// key answers with the stored side question, read as runSideList reads it.
func (s *Server) runSideAsk(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.RunSideAskParams](raw)
	if perr != nil {
		return nil, perr
	}
	switch {
	case strings.TrimSpace(p.Question) == "":
		return nil, invalidParams("question is required")
	case len(p.Question)+len(p.Selection) > protocol.SideQuestionMaxBytes:
		return nil, invalidParams(fmt.Sprintf("question is longer than %d bytes", protocol.SideQuestionMaxBytes))
	case p.IdempotencyKey == "":
		return nil, invalidParams("idempotency_key is required")
	case len(p.IdempotencyKey) > protocol.CollaborationMaxIdempotencyKeyBytes:
		return nil, invalidParams("idempotency_key is too long")
	case p.UseAssistant && fromAssistant(ctx):
		return nil, &protocol.Error{Code: protocol.CodeDenied, Message: protocol.MethodRunSideAsk + ": use_assistant is not accepted from the Assistant"}
	case p.Selection != "" && fromAssistant(ctx):
		return nil, &protocol.Error{Code: protocol.CodeDenied, Message: protocol.MethodRunSideAsk + ": selection is not accepted from the Assistant"}
	}
	sides, perr := s.sideQuestionStore()
	if perr != nil {
		return nil, perr
	}
	run, err := s.cfg.Store.GetRun(ctx, domain.RunID(p.RunID))
	if err != nil {
		return nil, rpcError(err)
	}
	profile, shipped := harness.Lookup(run.Harness)
	if run.Mode != domain.LaunchACP && run.Mode != domain.LaunchTUI {
		return nil, &protocol.Error{Code: protocol.CodeInvalidState, Message: cmp.Or(profile.Label(), run.Harness) + " cannot answer side questions"}
	}
	native := shipped && len(profile.SideQuestionArgs) > 0 && !s.cfg.Runs.AgentOverridden(run.Harness)
	if p.UseAssistant == native {
		return nil, &protocol.Error{Code: protocol.CodeInvalidState, Message: "The side question needs a different answering agent. Reload the session and try again."}
	}
	if p.IncludeActivity && (!p.UseAssistant || run.Mode != domain.LaunchACP) {
		return nil, invalidParams("include_activity requires an Enhanced question to your Assistant")
	}
	if p.UseAssistant {
		if perr = s.requireIn(ctx, member, permissions.Launch, "", protocol.MethodRunSideAsk); perr != nil {
			return nil, perr
		}
		settings, settingsErr := s.cfg.Store.AssistantSettings(ctx, member)
		if settingsErr != nil {
			return nil, rpcError(settingsErr)
		}
		if settings.Off {
			return nil, &protocol.Error{Code: protocol.CodeInvalidState, Message: "side questions are turned off for this account"}
		}
	}
	q := &store.SideQuestion{RunID: run.ID, AskerMemberID: member, Conversation: run.HarnessSessionID, Question: p.Question, Selection: p.Selection, IdempotencyKey: p.IdempotencyKey}
	created, err := sides.CreateSideQuestion(ctx, q)
	switch {
	case errors.Is(err, store.ErrSideQuestionBusy):
		return nil, &protocol.Error{Code: protocol.CodeConflict, Message: "A side question is still being answered."}
	case errors.Is(err, store.ErrSideQuestionKeyInUse):
		return nil, &protocol.Error{Code: protocol.CodeConflict, Message: protocol.MethodRunSideAsk + ": this idempotency key is in use on this session; send a new key"}
	}
	if err != nil {
		return nil, rpcError(err)
	}
	if created {
		s.publishSideQuestion(ctx, q)
		if s.beginHandler() {
			go s.answerSideQuestion(sides, q, run, p)
		}
	}
	reads := s.cfg.Carry.Reads(carryViewer(ctx, member))
	return protocol.RunSideAskResult{SideQuestion: sideQuestionWire(ctx, reads, q)}, nil
}

// answerSideQuestion asks the agent q and stores its answer, or the error
// it failed with. One a shutdown cuts off stays pending: the next start
// fails it.
func (s *Server) answerSideQuestion(sides store.SideQuestionStore, q *store.SideQuestion, run *domain.Run, p protocol.RunSideAskParams) {
	defer s.wg.Done()
	ctx := s.authCtx()
	answered, err := sides.SideQuestions(ctx, q.RunID, store.SideQuestionAnswered, sideQuestionHistory)
	var answer string
	if err == nil {
		var reads *carry.Reads
		if p.UseAssistant {
			reads = s.cfg.Carry.Reads(carry.Viewer{Member: q.AskerMemberID})
		}
		var history []scheduler.SideExchange
		for _, a := range answered {
			if a.Conversation == q.Conversation {
				exchange := scheduler.SideExchange{Question: sideQuestionText(ctx, reads, a), Response: a.Answer}
				if run.Mode == domain.LaunchTUI {
					exchange.AskedAt = a.CreatedAt
				}
				history = append(history, exchange)
			}
		}
		req := scheduler.SideQuestionRequest{Mode: run.Mode, Harness: run.Harness, Conversation: q.Conversation, Question: sideQuestionText(ctx, reads, q), History: history, Reads: reads}
		if p.UseAssistant {
			req.IncludeActivity = p.IncludeActivity
			req.Assistant = func(ctx context.Context, prompt []byte) (string, error) {
				if checkErr := checkSteer(ctx, s.cfg.Store, q.AskerMemberID, q.RunID); checkErr != nil {
					return "", checkErr
				}
				svc, ok := s.cfg.Services.Assistant.(interface {
					AnswerSideQuestion(context.Context, domain.MemberID, []byte) (string, error)
				})
				if !ok {
					return "", errors.New("the Assistant is unavailable on this server")
				}
				return svc.AnswerSideQuestion(ctx, q.AskerMemberID, prompt)
			}
		}
		answer, err = s.cfg.Runs.AskSideQuestion(ctx, q.RunID, req)
	}
	if ctx.Err() != nil {
		return
	}
	failure := ""
	if err != nil {
		failure = err.Error()
	}
	finished, err := sides.FinishSideQuestion(ctx, q.ID, answer, failure)
	if err != nil {
		slog.Warn("sshd: store the answer to a side question", "run", q.RunID, "question", q.ID, "error", err)
		return
	}
	s.publishSideQuestion(ctx, finished)
}

// publishSideQuestion has the session's viewers read its side questions
// again. q is already stored, so a failed publish is logged, not returned.
func (s *Server) publishSideQuestion(ctx context.Context, q *store.SideQuestion) {
	if _, err := s.cfg.Bus.Publish(ctx, events.Event{WorkspaceID: q.WorkspaceID, RunID: q.RunID,
		Payload: events.RunSideQuestionPayload{ID: q.ID, State: q.State}}); err != nil {
		slog.Warn("sshd: publish run.side_question", "run", q.RunID, "question", q.ID, "error", err)
	}
}

// runSideList lists the session's side questions; a caller's agent reads
// an answer or error of a carried session as Reads reads what it wrote.
func (s *Server) runSideList(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.RunIDParams](raw)
	if perr != nil {
		return nil, perr
	}
	sides, perr := s.sideQuestionStore()
	if perr != nil {
		return nil, perr
	}
	list, err := sides.SideQuestions(ctx, domain.RunID(p.RunID), "", protocol.SideQuestionListMax)
	if err != nil {
		return nil, rpcError(err)
	}
	reads := s.cfg.Carry.Reads(carryViewer(ctx, member))
	out := make([]protocol.SideQuestion, len(list))
	for i, q := range list {
		out[i] = sideQuestionWire(ctx, reads, q)
	}
	return protocol.RunSideListResult{SideQuestions: out}, nil
}

func sideQuestionText(ctx context.Context, reads *carry.Reads, q *store.SideQuestion) string {
	if q.Selection == "" {
		return q.Question
	}
	selection, _ := reads.Text(ctx, q.RunID, q.Selection)
	return "“" + selection + "”\n\n" + q.Question
}

func sideQuestionWire(ctx context.Context, reads *carry.Reads, q *store.SideQuestion) protocol.SideQuestion {
	out := protocol.SideQuestion{
		ID: q.ID, RunID: string(q.RunID), AskerMemberID: string(q.AskerMemberID), Question: sideQuestionText(ctx, reads, q),
		State: q.State, CreatedAt: q.CreatedAt.UTC().Format(time.RFC3339),
	}
	out.Answer, _ = reads.Text(ctx, q.RunID, q.Answer)
	out.Error, _ = reads.Text(ctx, q.RunID, q.Error)
	if q.AnsweredAt != nil {
		out.AnsweredAt = q.AnsweredAt.UTC().Format(time.RFC3339)
	}
	return out
}
