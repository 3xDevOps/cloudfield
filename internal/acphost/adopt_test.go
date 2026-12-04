package acphost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/3xDevOps/cloudfield/internal/acpkeeper"
)

// adoptLog is an item log whose turn 2 is open after turn 1 ended.
func adoptLog(t *testing.T, open ...Item) string {
	t.Helper()
	path := t.TempDir() + "/run.items.jsonl"
	log, err := OpenLog(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range append([]Item{{Kind: KindTurnStart, Turn: 1}, {Kind: KindTurnEnd, Turn: 1, StopReason: "end_turn"}, {Kind: KindTurnStart, Turn: 2}}, open...) {
		if err := log.Append(&it); err != nil {
			t.Fatal(err)
		}
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestAdoptionTakesOverTheOpenTurnsPrompt(t *testing.T) {
	m := newMockAgent(t, loadFixture(t, "claude"))
	s, _ := startMock(t, m, Config{LogPath: adoptLog(t), Adopt: &Adoption{
		Initialize: m.fix.Initialize, Session: m.fix.SessionNew, SessionID: m.sessionID(), PromptTurn: 2,
	}})
	waitFor(t, "the adopted prompt", func() bool { return m.called(acpkeeper.AdoptMethod) })
	if m.called(acp.AgentMethodInitialize) || m.called(acp.AgentMethodSessionPrompt) {
		t.Fatal("the adoption initialized the agent or prompted it again")
	}
	_ = s
}

func TestAdoptionInterruptsATurnWhosePromptNeverReachedTheAgent(t *testing.T) {
	m := newMockAgent(t, loadFixture(t, "claude"))
	// The keeper still holds turn 1's prompt, answered but not acked.
	s, _ := startMock(t, m, Config{LogPath: adoptLog(t), Adopt: &Adoption{
		Initialize: m.fix.Initialize, Session: m.fix.SessionNew, SessionID: m.sessionID(), PromptTurn: 1,
	}})
	its := items(t, s)
	if !slices.ContainsFunc(its, func(it Item) bool {
		return it.Kind == KindTurnEnd && it.Turn == 2 && it.StopReason == "interrupted"
	}) {
		t.Fatalf("turn 2 did not end interrupted: %+v", its)
	}
	if m.called(acpkeeper.AdoptMethod) {
		t.Fatal("turn 1's answer was adopted as turn 2's")
	}
}

// pendingLog is an item log whose open turn 1 left a permission request
// unanswered.
func pendingLog(t *testing.T) string {
	t.Helper()
	path := t.TempDir() + "/run.items.jsonl"
	log, err := OpenLog(path)
	if err != nil {
		t.Fatal(err)
	}
	req := &Request{ID: "req-1", Kind: RequestPermission, Title: "rm -rf build", ToolCallID: "t1", Status: RequestPending, RPCID: "1",
		Options: []Option{{ID: "allow", Name: "Allow", Kind: "allow_once"}, {ID: "reject", Name: "Reject", Kind: "reject_once"}}}
	for _, it := range []Item{{Kind: KindTurnStart, Turn: 1}, {Kind: KindRequest, Turn: 1, Request: req}} {
		if err := log.Append(&it); err != nil {
			t.Fatal(err)
		}
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestAnAnswerBeforeTheKeepersReplayReachesTheAgent(t *testing.T) {
	m := newMockAgent(t, loadFixture(t, "claude"))
	s, _ := startMock(t, m, Config{LogPath: pendingLog(t), Adopt: &Adoption{
		Initialize: m.fix.Initialize, Session: m.fix.SessionNew, SessionID: m.sessionID(), PromptTurn: 1, ReplayWait: time.Minute,
	}})
	if err := s.Answer("req-1", "allow", nil); !errors.Is(err, ErrUnknownRequest) {
		t.Fatalf("answer without waiting for the replay = %v", err)
	}
	answered := make(chan error, 1)
	go func() {
		<-s.Replayed()
		answered <- s.Answer("req-1", "allow", nil)
	}()
	select {
	case err := <-answered:
		t.Fatalf("the answer did not wait for the replay: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	got := make(chan string, 1)
	go func() {
		res, err := m.request(context.Background(), acp.ClientMethodSessionRequestPermission, m.permissionRequest())
		if err != nil {
			got <- err.Error()
			return
		}
		got <- string(res)
	}()
	if err := <-answered; err != nil {
		t.Fatalf("answer after the replay: %v", err)
	}
	if res := <-got; res != `{"outcome":{"optionId":"allow","outcome":"selected"}}` {
		t.Fatalf("agent got %s", res)
	}
}

func TestReplayedRequestsKeepTheirIDsByTheAgentsRequestID(t *testing.T) {
	m := newMockAgent(t, loadFixture(t, "claude"))
	schema := func(field string) json.RawMessage {
		return json.RawMessage(`{"type":"object","properties":{"` + field + `":{"type":"string"}}}`)
	}
	path := t.TempDir() + "/run.items.jsonl"
	log, err := OpenLog(path)
	if err != nil {
		t.Fatal(err)
	}
	// Two questions alike but for their schemas, logged in the opposite order
	// to the agent's request ids.
	for _, it := range []Item{{Kind: KindTurnStart, Turn: 1},
		{Kind: KindRequest, Turn: 1, Request: &Request{ID: "req-1", Kind: RequestQuestion, Title: "Which?", Schema: schema("tag"), Options: elicitationOptions, Status: RequestPending, RPCID: "2"}},
		{Kind: KindRequest, Turn: 1, Request: &Request{ID: "req-2", Kind: RequestQuestion, Title: "Which?", Schema: schema("branch"), Options: elicitationOptions, Status: RequestPending, RPCID: "1"}},
	} {
		if err := log.Append(&it); err != nil {
			t.Fatal(err)
		}
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	s, _ := startMock(t, m, Config{LogPath: path, Adopt: &Adoption{
		Initialize: m.fix.Initialize, Session: m.fix.SessionNew, SessionID: m.sessionID(), PromptTurn: 1, ReplayWait: time.Minute,
	}})
	replies := map[string]chan string{"branch": make(chan string, 1), "tag": make(chan string, 1)}
	for i, field := range []string{"branch", "tag"} {
		go func() {
			res, err := m.request(context.Background(), acp.ClientMethodElicitationCreate, map[string]any{
				"sessionId": m.sessionID(), "mode": "form", "message": "Which?", "requestedSchema": schema(field),
			})
			if err != nil {
				replies[field] <- err.Error()
				return
			}
			replies[field] <- string(res)
		}()
		waitFor(t, "the replayed question", func() bool {
			s.conn.mu.Lock()
			defer s.conn.mu.Unlock()
			return len(s.conn.pending) == i+1
		})
	}
	if err := s.Answer("req-2", "accept", map[string]any{"branch": "main"}); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-replies["branch"]:
		if got != `{"action":"accept","content":{"branch":"main"}}` {
			t.Fatalf("the branch question got %s", got)
		}
	case got := <-replies["tag"]:
		t.Fatalf("the branch question's answer reached the tag question: %s", got)
	}
}

func TestAReplayThatNeverComesStopsHoldingAnswers(t *testing.T) {
	m := newMockAgent(t, loadFixture(t, "claude"))
	s, _ := startMock(t, m, Config{LogPath: pendingLog(t), Adopt: &Adoption{
		Initialize: m.fix.Initialize, Session: m.fix.SessionNew, SessionID: m.sessionID(), PromptTurn: 1, ReplayWait: 50 * time.Millisecond,
	}})
	select {
	case <-s.Replayed():
	case <-time.After(5 * time.Second):
		t.Fatal("the replay wait never ended")
	}
	if err := s.Answer("req-1", "allow", nil); !errors.Is(err, ErrUnknownRequest) {
		t.Fatalf("answer to a request the keeper never sent again = %v", err)
	}
}

func TestASessionThatWasNotAdoptedIsReplayed(t *testing.T) {
	s, _ := startMock(t, newMockAgent(t, loadFixture(t, "claude")), Config{})
	select {
	case <-s.Replayed():
	default:
		t.Fatal("a new session waits for a replay")
	}
}

func TestAdoptionKeepsTheLastRecordedSelections(t *testing.T) {
	m := newMockAgent(t, loadFixture(t, "claude"))
	var res struct {
		ConfigOptions []map[string]any `json:"configOptions"`
	}
	if err := json.Unmarshal(m.fix.SessionNew, &res); err != nil {
		t.Fatal(err)
	}
	for _, option := range res.ConfigOptions {
		switch option["id"] {
		case "model":
			option["currentValue"] = "opus"
		case "mode":
			option["currentValue"] = "plan"
		}
	}
	selected, err := json.Marshal(res.ConfigOptions)
	if err != nil {
		t.Fatal(err)
	}
	path := t.TempDir() + "/run.items.jsonl"
	log, err := OpenLog(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range []Item{{Kind: KindConfigOptions, ConfigOptions: selected}, {Kind: KindModeChange, Mode: "plan"}, {Kind: KindTurnStart, Turn: 1}} {
		if err := log.Append(&it); err != nil {
			t.Fatal(err)
		}
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	s, _ := startMock(t, m, Config{LogPath: path, Adopt: &Adoption{
		Initialize: m.fix.Initialize, Session: m.fix.SessionNew, SessionID: m.sessionID(), PromptTurn: 1,
	}})
	st := s.State()
	if st.Mode != "plan" || !bytes.Equal(st.ConfigOptions, selected) {
		t.Fatalf("adopted mode %q, options %s; want plan and %s", st.Mode, st.ConfigOptions, selected)
	}
	its := items(t, s)
	if n := len(ofKind(its, KindConfigOptions)) + len(ofKind(its, KindModeChange)); n != 2 {
		t.Fatalf("the adoption recorded the selections again: %+v", its)
	}
}

func TestAdoptionKeepsTheSubagentsTheKeeperReported(t *testing.T) {
	shortenAnnounceWait(t)
	m := newMockAgent(t, loadFixture(t, "claude"))
	spawned, err := json.Marshal(map[string]any{"sessionId": m.sessionID(), "update": map[string]any{
		"sessionUpdate": "subagent_spawned", "subagentSessionId": "child", "name": "Cleaner", "task": "Clean the build", "capabilities": map[string]any{},
	}})
	if err != nil {
		t.Fatal(err)
	}
	s, rec := startMock(t, m, Config{LogPath: adoptLog(t), Adopt: &Adoption{
		Initialize: m.fix.Initialize, Session: m.fix.SessionNew, SessionID: m.sessionID(), PromptTurn: 2, Subagents: []json.RawMessage{spawned},
	}})
	got := make(chan error, 1)
	go func() {
		req := m.permissionRequest()
		req["sessionId"] = "child"
		_, err := m.request(context.Background(), acp.ClientMethodSessionRequestPermission, req)
		got <- err
	}()
	pending := rec.waitInputs(t, 1)
	if err := s.Answer(pending[0].ID, "allow", nil); err != nil {
		t.Fatal(err)
	}
	if err := <-got; err != nil {
		t.Fatalf("the adopted subagent's request: %v", err)
	}
	if tc := lastCalls(items(t, s))["t1"]; tc == nil || tc.ParentID != "subagent:child" {
		t.Fatalf("the permission's tool call %+v", tc)
	}
}

func TestAnAdoptedSubagentKeepsItsTask(t *testing.T) {
	m := newMockAgent(t, loadFixture(t, "codex"))
	announced, err := json.Marshal(map[string]any{"sessionId": m.sessionID(), "update": map[string]any{
		"sessionUpdate": "subagent_update", "sessionId": "child", "capabilities": map[string]any{}, "title": "Explorer", "description": "explorer",
	}})
	if err != nil {
		t.Fatal(err)
	}
	const task = `{"description":"explorer","prompt":"Map the billing module"}`
	s, rec := startMock(t, m, Config{LogPath: adoptLog(t, Item{Kind: KindToolCall, Turn: 2, ToolCall: &ToolCall{
		ID: "subagent:child", Title: "Explorer", ToolKind: "think", Status: "in_progress", RawInput: json.RawMessage(task), Subagent: &Subagent{Description: "Explorer"},
	}}), Adopt: &Adoption{
		Initialize: m.fix.Initialize, Session: m.fix.SessionNew, SessionID: m.sessionID(), PromptTurn: 2, Subagents: []json.RawMessage{announced},
	}})
	rec.waitIdle(t)
	state := func(state map[string]any) {
		m.update(map[string]any{"sessionUpdate": "subagent_update", "sessionId": "child", "state": state})
	}
	state(map[string]any{"state": "running"})
	m.update(map[string]any{
		"sessionUpdate": "session_message", "messageId": "activity-2:to:child", "senderSessionId": m.sessionID(), "recipientSessionId": "child",
		"content": []map[string]any{{"type": "text", "text": "Also check Windows"}},
	})
	state(map[string]any{"state": "idle", "stopReason": "end_turn"})
	waitFor(t, "the child's end", func() bool {
		tc := lastCalls(items(t, s))["subagent:child"]
		return tc != nil && tc.Status == "completed"
	})
	var calls []string
	for _, it := range ofKind(items(t, s), KindToolCall) {
		if it.ToolCall.ID == "subagent:child" {
			calls = append(calls, it.ToolCall.Status+" "+string(it.ToolCall.RawInput))
		}
	}
	if want := []string{"in_progress " + task, "in_progress " + task, "completed " + task}; !slices.Equal(calls, want) {
		t.Fatalf("the adopted launch call was written as\n%s\nwant\n%s", strings.Join(calls, "\n"), strings.Join(want, "\n"))
	}
	if unknown := ofKind(items(t, s), KindUnknown); len(unknown) != 0 {
		t.Fatalf("updates kept as unknown: %+v", unknown)
	}
}

// The keeper reports a child spawned while no server was attached, whose
// announcement and task are still among the frames it sends again.
func TestASubagentSpawnedWhileTheServerWasAwayTakesItsTask(t *testing.T) {
	m := newMockAgent(t, loadFixture(t, "codex"))
	announcement := map[string]any{"sessionUpdate": "subagent_update", "sessionId": "child", "capabilities": map[string]any{}, "title": "Explorer", "description": "explorer"}
	announced, err := json.Marshal(map[string]any{"sessionId": m.sessionID(), "update": announcement})
	if err != nil {
		t.Fatal(err)
	}
	s, rec := startMock(t, m, Config{LogPath: adoptLog(t), Adopt: &Adoption{
		Initialize: m.fix.Initialize, Session: m.fix.SessionNew, SessionID: m.sessionID(), PromptTurn: 2, Subagents: []json.RawMessage{announced},
	}})
	rec.waitIdle(t)
	m.update(announcement)
	m.update(map[string]any{"sessionUpdate": "subagent_update", "sessionId": "child", "state": map[string]any{"state": "running"}})
	m.update(map[string]any{
		"sessionUpdate": "session_message", "messageId": "spawn:to:child", "senderSessionId": m.sessionID(), "recipientSessionId": "child",
		"content": []map[string]any{{"type": "text", "text": "Map the billing module"}},
	})
	waitFor(t, "the running child's prompt", func() bool {
		tc := lastCalls(items(t, s))["subagent:child"]
		return tc != nil && tc.Status == "in_progress" && string(tc.RawInput) == `{"description":"explorer","prompt":"Map the billing module"}`
	})
}

// An interrupted child stays stopped through a later patch that names no
// state, such as the capabilities patch StandardSubagentEventRouter.ts
// publishes after a child's work ends.
func TestAnAdoptedInterruptedSubagentStaysStopped(t *testing.T) {
	m := newMockAgent(t, loadFixture(t, "codex"))
	announced, err := json.Marshal(map[string]any{"sessionId": m.sessionID(), "update": map[string]any{
		"sessionUpdate": "subagent_update", "sessionId": "child", "capabilities": map[string]any{}, "title": "Reviewer", "description": "reviewer",
	}})
	if err != nil {
		t.Fatal(err)
	}
	const task = `{"description":"reviewer","prompt":"Review the diff"}`
	s, rec := startMock(t, m, Config{LogPath: adoptLog(t, Item{Kind: KindToolCall, Turn: 2, ToolCall: &ToolCall{
		ID: "subagent:child", Title: "Reviewer", ToolKind: "think", Status: "in_progress", RawInput: json.RawMessage(task),
		Subagent: &Subagent{Description: "Reviewer", Session: "child", Stopped: true},
	}}), Adopt: &Adoption{
		Initialize: m.fix.Initialize, Session: m.fix.SessionNew, SessionID: m.sessionID(), PromptTurn: 2, Subagents: []json.RawMessage{announced},
	}})
	rec.waitIdle(t)
	m.update(map[string]any{"sessionUpdate": "subagent_update", "sessionId": "child", "capabilities": map[string]any{"cancel": nil}})
	waitFor(t, "the patched launch call", func() bool { return len(ofKind(items(t, s), KindToolCall)) == 2 })
	if tc := lastCalls(items(t, s))["subagent:child"]; tc.Status != "in_progress" || tc.Subagent == nil || !tc.Subagent.Stopped || string(tc.RawInput) != task {
		t.Fatalf("the patched launch call %+v, want it stopped with its task", tc)
	}
}

// Restoring children reads the item log once, not once per child.
func TestRestoringSubagentsReadsTheLogOnce(t *testing.T) {
	m := newMockAgent(t, loadFixture(t, "codex"))
	var announced []json.RawMessage
	for _, id := range []string{"a", "b"} {
		raw, err := json.Marshal(map[string]any{"sessionId": m.sessionID(), "update": map[string]any{
			"sessionUpdate": "subagent_update", "sessionId": id, "capabilities": map[string]any{}, "title": id,
		}})
		if err != nil {
			t.Fatal(err)
		}
		announced = append(announced, raw)
	}
	launch := func(id, prompt string) Item {
		return Item{Kind: KindToolCall, Turn: 2, ToolCall: &ToolCall{ID: "subagent:" + id, Title: id, ToolKind: "think", Status: "in_progress",
			RawInput: json.RawMessage(`{"prompt":"` + prompt + `"}`), Subagent: &Subagent{Description: id, Session: id}}}
	}
	s, rec := startMock(t, m, Config{LogPath: adoptLog(t, launch("a", "first"), launch("b", "first")), Adopt: &Adoption{
		Initialize: m.fix.Initialize, Session: m.fix.SessionNew, SessionID: m.sessionID(), PromptTurn: 2, Subagents: announced[:1],
	}})
	rec.waitIdle(t)
	// A record the log gains after the first restore is not read again.
	s.mu.Lock()
	newer := launch("b", "newer")
	if err := s.log.Append(&newer); err != nil {
		s.mu.Unlock()
		t.Fatal(err)
	}
	s.mu.Unlock()
	m.update(map[string]any{"sessionUpdate": "subagent_update", "sessionId": "b", "capabilities": map[string]any{}, "title": "b"})
	waitFor(t, "b's launch call", func() bool { return len(ofKind(items(t, s), KindToolCall)) == 4 })
	if tc := lastCalls(items(t, s))["subagent:b"]; string(tc.RawInput) != `{"prompt":"first"}` {
		t.Fatalf("b restored as %s, want the record the first restore read", tc.RawInput)
	}
}

func TestAdoptionKeepsTheTurnsStartTime(t *testing.T) {
	m := newMockAgent(t, loadFixture(t, "claude"))
	started := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	path := t.TempDir() + "/run.items.jsonl"
	log, err := OpenLog(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := log.Append(&Item{Kind: KindTurnStart, Turn: 1, Time: started}); err != nil {
		t.Fatal(err)
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	s, rec := startMock(t, m, Config{LogPath: path, Adopt: &Adoption{
		Initialize: m.fix.Initialize, Session: m.fix.SessionNew, SessionID: m.sessionID(), PromptTurn: 1,
	}})
	waitFor(t, "the adopted turn's state", func() bool {
		rec.mu.Lock()
		defer rec.mu.Unlock()
		return len(rec.turns) > 0
	})
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if !rec.turns[0].TurnStartedAt.Equal(started) || !s.State().TurnStartedAt.Equal(started) {
		t.Fatalf("adopted turn states %+v; want the turn started at %v", rec.turns, started)
	}
}

func TestAdoptionBetweenTurnsKeepsLiveTasksWorking(t *testing.T) {
	m := newMockAgent(t, loadFixture(t, "claude"))
	path := t.TempDir() + "/run.items.jsonl"
	log, err := OpenLog(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range []Item{{Kind: KindTurnStart, Turn: 1},
		{Kind: KindBackground, Turn: 1, Tasks: []Task{{ID: "wf-1", Type: "local_workflow", Holds: true}}},
		{Kind: KindTurnEnd, Turn: 1, StopReason: "end_turn"},
	} {
		if err := log.Append(&it); err != nil {
			t.Fatal(err)
		}
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	_, rec := startMock(t, m, Config{LogPath: path, ClaudeCode: true, Adopt: &Adoption{
		Initialize: m.fix.Initialize, Session: m.fix.SessionNew, SessionID: m.sessionID(),
	}})
	waitFor(t, "the adopted state", func() bool {
		rec.mu.Lock()
		defer rec.mu.Unlock()
		return len(rec.states) > 0
	})
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if !slices.Equal(rec.states, []string{"working:background"}) {
		t.Fatalf("adopted states %v; want working:background", rec.states)
	}
}
