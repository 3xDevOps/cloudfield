package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

const lostConversation = "open the agent conversation: restore conversation sess-1: Session not found"

// A resume whose restore failed, and one refused because the session is
// awake and not paused, both end with the agent's error and the two
// commands that open a conversation.
func TestResumeNamesTheTwoChoicesForAConversationNotRestored(t *testing.T) {
	waiting := protocol.Run{ID: "r1", Status: "needs-attention", Activity: "disconnected", ConversationError: lostConversation}
	resume := &fakeReply{result: struct{}{}}
	c := fakeControlMethods(t, map[string]*fakeReply{
		protocol.MethodRunResume: resume,
		protocol.MethodRunGet:    {result: protocol.RunResult{Run: waiting}},
	})
	want := "conversation not restored: " + lostConversation + "\n" +
		named("  cloudfield session conversation r1 retry    # asks the agent to restore it again\n") +
		named("  cloudfield session conversation r1 new    # starts another in its place; the earlier one cannot be continued\n")
	var out bytes.Buffer
	if err := resumeRun(c, &out, "r1"); err != nil || out.String() != "session r1 needs-attention\n"+want {
		t.Fatalf("resume printed %q (%v), want the session, then\n%s", out.String(), err, want)
	}

	resume.mu.Lock()
	resume.err = &protocol.Error{Code: protocol.CodeInvalidState, Message: "invalid state: session is not paused"}
	resume.mu.Unlock()
	out.Reset()
	if err := resumeRun(c, &out, "r1"); err == nil || !strings.Contains(err.Error(), "session is not paused") || out.String() != want {
		t.Fatalf("refused resume printed %q (%v), want the refusal and\n%s", out.String(), err, want)
	}
}

func TestSessionConversationSendsTheChoice(t *testing.T) {
	call := &fakeReply{result: struct{}{}}
	c := fakeControlMethods(t, map[string]*fakeReply{
		protocol.MethodRunConversation: call,
		protocol.MethodRunGet:          {result: protocol.RunResult{Run: protocol.Run{ID: "r1", Mode: "acp"}}},
	})
	for action, want := range map[string]string{
		protocol.RunConversationRetry: "session r1 restored its conversation\n",
		protocol.RunConversationNew:   "session r1 started a new conversation\n",
	} {
		var out bytes.Buffer
		if err := openConversation(c, &out, "r1", action); err != nil || out.String() != want {
			t.Fatalf("session conversation r1 %s printed %q (%v), want %q", action, out.String(), err, want)
		}
		if got := string(call.params()); got != `{"run_id":"r1","action":"`+action+`"}` {
			t.Fatalf("run.conversation params = %s", got)
		}
	}
	for _, args := range [][]string{{"r1"}, {"r1", "again"}, {"r1", "retry", "now"}} {
		if err := runConversation(args); err == nil || err.Error() != named(runConversationUsage) {
			t.Errorf("session conversation %v = %v, want the usage", args, err)
		}
	}
}

