package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func TestResumeReopensAnEndedSessionInANewSandbox(t *testing.T) {
	ended := protocol.Run{ID: "r1", Status: "completed", Harness: "claude", Mode: "tui"}
	sandbox := []string{protocol.FeatureSandbox}
	for _, tc := range []struct {
		name     string
		params   protocol.RunResumeParams
		after    protocol.Run
		features []string
		method   string
		sent     string
		want     string
		err      string
	}{
		{name: "the sandbox is still starting", params: protocol.RunResumeParams{RunID: "r1"}, features: sandbox,
			after: protocol.Run{ID: "r1", Status: "needs-attention", Mode: "tui", ConversationError: shellReason,
				Sandbox: &protocol.RunSandbox{State: protocol.SandboxStarting, Step: protocol.SandboxStepCheckout}},
			method: protocol.MethodRunResume, sent: `{"run_id":"r1"}`,
			want: "session r1 needs-attention\nreopened the session\n" +
				"its sandbox is starting: Checking out the branch; a message sent now is delivered once it is up\n"},
		{name: "another login, without its parent", params: protocol.RunResumeParams{RunID: "r1", AccountMemberID: "m2", Login: "work", Detach: true}, features: sandbox,
			after:  protocol.Run{ID: "r1", Status: "needs-attention", Mode: "tui", Sandbox: &protocol.RunSandbox{State: protocol.SandboxAwake}},
			method: protocol.MethodRunResume, sent: `{"run_id":"r1","account_member_id":"m2","login":"work","detach":true}`,
			want: "session r1 needs-attention\nreopened the session\n"},
		{name: "the start failed", params: protocol.RunResumeParams{RunID: "r1"}, features: sandbox,
			after: protocol.Run{ID: "r1", Status: "needs-attention", Mode: "tui", ConversationError: shellReason,
				Sandbox: &protocol.RunSandbox{State: protocol.SandboxNone, Error: "setup script exited with code 1", EndedBefore: "completed"}},
			method: protocol.MethodRunResume, sent: `{"run_id":"r1"}`,
			want: "session r1 needs-attention\nreopened the session\n" +
				"its sandbox did not start: setup script exited with code 1\n" +
				named("  cloudfield resume r1    # starts a new sandbox\n")},
		{name: "an older server reopens through run.relaunch", params: protocol.RunResumeParams{RunID: "r1"},
			after:  protocol.Run{ID: "r1", Status: "running", Mode: "tui"},
			method: protocol.MethodRunRelaunch, sent: `{"run_id":"r1"}`,
			want: "session r1 running\nreopened the session\n"},
		{name: "an older server takes no login", params: protocol.RunResumeParams{RunID: "r1", Login: "work"},
			err: `lacks the "sandbox" feature`},
	} {
		call := &fakeReply{result: struct{}{}}
		replies := map[string]*fakeReply{
			protocol.MethodServerInfo: {result: protocol.ServerInfoResult{ServerVersion: "v1", Member: protocol.Member{ID: "m1"}, Features: tc.features}},
			protocol.MethodRunGet:     reads(ended, tc.after),
		}
		if tc.method != "" {
			replies[tc.method] = call
		}
		var out bytes.Buffer
		err := resumeRun(fakeControlMethods(t, replies), &out, tc.params)
		if tc.err != "" {
			if err == nil || !strings.Contains(err.Error(), tc.err) || out.Len() > 0 {
				t.Errorf("%s: resume = %v, printed %q, want an error with %q and nothing sent", tc.name, err, out.String(), tc.err)
			}
			continue
		}
		if err != nil || out.String() != tc.want {
			t.Errorf("%s: resume printed %q (%v), want %q", tc.name, out.String(), err, tc.want)
		}
		if got := string(call.params()); got != tc.sent {
			t.Errorf("%s: %s params = %s, want %s", tc.name, tc.method, got, tc.sent)
		}
	}
}

