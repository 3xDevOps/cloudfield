package coord

import (
	"context"
	"fmt"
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
	want := fmt.Sprintf("coord.ask: question %s already matched 16 idempotency keys; retry with one of them, or replace it with replaces", asked.QuestionID)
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
	over := pictureAsk("r-over", "ar2")
	over.Replaces = asked.QuestionID
	_, perr = h.svc.Ask(ctx, run, over)
	want = "coord.ask: the question replaces names has 16 versions, the most it may have; ask a new question instead"
	if perr == nil || perr.Code != protocol.CodeConflict || perr.Message != want {
		t.Fatalf("replacement past the version cap = %v, want %q", perr, want)
	}
}
