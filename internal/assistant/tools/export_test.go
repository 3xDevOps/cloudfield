package tools

import (
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// The assistant cannot export or import its member's preferences and
// notes, or their sign-ins: the tool socket does not serve the methods and
// never passes them on.
func TestAssistantCannotExport(t *testing.T) {
	sock, fc := start(t, nil)
	for _, method := range []string{protocol.MethodMemberExport, protocol.MethodMemberImport, protocol.MethodMemberSignInsExport, protocol.MethodMemberSignInsImport} {
		if tier, ok := tiers[method]; ok {
			t.Fatalf("%s is served to the assistant as %s", method, tier)
		}
		err := coordtransport.Call(t.Context(), sock, method, struct{}{}, nil)
		if rpcCode(t, err) != protocol.CodeMethodNotFound {
			t.Fatalf("%s on the tool socket: %v", method, err)
		}
	}
	if got := fc.called(); len(got) != 0 {
		t.Fatalf("caller reached: %v", got)
	}
}
