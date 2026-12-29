package coord

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// A session whose owner lost the workspace reads no answer with
// coord.question, as it reads no inbox; another session's question stays
// unknown to it.
func TestQuestionReadIsRefusedOnceTheOwnerLosesTheWorkspace(t *testing.T) {
	h := newHarness(t, 1, withQuestions(wakes), func(c *Config) { c.Store = c.Mail.(*store.DB) })
	h.questionsOn(true)
	ctx := context.Background()
	owner := h.member(domain.RoleCollaborator)
	if err := h.db.GrantWorkspace(ctx, h.workspace, owner.ID, ""); err != nil {
		t.Fatal(err)
	}
	run := &domain.Run{WorkspaceID: h.workspace, MemberID: owner.ID, Task: "ask", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning}
	if err := h.db.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	asked, perr := h.svc.Ask(ctx, run.ID, askOwnerParams("k1", "Ship?"))
	if perr != nil {
		t.Fatal(perr)
	}
	if _, err := h.svc.AnswerQuestion(ctx, store.QuestionAnswer{ID: asked.QuestionID, Text: "Ship it", By: owner.ID, ByName: "Ada"}); err != nil {
		t.Fatal(err)
	}
	read := protocol.CoordQuestionParams{QuestionID: asked.QuestionID, Version: 1}
	if _, perr = h.svc.QuestionRecord(ctx, run.ID, read); perr != nil {
		t.Fatal(perr)
	}
	if err := h.db.RevokeWorkspaceGrant(ctx, h.workspace, owner.ID, ""); err != nil {
		t.Fatal(err)
	}
	if rec, denied := h.svc.QuestionRecord(ctx, run.ID, read); denied == nil || denied.Code != protocol.CodeDenied ||
		denied.Message != protocol.MethodCoordQuestion+": the session's owner "+string(owner.ID)+" no longer has access to its workspace" {
		t.Fatalf("read after the owner lost the workspace = %+v, %v; want refused", rec, denied)
	}
	if _, perr = h.svc.QuestionRecord(ctx, h.run(0), read); perr == nil || perr.Code != protocol.CodeNotFound {
		t.Fatalf("another session's read = %v, want not found", perr)
	}
}

// A session cannot send mail under the key its question's reply will
// take, and a reply whose key is taken anyway fails the answer, which
// leaves the question open, instead of recording it with no mail.
func TestReplyKeyTakenBySessionMailLosesNoAnswer(t *testing.T) {
	h := newHarness(t, 2, withQuestions(wakes))
	h.questionsOn(true)
	ctx := context.Background()
	run := h.run(0)
	asked, perr := h.svc.Ask(ctx, run, askOwnerParams("k1", "Ship?"))
	if perr != nil {
		t.Fatal(perr)
	}
	key := "question:" + asked.QuestionID + ":1:answered"
	if _, perr = h.svc.Send(ctx, run, protocol.CoordSendParams{ToRunID: string(h.run(1)), Body: "early", IdempotencyKey: key}); perr == nil ||
		perr.Code != protocol.CodeInvalidParams || !strings.Contains(perr.Message, questionMailKeyRefusal) {
		t.Fatalf("send under the reply's key = %v, want refused", perr)
	}
	if _, perr = h.svc.Ask(ctx, run, protocol.CoordAskParams{ToRunID: string(h.run(1)), Body: "early?", IdempotencyKey: key}); perr == nil ||
		!strings.Contains(perr.Message, questionMailKeyRefusal) {
		t.Fatalf("peer ask under the reply's key = %v, want refused", perr)
	}
	planted := &store.RunMessage{WorkspaceID: h.workspace, FromRun: run, ToRun: h.run(1), Body: "early", Kind: store.RunMessageKindMessage, IdempotencyKey: key}
	if err := h.db.AppendRunMessage(ctx, planted, 100); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.AnswerQuestion(ctx, store.QuestionAnswer{ID: asked.QuestionID, OptionID: "merge", Version: 1, By: h.runs[0].MemberID, ByName: "Ada"}); err == nil {
		t.Fatal("answer whose reply key was taken succeeded")
	}
	if q, err := h.svc.Question(ctx, asked.QuestionID); err != nil || q.State != protocol.QuestionOpen || q.AnswerKind != "" {
		t.Fatalf("question after the failed answer = %+v, %v; want open and unanswered", q, err)
	}
}

// With the questions setting off, an answer naming another version learns
// that the setting is off, not the question's version and state.
func TestStaleVersionAnswerWithQuestionsOffIsUnavailable(t *testing.T) {
	h := newHarness(t, 1, withQuestions(wakes))
	h.questionsOn(true)
	ctx := context.Background()
	asked, perr := h.svc.Ask(ctx, h.run(0), askOwnerParams("k1", "Ship?"))
	if perr != nil {
		t.Fatal(perr)
	}
	h.questionsOn(false)
	q, err := h.svc.AnswerQuestion(ctx, store.QuestionAnswer{ID: asked.QuestionID, OptionID: "merge", Version: 2, By: h.runs[0].MemberID, ByName: "Ada"})
	if !errors.Is(err, store.ErrQuestionsOff) || q != nil {
		t.Fatalf("answer to version 2 with questions off = %+v, %v; want ErrQuestionsOff and no question", q, err)
	}
}

// A report question naming replaces is refused before the report takes
// effect, whether or not pictures are available.
func TestReportQuestionNamingReplacesIsRefused(t *testing.T) {
	for _, pictures := range []bool{false, true} {
		opts := []func(*Config){withQuestions(wakes), func(c *Config) { c.Evidence = &coordReportEvidenceCapture{id: "ev_replaces"} }}
		want := picturesNotYet
		if pictures {
			opts, want = append(opts, withPictureQuestions), "a report's question cannot replace one"
		}
		h := newHarness(t, 1, opts...)
		h.questionsOn(true)
		ctx := context.Background()
		h.start()
		run := h.run(0)
		if _, err := h.svc.Provision(ctx, run, nil); err != nil {
			t.Fatal(err)
		}
		asked, perr := h.svc.Ask(ctx, run, askOwnerParams("k1", "Ship?"))
		if perr != nil {
			t.Fatal(perr)
		}
		question := protocol.CoordQuestion{Text: "Ship?", CoordQuestionChoice: askOwnerParams("", "").CoordQuestionChoice, Replaces: asked.QuestionID}
		var done protocol.CoordReportResult
		err := h.dial(t, run).Call(protocol.MethodCoordReport, protocol.CoordReportParams{Outcome: protocol.CoordOutcomeSuccess,
			Summary: "Shipped", IdempotencyKey: "r1", Questions: []protocol.CoordQuestion{question}}, &done)
		if err == nil || !strings.Contains(err.Error(), "question 1: "+want) {
			t.Fatalf("pictures %v: report replacing %s = %+v, %v; want %q", pictures, asked.QuestionID, done, err, want)
		}
	}
}
