package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func TestMessagePrintsTheReceipt(t *testing.T) {
	after := "2026-10-25T06:00:45Z"
	for _, tc := range []struct {
		message protocol.RoomMessage
		out     string
		err     string
	}{
		{message: protocol.RoomMessage{ID: "m1", State: protocol.RoomMessageSent}, out: "message m1 delivered to session r1\n"},
		{message: protocol.RoomMessage{ID: "m1", State: protocol.RoomMessageSent, AgentDelivery: "queued"},
			out: "message m1 sent to session r1, queued behind the agent's current turn\n"},
		{message: protocol.RoomMessage{ID: "m1", State: protocol.RoomMessageQueued, DeliverAfter: &after},
			out: "message m1 queued for the member in control of session r1, who can approve or deny it; otherwise it is delivered at " + after + "\n"},
		{message: protocol.RoomMessage{ID: "m1", State: protocol.RoomMessageDenied, Failure: &protocol.RoomMessageFailure{Message: "denied by the controller"}},
			err: "message m1 to session r1 was denied: denied by the controller"},
		{message: protocol.RoomMessage{ID: "m1", State: protocol.RoomMessageNotSent}, err: "message m1 to session r1 was not sent"},
	} {
		c := fakeControlMethods(t, map[string]*fakeReply{protocol.MethodRunInject: {result: protocol.RunRoomPostResult{Message: tc.message}}})
		var out bytes.Buffer
		err := sendMessage(c, &out, "r1", "hi", nil, false, "k-1")
		if tc.err != "" {
			if err == nil || err.Error() != tc.err {
				t.Errorf("%s message: error %v, want %q", tc.message.State, err, tc.err)
			}
			continue
		}
		if err != nil || out.String() != tc.out {
			t.Errorf("%s message: printed %q (%v), want %q", tc.message.State, out.String(), err, tc.out)
		}
	}
}

// A message held because the session has no conversation open says so,
// with the session's reason and the ways to open one.
func TestAHeldMessageSaysWhyItIsQueued(t *testing.T) {
	held := protocol.RunRoomPostResult{Message: protocol.RoomMessage{ID: "m1", State: protocol.RoomMessageSent, AgentDelivery: "queued"}, Outcome: "queued"}
	for _, r := range []protocol.Run{
		{ID: "r1", Status: "needs-attention", Mode: "tui", ConversationError: "the agent exited with code 0", ConversationResumable: true},
		{ID: "r1", Status: "needs-attention", Mode: "acp", ConversationError: lostConversation},
	} {
		c := fakeControlMethods(t, map[string]*fakeReply{
			protocol.MethodRunInject: {result: held},
			protocol.MethodRunGet:    {result: protocol.RunResult{Run: r}},
		})
		until := "a conversation opens"
		if r.Mode == "tui" {
			until = "its agent runs"
		}
		var want bytes.Buffer
		want.WriteString("message m1 sent to session r1, queued until " + until + "\n")
		if err := printConversation(&want, r, true); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := sendMessage(c, &out, "r1", "hi", nil, false, "k-1"); err != nil || out.String() != want.String() {
			t.Errorf("%s session: message printed %q (%v), want %q", r.Mode, out.String(), err, want.String())
		}
	}
}

