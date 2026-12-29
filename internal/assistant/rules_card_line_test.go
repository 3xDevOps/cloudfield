package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

// runCaller answers run.get and workspace.get for one session from the store.
type runCaller struct {
	db  *store.DB
	run *domain.Run
}

func (c runCaller) Call(ctx context.Context, method string, _ json.RawMessage) (json.RawMessage, *protocol.Error) {
	switch method {
	case protocol.MethodRunGet:
		return json.RawMessage(`{"run":{"id":"` + string(c.run.ID) + `","member_id":"` + string(c.run.MemberID) + `","workspace_id":"` + string(c.run.WorkspaceID) + `"}}`), nil
	case protocol.MethodWorkspaceGet:
		ws, err := c.db.GetWorkspace(ctx, c.run.WorkspaceID)
		if err != nil {
			return nil, &protocol.Error{Code: protocol.CodeInternal, Message: err.Error()}
		}
		return json.RawMessage(`{"workspace":{"id":"` + string(ws.ID) + `","name":"` + ws.Name + `"}}`), nil
	}
	return json.RawMessage(`{}`), nil
}

type ruleCardFixture struct {
	db      *store.DB
	svc     *Service
	m       *member
	a       *domain.Member
	ws      *domain.Workspace
	message protocol.AssistantConfirmation
}

