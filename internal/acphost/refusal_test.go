package acphost

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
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
			{"the message alone", "codex", false, []string{refusal.text + "\n\n"}, "refusal"},
			{"the line continues", "codex", false, []string{refusal.text + " More on the same line."}, "end_turn"},
			{"another line follows", "codex", false, []string{refusal.text + "\nHere is the answer."}, "end_turn"},
			{"another message follows", "codex", false, []string{refusal.text, "Here is the answer."}, "end_turn"},
			{"quoted in a reply", "codex", false, []string{"Codex replied: " + refusal.text}, "end_turn"},
			{"a healthy reply that opens with one sentence", "codex", false, []string{"This content was flagged for possible cybersecurity risk. That is the banner our test should expect."}, "end_turn"},
			{"a healthy reply that opens with two sentences", "codex", false, []string{"This content was flagged for possible cybersecurity risk. If this seems wrong, try rephrasing your request. That is the banner our test should expect."}, "end_turn"},
			{"an ASCII apostrophe", "codex", false, []string{strings.ReplaceAll(acpmock.CodexRefusal, "’", "'")}, "end_turn"},
			{"after a tool call", "codex", true, []string{refusal.text}, "end_turn"},
			{"another agent", "claude", false, []string{refusal.text}, "end_turn"},
		} {
			t.Run(refusal.text+"/"+tc.name, func(t *testing.T) {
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

func TestMockCodexRefusalIsAKnownPolicyRefusal(t *testing.T) {
	t.Parallel()
	if !slices.ContainsFunc(policyRefusals, func(refusal providerRefusal) bool {
		return refusal.text+"\n\n" == acpmock.CodexRefusal
	}) {
		t.Fatalf("acpmock.CodexRefusal %q is no row of policyRefusals", acpmock.CodexRefusal)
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

// A stored message item can lack its message.
func TestAdoptedCodexTurnWithAnEmptyMessageItemEndsAsRefusal(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "run.items.jsonl")
	log, err := OpenLog(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range []Item{
		{Kind: KindTurnStart, Turn: 1},
		{Kind: KindMessage, Turn: 1},
		{Kind: KindMessage, Turn: 1, Message: &Message{Role: "assistant", MessageID: "a", Text: acpmock.CodexRefusal, Complete: true}},
	} {
		if err = log.Append(&it); err != nil {
			t.Fatal(err)
		}
	}
	if err = log.Close(); err != nil {
		t.Fatal(err)
	}
	m := newMockAgent(t, loadFixture(t, "codex"))
	m.onAdopt = func(*mockAgent) (any, *acp.RequestError) { return map[string]any{"stopReason": "end_turn"}, nil }
	_, rec := startMock(t, m, Config{LogPath: path, Adopt: &Adoption{
		Initialize: m.fix.Initialize, Session: m.fix.SessionNew, SessionID: m.sessionID(), PromptTurn: 1,
	}})
	if reason := rec.waitIdle(t); reason != "refusal" {
		t.Fatalf("adopted turn ended %q, want refusal", reason)
	}
}

// A steer the agent answers after its turn was refused and the next one
// started was sent in the refused turn.
func TestALateSteerBelongsToTheTurnItJoined(t *testing.T) {
	t.Parallel()
	m := newMockAgent(t, loadFixture(t, "claude"))
	refuse, steering, answer, finish := make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})
	m.onPrompt = func(m *mockAgent, call promptCall) (any, *acp.RequestError) {
		if strings.Contains(string(call.params.Prompt), "queued") {
			<-finish
			return map[string]any{"stopReason": "end_turn"}, nil
		}
		m.update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "working"}})
		<-refuse
		return map[string]any{"stopReason": "refusal"}, nil
	}
	m.onSteer = func(*mockAgent, json.RawMessage) (any, *acp.RequestError) {
		close(steering)
		<-answer
		return map[string]any{"outcome": OutcomeInjected}, nil
	}
	s, rec := startMock(t, m, Config{})
	if _, err := s.Prompt(context.Background(), textPrompt("first"), false, nil); err != nil {
		t.Fatal(err)
	}
	if r, err := s.Prompt(context.Background(), textPrompt("queued"), false, nil); err != nil || r.Outcome != OutcomeQueued {
		t.Fatalf("queued: %+v %v", r, err)
	}
	steered := make(chan error, 1)
	go func() {
		_, err := s.Prompt(WithTag(context.Background(), "msg-steered"), textPrompt("steered"), true, nil)
		steered <- err
	}()
	<-steering
	close(refuse)
	for s.State().Turn != 2 {
		time.Sleep(time.Millisecond)
	}
	close(answer)
	if err := <-steered; err != nil {
		t.Fatal(err)
	}
	close(finish)
	rec.waitIdle(t)
	prompts, err := SentPrompts(s.Log())
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, p := range prompts {
		got[p.Text] = p.Refused
	}
	if want := map[string]bool{"first": true, "queued": false, "steered": true}; !maps.Equal(got, want) {
		t.Fatalf("refused prompts %v, want %v", got, want)
	}
}
