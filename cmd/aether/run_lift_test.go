package main

import (
	"encoding/json"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// A one-word task followed by flags starts a session; only a session id or
// --undo after lift lifts one.
func TestSessionLiftTaskWithAgent(t *testing.T) {
	launch := &fakeReply{err: &protocol.Error{Code: protocol.CodeInvalidParams, Message: "stop here"}}
	lift := &fakeReply{}
	fakeLinkedServer(t, map[string]*fakeReply{
		protocol.MethodWorkspaceList: {result: protocol.WorkspaceListResult{Workspaces: []protocol.Workspace{{ID: "ws-1", Name: "app"}}}},
		protocol.MethodServerInfo:    {result: protocol.ServerInfoResult{}},
		protocol.MethodRunLaunch:     launch,
		protocol.MethodCarryLift:     lift,
		protocol.MethodCarryLiftUndo: lift,
	})
	_ = runRun([]string{"lift", "--agent", "claude"})
	var sent protocol.RunLaunchParams
	if err := json.Unmarshal(launch.params(), &sent); err != nil || sent.Task != "lift" {
		t.Fatalf("run.launch params = %s, want the task lift", launch.params())
	}
	for _, args := range [][]string{{"lift", "run-d6ay38tj8j"}, {"lift", "--undo", "run-d6ay38tj8j"}} {
		if err := runRun(args); err != nil {
			t.Fatalf("cloudfield session %v: %v", args, err)
		}
		var p protocol.RunIDParams
		if err := json.Unmarshal(lift.params(), &p); err != nil || p.RunID != "run-d6ay38tj8j" {
			t.Fatalf("cloudfield session %v sent %s", args, lift.params())
		}
	}
}