// The listing marks the session, its view says why, and Needs you names the
// two commands.
func TestSessionsShowAConversationNotRestored(t *testing.T) {
	waiting := protocol.Run{ID: "r1", Status: "needs-attention", Activity: "disconnected", Harness: "claude", Mode: "acp", MemberID: "m1", AccountMemberID: "m1",
		Title: "Fix", Task: "fix", ConversationError: lostConversation}
	item := protocol.AttentionItem{Kind: protocol.AttentionKindConversation, RunID: "r1", Reason: "Conversation not restored: " + lostConversation}
	var table, needs bytes.Buffer
	if err := renderRuns(&table, &needs, []protocol.Run{waiting}, func(string) string { return "Ada" }, nil, []protocol.AttentionItem{item}, true, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(table.String(), "r1  Disconnected (conversation not restored)  claude") {
		t.Errorf("sessions --needs-you =\n%s\nwant the session marked", table.String())
	}
	wantNeeds := "\nr1 conversation: Conversation not restored: " + lostConversation + "\n" +
		named("  cloudfield session conversation r1 retry    # asks the agent to restore it again\n") +
		named("  cloudfield session conversation r1 new    # starts another in its place; the earlier one cannot be continued\n")
	if needs.String() != wantNeeds {
		t.Errorf("sessions --needs-you stderr = %q, want %q", needs.String(), wantNeeds)
	}
	var view bytes.Buffer
	if err := printRunView(&view, viewOf(waiting, "demo", nil, nil), ""); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(view.String(), "\nconversation  not restored: "+lostConversation+"\n") {
		t.Errorf("sessions r1 =\n%s\nwant the agent's error", view.String())
	}
}

const shellReason = "the agent exited with code 0; its terminal runs a shell"

// reads answers run.get with each of runs in turn, then the last again.
func reads(runs ...protocol.Run) *fakeReply {
	return &fakeReply{byParams: func(json.RawMessage) any {
		r := runs[0]
		if len(runs) > 1 {
			runs = runs[1:]
		}
		return protocol.RunResult{Run: r}
	}}
}

// Resume says it started a Standard session's agent; where Cloudfield
// cannot bring the conversation back the server's refusal stands, with the
// command that starts a new one.
func TestResumeSaysWhatItDidForAStandardSessionsAgent(t *testing.T) {
	shell := protocol.Run{ID: "r1", Status: "needs-attention", Activity: "waiting", Mode: "tui", ConversationError: shellReason, ConversationResumable: true}
	running := protocol.Run{ID: "r1", Status: "running", Activity: "waiting", Mode: "tui"}
	c := fakeControlMethods(t, map[string]*fakeReply{
		protocol.MethodRunResume: {result: struct{}{}},
		protocol.MethodRunGet:    reads(shell, running),
	})
	var out bytes.Buffer
	if err := resumeRun(c, &out, "r1"); err != nil || out.String() != "session r1 running\nits agent runs again on the conversation the session records\n" {
		t.Fatalf("resume printed %q (%v), want the session and that its agent runs again", out.String(), err)
	}

	unrecorded := shell
	unrecorded.ConversationError, unrecorded.ConversationResumable = "no conversation was recorded", false
	refusal := "invalid session state transition: the agent is not running and Cloudfield cannot bring its conversation back: no conversation was recorded; start a new conversation instead"
	c = fakeControlMethods(t, map[string]*fakeReply{
		protocol.MethodRunResume: {err: &protocol.Error{Code: protocol.CodeInvalidState, Message: refusal}},
		protocol.MethodRunGet:    {result: protocol.RunResult{Run: unrecorded}},
	})
	out.Reset()
	want := "agent not running: no conversation was recorded\n" + named("  cloudfield session conversation r1 new    # starts the agent on a new conversation\n")
	if err := resumeRun(c, &out, "r1"); err == nil || !strings.Contains(err.Error(), refusal) || out.String() != want {
		t.Fatalf("refused resume printed %q (%v), want the refusal and\n%s", out.String(), err, want)
	}
}

func TestSessionConversationSaysItStartedAStandardSessionsAgent(t *testing.T) {
	running := protocol.Run{ID: "r1", Status: "running", Activity: "waiting", Mode: "tui"}
	c := fakeControlMethods(t, map[string]*fakeReply{
		protocol.MethodRunConversation: {result: struct{}{}},
		protocol.MethodRunGet:          {result: protocol.RunResult{Run: running}},
	})
	for action, want := range map[string]string{
		protocol.RunConversationRetry: "session r1 started its agent on the conversation it records\n",
		protocol.RunConversationNew:   "session r1 started its agent on a new conversation\n",
	} {
		var out bytes.Buffer
		if err := openConversation(c, &out, "r1", action); err != nil || out.String() != want {
			t.Fatalf("session conversation r1 %s printed %q (%v), want %q", action, out.String(), err, want)
		}
	}
}

// The listing says the agent is not running, its view says why, and Needs
// you names Resume only where Cloudfield can bring the conversation back.
func TestSessionsShowAStandardSessionsAgentNotRunning(t *testing.T) {
	shell := protocol.Run{ID: "r1", Status: "needs-attention", Activity: "waiting", Harness: "claude", Mode: "tui", MemberID: "m1", AccountMemberID: "m1",
		Title: "Fix", Task: "fix", ConversationError: shellReason, ConversationResumable: true}
	item := protocol.AttentionItem{Kind: protocol.AttentionKindConversation, RunID: "r1", Reason: "Agent not running: " + shellReason}
	var table, needs bytes.Buffer
	if err := renderRuns(&table, &needs, []protocol.Run{shell}, func(string) string { return "Ada" }, nil, []protocol.AttentionItem{item}, true, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(table.String(), "r1  Agent not running  claude") {
		t.Errorf("sessions --needs-you =\n%s\nwant the session listed as Agent not running", table.String())
	}
	wantNeeds := "\nr1 conversation: Agent not running: " + shellReason + "\n" +
		named("  cloudfield resume r1    # starts the agent on the conversation the session records\n") +
		named("  cloudfield session conversation r1 new    # starts the agent on a new conversation\n")
	if needs.String() != wantNeeds {
		t.Errorf("sessions --needs-you stderr = %q, want %q", needs.String(), wantNeeds)
	}
	var view bytes.Buffer
	if err := printRunView(&view, viewOf(shell, "demo", nil, nil), ""); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(view.String(), "\nconversation  agent not running: "+shellReason+"\n") {
		t.Errorf("sessions r1 =\n%s\nwant why the agent is not running", view.String())
	}
}
