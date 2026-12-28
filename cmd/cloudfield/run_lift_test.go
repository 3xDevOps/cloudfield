package main

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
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

// A lift given any session of a tree, a subsession included, says it is
// for the whole tree, and how to end it.
func TestLiftChildExplainsTreeScope(t *testing.T) {
	fakeLinkedServer(t, map[string]*fakeReply{protocol.MethodCarryLift: {}, protocol.MethodCarryLiftUndo: {}})
	for args, want := range map[[2]string]string{
		{"lift", "run-child1234"}: "Session run-child1234 and every other session of its tree may merge their pull requests with your GitHub login; they stay carried. To stop: cloudfield session lift --undo run-child1234\n",
		{"lift", "--undo"}:        "Session run-child1234 and every other session of its tree ask you before merging again.\n",
	} {
		run := []string{args[0], args[1]}
		if args[1] == "--undo" {
			run = append(run, "run-child1234")
		}
		out, err := captureStdout(t, func() error { return runRun(run) })
		if err != nil || out != want {
			t.Fatalf("cloudfield session %v printed %q, %v; want %q", run, out, err, want)
		}
	}
	i := slices.IndexFunc(commands, func(c command) bool { return c.name == "session" })
	if i < 0 || !strings.Contains(commands[i].usage, "cloudfield session lift [--undo] <session-id>   (every session of its tree)") {
		t.Fatal("cloudfield session help does not say a lift is for the session's tree")
	}
}
