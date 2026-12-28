package main

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// cloudfield free asks run.release for an open session, then says whether
// the release still saves its work or how the session, still open, starts
// a new sandbox; the server's refusal is printed as it is.
func TestFreeSaysWhereTheReleaseStands(t *testing.T) {
	release := &fakeReply{result: struct{}{}}
	get := &fakeReply{}
	c := fakeControlMethods(t, map[string]*fakeReply{protocol.MethodRunRelease: release, protocol.MethodRunGet: get})
	open := protocol.Run{ID: "r1", Status: "needs-attention", Sandbox: &protocol.RunSandbox{State: protocol.SandboxNone}}
	paused := open
	paused.Paused = true
	for _, tc := range []struct {
		run  protocol.Run
		want string
	}{
		{protocol.Run{ID: "r1", Status: "running", Sandbox: &protocol.RunSandbox{State: protocol.SandboxReleasing, Step: protocol.SandboxStepSave}},
			"session r1 freeing its sandbox: Saving work; the server finishes it, and cloudfield sessions r1 shows the outcome\n"},
		{open, "session r1 needs-attention\nit has no sandbox; a message or cloudfield resume r1 starts a new one\n"},
		{paused, "session r1 needs-attention\nit is paused and has no sandbox; cloudfield resume r1 un-pauses it and starts a new one\n"},
	} {
		get.answer(protocol.RunResult{Run: tc.run})
		var out bytes.Buffer
		if err := freeSandbox(c, &out, "r1"); err != nil || out.String() != named(tc.want) {
			t.Errorf("free printed %q, %v; want %q", out.String(), err, named(tc.want))
		}
	}
	if got := string(release.params()); got != `{"run_id":"r1"}` {
		t.Fatalf("run.release params = %s", got)
	}

	refused := fakeControlMethods(t, map[string]*fakeReply{
		protocol.MethodRunRelease: {err: &protocol.Error{Code: protocol.CodeInvalidState, Message: "invalid transition: a sandbox is not released during the agent's work"}},
	})
	var out bytes.Buffer
	if err := freeSandbox(refused, &out, "r1"); err == nil || !strings.HasSuffix(err.Error(), ": invalid transition: a sandbox is not released during the agent's work") || out.Len() != 0 {
		t.Fatalf("a refused free = %v, printed %q", err, out.String())
	}
}

// A start refused at the live session limit lists the sessions that hold a
// sandbox, each with the command that frees it, and a title cannot drive
// the terminal; any other error lists nothing.
func TestALimitRefusalListsTheSessionsToFree(t *testing.T) {
	limit := &protocol.Error{Code: protocol.CodeInvalidState, Message: "Ada has 2 live sessions, the limit",
		Data: []byte(`{"holding":[{"run_id":"r1","title":"old\u001b[2Jwork"},{"run_id":"r2","title":"new work"}]}`)}
	want := named("sessions that hold a sandbox, least recently used first; freeing one makes room and keeps the session open:\n" +
		"  cloudfield free r1    # old [2Jwork\n  cloudfield free r2    # new work\n")
	if got := holdingSandboxes(fmt.Errorf("launch: %w", limit)); got != want {
		t.Errorf("the list under a limit refusal = %q, want %q", got, want)
	}
	for _, err := range []error{
		fmt.Errorf("launch failed"),
		&protocol.Error{Code: protocol.CodeInvalidState, Message: "setup failed", Data: []byte(`{"setup_output":"x"}`)},
	} {
		if got := holdingSandboxes(err); got != "" {
			t.Errorf("the list under %v = %q, want none", err, got)
		}
	}
}
