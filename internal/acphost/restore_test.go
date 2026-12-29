package acphost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	acp "github.com/coder/acp-go-sdk"
)

func TestSessionSystemPromptNegotiation(t *testing.T) {
	for _, tc := range []struct {
		name, capability, prompt string
		supported, held          bool
	}{
		{"new", `{}`, "rules", true, false},
		{"held restore", `{"mode":{"override":{}}}`, "rules", true, true},
		{"no instructions", `{}`, "", true, false},
		{"null", `null`, "rules", false, false},
		{"false", `false`, "rules", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fix := loadFixture(t, "claude")
			fix.Initialize = json.RawMessage(`{"protocolVersion":1,"agentCapabilities":{"loadSession":true,"sessionCapabilities":{"resume":{},"systemPrompt":` + tc.capability + `}}}`)
			m := newMockAgent(t, fix)
			cfg := Config{SystemPrompt: tc.prompt}
			methods := []string{acp.AgentMethodSessionNew}
			if tc.held {
				cfg.Hold, cfg.Initialized, cfg.SystemPrompt = true, fix.Initialize, "stale"
				cfg.SessionID, cfg.ReplaceLost, cfg.ClaudeCode = "recorded", true, true
				m.resume = func() *acp.RequestError { return &acp.RequestError{Code: -32603, Message: "lost"} }
				m.load = m.resume
				methods = append(methods, acp.AgentMethodSessionResume, acp.AgentMethodSessionLoad)
			}
			s, _ := startMock(t, m, cfg)
			if s.Info().SystemPrompt != tc.supported {
				t.Fatalf("systemPrompt %s: support = %v", tc.capability, s.Info().SystemPrompt)
			}
			if tc.held {
				if err := s.Open(t.Context(), tc.prompt, nil, nil); err != nil {
					t.Fatal(err)
				}
			}
			for _, method := range methods {
				m.mu.Lock()
				raw := m.received[method]
				m.mu.Unlock()
				var params map[string]any
				if err := json.Unmarshal(raw, &params); err != nil {
					t.Fatalf("%s params %q: %v", method, raw, err)
				}
				meta, _ := params["_meta"].(map[string]any)
				if tc.held && (meta["claudeCode"] == nil || (method != acp.AgentMethodSessionNew) != (params["sessionId"] == "recorded")) {
					t.Fatalf("%s lost metadata or sent the wrong sessionId: %s", method, raw)
				}
				prompt, sent := params["systemPrompt"]
				legacy, appended := meta["systemPrompt"]
				if sent != (tc.supported && tc.prompt != "") || appended != (!tc.supported && tc.prompt != "") {
					t.Fatalf("%s sent instructions in the wrong place: %s", method, raw)
				}
				if sent && !reflect.DeepEqual(prompt, map[string]any{
					"mode": "append", "content": []any{map[string]any{"type": "text", "text": tc.prompt}},
				}) {
					t.Fatalf("%s systemPrompt = %v", method, prompt)
				}
				if appended && !reflect.DeepEqual(legacy, map[string]any{"append": tc.prompt}) {
					t.Fatalf("%s _meta.systemPrompt = %v", method, legacy)
				}
			}
		})
	}
}