// A closed session that keeps its frozen container reads paused, with its
// agent's last error: a reopen is not an un-pause, and a refusal that
// leaves it ended prints only the server's words, since no command on an
// ended session opens its conversation.
func TestResumeOfAFrozenEndedSession(t *testing.T) {
	frozen := protocol.Run{ID: "r1", Status: "completed", Mode: "tui", Paused: true, ConversationError: shellReason, ConversationResumable: true}
	reopened := protocol.Run{ID: "r1", Status: "needs-attention", Mode: "tui", Sandbox: &protocol.RunSandbox{State: protocol.SandboxAwake}}
	refusal := "scheduler: invalid session state transition: session r1 is still ending; try again"
	for _, tc := range []struct {
		name  string
		call  *fakeReply
		after protocol.Run
		want  string
	}{
		{"reopened", &fakeReply{result: struct{}{}}, reopened,
			"session r1 needs-attention\nreopened the session, then started its agent on the conversation it records\n"},
		{"refused", &fakeReply{err: &protocol.Error{Code: protocol.CodeInvalidState, Message: refusal}}, frozen, ""},
	} {
		c := fakeControlMethods(t, map[string]*fakeReply{
			protocol.MethodServerInfo: {result: protocol.ServerInfoResult{ServerVersion: "v1", Member: protocol.Member{ID: "m1"}, Features: []string{protocol.FeatureSandbox}}},
			protocol.MethodRunGet:     reads(frozen, tc.after),
			protocol.MethodRunResume:  tc.call,
		})
		var out bytes.Buffer
		err := resumeRun(c, &out, protocol.RunResumeParams{RunID: "r1"})
		if (err != nil) != (tc.call.err != nil) || out.String() != tc.want {
			t.Errorf("%s: resume printed %q (%v), want %q", tc.name, out.String(), err, tc.want)
		}
	}
}

// An open session is resumed without asking the server what it supports.
func TestResumeOfAnOpenSessionWithNoSandboxSaysItIsStarting(t *testing.T) {
	released := "2026-12-08T09:00:00Z"
	gone := protocol.Run{ID: "r1", Status: "needs-attention", Mode: "acp", Sandbox: &protocol.RunSandbox{State: protocol.SandboxNone, ReleasedAt: &released}}
	starting := gone
	starting.Sandbox = &protocol.RunSandbox{State: protocol.SandboxStarting}
	// The read after the call can be ahead of the build's first step.
	releasing := gone
	releasing.Sandbox = &protocol.RunSandbox{State: protocol.SandboxReleasing, Step: protocol.SandboxStepSave}
	for _, after := range []protocol.Run{starting, gone, releasing} {
		c := fakeControlMethods(t, map[string]*fakeReply{
			protocol.MethodRunResume: {result: struct{}{}},
			protocol.MethodRunGet:    reads(gone, after),
		})
		var out bytes.Buffer
		want := "session r1 needs-attention\nits sandbox is starting; a message sent now is delivered once it is up\n"
		if after.Sandbox.State == protocol.SandboxReleasing {
			want = "session r1 needs-attention\nits sandbox is being released, and a new one starts once that is done; a message sent now is delivered once it is up\n"
		}
		if err := resumeRun(c, &out, protocol.RunResumeParams{RunID: "r1"}); err != nil || out.String() != want {
			t.Fatalf("resume read %s and printed %q (%v), want %q", after.Sandbox.State, out.String(), err, want)
		}
	}
}

// The server refuses a message to a session whose launch is under way.
func TestResumeOfAPausedLaunchPromisesNoDelivery(t *testing.T) {
	paused := protocol.Run{ID: "r1", Status: "provisioning", Mode: "tui", Paused: true,
		Sandbox: &protocol.RunSandbox{State: protocol.SandboxStarting, Step: protocol.SandboxStepSetup}}
	after := paused
	after.Paused = false
	c := fakeControlMethods(t, map[string]*fakeReply{
		protocol.MethodRunResume: {result: struct{}{}},
		protocol.MethodRunGet:    reads(paused, after),
	})
	var out bytes.Buffer
	want := "session r1 provisioning\nun-paused the session\nits sandbox is starting: Running setup\n"
	if err := resumeRun(c, &out, protocol.RunResumeParams{RunID: "r1"}); err != nil || out.String() != want {
		t.Fatalf("resume printed %q (%v), want %q", out.String(), err, want)
	}
}

func TestReopenIsResume(t *testing.T) {
	for _, name := range []string{"resume", "reopen"} {
		for _, args := range [][]string{nil, {"r1", "r2"}, {"--on-its-own"}} {
			err := runResume(name, args)
			if err == nil || !strings.HasSuffix(err.Error(), named(resumeUsage)) {
				t.Errorf("%s %v = %v, want the usage of resume", name, args, err)
			}
		}
	}
}
