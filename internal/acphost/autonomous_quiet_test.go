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
	rec.waitStates(t, "working:prompt", "idle:end_turn", "working:autonomous")
	launch(m)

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
// queued behind it is delivered without cancelling anything, also while
// the subagent's own tool call is open and reports without its parent link.
// The session still says its subagent works.
func TestBackgroundSubagentOutputDoesNotHoldAnAutonomousTurnOpen(t *testing.T) {
	shortenWaits(t, 100*time.Millisecond, 15*time.Minute)
	s, m := streamingSubagent(t, func(m *mockAgent) {
		m.launchTool("toolu_1", "agent-1")
		m.update(subagentUpdate("tool_call", map[string]any{"toolCallId": "sub-1", "title": "Bash", "kind": "execute", "status": "in_progress"}))
	})
	stop, stopped := make(chan struct{}), make(chan struct{})
	defer func() {
		close(stop)
		<-stopped
	}()
	go func() {
		defer close(stopped)
		for {
			select {
			case <-stop:
				return
			case <-time.After(autonomousQuiet / 4):
				// Claude's adapter omits the parent link on later updates of a call.
				m.update(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "sub-1", "status": "in_progress"})
			}
		}
	}()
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
	if !s.State().SubagentWorking {
		t.Fatal("the session does not say its subagent works")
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
// past the time a silent open tool call is given. This guards the change
// and passes without it.
func TestAwaitedSubagentOutputHoldsTheAutonomousTurnOpen(t *testing.T) {
	shortenWaits(t, 100*time.Millisecond, 300*time.Millisecond)
	s, _ := streamingSubagent(t, func(m *mockAgent) { m.openTool("toolu_1") })
	time.Sleep(3 * autonomousStale)
	if !s.State().TurnInFlight {
		t.Fatal("the autonomous turn ended while the subagent its main agent waits on was streaming")
	}
}

func subagentUpdate(kind string, fields map[string]any) map[string]any {
	u := map[string]any{"sessionUpdate": kind, "_meta": map[string]any{"claudeCode": map[string]any{"parentToolUseId": "toolu_1"}}}
	for k, v := range fields {
		u[k] = v
	}
	return u
}

// A subagent that sends nothing while its own tool call runs still works: a
// save would freeze the command.
func TestASubagentsOpenToolCallCountsAsWorkingWhileItIsSilent(t *testing.T) {
	shortenWaits(t, 100*time.Millisecond, 15*time.Minute)
	m := newMockAgent(t, loadFixture(t, "claude"))
	m.onPrompt = func(*mockAgent, promptCall) (any, *acp.RequestError) {
		return map[string]any{"stopReason": "end_turn"}, nil
	}
	s, rec := startMock(t, m, Config{ClaudeCode: true})
	if _, err := s.Prompt(context.Background(), textPrompt("go"), false, nil); err != nil {
		t.Fatal(err)
	}
	rec.waitStates(t, "working:prompt", "idle:end_turn")
	m.update(subagentUpdate("tool_call", map[string]any{"toolCallId": "sub-1", "title": "Bash", "kind": "execute", "status": "in_progress"}))
	waitFor(t, "the subagent's call", func() bool { return s.State().SubagentWorking })
	time.Sleep(3 * autonomousQuiet)
	if st := s.State(); st.TurnInFlight || !st.SubagentWorking {
		t.Fatalf("state %s into a subagent's silent tool call: turn in flight %t, subagent working %t, want no turn and the subagent working",
			3*autonomousQuiet, st.TurnInFlight, st.SubagentWorking)
	}
	m.update(subagentUpdate("tool_call_update", map[string]any{"toolCallId": "sub-1", "status": "completed"}))
	waitFor(t, "the subagent quiet", func() bool { return !s.State().SubagentWorking })
}

// An autonomous turn adopted while open does not know the tool calls its
// agent waits on, so a subagent's output keeps it open as before.
func TestAnAdoptedAutonomousTurnIsHeldByAnySubagentOutput(t *testing.T) {
	shortenWaits(t, 100*time.Millisecond, 15*time.Minute)
	path := t.TempDir() + "/run.items.jsonl"
	log, err := OpenLog(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := log.Append(&Item{Kind: KindTurnStart, Turn: 1, Autonomous: true}); err != nil {
		t.Fatal(err)
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	m := newMockAgent(t, loadFixture(t, "claude"))
	s, _ := startMock(t, m, Config{ClaudeCode: true, LogPath: path, Adopt: &Adoption{
		Initialize: m.fix.Initialize, Session: m.fix.SessionNew, SessionID: m.sessionID(),
	}})
	for range 12 {
		m.update(subagentUpdate("agent_message_chunk", map[string]any{"messageId": "sub", "content": map[string]any{"type": "text", "text": "."}}))
		time.Sleep(autonomousQuiet / 4)
	}
	if !s.State().TurnInFlight {
		t.Fatal("the adopted autonomous turn ended while a subagent it may wait on was streaming")
	}
}
