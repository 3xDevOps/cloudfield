package sshd

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	grants "github.com/cloudfield-ai/cloudfield/internal/grant"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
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
	raw, perr := assistantKnowledge(t, e, member, "", protocol.MethodDailyKnowledgeCard, protocol.DailyKnowledgeCardParams{Proposal: p})
	if perr != nil {
		t.Fatal(perr)
	}
	var card protocol.DailyKnowledgeCardResult
	if err := json.Unmarshal(raw, &card); err != nil {
		t.Fatal(err)
	}
	pinned := repoParams(t, card.Params)
	shown := repoParams(t, protocol.AssistantConfirmation{ID: "card-1", Method: protocol.MethodDailyKnowledgePropose, Params: pinned, Daily: &card.Card})
	now := time.Now()
	if err := e.db.AddAssistantCard(t.Context(), &store.AssistantCard{ID: "card-1", MemberID: member, Method: protocol.MethodDailyKnowledgePropose,
		Params: string(pinned), Card: string(shown), Origin: "{}", State: protocol.AssistantCardRunning, CreatedAt: now, ExpiresAt: now.Add(time.Hour)}); err != nil {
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
	params := map[string]any{protocol.MethodDailyKnowledgeRead: read, protocol.MethodDailyKnowledgeCard: protocol.DailyKnowledgeCardParams{Proposal: p}, protocol.MethodDailyKnowledgePropose: p}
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
		{protocol.MethodDailyKnowledgeCard, protocol.MethodDailyKnowledgePropose, protocol.DailyKnowledgeCardParams{Proposal: p}},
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
	for method, params := range map[string]any{protocol.MethodDailyKnowledgeCard: protocol.DailyKnowledgeCardParams{Proposal: p}, protocol.MethodDailyKnowledgePropose: p} {
		if _, perr := assistantKnowledge(t, e, bob.ID, "card-1", method, params); perr == nil || perr.Message != want {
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

// TestKnowledgeProposalAuditNamesTheCard: an approved proposal is saved
// as the member's, waiting for a person, and audited as the Assistant's
// with the card a person approved; without its running card nothing is
// saved.
func TestKnowledgeProposalAuditNamesTheCard(t *testing.T) {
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
	if len(entries) == 0 || entries[0].Via != ViaAssistant || entries[0].Target != out.Item.ID || entries[0].WorkspaceID != string(e.ws.ID) ||
		entries[0].Approval != store.ApprovalCard || entries[0].CardID != "card-1" {
		t.Errorf("audit = %+v, want the Assistant's proposal of %s", entries, out.Item.ID)
	}
}

func TestDailyKnowledgeCardRefusesTextOverTheLimit(t *testing.T) {
	t.Parallel()
	e, bob := knowledgeEnv(t)
	p := ruleText(strings.Repeat("x", store.KnowledgeMaxRuleBodyBytes+1))
	p.WorkspaceID = string(e.ws.ID)
	want := "text is 2049 bytes; a rule holds at most 2048"
	if _, perr := assistantKnowledge(t, e, bob.ID, "", protocol.MethodDailyKnowledgeCard, protocol.DailyKnowledgeCardParams{Proposal: p}); perr == nil || !strings.Contains(perr.Message, want) {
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

// knowledgeTools is member's tool socket over e's server.
func knowledgeTools(e *testEnv, member domain.MemberID) *tools.Server {
	return &tools.Server{Caller: e.srv.AssistantLocal(member), Member: string(member), Access: true, Actions: true}
}

// summarized is the card member's tool socket makes of a proposal of p.
func summarized(t *testing.T, s *tools.Server, p protocol.KnowledgeWriteParams) protocol.AssistantConfirmation {
	t.Helper()
	c := protocol.AssistantConfirmation{Method: protocol.MethodDailyKnowledgePropose, Params: repoParams(t, p)}
	if perr := s.Summarize(t.Context(), &c); perr != nil {
		t.Fatal(perr)
	}
	if perr := s.Recheck(t.Context(), c); perr != nil {
		t.Fatalf("recheck with nothing changed = %v", perr)
	}
	return c
}

func writeRule(t *testing.T, e *testEnv, p protocol.KnowledgeWriteParams) protocol.KnowledgeItem {
	t.Helper()
	p.WorkspaceID = string(e.ws.ID)
	raw, perr := callJSON(t, e, e.member.ID, protocol.MethodKnowledgeWrite, p)
	if perr != nil {
		t.Fatal(perr)
	}
	var out protocol.KnowledgeItemResult
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out.Item
}

func TestKnowledgeCardTreatsHiddenMembersAsMissing(t *testing.T) {
	t.Parallel()
	e, bob := knowledgeEnv(t)
	_, carol := addMember(t, e, "Carol", domain.RoleCollaborator, false)
	for _, ref := range []domain.MemberID{carol.ID, "m-missing"} {
		p := ruleText("Run the tests.")
		p.WorkspaceID, p.Scope, p.ScopeRef = string(e.ws.ID), "member", string(ref)
		_, perr := assistantKnowledge(t, e, bob.ID, "", protocol.MethodDailyKnowledgeCard, protocol.DailyKnowledgeCardParams{Proposal: p})
		want := protocol.MethodDailyKnowledgePropose + ": no member " + string(ref)
		if perr == nil || perr.Code != protocol.CodeNotFound || perr.Message != want {
			t.Errorf("card for the sessions of %s = %v, want %q", ref, perr, want)
		}
	}
}

func TestKnowledgeCardNamesTheOwnerAndRefusesAfterHandoff(t *testing.T) {
	t.Parallel()
	e, bob := knowledgeEnv(t)
	_, carol := addMember(t, e, "Carol", domain.RoleCollaborator, false)
	if err := e.db.GrantWorkspace(t.Context(), e.ws.ID, carol.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	ada, carolName := "Ada ("+string(e.member.ID)+")", "Carol ("+string(carol.ID)+")"
	member := ruleText("Run the tests.")
	member.WorkspaceID, member.Scope, member.ScopeRef = string(e.ws.ID), "member", string(carol.ID)
	card, _ := proposalCard(t, e, bob.ID, member)
	for label, want := range map[string]string{"Applies to": "The sessions of " + carolName, "Who approves": carolName + " or a workspace admin, in Knowledge"} {
		if got := cardLine(card.Card, label); got != want {
			t.Errorf("member scope line %s = %q, want %q", label, got, want)
		}
	}
	p := ruleText("Run the tests.")
	p.WorkspaceID, p.Scope, p.ScopeRef = string(e.ws.ID), "run", string(e.run.ID)
	s := knowledgeTools(e, bob.ID)
	c := summarized(t, s, p)
	for label, want := range map[string]string{"Applies to": "Session " + string(e.run.ID) + ", owned by " + ada, "Who approves": ada + " or a workspace admin, in Knowledge"} {
		if got := cardLine(*c.Daily, label); got != want {
			t.Errorf("session scope line %s = %q, want %q", label, got, want)
		}
	}
	if err := e.db.TransferRun(t.Context(), e.run.ID, carol.ID); err != nil {
		t.Fatal(err)
	}
	want := "Nothing was run: Session owner changed after the card was made. It was " + string(e.member.ID) + "; it is now " + string(carol.ID) + "."
	if perr := s.Recheck(t.Context(), c); perr == nil || perr.Message != want {
		t.Fatalf("recheck after a handoff = %v, want %q", perr, want)
	}
}

func TestKnowledgeProposalRefusesAfterKnowledgeRevisionChanges(t *testing.T) {
	t.Parallel()
	e, bob := knowledgeEnv(t)
	old := writeRule(t, e, ruleText("Run the unit tests."))
	p := ruleText("Run the dashboard tests.")
	p.WorkspaceID = string(e.ws.ID)
	s := knowledgeTools(e, bob.ID)
	c := summarized(t, s, p)
	writeRule(t, e, protocol.KnowledgeWriteParams{ID: old.ID, ExpectedVersion: old.Version, Type: "rule", Text: "Run the unit tests twice."})
	if perr := s.Recheck(t.Context(), c); perr == nil || !strings.HasPrefix(perr.Message, "Nothing was run: Rules in this scope changed after the card was made.") {
		t.Fatalf("recheck after a rule in the scope changed = %v, want refused", perr)
	}
}

func TestKnowledgeCardRefusesEqualRulesBeforeApproval(t *testing.T) {
	t.Parallel()
	e, bob := knowledgeEnv(t)
	active := writeRule(t, e, ruleText("Run the unit tests."))
	pending := ruleText("Run the dashboard tests.")
	pending.WorkspaceID = string(e.ws.ID)
	if _, perr := callJSON(t, e, bob.ID, protocol.MethodKnowledgePropose, pending); perr != nil {
		t.Fatal(perr)
	}
	for text, want := range map[string]string{"Run the unit tests.": "an equal rule is already active in this scope: " + active.ID, "Run the dashboard tests.": "an equal rule is already proposed in this scope"} {
		p := ruleText(text)
		p.WorkspaceID = string(e.ws.ID)
		if _, perr := assistantKnowledge(t, e, bob.ID, "", protocol.MethodDailyKnowledgeCard, protocol.DailyKnowledgeCardParams{Proposal: p}); perr == nil || !strings.Contains(perr.Message, want) {
			t.Errorf("card of %q = %v, want %q", text, perr, want)
		}
	}
}

func TestKnowledgeCardShowsExactDirectiveExpiry(t *testing.T) {
	t.Parallel()
	e, bob := knowledgeEnv(t)
	expires := time.Now().Add(time.Hour).Truncate(time.Second).Add(123456789 * time.Nanosecond)
	p := ruleText("Freeze merges today.")
	p.WorkspaceID, p.Directive, p.ExpiresAt = string(e.ws.ID), true, &expires
	card, _ := proposalCard(t, e, bob.ID, p)
	if got, want := cardLine(card.Card, "Expires"), expires.UTC().Format(time.RFC3339Nano); got != want {
		t.Errorf("expires line = %q, want %q", got, want)
	}
}

// TestTeamKnowledgeListFiltersDirectivesBeforeLimit: a directive older
// than a full list of other rules is listed, and a person's own list of
// the same rules is unchanged.
func TestTeamKnowledgeListFiltersDirectivesBeforeLimit(t *testing.T) {
	t.Parallel()
	e, bob := knowledgeEnv(t)
	expires := time.Now().Add(time.Hour)
	writeRule(t, e, protocol.KnowledgeWriteParams{Type: "rule", Text: "Freeze merges today.", Directive: true, ExpiresAt: &expires})
	for i := range dailyKnowledgeRows + 1 {
		writeRule(t, e, ruleText(fmt.Sprintf("Rule number %d.", i)))
	}
	yes := true
	raw, perr := assistantKnowledge(t, e, bob.ID, "", protocol.MethodDailyKnowledgeRead,
		protocol.DailyKnowledgeReadParams{Action: protocol.DailyKnowledgeList, WorkspaceID: string(e.ws.ID), Type: "rule", Directive: &yes})
	if perr != nil {
		t.Fatal(perr)
	}
	var out protocol.DailyKnowledgeReadResult
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Items) != 1 || out.Items[0].Body != "Freeze merges today." {
		t.Errorf("directives = %+v, want the one directive", out.Items)
	}
	list := protocol.KnowledgeListParams{WorkspaceID: string(e.ws.ID), Type: "rule", Limit: 100}
	raw, perr = callJSON(t, e, bob.ID, protocol.MethodKnowledgeList, list)
	if perr != nil {
		t.Fatal(perr)
	}
	var got protocol.KnowledgeListResult
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Items) != dailyKnowledgeRows+2 {
		t.Errorf("person's list has %d rules, want every one of %d", len(got.Items), dailyKnowledgeRows+2)
	}
}
