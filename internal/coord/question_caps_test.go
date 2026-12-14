package coord

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// An ask past a question's key cap, and a replacement past its version
// cap, are refused as conflicts that say what to do instead.
func TestQuestionCapsRefuseWithWhatToDo(t *testing.T) {
	h := newHarness(t, 1, withQuestions(func(domain.RunID) bool { return true }), withPictureQuestions, withPackets)
	h.questionsOn(true)
	ctx := context.Background()
	run := h.run(0)
	h.retain(run, "pk1", "ar1", "ar2")
	asked, perr := h.svc.Ask(ctx, run, pictureAsk("k0", "ar2"))
	if perr != nil {
		t.Fatal(perr)
	}
	for i := 1; i <= store.QuestionKeyCap; i++ {
		if _, perr = h.svc.Ask(ctx, run, pictureAsk(fmt.Sprintf("m%d", i), "ar2")); perr != nil {
			t.Fatalf("ask %d under a new key = %v", i, perr)
		}
	}
	_, perr = h.svc.Ask(ctx, run, pictureAsk("over", "ar2"))
	want := fmt.Sprintf("coord.ask: question %s already matched 16 idempotency keys; retry one of those asks with its key and its payload unchanged, or replace the question with replaces", asked.QuestionID)
	if perr == nil || perr.Code != protocol.CodeConflict || perr.Message != want {
		t.Fatalf("ask past the key cap = %v, want %q", perr, want)
	}

	for v := 2; v <= store.QuestionVersionCap; v++ {
		next := pictureAsk(fmt.Sprintf("r%d", v), "ar2")
		next.Options[0].Pictures[0].ArtifactID = fmt.Sprintf("ar1-%d", v)
		h.retain(run, fmt.Sprintf("pk-%d", v), fmt.Sprintf("ar1-%d", v))
		next.Options[0].Pictures[0].PacketID = fmt.Sprintf("pk-%d", v)
		next.Replaces = asked.QuestionID
		if _, perr = h.svc.Ask(ctx, run, next); perr != nil {
			t.Fatalf("replacement to version %d = %v", v, perr)
		}
	}
	if requested, _, err := h.svc.RequestQuestionPictures(ctx, asked.QuestionID, store.QuestionVersionCap, h.runs[0].MemberID, "Ada", "p1"); err != nil || !requested {
		t.Fatalf("request for new pictures of version %d = %v, %v", store.QuestionVersionCap, requested, err)
	}
	over := pictureAsk("r-over", "ar2")
	over.Replaces = asked.QuestionID
	_, perr = h.svc.Ask(ctx, run, over)
	want = fmt.Sprintf("coord.ask: question %[1]s has 16 versions, the most it may have; withdraw it with ask --withdraw %[1]s, then ask again under a new idempotency key; if the withdrawal is refused because the question was answered, read that answer in your inbox instead", asked.QuestionID)
	if perr == nil || perr.Code != protocol.CodeConflict || perr.Message != want {
		t.Fatalf("replacement past the version cap = %v, want %q", perr, want)
	}
	if withdrawn, werr := h.svc.Withdraw(ctx, run, protocol.CoordWithdrawParams{QuestionID: asked.QuestionID}); werr != nil || withdrawn.State != protocol.QuestionWithdrawn {
		t.Fatalf("withdrawal at the version cap = %+v, %v", withdrawn, werr)
	}
	again := pictureAsk("after-withdraw", "ar2")
	fresh, perr := h.svc.Ask(ctx, run, again)
	if perr != nil || fresh.QuestionID == asked.QuestionID {
		t.Fatalf("ask after the withdrawal = %+v, %v; want a new question", fresh, perr)
	}
	q, err := h.db.QuestionByID(ctx, fresh.QuestionID)
	if err != nil || q.State != protocol.QuestionOpen || q.Version != 1 || q.PicturesRequested != nil {
		t.Fatalf("new question = %+v, %v; want it open at version 1 with no request for pictures", q, err)
	}
	if old, err := h.db.QuestionByID(ctx, asked.QuestionID); err != nil || old.State != protocol.QuestionWithdrawn {
		t.Fatalf("withdrawn question = %+v, %v", old, err)
	}
}

// A report whose question already matched QuestionKeyCap keys still takes
// effect: that question stays the same open one, the report says so in
// its hint, and the report's other questions are filed.
func TestAReportPastTheKeyCapStillTakesEffect(t *testing.T) {
	h := newHarness(t, 1, withQuestions(func(domain.RunID) bool { return true }), withPictureQuestions, withPackets)
	h.questionsOn(true)
	ctx := context.Background()
	h.start()
	run := h.run(0)
	if _, err := h.svc.Provision(ctx, run, nil); err != nil {
		t.Fatal(err)
	}
	h.retain(run, "pk1", "ar1", "ar2")
	client := h.dial(t, run)
	pictured := pictureAsk("", "ar2")
	ship := protocol.CoordQuestion{Text: pictured.Body, CoordQuestionChoice: pictured.CoordQuestionChoice}
	var first string
	for i := 0; i <= store.QuestionKeyCap; i++ {
		var done protocol.CoordReportResult
		if err := client.Call(protocol.MethodCoordReport, protocol.CoordReportParams{Outcome: protocol.CoordOutcomeAnswered,
			Summary: "Asked again", IdempotencyKey: fmt.Sprintf("r%d", i), Questions: []protocol.CoordQuestion{ship}}, &done); err != nil {
			t.Fatalf("report %d: %v", i+1, err)
		}
		if i == 0 {
			first = done.QuestionIDs[0]
		}
	}
	backport := protocol.CoordQuestion{Text: "Backport #12?", CoordQuestionChoice: askOwnerParams("", "").CoordQuestionChoice}
	var done protocol.CoordReportResult
	if err := client.Call(protocol.MethodCoordReport, protocol.CoordReportParams{Outcome: protocol.CoordOutcomeAnswered,
		Summary: "Asked again", IdempotencyKey: "r-over", Questions: []protocol.CoordQuestion{ship, backport}}, &done); err != nil {
		t.Fatalf("report past the key cap: %v", err)
	}
	if len(done.QuestionIDs) != 2 || done.QuestionIDs[0] != first || done.QuestionIDs[1] == first || !strings.Contains(done.Hint, "Question 1 is question "+first+", still open") {
		t.Fatalf("report past the key cap = %+v, want %s still open with a hint and the second question filed", done, first)
	}
	for _, id := range done.QuestionIDs {
		if q, err := h.db.QuestionByID(ctx, id); err != nil || q.State != protocol.QuestionOpen {
			t.Fatalf("question %s = %+v, %v; want it open", id, q, err)
		}
	}
}
