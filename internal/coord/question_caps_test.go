package coord

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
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
	want := fmt.Sprintf("coord.ask: question %s already matched 16 idempotency keys; retry one of those asks with its key and its payload unchanged, or, while it has fewer than 16 versions, replace it with replaces", asked.QuestionID)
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

// reportHarness is a harness whose run 0 files reports through its socket.
func reportHarness(t *testing.T) (*coordHarness, domain.RunID, func(key string, questions ...protocol.CoordQuestion) protocol.CoordReportResult) {
	t.Helper()
	h := newHarness(t, 1, withQuestions(func(domain.RunID) bool { return true }), withPictureQuestions, withPackets)
	h.questionsOn(true)
	h.start()
	run := h.run(0)
	if _, err := h.svc.Provision(context.Background(), run, nil); err != nil {
		t.Fatal(err)
	}
	h.retain(run, "pk1", "ar1", "ar2")
	client := h.dial(t, run)
	report := func(key string, questions ...protocol.CoordQuestion) protocol.CoordReportResult {
		t.Helper()
		var done protocol.CoordReportResult
		if err := client.Call(protocol.MethodCoordReport, protocol.CoordReportParams{Outcome: protocol.CoordOutcomeAnswered,
			Summary: "Asked again", IdempotencyKey: key, Questions: questions}, &done); err != nil {
			t.Fatalf("report %s: %v", key, err)
		}
		return done
	}
	return h, run, report
}

// A report that repeats a question past QuestionKeyCap reports still
// matches it, files its other questions, and keeps doing so on a retry
// after the question was answered: no question is asked twice.
func TestAReportPastTheKeyCapStillReplays(t *testing.T) {
	h, _, report := reportHarness(t)
	ctx := context.Background()
	pictured := pictureAsk("", "ar2")
	ship := protocol.CoordQuestion{Text: pictured.Body, CoordQuestionChoice: pictured.CoordQuestionChoice}
	backport := protocol.CoordQuestion{Text: "Backport #12?", CoordQuestionChoice: askOwnerParams("", "").CoordQuestionChoice}
	first := report("r0", ship).QuestionIDs[0]
	for i := 1; i <= store.QuestionKeyCap; i++ {
		report(fmt.Sprintf("r%d", i), ship)
	}
	done := report("r-over", ship, backport)
	if len(done.QuestionIDs) != 2 || done.QuestionIDs[0] != first || done.QuestionIDs[1] == first {
		t.Fatalf("report past the key cap = %+v, want %s and a second question", done, first)
	}
	if _, err := h.svc.AnswerQuestion(ctx, store.QuestionAnswer{ID: first, OptionID: "wait", Version: 1, By: h.runs[0].MemberID, ByName: "Ada"}); err != nil {
		t.Fatal(err)
	}
	retried := report("r-over", ship, backport)
	if !slices.Equal(retried.QuestionIDs, done.QuestionIDs) {
		t.Fatalf("retry after the answer = %v, want %v", retried.QuestionIDs, done.QuestionIDs)
	}
	if q, err := h.db.QuestionByID(ctx, first); err != nil || q.State != protocol.QuestionAnswered {
		t.Fatalf("answered question after the retry = %+v, %v", q, err)
	}
}

// A retry of a report past QuestionKeyCap after its question was replaced
// still matches that question.
func TestAReportPastTheKeyCapReplaysAfterAReplacement(t *testing.T) {
	h, run, report := reportHarness(t)
	ctx := context.Background()
	pictured := pictureAsk("", "ar2")
	deploy := protocol.CoordQuestion{Text: "Deploy #12 now?", CoordQuestionChoice: pictured.CoordQuestionChoice}
	id := report("d0", deploy).QuestionIDs[0]
	for i := 1; i <= store.QuestionKeyCap; i++ {
		report(fmt.Sprintf("d%d", i), deploy)
	}
	if got := report("d-over", deploy).QuestionIDs; len(got) != 1 || got[0] != id {
		t.Fatalf("report past the key cap = %v, want %s", got, id)
	}
	h.retain(run, "pk2", "ar3")
	next := pictureAsk("replace", "ar3")
	next.Body, next.Replaces = deploy.Text, id
	next.Options[1].Pictures[0].PacketID = "pk2"
	if _, perr := h.svc.Ask(ctx, run, next); perr != nil {
		t.Fatal(perr)
	}
	if got := report("d-over", deploy).QuestionIDs; len(got) != 1 || got[0] != id {
		t.Fatalf("retry after a replacement = %v, want %s", got, id)
	}
}

// A question without a default at its version cap is told to go back in
// a report, which is how it can be asked again.
func TestAQuestionWithoutADefaultAtTheVersionCapGoesBackInAReport(t *testing.T) {
	h, run, report := reportHarness(t)
	ctx := context.Background()
	pictured := pictureAsk("", "ar2")
	pictured.Default, pictured.DeadlineMinutes = "", 0
	ship := protocol.CoordQuestion{Text: pictured.Body, CoordQuestionChoice: pictured.CoordQuestionChoice}
	id := report("r0", ship).QuestionIDs[0]
	for v := 2; v <= store.QuestionVersionCap; v++ {
		next := pictured
		next.IdempotencyKey, next.Replaces = fmt.Sprintf("v%d", v), id
		next.Options = slices.Clone(pictured.Options)
		next.Options[0].Pictures = []protocol.QuestionPicture{pictured.Options[0].Pictures[0]}
		next.Options[0].Pictures[0].Caption = fmt.Sprintf("Waiting %d", v)
		if _, perr := h.svc.Ask(ctx, run, next); perr != nil {
			t.Fatalf("replacement to version %d = %v", v, perr)
		}
	}
	over := pictured
	over.IdempotencyKey, over.Replaces = "v-over", id
	_, perr := h.svc.Ask(ctx, run, over)
	want := fmt.Sprintf("coord.ask: question %[1]s has 16 versions, the most it may have; withdraw it with ask --withdraw %[1]s, then put it in your next report's questions under a new idempotency key, as it has no default; if the withdrawal is refused because the question was answered, read that answer in your inbox instead", id)
	if perr == nil || perr.Message != want {
		t.Fatalf("replacement past the version cap = %v, want %q", perr, want)
	}
	if _, perr = h.svc.Withdraw(ctx, run, protocol.CoordWithdrawParams{QuestionID: id}); perr != nil {
		t.Fatal(perr)
	}
	again := report("r-again", ship).QuestionIDs
	if len(again) != 1 || again[0] == id {
		t.Fatalf("report after the withdrawal = %v, want a new question", again)
	}
	if q, err := h.db.QuestionByID(ctx, again[0]); err != nil || q.State != protocol.QuestionOpen || q.Default != "" {
		t.Fatalf("question asked again = %+v, %v; want it open with no default", q, err)
	}
}
