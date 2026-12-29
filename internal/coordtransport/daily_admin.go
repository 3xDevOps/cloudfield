package coordtransport

import "github.com/cloudfield-ai/cloudfield/internal/protocol"

func init() {
	ConfirmedMethods = append(ConfirmedMethods, protocol.MethodTemplateSave, protocol.MethodTemplateDelete, protocol.MethodScheduleSave, protocol.MethodScheduleDelete, protocol.MethodMemoryRm,
		protocol.MethodWorkspaceAdd, protocol.MethodWorkspaceImport, protocol.MethodWorkspaceDelete, protocol.MethodWorkspaceSettings, protocol.MethodWorkspaceOrigin,
		protocol.MethodWorkspaceEnvironmentSet, protocol.MethodWorkspaceMirrorWarm, protocol.MethodWorkspaceMirrorRefresh, protocol.MethodWorkspaceMirrorAdopt,
		protocol.MethodWorkspaceMirrorDisable, protocol.MethodWorkspaceMirrorConfigure, protocol.MethodWorkspaceAccessRevoke, protocol.MethodChildSettings,
		protocol.MethodNotifyPrefsSet, protocol.MethodMemberRename, protocol.MethodMemberColor, protocol.MethodMemberGit, protocol.MethodAgentLoginRename,
		protocol.MethodLinearDisconnect,
		protocol.MethodSlackUnlink, protocol.MethodConnectorRevoke, protocol.MethodMemberInvitationRevoke, protocol.MethodGrantRevoke,
		protocol.MethodAssistantRuleRevoke)
}