func TestAnOpenWithARecordedConversationNeverStartsANewOne(t *testing.T) {
	for _, tc := range []struct {
		name         string
		resume, load string
		want         string
	}{
		{"resume and load fail", "resume broke", "load broke", "load broke"},
		{"the agent has no such session", "Session not found", "Session not found", "Session not found"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newMockAgent(t, loadFixture(t, "codex"))
			m.resume = func() *acp.RequestError { return &acp.RequestError{Code: -32603, Message: tc.resume} }
			m.load = func() *acp.RequestError { return &acp.RequestError{Code: -32603, Message: tc.load} }
			path := filepath.Join(t.TempDir(), "run.items.jsonl")
			r, w := m.pipes()
			_, err := Start(context.Background(), r, w, Config{LogPath: path, Cwd: "/workspace", SessionID: "recorded", Logger: discard})
			var lost *RestoreError
			if !errors.As(err, &lost) || lost.SessionID != "recorded" || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Start = %v, want a RestoreError for the recorded conversation with the agent's %q", err, tc.want)
			}
			if !strings.HasPrefix(err.Error(), "restore conversation recorded: ") {
				t.Fatalf("Start = %q, want it to name the conversation first", err)
			}
			if !m.called(acp.AgentMethodSessionResume) || !m.called(acp.AgentMethodSessionLoad) || m.called(acp.AgentMethodSessionNew) {
				t.Fatalf("the agent was asked %v, want session/resume and session/load and never session/new", m.methods)
			}
			log, err := OpenLogReadOnly(path)
			if err != nil {
				t.Fatal(err)
			}
			defer log.Close() //nolint:errcheck // read only
			if n := log.Len(); n != 0 {
				t.Fatalf("the failed restore recorded %d items, want none", n)
			}
		})
	}
}

// neitherRestore is fix as an agent that declares neither session/resume
// nor session/load gives it.
func neitherRestore(fix fixture) fixture {
	fix.Initialize = bytes.Replace(fix.Initialize, []byte(`"loadSession": true`), []byte(`"loadSession": false`), 1)
	fix.Initialize = bytes.Replace(fix.Initialize, []byte(`"resume": {}`), []byte(`"list": {}`), 1)
	return fix
}

func TestTheAutomaticCaseIsDecidedAtInitialize(t *testing.T) {
	m := newMockAgent(t, neitherRestore(loadFixture(t, "claude")))
	// An agent that declared a way to restore and failed would end the open.
	m.resume = func() *acp.RequestError { return &acp.RequestError{Code: -32603, Message: "never asked"} }
	m.load = m.resume
	s, _ := startMock(t, m, Config{SessionID: "recorded"})
	if info := s.Info(); info.Resume || info.LoadSession {
		t.Fatalf("the agent declared %+v, want neither way to restore", info)
	}
	if m.called(acp.AgentMethodSessionResume) || m.called(acp.AgentMethodSessionLoad) || !m.called(acp.AgentMethodSessionNew) {
		t.Fatalf("the agent was asked %v, want session/new alone", m.methods)
	}
	if s.SessionID() == "recorded" || s.SessionID() != m.sessionID() {
		t.Fatalf("the session is %q, want the new one %q", s.SessionID(), m.sessionID())
	}
	its := items(t, s)
	notices := ofKind(its, KindNotice)
	if resets := ofKind(its, KindReset); len(resets) != 1 || len(notices) != 1 || !strings.Contains(notices[0].Notice.Description, "neither session/resume nor session/load") {
		t.Fatalf("%d resets and notices %+v, want one reset and a notice that names why", len(resets), notices)
	}
}

func TestTheStateKeepsTheMainAgentsPlanUntilANewConversation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "run.items.jsonl")
	first := newMockAgent(t, loadFixture(t, "claude"))
	first.onPrompt = func(m *mockAgent, _ promptCall) (any, *acp.RequestError) {
		entries := make([]any, 300)
		for i := range entries {
			entries[i] = map[string]any{"content": strings.Repeat("x", 1000), "priority": "high", "status": "in_progress"}
		}
		m.update(map[string]any{"sessionUpdate": "plan", "entries": entries})
		m.update(map[string]any{"sessionUpdate": "plan", "entries": []any{map[string]any{"content": "sub", "status": "pending"}},
			"_meta": map[string]any{"claudeCode": map[string]any{"parentToolUseId": "task-1"}}})
		return map[string]any{"stopReason": "end_turn"}, nil
	}
	s, rec := startMock(t, first, Config{LogPath: path})
	if _, err := s.Prompt(context.Background(), textPrompt("plan"), false, nil); err != nil {
		t.Fatal(err)
	}
	rec.waitIdle(t)
	logged := ofKind(items(t, s), KindPlan)[0].Plan
	if plan := s.State().Plan; len(plan) != 256 || len(plan[0].Content) != 256 || !slices.Equal(plan, logged) {
		t.Fatalf("state plan has %d entries, want the main agent's plan cut to 256 entries of 256 bytes as logged", len(plan))
	}
	end := func(s *Session, m *mockAgent) {
		_ = s.Close()
		_ = m.stdout.Close()
		<-s.Done()
	}
	end(s, first)
	reopen := func(sessionID bool) []PlanEntry {
		m := newMockAgent(t, loadFixture(t, "claude"))
		cfg := Config{LogPath: path}
		if sessionID {
			cfg.SessionID = m.sessionID()
		}
		s, _ := startMock(t, m, cfg)
		defer end(s, m)
		return s.State().Plan
	}
	if plan := reopen(true); !slices.Equal(plan, logged) {
		t.Fatalf("resumed state plan has %d entries, want the logged plan", len(plan))
	}
	if plan := reopen(false); plan != nil {
		t.Fatalf("a new conversation's state plan has %d entries, want none", len(plan))
	}
	if plan := reopen(true); plan != nil {
		t.Fatalf("state plan after resuming the new conversation has %d entries, want none", len(plan))
	}
}

