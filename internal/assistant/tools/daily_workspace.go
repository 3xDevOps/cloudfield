package tools

import (
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/secretscreen"
)

func init() {
	workspace := []string{"workspace.id", "workspace.name"}
	mirror := []string{"enabled", "status", "generation", "observed_commit", "accepted_commit"}
	for method, shape := range map[string]secretscreen.Shape{
		protocol.MethodWorkspaceAdd:             {Params: protocol.WorkspaceAddParams{}, Fields: workspace},
		protocol.MethodWorkspaceImport:          {Params: protocol.WorkspaceImportParams{}, Fields: append([]string{"created", "error", "mirror.status"}, workspace...)},
		protocol.MethodWorkspaceDelete:          {Params: protocol.WorkspaceDeleteParams{}, Fields: []string{"ok"}},
		protocol.MethodWorkspaceSettings:        {Params: assistantSettings{}, Fields: workspace},
		protocol.MethodWorkspaceOrigin:          {Params: protocol.WorkspaceOriginParams{}, Fields: workspace},
		protocol.MethodWorkspaceEnvironmentSet:  {Params: assistantEnvironment{}, Fields: []string{"workspace_id", "egress", "egress_hosts"}},
		protocol.MethodWorkspaceMirrorWarm:      {Params: protocol.WorkspaceMirrorParams{}},
		protocol.MethodWorkspaceMirrorRefresh:   {Params: protocol.WorkspaceMirrorParams{}, Fields: mirror},
		protocol.MethodWorkspaceMirrorAdopt:     {Params: protocol.WorkspaceMirrorAdoptParams{}, Fields: mirror},
		protocol.MethodWorkspaceMirrorDisable:   {Params: protocol.WorkspaceMirrorParams{}, Fields: mirror},
		protocol.MethodWorkspaceMirrorConfigure: {Params: protocol.WorkspaceMirrorConfigureParams{}, Fields: mirror},
		protocol.MethodWorkspaceAccessRevoke:    {Params: protocol.WorkspaceAccessRevokeParams{}, Fields: []string{"workspace_id", "owner_member_id", "grants[].member_id"}},
		protocol.MethodChildSettings:            {Params: protocol.ChildSettingsParams{}, Fields: []string{"enabled"}},
	} {
		addAdminMethod(method, shape)
	}
	namedMembers[protocol.MethodWorkspaceAccessRevoke] = "member_id"
}

// assistantSettings is protocol.WorkspaceSettingsParams without
// steer_others, which only a person changes: the strict decode refuses
// that key in any case and with any value, null included.
type assistantSettings struct {
	WorkspaceID  string  `json:"workspace_id"`
	Questions    *bool   `json:"questions,omitempty"`
	Knowledge    *bool   `json:"knowledge,omitempty"`
	BranchPrefix *string `json:"branch_prefix,omitempty"`
}

// assistantEnvironment is protocol.WorkspaceEnvironmentSetParams without
// the setup script and secret variables, which only a person sets.
type assistantEnvironment struct {
	WorkspaceID string `json:"workspace_id"`
	Set         []struct {
		Name  string `json:"name"`
		Value string `json:"value,omitempty"`
		Note  string `json:"note,omitempty"`
	} `json:"set,omitempty"`
	Unset       []string `json:"unset,omitempty"`
	Egress      *bool    `json:"egress,omitempty"`
	EgressAllow []string `json:"egress_allow,omitempty"`
	EgressDeny  []string `json:"egress_deny,omitempty"`
}
