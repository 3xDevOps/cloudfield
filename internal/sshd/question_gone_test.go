package sshd

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// questionLookups runs before or after the nth question lookup of a call.
type questionLookups struct {
	QuestionService
	n, calls      int
	before, after func()
}

func (q *questionLookups) Question(ctx context.Context, id string) (*store.Question, error) {
	q.calls++
	if q.calls == q.n && q.before != nil {
		q.before()
	}
	got, err := q.QuestionService.Question(ctx, id)
	if q.calls == q.n && q.after != nil {
		q.after()
	}
	return got, err
}

// A question whose session is deleted, or whose workspace the caller loses,
// while the answer or dismissal is under way reads as a missing question,
// byte for byte, and stays as it was.
func TestQuestionGoneMidCallReadsAsUnknown(t *testing.T) {
	for _, c := range []struct {
		name   string
		before bool
		lose   func(w *questionAuditWorld, r *domain.Run) error
	}{
		{"deleted before the handler reads it", true, func(w *questionAuditWorld, r *domain.Run) error { return w.e.db.DeleteRun(context.Background(), r.ID) }},
		{"deleted after the handler reads it", false, func(w *questionAuditWorld, r *domain.Run) error { return w.e.db.DeleteRun(context.Background(), r.ID) }},
		{"access revoked after the handler reads it", false, func(w *questionAuditWorld, _ *domain.Run) error {
			return w.e.db.RevokeWorkspaceGrant(context.Background(), w.wsA.ID, w.uma.ID, "")
		}},
	} {
		for _, method := range []string{protocol.MethodQuestionAnswer, protocol.MethodQuestionDismiss} {
			t.Run(c.name+"/"+method, func(t *testing.T) {
				w := newQuestionAuditWorld(t)
				svc := questionService(t, w.e)
				r := w.run(t, w.wsA, w.uma.ID)
				id := askOwner(t, svc, r.ID, "k1", protocol.CoordQuestionChoice{})
				params := func(q string) json.RawMessage {
					raw, _ := json.Marshal(protocol.QuestionAnswerParams{QuestionID: q, OptionID: "wait"})
					if method == protocol.MethodQuestionDismiss {
						raw, _ = json.Marshal(protocol.QuestionDismissParams{QuestionID: q})
					}
					return raw
				}
				caller := w.e.srv.Local(w.uma.ID)
				_, missing := caller.Call(t.Context(), method, params("q-missing"))
				if missing == nil {
					t.Fatal("a missing question was not refused")
				}

				hook := &questionLookups{QuestionService: w.e.srv.cfg.Services.Questions, n: 2}
				lose := func() {
					if err := c.lose(w, r); err != nil {
						t.Fatal(err)
					}
				}
				if c.before {
					hook.before = lose
				} else {
					hook.after = lose
				}
				w.e.srv.cfg.Services.Questions = hook
				_, perr := caller.Call(t.Context(), method, params(id))
				want := *missing
				want.Message = strings.ReplaceAll(missing.Message, "q-missing", id)
				if hook.calls < 2 || perr == nil || perr.Code != want.Code || perr.Message != want.Message || string(perr.Data) != string(want.Data) {
					t.Fatalf("%s after %d lookups = %v, want %v", method, hook.calls, perr, &want)
				}
				if got, err := w.e.db.QuestionByID(t.Context(), id); err == nil && got.State != protocol.QuestionOpen {
					t.Fatalf("question = %+v, want it open or gone", got)
				}
			})
		}
	}
}
