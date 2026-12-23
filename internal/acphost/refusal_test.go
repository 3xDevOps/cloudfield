package acphost

import (
	"context"
	"fmt"
	"strings"
	"testing"

	acp "github.com/coder/acp-go-sdk"

	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
)

// Every row of policyRefusals runs through every case.
func TestCodexPolicyRefusalEndsTheTurnAsRefusal(t *testing.T) {
	t.Parallel()
	for _, refusal := range policyRefusals {
		for _, tc := range []struct {
			name, fixture string
			tool          bool
			messages      []string
			stop          string
		}{
			{"the line alone", "codex", false, []string{refusal.line + "\n\n"}, "refusal"},
			{"the line continues", "codex", false, []string{refusal.line + " More on the same line.\n\n"}, "refusal"},
			{"another line follows", "codex", false, []string{refusal.line + "\nHere is the answer."}, "end_turn"},
			{"another message follows", "codex", false, []string{refusal.line, "Here is the answer."}, "end_turn"},
			{"quoted in a reply", "codex", false, []string{"Codex replied: " + refusal.line}, "end_turn"},
			{"after a tool call", "codex", true, []string{refusal.line}, "end_turn"},
			{"another agent", "claude", false, []string{refusal.line}, "end_turn"},
		} {
			t.Run(refusal.line+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				m := newMockAgent(t, loadFixture(t, tc.fixture))
				m.onPrompt = func(m *mockAgent, _ promptCall) (any, *acp.RequestError) {
					if tc.tool {
						m.update(map[string]any{"sessionUpdate": "tool_call", "toolCallId": "call-1", "title": "ls", "kind": "execute", "status": "completed"})
					}
					for i, text := range tc.messages {
						m.update(map[string]any{"sessionUpdate": "agent_message_chunk", "messageId": fmt.Sprintf("msg-%d", i), "content": map[string]any{"type": "text", "text": text}})
					}
					return map[string]any{"stopReason": "end_turn"}, nil
				}
				s, rec := startMock(t, m, Config{})
				if _, err := s.Prompt(context.Background(), textPrompt("go"), false, nil); err != nil {
					t.Fatal(err)
				}
				if reason := rec.waitIdle(t); reason != tc.stop {
					t.Errorf("turn state %q, want %q", reason, tc.stop)
				}
				its := items(t, s)
				if ends := ofKind(its, KindTurnEnd); len(ends) != 1 || ends[0].StopReason != tc.stop {
					t.Errorf("turn ends %+v, want one with %q", ends, tc.stop)
				}
				if got, want := messageText(its, "assistant"), strings.Join(tc.messages, ""); got != want {
					t.Errorf("agent text %q, want %q", got, want)
				}
			})
		}
	}
}

// The turn a queued prompt starts is judged by its own text, and the refused
// turn before it, which never goes idle, still records the refusal.
func TestCodexPolicyRefusalBeforeAQueuedPrompt(t *testing.T) {
	t.Parallel()
	m := newMockAgent(t, loadFixture(t, "codex"))
	release := make(chan struct{})
	replies := make(chan string, 2)
	replies <- acpmock.CodexRefusal
	replies <- "ok"
	m.onPrompt = func(m *mockAgent, _ promptCall) (any, *acp.RequestError) {
		<-release
		m.update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": <-replies}})
		return map[string]any{"stopReason": "end_turn"}, nil
	}
	s, rec := startMock(t, m, Config{})
	for i, want := range []string{OutcomeSent, OutcomeQueued} {
		if r, err := s.Prompt(context.Background(), textPrompt("go"), false, nil); err != nil || r.Outcome != want {
			t.Fatalf("prompt %d: %+v %v, want %q", i, r, err, want)
		}
	}
	close(release)
	rec.waitIdle(t)
	ends := ofKind(items(t, s), KindTurnEnd)
	if len(ends) != 2 || ends[0].StopReason != "refusal" || ends[1].StopReason != "end_turn" {
		t.Fatalf("turn ends %+v, want refusal, then end_turn", ends)
	}
}
