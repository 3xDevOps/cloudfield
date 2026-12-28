package push

import (
	"context"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/carry/carrytest"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// carryHolder is a carry.Holder as Holds, as the server wires it.
type carryHolder struct{ *carry.Holder }

func (c carryHolder) Hold(ctx context.Context, member domain.MemberID, run *domain.Run, need HeldNeed) (time.Time, error) {
	return c.Holder.Hold(ctx, member, run, carry.HoldNeed{Key: need.Key, Question: need.Question, Request: need.Request, Since: need.Since})
}

// TestACarriedQuestionToAnOutsideControllerIsPushedAtOnce: a carried
// session's question goes to the member who controls it; when their agents
// do not read the session, whose Assistant question.answer refuses, it is
// pushed to them at once, while for the tree's owner in control it waits
// for their Assistant as any question does.
func TestACarriedQuestionToAnOutsideControllerIsPushedAtOnce(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		control func(h *harness) *domain.Member
		atOnce  bool
	}{
		{"Bob controls Ada's carried session", func(h *harness) *domain.Member { return h.bob }, true},
		{"Ada controls her carried session", func(h *harness) *domain.Member { return h.ada }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			facts := carrytest.NewHolds(carrytest.HoldFacts{Open: true, Pass: true})
			h.withHolds(carryHolder{&carry.Holder{Store: h.db, Carry: carry.NewService(h.db, carry.NoMarks{}, nil),
				Wakes: facts, Events: facts, Passes: facts}})
			if err := h.db.SetWorkspaceQuestions(h.ctx, h.ws.ID, true, ""); err != nil {
				t.Fatal(err)
			}
			run := h.run(h.ada, "Ship the release notes", domain.LaunchACP)
			if _, err := h.db.AdoptCarriedTrees(h.ctx, h.ada.ID, []domain.RunID{run.ID}, "dev-test", time.Now()); err != nil {
				t.Fatal(err)
			}
			controller := tc.control(h)
			phone := h.subscribe(controller)
			h.take(run, controller)
			q := h.ask(run, "k1", protocol.QuestionUrgencyBlocking)
			want := notification{Title: "Ship the release notes", Body: "Asks you: " + q.Text, Run: string(run.ID)}
			if !tc.atOnce {
				phone.expectNone(t, testQuiet)
				return
			}
			asked := time.Now()
			phone.expect(t, want)
			if waited := time.Since(asked); waited > 5*time.Second {
				t.Fatalf("the question was pushed after %v, want at once", waited)
			}
		})
	}
}
