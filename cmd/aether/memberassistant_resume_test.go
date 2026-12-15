package main

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// TestMemberAssistantResumePrintsTheListAndTheCommand: the list prints
// each item and the command that resumes it; a stale digest prints the new
// list and the error as returned; a resume and an empty hold say so.
func TestMemberAssistantResumePrintsTheListAndTheCommand(t *testing.T) {
	at := time.Date(2026, 12, 15, 9, 30, 0, 0, time.Local)
	list := protocol.AssistantResume{HeldSince: at.Format(time.RFC3339), Digest: "d1", Items: []protocol.AssistantResumeItem{
		{Kind: protocol.AssistantResumeRule, ID: "rule-1", Wording: "Always approve launches of Claude Code on bob's account",
			Inactive: "account m-bob is no longer shared with you"},
		{Kind: protocol.AssistantResumeAutoApprove, ID: protocol.AssistantResumeAutoApprove,
			Wording: "Act without asking: launches, saves, and messages or stops your own sessions with no card.\x1b[2J"},
	}}
	data, err := json.Marshal(list)
	if err != nil {
		t.Fatal(err)
	}
	reply := &fakeReply{byParams: func(raw json.RawMessage) any {
		var p protocol.AssistantResumeParams
		_ = json.Unmarshal(raw, &p)
		switch p.Digest {
		case "":
			return protocol.AssistantResumeResult{Resume: &list}
		case "d1":
			return protocol.AssistantResumeResult{Resumed: true}
		}
		return protocol.AssistantResumeResult{}
	}}
	c := fakeControlMethods(t, map[string]*fakeReply{protocol.MethodAssistantResume: reply})
	var out strings.Builder
	if err = assistantResume(c, &out, ""); err != nil {
		t.Fatal(err)
	}
	want := "held since 2026-12-15 09:30: these pass nothing until you resume:\n" +
		"  Always approve launches of Claude Code on bob's account\n" +
		"    Inactive: account m-bob is no longer shared with you\n" +
		"  Act without asking: launches, saves, and messages or stops your own sessions with no card. [2J\n" +
		"Resume: cloudfield member assistant resume --digest d1\n"
	if out.String() != want {
		t.Fatalf("list = %q, want %q with no control character", out.String(), want)
	}
	for digest, line := range map[string]string{"d1": "resumed: your rules, grants and auto-approval apply again\n", "gone": "nothing is held\n"} {
		out.Reset()
		if err = assistantResume(c, &out, digest); err != nil || out.String() != line {
			t.Fatalf("resume --digest %s = %q, %v; want %q", digest, out.String(), err, line)
		}
	}

	stale := fakeControlMethods(t, map[string]*fakeReply{protocol.MethodAssistantResume: {err: &protocol.Error{
		Code: protocol.CodeConflict, Message: "what resumes changed since you looked; review the new list", Data: data}}})
	out.Reset()
	err = assistantResume(stale, &out, "d0")
	var rpcErr *protocol.Error
	if !errors.As(err, &rpcErr) || rpcErr.Message != "what resumes changed since you looked; review the new list" ||
		!strings.HasSuffix(out.String(), "Resume: cloudfield member assistant resume --digest d1\n") {
		t.Fatalf("stale digest = %q, %v; want the new list and the refusal", out.String(), err)
	}
}
