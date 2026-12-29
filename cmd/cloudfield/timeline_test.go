package main

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/cli"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/testhome"
)

// TestTimelineDetailIsPrintable pins that agent-authored event text is
// neutralized before it reaches the operator's terminal: an escape
// sequence or tab in a timeline note must not survive into the table.
func TestTimelineDetailIsPrintable(t *testing.T) {
	payload, err := json.Marshal(events.TimelinePayload{
		Kind:    events.TimelineNote,
		Message: "coordination message: \x1b[2J\x07spoof\tcolumn",
	})
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	ev := protocol.Event{Type: string(events.TypeTimeline), Payload: payload}
	got := printable(timelineDetail(ev, func(id string) string { return id }))
	if strings.ContainsFunc(got, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		t.Fatalf("detail carries control characters: %q", got)
	}
	if !strings.Contains(got, "spoof") {
		t.Fatalf("detail lost its text: %q", got)
	}
}

func TestTimelineDetailNamesAgentMail(t *testing.T) {
	for _, tc := range []struct {
		payload events.Payload
		want    string
	}{
		{events.CoordMessagePayload{MessageID: "m1", FromRunID: "r1", ToRunID: "r2", Kind: "question"}, "r1 -> r2 · question"},
		{events.CoordMessageAckedPayload{MessageID: "m1", ToRunID: "r2"}, "r2 acknowledged m1"},
		{events.TimelinePayload{Kind: events.TimelineReport, Outcome: "success", Summary: "added the check\nand its test"}, "success: added the check ..."},
		{events.RunStatusPayload{From: "running", To: "needs-attention", Reason: "waiting for 2 workers", Activity: "waiting-agents", Cause: events.CauseWorkers},
			"running -> needs-attention (waiting for 2 workers) · waiting-agents by workers"},
		{events.RunStatusPayload{From: "needs-attention", To: "needs-attention", Reason: "turn interrupted", Warning: "Codex dismissed questions that could not be recorded for you to see: no space left on device", Activity: "needs-you"},
			"needs-attention -> needs-attention (turn interrupted) · needs-you · warning: Codex dismissed questions that could not be recorded for you to see: no space left on device"},
		{events.TimelinePayload{Kind: events.TimelineReport, Outcome: "waiting", WaitingFor: "ci", Summary: "CI on PR 12"}, "waiting for ci: CI on PR 12"},
		{events.RunDiffPayload{NotCurrent: &events.DiffNotCurrent{Since: time.Date(2026, 12, 6, 14, 2, 0, 0, time.Local), Error: "git diff: exit status 128"}},
			"diff not current since 2026-12-06 14:02:00: git diff: exit status 128"},
		{events.RunDiffPayload{NotCurrent: &events.DiffNotCurrent{Since: time.Date(2026, 12, 6, 14, 2, 0, 0, time.Local), Error: "gitengine: the session's VM could not take a snapshot of its checkout", Reported: "git add: disk full"}},
			`diff not current since 2026-12-06 14:02:00: gitengine: the session's VM could not take a snapshot of its checkout; reported by the session: git add: disk full`},
	} {
		raw, err := json.Marshal(tc.payload)
		if err != nil {
			t.Fatalf("marshal payload: %v", err)
		}
		ev := protocol.Event{Type: string(tc.payload.EventType()), Payload: raw}
		if got := timelineDetail(ev, func(id string) string { return id }); got != tc.want {
			t.Fatalf("detail = %q, want %q", got, tc.want)
		}
	}
}

