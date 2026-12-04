package acphost

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
)

func shortenAnnounceWait(t *testing.T) {
	t.Helper()
	old := childAnnounceWait
	childAnnounceWait = 50 * time.Millisecond
	t.Cleanup(func() { childAnnounceWait = old })
}

// sendStream sends the notifications of a testdata stream, skipping its
// leading # provenance line.
func (m *mockAgent) sendStream(name string) {
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		m.t.Error(err)
		return
	}
	for line := range strings.Lines(string(data)) {
		if strings.HasPrefix(line, "#") {
			continue
		}
		var n struct {
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal([]byte(line), &n); err != nil {
			m.t.Errorf("%s: %v", name, err)
			return
		}
		if err := m.conn.SendNotification(context.Background(), n.Method, n.Params); err != nil {
			m.t.Error(err)
		}
	}
}

func streamItems(t *testing.T, name string) []Item {
	t.Helper()
	m := newMockAgent(t, loadFixture(t, "codex"))
	m.onPrompt = func(m *mockAgent, _ promptCall) (any, *acp.RequestError) {
		m.sendStream(name)
		return map[string]any{"stopReason": "end_turn"}, nil
	}
	s, rec := startMock(t, m, Config{})
	if _, err := s.Prompt(context.Background(), textPrompt("delegate"), false, nil); err != nil {
		t.Fatal(err)
	}
	rec.waitIdle(t)
	its := items(t, s)
	if unknown := ofKind(its, KindUnknown); len(unknown) != 0 {
		t.Fatalf("updates kept as unknown: %+v", unknown)
	}
	return its
}

func lastCalls(its []Item) map[string]*ToolCall {
	last := map[string]*ToolCall{}
	for _, it := range ofKind(its, KindToolCall) {
		last[it.ToolCall.ID] = it.ToolCall
	}
	return last
}

type callWant struct{ parent, status string }

func checkCalls(t *testing.T, its []Item, want map[string]callWant) map[string]*ToolCall {
	t.Helper()
	last := lastCalls(its)
	if len(last) != len(want) {
		t.Fatalf("%d tool calls, want %d: %+v", len(last), len(want), last)
	}
	for id, w := range want {
		if tc := last[id]; tc == nil || tc.ParentID != w.parent || tc.Status != w.status {
			t.Fatalf("%s = %+v, want parent %q and status %q", id, tc, w.parent, w.status)
		}
	}
	return last
}

func textByParent(its []Item) map[string]string {
	text := map[string]string{}
	for _, it := range ofKind(its, KindMessage) {
		if it.Message.Role == "assistant" {
			text[it.Message.ParentID] += it.Message.Text
		}
	}
	return text
}

func TestSubagentSessionsNest(t *testing.T) {
	its := streamItems(t, "codex_subagents.jsonl")
	const (
		c1 = "subagent:01a10f44-babd-7b33-acc2-f76b86997d09:subagent:019a2c3e-5f10-7c21-9d3b-1a2b3c4d5e01"
		c2 = "subagent:01a10f44-babd-7b33-acc2-f76b86997d09:subagent:019a2c3e-7a44-7e02-8c5d-2b3c4d5e6f02"
		c3 = "subagent:01a10f44-babd-7b33-acc2-f76b86997d09:subagent:019a2c3e-9b70-7a13-a6e4-3c4d5e6f7a03"
	)
	last := checkCalls(t, its, map[string]callWant{
		c1: {"", "completed"}, c2: {c1, "completed"}, c3: {"", "in_progress"},
		"call_c1_read": {c1, "completed"}, "call_c2_grep": {c2, "completed"}, "call_send_c1": {"", "completed"},
	})
	if l := last[c1]; l.Title != "Explorer" || l.ToolKind != "think" || l.ToolName != "" ||
		!reflect.DeepEqual(l.Subagent, &Subagent{Description: "Explorer", Session: c1[len("subagent:"):]}) || string(l.RawInput) != `{"description":"explorer","prompt":"Map the billing module"}` {
		t.Fatalf("launch %+v", l)
	}
	for id, in := range map[string]string{
		c2: `{"description":"worker","prompt":"Find the callers of Total"}`,
		c3: `{"description":"reviewer","prompt":"Review the diff"}`,
	} {
		if got := string(last[id].RawInput); got != in {
			t.Fatalf("%s input %s, want %s", id, got, in)
		}
	}
	stopped, done := slices.IndexFunc(its, func(it Item) bool {
		return it.Kind == KindToolCall && it.ToolCall.ID == c3 && it.ToolCall.Subagent != nil && it.ToolCall.Subagent.Stopped
	}), slices.IndexFunc(its, func(it Item) bool { return it.Kind == KindMessage && it.Message.Text == "The audit is done." })
	if stopped < 0 || stopped > done || !last[c3].Subagent.Stopped {
		t.Fatalf("the interrupted reviewer is not stopped before the parent goes on: %+v", its)
	}
	want := map[string]string{"": "Delegating the audit.The audit is done.", c1: "Reading the billing module.", c2: "Two callers found."}
	if got := textByParent(its); !reflect.DeepEqual(got, want) {
		t.Fatalf("messages by parent %q, want %q", got, want)
	}
	if plans := ofKind(its, KindPlan); len(plans) != 1 || plans[0].PlanParentID != c1 {
		t.Fatalf("plans %+v", plans)
	}
	if n := len(ofKind(its, KindUsage)) + len(ofKind(its, KindSessionInfo)); n != 0 {
		t.Fatalf("a subagent's usage or title became %d items", n)
	}
}

