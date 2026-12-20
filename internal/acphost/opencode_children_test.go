package acphost

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"
)

// The frames below have the shapes opencode acp 2.4.5 sends
// (packages/cli/src/acp/child.ts and translate.ts at v2.4.5).
const openCodeChild = "ses_child"

func openCodeAgent(t *testing.T, version string) *mockAgent {
	fix := loadFixture(t, "codex")
	fix.Initialize = json.RawMessage(`{"protocolVersion":1,"agentInfo":{"name":"OpenCode","version":"` + version + `"},"agentCapabilities":{"loadSession":true}}`)
	return newMockAgent(t, fix)
}

func (m *mockAgent) childNotify(event map[string]any) {
	params := map[string]any{"rootSessionId": m.sessionID(), "childSessionId": openCodeChild, "parentSessionId": m.sessionID(), "depth": 1, "title": "Run sleep"}
	for k, v := range event {
		params[k] = v
	}
	if err := m.conn.SendNotification(context.Background(), childUpdateMethod, params); err != nil {
		m.t.Error(err)
	}
}

func (m *mockAgent) childStatus(status string) {
	m.childNotify(map[string]any{"type": "status", "status": status})
}

// childTool is a child's tool call update as OpenCode projects it onto the
// parent session.
func childTool(kind, status string) map[string]any {
	return map[string]any{"sessionUpdate": kind, "toolCallId": openCodeChild + ":call_bash", "title": "Run sleep: bash", "kind": "execute", "status": status,
		"_meta": map[string]any{"opencode/child-session": map[string]any{"id": openCodeChild, "parentID": "ses_root", "depth": 1, "title": "Run sleep"}}}
}

// startSubagent sends what OpenCode 2 sends while a prompt starts a
// subagent; streamed says how the child's update goes out.
func (m *mockAgent) startSubagent(streamed func(update map[string]any)) {
	m.update(map[string]any{"sessionUpdate": "tool_call", "toolCallId": "call_sub", "title": "subagent", "kind": "think", "status": "pending", "rawInput": map[string]any{}})
	m.update(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "call_sub", "status": "in_progress",
		"rawInput": map[string]any{"agent": "general", "description": "Run sleep", "prompt": "run sleep 8"}})
	m.childStatus("created")
	m.childStatus("running")
	streamed(childTool("tool_call", "in_progress"))
	m.update(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "call_sub", "status": "completed",
		"rawOutput": map[string]any{"metadata": map[string]any{"sessionID": openCodeChild, "status": "running"}}})
}

func (m *mockAgent) childStreamed(update map[string]any) {
	m.childNotify(map[string]any{"type": "update", "update": update})
}

func startOpenCodeSubagent(t *testing.T, logPath string) (*Session, *mockAgent, *recorder) {
	t.Helper()
	m := openCodeAgent(t, "2.4.5")
	m.onPrompt = func(m *mockAgent, _ promptCall) (any, *acp.RequestError) {
		m.startSubagent(m.childStreamed)
		return map[string]any{"stopReason": "end_turn"}, nil
	}
	s, rec := startMock(t, m, Config{ChildUpdates: true, LogPath: logPath})
	if _, err := s.Prompt(context.Background(), textPrompt("start a subagent"), false, nil); err != nil {
		t.Fatal(err)
	}
	rec.waitStates(t, "working:prompt", "working:background")
	return s, m, rec
}

