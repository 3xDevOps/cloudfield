package main

import (
	"bytes"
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
	c := fakeControlMethods(t, map[string]*fakeReply{protocol.MethodRunConversation: call})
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
	if err := printRunView(&view, viewOf(waiting, "demo", nil, nil), nil, ""); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(view.String(), "\nconversation  not restored: "+lostConversation+"\n") {
		t.Errorf("sessions r1 =\n%s\nwant the agent's error", view.String())
	}
}
