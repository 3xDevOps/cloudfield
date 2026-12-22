package acphost

import (
	"context"
	"slices"
	"sync"
	"testing"

	acp "github.com/coder/acp-go-sdk"
)

// Claude's adapter puts Claude Code's rate_limit_info on a usage_update. A
// session/load replay repeats old ones, which say nothing about now.
func TestOnUsageCreditsReportsClaudesRateLimit(t *testing.T) {
	limit := func(info map[string]any) map[string]any {
		return map[string]any{"sessionUpdate": "usage_update", "used": 1, "size": 100, "_meta": map[string]any{"_claude/rateLimit": info}}
	}
	m := newMockAgent(t, loadFixture(t, "codex"))
	m.resume = func() *acp.RequestError { return &acp.RequestError{Code: -32603, Message: "Internal error"} }
	m.load = func() *acp.RequestError {
		m.update(limit(map[string]any{"status": "rejected", "isUsingOverage": true}))
		return nil
	}
	m.onPrompt = func(m *mockAgent, _ promptCall) (any, *acp.RequestError) {
		m.update(limit(map[string]any{"status": "rejected", "overageStatus": "allowed", "isUsingOverage": true}))
		m.update(map[string]any{"sessionUpdate": "usage_update", "used": 2, "size": 100})
		m.update(limit(map[string]any{"status": "allowed", "isUsingOverage": false}))
		return map[string]any{"stopReason": "end_turn"}, nil
	}
	var mu sync.Mutex
	var got []bool
	s, rec := startMock(t, m, Config{SessionID: m.sessionID(), OnUsageCredits: func(using bool) {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, using)
	}})
	if !m.called(acp.AgentMethodSessionLoad) {
		t.Fatalf("methods %v, want a session/load replay", m.methods)
	}
	rec.waitIdle(t)
	if _, err := s.Prompt(context.Background(), textPrompt("work"), false, nil); err != nil {
		t.Fatal(err)
	}
	rec.waitIdle(t)
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(got, []bool{true, false}) {
		t.Fatalf("reports = %v; want true, then false", got)
	}
}
