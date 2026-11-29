package acphost

import (
	"context"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"
)

// streamingSubagent is a session whose main agent said something after its
// turn ended, which opens an autonomous turn that no result ends, and whose
// subagent launched by toolu_1 then streams until the test ends.
func streamingSubagent(t *testing.T, launch func(*mockAgent)) (*Session, *mockAgent) {
	t.Helper()
	m := newMockAgent(t, loadFixture(t, "claude"))
	m.onPrompt = func(*mockAgent, promptCall) (any, *acp.RequestError) {
		return map[string]any{"stopReason": "end_turn"}, nil
	}
	s, rec := startMock(t, m, Config{ClaudeCode: true})
	if _, err := s.Prompt(context.Background(), textPrompt("go"), false, nil); err != nil {
		t.Fatal(err)
	}
	rec.waitStates(t, "working:prompt", "idle:end_turn")
	m.chunk("one more thing")
	launch(m)
	rec.waitStates(t, "working:prompt", "idle:end_turn", "working:autonomous")

	stop, stopped := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() {
		close(stop)
		<-stopped
	})
	go func() {
		defer close(stopped)
		for {
			select {
			case <-stop:
				return
			case <-time.After(autonomousQuiet / 4):
				m.update(map[string]any{"sessionUpdate": "agent_message_chunk", "messageId": "sub", "content": map[string]any{"type": "text", "text": "."},
					"_meta": map[string]any{"claudeCode": map[string]any{"parentToolUseId": "toolu_1"}}})
			}
		}
	}()
	return s, m
}

// A background subagent's output is not the main agent working: the
// autonomous turn ends once the main agent has been quiet, and a message
// queued behind it is delivered without cancelling anything. The session
// still says its subagent streams.
func TestBackgroundSubagentOutputDoesNotHoldAnAutonomousTurnOpen(t *testing.T) {
	shortenWaits(t, 100*time.Millisecond, 15*time.Minute)
	s, m := streamingSubagent(t, func(*mockAgent) {})
	receipt, err := s.Prompt(context.Background(), textPrompt("are you there"), false, nil)
	if err != nil || receipt.Outcome != OutcomeQueued {
		t.Fatalf("the message sent during the autonomous turn = %+v, %v, want it queued", receipt, err)
	}
	deadline := time.Now().Add(20 * autonomousQuiet)
	for s.State().Queued > 0 || s.State().TurnInFlight {
		if time.Now().After(deadline) {
			t.Fatalf("after %s of subagent output the autonomous turn is still open with %d message queued behind it",
				20*autonomousQuiet, s.State().Queued)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if m.prompts() != 2 || m.called(acp.AgentMethodSessionCancel) {
		t.Fatalf("the agent got %d prompts and cancel = %t, want the queued message as its second prompt and no cancel", m.prompts(), m.called(acp.AgentMethodSessionCancel))
	}
	if !s.State().SubagentStreaming {
		t.Fatal("the session does not say its subagent streams")
	}
}

// The task of a background subagent still holds the session once the
// autonomous turn it streamed through is recorded as ended.
func TestAnEndedAutonomousTurnLeavesItsSubagentsTaskHeld(t *testing.T) {
	shortenWaits(t, 100*time.Millisecond, 15*time.Minute)
	s, _ := streamingSubagent(t, func(m *mockAgent) { m.liveTasks([2]string{"agent-1", "local_agent"}) })
	waitFor(t, "the autonomous turn's end", func() bool { return !s.State().TurnInFlight })
	if !s.State().Background {
		t.Fatal("the session is not held by its subagent's task after the autonomous turn ended")
	}
}

// A subagent the main agent waits on keeps the turn open while it streams,
// past the time a silent open tool call is given.
func TestAwaitedSubagentOutputHoldsTheAutonomousTurnOpen(t *testing.T) {
	shortenWaits(t, 100*time.Millisecond, 300*time.Millisecond)
	s, _ := streamingSubagent(t, func(m *mockAgent) { m.openTool("toolu_1") })
	time.Sleep(3 * autonomousStale)
	if !s.State().TurnInFlight {
		t.Fatal("the autonomous turn ended while the subagent its main agent waits on was streaming")
	}
}