// A server that sends the cause words the wait by it, whatever the session
// says of its conversation.
func TestAQueuedMessageIsWordedByItsCause(t *testing.T) {
	shell := protocol.Run{ID: "r1", Status: "needs-attention", Mode: "tui", ConversationError: "the agent exited with code 0", ConversationResumable: true}
	starting := shell
	starting.Sandbox = &protocol.RunSandbox{State: protocol.SandboxStarting, Step: protocol.SandboxStepSetup}
	failed := shell
	failed.Sandbox = &protocol.RunSandbox{State: protocol.SandboxNone, Error: "no memory for the session"}
	overDisk := shell
	overDisk.Sandbox = &protocol.RunSandbox{State: protocol.SandboxNone, ReleasedFor: protocol.ReleasedForDisk, Error: "32.1 GB of 32.0 GB"}
	removing := shell
	removing.Sandbox = &protocol.RunSandbox{State: protocol.SandboxReleasing, Step: protocol.SandboxStepSave, ReleasedFor: protocol.ReleasedForDisk}
	paused := shell
	paused.Paused, paused.Sandbox = true, &protocol.RunSandbox{State: protocol.SandboxNone}
	var ways bytes.Buffer
	if err := printConversation(&ways, shell, true); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		cause string
		run   protocol.Run
		want  string
	}{
		{protocol.RoomCauseSandbox, starting, "queued until its sandbox is up\nits sandbox is starting: Running setup; a message sent now is delivered once it is up\n"},
		{protocol.RoomCauseSandbox, failed, "queued until its sandbox is up\nits sandbox did not start: no memory for the session\n" + named("  cloudfield resume r1    # starts a new sandbox\n")},
		{protocol.RoomCauseSandbox, overDisk, "queued until its sandbox is up\nits sandbox was removed at its disk limit: 32.1 GB of 32.0 GB\n" + named("  cloudfield resume r1    # starts a new sandbox\n")},
		{protocol.RoomCauseSandbox, removing, "queued until its sandbox is up\nits sandbox is being removed at its disk limit; a message sent now waits until a person resumes the session\n" + named("  cloudfield resume r1    # starts a new sandbox once that is done\n")},
		{protocol.RoomCauseSandbox, paused, "queued until its sandbox is up\n" + named("  cloudfield resume r1    # un-pauses the session and starts its sandbox\n")},
		{protocol.RoomCauseAgentNotRunning, shell, "queued until its agent runs\n" + ways.String()},
		{protocol.RoomCauseConversationNotOpen, protocol.Run{ID: "r1", Mode: "acp"}, "queued until a conversation opens\n"},
	} {
		c := fakeControlMethods(t, map[string]*fakeReply{
			protocol.MethodRunInject: {result: protocol.RunRoomPostResult{Message: protocol.RoomMessage{ID: "m1", State: protocol.RoomMessageSent, AgentDelivery: "queued", Cause: tc.cause}}},
			protocol.MethodRunGet:    {result: protocol.RunResult{Run: tc.run}},
		})
		var out bytes.Buffer
		want := "message m1 sent to session r1, " + tc.want
		if err := sendMessage(c, &out, "r1", "hi", nil, false, "k-1"); err != nil || out.String() != want {
			t.Errorf("cause %s: message printed %q (%v), want %q", tc.cause, out.String(), err, want)
		}
	}
}

