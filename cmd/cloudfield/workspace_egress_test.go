package main

import (
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func TestWorkspaceEgressOnAServerWithoutItNamesTheUpdateCommand(t *testing.T) {
	c := fakeControlMethods(t, map[string]*fakeReply{
		protocol.MethodWorkspaceList:           {result: protocol.WorkspaceListResult{Workspaces: []protocol.Workspace{{ID: "ws-1", Name: "app"}}}},
		protocol.MethodWorkspaceEnvironmentSet: {result: protocol.WorkspaceEnvironmentResult{}},
	})
	on := true
	err := workspaceEgressCall(c, "app", "on", protocol.WorkspaceEnvironmentSetParams{Egress: &on}, "")
	want := "this server has no egress control; update the server: run `sudo cloudfield-server update` on its host, then run the command again"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
}
