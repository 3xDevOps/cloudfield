package assistant

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// newGrantedNarrowing is a service whose member uses grants and holds
// answer.questions, with the enforced narrowings rules.
func newGrantedNarrowing(t *testing.T, grantFor *store.Grant, rules ...store.MemberRule) (*Service, *member, *ruleStore, *fakeSnapshots) {
	t.Helper()
	gate := &ruleStore{memStore: newMemStore(), rules: rules, applied: map[string]int{}}
	snaps := &fakeSnapshots{}
	svc := New(Config{Dir: t.TempDir(), Store: grantedStore{engagedStore{newMemStore()}, grantFor}, Host: &fakeHost{}, Rules: gate,
		Snapshots: snaps, Caller: func(domain.MemberID) tools.Caller { return &actionServer{} }})
	t.Cleanup(func() { _ = svc.Close() })
	return svc, inTurn(svc.member("m1")), gate, snaps
}

func answerQuestion() protocol.AssistantConfirmation {
	return protocol.AssistantConfirmation{Method: protocol.MethodQuestionAnswer, Summary: "Answer session run-1's question q-1",
		Params: json.RawMessage(`{"question_id":"q-1","option_id":"merge"}`)}
}

func noTurn(m *member) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.running = ""
}

// A grant that passes question.answer passes it no more once an enforced
// narrowing covers the session's changes: the call is a card naming the
// rule. Without the rule the grant passes it.
func TestNarrowingTurnsGrantPassIntoCard(t *testing.T) {
	answers := &store.Grant{ID: "grant-1", Version: 1, Capabilities: []store.GrantCapability{store.CapAnswerQuestions}}
	svc, m, _, snaps := newGrantedNarrowing(t, answers, narrowRule("rul-mig", `{"path_glob":["**/migrations/**"]}`))
	snaps.files = []string{"db/migrations/0002.sql"}
	card, _ := confirmCall(t, svc, m, answerQuestion())
	if card == nil || card.AskedBy == nil || card.AskedBy.RuleID != "rul-mig" || card.AskedBy.Words != "ask me first" {
		t.Fatalf("card = %+v; want one asked by the rule, naming its words", card)
	}

	svc2, m2, _, snaps2 := newGrantedNarrowing(t, answers)
	snaps2.files = []string{"db/migrations/0002.sql"}
	if card, err := confirmCall(t, svc2, m2, answerQuestion()); card != nil || err != nil {
		t.Fatalf("without the rule: card %+v, err %v; want the grant to pass it", card, err)
	}
}

// A refusal stays a refusal and no match is counted; a call that parks
// stays parked, now asked by the rule, and the match is counted.
func TestNarrowingLeavesRefusalAndParking(t *testing.T) {
	svc, m, gate, _ := newGrantedNarrowing(t, nil, narrowRule("rul-msg", `{"capability":"act.message"}`))
	noTurn(m)
	refused := inject()
	refused.OtherMember = true
	err := svc.approver(m)(t.Context(), refused)
	var pe *protocol.Error
	if !errors.As(err, &pe) || !strings.HasPrefix(pe.Message, protocol.MethodRunInject+" was not run: ") ||
		pendingCount(t, svc, m) != 0 || gate.applied["rul-msg"] != 0 {
		t.Fatalf("a refused call = %v with %d cards, applied %v; want the refusal, no card, no count", err, pendingCount(t, svc, m), gate.applied)
	}

	err = svc.approver(m)(t.Context(), inject())
	if !errors.As(err, &pe) || !strings.HasPrefix(pe.Message, "Waiting for approval as card ") {
		t.Fatalf("a call that parks = %v; want it parked", err)
	}
	cards, err := svc.cfg.Store.AssistantCards(t.Context(), m.id, protocol.AssistantCardPending)
	if err != nil || len(cards) != 1 || !strings.Contains(cards[0].Card, `"rule_id":"rul-msg"`) || gate.applied["rul-msg"] != 1 {
		t.Fatalf("parked cards = %+v, %v, applied %v; want one asked by the rule and counted", cards, err, gate.applied)
	}
}

// The gate reads the rules from the store on every call: a rule the
// context never loaded, in MEMORY.md or a change block, still turns its
// call into a card.
func TestNarrowingReadsStoreNotMemory(t *testing.T) {
	svc, m, st, _ := newNarrowingService(t, narrowRule("rul-msg", `{"capability":"act.message"}`))
	autoApproves(st)
	withLoaded(t, svc, m)
	card, _ := confirmCall(t, svc, m, inject())
	if card == nil || card.AskedBy == nil || card.AskedBy.RuleID != "rul-msg" || card.AskedBy.Overflow {
		t.Fatalf("card = %+v; want one asked by the stored rule", card)
	}
}

// A narrowed call from a turn no person is in parks on a card. Wake turns are release W's; until its wake
// door exists such a call is decided as every call with no running turn,
// where no approval rule or auto-approval passes anything.
func TestNarrowingWakeParks(t *testing.T) {
	svc, m, _, _ := newGrantedNarrowing(t, nil, narrowRule("rul-msg", `{"capability":"act.message"}`))
	noTurn(m)
	err := svc.approver(m)(t.Context(), inject())
	var pe *protocol.Error
	if !errors.As(err, &pe) || !strings.HasPrefix(pe.Message, "Waiting for approval as card ") {
		t.Fatalf("a narrowed call with no turn = %v; want it parked", err)
	}
	cards, err := svc.cfg.Store.AssistantCards(t.Context(), m.id, protocol.AssistantCardPending)
	if err != nil || len(cards) != 1 || !strings.Contains(cards[0].Card, `"rule_id":"rul-msg"`) {
		t.Fatalf("parked cards = %+v, %v; want the narrowed call's card", cards, err)
	}
}