// The cases replay codex-acp 2.13.0's src/__tests__/CodexACPAgent/data
// snapshots for ACP v1 (live-core-v1-delegation, -ambiguous-delegation,
// -identity, and the activity message of "streams a child before the
// parent's activity"), after the child's announcement. Before the ambiguous
// case's messages come the sendInput calls Codex starts before it
// completes them (codex-rs core multi_agents/send_input.rs), which the
// upstream test leaves out.
func TestACodexSubagentsTaskIsTheMessageItsSpawnSent(t *testing.T) {
	text := func(s string) []map[string]any { return []map[string]any{{"type": "text", "text": s}} }
	send := func(id string) map[string]any {
		return map[string]any{"sessionUpdate": "tool_call", "toolCallId": id, "title": "sendInput", "kind": "other", "status": "in_progress",
			"rawInput": map[string]any{"prompt": "Check the tests"}}
	}
	type update struct {
		child bool
		u     map[string]any
	}
	for _, tc := range []struct {
		name, prompt string
		stream       func(root, child string) []update
	}{
		{"linked spawn and follow-up", "Find the bug", func(root, child string) []update {
			return []update{
				{false, map[string]any{"sessionUpdate": "session_message", "messageId": "spawn:to:worker", "senderSessionId": root, "recipientSessionId": child, "content": text("Find the bug")}},
				{true, map[string]any{"sessionUpdate": "session_message", "messageId": "task-1", "senderSessionId": root, "recipientSessionId": child, "senderMessageId": "spawn:to:worker", "content": text("Find the bug")}},
				{false, map[string]any{"sessionUpdate": "session_message", "messageId": "spawn:to:worker", "recipientMessageId": "task-1"}},
				{true, map[string]any{"sessionUpdate": "agent_message_chunk", "messageId": "first", "content": map[string]any{"type": "text", "text": "First answer"}}},
				{true, map[string]any{"sessionUpdate": "session_message", "messageId": "reply:to:" + root, "senderSessionId": child, "recipientSessionId": root, "content": text("Found the cause")}},
				{false, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "send", "title": "sendInput", "kind": "other", "status": "in_progress", "rawInput": map[string]any{"prompt": "Also check Windows"}}},
				{true, map[string]any{"sessionUpdate": "session_message", "messageId": "task-2", "recipientSessionId": child, "content": text("Also check Windows")}},
				{false, map[string]any{"sessionUpdate": "session_message", "messageId": "send:to:worker", "senderSessionId": root, "recipientSessionId": child, "recipientMessageId": "task-2", "content": text("Also check Windows")}},
				{true, map[string]any{"sessionUpdate": "session_message", "messageId": "task-2", "senderSessionId": root, "senderMessageId": "send:to:worker"}},
				{false, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "send", "status": "completed"}},
			}
		}},
		{"activity message only", "Check the failing test", func(root, child string) []update {
			return []update{
				{true, map[string]any{"sessionUpdate": "agent_message_chunk", "messageId": "first", "content": map[string]any{"type": "text", "text": "Already working"}}},
				{false, map[string]any{"sessionUpdate": "session_message", "messageId": "activity-worker:to:worker", "senderSessionId": root, "recipientSessionId": child, "content": text("Check the failing test")}},
			}
		}},
		{"spawn without a task, then two identical inputs", "", func(root, child string) []update {
			return []update{
				{false, send("send-1")},
				{false, send("send-2")},
				{false, map[string]any{"sessionUpdate": "session_message", "messageId": "send-1:to:worker", "senderSessionId": root, "recipientSessionId": child, "content": text("Check the tests")}},
				{false, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "send-1", "status": "completed"}},
				{false, map[string]any{"sessionUpdate": "session_message", "messageId": "send-2:to:worker", "senderSessionId": root, "recipientSessionId": child, "content": text("Check the tests")}},
				{false, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "send-2", "status": "completed"}},
				{true, map[string]any{"sessionUpdate": "session_message", "messageId": "received", "recipientSessionId": child, "content": text("Check the tests")}},
			}
		}},
		// StandardSubagentEventRouter.ts reportActivityMessage sends an
		// interacted activity, a follow-up, as it sends a started one.
		{"a hidden message after the child's first turn", "", func(root, child string) []update {
			return []update{
				{false, map[string]any{"sessionUpdate": "subagent_update", "sessionId": child, "state": map[string]any{"state": "idle", "stopReason": "end_turn"}}},
				{false, map[string]any{"sessionUpdate": "session_message", "messageId": "activity-2:to:worker", "senderSessionId": root, "recipientSessionId": child, "content": text("Also check Windows")}},
			}
		}},
		{"a message with no sender", "", func(_, child string) []update {
			return []update{
				{true, map[string]any{"sessionUpdate": "session_message", "messageId": "item-user", "recipientSessionId": child, "content": text("Agent delegation")}},
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newMockAgent(t, loadFixture(t, "codex"))
			root := m.sessionID()
			child := root + ":subagent:worker"
			launch := "subagent:" + child
			release := make(chan struct{})
			m.onPrompt = func(m *mockAgent, _ promptCall) (any, *acp.RequestError) {
				m.update(map[string]any{"sessionUpdate": "subagent_update", "sessionId": child, "capabilities": map[string]any{}, "title": "Worker"})
				m.update(map[string]any{"sessionUpdate": "subagent_update", "sessionId": child, "state": map[string]any{"state": "running"}})
				for _, u := range tc.stream(root, child) {
					if u.child {
						m.updateOn(child, u.u)
					} else {
						m.update(u.u)
					}
				}
				<-release
				m.update(map[string]any{"sessionUpdate": "subagent_update", "sessionId": child, "state": map[string]any{"state": "idle", "stopReason": "end_turn"}})
				return map[string]any{"stopReason": "end_turn"}, nil
			}
			s, rec := startMock(t, m, Config{})
			if _, err := s.Prompt(context.Background(), textPrompt("delegate"), false, nil); err != nil {
				t.Fatal(err)
			}
			if tc.prompt != "" {
				want := `{"prompt":"` + tc.prompt + `"}`
				waitFor(t, "the running child's prompt", func() bool {
					l := lastCalls(items(t, s))[launch]
					return l != nil && l.Status == "in_progress" && string(l.RawInput) == want
				})
			}
			close(release)
			rec.waitIdle(t)
			its := items(t, s)
			if unknown := ofKind(its, KindUnknown); len(unknown) != 0 {
				t.Fatalf("updates kept as unknown: %+v", unknown)
			}
			var prompts []string
			for _, it := range ofKind(its, KindToolCall) {
				if it.ToolCall.ID == launch {
					var in struct {
						Prompt string `json:"prompt"`
					}
					_ = json.Unmarshal(it.ToolCall.RawInput, &in)
					prompts = append(prompts, in.Prompt)
				}
			}
			if len(prompts) == 0 || prompts[len(prompts)-1] != tc.prompt || tc.prompt == "" && slices.ContainsFunc(prompts, func(p string) bool { return p != "" }) {
				t.Fatalf("the launch call's prompts %q, want %q", prompts, tc.prompt)
			}
		})
	}
}

