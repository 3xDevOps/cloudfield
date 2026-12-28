package sshd

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// Edit makes a rule enforced only with the validated nearest predicate a
// saved rule request of the member offered for that rule: a typed
// predicate is refused, and a request of another rule, of another member,
// one that offered none or one never saved reads as not found.
func TestRulesEditCannotTypeAPredicate(t *testing.T) {
	t.Parallel()
	e, db := newRealRulesEnv(t)
	ctx := t.Context()
	_, a := addMember(t, e, "Member A", domain.RoleCollaborator, false)
	_, b := addMember(t, e, "Member B", domain.RoleCollaborator, false)
	judged := func(member domain.MemberID, words string) *store.MemberRule {
		t.Helper()
		r, err := db.AddMemberRule(ctx, store.RuleWrite{Member: member, Words: words, Source: "message", SaidAt: time.Now(),
			Actor: store.RuleActor{Via: "dashboard"}})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	rule := judged(a.ID, "ask me about database migrations first")
	other := judged(a.ID, "keep every summary under five lines")
	theirs := judged(b.ID, "ask me about database migrations first")
	request := func(member domain.MemberID, key, state, body string) string {
		t.Helper()
		r := store.PresentRequest{MemberID: member, WorkspaceID: string(e.ws.ID), Kind: "rule", Key: key, Body: body, State: state, Origin: "conversation",
			ContextLevel: "server", CreatedAt: time.Now()}
		if err := db.AddPresentRequest(ctx, &r); err != nil {
			t.Fatal(err)
		}
		return r.ID
	}
	nearest := `"nearest":{"path_glob":["**/migrations/**"]}`
	mine := request(a.ID, "k1", "shown", `{"rule_id":"`+rule.ID+`",`+nearest+`}`)
	ofOther := request(a.ID, "k2", "shown", `{"rule_id":"`+other.ID+`",`+nearest+`}`)
	ofTheirs := request(b.ID, "k1", "shown", `{"rule_id":"`+theirs.ID+`",`+nearest+`}`)
	none := request(a.ID, "k3", "shown", `{"rule_id":"`+rule.ID+`"}`)
	parked := request(a.ID, "k4", "parked", `{"words":"ask me about database migrations first",`+nearest+`}`)

	asA := memoryCaller(t, e, a.ID, "dev-a")
	raw := map[string]any{"id": rule.ID, "expected_changed_at": rule.ChangedAt, "predicate": json.RawMessage(`{"capability":"act.launch"}`)}
	if perr := asA(protocol.MethodMemberRulesEdit, raw, nil); perr == nil || perr.Code != protocol.CodeInvalidParams {
		t.Fatalf("typed predicate = %v; want invalid params", perr)
	}
	for name, id := range map[string]string{"another rule's": ofOther, "another member's": ofTheirs, "a parked": parked, "an unknown": "prq-unknown"} {
		perr := asA(protocol.MethodMemberRulesEdit, protocol.RulesEditParams{ID: rule.ID, ExpectedChangedAt: rule.ChangedAt, NearestOf: id}, nil)
		if perr == nil || perr.Code != protocol.CodeNotFound {
			t.Fatalf("nearest_of %s request = %v; want not found", name, perr)
		}
	}
	if perr := asA(protocol.MethodMemberRulesEdit, protocol.RulesEditParams{ID: rule.ID, ExpectedChangedAt: rule.ChangedAt, NearestOf: none}, nil); perr == nil ||
		perr.Code != protocol.CodeInvalidParams {
		t.Fatalf("nearest_of a request with no predicate = %v; want invalid params", perr)
	}
	still, err := db.GetMemberRule(ctx, a.ID, rule.ID)
	if err != nil || still.State != "active" || len(still.Predicate) != 0 {
		t.Fatalf("after refusals = %+v, %v; want the judged rule unchanged", still, err)
	}

	var res protocol.MemberRuleResult
	if perr := asA(protocol.MethodMemberRulesEdit, protocol.RulesEditParams{ID: rule.ID, ExpectedChangedAt: rule.ChangedAt, NearestOf: mine}, &res); perr != nil {
		t.Fatal(perr)
	}
	saved, err := db.GetMemberRule(ctx, a.ID, res.Rule.ID)
	if err != nil || res.Rule.Enforcement != protocol.MemberRuleEnforced || string(saved.Predicate) != `{"path_glob":["**/migrations/**"]}` {
		t.Fatalf("Enforce this = %+v, %s, %v; want enforced with the request's nearest", res.Rule, saved.Predicate, err)
	}
}
