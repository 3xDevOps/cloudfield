package acphost

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/cloudfield-ai/cloudfield/internal/acpkeeper"
)

// A prompt that starts a new Claude Code conversation in place is reported
// when it is sent, even when the agent fails it or it is steered into a
// running turn, and after a steered one at every later turn's end, since the
// agent may answer the steer only in the next turn; the log tells how each
// prompt turn ended but not an autonomous one, whose end is the host's guess.
func TestAClearIsReportedAndTheLogTellsHowAPromptTurnEnded(t *testing.T) {
	shortenWaits(t, 100*time.Millisecond, 15*time.Minute)
	m := newMockAgent(t, loadFixture(t, "claude"))
	release, clearRelease, steerRelease := make(chan struct{}), make(chan struct{}), make(chan struct{})
	m.onPrompt = func(_ *mockAgent, call promptCall) (any, *acp.RequestError) {
		switch prompt := string(call.params.Prompt); {
		case strings.Contains(prompt, "/clear"):
			<-clearRelease
			return nil, acp.NewInternalError(nil)
		case strings.Contains(prompt, "hold"):
			<-release
		}
		return map[string]any{"stopReason": "end_turn"}, nil
	}
	var steerFails atomic.Bool
	m.onSteer = func(*mockAgent, json.RawMessage) (any, *acp.RequestError) {
		<-steerRelease
		if steerFails.Load() {
			return nil, acp.NewInternalError(nil)
		}
		return map[string]any{"outcome": OutcomeInjected}, nil
	}
	var cleared atomic.Int32
	s, rec := startMock(t, m, Config{ClaudeCode: true, LogPath: t.TempDir() + "/run.items.jsonl", OnCleared: func() { cleared.Add(1) }})
	last := func() string {
		states := rec.snapshot()
		if len(states) == 0 {
			return ""
		}
		return states[len(states)-1]
	}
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

	m.openTool("bg")
	waitFor(t, "the autonomous turn", func() bool { return last() == "working:autonomous" })
	steered := make(chan error, 1)
	go func() {
		_, err := s.Prompt(context.Background(), textPrompt("/new"), true, nil)
		steered <- err
	}()
	waitFor(t, "the clear steered into the autonomous turn reported while the agent holds the steer", func() bool { return cleared.Load() == 1 })
	m.update(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "bg", "status": "completed"})
	waitFor(t, "the clear reported again at the autonomous turn's end, before the steer is answered", func() bool { return cleared.Load() == 2 })
	waitFor(t, "the autonomous turn's end", func() bool { return strings.HasPrefix(last(), "idle:") })
	close(steerRelease)
	if err := <-steered; err != nil {
		t.Fatalf("/new steered into the autonomous turn: %v", err)
	}
	if reason, ok := s.TurnStop(2); ok {
		t.Fatalf("the autonomous turn stopped with %q, want no answer", reason)
	}

	go func() { _, _ = s.Prompt(context.Background(), textPrompt("/clear"), false, nil) }()
	waitFor(t, "the clear reported while the agent holds its answer", func() bool { return cleared.Load() == 3 })
	close(clearRelease)
	waitFor(t, "the clear reported at the failed turn's end, as at every turn's end after a steered one", func() bool { return cleared.Load() == 4 })
	waitFor(t, "the failed turn's end", func() bool { return !s.State().TurnInFlight })

	go func() { _, _ = s.Prompt(context.Background(), textPrompt("hold"), false, nil) }()
	waitFor(t, "the held turn", func() bool { return s.State().TurnInFlight })
	steerFails.Store(true)
	if _, err := s.Prompt(context.Background(), textPrompt("/new"), true, nil); err == nil {
		t.Fatal("the failed steer of /new was not returned")
	}
	waitFor(t, "the steered clear reported though its steer failed", func() bool { return cleared.Load() == 5 })
	close(release)
	waitFor(t, "the clear reported at the held turn's end", func() bool { return cleared.Load() == 6 })
	waitFor(t, "the held turn's end", func() bool { return !s.State().TurnInFlight })

	if _, err := s.Prompt(context.Background(), textPrompt("go"), false, nil); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the clear reported at a later ordinary turn's end", func() bool { return cleared.Load() == 7 })
	waitFor(t, "the last turn's end", func() bool { return !s.State().TurnInFlight })
}