func TestDraftSubagentUpdates(t *testing.T) {
	its := streamItems(t, "rfd_subagents.jsonl")
	const r1, r2, r3 = "subagent:rfd-child-1", "subagent:rfd-child-2", "subagent:rfd-child-3"
	last := checkCalls(t, its, map[string]callWant{
		r1: {"", "completed"}, r2: {r1, "failed"}, r3: {"", "in_progress"}, "r2-test": {r2, "completed"},
	})
	if l := last[r1]; l.Title != "Review the diff" || !reflect.DeepEqual(l.Subagent, &Subagent{Description: "Review the diff", Session: "rfd-child-1"}) ||
		string(l.RawInput) != `{"description":"Reviews the auth changes"}` {
		t.Fatalf("a state-only update lost the labels: %+v", l)
	}
	if l := last[r3]; l.Title != "" || !reflect.DeepEqual(l.Subagent, &Subagent{Session: "rfd-child-3"}) {
		t.Fatalf("a null title was not cleared: %+v", l)
	}
	if got := textByParent(its)[r1]; got != "Looking at auth.go." {
		t.Fatalf("subagent text %q", got)
	}
}

func TestSubagentRequestsAreTheRunsRequests(t *testing.T) {
	m := newMockAgent(t, loadFixture(t, "codex"))
	got := make(chan string, 1)
	m.onPrompt = func(m *mockAgent, call promptCall) (any, *acp.RequestError) {
		answered := make(chan struct{})
		go func() {
			defer close(answered)
			req := m.permissionRequest()
			req["sessionId"] = "child"
			res, err := m.request(call.ctx, acp.ClientMethodSessionRequestPermission, req)
			if err != nil {
				got <- err.Error()
			} else {
				got <- string(res)
			}
		}()
		// The request reaches the host before the update announcing its
		// session.
		time.Sleep(20 * time.Millisecond)
		m.update(map[string]any{"sessionUpdate": "subagent_spawned", "subagentSessionId": "child", "name": "Cleaner", "task": "Clean the build", "capabilities": map[string]any{}})
		<-answered
		return map[string]any{"stopReason": "end_turn"}, nil
	}
	s, rec := startMock(t, m, Config{})
	if _, err := s.Prompt(context.Background(), textPrompt("clean"), false, nil); err != nil {
		t.Fatal(err)
	}
	pending := rec.waitInputs(t, 1)
	if pending[0].Kind != "permission" || pending[0].SessionID != s.SessionID() {
		t.Fatalf("input %+v", pending[0])
	}
	if st := s.State(); len(st.Pending) != 1 || st.Pending[0].ToolCallID != "t1" {
		t.Fatalf("state pending %+v", st.Pending)
	}
	if err := s.Answer(pending[0].ID, "allow", nil); err != nil {
		t.Fatal(err)
	}
	if res := <-got; res != `{"outcome":{"optionId":"allow","outcome":"selected"}}` {
		t.Fatalf("agent got %s", res)
	}
	rec.waitIdle(t)
	if tc := lastCalls(items(t, s))["t1"]; tc == nil || tc.ParentID != "subagent:child" || tc.Title != "rm -rf build" {
		t.Fatalf("the permission's tool call %+v", tc)
	}
}