// OpenCode 2 runs every subagent in the background: the run stays working
// on it after the prompt answered, the child's own work then is not the
// main agent's, and the turn OpenCode starts on the child's result is an
// autonomous turn that ends once the agent is quiet.
func TestAnOpenCodeSubagentHoldsTheRunAndItsResultTurnIsTracked(t *testing.T) {
	shortenWaits(t, testQuiet, 15*time.Minute)
	s, m, rec := startOpenCodeSubagent(t, "")
	if st := rec.reports()[1]; st.Tasks != 1 || st.Agents != 1 {
		t.Fatalf("background state %+v, want one held subagent", st)
	}
	m.childStreamed(childTool("tool_call_update", "completed"))
	rec.noMoreStates(t, "working:prompt", "working:background")
	m.childStatus("completed")
	m.chunk("The subagent finished.")
	want := []string{"working:prompt", "working:background", "working:background", "working:autonomous", "idle:end_turn"}
	if got := rec.waitFinished(t); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("states %v, want %v", got, want)
	}
	its := items(t, s)
	if starts := ofKind(its, KindTurnStart); len(starts) != 2 || !starts[1].Autonomous {
		t.Fatalf("turn starts %+v, want the prompt's and an autonomous one", starts)
	}
	for _, it := range ofKind(its, KindToolCall) {
		if it.ToolCall.ID == openCodeChild+":call_bash" && it.ToolCall.Status == "completed" {
			t.Fatalf("the child's update after the prompt answered was logged as the main agent's: %+v", it.ToolCall)
		}
	}
	m.mu.Lock()
	init := string(m.received[acp.AgentMethodInitialize])
	m.mu.Unlock()
	if !strings.Contains(init, `"opencode/child-session-updates":true`) {
		t.Fatalf("initialize did not ask for child session updates: %s", init)
	}
}

// OpenCode sends nothing when the turn it started on a child's result ends,
// and a new prompt interrupts that turn: a message sent during it starts a
// turn at once instead of waiting out the quiet, and a child still running
// holds the run past it.
func TestAPromptDuringOpenCodesResultTurnStartsAtOnce(t *testing.T) {
	m := openCodeAgent(t, "2.4.5")
	m.onPrompt = func(m *mockAgent, _ promptCall) (any, *acp.RequestError) {
		if m.prompts() == 1 {
			m.startSubagent(m.childStreamed)
			m.childNotify(map[string]any{"type": "status", "status": "running", "childSessionId": "ses_other", "title": "Other"})
		}
		return map[string]any{"stopReason": "end_turn"}, nil
	}
	s, rec := startMock(t, m, Config{ChildUpdates: true})
	if _, err := s.Prompt(context.Background(), textPrompt("start two subagents"), false, nil); err != nil {
		t.Fatal(err)
	}
	last := func() TurnState {
		r := rec.reports()
		if len(r) == 0 {
			return TurnState{}
		}
		return r[len(r)-1]
	}
	waitFor(t, "two held subagents", func() bool { return last().Reason == "background" && last().Tasks == 2 })
	m.childStatus("completed")
	m.chunk("One subagent finished.")
	waitFor(t, "the result turn", func() bool { return last().Autonomous })
	r, err := s.Prompt(context.Background(), textPrompt("and now?"), false, nil)
	if err != nil || r.Outcome != OutcomeSent {
		t.Fatalf("the message sent during the result turn = %+v, %v, want it sent", r, err)
	}
	waitFor(t, "the prompt's end", func() bool {
		return m.prompts() == 2 && !s.State().TurnInFlight && last().Reason == "background" && !last().Autonomous
	})
	if st := last(); !st.Working || st.Tasks != 1 {
		t.Fatalf("state after the prompt %+v, want the other subagent held", st)
	}
	starts := ofKind(items(t, s), KindTurnStart)
	if len(starts) != 3 || !starts[1].Autonomous || starts[2].Autonomous {
		t.Fatalf("turn starts %+v, want the prompt's, the result turn and the new prompt's", starts)
	}
}

