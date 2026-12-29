package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// ruleStore is memStore with one session in ws-shop and the member's
// enforced narrowings.
type ruleStore struct {
	*memStore
	mu      sync.Mutex
	rules   []store.MemberRule
	readErr error
	applied map[string]int
}

func (r *ruleStore) GetRun(_ context.Context, id domain.RunID) (*domain.Run, error) {
	if id != "run-1" {
		return nil, store.ErrNotFound
	}
	return &domain.Run{ID: "run-1", WorkspaceID: "ws-shop", MemberID: "m1", Branch: "cloudfield/fix", BaseBranch: "main"}, nil
}

func (r *ruleStore) QuestionByID(_ context.Context, id string) (*store.Question, error) {
	if id != "q-1" {
		return nil, store.ErrNotFound
	}
	return &store.Question{ID: "q-1", RunID: "run-1"}, nil
}

func (r *ruleStore) EnforcedNarrowings(_ context.Context, member domain.MemberID, _ time.Time) ([]store.MemberRule, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.readErr != nil {
		return nil, r.readErr
	}
	var out []store.MemberRule
	for _, x := range r.rules {
		if x.Member == member && x.Enforcement == protocol.MemberRuleEnforced {
			out = append(out, x)
		}
	}
	return out, nil
}

func (r *ruleStore) ListMemberRules(_ context.Context, member domain.MemberID, _ store.RuleList) ([]store.MemberRule, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []store.MemberRule
	for _, x := range r.rules {
		if x.Member == member {
			out = append(out, x)
		}
	}
	return out, nil
}

func (r *ruleStore) CountRuleApplied(_ context.Context, _ domain.MemberID, id string, _ time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.applied[id]++
	return nil
}

func (r *ruleStore) GetMemberRule(_ context.Context, member domain.MemberID, id string) (*store.MemberRule, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, x := range r.rules {
		if x.Member == member && x.ID == id {
			return &x, nil
		}
	}
	return nil, store.ErrNotFound
}

func (r *ruleStore) GetMember(_ context.Context, id domain.MemberID) (*domain.Member, error) {
	return &domain.Member{ID: id}, nil
}

func (r *ruleStore) ListWorkspaces(context.Context) ([]*domain.Workspace, error) { return nil, nil }

func (r *ruleStore) GetWorkspace(_ context.Context, id domain.WorkspaceID) (*domain.Workspace, error) {
	return &domain.Workspace{ID: id, BaseBranch: "main"}, nil
}

func (r *ruleStore) GetWatch(_ context.Context, id string) (*store.Watch, error) {
	if id != "wat-1" {
		return nil, store.ErrNotFound
	}
	return &store.Watch{ID: "wat-1", MemberID: "m1", WorkspaceID: "ws-shop", TargetKind: protocol.WatchTargetRun, RunID: "run-1"}, nil
}

type fakeSnapshots struct {
	mu    sync.Mutex
	files []string
	err   error
	calls int
}

func (f *fakeSnapshots) SnapshotRun(context.Context, *domain.Run) ([]events.RunDiffPayload, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	p := events.RunDiffPayload{}
	for _, path := range f.files {
		p.Files = append(p.Files, events.FileDiffStat{Path: path})
	}
	return []events.RunDiffPayload{p}, nil
}

func newNarrowingService(t *testing.T, rules ...store.MemberRule) (*Service, *member, *ruleStore, *fakeSnapshots) {
	t.Helper()
	st := &ruleStore{memStore: newMemStore(), rules: rules, applied: map[string]int{}}
	snaps := &fakeSnapshots{}
	svc := New(Config{Dir: t.TempDir(), Store: st, Host: &fakeHost{}, Rules: st, Snapshots: snaps,
		Caller: func(domain.MemberID) tools.Caller { return &actionServer{} }})
	t.Cleanup(func() { _ = svc.Close() })
	return svc, inTurn(svc.member("m1")), st, snaps
}

