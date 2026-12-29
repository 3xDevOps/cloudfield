package tools

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/secretscreen"
)

// TestAdminSocketReportsActualOutcomes: the reply of an approved
// administration call reaches the Assistant through the reply screen,
// with the ids it names, and an import's failure after its workspace was
// made is kept.
func TestAdminSocketReportsActualOutcomes(t *testing.T) {
	for method, c := range map[string]struct {
		reply any
		want  string
	}{
		protocol.MethodMemberGit:             {protocol.MemberGitResult{Member: protocol.Member{ID: "m1", GitName: "Ada"}}, `"id":"m1"`},
		protocol.MethodConnectorRevoke:       {protocol.ConnectorRevokeResult{Connector: protocol.Connector{ID: "con-1", ClientName: "ChatGPT"}}, `"id":"con-1"`},
		protocol.MethodGrantRevoke:           {protocol.GrantResult{Grant: protocol.Grant{ID: "grant-1", WorkspaceID: "ws-1", Version: 2, Revoked: true}}, `"revoked":true`},
		protocol.MethodWorkspaceAccessRevoke: {protocol.WorkspaceAccessResult{WorkspaceID: "ws-1", OwnerMemberID: "m1", Grants: []protocol.WorkspaceGrant{{MemberID: "m3"}}}, `"member_id":"m3"`},
		protocol.MethodLinearDisconnect:      {map[string]string{"error": "Nothing was removed: your saved Linear key changed while it was being removed."}, "Nothing was removed"},
		protocol.MethodWorkspaceImport:       {protocol.WorkspaceImportResult{Workspace: protocol.Workspace{ID: "ws-2"}, Created: true, Error: "mirror: the source refused the fetch"}, "the source refused the fetch"},
	} {
		raw, err := json.Marshal(c.reply)
		if err != nil {
			t.Fatal(err)
		}
		out, err := secretscreen.Reply(fields[method], nil, raw)
		if err != nil || !strings.Contains(string(out), c.want) {
			t.Errorf("%s reply = %s, %v; want it screened with %s", method, out, err, c.want)
		}
	}
}
