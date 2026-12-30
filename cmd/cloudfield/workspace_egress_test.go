package main

import (
	"strings"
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

func TestWorkspaceEgressHelp(t *testing.T) {
	for _, path := range []string{"help workspace", "help workspace env egress"} {
		out, err := captureStdout(t, func() error { return dispatch(strings.Fields(path)) })
		if err != nil {
			t.Fatal(err)
		}
		for _, action := range []string{"list", "on|off", "allow|deny"} {
			if !strings.Contains(out, "workspace env egress "+action) {
				t.Errorf("%s lacks %s in %s", path, action, out)
			}
		}
	}
}
