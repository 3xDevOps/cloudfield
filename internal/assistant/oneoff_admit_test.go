package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// set changes the host's settings under its lock.
func (h *mockHost) set(f func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	f()
}

func (h *mockHost) removalCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.removals
}

// listHold, once armed, holds the next agent.list until release closes.
type listHold struct {
	armed   atomic.Bool
	entered chan struct{}
	release chan struct{}
}

func newListHold() *listHold {
	return &listHold{entered: make(chan struct{}), release: make(chan struct{})}
}

func (h *listHold) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	if method == protocol.MethodAgentList && h.armed.CompareAndSwap(true, false) {
		close(h.entered)
		select {
		case <-h.release:
		case <-ctx.Done():
		}
	}
	return agentLister{}.Call(ctx, method, params)
}

// heldWorld is a wakeWorld whose agent.list h holds once armed.
func heldWorld(t *testing.T, h *listHold) *queueWorld {
	t.Helper()
	w := newIdleWorld(t)
	w.configure = func(c *Config) {
		c.Wake, c.Caller = true, func(domain.MemberID) tools.Caller { return h }
	}
	w.start()
	return w
}

func TestOneOffInstallsTheAdapterFirst(t *testing.T) {
	w := wakeWorld(t)
	w.host.set(func() { w.host.install = true })
	if res, err := w.svc.RunOneOff(t.Context(), w.member, wakeSpec("hello")); err != nil || res.Ended != OneOffDone {
		t.Fatalf("RunOneOff with an install = %+v, %v; want done", res, err)
	}
}

func TestOneOffLeavesARunningSignInAlone(t *testing.T) {
	w := wakeWorld(t)
	signIn := errors.New("scheduler: a sign-in for the assistant is running (login); finish it first")
	w.host.set(func() { w.host.startErr = signIn })
	before := w.host.removalCount()
	if _, err := w.svc.RunOneOff(t.Context(), w.member, wakeSpec("hello")); !errors.Is(err, signIn) {
		t.Fatalf("RunOneOff during a sign-in = %v, want its refusal", err)
	}
	if after := w.host.removalCount(); after != before {
		t.Fatalf("a one-off that never started removed the containers %d times", after-before)
	}
}

// staleSettings answers the next settings read with the Assistant on.
type staleSettings struct {
	Store
	stale atomic.Bool
}

func (s *staleSettings) AssistantSettings(ctx context.Context, id domain.MemberID) (store.AssistantSettings, error) {
	if s.stale.CompareAndSwap(true, false) {
		return store.AssistantSettings{}, nil
	}
	return s.Store.AssistantSettings(ctx, id)
}

