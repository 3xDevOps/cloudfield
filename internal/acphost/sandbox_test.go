package acphost

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"testing"

	acp "github.com/coder/acp-go-sdk"
)

func TestClaudeOptionsAreSentOnEverySession(t *testing.T) {
	failed := &acp.RequestError{Code: -32603, Message: "Internal error"}
	options := map[string]any{"tools": []string{}, "settingSources": []string{"project"}, "strictMcpConfig": true,
		"settings": map[string]any{"autoMemoryEnabled": false}}
	const want = `{"settingSources":["project"],"settings":{"autoMemoryEnabled":false},"strictMcpConfig":true,"tools":[]}`
	for _, tc := range []struct {
		name   string
		cfg    Config
		fail   bool
		method string
	}{
		{"new", Config{}, false, acp.AgentMethodSessionNew},
		{"resume", Config{SessionID: "s1"}, false, acp.AgentMethodSessionResume},
		{"load", Config{SessionID: "s1"}, true, acp.AgentMethodSessionLoad},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newMockAgent(t, loadFixture(t, "claude"))
			if tc.fail {
				m.resume = func() *acp.RequestError { return failed }
			}
			cfg := tc.cfg
			cfg.ClaudeOptions = options
			startMock(t, m, cfg)
			m.mu.Lock()
			raw := m.received[tc.method]
			m.mu.Unlock()
			var params struct {
				Meta struct {
					ClaudeCode struct {
						Options json.RawMessage `json:"options"`
					} `json:"claudeCode"`
				} `json:"_meta"`
			}
			if err := json.Unmarshal(raw, &params); err != nil {
				t.Fatalf("%s params %q: %v", tc.method, raw, err)
			}
			if got := string(params.Meta.ClaudeCode.Options); got != want {
				t.Fatalf("%s _meta.claudeCode.options = %s, want %s", tc.method, got, want)
			}
		})
	}
}

// codex-acp 2.13.0 asks Codex's request_user_input as a form elicitation
// with _meta.codex.autoResolutionMs (buildUserInputRequest); an accepted
// form's values are the answers Codex's tool returns to the model.
func TestCodexRequestUserInputIsRefused(t *testing.T) {
	const refusal = "Cloudfield answers no question here; ask in your reply instead."
	m := newMockAgent(t, loadFixture(t, "codex"))
	got := make(chan string, 2)
	m.onPrompt = func(m *mockAgent, call promptCall) (any, *acp.RequestError) {
		ask(t, m, call.ctx, got, map[string]any{
			"sessionId": m.sessionID(), "toolCallId": "call-1", "mode": "form", "message": "Codex needs your input to continue.",
			"requestedSchema": map[string]any{"type": "object", "properties": map[string]any{
				"question_0": question("Which environment?", "Staging", "Preview"), "question_1": question("Deploy now?"),
			}},
			"_meta": map[string]any{"codex": map[string]any{"autoResolutionMs": nil}},
		})
		ask(t, m, call.ctx, got, map[string]any{"sessionId": m.sessionID(), "mode": "form", "message": "Which branch?",
			"requestedSchema": map[string]any{"type": "object", "properties": map[string]any{"branch": question("Branch")}}})
		return map[string]any{"stopReason": "end_turn"}, nil
	}
	s, rec := startMock(t, m, Config{QuestionRefusal: refusal})
	if _, err := s.Prompt(context.Background(), textPrompt("ship it"), false, nil); err != nil {
		t.Fatal(err)
	}
	if res := receive(t, got); res != `{"action":"accept","content":{"question_0":"`+refusal+`","question_1":"`+refusal+`"}}` {
		t.Fatalf("request_user_input was answered %s", res)
	}
	answerPlainQuestion(t, s, rec, got)
	rec.waitIdle(t)
	if reqs := ofKind(items(t, s), KindRequest); len(reqs) == 0 || slices.ContainsFunc(reqs, func(it Item) bool { return it.Request.Title != "Which branch?" }) {
		t.Fatalf("requests %+v, want only the plain question", reqs)
	}
}

// TestTitleNamesEachSessionBeforeItsFirstPrompt: a Title names a new,
// resumed or loaded session with session/set_title before its first prompt.
func TestTitleNamesEachSessionBeforeItsFirstPrompt(t *testing.T) {
	for _, tc := range []struct {
		name     string
		cfg      Config
		noResume bool
		want     []string
	}{
		{"new", Config{Title: "Assistant"}, false, []string{acp.AgentMethodSessionNew, methodSessionSetTitle, acp.AgentMethodSessionPrompt}},
		{"resumed", Config{Title: "Assistant", SessionID: "s1"}, false, []string{acp.AgentMethodSessionResume, methodSessionSetTitle, acp.AgentMethodSessionPrompt}},
		{"loaded", Config{Title: "Assistant", SessionID: "s1"}, true, []string{acp.AgentMethodSessionResume, acp.AgentMethodSessionLoad, methodSessionSetTitle, acp.AgentMethodSessionPrompt}},
		{"untitled", Config{}, false, []string{acp.AgentMethodSessionNew, acp.AgentMethodSessionPrompt}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newMockAgent(t, loadFixture(t, "codex"))
			if tc.noResume {
				m.resume = func() *acp.RequestError { return acp.NewMethodNotFound(acp.AgentMethodSessionResume) }
			}
			s, rec := startMock(t, m, tc.cfg)
			if _, err := s.Prompt(context.Background(), textPrompt("hello"), false, nil); err != nil {
				t.Fatal(err)
			}
			rec.waitIdle(t)
			m.mu.Lock()
			defer m.mu.Unlock()
			got := slices.DeleteFunc(slices.Clone(m.methods), func(method string) bool { return method == acp.AgentMethodInitialize })
			if !slices.Equal(got, tc.want) {
				t.Fatalf("the agent got %v, want %v", got, tc.want)
			}
			if tc.cfg.Title == "" {
				return
			}
			id := cmp.Or(tc.cfg.SessionID, m.sessionID())
			if params := string(m.received[methodSessionSetTitle]); params != `{"sessionId":"`+id+`","title":"Assistant"}` {
				t.Fatalf("%s params %s", methodSessionSetTitle, params)
			}
		})
	}
}
