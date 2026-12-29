package coord

import (
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/carry/carrytest"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// TestACarriedQuestionReadsAsTheLineToASessionItsReplyReached: coord.question
// gives a session outside a carried session's tree, which the question's
// reply reached, the line in place of the question and its options' labels
// and captions; the session that asked reads them as written.
func TestACarriedQuestionReadsAsTheLineToASessionItsReplyReached(t *testing.T) {
	h := newHarness(t, 2, withQuestions(func(domain.RunID) bool { return true }), withPictureQuestions, withPackets)
	h.questionsOn(true)
	ctx := t.Context()
	reader, asker := h.run(0), h.run(1)
	h.svc.cfg.CarriedReads = carry.NewService(h.db, &carrytest.Marks{}, nil)
	if _, err := h.db.AdoptCarriedTrees(ctx, h.runs[1].MemberID, []domain.RunID{asker}, "dev-test", time.Now()); err != nil {
		t.Fatalf("carry the tree: %v", err)
	}
	q := &store.Question{RunID: asker, Source: store.QuestionFromAsk, IdempotencyKey: "carried", Text: "quokka question", Default: "wait",
		Options: []store.QuestionOption{{ID: "wait", Label: "quokka wait"}, {ID: "merge", Label: "quokka merge", Pictures: []store.QuestionPicture{
			{PacketID: "pk1", ArtifactID: "ar1", Viewport: protocol.PictureViewportDesktop, Caption: "quokka caption", Alt: "quokka alt"}}}}}
	if _, err := h.db.CreateQuestion(ctx, q, 3); err != nil {
		t.Fatal(err)
	}
	if err := h.db.AppendRunMessage(ctx, &store.RunMessage{WorkspaceID: h.workspace, FromRun: asker, ToRun: reader,
		Kind: store.RunMessageKindReply, Body: "the answer", CorrelationID: q.ID, IdempotencyKey: "carried-reply"}, 100); err != nil {
		t.Fatal(err)
	}
	read := func(run domain.RunID) protocol.QuestionAnswerRecord {
		t.Helper()
		record, perr := h.svc.QuestionRecord(ctx, run, protocol.CoordQuestionParams{QuestionID: q.ID, Version: 1})
		if perr != nil || len(record.Options) != 2 || len(record.Options[1].Pictures) != 1 {
			t.Fatalf("coord.question from %s = %+v, %v", run, record, perr)
		}
		return record
	}
	line := carry.HiddenLineNoName
	if got := read(reader); got.Text != line || got.Options[0].Label != line || got.Options[1].Label != line ||
		got.Options[1].Pictures[0].Caption != line || got.Options[1].Pictures[0].Alt != line || got.Options[1].ID != "merge" {
		t.Errorf("a session outside the tree reads %+v, want the line in the question, its labels and captions, with the option ids", got)
	}
	if got := read(asker); got.Text != "quokka question" || got.Options[1].Label != "quokka merge" || got.Options[1].Pictures[0].Caption != "quokka caption" {
		t.Errorf("the session that asked reads %+v, want its own question", got)
	}
}

// TestCoordReportReadsAResolvedConditionsDetailByItsSession: a condition
// coord.report resolved on a carried session outside the caller's tree
// reads the line in place of that session's reason.
func TestCoordReportReadsAResolvedConditionsDetailByItsSession(t *testing.T) {
	h := newHarness(t, 2)
	ctx := t.Context()
	h.svc.cfg.CarriedReads = carry.NewService(h.db, &carrytest.Marks{}, nil)
	if _, err := h.db.AdoptCarriedTrees(ctx, h.runs[1].MemberID, []domain.RunID{h.run(1)}, "dev-test", time.Now()); err != nil {
		t.Fatalf("carry the tree: %v", err)
	}
	result := protocol.CoordReportResult{Resolved: []protocol.WaitCondition{
		{RunID: string(h.run(1)), Detail: "quokka reason"}, {Kind: "checks", Detail: "lint failed"}}}
	out, rpcErr := h.svc.readResult(ctx, h.run(0), protocol.MethodCoordReport, socketMethods[protocol.MethodCoordReport], result)
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	got := out.(protocol.CoordReportResult).Resolved
	if got[0].Detail != carry.HiddenLineNoName || got[1].Detail != "lint failed" {
		t.Errorf("resolved conditions read %+v, want the line for the carried session and the checks' detail as written", got)
	}
}
