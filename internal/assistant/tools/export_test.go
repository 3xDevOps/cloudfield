package tools

import (
	"testing"

	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// The assistant cannot export its member's preferences and notes: the
// tool socket does not serve the method and never passes it on.
func TestAssistantCannotExport(t *testing.T) {
	if tier, ok := tiers[protocol.MethodMemberExport]; ok {
		t.Fatalf("%s is served to the assistant as %s", protocol.MethodMemberExport, tier)
	}
	sock, fc := start(t, nil)
	err := coordtransport.Call(t.Context(), sock, protocol.MethodMemberExport, protocol.MemberExportParams{}, nil)
	if rpcCode(t, err) != protocol.CodeMethodNotFound {
		t.Fatalf("%s on the tool socket: %v", protocol.MethodMemberExport, err)
	}
	if got := fc.called(); len(got) != 0 {
		t.Fatalf("caller reached: %v", got)
	}
}
