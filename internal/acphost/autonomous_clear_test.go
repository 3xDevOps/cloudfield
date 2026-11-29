package acphost

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"
)

// A prompt that starts a new Claude Code conversation in place is reported,
// and the log tells how each prompt turn ended but not an autonomous one,
// whose end is the host's guess.
func TestAClearIsReportedAndTheLogTellsHowAPromptTurnEnded(t *testing.T) {
	shortenWaits(t, 100*time.Millisecond, 15*time.Minute)
	m := newMockAgent(t, loadFixture(t, "claude"))
	m.onPrompt = func(*mockAgent, promptCall) (any, *acp.RequestError) {
		return map[string]any{"stopReason": "end_turn"}, nil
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
	if reason, ok := TurnStop(s.Log(), 1); !ok || reason != "end_turn" {
		t.Fatalf("turn 1 stopped with %q, %t, want end_turn", reason, ok)
	}
	if reason, ok := TurnStop(s.Log(), 2); ok {
		t.Fatalf("a turn not yet started stopped with %q", reason)
	}
	m.chunk("one more thing")
	rec.waitStates(t, "working:prompt", "idle:end_turn", "working:autonomous", "idle:end_turn")
	if reason, ok := TurnStop(s.Log(), 2); ok {
		t.Fatalf("the autonomous turn stopped with %q, want no answer", reason)
	}
	if _, err := s.Prompt(context.Background(), textPrompt("/clear"), false, nil); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the clear reported", func() bool { return cleared.Load() == 1 })
}
