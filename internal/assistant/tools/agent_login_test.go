package tools

import (
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// The assistant cannot list, add or cancel its member's agent logins nor
// read a sign-in's result: the tool socket serves none of them and never
// passes one on.
func TestAssistantCannotSignAnAgentIn(t *testing.T) {
	sock, fc := start(t, nil)
	for _, method := range []string{protocol.MethodAgentLoginList, protocol.MethodAgentLoginAdd, protocol.MethodAgentLoginResult, protocol.MethodAgentLoginCancel} {
		if tier, ok := tiers[method]; ok {
			t.Errorf("%s is served to the assistant as %s", method, tier)
		}
		err := coordtransport.Call(t.Context(), sock, method, protocol.AgentLoginParams{Agent: "claude"}, nil)
		if rpcCode(t, err) != protocol.CodeMethodNotFound {
			t.Errorf("%s on the tool socket: %v", method, err)
		}
	}
	err := coordtransport.Call(t.Context(), sock, protocol.MethodAgentLoginAdd, protocol.AgentLoginAddParams{Agent: "claude", Replace: "lgn-work000000"}, nil)
	if rpcCode(t, err) != protocol.CodeMethodNotFound {
		t.Errorf("sign-in again on the tool socket: %v", err)
	}
	if got := fc.called(); len(got) != 0 {
		t.Fatalf("caller reached: %v", got)
	}
}