// Asking for child updates moves a child's updates under the open prompt
// from session/update to the child update notification; the timeline shows
// them as it did.
func TestOpenCodeChildUpdatesShowAsTheyDidUnderTheOpenPrompt(t *testing.T) {
	calls := func(cfg Config, streamed func(m *mockAgent) func(map[string]any)) []string {
		m := openCodeAgent(t, "2.4.5")
		m.onPrompt = func(m *mockAgent, _ promptCall) (any, *acp.RequestError) {
			m.startSubagent(streamed(m))
			return map[string]any{"stopReason": "end_turn"}, nil
		}
		s, rec := startMock(t, m, cfg)
		if _, err := s.Prompt(context.Background(), textPrompt("start a subagent"), false, nil); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "the prompt's end", func() bool { return len(rec.snapshot()) >= 2 })
		var out []string
		for _, it := range ofKind(items(t, s), KindToolCall) {
			b, _ := json.Marshal(it.ToolCall)
			out = append(out, string(b))
		}
		return out
	}
	before := calls(Config{}, func(m *mockAgent) func(map[string]any) { return func(u map[string]any) { m.update(u) } })
	now := calls(Config{ChildUpdates: true}, func(m *mockAgent) func(map[string]any) { return m.childStreamed })
	if strings.Join(now, "\n") != strings.Join(before, "\n") || !strings.Contains(strings.Join(now, ""), openCodeChild+":call_bash") {
		t.Fatalf("tool calls with child updates:\n%s\nwant as through session/update:\n%s", strings.Join(now, "\n"), strings.Join(before, "\n"))
	}
}

// A child whose end never arrives holds the run only while the agent shows
// progress: its frames move LastProgress, which the scheduler's held stall
// limit reads, and nothing else does. Stop ends the wait, and a closed
// connection ends it as interrupted.
func TestAnOpenCodeChildThatNeverEndsIsBounded(t *testing.T) {
	shortenWaits(t, testQuiet, 15*time.Minute)
	t.Run("stall and stop", func(t *testing.T) {
		s, m, rec := startOpenCodeSubagent(t, "")
		quietSince := s.State().LastProgress
		time.Sleep(3 * autonomousQuiet)
		if st := s.State(); !st.Background || !st.LastProgress.Equal(quietSince) {
			t.Fatalf("state %+v after a silent child, want held with progress still at %s", st, quietSince)
		}
		m.childStreamed(childTool("tool_call_update", "in_progress"))
		waitFor(t, "the child's progress", func() bool { return s.State().LastProgress.After(quietSince) })
		if err := s.Cancel(context.Background()); err != nil {
			t.Fatal(err)
		}
		rec.waitStates(t, "working:prompt", "working:background", "idle:cancelled")
		if bg := lastBackground(t, s); len(bg.Tasks) != 1 || bg.Tasks[0].Holds {
			t.Fatalf("background item %+v, want the child listed without holding", bg)
		}
	})
	t.Run("connection closed", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "run.items.jsonl")
		s, m, rec := startOpenCodeSubagent(t, path)
		_ = m.stdout.Close()
		rec.waitStates(t, "working:prompt", "working:background", "idle:interrupted")
		<-s.Done()
		log, err := OpenLog(path)
		if err != nil {
			t.Fatal(err)
		}
		interrupted := Interrupted(log)
		_ = log.Close()
		if !interrupted {
			t.Fatal("the log does not read as interrupted")
		}
	})
}

// OpenCode 1 sends no child updates: output it sends with no prompt open
// changes no state, as before.
func TestOpenCode1OutputAfterItsPromptChangesNoState(t *testing.T) {
	m := openCodeAgent(t, "1.19.6")
	m.onPrompt = func(m *mockAgent, _ promptCall) (any, *acp.RequestError) {
		time.AfterFunc(100*time.Millisecond, func() { m.chunk("late words") })
		return map[string]any{"stopReason": "end_turn"}, nil
	}
	s, rec := startMock(t, m, Config{ChildUpdates: true})
	if _, err := s.Prompt(context.Background(), textPrompt("go"), false, nil); err != nil {
		t.Fatal(err)
	}
	rec.waitStates(t, "working:prompt", "idle:end_turn")
	waitFor(t, "the late text", func() bool { return strings.Contains(messageText(items(t, s), "assistant"), "late words") })
	rec.noMoreStates(t, "working:prompt", "idle:end_turn")
	if starts := ofKind(items(t, s), KindTurnStart); len(starts) != 1 {
		t.Fatalf("turn starts %+v, want only the prompt's", starts)
	}
}
