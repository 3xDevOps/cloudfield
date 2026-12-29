package acphost

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
)

func wakeupCall(id, tool string, input map[string]any) *ToolCall {
	raw, _ := json.Marshal(input)
	return &ToolCall{ID: id, ToolName: tool, Status: "completed", RawInput: raw}
}

func cronCall(id string, input map[string]any, output string) *ToolCall {
	c := wakeupCall(id, "CronCreate", input)
	c.Output = output
	return c
}

func TestAgentWakeupsArePendingUntilTheyFire(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC)
	w := newAgentWakeups(nil)
	w.note(&ToolCall{ID: "w0", ToolName: "ScheduleWakeup", Status: "in_progress", RawInput: json.RawMessage(`{"delaySeconds":1200}`)}, at)
	if w.pending(at) {
		t.Fatal("a wakeup counted before its tool call completed")
	}
	w.note(wakeupCall("w1", "ScheduleWakeup", map[string]any{"delaySeconds": 1200}), at)
	if !w.pending(at.Add(19*time.Minute)) || w.pending(at.Add(21*time.Minute)) {
		t.Fatal("ScheduleWakeup is not pending exactly until it fires")
	}
	w.note(cronCall("c1", map[string]any{"cron": "0 12 * * *", "recurring": false}, "Scheduled one-shot job job-1"), at)
	if !w.pending(at.Add(time.Hour)) || w.pending(at.Add(3*time.Hour)) {
		t.Fatal("a one-shot CronCreate is not pending exactly until noon")
	}
	w.note(cronCall("c2", map[string]any{"cron": "*/5 * * * *"}, "Scheduled recurring job job-2"), at)
	if !w.pending(at.Add(48 * time.Hour)) {
		t.Fatal("a recurring CronCreate stopped counting")
	}
	w.note(wakeupCall("d1", "CronDelete", map[string]any{"id": "job-1"}), at)
	if !w.pending(at.Add(48 * time.Hour)) {
		t.Fatal("deleting the one-shot job ended the recurring one")
	}
	w.note(wakeupCall("d2", "CronDelete", map[string]any{"id": "job-2"}), at)
	if w.pending(at.Add(48 * time.Hour)) {
		t.Fatal("a recurring CronCreate still counts after CronDelete named it")
	}
}

func TestOneShotCronWithABareZonePrefixSetsNoWakeup(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC)
	w := newAgentWakeups(nil)
	for _, spec := range []string{"TZ=UTC", "CRON_TZ=Europe/Berlin", "TZ=UTC\t0\t9\t*\t*\t*"} {
		w.note(cronCall(spec, map[string]any{"cron": spec, "recurring": false}, "Scheduled one-shot job"), at)
	}
	if w.pending(at) {
		t.Fatal("a one-shot CronCreate with a bare zone prefix set a wakeup")
	}
}

