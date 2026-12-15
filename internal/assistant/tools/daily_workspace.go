package tools

import (
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/secretscreen"
)

func init() {
	workspace := []string{"workspace.id", "workspace.name"}
	mirror := []string{"enabled", "status", "generation", "observed_commit", "accepted_commit"}
	for method, shape := range map[string]secretscreen.Shape{
		protocol.MethodWorkspaceAdd:             {Params: protocol.WorkspaceAddParams{}, Fields: workspace},
		protocol.MethodWorkspaceImport:          {Params: protocol.WorkspaceImportParams{}, Fields: append([]string{"created", "mirror.status"}, workspace...)},
		protocol.MethodWorkspaceDelete:          {Params: protocol.WorkspaceDeleteParams{}, Fields: []string{"ok"}},
		protocol.MethodWorkspaceSettings:        {Params: protocol.WorkspaceSettingsParams{}, Fields: workspace},
		protocol.MethodWorkspaceOrigin:          {Params: protocol.WorkspaceOriginParams{}, Fields: workspace},
		protocol.MethodWorkspaceEnvironmentSet:  {Params: protocol.WorkspaceEnvironmentSetParams{}, Fields: []string{"workspace_id", "egress", "egress_hosts"}},
		protocol.MethodWorkspaceMirrorWarm:      {Params: protocol.WorkspaceMirrorParams{}},
		protocol.MethodWorkspaceMirrorRefresh:   {Params: protocol.WorkspaceMirrorParams{}, Fields: mirror},
		protocol.MethodWorkspaceMirrorAdopt:     {Params: protocol.WorkspaceMirrorAdoptParams{}, Fields: mirror},
		protocol.MethodWorkspaceMirrorDisable:   {Params: protocol.WorkspaceMirrorParams{}, Fields: mirror},
		protocol.MethodWorkspaceMirrorConfigure: {Params: protocol.WorkspaceMirrorConfigureParams{}, Fields: mirror},
		protocol.MethodWorkspaceAccessRevoke:    {Params: protocol.WorkspaceAccessRevokeParams{}},
		protocol.MethodChildSettings:            {Params: protocol.ChildSettingsParams{}, Fields: []string{"enabled"}},
	} {
		addAdminMethod(method, shape)
	}
	namedMembers[protocol.MethodWorkspaceAccessRevoke] = "member_id"
}