func TestRequestsFromAnUnannouncedSessionAreRejected(t *testing.T) {
	shortenAnnounceWait(t)
	m := newMockAgent(t, loadFixture(t, "codex"))
	m.onPrompt = func(m *mockAgent, call promptCall) (any, *acp.RequestError) {
		req := m.permissionRequest()
		req["sessionId"] = "stranger"
		_, perr := m.request(call.ctx, acp.ClientMethodSessionRequestPermission, req)
		_, eerr := m.request(call.ctx, acp.ClientMethodElicitationCreate, map[string]any{
			"sessionId": "stranger", "mode": "form", "message": "Which branch?", "requestedSchema": map[string]any{"type": "object"},
		})
		for _, err := range []error{perr, eerr} {
			var re *acp.RequestError
			if !errors.As(err, &re) || re.Code != -32602 {
				t.Errorf("request from an unannounced session: %v", err)
			}
		}
		return map[string]any{"stopReason": "end_turn"}, nil
	}
	s, rec := startMock(t, m, Config{})
	if _, err := s.Prompt(context.Background(), textPrompt("go"), false, nil); err != nil {
		t.Fatal(err)
	}
	rec.waitIdle(t)
	if reqs := ofKind(items(t, s), KindRequest); len(reqs) != 0 {
		t.Fatalf("requests recorded: %+v", reqs)
	}
}

func TestLoadRelearnsSubagentSessions(t *testing.T) {
	m := newMockAgent(t, loadFixture(t, "codex"))
	m.resume = func() *acp.RequestError { return &acp.RequestError{Code: -32603, Message: "Internal error"} }
	m.load = func() *acp.RequestError {
		m.update(map[string]any{"sessionUpdate": "subagent_spawned", "subagentSessionId": "old", "name": "Explorer", "task": "Map it", "capabilities": map[string]any{}})
		m.updateOn("old", map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "Earlier work."}})
		m.updateOn("old", map[string]any{"sessionUpdate": "tool_call", "toolCallId": "old-read", "title": "Read", "kind": "read", "status": "completed"})
		m.updateOn("old", map[string]any{"sessionUpdate": "usage_update", "used": 10, "size": 100})
		return nil
	}
	m.onPrompt = func(m *mockAgent, _ promptCall) (any, *acp.RequestError) {
		m.updateOn("old", map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "Later work."}})
		m.updateOn("old", map[string]any{"sessionUpdate": "tool_call", "toolCallId": "new-read", "title": "Read", "kind": "read", "status": "completed"})
		m.update(map[string]any{"sessionUpdate": "subagent_state_update", "subagentSessionId": "old", "state": "completed"})
		return map[string]any{"stopReason": "end_turn"}, nil
	}
	s, rec := startMock(t, m, Config{SessionID: m.sessionID()})
	rec.waitIdle(t)
	if !m.called(acp.AgentMethodSessionLoad) {
		t.Fatalf("methods %v", m.methods)
	}
	its := items(t, s)
	for _, k := range []Kind{KindToolCall, KindMessage, KindUsage, KindUnknown} {
		if n := len(ofKind(its, k)); n != 0 {
			t.Fatalf("replay recorded %d %s items: %+v", n, k, its)
		}
	}
	if _, err := s.Prompt(context.Background(), textPrompt("again"), false, nil); err != nil {
		t.Fatal(err)
	}
	rec.waitIdle(t)
	its = items(t, s)
	last := checkCalls(t, its, map[string]callWant{"new-read": {"subagent:old", "completed"}, "subagent:old": {"", "completed"}})
	if l := last["subagent:old"]; l.Title != "Explorer" || string(l.RawInput) != `{"prompt":"Map it"}` {
		t.Fatalf("the restored launch lost its labels: %+v", l)
	}
	if got := textByParent(its)["subagent:old"]; got != "Later work." {
		t.Fatalf("subagent text after load %q", got)
	}
}

