package grant

import (
	"slices"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// TestDailyMethodsRestricted: no grant, rule or auto-approval passes the
// Assistant's workspace administration or its change to the member's own
// settings; each raises a card.
func TestDailyMethodsRestricted(t *testing.T) {
	t.Parallel()
	person := Origin{Name: "phone", Running: true}
	for _, method := range []string{
		protocol.MethodWorkspaceAdd, protocol.MethodWorkspaceImport, protocol.MethodWorkspaceDelete, protocol.MethodWorkspaceSettings,
		protocol.MethodWorkspaceOrigin, protocol.MethodWorkspaceEnvironmentSet, protocol.MethodWorkspaceMirrorWarm, protocol.MethodWorkspaceMirrorRefresh,
		protocol.MethodWorkspaceMirrorAdopt, protocol.MethodWorkspaceMirrorDisable, protocol.MethodWorkspaceMirrorConfigure, protocol.MethodWorkspaceAccessRevoke,
		protocol.MethodChildSettings,
		protocol.MethodNotifyPrefsSet, protocol.MethodMemberRename, protocol.MethodMemberColor, protocol.MethodMemberGit, protocol.MethodAgentLoginRename,
		protocol.MethodLinearDisconnect, protocol.MethodSlackUnlink, protocol.MethodConnectorRevoke, protocol.MethodMemberInvitationRevoke,
		protocol.MethodGrantRevoke, protocol.MethodAssistantRuleRevoke,
	} {
		if _, isRestricted, named := Capability(method, true); !isRestricted || named || !Acts(method) || slices.Contains(RuleMethods, method) {
			t.Errorf("%s: restricted %v, capability %v, acts %v; want restricted, no capability, acting, no rule", method, isRestricted, named, Acts(method))
		}
		d, err := decider(covered()).Decide(t.Context(), Call{Origin: person, Member: "m1", Method: method, Params: []byte(`{"workspace_id":"ws-1"}`), Confirmed: true})
		if err != nil || d.Kind != Rules || d.Reason != method+" is never granted" {
			t.Errorf("%s = %+v, %v; want a card: never granted", method, d, err)
		}
	}
}
