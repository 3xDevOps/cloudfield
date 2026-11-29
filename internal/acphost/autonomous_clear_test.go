package acphost

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"
)

// A prompt that starts a new Claude Code conversation in place is reported,
// even when the agent fails it or it is steered into a running turn, and the
// log tells how each prompt turn ended but not an autonomous one, whose end
// is the host's guess.
func TestAClearIsReportedAndTheLogTellsHowAPromptTurnEnded(t *testing.T) {
	shortenWaits(t, 100*time.Millisecond, 15*time.Minute)
	m := newMockAgent(t, loadFixture(t, "claude"))
	release := make(chan struct{})
	m.onPrompt = func(_ *mockAgent, call promptCall) (any, *acp.RequestError) {
		switch prompt := string(call.params.Prompt); {
		case strings.Contains(prompt, "/clear"):
			return nil, acp.NewInternalError(nil)
		case strings.Contains(prompt, "hold"):
			<-release
		}
		return map[string]any{"stopReason": "end_turn"}, nil
	}
	m.onSteer = func(*mockAgent, json.RawMessage) (any, *acp.RequestError) {
		return map[string]any{"outcome": OutcomeInjected}, nil
	}
	var cleared atomic.Int32
	s, rec := startMock(t, m, Config{ClaudeCode: true, LogPath: t.TempDir() + "/run.items.jsonl", OnCleared: func() { cleared.Add(1) }})
	if _, err := s.Prompt(context.Background(), textPrompt("go"), false, nil); err != nil {
		t.Fatal(err)
	}
	rec.waitStates(t, "working:prompt", "idle:end_turn")
	if n := cleared.Load(); n != 0 {
		t.Fatalf("an ordinary prompt reported %d clears", n)
	}
	if reason, ok := s.TurnStop(1); !ok || reason != "end_turn" {
		t.Fatalf("turn 1 stopped with %q, %t, want end_turn", reason, ok)
	}
	if reason, ok := s.TurnStop(2); ok {
		t.Fatalf("a turn not yet started stopped with %q", reason)
	}
	m.chunk("one more thing")
	rec.waitStates(t, "working:prompt", "idle:end_turn", "working:autonomous", "idle:end_turn")
	if reason, ok := s.TurnStop(2); ok {
		t.Fatalf("the autonomous turn stopped with %q, want no answer", reason)
	}
	if _, err := s.Prompt(context.Background(), textPrompt("/clear"), false, nil); err == nil {
		t.Fatal("the agent's failure of /clear was not returned")
	}
	waitFor(t, "the failed clear reported", func() bool { return cleared.Load() == 1 })
	waitFor(t, "the failed turn's end", func() bool { return !s.State().TurnInFlight })
	go func() { _, _ = s.Prompt(context.Background(), textPrompt("hold"), false, nil) }()
	waitFor(t, "the held turn", func() bool { return s.State().TurnInFlight })
	if r, err := s.Prompt(context.Background(), textPrompt("/new"), true, nil); err != nil || r.Outcome != OutcomeInjected {
		t.Fatalf("steered /new: %+v, %v", r, err)
	}
	waitFor(t, "the steered clear reported", func() bool { return cleared.Load() == 2 })
	close(release)
	waitFor(t, "the steered clear reported again at the turn's end", func() bool { return cleared.Load() == 3 })
}