func TestMessageSteersAndAttachesUploadedFiles(t *testing.T) {
	dir := t.TempDir()
	shot, notes := filepath.Join(dir, "shot.png"), filepath.Join(dir, "notes.txt")
	png, text := []byte("\x89PNG\r\n\x1a\npixels"), []byte("line one\n")
	if err := os.WriteFile(shot, png, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(notes, text, 0o600); err != nil {
		t.Fatal(err)
	}
	const imageRef, fileRef = "/root/.aether/terminal-images/a.png", "/root/.aether/terminal-files/b/notes.txt"
	replies := map[string]*fakeReply{
		protocol.MethodTerminalImage: {result: protocol.TerminalUploadResult{Path: imageRef}},
		protocol.MethodTerminalFile:  {result: protocol.TerminalUploadResult{Path: fileRef}},
		protocol.MethodRunInject:     {result: protocol.RunRoomPostResult{Message: protocol.RoomMessage{ID: "m1", State: protocol.RoomMessageSent}}},
	}
	inject := func(stdin string, args ...string) protocol.RunInjectParams {
		t.Helper()
		send, err := parseMessage(args, strings.NewReader(stdin))
		if err != nil {
			t.Fatal(err)
		}
		if err := send(fakeControlMethods(t, replies), io.Discard); err != nil {
			t.Fatal(err)
		}
		var sent protocol.RunInjectParams
		if err := json.Unmarshal(replies[protocol.MethodRunInject].params(), &sent); err != nil || sent.IdempotencyKey == "" {
			t.Fatalf("run.inject params = %s (%v), want an idempotency key", replies[protocol.MethodRunInject].params(), err)
		}
		return sent
	}
	sent := inject("", "--steer", "--attach", shot, "--attach", notes, "r1", "--steer=true is ignored,", "-v", "too")
	for method, want := range map[string]any{
		protocol.MethodTerminalImage: protocol.TerminalImageParams{RunID: "r1", Content: base64.StdEncoding.EncodeToString(png)},
		protocol.MethodTerminalFile:  protocol.TerminalFileParams{RunID: "r1", Name: "notes.txt", Content: base64.StdEncoding.EncodeToString(text)},
		protocol.MethodRunInject: protocol.RunInjectParams{RunID: "r1", Message: "--steer=true is ignored, -v too", Attachments: []string{imageRef, fileRef},
			IdempotencyKey: sent.IdempotencyKey, Steer: true},
	} {
		wantJSON, err := json.Marshal(want)
		if err != nil {
			t.Fatal(err)
		}
		if got := replies[method].params(); string(got) != string(wantJSON) {
			t.Errorf("%s params = %s, want %s", method, got, wantJSON)
		}
	}
	if got := inject("--steer\n", "r1", "-"); got.Message != "--steer" || got.Steer {
		t.Errorf("--steer on stdin sent %+v, want it as the message text", got)
	}
	if got := inject("", "--attach", notes, "r1"); got.Message != "" || !slices.Equal(got.Attachments, []string{fileRef}) {
		t.Errorf("--attach without text sent %+v, want only %s", got, fileRef)
	}

	send, err := parseMessage([]string{"--attach", shot, "r1"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(shot, domain.MaxImageBytes+1); err != nil {
		t.Fatal(err)
	}
	if err := send(fakeControlMethods(t, replies), io.Discard); err == nil || !strings.Contains(err.Error(), "shot.png: grew past the 8 MiB image limit") {
		t.Errorf("an image that grew after the size check = %v, want it refused", err)
	}
}

func TestMessageRefusesWhatItCannotSendBeforeDialing(t *testing.T) {
	dir := t.TempDir()
	big, shot := filepath.Join(dir, "big.bin"), filepath.Join(dir, "shot.png")
	if err := os.WriteFile(big, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(big, configMaxFileBytes+1); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(shot, []byte("\x89PNG\r\n\x1a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(shot, domain.MaxImageBytes+1); err != nil {
		t.Fatal(err)
	}
	for want, args := range map[string][]string{
		"big.bin: 67108865 bytes is over the 64 MiB limit":      {"--attach", big, "r1", "hi"},
		"shot.png: 8388609 bytes is over the 8 MiB image limit": {"--attach", shot, "r1", "hi"},
		"attach " + dir + ": not a regular file":                {"--attach", dir, "r1"},
		"message: 9 --attach files, at most 8":                  append(slices.Repeat([]string{"--attach", big}, 9), "r1"),
		"message: --attach comes after the session id":          {"r1", "use this mock", "--attach", "mock.png"},
		"message: --steer comes after the session id":           {"r1", "--steer", "stop editing the README"},
		"message: -attach=mock.png comes after the session id":  {"r1", "-attach=mock.png", "use this mock"},
		"message: --attach=My Shot.png comes after the session": {"r1", "match this", "--attach=My Shot.png"},
		"or pipe a message that starts with it on stdin with -": {"r1", "--steer"},
		"attach: ": {"--attach", filepath.Join(dir, "missing.png"), "r1", "hi"},
	} {
		if _, err := parseMessage(args, nil); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("message %v = %v, want %q", args, err, want)
		}
	}
}

func TestRunActionsPrintTheStatusAndNameMissingRuns(t *testing.T) {
	c := fakeControlMethods(t, map[string]*fakeReply{
		protocol.MethodRunPause: {result: struct{}{}},
		protocol.MethodRunGet:   {result: protocol.RunResult{Run: protocol.Run{ID: "r1", Status: "running", Paused: true}}},
		protocol.MethodRunKill:  {err: &protocol.Error{Code: protocol.CodeNotFound, Message: "store: not found"}},
	})
	var out bytes.Buffer
	if err := actOnRun(c, &out, protocol.MethodRunPause, "r1"); err != nil || out.String() != "session r1 paused\n" {
		t.Fatalf("pause printed %q (%v), want session r1 paused", out.String(), err)
	}
	if err := actOnRun(c, &out, protocol.MethodRunKill, "r9"); err == nil || err.Error() != named("session r9 not found; cloudfield sessions lists sessions") {
		t.Fatalf("kill of an unknown run = %v", err)
	}
	if strings.Contains(out.String(), "r9") {
		t.Fatalf("kill of an unknown run printed %q", out.String())
	}
}

func TestInterruptSaysItWasSentOrWhyNot(t *testing.T) {
	reply := &fakeReply{result: struct{}{}}
	c := fakeControlMethods(t, map[string]*fakeReply{protocol.MethodRunInterrupt: reply})
	var out bytes.Buffer
	if err := interruptSession(c, &out, "r1"); err != nil || out.String() != "sent an interrupt to session r1\n" {
		t.Fatalf("interrupt printed %q (%v), want no claim that a turn was running", out.String(), err)
	}
	if got := string(reply.params()); got != `{"run_id":"r1"}` {
		t.Fatalf("run.interrupt params = %s", got)
	}

	reason := "scheduler: the session's agent takes an interrupt only in its own terminal: run cloudfield attach r2 and press the agent's own interrupt key"
	c = fakeControlMethods(t, map[string]*fakeReply{protocol.MethodRunInterrupt: {err: &protocol.Error{Code: protocol.CodeInvalidState, Message: reason}}})
	out.Reset()
	if err := interruptSession(c, &out, "r2"); err == nil || !strings.Contains(err.Error(), reason) || out.Len() != 0 {
		t.Fatalf("interrupt of a Standard session = %v, printed %q; want the server's reason and nothing printed", err, out.String())
	}
}