func TestTimelineShowsSessionReportedTextAsReportedOnOneRow(t *testing.T) {
	const head = "diff not current since 2026-12-06 14:02:00: gitengine: the session's VM could not take a snapshot of its checkout; reported by the session: "
	for _, tc := range []struct{ reported, want string }{
		{`git commit -m 'a"b'`, `git commit -m 'a"b'`},
		{`git push cloudfield 'rel$1' 'o'\''brien'`, `git push cloudfield 'rel$1' 'o'\''brien'`},
		{`C:\repo\.git\index.lock: File exists`, `C:\repo\.git\index.lock: File exists`},
		{"git add: disk full\n\x1b[2Kfatal:\tdone\u009b2J", "git add: disk full  [2Kfatal: done 2J"},
	} {
		raw, err := json.Marshal(events.RunDiffPayload{NotCurrent: &events.DiffNotCurrent{Since: time.Date(2026, 12, 6, 14, 2, 0, 0, time.Local), Error: "gitengine: the session's VM could not take a snapshot of its checkout", Reported: tc.reported}})
		if err != nil {
			t.Fatalf("marshal payload: %v", err)
		}
		ev := protocol.Event{Type: string(events.TypeRunDiff), Payload: raw}
		if got := printable(timelineDetail(ev, func(id string) string { return id })); got != head+tc.want {
			t.Errorf("row detail = %q, want %q", got, head+tc.want)
		}
	}
}

func TestTimelineActorShowsWhatAMessageCameVia(t *testing.T) {
	for _, tc := range []struct {
		actor   string
		payload events.Payload
		want    string
	}{
		{"mem-ada", events.RoomMessagePayload{MessageID: "m1", ActorID: "mem-ada", Via: domain.ViaAssistant}, "mem-ada's Assistant"},
		{"mem-ada", events.RoomMessagePayload{MessageID: "m1", ActorID: "mem-ada", Via: "ChatGPT"}, "mem-ada (ChatGPT connector)"},
		{"mem-ada", events.RoomMessagePayload{MessageID: "m1", ActorID: "mem-ada", Via: "the \u0410ssistant"}, "mem-ada (the \u0410ssistant connector)"},
		{"mem-ada", events.RoomMessagePayload{MessageID: "m1", ActorID: "mem-ada", Via: "the\tAssistant"}, "mem-ada (the Assistant connector)"},
		{"mem-ada", events.RoomMessagePayload{MessageID: "m1", ActorID: "mem-ada", Via: domain.ViaAgentMail}, "mem-ada"},
		{"mem-ada", events.RoomMessagePayload{MessageID: "m1", ActorID: "mem-ada"}, "mem-ada"},
		{"mem-ada", events.RoomMessagePayload{MessageID: "m1", ActorID: "mem-ada", Via: domain.ViaAssistant, Resolution: "done"}, "mem-ada"},
		{"mem-bob", events.RoomMessagePayload{MessageID: "m1", ActorID: "mem-ada", Via: domain.ViaAssistant, Resolution: "deleted"}, "mem-bob"},
		{"mem-ada", events.TimelinePayload{Kind: events.TimelineSteer, Message: "rebase", Via: domain.ViaAssistant}, "mem-ada's Assistant"},
		{"mem-ada", events.TimelinePayload{Kind: events.TimelineSteer, Message: "rebase"}, "mem-ada"},
	} {
		raw, err := json.Marshal(tc.payload)
		if err != nil {
			t.Fatalf("marshal payload: %v", err)
		}
		ev := protocol.Event{Type: string(tc.payload.EventType()), ActorID: tc.actor, Payload: raw}
		if got := timelineActor(ev, func(id string) string { return id }); got != tc.want {
			t.Errorf("%+v by %s: actor = %q, want %q", tc.payload, tc.actor, got, tc.want)
		}
	}
}

func TestTimelineTakesTheRunAsAnArgument(t *testing.T) {
	testhome.Isolate(t)
	for _, args := range [][]string{{"timeline", "run-1", "run-2"}, {"timeline", "run-1", "--run", "run-2"}} {
		if err := dispatch(args); err == nil || !strings.Contains(err.Error(), "name the session once") {
			t.Errorf("cloudfield %s = %v, want the session named once", strings.Join(args, " "), err)
		}
	}
	if err := dispatch([]string{"timeline", "run-1", "--jsonl"}); !errors.Is(err, cli.ErrNotLinked) {
		t.Errorf("cloudfield timeline run-1 --jsonl = %v, want it to reach the server", err)
	}
}
