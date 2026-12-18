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

func TestOMPActiveToolAndFollowUp(t *testing.T) {
	var its []Item
	p := newProjector(func(it Item) { its = append(its, it) }, func() {}, func(string, string) {})
	p.omp = true
	frame := func(status, rows string) {
		p.update("", json.RawMessage(`{"sessionUpdate":"tool_call_update","toolCallId":"batch","status":"`+status+`","rawOutput":{"details":{"async":{"type":"task"},"progress":[`+rows+`]}}}`))
	}
	const active = `{"id":"A","status":"running","currentTool":"bash","currentToolArgs":"make","currentToolStartMs":1},{"id":"B","status":"pending"}`
	frame("in_progress", active)
	frame("in_progress", active)
	calls := lastCalls(its)
	if len(calls) != 3 || its[0].ToolCall.Title != "A" || its[1].ToolCall.Title != "bash make" || its[1].ToolCall.Status != "in_progress" {
		t.Fatalf("expected only the active child and its running command besides the batch: %+v", calls)
	}
	tool := its[1].ToolCall
	const done = `{"id":"B","status":"completed","recentTools":[{"tool":"read","args":"README","endMs":3}]}`
	frame("completed", `{"id":"A","status":"failed","recentTools":[{"tool":"bash","args":"make","isError":true,"endMs":2}]},`+done)
	p.endTurn()
	if got := lastCalls(its)[tool.ID]; got.Status != "failed" || got.ParentID != tool.ParentID || tool.Status != "in_progress" {
		t.Fatalf("command did not settle under its original agent: %+v -> %+v", tool, got)
	}
	its = nil
	frame("in_progress", `{"id":"A","status":"running"},`+done)
	frame("completed", `{"id":"A","status":"completed","recentOutput":["checking"],"extractedToolData":{"yield":[{"status":"success","data":{"passed":true}}]}},`+done)
	calls = lastCalls(its)
	a := calls[tool.ParentID]
	if len(calls) != 2 || a == nil || a.Status != "completed" || len(a.Content) != 1 || !strings.Contains(a.Content[0].Text, `{"passed":true}`) {
		t.Fatalf("follow-up should only show A and its submitted result: %+v", calls)
	}
}

func TestOMPReviewerReport(t *testing.T) {
	var row map[string]any
	if err := json.Unmarshal([]byte(`{"extractedToolData":{"yield":[
		{"status":"success","type":["findings"],"data":{"title":"Missing lock"}},
		{"status":"success","type":["findings"],"data":{"title":"Leaked handle"}},
		{"status":"success","type":["confidence"],"data":0.85},
		{"status":"success","type":"result"}
	]}}`), &row); err != nil {
		t.Fatal(err)
	}
	got := ompOutput(row)
	if !strings.Contains(got, `"findings":[{"title":"Missing lock"},{"title":"Leaked handle"}]`) || !strings.Contains(got, `"confidence":0.85`) {
		t.Fatalf("incomplete review: %s", got)
	}
}

func TestOMPAdoptedFollowUp(t *testing.T) {
	path := t.TempDir() + "/session.jsonl"
	log, err := OpenLog(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"A", "B"} {
		call := &ToolCall{ID: ompLaunchID("batch", "", name), Subagent: &Subagent{Description: name}, Status: "completed"}
		if err := log.Append(&Item{Kind: KindToolCall, Turn: 1, ToolCall: call}); err != nil {
			t.Fatal(err)
		}
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	m := newMockAgent(t, fixture{Initialize: json.RawMessage(`{"protocolVersion":1,"agentInfo":{"name":"omp"}}`), SessionNew: json.RawMessage(`{"sessionId":"main"}`)})
	s, _ := startMock(t, m, Config{LogPath: path, Adopt: &Adoption{Initialize: m.fix.Initialize, Session: m.fix.SessionNew, SessionID: "main"}})
	s.update("", json.RawMessage(`{"sessionUpdate":"tool_call_update","toolCallId":"batch","status":"in_progress","rawOutput":{"details":{"async":{"type":"task"},"progress":[{"id":"A","status":"running"},{"id":"B","status":"completed"}]}}}`))
	var launches []string
	for _, it := range items(t, s) {
		if c := it.ToolCall; c != nil && c.Subagent != nil {
			launches = append(launches, c.Subagent.Description)
		}
	}
	if got := strings.Join(launches, " "); got != "A B A" {
		t.Fatalf("agents before and after adoption: %s", got)
	}
}

func TestOMPNestedTask(t *testing.T) {
	var its []Item
	p := newProjector(func(it Item) { its = append(its, it) }, func() {}, func(string, string) {})
	p.omp = true
	p.update("", json.RawMessage(`{"sessionUpdate":"tool_call_update","toolCallId":"outer","status":"in_progress","rawOutput":{"details":{"projectAgentsDir":null,"progress":[{"id":"A","status":"running","inflightTaskDetails":{"progress":[{"id":"A.B","status":"running","assignment":"Check tests"}]}}]}}}`))
	p.update("", json.RawMessage(`{"sessionUpdate":"tool_call_update","toolCallId":"outer","status":"completed","rawOutput":{"details":{"projectAgentsDir":null,"progress":[{"id":"A","status":"completed","extractedToolData":{"task":[{"results":[{"id":"A.B","exitCode":1,"error":"test failure"}]}]}}]}}}`))
	calls := lastCalls(its)
	if len(calls) != 3 || its[1].ToolCall.Status != "in_progress" {
		t.Fatalf("nested launches: %+v", calls)
	}
	child := calls[its[1].ToolCall.ID]
	if child.ParentID != its[0].ToolCall.ID || child.Status != "failed" || len(child.Content) != 1 || child.Content[0].Text != "test failure" {
		t.Fatalf("nested failure: %+v", child)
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