// A restarted session learns an old child again without its prompt:
// codex-acp 2.13.0 replays the announcement and messages on session/load
// (StandardSubagentEventRouter.ts beginHistoryReplay), and a new adapter
// process announces it again after session/resume (materializePending). The
// item log holds the task the launch call showed.
func TestARestoredCodexSubagentKeepsItsTask(t *testing.T) {
	for _, load := range []bool{true, false} {
		t.Run(map[bool]string{true: "load", false: "resume"}[load], func(t *testing.T) {
			m := newMockAgent(t, loadFixture(t, "codex"))
			root := m.sessionID()
			child := root + ":subagent:worker"
			launch := "subagent:" + child
			const task = `{"description":"worker","prompt":"Find the bug"}`
			path := filepath.Join(t.TempDir(), "run.items.jsonl")
			log, err := OpenLog(path)
			if err != nil {
				t.Fatal(err)
			}
			for _, it := range []Item{{Kind: KindTurnStart, Turn: 1}, {Kind: KindToolCall, Turn: 1, ToolCall: &ToolCall{
				ID: launch, Title: "Worker", ToolKind: "think", Status: "completed", RawInput: json.RawMessage(task), Subagent: &Subagent{Description: "Worker"},
			}}, {Kind: KindTurnEnd, Turn: 1, StopReason: "end_turn"}} {
				if err := log.Append(&it); err != nil {
					t.Fatal(err)
				}
			}
			if err := log.Close(); err != nil {
				t.Fatal(err)
			}
			text := func(s string) []map[string]any { return []map[string]any{{"type": "text", "text": s}} }
			if load {
				m.resume = func() *acp.RequestError { return &acp.RequestError{Code: -32603, Message: "Internal error"} }
				m.load = func() *acp.RequestError {
					m.update(map[string]any{"sessionUpdate": "subagent_update", "sessionId": child, "capabilities": map[string]any{}, "title": "Worker", "description": "worker"})
					m.update(map[string]any{"sessionUpdate": "session_message", "messageId": "spawn:to:worker", "senderSessionId": root, "recipientSessionId": child, "content": text("Find the bug")})
					m.updateOn(child, map[string]any{"sessionUpdate": "session_message", "messageId": "task-1", "senderSessionId": root, "recipientSessionId": child, "senderMessageId": "spawn:to:worker", "content": text("Find the bug")})
					m.update(map[string]any{"sessionUpdate": "subagent_update", "sessionId": child, "state": map[string]any{"state": "idle", "stopReason": "end_turn"}})
					return nil
				}
			}
			m.onPrompt = func(m *mockAgent, _ promptCall) (any, *acp.RequestError) {
				if !load {
					m.update(map[string]any{"sessionUpdate": "subagent_update", "sessionId": child, "capabilities": map[string]any{}, "title": "Worker"})
				}
				m.update(map[string]any{"sessionUpdate": "subagent_update", "sessionId": child, "state": map[string]any{"state": "running"}})
				m.update(map[string]any{"sessionUpdate": "session_message", "messageId": "activity-2:to:worker", "senderSessionId": root, "recipientSessionId": child, "content": text("Also check Windows")})
				m.update(map[string]any{"sessionUpdate": "subagent_update", "sessionId": child, "state": map[string]any{"state": "idle", "stopReason": "end_turn"}})
				return map[string]any{"stopReason": "end_turn"}, nil
			}
			s, rec := startMock(t, m, Config{SessionID: root, LogPath: path})
			rec.waitIdle(t)
			if method := map[bool]string{true: acp.AgentMethodSessionLoad, false: acp.AgentMethodSessionResume}[load]; !m.called(method) {
				t.Fatalf("methods %v", m.methods)
			}
			if n := len(ofKind(items(t, s), KindToolCall)); n != 1 {
				t.Fatalf("the restore wrote %d tool calls, want the logged one", n)
			}
			if _, err := s.Prompt(context.Background(), textPrompt("again"), false, nil); err != nil {
				t.Fatal(err)
			}
			rec.waitIdle(t)
			var calls []string
			for _, it := range ofKind(items(t, s), KindToolCall) {
				calls = append(calls, it.ToolCall.Status+" "+string(it.ToolCall.RawInput))
			}
			want := []string{"completed " + task, "in_progress " + task, "completed " + task}
			if !load {
				// The announcement writes the call again, as the log left it.
				want = slices.Insert(want, 1, "completed "+task)
			}
			if !slices.Equal(calls, want) {
				t.Fatalf("the restored launch call was written as\n%s\nwant\n%s", strings.Join(calls, "\n"), strings.Join(want, "\n"))
			}
			if unknown := ofKind(items(t, s), KindUnknown); len(unknown) != 0 {
				t.Fatalf("updates kept as unknown: %+v", unknown)
			}
		})
	}
}

