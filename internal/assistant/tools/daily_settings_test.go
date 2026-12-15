package tools

import "github.com/3xDevOps/cloudfield/internal/protocol"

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
}