// newRuleCardFixture is a real store with member-a, her conversation, and
// her running session in shop that the Assistant messages.
func newRuleCardFixture(t *testing.T) ruleCardFixture {
	t.Helper()
	ctx := t.Context()
	db, err := storetest.Open(filepath.Join(t.TempDir(), "cloudfield.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	a := &domain.Member{DisplayName: "member-a", TailnetLogin: "member-a@example.com", Color: "#3cb44b", Role: domain.RoleCollaborator}
	if err = db.CreateMember(ctx, a); err != nil {
		t.Fatal(err)
	}
	if err = db.PutAssistantSession(ctx, &store.AssistantSession{MemberID: a.ID, Agent: "claude", HarnessSessionID: "sess-a"}); err != nil {
		t.Fatal(err)
	}
	ws := &domain.Workspace{Name: "shop", BaseBranch: domain.DefaultBaseBranch}
	if err = db.CreateWorkspace(ctx, ws); err != nil {
		t.Fatal(err)
	}
	run := &domain.Run{WorkspaceID: ws.ID, MemberID: a.ID, Task: "fix the cart total", Harness: "claude", Mode: domain.LaunchACP, Status: domain.RunRunning}
	if err = db.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	caller := runCaller{db: db, run: run}
	svc := New(Config{Dir: t.TempDir(), Store: db, Host: &fakeHost{}, Rules: db, Caller: func(domain.MemberID) tools.Caller { return caller }})
	t.Cleanup(func() { _ = svc.Close() })
	m := inTurn(svc.member(a.ID))
	message := protocol.AssistantConfirmation{Method: protocol.MethodRunInject, Summary: "Message " + string(run.ID),
		Params: json.RawMessage(`{"run_id":"` + string(run.ID) + `","message":"rerun the tests"}`)}
	return ruleCardFixture{db: db, svc: svc, m: m, a: a, ws: ws, message: message}
}

// saveApprovalRule saves the approval rule the message's card offers.
func (f ruleCardFixture) saveApprovalRule(t *testing.T) {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- f.svc.approver(f.m)(t.Context(), f.message) }()
	first := pendingCards(t, f.svc, f.m)[0]
	if _, err := f.svc.ApproveAlways(t.Context(), f.a.ID, first.ID); err != nil {
		t.Fatal(err)
	}
	if err := wait(t, done); err != nil {
		t.Fatal(err)
	}
}

func (f ruleCardFixture) addRule(t *testing.T, words string) {
	t.Helper()
	if _, err := f.db.AddMemberRule(t.Context(), store.RuleWrite{Member: f.a.ID, Words: words, Source: "settings", SaidAt: time.Now(),
		Workspace: f.ws.ID, Predicate: json.RawMessage(`{"capability":"act.message"}`), Actor: store.RuleActor{Via: "dashboard"}}); err != nil {
		t.Fatal(err)
	}
}

// A call an enforced rule covers asks under an approval rule and with
// auto-approval on, and its card cannot save another approval rule.
func TestEnforcedRuleAsksUnderApprovalRuleAndAutoApproval(t *testing.T) {
	f := newRuleCardFixture(t)
	ctx := t.Context()
	f.saveApprovalRule(t)
	if err := f.db.PutAssistantSettings(ctx, f.a.ID, store.AssistantSettings{AutoApprove: true}); err != nil {
		t.Fatal(err)
	}
	if card, err := confirmCall(t, f.svc, f.m, f.message); card != nil || err != nil {
		t.Fatalf("without a rule: card %+v, err %v; want the call passed", card, err)
	}
	f.addRule(t, "ask me before you message my sessions in shop")
	for range 2 {
		done := make(chan error, 1)
		go func() { done <- f.svc.approver(f.m)(ctx, f.message) }()
		card := pendingCards(t, f.svc, f.m)[0]
		if card.AskedBy == nil || card.Rule != nil {
			t.Fatalf("card = %+v; want one the rule asked, with no approval-rule offer", card)
		}
		if _, err := f.svc.ApproveAlways(ctx, f.a.ID, card.ID); !errors.Is(err, ErrNoRule) {
			t.Fatalf("Always approve on the rule's card = %v; want %v", err, ErrNoRule)
		}
		if err := f.svc.Confirm(ctx, f.a.ID, card.ID, false); err != nil {
			t.Fatal(err)
		}
		if err := wait(t, done); err == nil {
			t.Fatal("a declined call ran")
		}
	}
}

func TestRuleCardNamesTheRuleThatAsked(t *testing.T) {
	f := newRuleCardFixture(t)
	ctx, svc, m, a, message := t.Context(), f.svc, f.m, f.a, f.message
	f.saveApprovalRule(t)
	if card, cerr := confirmCall(t, svc, m, message); card != nil || cerr != nil {
		t.Fatalf("under the saved approval rule: card %+v, err %v; want the call passed", card, cerr)
	}

	words := "ask me before you message my sessions in shop"
	f.addRule(t, words)
	done := make(chan error, 1)
	go func() { done <- svc.approver(m)(ctx, message) }()
	card := pendingCards(t, svc, m)[0]
	want := `Asked because of your rule: "` + words + `"`
	if card.AskedBy == nil || card.AskedBy.Line != want {
		t.Fatalf("card asked by %+v; want the line %q", card.AskedBy, want)
	}
	pushed, err := svc.PendingCards(ctx, a.ID)
	if err != nil || len(pushed) != 1 || !pushed[0].Private || strings.Contains(pushed[0].Summary, words) {
		t.Fatalf("pushed = %+v, %v; want a private push without the rule's words", pushed, err)
	}
	stored, err := svc.Card(ctx, a.ID, card.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got, cerr := svc.connectorCard(ctx, a.ID, stored); cerr != nil || !got.CloudfieldOnly || strings.Contains(got.Text, words) {
		t.Fatalf("connector card = %+v, %v; want it decided only in Cloudfield", got, cerr)
	}
	if err = svc.Confirm(ctx, a.ID, card.ID, false); err != nil {
		t.Fatal(err)
	}
	_ = wait(t, done)
}

func TestRuleCardLineFollowsTheRule(t *testing.T) {
	for _, tc := range []struct {
		name string
		a    protocol.AssistantAskedBy
		err  error
		want string
	}{
		{"words", protocol.AssistantAskedBy{RuleID: "rul-1", Words: "ask me first"}, nil, `Asked because of your rule: "ask me first"`},
		{"held", protocol.AssistantAskedBy{RuleID: "rul-1", Held: true}, nil, "Asked because of a restriction you kept"},
		{"overflow", protocol.AssistantAskedBy{RuleID: "rul-1", Overflow: true, Words: "ask me first"}, nil,
			`Asked because your rule "ask me first" did not fit in what I load. Review your rules on the Rules page in Settings.`},
		{"store error", protocol.AssistantAskedBy{Error: "database is locked"}, nil, "Asked because your rules could not be read: database is locked"},
		{"rule read error", protocol.AssistantAskedBy{RuleID: "rul-1"}, errors.New("database is locked"), "Asked because your rules could not be read: database is locked"},
		{"path read error", protocol.AssistantAskedBy{RuleID: "rul-1", Words: "ask me first", PathRead: true, Error: "timed out"}, nil,
			`Asked because your rule "ask me first" needs the session's changed files, and they could not be read: timed out`},
		{"no words", protocol.AssistantAskedBy{RuleID: "rul-1"}, nil, ""},
	} {
		if got := askedByLine(tc.a, tc.err); got != tc.want {
			t.Errorf("%s: line = %q; want %q", tc.name, got, tc.want)
		}
	}
}