func TestAgentWakeupsAreReadBackFromTheLog(t *testing.T) {
	t.Parallel()
	log, err := OpenLog(filepath.Join(t.TempDir(), "items.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	at := time.Now().UTC()
	for _, it := range []Item{
		{Kind: KindToolCall, Time: at.Add(-2 * time.Hour), ToolCall: wakeupCall("old", "ScheduleWakeup", map[string]any{"delaySeconds": 60})},
		{Kind: KindReset, Time: at.Add(-time.Hour)},
		{Kind: KindToolCall, Time: at, ToolCall: cronCall("cron", map[string]any{"cron": "*/5 * * * *"}, "Scheduled job job-3")},
		{Kind: KindToolCall, Time: at, ToolCall: cronCall("gone", map[string]any{"cron": "0 * * * *"}, "Scheduled job job-4")},
		{Kind: KindToolCall, Time: at.Add(time.Minute), ToolCall: wakeupCall("delete", "CronDelete", map[string]any{"id": "job-4"})},
	} {
		if err = log.Append(&it); err != nil {
			t.Fatal(err)
		}
	}
	w, err := scanAgentWakeups(log, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !w.pending(at.Add(time.Hour)) || len(w.crons) != 1 || !w.at.IsZero() {
		t.Fatalf("scanned wakeups = %+v, want the recurring cron after the reset only", w)
	}
}

// TestDenyToolsRefusesTimersAndSetsNoWakeup has the scripted agent ask for
// and then complete ScheduleWakeup and CronCreate: with them denied, both
// requests are rejected before AutoAllow and the session records no wakeup.
func TestDenyToolsRefusesTimersAndSetsNoWakeup(t *testing.T) {
	for _, tc := range []struct {
		deny    []string
		reply   string
		pending bool
	}{
		{[]string{"ScheduleWakeup", "CronCreate"}, "ScheduleWakeup: reject\nCronCreate: reject", false},
		{nil, "ScheduleWakeup: allow\nCronCreate: allow", true},
	} {
		s, rec := startReal(t, Config{AutoAllow: true, DenyTools: tc.deny})
		if _, err := s.Prompt(t.Context(), textPrompt(acpmock.PromptSetTimers), false, nil); err != nil {
			t.Fatal(err)
		}
		if reason := rec.waitIdle(t); reason != "end_turn" {
			t.Fatalf("deny %v: turn ended with %q", tc.deny, reason)
		}
		its := items(t, s)
		if got := messageText(its, "assistant"); got != tc.reply {
			t.Errorf("deny %v: agent replied %q, want %q", tc.deny, got, tc.reply)
		}
		if got := s.State().WakeupPending; got != tc.pending {
			t.Errorf("deny %v: wakeup pending %v, want %v", tc.deny, got, tc.pending)
		}
	}
}

// TestDenyToolsDecidesByTheToolCallsName asks permission for tool calls
// named Bash and ScheduleWakeup and for one whose name never arrives: with
// ScheduleWakeup denied, the first is allowed, the second refused, and the
// third refused once the wait for its name ends, each refusal with a notice
// that says why.
func TestDenyToolsDecidesByTheToolCallsName(t *testing.T) {
	shortenAnnounceWait(t)
	m := newMockAgent(t, loadFixture(t, "claude"))
	got := make(chan string, 3)
	m.onPrompt = func(m *mockAgent, call promptCall) (any, *acp.RequestError) {
		for id, tool := range map[string]string{"bash-1": "Bash", "wake-1": "ScheduleWakeup"} {
			m.update(map[string]any{"sessionUpdate": "tool_call", "toolCallId": id, "title": tool, "kind": "other", "status": "pending",
				"_meta": map[string]any{"claudeCode": map[string]any{"toolName": tool}}})
		}
		for _, id := range []string{"bash-1", "wake-1", "unnamed-1"} {
			res, err := m.request(call.ctx, acp.ClientMethodSessionRequestPermission, map[string]any{
				"sessionId": m.sessionID(),
				"toolCall":  map[string]any{"toolCallId": id, "title": id, "kind": "other", "status": "pending"},
				"options": []any{
					map[string]any{"optionId": "allow", "name": "Allow", "kind": "allow_once"},
					map[string]any{"optionId": "reject", "name": "Reject", "kind": "reject_once"},
				},
			})
			if err != nil {
				t.Error(err)
			}
			got <- string(res)
		}
		return map[string]any{"stopReason": "end_turn"}, nil
	}
	s, rec := startMock(t, m, Config{AutoAllow: true, DenyTools: []string{"ScheduleWakeup", "CronCreate"}, DenyReason: "no timers here"})
	if _, err := s.Prompt(t.Context(), textPrompt("go"), false, nil); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"allow", "reject", "reject"} {
		if res := <-got; res != `{"outcome":{"optionId":"`+want+`","outcome":"selected"}}` {
			t.Errorf("answer %s, want %s", res, want)
		}
	}
	rec.waitIdle(t)
	var notices []string
	for _, it := range ofKind(items(t, s), KindNotice) {
		notices = append(notices, it.Notice.Title)
	}
	want := []string{"ScheduleWakeup is refused: no timers here", "A permission request is refused: its tool call unnamed-1 named no tool within 50ms"}
	if !slices.Equal(notices, want) {
		t.Errorf("notices %q, want %q", notices, want)
	}
}
