package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"regexp"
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
	if err := resumeRun(c, &out, protocol.RunResumeParams{RunID: "r1"}); err != nil || out.String() != "session r1 needs-attention\n"+want {
		t.Fatalf("resume printed %q (%v), want the session, then\n%s", out.String(), err, want)
	}

	resume.mu.Lock()
	resume.err = &protocol.Error{Code: protocol.CodeInvalidState, Message: "invalid state: session is not paused"}
	resume.mu.Unlock()
	out.Reset()
	if err := resumeRun(c, &out, protocol.RunResumeParams{RunID: "r1"}); err == nil || !strings.Contains(err.Error(), "session is not paused") || out.String() != want {
		t.Fatalf("refused resume printed %q (%v), want the refusal and\n%s", out.String(), err, want)
	}

	// Both commands need the same permission resume was refused.
	resume.mu.Lock()
	resume.err = &protocol.Error{Code: protocol.CodeDenied, Message: "run.resume: permission denied: session is protected: only its owner or an admin may steer"}
	resume.mu.Unlock()
	out.Reset()
	if err := resumeRun(c, &out, protocol.RunResumeParams{RunID: "r1"}); err == nil || !strings.Contains(err.Error(), "session is protected") || out.String() != "conversation not restored: "+lostConversation+"\n" {
		t.Fatalf("denied resume printed %q (%v), want the denial and the agent's error without the commands", out.String(), err)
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
	call.answer(protocol.RunConversationResult{Opened: protocol.RunConversationNew})
	var out bytes.Buffer
	if err := openConversation(c, &out, "r1", protocol.RunConversationRetry); err != nil || out.String() != "session r1 started a new conversation\n" {
		t.Fatalf("a retry that opened a new conversation printed %q (%v), want it named a new one", out.String(), err)
	}
	for _, args := range [][]string{{"r1"}, {"r1", "again"}, {"r1", "retry", "now"}} {
		if err := runConversation(args); err == nil || err.Error() != named(runConversationUsage) {
			t.Errorf("session conversation %v = %v, want the usage", args, err)
		}
	}
}