func narrowRule(id, predicate string) store.MemberRule {
	return store.MemberRule{ID: id, Member: "m1", State: "active", Enforcement: "enforced", Direction: "narrow",
		Predicate: json.RawMessage(predicate), Words: "ask me first", CreatedAt: time.Now()}
}

// confirmCall runs call c through the approver, and returns the card it
// raised, if any, and the call's result once that card is declined.
func confirmCall(t *testing.T, svc *Service, m *member, c protocol.AssistantConfirmation) (*protocol.AssistantConfirmation, error) {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- svc.approver(m)(t.Context(), c) }()
	select {
	case err := <-done:
		return nil, err
	case <-time.After(300 * time.Millisecond):
	}
	card := pendingCards(t, svc, m)[0]
	if err := svc.Confirm(t.Context(), m.id, card.ID, false); err != nil {
		t.Fatal(err)
	}
	return &card, wait(t, done)
}

func inject() protocol.AssistantConfirmation {
	return protocol.AssistantConfirmation{Method: protocol.MethodRunInject, Summary: "Message run-1",
		Params: json.RawMessage(`{"run_id":"run-1","message":"rerun the tests"}`)}
}

func TestNarrowingBeatsApprovalRuleAndAutoApproval(t *testing.T) {
	svc, m, st, _ := newNarrowingService(t, narrowRule("rul-msg", `{"capability":"act.message"}`))
	autoApproves(st)
	card, err := confirmCall(t, svc, m, inject())
	if card == nil {
		t.Fatalf("auto-approval passed a narrowed call: %v", err)
	}
	if card.AskedBy == nil || card.AskedBy.RuleID != "rul-msg" || card.Rule != nil {
		t.Fatalf("card = %+v, want one asked by rul-msg with no approval-rule offer", card)
	}
	st.rules = nil
	if card, err := confirmCall(t, svc, m, inject()); card != nil || err != nil {
		t.Fatalf("without the rule: card %+v, err %v; want auto-approval", card, err)
	}
}

// The push and the Needs you item for a card a rule raised say that one
// of the member's rules made it wait, and carry no call text.
func TestNarrowingCardPushSaysARuleMadeItWait(t *testing.T) {
	svc, m, st, _ := newNarrowingService(t, narrowRule("rul-msg", `{"capability":"act.message"}`))
	autoApproves(st)
	done := make(chan error, 1)
	go func() { done <- svc.approver(m)(t.Context(), inject()) }()
	card := pendingCards(t, svc, m)[0]
	want := protocol.MethodRunInject + " waits for you because of one of your rules"
	pending, err := svc.PendingCards(t.Context(), m.id)
	if err != nil || len(pending) != 1 || pending[0].Summary != want || !pending[0].Private || !pending[0].SaysWhy {
		t.Fatalf("pushed cards = %+v, %v; want %q", pending, err, want)
	}
	if _, summary, serr := svc.CardState(t.Context(), m.id, card.ID); serr != nil || summary != want {
		t.Fatalf("card state summary = %q, %v; want %q", summary, serr, want)
	}
	if err = svc.Confirm(t.Context(), m.id, card.ID, false); err != nil {
		t.Fatal(err)
	}
	_ = wait(t, done)
}

// A restriction that holds every call in its scope holds env.save, which an
// approval rule or auto-approval may pass, when it covers every workspace;
// a typed predicate never matches it.
func TestHoldCoversEnvSave(t *testing.T) {
	held := narrowRule("rul-held", `{}`)
	held.Held, held.Words = true, ""
	svc, m, st, _ := newNarrowingService(t, held, narrowRule("rul-msg", `{"capability":"act.message"}`))
	autoApproves(st)
	save := protocol.AssistantConfirmation{Method: protocol.MethodEnvSave, Summary: "Save the environment"}
	card, _ := confirmCall(t, svc, m, save)
	if card == nil || card.AskedBy == nil || card.AskedBy.RuleID != "rul-held" {
		t.Fatalf("env.save under a held restriction = %+v; want a card asked by rul-held", card)
	}
	st.mu.Lock()
	st.rules = st.rules[1:]
	st.mu.Unlock()
	if card, err := confirmCall(t, svc, m, save); card != nil || err != nil {
		t.Fatalf("env.save under a typed rule = %+v, %v; want auto-approval", card, err)
	}
}