// The reader keeps what it can trust from a shape it does not expect and
// writes nothing it cannot attribute.
func TestTheSubagentReaderOnShapesItDoesNotExpect(t *testing.T) {
	text := func(s string) []map[string]any { return []map[string]any{{"type": "text", "text": s}} }
	type update struct {
		session string // "" for the root, "child" or "ghost"
		u       map[string]any
	}
	for _, tc := range []struct {
		name string
		// input is the launch call's last raw input, "" for no call.
		input   string
		stopped bool
		unknown int
		stream  func(root, child string) []update
	}{
		{"a state it does not know", `{"description":"worker","prompt":"Find the bug"}`, false, 0, func(root, child string) []update {
			return []update{
				{"", map[string]any{"sessionUpdate": "session_message", "messageId": "spawn:to:worker", "senderSessionId": root, "recipientSessionId": child, "content": text("Find the bug")}},
				{"", map[string]any{"sessionUpdate": "subagent_update", "sessionId": child, "state": map[string]any{"state": "paused", "stopReason": "cancelled"}}},
			}
		}},
		// StandardSubagentEventRouter.ts sends unknown for thread/closed,
		// thread/archived and notLoaded: no new work.
		{"a thread that closes after an interruption", `{"description":"worker","prompt":"Find the bug"}`, true, 0, func(root, child string) []update {
			return []update{
				{"", map[string]any{"sessionUpdate": "session_message", "messageId": "spawn:to:worker", "senderSessionId": root, "recipientSessionId": child, "content": text("Find the bug")}},
				{"", map[string]any{"sessionUpdate": "subagent_update", "sessionId": child, "state": map[string]any{"state": "idle", "stopReason": "cancelled"}}},
				{"", map[string]any{"sessionUpdate": "subagent_update", "sessionId": child, "state": map[string]any{"state": "unknown"}}},
				{"", map[string]any{"sessionUpdate": "subagent_update", "sessionId": child, "capabilities": map[string]any{"cancel": nil}}},
			}
		}},
		{"a message to a child never announced", `{"description":"worker"}`, false, 0, func(root, _ string) []update {
			return []update{{"", map[string]any{"sessionUpdate": "session_message", "messageId": "spawn:to:ghost", "senderSessionId": root, "recipientSessionId": root + ":subagent:ghost", "content": text("Haunt")}}}
		}},
		{"updates from a session never announced", `{"description":"worker"}`, false, 0, func(_, _ string) []update {
			return []update{
				{"ghost", map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "Boo"}}},
				{"ghost", map[string]any{"sessionUpdate": "subagent_update", "sessionId": "ghost-child", "capabilities": map[string]any{}, "title": "Ghost"}},
			}
		}},
		{"duplicate frames", `{"description":"worker","prompt":"Find the bug"}`, false, 0, func(root, child string) []update {
			task := map[string]any{"sessionUpdate": "session_message", "messageId": "spawn:to:worker", "senderSessionId": root, "recipientSessionId": child, "content": text("Find the bug")}
			return []update{
				{"", map[string]any{"sessionUpdate": "subagent_update", "sessionId": child, "capabilities": map[string]any{}, "title": "Worker", "description": "worker"}},
				{"", task}, {"", task},
				{"", map[string]any{"sessionUpdate": "subagent_update", "sessionId": child, "state": map[string]any{"state": "running"}}},
				{"", map[string]any{"sessionUpdate": "session_message", "messageId": "activity-2:to:worker", "senderSessionId": root, "recipientSessionId": child, "content": text("Also check Windows")}},
			}
		}},
		{"an interrupted child that runs again", `{"description":"worker","prompt":"Find the bug"}`, false, 0, func(root, child string) []update {
			return []update{
				{"", map[string]any{"sessionUpdate": "session_message", "messageId": "spawn:to:worker", "senderSessionId": root, "recipientSessionId": child, "content": text("Find the bug")}},
				{"", map[string]any{"sessionUpdate": "subagent_update", "sessionId": child, "state": map[string]any{"state": "idle", "stopReason": "cancelled"}}},
				{"", map[string]any{"sessionUpdate": "subagent_update", "sessionId": child, "state": map[string]any{"state": "running"}}},
			}
		}},
		{"a session_message that does not decode", `{"description":"worker"}`, false, 1, func(root, child string) []update {
			return []update{{"", map[string]any{"sessionUpdate": "session_message", "messageId": "spawn:to:worker", "senderSessionId": root, "recipientSessionId": child, "content": "Find the bug"}}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newMockAgent(t, loadFixture(t, "codex"))
			root := m.sessionID()
			child := root + ":subagent:worker"
			release := make(chan struct{})
			m.onPrompt = func(m *mockAgent, _ promptCall) (any, *acp.RequestError) {
				m.update(map[string]any{"sessionUpdate": "subagent_update", "sessionId": child, "capabilities": map[string]any{}, "title": "Worker", "description": "worker"})
				m.update(map[string]any{"sessionUpdate": "subagent_update", "sessionId": child, "state": map[string]any{"state": "running"}})
				for _, u := range tc.stream(root, child) {
					switch u.session {
					case "":
						m.update(u.u)
					case "ghost":
						m.updateOn(root+":subagent:ghost", u.u)
					}
				}
				<-release
				return map[string]any{"stopReason": "end_turn"}, nil
			}
			s, rec := startMock(t, m, Config{})
			if _, err := s.Prompt(context.Background(), textPrompt("delegate"), false, nil); err != nil {
				t.Fatal(err)
			}
			launch := "subagent:" + child
			waitFor(t, "the stream", func() bool {
				its := items(t, s)
				l := lastCalls(its)[launch]
				return l != nil && string(l.RawInput) == tc.input && len(ofKind(its, KindUnknown)) == tc.unknown
			})
			close(release)
			rec.waitIdle(t)
			its := items(t, s)
			calls := lastCalls(its)
			if len(calls) != 1 || calls[launch].Status != "in_progress" || calls[launch].Subagent.Stopped != tc.stopped || string(calls[launch].RawInput) != tc.input {
				t.Fatalf("tool calls %+v, want only %s in progress with %s", calls, launch, tc.input)
			}
			for _, it := range ofKind(its, KindMessage) {
				if it.Message.Role == "assistant" {
					t.Fatalf("a message from a session never announced was kept: %+v", it.Message)
				}
			}
			if unknown := ofKind(its, KindUnknown); len(unknown) != tc.unknown {
				t.Fatalf("unknown items %+v, want %d", unknown, tc.unknown)
			}
		})
	}
}

