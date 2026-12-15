package tools

import (
	"encoding/json"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func init() {
	for method, params := range map[string]any{
		protocol.MethodWorkspaceAdd:             protocol.WorkspaceAddParams{Name: "web"},
		protocol.MethodWorkspaceImport:          protocol.WorkspaceImportParams{Name: "web", SourceURL: "https://example.com/acme/web.git", BaseBranch: "main", Auth: "public"},
		protocol.MethodWorkspaceDelete:          protocol.WorkspaceDeleteParams{WorkspaceID: "ws-1"},
		protocol.MethodWorkspaceSettings:        protocol.WorkspaceSettingsParams{WorkspaceID: "ws-1", Questions: new(true)},
		protocol.MethodWorkspaceOrigin:          protocol.WorkspaceOriginParams{WorkspaceID: "ws-1", Origin: "https://example.com/acme/web.git"},
		protocol.MethodWorkspaceEnvironmentSet:  protocol.WorkspaceEnvironmentSetParams{WorkspaceID: "ws-1", Set: []protocol.WorkspaceVariable{{Name: "MODE", Value: "test"}}},
		protocol.MethodWorkspaceMirrorWarm:      protocol.WorkspaceMirrorParams{WorkspaceID: "ws-1"},
		protocol.MethodWorkspaceMirrorRefresh:   protocol.WorkspaceMirrorParams{WorkspaceID: "ws-1"},
		protocol.MethodWorkspaceMirrorAdopt:     protocol.WorkspaceMirrorAdoptParams{WorkspaceID: "ws-1", Generation: 3, ExpectedCommit: "cccc"},
		protocol.MethodWorkspaceMirrorDisable:   protocol.WorkspaceMirrorParams{WorkspaceID: "ws-1"},
		protocol.MethodWorkspaceMirrorConfigure: protocol.WorkspaceMirrorConfigureParams{WorkspaceID: "ws-1", SourceURL: "https://example.com/acme/web.git", Branch: "main", Auth: "public"},
		protocol.MethodWorkspaceAccessRevoke:    protocol.WorkspaceAccessRevokeParams{WorkspaceID: "ws-1", MemberID: "m2"},
		protocol.MethodChildSettings:            protocol.ChildSettingsParams{Enabled: new(false)},
	} {
		card := adminTestCard(method + " card")
		dailyCases[method] = dailyCase{params: params, caller: &serverCards{card: card}, want: card}
	}
}

// TestPrepareAcceptsMemberIDOnlyForCardsNamingTheMember: a call may name
// another member only where its card names that member.
func TestPrepareAcceptsMemberIDOnlyForCardsNamingTheMember(t *testing.T) {
	named := json.RawMessage(`{"workspace_id":"ws-1","member_id":"m2"}`)
	for method := range namedMembers {
		if _, err := Prepare("m1", method, named); err != nil {
			t.Errorf("%s with member_id: %v", method, err)
		}
	}
	if _, ok := namedMembers[protocol.MethodWorkspaceAccessRevoke]; !ok {
		t.Errorf("%s does not take member_id", protocol.MethodWorkspaceAccessRevoke)
	}
	for _, method := range []string{protocol.MethodWorkspaceSettings, protocol.MethodWorkspaceDelete, protocol.MethodMemberRename, protocol.MethodMemberColor, protocol.MethodMemberGit} {
		if _, err := Prepare("m1", method, named); err == nil {
			t.Errorf("%s with member_id passed", method)
		}
	}
	if _, err := Prepare("m1", protocol.MethodWorkspaceAccessRevoke, json.RawMessage(`{"workspace_id":"ws-1","member_id":"m2","to_member_id":"m3"}`)); err == nil {
		t.Errorf("%s with to_member_id passed", protocol.MethodWorkspaceAccessRevoke)
	}
}