func TestNarrowingTakesFreshSnapshotForPathRule(t *testing.T) {
	svc, m, st, snaps := newNarrowingService(t, narrowRule("rul-mig", `{"path_glob":["**/migrations/**"]}`))
	autoApproves(st)
	snaps.files = []string{"db/migrations/0003.sql"}
	card, _ := confirmCall(t, svc, m, inject())
	if card == nil || card.AskedBy == nil || card.AskedBy.RuleID != "rul-mig" || snaps.calls != 1 {
		t.Fatalf("card = %+v after %d snapshots; want a card from a fresh snapshot", card, snaps.calls)
	}
	snaps.files = []string{"web/app.ts"}
	if got, err := confirmCall(t, svc, m, inject()); got != nil || err != nil {
		t.Fatalf("a change outside the glob: card %+v, err %v", got, err)
	}
	snaps.err = errors.New("checkout /workspace: timed out")
	card, _ = confirmCall(t, svc, m, inject())
	if card == nil || card.AskedBy == nil || !card.AskedBy.PathRead || !strings.Contains(card.AskedBy.Error, "timed out") {
		t.Fatalf("an unreadable checkout: card %+v; want a card naming the error", card)
	}

	svc2, m2, st2, snaps2 := newNarrowingService(t, narrowRule("rul-launch", `{"capability":"act.launch"}`))
	autoApproves(st2)
	if card, err := confirmCall(t, svc2, m2, inject()); card != nil || err != nil || snaps2.calls != 0 {
		t.Fatalf("no path rule: card %+v, err %v, %d snapshots", card, err, snaps2.calls)
	}
}

func TestNarrowingStoreErrorRaisesCard(t *testing.T) {
	svc, m, st, _ := newNarrowingService(t)
	autoApproves(st)
	st.readErr = errors.New("database is locked")
	card, _ := confirmCall(t, svc, m, inject())
	if card == nil || card.AskedBy == nil || card.AskedBy.Error != "database is locked" || card.AskedBy.RuleID != "" {
		t.Fatalf("card = %+v; want a card with the real error", card)
	}
}

func TestNarrowingCountsApplied(t *testing.T) {
	svc, m, st, _ := newNarrowingService(t, narrowRule("rul-q", `{"capability":"answer.questions"}`), narrowRule("rul-msg", `{"capability":"act.message"}`))
	autoApproves(st)
	for range 2 {
		if card, _ := confirmCall(t, svc, m, inject()); card == nil {
			t.Fatal("no card")
		}
	}
	if st.applied["rul-msg"] != 2 || st.applied["rul-q"] != 0 {
		t.Fatalf("applied = %v", st.applied)
	}
}

func TestNarrowingPicksNarrowestScope(t *testing.T) {
	wide := narrowRule("rul-all", `{}`)
	ws := narrowRule("rul-ws", `{}`)
	ws.Workspace = "ws-shop"
	facts := narrowRule("rul-ws-facts", `{"capability":"act.message"}`)
	facts.Workspace = "ws-shop"
	other := narrowRule("rul-other", `{}`)
	other.Member = "m2"
	svc, m, st, _ := newNarrowingService(t, wide, ws, facts, other)
	autoApproves(st)
	card, _ := confirmCall(t, svc, m, inject())
	if card == nil || card.AskedBy.RuleID != "rul-ws-facts" {
		t.Fatalf("card = %+v; want the workspace rule with the most facts", card)
	}
}

