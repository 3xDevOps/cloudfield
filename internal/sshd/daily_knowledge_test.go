package sshd

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	grants "github.com/3xDevOps/cloudfield/internal/grant"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// knowledgeEnv is a server with assistant-actions on and team memory,
// whose workspace has knowledge switched on, and Bob, a collaborator in it.
func knowledgeEnv(t *testing.T) (*testEnv, *domain.Member) {
	t.Helper()
	ctx := context.Background()
	e := portableEnv(t, func(c *Config) { c.AssistantActions = true })
	err := e.db.SetWorkspaceKnowledge(ctx, e.ws.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	if err = e.db.GrantWorkspace(ctx, e.ws.ID, bob.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	return e, bob
}

// assistantKnowledge calls method as member's Assistant, under card when
// it is set.
func assistantKnowledge(t *testing.T, e *testEnv, member domain.MemberID, card, method string, params any) (json.RawMessage, *protocol.Error) {
	t.Helper()
	ctx := t.Context()
	if card != "" {
		ctx = grants.WithVoucher(ctx, grants.Voucher{Card: card})
	}
	return e.srv.AssistantLocal(member).Call(ctx, method, repoParams(t, params))
}

// proposalCard reads the card of p for member and adds it, running, as
// card-1; it returns the params pinned to it.
func proposalCard(t *testing.T, e *testEnv, member domain.MemberID, p protocol.KnowledgeWriteParams) (protocol.DailyKnowledgeCardResult, json.RawMessage) {
	t.Helper()
	raw, perr := assistantKnowledge(t, e, member, "", protocol.MethodDailyKnowledgeCard, p)
	if perr != nil {
		t.Fatal(perr)
	}
	var card protocol.DailyKnowledgeCardResult
	if err := json.Unmarshal(raw, &card); err != nil {
		t.Fatal(err)
	}
	pinned := repoParams(t, card.Params)
	now := time.Now()
	if err := e.db.AddAssistantCard(t.Context(), &store.AssistantCard{ID: "card-1", MemberID: member, Method: protocol.MethodDailyKnowledgePropose,
		Params: string(pinned), Card: "{}", Origin: "{}", State: protocol.AssistantCardRunning, CreatedAt: now, ExpiresAt: now.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	return card, pinned
}

func proposals(t *testing.T, e *testEnv) []protocol.KnowledgeItem {
	t.Helper()
	raw, perr := callJSON(t, e, e.member.ID, protocol.MethodKnowledgeList, protocol.KnowledgeListParams{WorkspaceID: string(e.ws.ID), State: "proposed"})
	if perr != nil {
		t.Fatal(perr)
	}
	var out protocol.KnowledgeListResult
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out.Items
}

func ruleText(text string) protocol.KnowledgeWriteParams {
	return protocol.KnowledgeWriteParams{Type: "rule", Text: text}
}

func TestDailyKnowledgeOnlyOnTheAssistantSocket(t *testing.T) {
	t.Parallel()
	e, bob := knowledgeEnv(t)
	p := ruleText("Run the tests.")
	p.WorkspaceID = string(e.ws.ID)
	read := protocol.DailyKnowledgeReadParams{Action: protocol.DailyKnowledgeList, WorkspaceID: string(e.ws.ID)}
	params := map[string]any{protocol.MethodDailyKnowledgeRead: read, protocol.MethodDailyKnowledgeCard: p, protocol.MethodDailyKnowledgePropose: p}
	connector := e.srv.ConnectorLocal(ConnectorGrant{Member: bob.ID}, "con-test", "ChatGPT", []string{ConnectorScopeRead, ConnectorScopeWrite, ConnectorScopeControl})
	for method, param := range params {
		if _, perr := callJSON(t, e, bob.ID, method, param); perr == nil || perr.Code != protocol.CodeMethodNotFound {
			t.Errorf("%s from the member's own client = %v, want method not found", method, perr)
		}
		if _, perr := connector.Call(t.Context(), method, repoParams(t, param)); perr == nil {
			t.Errorf("%s from a connector passed", method)
		}
	}
	e.srv.cfg.AssistantActions = false
	for method, param := range params {
		if _, perr := assistantKnowledge(t, e, bob.ID, "", method, param); perr == nil || perr.Code != protocol.CodeMethodNotFound {
			t.Errorf("%s from the Assistant with assistant-actions off = %v, want method not found", method, perr)
		}
	}
	e.srv.cfg.AssistantActions = true
	if _, perr := assistantKnowledge(t, e, bob.ID, "", protocol.MethodDailyKnowledgeRead, read); perr != nil {
		t.Errorf("read from the Assistant = %v", perr)
	}
	if got := proposals(t, e); len(got) != 0 {
		t.Errorf("proposals written: %+v", got)
	}
}

func TestDailyKnowledgeRefusesWhenTheSwitchIsOff(t *testing.T) {
	t.Parallel()
	e, bob := knowledgeEnv(t)
	if err := e.db.SetWorkspaceKnowledge(t.Context(), e.ws.ID, false); err != nil {
		t.Fatal(err)
	}
	p := ruleText("Run the tests.")
	p.WorkspaceID = string(e.ws.ID)
	for _, tc := range []struct {
		method, name string
		params       any
	}{
		{protocol.MethodDailyKnowledgeRead, protocol.MethodDailyKnowledgeRead, protocol.DailyKnowledgeReadParams{Action: protocol.DailyKnowledgeList, WorkspaceID: string(e.ws.ID)}},
		{protocol.MethodDailyKnowledgeCard, protocol.MethodDailyKnowledgePropose, p},
	} {
		want := tc.name + ": knowledge is not switched on in " + e.ws.Name
		if _, perr := assistantKnowledge(t, e, bob.ID, "", tc.method, tc.params); perr == nil || perr.Message != want {
			t.Errorf("%s with knowledge off = %v, want %q", tc.method, perr, want)
		}
	}
}

func TestProposeRefusesWhenTheSwitchTurnedOffWhileWaiting(t *testing.T) {
	t.Parallel()
	e, bob := knowledgeEnv(t)
	p := ruleText("Run the tests.")
	p.WorkspaceID = string(e.ws.ID)
	_, pinned := proposalCard(t, e, bob.ID, p)
	if err := e.db.SetWorkspaceKnowledge(t.Context(), e.ws.ID, false); err != nil {
		t.Fatal(err)
	}
	want := protocol.MethodDailyKnowledgePropose + ": knowledge is not switched on in " + e.ws.Name
	if _, perr := e.srv.AssistantLocal(bob.ID).Call(grants.WithVoucher(t.Context(), grants.Voucher{Card: "card-1"}), protocol.MethodDailyKnowledgePropose, pinned); perr == nil || perr.Message != want {
		t.Fatalf("propose after knowledge went off = %v, want %q", perr, want)
	}
	if got := proposals(t, e); len(got) != 0 {
		t.Errorf("proposals written: %+v", got)
	}
}

func TestDailyKnowledgeProposeRefusesARevision(t *testing.T) {
	t.Parallel()
	e, bob := knowledgeEnv(t)
	p := ruleText("Run the tests.")
	p.WorkspaceID, p.ID, p.ExpectedVersion = string(e.ws.ID), "k-1", 1
	want := protocol.MethodDailyKnowledgePropose + ": propose a new rule; change rule k-1 in Knowledge"
	for _, method := range []string{protocol.MethodDailyKnowledgeCard, protocol.MethodDailyKnowledgePropose} {
		if _, perr := assistantKnowledge(t, e, bob.ID, "card-1", method, p); perr == nil || perr.Message != want {
			t.Errorf("%s of a revision = %v, want %q", method, perr, want)
		}
	}
}

func TestProposeRefusesAfterARoleChange(t *testing.T) {
	t.Parallel()
	e, bob := knowledgeEnv(t)
	p := ruleText("Run the tests.")
	p.WorkspaceID = string(e.ws.ID)
	_, pinned := proposalCard(t, e, bob.ID, p)
	if _, err := e.db.SetMemberRole(t.Context(), bob.ID, domain.RoleViewer, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if _, perr := e.srv.AssistantLocal(bob.ID).Call(grants.WithVoucher(t.Context(), grants.Voucher{Card: "card-1"}), protocol.MethodDailyKnowledgePropose, pinned); perr == nil || !strings.Contains(perr.Message, "permission denied") {
		t.Fatalf("propose after Bob became a viewer = %v, want permission denied", perr)
	}
	if got := proposals(t, e); len(got) != 0 {
		t.Errorf("proposals written: %+v", got)
	}
}

// TestDailyKnowledgeProposalWaitsAsTheMembers: an approved proposal is
// saved as the member's, waiting for a person, and audited as the
// Assistant's; without its running card nothing is saved.
func TestDailyKnowledgeProposalWaitsAsTheMembers(t *testing.T) {
	t.Parallel()
	e, bob := knowledgeEnv(t)
	p := ruleText("  Run the dashboard tests after a component change.\n")
	p.WorkspaceID, p.Scope = string(e.ws.ID), "member"
	card, pinned := proposalCard(t, e, bob.ID, p)
	if card.Params.Text != "Run the dashboard tests after a component change." || card.Params.ScopeRef != string(bob.ID) {
		t.Errorf("pinned params = %+v, want the trimmed text and Bob's scope", card.Params)
	}
	for label, want := range map[string]string{"Applies to": "Your sessions", "Kind": "Rule", "Who approves": "You or a workspace admin, in Knowledge"} {
		if got := cardLine(card.Card, label); got != want {
			t.Errorf("line %s = %q, want %q", label, got, want)
		}
	}
	if card.Card.Body == nil || card.Card.Body.Text != card.Params.Text || card.Card.Target.Label != e.ws.Name {
		t.Errorf("card = %+v, want the whole text in %s", card.Card, e.ws.Name)
	}
	if _, perr := e.srv.AssistantLocal(bob.ID).Call(t.Context(), protocol.MethodDailyKnowledgePropose, pinned); perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("propose without its card = %v, want denied", perr)
	}
	raw, perr := e.srv.AssistantLocal(bob.ID).Call(grants.WithVoucher(t.Context(), grants.Voucher{Card: "card-1"}), protocol.MethodDailyKnowledgePropose, pinned)
	if perr != nil {
		t.Fatal(perr)
	}
	var out protocol.KnowledgeItemResult
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if out.Item.State != "proposed" || out.Item.AuthorID != string(bob.ID) || out.Item.Body != card.Params.Text {
		t.Errorf("saved %+v, want Bob's proposal of the card's text", out.Item)
	}
	entries, err := e.db.ListAudit(t.Context(), store.AuditQuery{Member: bob.ID, Method: protocol.MethodDailyKnowledgePropose, Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) == 0 || entries[0].Via != ViaAssistant || entries[0].Target != out.Item.ID || entries[0].WorkspaceID != string(e.ws.ID) {
		t.Errorf("audit = %+v, want the Assistant's proposal of %s", entries, out.Item.ID)
	}
}

func TestDailyKnowledgeCardRefusesTextOverTheLimit(t *testing.T) {
	t.Parallel()
	e, bob := knowledgeEnv(t)
	p := ruleText(strings.Repeat("x", store.KnowledgeMaxRuleBodyBytes+1))
	p.WorkspaceID = string(e.ws.ID)
	want := "text is 2049 bytes; a rule holds at most 2048"
	if _, perr := assistantKnowledge(t, e, bob.ID, "", protocol.MethodDailyKnowledgeCard, p); perr == nil || !strings.Contains(perr.Message, want) {
		t.Fatalf("card of an over-long rule = %v, want %q", perr, want)
	}
}

func TestTeamKnowledgeListFiltersDirectivesAmongRules(t *testing.T) {
	t.Parallel()
	e, bob := knowledgeEnv(t)
	ws := string(e.ws.ID)
	expires := time.Now().Add(time.Hour)
	for _, p := range []protocol.KnowledgeWriteParams{
		{WorkspaceID: ws, Type: "rule", Text: "Always run the tests."},
		{WorkspaceID: ws, Type: "rule", Text: "Freeze merges today.", Directive: true, ExpiresAt: &expires},
	} {
		if _, perr := callJSON(t, e, e.member.ID, protocol.MethodKnowledgeWrite, p); perr != nil {
			t.Fatal(perr)
		}
	}
	list := func(typ string, directive *bool) ([]string, *protocol.Error) {
		raw, perr := assistantKnowledge(t, e, bob.ID, "", protocol.MethodDailyKnowledgeRead,
			protocol.DailyKnowledgeReadParams{Action: protocol.DailyKnowledgeList, WorkspaceID: ws, Type: typ, Directive: directive})
		if perr != nil {
			return nil, perr
		}
		var out protocol.DailyKnowledgeReadResult
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		var bodies []string
		for _, it := range out.Items {
			bodies = append(bodies, it.Body)
		}
		return bodies, nil
	}
	yes, no := true, false
	for _, tc := range []struct {
		directive *bool
		want      string
	}{{&yes, "Freeze merges today."}, {&no, "Always run the tests."}, {nil, "Freeze merges today.|Always run the tests."}} {
		got, perr := list("rule", tc.directive)
		if perr != nil || strings.Join(got, "|") != tc.want {
			t.Errorf("rules with directive %v = %v, %v; want %s", tc.directive, got, perr, tc.want)
		}
	}
	if _, perr := list("", &yes); perr == nil || perr.Code != protocol.CodeInvalidParams {
		t.Errorf("directive without type rule = %v, want invalid params", perr)
	}
}
