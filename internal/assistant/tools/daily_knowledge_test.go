package tools

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/grant"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// knowledgeCaller is the server of a member's Assistant: it writes
// knowledge cards with the text it is sent, pinned to scope workspace, and
// reads their facts with knowledge as switch and the member as role.
type knowledgeCaller struct {
	fakeCaller
	mu   sync.Mutex
	on   bool
	role string
}

func (c *knowledgeCaller) set(on bool, role string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.on, c.role = on, role
}

func (c *knowledgeCaller) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	if _, perr := c.fakeCaller.Call(ctx, method, params); perr != nil {
		return nil, perr
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	switch method {
	case protocol.MethodDailyKnowledgeCard:
		p, _ := protocol.DecodeParams[protocol.DailyKnowledgeCardParams](params)
		if p.Facts {
			on := map[bool]string{true: "on", false: "off"}[c.on]
			raw, _ := json.Marshal(protocol.DailyKnowledgeCardResult{Params: p.Proposal, Card: protocol.DailyCard{Facts: []protocol.DailyFact{
				{Name: "knowledge_switch", Label: "Knowledge in the workspace", Value: on}, {Name: "role", Label: "Your role in the workspace", Value: c.role}}}})
			return raw, nil
		}
		w := p.Proposal
		w.Text, w.Scope = strings.TrimSpace(w.Text), "workspace"
		raw, _ := json.Marshal(protocol.DailyKnowledgeCardResult{Params: w, Card: knowledgeCard(w.Text)})
		return raw, nil
	case protocol.MethodDailyKnowledgeRead:
		return json.RawMessage(`{"items":[{"id":"k-1","type":"rule","title":"","body":"run the tests ` + screenToken + `","state":"active","version":1,"workspace_id":"ws-1","scope":"workspace","source":"member","created_at":"x","updated_at":"y"}]}`), nil
	}
	return json.RawMessage(`{}`), nil
}

func knowledgeCard(text string) protocol.DailyCard {
	return protocol.DailyCard{Title: "Propose a team rule", Target: protocol.DailyTarget{Kind: protocol.DailyTargetWorkspace, ID: "ws-1", Label: "shop"},
		Lines: []protocol.DailyLine{{Label: "Applies to", Value: "The whole workspace"}, {Label: "Kind", Value: "Rule"}, {Label: "Who approves", Value: "A workspace admin, in Knowledge"}},
		Body:  &protocol.DailyBody{Kind: protocol.DailyBodyText, Label: "Rule text", Text: text}, Confirm: "Propose rule"}
}

func init() {
	want := knowledgeCard("Run the dashboard tests after a component change.")
	want.Facts = []protocol.DailyFact{{Name: "knowledge_switch", Label: "Knowledge in the workspace", Value: "on"}, {Name: "role", Label: "Your role in the workspace", Value: "collaborator"}}
	caller := &knowledgeCaller{on: true, role: "collaborator"}
	dailyCases[protocol.MethodDailyKnowledgePropose] = dailyCase{
		params: protocol.KnowledgeWriteParams{WorkspaceID: "ws-1", Type: "rule", Text: "Run the dashboard tests after a component change."},
		caller: caller, want: want}
	cannedReplies[protocol.MethodDailyKnowledgeRead] = `{"items":[{"id":"k-1","title":"T ` + screenToken + `","body":"x ` + screenToken + `","files":["` + screenToken + `.txt"]}],` +
		`"versions":[{"version":1,"body":"y ` + screenToken + `"}]}`
}

func TestKnowledgeProposeIsRestricted(t *testing.T) {
	method := protocol.MethodDailyKnowledgePropose
	if _, restricted, named := grant.Capability(method, true); !restricted || named {
		t.Errorf("%s: restricted %v, capability named %v; want restricted and no capability", method, restricted, named)
	}
	if slices.Contains(grant.RuleMethods, method) {
		t.Errorf("%s is in RuleMethods", method)
	}
	if accessTiers[method] != tierConfirmed || !dailyMethods[method] {
		t.Errorf("%s: tier %q, daily %v; want a confirmed method behind assistant-actions", method, accessTiers[method], dailyMethods[method])
	}
}

// TestKnowledgeProposeCardShowsTheWholeText: the card shows the rule's
// whole text, 2 KiB, as the server saves it, and the call carries the
// params the server pinned.
func TestKnowledgeProposeCardShowsTheWholeText(t *testing.T) {
	text := strings.Repeat("Run the tests. ", 137)[:2047] + "."
	caller := &knowledgeCaller{on: true, role: "collaborator"}
	s := &Server{Caller: caller, Member: "m1", Access: true, Actions: true}
	params, _ := json.Marshal(protocol.KnowledgeWriteParams{WorkspaceID: "ws-1", Type: "rule", Text: "  " + text + "\n"})
	c := protocol.AssistantConfirmation{Method: protocol.MethodDailyKnowledgePropose, Params: params}
	if rpcErr := s.Summarize(t.Context(), &c); rpcErr != nil {
		t.Fatal(rpcErr)
	}
	if c.Daily == nil || c.Daily.Body == nil || c.Daily.Body.Text != text {
		t.Fatalf("card body = %+v, want the whole %d bytes", c.Daily, len(text))
	}
	pinned, _ := json.Marshal(protocol.KnowledgeWriteParams{WorkspaceID: "ws-1", Type: "rule", Text: text, Scope: "workspace"})
	if string(c.Params) != string(pinned) {
		t.Errorf("call params = %s, want the pinned %s", c.Params, pinned)
	}
}

