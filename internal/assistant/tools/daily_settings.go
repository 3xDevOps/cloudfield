package tools

import (
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/secretscreen"
)

func init() {
	for method, shape := range map[string]secretscreen.Shape{
		protocol.MethodNotifyPrefsSet:         {Params: protocol.NotifyPrefs{}, Fields: []string{"push", "level", "digest", "quiet_hours"}},
		protocol.MethodMemberRename:           {Params: protocol.MemberRenameParams{}, Fields: []string{"member.display_name"}},
		protocol.MethodMemberColor:            {Params: protocol.MemberColorParams{}, Fields: []string{"member.color"}},
		protocol.MethodMemberGit:              {Params: protocol.MemberGitParams{}, Fields: []string{"member.id"}},
		protocol.MethodAgentLoginRename:       {Params: protocol.AgentLoginRenameParams{}},
		protocol.MethodLinearDisconnect:       {Params: struct{}{}, Fields: []string{"error"}},
		protocol.MethodSlackUnlink:            {Params: struct{}{}, Fields: []string{"link.user_id", "link.team_id"}},
		protocol.MethodConnectorRevoke:        {Params: protocol.ConnectorRevokeParams{}, Fields: []string{"connector.id"}},
		protocol.MethodMemberInvitationRevoke: {Params: protocol.MemberInvitationRevokeParams{}},
		protocol.MethodGrantRevoke:            {Params: protocol.GrantWorkspaceParams{}, Fields: []string{"grant.id", "grant.workspace_id", "grant.version", "grant.revoked"}},
		protocol.MethodAssistantRuleRevoke:    {Params: protocol.AssistantRuleRevokeParams{}},
	} {
		addAdminMethod(method, shape)
	}
	rules := protocol.MethodAssistantRules
	accessTiers[rules], dailyReads[rules] = tierRead, true
	fields[rules] = secretscreen.Shape{Params: struct{}{}, Fields: []string{"rules[].id", "rules[].wording"}}
}
