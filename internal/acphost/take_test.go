package acphost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"
)

// takeHooks records each Take and GiveBack in the agent's own log, so the
// log shows each next to the writes the agent received, and refuses those
// refused names. Each Confirm goes to a.confirmed.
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
	return Config{Take: hook("take"), GiveBack: hook("give back"), Confirm: func(tag string) {
		a.mu.Lock()
		a.confirmed = append(a.confirmed, tag)
		a.mu.Unlock()
	}}
}

// awaitConfirmed waits until the writes of exactly want, in order, were
// confirmed.
func (a *steerQueuedAgent) awaitConfirmed(t *testing.T, want ...string) {
	t.Helper()
	waitFor(t, fmt.Sprintf("the writes of %q confirmed", want), func() bool {
		a.mu.Lock()
		defer a.mu.Unlock()
		return slices.Equal(a.confirmed, want)
	})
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
	a.awaitConfirmed(t, "b", "a", "c")
}

// A message taken at a turn's end is confirmed only once its prompt is
// written to the agent, not while the prompt is still being built.
func TestATakenMessageIsConfirmedOnlyOnceWritten(t *testing.T) {
	t.Parallel()
	a := newSteerQueuedAgent(t, loadFixture(t, "claude"), injected)
	s, _ := startMock(t, a.mockAgent, takeHooks(a, nil))
	if _, err := s.Prompt(context.Background(), textPrompt("first"), false, nil); err != nil {
		t.Fatal(err)
	}
	a.await(t, "prompt first")
	building, built := make(chan struct{}), make(chan struct{})
	rebuild := func(_ context.Context, blocks []acp.ContentBlock) ([]acp.ContentBlock, func()) {
		close(building)
		<-built
		return blocks, func() {}
	}
	if r, err := s.Prompt(WithRebuild(WithTag(context.Background(), "r"), rebuild), textPrompt("r"), false, nil); err != nil || r.Outcome != OutcomeQueued {
		t.Fatalf("queue r: %+v %v", r, err)
	}
	close(a.release)
	<-building
	a.await(t, "prompt first", "take r")
	a.mu.Lock()
	early := slices.Clone(a.confirmed)
	a.mu.Unlock()
	if len(early) != 0 {
		t.Fatalf("confirmed %q before the prompt was written", early)
	}
	close(built)
	a.await(t, "prompt first", "take r", "prompt r")
	a.awaitConfirmed(t, "r")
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

// A person's message queued behind an autonomous turn is taken when that
// turn ends; one whose take is refused reaches no agent and its sender is
// told.
func TestAMessageQueuedBehindAnAutonomousTurnIsTakenAtItsEnd(t *testing.T) {
	m := workflowAgent(t)
	s, rec := startMock(t, m, Config{ClaudeCode: true, Take: func(string) error { return ErrNotTaken }})
	if _, err := s.Prompt(context.Background(), textPrompt("go"), false, nil); err != nil {
		t.Fatal(err)
	}
	rec.waitStates(t, "working:prompt", "working:background")
	m.chunk("finished")
	waitFor(t, "autonomous turn", func() bool { return s.State().TurnInFlight })
	told := make(chan error, 1)
	if r, err := s.Prompt(WithTag(context.Background(), "later"), textPrompt("later"), false, func(_ bool, err error) { told <- err }); err != nil || r.Outcome != OutcomeQueued {
		t.Fatalf("Prompt = %+v, %v, want queued", r, err)
	}
	m.workflowDone()
	m.marker()
	select {
	case err := <-told:
		if !errors.Is(err, ErrNotTaken) {
			t.Fatalf("the sender was told %v, want ErrNotTaken", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the sender was never told")
	}
	rec.waitFinished(t)
	if m.prompts() != 1 {
		t.Fatalf("the agent got %d prompts, want the first alone", m.prompts())
	}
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
		steerErr := <-steered
		if refuse {
			if !errors.Is(steerErr, ErrNotTaken) {
				t.Fatalf("SteerQueued with the give-back refused = %v, want ErrNotTaken", steerErr)
			}
			if err := reports["a"].next(t); !errors.Is(err, ErrNotTaken) {
				t.Fatalf("a reported %v, want ErrNotTaken", err)
			}
			a.await(t, "prompt first", "take a", "steer a", "give back a")
			a.mu.Lock()
			confirmed := slices.Clone(a.confirmed)
			a.mu.Unlock()
			if len(confirmed) != 0 {
				t.Fatalf("confirmed %q, a steer the agent did not get", confirmed)
			}
			continue
		}
		if steerErr != nil {
			t.Fatal(steerErr)
		}
		if err := reports["a"].next(t); err != nil {
			t.Fatal(err)
		}
		rec.waitIdle(t)
		a.await(t, "prompt first", "take a", "steer a", "give back a", "take a", "prompt a")
	}
}