func TestOneOffNeverStartsWithTheAssistantOff(t *testing.T) {
	t.Run("off before the locks", func(t *testing.T) {
		w := newIdleWorld(t)
		settings := &staleSettings{}
		w.wrap = func(st Store) Store { settings.Store = st; return settings }
		w.configure = func(c *Config) { c.Wake = true }
		w.start()
		off := false
		if _, err := w.svc.SetSettings(t.Context(), w.member, protocol.AssistantSettingsParams{UseAssistant: &off}); err != nil {
			t.Fatal(err)
		}
		before := len(w.host.started())
		// Busy is retried, as its caller does at its next tick: the stop
		// Off made may still hold the member's queue.
		var err error
		for deadline := time.Now().Add(5 * time.Second); ; {
			settings.stale.Store(true)
			if _, err = w.svc.RunOneOff(t.Context(), w.member, wakeSpec("hello")); !errors.Is(err, ErrOneOffBusy) || time.Now().After(deadline) {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if !errors.Is(err, ErrOff) {
			t.Fatalf("RunOneOff after Off = %v, want ErrOff", err)
		}
		if len(w.host.started()) != before {
			t.Fatal("RunOneOff after Off started an adapter")
		}
	})
	t.Run("off while it starts", func(t *testing.T) {
		hold := newListHold()
		w := heldWorld(t, hold)
		hold.armed.Store(true)
		before := len(w.host.started())
		done := w.runAsync(t.Context(), wakeSpec("hello"))
		<-hold.entered
		off := false
		turned := make(chan error, 1)
		go func() {
			_, err := w.svc.SetSettings(context.WithoutCancel(t.Context()), w.member, protocol.AssistantSettingsParams{UseAssistant: &off})
			turned <- err
		}()
		// Off stops the held read, or the release lets it go on.
		m := w.svc.member(w.member)
		var turnErr error
		finished := false
	wait:
		for deadline := time.Now().Add(5 * time.Second); ; {
			select {
			case turnErr = <-turned:
				finished = true
				break wait
			default:
			}
			m.mu.Lock()
			blocked := m.sideBlocks != 0
			m.mu.Unlock()
			if blocked {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("Off never began")
			}
			time.Sleep(5 * time.Millisecond)
		}
		close(hold.release)
		if o := w.outcome(done); !errors.Is(o.err, ErrOff) {
			t.Fatalf("RunOneOff during Off = %+v, %v; want ErrOff", o.res, o.err)
		}
		if !finished {
			turnErr = <-turned
		}
		if turnErr != nil {
			t.Fatal(turnErr)
		}
		if len(w.host.started()) != before {
			t.Fatal("a one-off started after Off")
		}
	})
}

func TestAPromptSentBeforeAOneOffStartsGoesFirst(t *testing.T) {
	hold := newListHold()
	w := heldWorld(t, hold)
	hold.armed.Store(true)
	done := w.runAsync(t.Context(), wakeSpec("the wake's prompt"))
	<-hold.entered
	e := w.prompt("mine", "k1")
	if e.State != protocol.AssistantQueueQueued {
		t.Fatalf("a prompt while a one-off starts is %s, want queued", e.State)
	}
	close(hold.release)
	if o := w.outcome(done); !errors.Is(o.err, ErrOneOffBusy) {
		t.Fatalf("RunOneOff with a prompt waiting = %+v, %v; want ErrOneOffBusy", o.res, o.err)
	}
	w.until(e.ID, protocol.AssistantQueueDone)
	sent := w.sent()
	if slices.Contains(sent, "the wake's prompt") || len(slices.DeleteFunc(slices.Clone(sent), func(s string) bool { return s != "mine" })) != 1 {
		t.Fatalf("sent %q, want the member's prompt once and no one-off", sent)
	}
}

func TestAPromptSentAsTheOneOffsAdapterStartsGoesFirst(t *testing.T) {
	w := wakeWorld(t)
	entered, release := make(chan struct{}), make(chan struct{})
	w.host.set(func() {
		w.host.hold = func() {
			close(entered)
			<-release
		}
	})
	var started atomic.Int32
	spec := wakeSpec("the wake's prompt")
	spec.Started = func(string) error {
		started.Add(1)
		return nil
	}
	done := w.runAsync(t.Context(), spec)
	<-entered
	e := w.prompt("mine", "k1")
	if e.State != protocol.AssistantQueueQueued {
		t.Fatalf("a prompt while a one-off starts is %s, want queued", e.State)
	}
	w.host.set(func() { w.host.hold = nil })
	close(release)
	if o := w.outcome(done); !errors.Is(o.err, ErrOneOffBusy) {
		t.Fatalf("RunOneOff with a prompt waiting = %+v, %v; want ErrOneOffBusy", o.res, o.err)
	}
	if started.Load() != 0 {
		t.Fatal("Started ran for a one-off a waiting prompt refused")
	}
	w.until(e.ID, protocol.AssistantQueueDone)
	if sent := w.sent(); len(sent) != 1 || sent[0] != "mine" {
		t.Fatalf("sent %q, want only the member's prompt", sent)
	}
}

func TestStopWhileTheAgentsAreReadEndsTheOneOff(t *testing.T) {
	hold := newListHold()
	w := heldWorld(t, hold)
	hold.armed.Store(true)
	done := w.runAsync(t.Context(), wakeSpec("hello"))
	<-hold.entered
	if err := w.svc.Cancel(t.Context(), w.member); err != nil {
		t.Fatal(err)
	}
	defer close(hold.release)
	o := w.outcome(done)
	if !errors.Is(o.err, errOneOffStopped) {
		t.Fatalf("RunOneOff stopped while the agents were read = %+v, %v; want it stopped", o.res, o.err)
	}
}

func TestOneOffNeverSwitchesAgents(t *testing.T) {
	for _, stored := range []string{"codex", "gemini"} {
		t.Run(stored, func(t *testing.T) {
			w := newIdleWorld(t)
			w.configure = func(c *Config) { c.Wake = true }
			w.boot()
			if err := w.db.PutAssistantSession(t.Context(), &store.AssistantSession{MemberID: w.member, Agent: stored}); err != nil {
				t.Fatal(err)
			}
			if _, err := w.svc.RunOneOff(t.Context(), w.member, wakeSpec("hello")); err == nil || !strings.Contains(err.Error(), stored) {
				t.Fatalf("RunOneOff for a conversation of %s = %v, want it refused", stored, err)
			}
			if len(w.host.started()) != 0 {
				t.Fatal("RunOneOff started another agent")
			}
		})
	}
}

func TestRunOneOffRefusesASpecWithNoMethods(t *testing.T) {
	w := wakeWorld(t)
	spec := wakeSpec("hello")
	spec.Methods = nil
	before := len(w.host.started())
	if _, err := w.svc.RunOneOff(t.Context(), w.member, spec); err == nil {
		t.Fatal("RunOneOff offering no method started")
	}
	if len(w.host.started()) != before {
		t.Fatal("RunOneOff offering no method started an adapter")
	}
}