// A launch call whose logged input is not an object restores no prompt and
// closes attribution, so a later message is no task.
func TestARestoredSubagentWithAnUnreadableLaunchInput(t *testing.T) {
	m := newMockAgent(t, loadFixture(t, "codex"))
	root := m.sessionID()
	child := root + ":subagent:worker"
	launch := "subagent:" + child
	path := filepath.Join(t.TempDir(), "run.items.jsonl")
	log, err := OpenLog(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range []Item{{Kind: KindTurnStart, Turn: 1}, {Kind: KindToolCall, Turn: 1, ToolCall: &ToolCall{
		ID: launch, Title: "Worker", ToolKind: "think", Status: "completed", RawInput: json.RawMessage(`["cut"]`), Subagent: &Subagent{Description: "Worker"},
	}}, {Kind: KindTurnEnd, Turn: 1, StopReason: "end_turn"}} {
		if err := log.Append(&it); err != nil {
			t.Fatal(err)
		}
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	m.onPrompt = func(m *mockAgent, _ promptCall) (any, *acp.RequestError) {
		m.update(map[string]any{"sessionUpdate": "subagent_update", "sessionId": child, "capabilities": map[string]any{}, "title": "Worker"})
		m.update(map[string]any{"sessionUpdate": "session_message", "messageId": "activity-2:to:worker", "senderSessionId": root, "recipientSessionId": child,
			"content": []map[string]any{{"type": "text", "text": "Also check Windows"}}})
		return map[string]any{"stopReason": "end_turn"}, nil
	}
	s, rec := startMock(t, m, Config{SessionID: root, LogPath: path})
	rec.waitIdle(t)
	if _, err := s.Prompt(context.Background(), textPrompt("again"), false, nil); err != nil {
		t.Fatal(err)
	}
	rec.waitIdle(t)
	if l := lastCalls(items(t, s))[launch]; l == nil || l.Status != "completed" || string(l.RawInput) != `{}` {
		t.Fatalf("the restored launch call %+v, want completed with no prompt", l)
	}
}

func TestCancelStopsARequestWaitingForItsSession(t *testing.T) {
	m := newMockAgent(t, loadFixture(t, "codex"))
	got := make(chan string, 1)
	m.onPrompt = func(m *mockAgent, call promptCall) (any, *acp.RequestError) {
		m.update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "Delegating."}})
		answered := make(chan struct{})
		go func() {
			defer close(answered)
			req := m.permissionRequest()
			req["sessionId"] = "child"
			res, err := m.request(call.ctx, acp.ClientMethodSessionRequestPermission, req)
			if err != nil {
				got <- err.Error()
			} else {
				got <- string(res)
			}
		}()
		<-m.cancelled
		// The cancellation reaches the host before the announcement.
		time.Sleep(20 * time.Millisecond)
		m.update(map[string]any{"sessionUpdate": "subagent_spawned", "subagentSessionId": "child", "name": "Cleaner", "task": "Clean the build", "capabilities": map[string]any{}})
		select {
		case <-answered:
		case <-time.After(2 * time.Second):
		}
		return map[string]any{"stopReason": "cancelled"}, nil
	}
	s, rec := startMock(t, m, Config{})
	if _, err := s.Prompt(context.Background(), textPrompt("clean"), false, nil); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	if err := s.Cancel(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case res := <-got:
		if res != `{"outcome":{"outcome":"cancelled"}}` {
			t.Fatalf("agent got %s", res)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("the request opened after the cancel: %+v", s.State().Pending)
	}
	rec.waitIdle(t)
	its := items(t, s)
	if reqs := ofKind(its, KindRequest); len(reqs) != 0 || lastCalls(its)["t1"] != nil {
		t.Fatalf("a cancelled request was recorded: %+v", its)
	}
}

