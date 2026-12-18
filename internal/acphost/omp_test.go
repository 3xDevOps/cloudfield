package acphost

import (
	"encoding/json"
	"strings"
	"testing"

	acp "github.com/coder/acp-go-sdk"
)

// Reduced from omp 19.8.2 against a scripted model: tool_execution_end
// returns a pending snapshot between two live updates of the same batch.
func TestOMPTaskBatch(t *testing.T) {
	m := newMockAgent(t, fixture{Initialize: json.RawMessage(`{"protocolVersion":1,"agentInfo":{"name":"omp"}}`), SessionNew: json.RawMessage(`{"sessionId":"main"}`)})
	m.onPrompt = func(m *mockAgent, _ promptCall) (any, *acp.RequestError) {
		m.update(json.RawMessage(`{"sessionUpdate":"tool_call","toolCallId":"batch","kind":"other","name":"task","title":"task","status":"pending","rawInput":{"tasks":[{"name":"SumProbe"},{"name":"SortProbe"},{"name":"HashProbe"}]}}`))
		frame := func(status, state, rows string) {
			m.update(json.RawMessage(`{"sessionUpdate":"tool_call_update","toolCallId":"batch","status":"` + status + `","rawOutput":{"details":{"async":{"type":"task","state":"` + state + `"},"results":[],"progress":[` + rows + `]}}}`))
		}
		const running = `{"id":"SumProbe","agent":"sonic","assignment":"Add the numbers","status":"running"},{"id":"SortProbe","agent":"task","task":"Sort","status":"running"},{"id":"HashProbe","agent":"task","task":"Hash","status":"running"}`
		frame("in_progress", "running", running)
		frame("completed", "running", strings.ReplaceAll(running, "running", "pending"))
		const sum = `{"id":"SumProbe","status":"completed","recentTools":[{"tool":"read","args":"numbers","endMs":10}],"recentOutput":["5050","Sum:"]}`
		frame("in_progress", "running", sum+`,{"id":"HashProbe","status":"running"},{"id":"SortProbe","status":"failed"}`)
		frame("failed", "failed", sum+`,{"id":"SortProbe","status":"failed"},{"id":"HashProbe","status":"completed","recentOutput":["abc"]}`)
		return map[string]any{"stopReason": "end_turn"}, nil
	}
	s, rec := startMock(t, m, Config{})
	if _, err := s.Prompt(t.Context(), textPrompt("delegate"), false, nil); err != nil {
		t.Fatal(err)
	}
	rec.waitIdle(t)
	replay, _, cancel, err := s.Subscribe(0)
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()
	var states []string
	var reads int
	last := map[string]*ToolCall{}
	for _, it := range replay.Items {
		c := it.ToolCall
		if c == nil {
			continue
		}
		switch {
		case c.Subagent != nil:
			name := c.Subagent.Description
			if prev := last[name]; prev != nil && prev.ID != c.ID {
				t.Fatalf("%s changed launch ID", name)
			}
			states = append(states, name+":"+c.Status)
			last[name] = c
		case c.ID != "batch":
			if sum := last["SumProbe"]; sum == nil || c.ParentID != sum.ID || c.Title != "read numbers" {
				t.Fatalf("misplaced tool: %+v", c)
			}
			reads++
		}
	}
	if got := strings.Join(states, " "); got != "SumProbe:in_progress SortProbe:in_progress HashProbe:in_progress SumProbe:completed SortProbe:failed HashProbe:completed" {
		t.Fatalf("child transitions: %s", got)
	}
	sum := last["SumProbe"]
	if reads != 1 || sum.Subagent.Type != "sonic" || string(sum.RawInput) != `{"prompt":"Add the numbers"}` || len(sum.Content) != 1 || sum.Content[0].Text != "Sum:\n5050" {
		t.Fatalf("sum inspector: %+v, %d reads", sum, reads)
	}
}

func TestOMPSingleTaskResult(t *testing.T) {
	var its []Item
	p := newProjector(func(it Item) { its = append(its, it) }, func() {}, func(string, string) {})
	p.omp = true
	p.update("", json.RawMessage(`{"sessionUpdate":"tool_call","toolCallId":"one","name":"task","title":"task","rawInput":{"agent":"scout","task":"Map the code"}}`))
	p.update("", json.RawMessage(`{"sessionUpdate":"tool_call_update","toolCallId":"one","status":"completed","rawOutput":{"details":{"projectAgentsDir":null,"results":[{"id":"Map","agent":"scout","task":"Map the code","exitCode":1,"error":"No source"}]}}}`))
	calls := lastCalls(its)
	if len(calls) != 2 || calls["one"].Subagent != nil {
		t.Fatalf("the wrapper must not count as another launch: %+v", calls)
	}
	for _, c := range calls {
		if c.ID != "one" && (c.Subagent == nil || c.Subagent.Description != "Map" || c.Status != "failed" || len(c.Content) != 1 || c.Content[0].Text != "No source") {
			t.Fatalf("blocking task: %+v", c)
		}
	}
}