func TestAReopenedSessionTakesTheAgentsNextPlanAgainstTheRestoredOne(t *testing.T) {
	path := filepath.Join(t.TempDir(), "run.items.jsonl")
	list := []any{map[string]any{"content": "a", "status": "in_progress"}}
	run := func(sessionID bool, entries []any) []PlanEntry {
		m := newMockAgent(t, loadFixture(t, "claude"))
		m.onPrompt = func(m *mockAgent, _ promptCall) (any, *acp.RequestError) {
			m.update(map[string]any{"sessionUpdate": "plan", "entries": entries})
			return map[string]any{"stopReason": "end_turn"}, nil
		}
		cfg := Config{LogPath: path}
		if sessionID {
			cfg.SessionID = m.sessionID()
		}
		s, rec := startMock(t, m, cfg)
		if _, err := s.Prompt(context.Background(), textPrompt("plan"), false, nil); err != nil {
			t.Fatal(err)
		}
		rec.waitIdle(t)
		plan := s.State().Plan
		_ = s.Close()
		_ = m.stdout.Close()
		<-s.Done()
		return plan
	}
	if plan := run(false, list); len(plan) != 1 {
		t.Fatalf("state plan has %d entries, want 1", len(plan))
	}
	if plan := run(true, []any{}); len(plan) != 0 {
		t.Fatalf("state plan has %d entries after the resumed agent emptied its list, want none", len(plan))
	}
	if plan := run(true, list); len(plan) != 1 {
		t.Fatalf("state plan has %d entries, want 1", len(plan))
	}
	if plan := run(false, list); len(plan) != 1 {
		t.Fatalf("a new conversation's state plan has %d entries after the agent sent the earlier list again, want 1", len(plan))
	}
}

func TestANewSessionAfterAnEarlierOnesTurnStartsANewEpoch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "run.items.jsonl")
	first := newMockAgent(t, loadFixture(t, "codex"))
	s, rec := startMock(t, first, Config{LogPath: path})
	if resets := ofKind(items(t, s), KindReset); len(resets) != 0 {
		t.Fatalf("a first session recorded %d resets, want none", len(resets))
	}
	if _, err := s.Prompt(context.Background(), textPrompt("ping"), false, nil); err != nil {
		t.Fatal(err)
	}
	rec.waitIdle(t)
	_ = s.Close()
	_ = first.stdout.Close()
	<-s.Done()

	next, _ := startMock(t, newMockAgent(t, loadFixture(t, "codex")), Config{LogPath: path})
	resets := ofKind(items(t, next), KindReset)
	if len(resets) != 1 || resets[0].Epoch != 1 || Answered(next.Log()) {
		t.Fatalf("resets %+v and an answered turn %t, want one reset that opens epoch 1 with no answered turn", resets, Answered(next.Log()))
	}
}
