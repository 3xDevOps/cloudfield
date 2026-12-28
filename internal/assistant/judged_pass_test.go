package assistant

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/grant"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// passingJudge is a carry condition that passes every call.
type passingJudge struct{}

func (passingJudge) Capability() store.GrantCapability { return store.CapAnswerQuestions }
func (passingJudge) Name() string                      { return "test" }
func (passingJudge) Version() int                      { return 1 }
func (passingJudge) Levels() []int                     { return []int{1} }
func (passingJudge) Methods() []string                 { return nil }
func (passingJudge) Step() int                         { return 1 }
func (passingJudge) Facts(_ context.Context, c carry.Call) (carry.CallFacts, error) {
	return carry.CallFacts{Call: c}, nil
}
func (passingJudge) Check(carry.Call, carry.CallFacts) carry.Verdict {
	return carry.Verdict{Kind: carry.VerdictPass}
}
func (passingJudge) Recheck(context.Context, carry.CallFacts, carry.CallFacts) ([]string, error) {
	return nil, nil
}

// TestAPassTheCarryJudgeMadeReachesTheServerAsJudged: an answer a level's
// grant passed with the carry judge's pass carries that to the server.
func TestAPassTheCarryJudgeMadeReachesTheServerAsJudged(t *testing.T) {
	answer := protocol.AssistantConfirmation{Method: protocol.MethodQuestionAnswer, Summary: "Answer session run-1's question q-1",
		Params: json.RawMessage(`{"question_id":"q-1","option_id":"merge"}`)}
	granted := &store.Grant{ID: "grant-1", Version: 2, Level: store.LevelAnswerRoutine, Capabilities: store.Preset(store.LevelAnswerRoutine, []int{1})}
	svc := New(Config{Dir: t.TempDir(), Store: levelStore{grantedStore{engagedStore{newMemStore()}, granted}},
		Caller: func(domain.MemberID) tools.Caller { return &actionServer{} }})
	t.Cleanup(func() { _ = svc.Close() })
	svc.grants.Conditions = func(store.GrantCapability) (carry.Condition, bool) { return passingJudge{}, true }
	m := svc.member("m1")
	m.mu.Lock()
	m.running, m.origin = "entry-1", Door(protocol.AssistantDoorDashboard)
	m.mu.Unlock()
	if err := svc.approver(m)(t.Context(), answer); err != nil {
		t.Fatalf("answer under the level's grant = %v, want it passed", err)
	}
	rec := &passRecorder{}
	if _, perr := (actionCaller{Caller: rec, s: svc, m: m}).Call(t.Context(), answer.Method, answer.Params); perr != nil {
		t.Fatal(perr)
	}
	want := grant.Passed{Origin: "person", NeedKey: "question:q-1", GrantID: "grant-1", GrantVersion: 2, Judged: true}
	if len(rec.passes) != 1 || rec.passes[0] != want {
		t.Fatalf("the call carried passes %+v, want %+v", rec.passes, want)
	}
}
