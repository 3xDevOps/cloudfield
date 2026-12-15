package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// --branch reaches run.launch as typed, the server's refusal is the
// command's error, and the retry command carries the name.
func TestSessionBranchIsSentAndItsRefusalShown(t *testing.T) {
	const refusal = `cannot name the branch "main": it is a protected branch name. Choose another name.`
	launch := &fakeReply{err: &protocol.Error{Code: protocol.CodeInvalidParams, Message: refusal}}
	fakeLinkedServer(t, map[string]*fakeReply{
		protocol.MethodWorkspaceList: {result: protocol.WorkspaceListResult{Workspaces: []protocol.Workspace{{ID: "ws-1", Name: "app"}}}},
		protocol.MethodServerInfo:    {result: protocol.ServerInfoResult{}},
		protocol.MethodRunLaunch:     launch,
	})
	err := runRun([]string{"fix it", "--agent", "claude", "--branch", "main"})
	if err == nil || err.Error() != "rpc error -32602: "+refusal {
		t.Fatalf("cloudfield session --branch main = %v, want the server's refusal %q", err, refusal)
	}
	var sent protocol.RunLaunchParams
	if err := json.Unmarshal(launch.params(), &sent); err != nil || sent.Branch != "main" {
		t.Fatalf("run.launch params = %s, want branch main", launch.params())
	}
	if err := runRun([]string{"fix it", "--agent", "claude", "--branch", "   "}); err == nil {
		t.Fatal("cloudfield session --branch '   ' returned no error from the failing launch")
	}
	if sent := string(launch.params()); strings.Contains(sent, `"branch"`) {
		t.Fatalf("run.launch params for a blank --branch = %s, want no branch", sent)
	}
	if retry := launchCommand(protocol.RunLaunchParams{Harness: "claude", WorkspaceID: "ws-1", Task: "t", Branch: "fix/Login page"}, false); !strings.Contains(retry, " --branch 'fix/Login page' ") {
		t.Fatalf("retry command = %s, want the branch quoted", retry)
	}
}
