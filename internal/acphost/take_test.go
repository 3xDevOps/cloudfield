package acphost

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	acp "github.com/coder/acp-go-sdk"
)

// takeHooks records each Take and GiveBack in the agent's own log, so the
// log shows each next to the writes the agent received, and refuses those
// refused names.
func takeHooks(a *steerQueuedAgent, refused map[string]bool) Config {
	hook := func(how string) func(string) error {
		return func(tag string) error {
			a.mu.Lock()
			a.took = append(a.took, how+" "+tag)
			a.mu.Unlock()
			if refused[how+" "+tag] {
				return ErrNotTaken
			}
			return nil
		}
	}
	return Config{Take: hook("take"), GiveBack: hook("give back")}
}

// A person's message reaches the agent only right after its take: at a
// turn's end, in a steer and in a turn it starts; the server's own prompt
// is not taken.
func TestEveryTaggedPromptIsTakenRightBeforeTheAgentGetsIt(t *testing.T) {
	t.Parallel()
	a := newSteerQueuedAgent(t, loadFixture(t, "claude"), injected)
	s, rec := startMock(t, a.mockAgent, takeHooks(a, nil))
	reports := queueBehindFirst(t, s, a, "a", "b")
	if r, err := s.SteerQueued(context.Background(), "b"); err != nil || r.Outcome != OutcomeInjected {
		t.Fatalf("SteerQueued = %+v, %v", r, err)
	}
	close(a.release)
	if err := reports["a"].next(t); err != nil {
		t.Fatal(err)
	}
	rec.waitIdle(t)
	if _, err := s.Prompt(WithTag(context.Background(), "c"), textPrompt("c"), false, nil); err != nil {
		t.Fatal(err)
	}
	a.await(t, "prompt first", "take b", "steer b", "take a", "prompt a", "take c", "prompt c")
}

// A person's message whose take is refused, as once protection cancelled
// it, reaches no agent, wherever it was handed over; its sender is told.
func TestAMessageNotTakenReachesNoAgent(t *testing.T) {
	t.Parallel()
	a := newSteerQueuedAgent(t, loadFixture(t, "claude"), injected)
	s, rec := startMock(t, a.mockAgent, takeHooks(a, map[string]bool{"take a": true, "take c": true, "take d": true}))
	reports := queueBehindFirst(t, s, a, "a", "b", "d")
	if _, err := s.SteerQueued(context.Background(), "d"); !errors.Is(err, ErrNotTaken) {
		t.Fatalf("SteerQueued of a message not taken = %v, want ErrNotTaken", err)
	}
	if err := reports["d"].next(t); !errors.Is(err, ErrNotTaken) {
		t.Fatalf("d reported %v, want ErrNotTaken", err)
	}
	close(a.release)
	if err := reports["a"].next(t); !errors.Is(err, ErrNotTaken) {
		t.Fatalf("a reported %v, want ErrNotTaken", err)
	}
	if err := reports["b"].next(t); err != nil {
		t.Fatalf("b reported %v", err)
	}
	rec.waitIdle(t)
	if _, err := s.Prompt(WithTag(context.Background(), "c"), textPrompt("c"), false, nil); !errors.Is(err, ErrNotTaken) {
		t.Fatalf("Prompt of a message not taken = %v, want ErrNotTaken", err)
	}
	a.await(t, "prompt first", "take d", "take a", "take b", "prompt b", "take c")
}

// A steer the agent answers promptRequired did not reach it: the message
// waits again before it is handed over anew, and a give-back that is
// refused, as once the session is protected, sends it nowhere.
func TestASteerTheAgentDidNotGetIsGivenBackBeforeItIsHandedOverAgain(t *testing.T) {
	t.Parallel()
	for _, refuse := range []bool{false, true} {
		answer := make(chan struct{})
		a := newSteerQueuedAgent(t, loadFixture(t, "claude"), func(*mockAgent, json.RawMessage) (any, *acp.RequestError) {
			<-answer
			return map[string]any{"outcome": "promptRequired"}, nil
		})
		s, rec := startMock(t, a.mockAgent, takeHooks(a, map[string]bool{"give back a": refuse}))
		reports := queueBehindFirst(t, s, a, "a")
		steered := make(chan error, 1)
		go func() {
			_, err := s.SteerQueued(context.Background(), "a")
			steered <- err
		}()
		a.await(t, "prompt first", "take a", "steer a")
		close(a.release)
		rec.waitIdle(t)
		close(answer)
		err := <-steered
		if refuse {
			if !errors.Is(err, ErrNotTaken) {
				t.Fatalf("SteerQueued with the give-back refused = %v, want ErrNotTaken", err)
			}
			if err := reports["a"].next(t); !errors.Is(err, ErrNotTaken) {
				t.Fatalf("a reported %v, want ErrNotTaken", err)
			}
			a.await(t, "prompt first", "take a", "steer a", "give back a")
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := reports["a"].next(t); err != nil {
			t.Fatal(err)
		}
		rec.waitIdle(t)
		a.await(t, "prompt first", "take a", "steer a", "give back a", "take a", "prompt a")
	}
}