// A message to a session with no conversation open waits for a person's
// choice, not for a turn to end.
func TestMessageToAConversationNotRestoredSaysItIsHeld(t *testing.T) {
	c := fakeControlMethods(t, map[string]*fakeReply{
		protocol.MethodRunInject: {result: protocol.RunRoomPostResult{Message: protocol.RoomMessage{ID: "m1", State: protocol.RoomMessageSent, AgentDelivery: "queued", AwaitsConversation: true}}},
	})
	want := "message m1 sent to session r1, held until a conversation opens\n" +
		named("  cloudfield session conversation r1 retry    # asks the agent to restore it again\n") +
		named("  cloudfield session conversation r1 new    # starts another in its place; the earlier one cannot be continued\n")
	var out bytes.Buffer
	if err := sendMessage(c, &out, "r1", "hi", nil, false, "k-1"); err != nil || out.String() != want {
		t.Fatalf("message printed %q (%v), want\n%s", out.String(), err, want)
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
	if !strings.Contains(table.String(), "r1  Disconnected (conversation not restored)           claude") {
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

const shellReason = "the agent exited with code 0"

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

func TestResumeSaysWhatItDidToAStandardSession(t *testing.T) {
	asleep := "2026-12-08T09:00:00Z"
	shell := protocol.Run{ID: "r1", Status: "needs-attention", Activity: "waiting", Mode: "tui", ConversationError: shellReason, ConversationResumable: true}
	running := protocol.Run{ID: "r1", Status: "running", Activity: "working", Mode: "tui"}
	sleepingShell := shell
	sleepingShell.AsleepSince = &asleep
	paused := running
	paused.Paused = true
	unrecorded := protocol.Run{ID: "r1", Status: "needs-attention", Activity: "waiting", Mode: "tui", ConversationError: "no conversation was recorded"}
	sleepingUnrecorded := unrecorded
	sleepingUnrecorded.AsleepSince = &asleep
	for _, tc := range []struct {
		name          string
		before, after protocol.Run
		want          string
	}{
		{"asleep with a shell", sleepingShell, running, "session r1 running\nwoke the session, then started its agent on the conversation it records\n"},
		{"awake with a shell", shell, running, "session r1 running\nstarted its agent on the conversation it records\n"},
		{"paused", paused, running, "session r1 running\nun-paused the session\n"},
		{"asleep with nothing to bring back", sleepingUnrecorded, unrecorded, "session r1 needs-attention\nwoke the session\n" +
			"agent not running: no conversation was recorded\n" +
			named("  cloudfield session conversation r1 new    # starts the agent on a new conversation\n") +
			named("  cloudfield attach r1    # opens its terminal: the agent's last output, then a shell\n")},
	} {
		c := fakeControlMethods(t, map[string]*fakeReply{
			protocol.MethodRunResume: {result: struct{}{}},
			protocol.MethodRunGet:    reads(tc.before, tc.after),
		})
		var out bytes.Buffer
		if err := resumeRun(c, &out, protocol.RunResumeParams{RunID: "r1"}); err != nil || out.String() != tc.want {
			t.Errorf("%s: resume printed %q (%v), want %q", tc.name, out.String(), err, tc.want)
		}
	}
}

// A refused resume or start returns the server's words unchanged, then
// says why the agent is not running and every way on from there.
func TestARefusedStartPrintsTheServersReasonAndTheWaysOn(t *testing.T) {
	resumable := protocol.Run{ID: "r1", Status: "needs-attention", Activity: "waiting", Mode: "tui", ConversationError: shellReason, ConversationResumable: true}
	unrecorded := resumable
	unrecorded.ConversationError, unrecorded.ConversationResumable = "the agent exited with code 0; no conversation was recorded", false
	failed := resumable
	failed.ConversationError = "the agent exited with code 1"
	ways := func(r protocol.Run) string {
		var out bytes.Buffer
		if err := printConversation(&out, r, true); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	if got := ways(resumable); got != "agent not running: "+shellReason+"\n"+
		named("  cloudfield resume r1    # starts the agent on the conversation the session records\n")+
		named("  cloudfield session conversation r1 new    # starts the agent on a new conversation\n")+
		named("  cloudfield attach r1    # opens its terminal: the agent's last output, then a shell\n") {
		t.Fatalf("ways on from a shell = %q", got)
	}
	for _, tc := range []struct {
		refusal string
		run     protocol.Run
		want    string
	}{
		{"scheduler: invalid session state transition: the agent is not running and Cloudfield cannot bring its conversation back: no conversation was recorded; start a new conversation instead", unrecorded, ways(unrecorded)},
		{"scheduler: invalid session state transition: vim runs in the agent's terminal, and starting the agent would end it; quit it there first", resumable, ways(resumable)},
		{"the agent's terminal exited with code 1 as it started; the Terminal tab shows its output", failed, ways(failed)},
		{"scheduler: invalid session state transition: the agent's terminal is not read: the session is switching mode", resumable, ways(resumable)},
		{"scheduler: invalid session state transition: the agent is running", protocol.Run{ID: "r1", Status: "running", Mode: "tui"}, ""},
	} {
		refused := &fakeReply{err: &protocol.Error{Code: protocol.CodeInvalidState, Message: tc.refusal}}
		for name, call := range map[string]func(*protocol.Client, *bytes.Buffer) error{
			"resume": func(c *protocol.Client, w *bytes.Buffer) error {
				return resumeRun(c, w, protocol.RunResumeParams{RunID: "r1"})
			},
			"session conversation new": func(c *protocol.Client, w *bytes.Buffer) error {
				return openConversation(c, w, "r1", protocol.RunConversationNew)
			},
		} {
			c := fakeControlMethods(t, map[string]*fakeReply{
				protocol.MethodRunResume:       refused,
				protocol.MethodRunConversation: refused,
				protocol.MethodRunGet:          {result: protocol.RunResult{Run: tc.run}},
			})
			var out bytes.Buffer
			err := call(c, &out)
			var perr *protocol.Error
			if !errors.As(err, &perr) || perr.Message != tc.refusal || out.String() != tc.want {
				t.Errorf("%s refused with %q: error %v, printed %q, want the refusal as written and %q", name, tc.refusal, err, out.String(), tc.want)
			}
		}
	}
}

// The server refuses to open a paused session's conversation, so the
// refusal names only cloudfield resume, never the command just refused.
func TestARefusalForAPausedSessionNamesResume(t *testing.T) {
	refused := &fakeReply{err: &protocol.Error{Code: protocol.CodeInvalidState, Message: "scheduler: invalid session state transition: session is paused; resume it first"}}
	unrecorded := protocol.Run{ID: "r1", Status: "needs-attention", Activity: "waiting", Mode: "tui", Paused: true, ConversationError: "the agent exited with code 0; no conversation was recorded"}
	resumable := unrecorded
	resumable.ConversationError, resumable.ConversationResumable = shellReason, true
	enhanced := protocol.Run{ID: "r1", Status: "needs-attention", Activity: "disconnected", Mode: "acp", Paused: true, ConversationError: lostConversation}
	for _, tc := range []struct {
		run  protocol.Run
		want string
	}{
		{unrecorded, "agent not running: " + unrecorded.ConversationError + "\n" +
			named("  cloudfield resume r1    # un-pauses the session, then lists the commands that apply\n")},
		{resumable, "agent not running: " + shellReason + "\n" +
			named("  cloudfield resume r1    # un-pauses the session and starts the agent on the conversation the session records\n")},
		{enhanced, "conversation not restored: " + lostConversation + "\n" +
			named("  cloudfield resume r1    # un-pauses the session, then lists the commands that apply\n")},
	} {
		c := fakeControlMethods(t, map[string]*fakeReply{
			protocol.MethodRunConversation: refused,
			protocol.MethodRunGet:          {result: protocol.RunResult{Run: tc.run}},
		})
		var out bytes.Buffer
		err := openConversation(c, &out, "r1", protocol.RunConversationNew)
		if err == nil || !strings.Contains(err.Error(), "session is paused; resume it first") || out.String() != tc.want {
			t.Errorf("%s session conversation r1 new: error %v, printed %q, want the refusal and %q", tc.run.Mode, err, out.String(), tc.want)
		}
	}
}

func TestSessionConversationSaysItStartedAStandardSessionsAgent(t *testing.T) {
	c := fakeControlMethods(t, map[string]*fakeReply{
		protocol.MethodRunConversation: {result: struct{}{}},
		protocol.MethodRunGet:          {result: protocol.RunResult{Run: protocol.Run{ID: "r1", Status: "running", Mode: "tui"}}},
	})
	for action, want := range map[string]string{
		protocol.RunConversationRetry: "session r1 started its agent on the conversation it records\n",
		protocol.RunConversationNew:   "session r1 started its agent on a new conversation\n",
	} {
		var out bytes.Buffer
		if err := openConversation(c, &out, "r1", action); err != nil || out.String() != want {
			t.Errorf("session conversation r1 %s printed %q (%v), want %q", action, out.String(), err, want)
		}
	}
}

// The listing says the agent is not running, --needs-you lists the session
// though its activity is waiting, and its view says why. Needs you names
// cloudfield resume only where Cloudfield can bring the conversation back.
func TestSessionsShowAStandardSessionsAgentNotRunning(t *testing.T) {
	shell := protocol.Run{ID: "r1", Status: "needs-attention", Activity: "waiting", Harness: "claude", Mode: "tui", MemberID: "m1", AccountMemberID: "m1",
		Title: "Fix", Task: "fix", ConversationError: shellReason, ConversationResumable: true}
	item := protocol.AttentionItem{Kind: protocol.AttentionKindConversation, RunID: "r1", Reason: "Agent not running: " + shellReason}
	var table, needs bytes.Buffer
	if err := renderRuns(&table, &needs, []protocol.Run{shell}, func(string) string { return "Ada" }, nil, []protocol.AttentionItem{item}, true, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(table.String(), "r1  Agent not running           claude") {
		t.Errorf("sessions --needs-you =\n%s\nwant the session listed as Agent not running", table.String())
	}
	wantNeeds := "\nr1 conversation: Agent not running: " + shellReason + "\n" +
		named("  cloudfield resume r1    # starts the agent on the conversation the session records\n") +
		named("  cloudfield session conversation r1 new    # starts the agent on a new conversation\n") +
		named("  cloudfield attach r1    # opens its terminal: the agent's last output, then a shell\n")
	if needs.String() != wantNeeds {
		t.Errorf("sessions --needs-you stderr = %q, want %q", needs.String(), wantNeeds)
	}
	table.Reset()
	needs.Reset()
	if err := renderRuns(&table, &needs, []protocol.Run{shell}, func(string) string { return "Ada" }, nil, nil, true, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(table.String(), "r1  Agent not running") || !strings.Contains(needs.String(), "r1 waits on another member") {
		t.Errorf("sessions --needs-you of another member's session =\n%s%s\nwant it listed as waiting on that member", table.String(), needs.String())
	}
	var view bytes.Buffer
	shell.Reason = "agent not running: " + shellReason
	if err := printRunView(&view, viewOf(shell, "demo", nil, nil), ""); err != nil {
		t.Fatal(err)
	}
	if got := view.String(); !regexp.MustCompile(`\nstatus +Agent not running\nreason +`+regexp.QuoteMeta(shellReason)+"\n").MatchString(got) || strings.Count(got, shellReason) != 1 {
		t.Errorf("sessions r1 =\n%s\nwant the status, then why the agent is not running, once", got)
	}
}
