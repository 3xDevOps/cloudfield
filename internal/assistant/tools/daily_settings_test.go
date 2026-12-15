package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func init() {
	for method, params := range map[string]any{
		protocol.MethodNotifyPrefsSet:         protocol.NotifyPrefs{Push: new(false)},
		protocol.MethodMemberRename:           protocol.MemberRenameParams{DisplayName: "Ada L"},
		protocol.MethodMemberColor:            protocol.MemberColorParams{Color: "#3cb44b"},
		protocol.MethodMemberGit:              protocol.MemberGitParams{Name: "Ada", Email: "ada@example.com"},
		protocol.MethodAgentLoginRename:       protocol.AgentLoginRenameParams{Agent: "claude", LoginID: "l1", Name: "work"},
		protocol.MethodLinearDisconnect:       struct{}{},
		protocol.MethodSlackUnlink:            struct{}{},
		protocol.MethodConnectorRevoke:        protocol.ConnectorRevokeParams{ConnectorID: "con-1"},
		protocol.MethodMemberInvitationRevoke: protocol.MemberInvitationRevokeParams{InvitationID: "inv-1"},
		protocol.MethodGrantRevoke:            protocol.GrantWorkspaceParams{WorkspaceID: "ws-1"},
		protocol.MethodAssistantRuleRevoke:    protocol.AssistantRuleRevokeParams{ID: "rule-1"},
	} {
		card := adminTestCard(method + " card")
		card.Target = protocol.DailyTarget{Kind: protocol.DailyTargetMember, ID: "m1", Label: "you"}
		dailyCases[method] = dailyCase{params: params, caller: &serverCards{card: card}, want: card}
	}
	cannedReplies[protocol.MethodAssistantRules] = `{"rules":[{"id":"` + screenToken + `","wording":"x ` + screenToken + `"}]}`
}

type rulesCaller struct{ fakeCaller }

func (c *rulesCaller) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	if _, perr := c.fakeCaller.Call(ctx, method, params); perr != nil {
		return nil, perr
	}
	out, _ := json.Marshal(protocol.AssistantRulesResult{Rules: []protocol.AssistantRule{{ID: "rule-1", Method: protocol.MethodRunKill,
		Wording: "Always stop sessions in proj", Summary: "Stop Fix login", CreatedAt: time.Now(), Uses: 3}}})
	return out, nil
}

// TestRulesReadNamesEachRuleOnly: with assistant-actions on, the
// Assistant reads each of the member's approval rules as its id and what
// it passes, and nothing else; with it off, the read is not served.
func TestRulesReadNamesEachRuleOnly(t *testing.T) {
	req := protocol.Request{Method: protocol.MethodAssistantRules, Params: json.RawMessage(`{}`)}
	off := &Server{Caller: &rulesCaller{}, Member: "m1", Access: true, AdmitRead: allowReads}
	if _, perr, _ := off.dispatch(t.Context(), req); perr == nil || perr.Code != protocol.CodeMethodNotFound {
		t.Fatalf("rules with assistant-actions off = %v, want method not found", perr)
	}
	on := &Server{Caller: &rulesCaller{}, Member: "m1", Access: true, Actions: true, AdmitRead: allowReads}
	out, perr, received := on.dispatch(t.Context(), req)
	if perr != nil {
		t.Fatal(perr)
	}
	received()
	if !strings.Contains(string(out), `"id":"rule-1"`) || !strings.Contains(string(out), "Always stop sessions in proj") ||
		strings.Contains(string(out), "Stop Fix login") || strings.Contains(string(out), "uses") || strings.Contains(string(out), "created_at") {
		t.Fatalf("rules = %s, want each rule's id and wording only", out)
	}
}
