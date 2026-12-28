package sshd

import (
	"encoding/json"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// An answer or dismissal of a question its caller cannot reach reads
// "<method>: unknown question <id>", as one for an id that names no
// question does.
func TestAnswerAndDismissReadUnknownQuestion(t *testing.T) {
	e := newScopedTestEnv(t, nil)
	svc := questionService(t, e)
	id := askOwner(t, svc, e.run.ID, "k1", protocol.CoordQuestionChoice{})
	_, uma := addMember(t, e, "Uma", domain.RoleCollaborator, false)
	caller := e.srv.Local(uma.ID)
	for _, q := range []string{id, "q-missing"} {
		for method, params := range map[string]any{
			protocol.MethodQuestionAnswer:  protocol.QuestionAnswerParams{QuestionID: q, OptionID: "wait"},
			protocol.MethodQuestionDismiss: protocol.QuestionDismissParams{QuestionID: q},
		} {
			raw, _ := json.Marshal(params)
			_, perr := caller.Call(t.Context(), method, raw)
			if perr == nil || perr.Code != protocol.CodeNotFound || perr.Message != method+": unknown question "+q || perr.Data != nil {
				t.Fatalf("%s of %s = %v, want %q", method, q, perr, method+": unknown question "+q)
			}
		}
	}
	if got, err := e.db.QuestionByID(t.Context(), id); err != nil || got.State != protocol.QuestionOpen {
		t.Fatalf("question = %+v, %v; want it open", got, err)
	}
}
