package main

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/cli"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// heldServer answers as a server whose hold keeps list does: status
// carries the list while the Assistant is on, and assistant.resume lifts
// it for list's digest and refuses any other with the list as data. calls
// records each call in order: "status", or "resume <digest>".
func heldServer(t *testing.T, list protocol.AssistantResume) (*protocol.Client, func() []string) {
	t.Helper()
	data, err := json.Marshal(list)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var calls []string
	record := func(call string) {
		mu.Lock()
		defer mu.Unlock()
		calls = append(calls, call)
	}
	c := fakeControlMethods(t, map[string]*fakeReply{
		protocol.MethodAssistantStatus: {byParams: func(json.RawMessage) any {
			record("status")
			return protocol.AssistantStatus{UseAssistant: true, Resume: &list}
		}},
		protocol.MethodAssistantResume: {byParams: func(raw json.RawMessage) any {
			var p protocol.AssistantResumeParams
			_ = json.Unmarshal(raw, &p)
			record("resume " + p.Digest)
			if p.Digest == list.Digest {
				return protocol.AssistantResumeResult{Resumed: true}
			}
			return &protocol.Error{Code: protocol.CodeConflict, Message: "what resumes changed since you looked; review the new list", Data: data}
		}},
	})
	return c, func() []string {
		mu.Lock()
		defer mu.Unlock()
		out := calls
		calls = nil
		return out
	}
}

// TestMemberAssistantResumePrintsTheListAndTheCommand: without a digest
// the list comes from assistant.status and ends with the command that
// resumes it; a stale digest prints the new list and the server's error;
// the list's digest resumes; with no hold, or the Assistant off, it says
// so.
func TestMemberAssistantResumePrintsTheListAndTheCommand(t *testing.T) {
	at := time.Date(2026, 12, 15, 9, 30, 0, 0, time.Local)
	list := protocol.AssistantResume{HeldSince: at.Format(time.RFC3339), Digest: "d1", Items: []protocol.AssistantResumeItem{
		{Kind: protocol.AssistantResumeRule, ID: "rule-1", Wording: "Always approve launches of Claude Code on bob's account",
			Inactive: "account m-bob is no longer shared with you"},
		{Kind: protocol.AssistantResumeAutoApprove, ID: protocol.AssistantResumeAutoApprove,
			Wording: "Act without asking: launches, saves, and messages or stops your own sessions with no card.\x1b[2J"},
		{Kind: protocol.AssistantResumeGrant, ID: "grant-1", Version: 2, Paused: true,
			Wording: "In api: answer your own sessions' questions with one of their options (grant v2) · " + protocol.AssistantResumePaused},
		{Kind: protocol.AssistantResumeRule, ID: "rule-2", Wording: "Always approve stopping your own sessions in api", Paused: true,
			Inactive: protocol.AssistantResumePaused},
	}}
	pause := "paused until " + cli.SelfCommand() + " grant resume"
	want := "held since 2026-12-15 09:30: these pass nothing until you resume:\n" +
		"  Always approve launches of Claude Code on bob's account\n" +
		"    Inactive: account m-bob is no longer shared with you\n" +
		"  Act without asking: launches, saves, and messages or stops your own sessions with no card. [2J\n" +
		"  In api: answer your own sessions' questions with one of their options (grant v2) · " + pause + "\n" +
		"  Always approve stopping your own sessions in api\n" +
		"    Inactive: " + pause + "\n" +
		"Resume: " + cli.SelfCommand() + " member assistant resume --digest d1\n"
	c, calls := heldServer(t, list)
	var out strings.Builder
	if err := assistantResume(c, &out, ""); err != nil || out.String() != want {
		t.Fatalf("list = %q, %v; want %q", out.String(), err, want)
	}
	if got := calls(); !slices.Equal(got, []string{"status"}) {
		t.Fatalf("calls for the list = %q; want status only", got)
	}

	out.Reset()
	err := assistantResume(c, &out, "d0")
	var rpcErr *protocol.Error
	if !errors.As(err, &rpcErr) || rpcErr.Code != protocol.CodeConflict || out.String() != want {
		t.Fatalf("stale digest = %q, %v; want the new list and the refusal", out.String(), err)
	}
	if got := calls(); !slices.Equal(got, []string{"resume d0"}) {
		t.Fatalf("calls for a stale digest = %q; want resume with it only", got)
	}

	out.Reset()
	if err = assistantResume(c, &out, "d1"); err != nil || out.String() != "resumed: the hold is lifted; a Pause or a revoked grant still stops what it covers\n" {
		t.Fatalf("resume = %q, %v", out.String(), err)
	}
	if got := calls(); !slices.Equal(got, []string{"resume d1"}) {
		t.Fatalf("calls for the digest = %q; want resume with it only", got)
	}

	free := fakeControlMethods(t, map[string]*fakeReply{
		protocol.MethodAssistantStatus: {result: protocol.AssistantStatus{UseAssistant: true}},
		protocol.MethodAssistantResume: {result: protocol.AssistantResumeResult{}},
	})
	for _, digest := range []string{"", "d1"} {
		out.Reset()
		if err = assistantResume(free, &out, digest); err != nil || out.String() != "nothing is held\n" {
			t.Fatalf("no hold, digest %q = %q, %v", digest, out.String(), err)
		}
	}

	off := fakeControlMethods(t, map[string]*fakeReply{protocol.MethodAssistantStatus: {result: protocol.AssistantStatus{}}})
	out.Reset()
	if err = assistantResume(off, &out, ""); err != nil || !strings.HasPrefix(out.String(), "the assistant is off: ") {
		t.Fatalf("off = %q, %v", out.String(), err)
	}
}