// TestKnowledgeProposeCardRefusesAChangedSwitchOrRole: a proposal approved
// after the workspace's knowledge switch went off, or the member's role
// changed, runs nothing and names the change.
func TestKnowledgeProposeCardRefusesAChangedSwitchOrRole(t *testing.T) {
	for _, tc := range []struct {
		on   bool
		role string
		want string
	}{
		{false, "collaborator", "Nothing was run: Knowledge in the workspace changed after the card was made. It was on; it is now off."},
		{true, "viewer", "Nothing was run: Your role in the workspace changed after the card was made. It was collaborator; it is now viewer."},
	} {
		caller := &knowledgeCaller{on: true, role: "collaborator"}
		s := &Server{Caller: caller, Member: "m1", Access: true, Actions: true}
		c := protocol.AssistantConfirmation{Method: protocol.MethodDailyKnowledgePropose, Params: json.RawMessage(`{"workspace_id":"ws-1","type":"rule","text":"x"}`)}
		if rpcErr := s.Summarize(t.Context(), &c); rpcErr != nil {
			t.Fatal(rpcErr)
		}
		caller.set(tc.on, tc.role)
		if rpcErr := s.Recheck(t.Context(), c); rpcErr == nil || rpcErr.Message != tc.want {
			t.Errorf("recheck = %v, want %q", rpcErr, tc.want)
		}
	}
}

// TestAssistantCannotReachClosedKnowledgeMethods: the knowledge methods a
// person uses are not served to the Assistant with both options on; it
// reads and proposes only through daily.knowledge.*.
func TestAssistantCannotReachClosedKnowledgeMethods(t *testing.T) {
	s := &Server{Caller: &fakeCaller{}, Member: "m1", Access: true, Actions: true, AdmitRead: allowReads}
	for _, method := range []string{protocol.MethodKnowledgeWrite, protocol.MethodKnowledgeActivate, protocol.MethodKnowledgeSupersede,
		protocol.MethodKnowledgeInvalidate, protocol.MethodKnowledgeRestore, protocol.MethodKnowledgeContext, protocol.MethodKnowledgeDelivery,
		protocol.MethodKnowledgeList, protocol.MethodKnowledgeSearch, protocol.MethodKnowledgeShow, protocol.MethodKnowledgePropose,
		protocol.MethodDailyKnowledgeCard} {
		_, inTiers := tiers[method]
		_, inAccess := accessTiers[method]
		if inTiers || inAccess {
			t.Errorf("%s is in tiers %v or accessTiers %v", method, inTiers, inAccess)
		}
		if _, perr, _ := s.dispatch(t.Context(), protocol.Request{Method: method, Params: json.RawMessage(`{}`)}); perr == nil || perr.Code != protocol.CodeMethodNotFound {
			t.Errorf("%s = %v, want method not found", method, perr)
		}
	}
}

// TestKnowledgeReadLowersToTeam: a knowledge read is served only with both
// options on; its reply passes the screen and, once written, marks the
// conversation as one that read outside text.
func TestKnowledgeReadLowersToTeam(t *testing.T) {
	method := protocol.MethodDailyKnowledgeRead
	params := json.RawMessage(`{"action":"list","workspace_id":"ws-1"}`)
	marked := false
	admit := func(context.Context, string) (func(), *protocol.Error) { return func() { marked = true }, nil }
	off := &Server{Caller: &knowledgeCaller{}, Member: "m1", Access: true, AdmitRead: admit}
	if _, perr, _ := off.dispatch(t.Context(), protocol.Request{Method: method, Params: params}); perr == nil || perr.Code != protocol.CodeMethodNotFound {
		t.Fatalf("read with assistant-actions off = %v, want method not found", perr)
	}
	on := &Server{Caller: &knowledgeCaller{}, Member: "m1", Access: true, Actions: true, AdmitRead: admit}
	out, perr, received := on.dispatch(t.Context(), protocol.Request{Method: method, Params: params})
	if perr != nil || strings.Contains(string(out), "ghp_") || !strings.Contains(string(out), "run the tests [secret]") {
		t.Fatalf("read = %s, %v; want the item with its token screened", out, perr)
	}
	if marked {
		t.Fatal("the conversation was marked before the reply was written")
	}
	received()
	if !marked {
		t.Fatal("a written knowledge read left the conversation unmarked")
	}
}