func TestCardWordsNotStored(t *testing.T) {
	svc, m, st, _ := newNarrowingService(t, narrowRule("rul-msg", `{"capability":"act.message"}`))
	autoApproves(st)
	card, _ := confirmCall(t, svc, m, inject())
	if card == nil || card.AskedBy.Words != "ask me first" {
		t.Fatalf("served card = %+v; want the rule's words read when served", card)
	}
	st.memStore.mu.Lock()
	defer st.memStore.mu.Unlock()
	for _, c := range st.cards {
		b, _ := json.Marshal(c)
		if strings.Contains(string(b), "ask me first") || !strings.Contains(string(b), "rul-msg") {
			t.Fatalf("stored card = %s; want the rule id and no words", b)
		}
	}
}

func TestConnectorCannotEchoNarrowing(t *testing.T) {
	svc, _, _, _ := newNarrowingService(t)
	c := Card{AssistantConfirmation: inject()}
	c.AskedBy = &protocol.AssistantAskedBy{RuleID: "rul-msg"}
	got, err := svc.connectorCard(t.Context(), "m1", c)
	if err != nil || !got.CloudfieldOnly || got.Text != "" {
		t.Fatalf("connector card = %+v, %v; want it decided only in Cloudfield", got, err)
	}
}

// autoApproves turns auto-approval on, so a call no rule narrows passes.
func autoApproves(st *ruleStore) { st.settings["m1"] = store.AssistantSettings{AutoApprove: true} }

// With -assistant-memory off after a rule was saved, with the member's
// memory off and in a temporary chat, the rule still turns its call into a
// card; a new rule request is refused while the switch is off.
func TestNarrowingWhileSwitchOff(t *testing.T) {
	svc, m, st, _ := newNarrowingService(t, narrowRule("rul-msg", `{"capability":"act.message"}`))
	if svc.cfg.Memory {
		t.Fatal("the service has -assistant-memory on")
	}
	st.settings["m1"] = store.AssistantSettings{AutoApprove: true}
	for _, setup := range []string{"switch off", "memory off", "temporary chat"} {
		switch setup {
		case "memory off":
			st.settings["m1"] = store.AssistantSettings{AutoApprove: true, PreferencesEnabled: false}
		case "temporary chat":
			if err := st.SetAssistantTemporary(t.Context(), "m1", true); err != nil {
				t.Fatal(err)
			}
		}
		card, err := confirmCall(t, svc, m, inject())
		if card == nil || card.AskedBy == nil || card.AskedBy.RuleID != "rul-msg" {
			t.Fatalf("%s: card %+v, err %v; want a card asked by rul-msg", setup, card, err)
		}
	}
	_, perr := svc.presentCaller(m, noLevels(svc), nil).Call(t.Context(), protocol.MethodAssistantPresent,
		json.RawMessage(`{"v":1,"kind":"rule","key":"k-1","rule":{"words":"ask me before you message a session","scope":{}}}`))
	if perr == nil || perr.Message != "`assistant.present`: screen requests are not switched on on this server" {
		t.Fatalf("a rule request while off = %+v; want the off refusal", perr)
	}
}

// A relaying watch is matched on the session it watches: named in the
// create's target, or read from the stored watch on an update.
func TestNarrowingReadsTheWatchedSession(t *testing.T) {
	svc, m, _, _ := newNarrowingService(t, narrowRule("rul-msg", `{"capability":"act.message","repo":"ws-shop"}`))
	for _, c := range []protocol.AssistantConfirmation{
		{Method: protocol.MethodWatchCreate, Summary: "Watch run-1",
			Params: json.RawMessage(`{"target":{"kind":"run","run_id":"run-1"},"relay_to":["run-1"]}`)},
		{Method: protocol.MethodWatchUpdate, Summary: "Relay wat-1", Params: json.RawMessage(`{"watch_id":"wat-1","relay_to":["run-1"]}`)},
	} {
		card, _ := confirmCall(t, svc, m, c)
		if card == nil || card.AskedBy == nil || card.AskedBy.RuleID != "rul-msg" || card.AskedBy.Error != "" {
			t.Fatalf("%s card = %+v; want one asked by rul-msg with no error", c.Method, card)
		}
	}
}
