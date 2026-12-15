package mcpbridge

import (
	"strings"
	"testing"
)

func TestPeerOffAssistantTools(t *testing.T) {
	cs := assistantSession(t, &rpcServer{}, nil)
	listed := false
	for tool, err := range cs.Tools(t.Context(), nil) {
		if err != nil {
			t.Fatal(err)
		}
		if tool.Name == "aether_list_workspaces" {
			listed = true
		}
		if strings.HasPrefix(tool.Name, "aether_team") || strings.HasPrefix(tool.Name, "aether_peer") {
			t.Errorf("assistant offers %s with Team off", tool.Name)
		}
	}
	if !listed {
		t.Fatal("assistant did not offer aether_list_workspaces")
	}
}
