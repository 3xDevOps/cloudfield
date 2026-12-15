package main

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// heldServer answers as a server whose hold keeps list does: status
// carries the list while the Assistant is on, and assistant.resume lifts
// it for list's digest and refuses any other with the list as data.
func heldServer(t *testing.T, list protocol.AssistantResume) *protocol.Client {
	t.Helper()
	data, err := json.Marshal(list)
	if err != nil {
		t.Fatal(err)
	}
	return fakeControlMethods(t, map[string]*fakeReply{
		protocol.MethodAssistantStatus: {result: protocol.AssistantStatus{UseAssistant: true, Resume: &list}},
		protocol.MethodAssistantResume: {byParams: func(raw json.RawMessage) any {
			var p protocol.AssistantResumeParams
			_ = json.Unmarshal(raw, &p)
			if p.Digest == list.Digest {
				return protocol.AssistantResumeResult{Resumed: true}
			}
			return &protocol.Error{Code: protocol.CodeConflict, Message: "what resumes changed since you looked; review the new list", Data: data}
		}},
	})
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
	}}
	want := "held since 2026-12-15 09:30: these pass nothing until you resume:\n" +
		"  Always approve launches of Claude Code on bob's account\n" +
		"    Inactive: account m-bob is no longer shared with you\n" +
		"  Act without asking: launches, saves, and messages or stops your own sessions with no card. [2J\n" +
		"Resume: cloudfield member assistant resume --digest d1\n"
	c := heldServer(t, list)
	var out strings.Builder
	if err := assistantResume(c, &out, ""); err != nil || out.String() != want {
		t.Fatalf("list = %q, %v; want %q", out.String(), err, want)
	}

	out.Reset()
	err := assistantResume(c, &out, "d0")
	var rpcErr *protocol.Error
	if !errors.As(err, &rpcErr) || rpcErr.Code != protocol.CodeConflict || out.String() != want {
		t.Fatalf("stale digest = %q, %v; want the new list and the refusal", out.String(), err)
	}

	out.Reset()
	if err = assistantResume(c, &out, "d1"); err != nil || out.String() != "resumed: your rules, grants and auto-approval apply again\n" {
		t.Fatalf("resume = %q, %v", out.String(), err)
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
