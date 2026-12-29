package main

import (
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func TestMemberAssistantShowsTheAssistantFiles(t *testing.T) {
	at := time.Date(2026, 12, 15, 10, 4, 0, 0, time.Local)
	head := "auto-approve  off: each action below waits for your approval on a card\n" +
		"covers        launching sessions, messaging and stopping your own sessions, saving your environment\n" +
		"always asks   messaging or stopping another member's session\n" +
		"not covered   the assistant's own shell and file tools, which never ask\n"
	for _, tc := range []struct {
		name string
		disk *protocol.AssistantDisk
		want string
	}{
		{"unmeasured", nil, head},
		{"measured", &protocol.AssistantDisk{Bytes: 3 << 29, LimitBytes: 2 << 30, Parts: protocol.AssistantDiskParts{Home: 1 << 30, History: 1 << 29}, MeasuredAt: at.Format(time.RFC3339)},
			head + "files         1.5 GB of 2.0 GB (conversation 1.0 GB, history 0.5 GB; measured 2026-12-15 10:04)\n"},
		{"uncounted", &protocol.AssistantDisk{Uncounted: true, LimitBytes: 2 << 30, MeasuredAt: at.Format(time.RFC3339)},
			head + "files         too many files and folders to measure (measured 2026-12-15 10:04); New conversation deletes the conversation files\n"},
	} {
		c := fakeControlMethods(t, map[string]*fakeReply{
			protocol.MethodAssistantSettings: {result: protocol.AssistantSettings{}},
			protocol.MethodAssistantStatus:   {result: protocol.AssistantStatus{Disk: tc.disk}},
		})
		var out strings.Builder
		if err := assistantSettings(c, &out, protocol.AssistantSettingsParams{}); err != nil || out.String() != tc.want {
			t.Errorf("%s: output %q, %v; want %q", tc.name, out.String(), err, tc.want)
		}
	}
}

func TestMemberAssistantNamesTheHold(t *testing.T) {
	at := time.Date(2026, 12, 15, 9, 30, 0, 0, time.Local)
	tail := "covers        launching sessions, messaging and stopping your own sessions, saving your environment\n" +
		"always asks   messaging or stopping another member's session\n" +
		"not covered   the assistant's own shell and file tools, which never ask\n"
	held := "held          since 2026-12-15 09:30: your approval rules, grants and auto-approval pass nothing until you run " +
		named("cloudfield member assistant resume") + "\n"
	hold := &protocol.AssistantResume{HeldSince: at.Format(time.RFC3339), Items: []protocol.AssistantResumeItem{}, Digest: "d1"}
	for _, tc := range []struct {
		name   string
		auto   bool
		resume *protocol.AssistantResume
		want   string
	}{
		{"auto on, held", true, hold, "auto-approve  on, held: each action below waits for your approval on a card until you resume\n" + tail + held},
		{"auto off, held", false, hold, "auto-approve  off: each action below waits for your approval on a card\n" + tail + held},
		{"auto on, not held", true, nil, "auto-approve  on: the actions below run without a card, noted in the transcript first\n" + tail},
		{"auto off, not held", false, nil, "auto-approve  off: each action below waits for your approval on a card\n" + tail},
	} {
		c := fakeControlMethods(t, map[string]*fakeReply{
			protocol.MethodAssistantSettings: {result: protocol.AssistantSettings{AutoApprove: tc.auto}},
			protocol.MethodAssistantStatus:   {result: protocol.AssistantStatus{UseAssistant: true, Resume: tc.resume}},
		})
		var out strings.Builder
		if err := assistantSettings(c, &out, protocol.AssistantSettingsParams{}); err != nil || out.String() != tc.want {
			t.Errorf("%s: output %q, %v; want %q", tc.name, out.String(), err, tc.want)
		}
	}
}

func TestMemberAssistantShowsTheSettingWhenTheFilesCannotBeRead(t *testing.T) {
	c := fakeControlMethods(t, map[string]*fakeReply{
		protocol.MethodAssistantSettings: {result: protocol.AssistantSettings{AutoApprove: true}},
		protocol.MethodAssistantStatus:   {err: &protocol.Error{Code: protocol.CodeInternal, Message: "read the queue: disk I/O error"}},
	})
	var out strings.Builder
	err := assistantSettings(c, &out, protocol.AssistantSettingsParams{})
	if !strings.HasPrefix(out.String(), "auto-approve  on: the actions below run without a card") || err == nil ||
		!strings.Contains(err.Error(), "read the size of the Assistant's files") || !strings.Contains(err.Error(), "disk I/O error") {
		t.Fatalf("output %q, error %v; want the setting shown and the failed read named", out.String(), err)
	}
}

func TestAssistantRulesListsAndRevokes(t *testing.T) {
	at := time.Date(2026, 11, 3, 14, 2, 0, 0, time.Local)
	c := fakeControlMethods(t, map[string]*fakeReply{
		protocol.MethodAssistantRules: {result: protocol.AssistantRulesResult{Rules: []protocol.AssistantRule{
			{ID: "rule-1", Method: protocol.MethodRunLaunch, Wording: "Always approve launches of Claude Code (Enhanced) in api on your account, permission default, for any task",
				Summary: `Launch claude (acp) in api: "Fix it"`, CreatedAt: at, LastUsedAt: at, Uses: 3},
			{ID: "rule-2", Method: protocol.MethodRunKill, Wording: "Always approve stopping your own sessions in web", Summary: "Stop session run-1",
				CreatedAt: at, Inactive: "workspace ws-web no longer exists or you lost access to it"},
		}}},
		protocol.MethodAssistantRuleRevoke: {result: struct{}{}},
	})
	var out strings.Builder
	if err := assistantRules(c, &out, ""); err != nil {
		t.Fatal(err)
	}
	want := "rule-1  created 2026-11-03 14:02, 3 uses, last 2026-11-03 14:02\n" +
		"  Always approve launches of Claude Code (Enhanced) in api on your account, permission default, for any task\n" +
		"  from: Launch claude (acp) in api: \"Fix it\"\n" +
		"rule-2  created 2026-11-03 14:02, never used\n" +
		"  Always approve stopping your own sessions in web\n" +
		"  from: Stop session run-1\n" +
		"  Inactive: workspace ws-web no longer exists or you lost access to it\n"
	if out.String() != want {
		t.Fatalf("list = %q, want %q", out.String(), want)
	}
	out.Reset()
	if err := assistantRules(c, &out, "rule-1"); err != nil || out.String() != "revoked rule-1: the cards it passed ask again\n" {
		t.Fatalf("revoke = %q, %v", out.String(), err)
	}
}

// A card's summary quotes the task the assistant wrote, so the list prints
// no control character that could drive the terminal.
func TestAssistantRulesNeutralizesControlCharacters(t *testing.T) {
	c := fakeControlMethods(t, map[string]*fakeReply{
		protocol.MethodAssistantRules: {result: protocol.AssistantRulesResult{Rules: []protocol.AssistantRule{{
			ID: "rule-1", Wording: "Always approve\x07", Summary: "Launch \x1b[2J\x1b]8;;https://example.invalid\x07x\x1b]8;;\x07\rdone", CreatedAt: time.Now(),
		}}}},
	})
	var out strings.Builder
	if err := assistantRules(c, &out, ""); err != nil {
		t.Fatal(err)
	}
	if strings.ContainsAny(out.String(), "\x1b\x07\r") {
		t.Fatalf("list = %q, want no control characters", out.String())
	}
}