func TestCursorLaunchIsLabelledAtOnce(t *testing.T) {
	m := newMockAgent(t, loadFixture(t, "codex"))
	m.onPrompt = func(m *mockAgent, _ promptCall) (any, *acp.RequestError) {
		m.update(map[string]any{"sessionUpdate": "tool_call", "toolCallId": "task-1", "title": "Map the module", "kind": "other", "status": "in_progress",
			"rawInput": map[string]any{"description": "Map the module", "prompt": "Map billing", "subagentType": "explore"}})
		m.update(map[string]any{"sessionUpdate": "subagent_spawned", "subagentSessionId": "agent-1", "name": "explore", "task": "Map billing", "capabilities": map[string]any{},
			"_meta": map[string]any{"cursor": map[string]any{"toolCallId": "task-1", "agentId": "agent-1"}}})
		m.updateOn("agent-1", map[string]any{"sessionUpdate": "tool_call", "toolCallId": "child-read", "title": "Read", "kind": "read", "status": "completed"})
		m.update(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "task-1", "status": "completed"})
		return map[string]any{"stopReason": "end_turn"}, nil
	}
	s, rec := startMock(t, m, Config{})
	if _, err := s.Prompt(context.Background(), textPrompt("map"), false, nil); err != nil {
		t.Fatal(err)
	}
	rec.waitIdle(t)
	its := items(t, s)
	last := checkCalls(t, its, map[string]callWant{"task-1": {"", "completed"}, "child-read": {"task-1", "completed"}})
	if l := last["task-1"]; !reflect.DeepEqual(l.Subagent, &Subagent{Type: "explore"}) || l.Title != "Map the module" {
		t.Fatalf("Cursor's task call %+v", l)
	}
	for _, it := range ofKind(its, KindToolCall) {
		switch it.ToolCall.ID {
		case "task-1":
			if it.ToolCall.Subagent != nil {
				return
			}
		case "child-read":
			t.Fatalf("the subagent's first item came before its launch was labelled: %+v", its)
		}
	}
}

// TestBackgroundAgentsOutliveTheReplayWindow plays Claude Code's Agent calls
// as Claude's adapter reports them and keeps the main agent busy: a
// subscribe then replays no launch, while the state still lists both
// subagents for the dashboard to read older history for.
func TestBackgroundAgentsOutliveTheReplayWindow(t *testing.T) {
	mockDelay(t, 50*time.Millisecond)
	s, _ := startReal(t, Config{ClaudeCode: true})
	if _, err := s.Prompt(context.Background(), textPrompt(acpmock.PromptBackgroundAgents), false, nil); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the turn end", func() bool { return len(ofKind(items(t, s), KindTurnEnd)) > 0 })
	launches := map[string]Item{}
	for _, it := range ofKind(items(t, s), KindToolCall) {
		if strings.HasSuffix(it.ToolCall.ID, "-call") && it.ToolCall.Task != nil {
			launches[it.ToolCall.Task.ID] = it
		}
	}
	replay, _, cancel, err := s.Subscribe(0)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	tasks := s.State().Tasks
	for _, id := range acpmock.BackgroundAgentIDs {
		launch, ok := launches[id]
		if !ok || launch.ToolCall.Task.Status != "running" || launch.ToolCall.Subagent == nil || launch.ToolCall.Status != "completed" {
			t.Fatalf("launch of %s: %+v", id, launch.ToolCall)
		}
		if replay.OldestSeq <= launch.Seq {
			t.Fatalf("the replay from %d holds the launch of %s at %d", replay.OldestSeq, id, launch.Seq)
		}
		if !slices.ContainsFunc(tasks, func(task Task) bool { return task.ID == id && task.Type == "local_agent" && task.Holds }) {
			t.Fatalf("state tasks %+v lack %s", tasks, id)
		}
	}

	if _, err := s.Prompt(context.Background(), textPrompt(acpmock.PromptFinishAgents), false, nil); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the second turn to end", func() bool { return len(ofKind(items(t, s), KindTurnEnd)) > 1 && len(s.State().Tasks) == 0 })
	ended := map[string]string{}
	reads := map[string]string{}
	for _, it := range ofKind(items(t, s), KindToolCall) {
		if c := it.ToolCall; c.Task != nil {
			ended[c.Task.ID] = c.Task.Status
		} else if strings.HasSuffix(c.ID, "-read") {
			reads[c.ParentID] = c.Status
		}
	}
	for _, id := range acpmock.BackgroundAgentIDs {
		if ended[id] != "completed" || reads[id+"-call"] != "completed" {
			t.Fatalf("%s ended %q, its read %q", id, ended[id], reads[id+"-call"])
		}
	}
	if got := messageText(items(t, s), "assistant"); !strings.Contains(got, "Report from "+acpmock.BackgroundAgentIDs[1]+".") {
		t.Fatalf("assistant text %q", got)
	}
}