// An ordinary prompt reset is reported when sent and leaves later turns
// alone.
func TestAPromptedClearIsReportedOnce(t *testing.T) {
	m := newMockAgent(t, loadFixture(t, "claude"))
	var cleared atomic.Int32
	s, rec := startMock(t, m, Config{ClaudeCode: true, LogPath: t.TempDir() + "/run.items.jsonl", OnCleared: func() { cleared.Add(1) }})
	for _, prompt := range []string{"/clear", "go"} {
		if _, err := s.Prompt(context.Background(), textPrompt(prompt), false, nil); err != nil {
			t.Fatal(err)
		}
		waitFor(t, prompt+"'s end", func() bool { return !s.State().TurnInFlight })
	}
	rec.waitStates(t, "working:prompt", "idle:end_turn", "working:prompt", "idle:end_turn")
	if n := cleared.Load(); n != 1 {
		t.Fatalf("%d clears reported, want 1", n)
	}
}

// A session opened on a log whose last item has turn 0, as after a switch
// from Standard, numbers its turns from 1 again: the earlier opening's turn 1
// must not answer how its own turn 1 ended.
func TestTurnStopOfASessionOpenedAgainIsOfItsOwnTurn(t *testing.T) {
	path := t.TempDir() + "/run.items.jsonl"
	l, err := OpenLog(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range []Item{
		{Kind: KindTurnStart, Turn: 1},
		{Kind: KindTurnEnd, Turn: 1, StopReason: "end_turn"},
		{Kind: KindNotice, Notice: &Notice{Title: "Switched from Standard"}},
	} {
		if err := l.Append(&it); err != nil {
			t.Fatal(err)
		}
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	m := newMockAgent(t, loadFixture(t, "claude"))
	release := make(chan struct{})
	m.onPrompt = func(*mockAgent, promptCall) (any, *acp.RequestError) {
		<-release
		return map[string]any{"stopReason": "cancelled"}, nil
	}
	s, _ := startMock(t, m, Config{ClaudeCode: true, LogPath: path})
	go func() { _, _ = s.Prompt(context.Background(), textPrompt("go"), false, nil) }()
	waitFor(t, "turn 1 of the second opening", func() bool { return s.State().TurnInFlight })
	if reason, ok := s.TurnStop(1); ok {
		t.Fatalf("turn 1 of the second opening, still running, stopped with %q", reason)
	}
	close(release)
	waitFor(t, "turn 1 of the second opening ended as cancelled", func() bool {
		reason, ok := s.TurnStop(1)
		return ok && reason == "cancelled"
	})
}

// An adopted prompt turn may carry a reset steered into it before the
// adoption, which this session never saw, so its end reports one. A report
// at its start would let a read made later in the turn settle.
func TestAnAdoptedTurnsEndReportsAClear(t *testing.T) {
	m := newMockAgent(t, loadFixture(t, "claude"))
	release := make(chan struct{})
	m.onAdopt = func(*mockAgent) (any, *acp.RequestError) {
		<-release
		return map[string]any{"stopReason": "end_turn"}, nil
	}
	var cleared atomic.Int32
	s, rec := startMock(t, m, Config{ClaudeCode: true, LogPath: adoptLog(t), OnCleared: func() { cleared.Add(1) }, Adopt: &Adoption{
		Initialize: m.fix.Initialize, Session: m.fix.SessionNew, SessionID: m.sessionID(), PromptTurn: 2,
	}})
	waitFor(t, "the adopted prompt", func() bool { return m.called(acpkeeper.AdoptMethod) })
	m.openTool("t1")
	waitFor(t, "the tool call's activity, queued after any report made before it", func() bool {
		rec.mu.Lock()
		defer rec.mu.Unlock()
		return len(rec.activity) > 0
	})
	if n := cleared.Load(); n != 0 {
		t.Fatalf("%d clears reported while the adopted turn runs, want 0", n)
	}
	close(release)
	waitFor(t, "the adopted turn's end", func() bool { reason, ok := s.TurnStop(2); return ok && reason == "end_turn" })
	waitFor(t, "the clear reported", func() bool { return cleared.Load() == 1 })
}
