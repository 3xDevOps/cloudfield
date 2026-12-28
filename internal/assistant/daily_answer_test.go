package assistant

import (
	"encoding/json"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// TestDailyAnswerNeverPassedByRuleOrAutoApproval: with auto-approval on and
// assistant-actions on, an answer is neither auto-approvable nor a call a
// rule may cover, so only its card passes it.
func TestDailyAnswerNeverPassedByRuleOrAutoApproval(t *testing.T) {
	svc, m, db, _ := newDailyRuleService(t)
	db.settings["m1"] = store.AssistantSettings{AutoApprove: true}
	raw, _ := json.Marshal(protocol.QuestionAnswerParams{QuestionID: "q-1", OptionID: "merge"})
	c := protocol.AssistantConfirmation{Method: protocol.MethodQuestionAnswer, Params: raw}
	if svc.autoApprovable(c) {
		t.Fatal("an answer is auto-approvable")
	}
	if _, ok := svc.ruleKey(t.Context(), m, c); ok {
		t.Fatal("an answer has a rule key")
	}
	if passed, err := svc.autoApprove(t.Context(), t.Context(), m, c, ""); err != nil || passed {
		t.Fatalf("auto-approval of an answer = %v, %v; want it not passed", passed, err)
	}
}
