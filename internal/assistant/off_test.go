package assistant

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

func useAssistant(w *queueWorld, on bool) {
	w.t.Helper()
	got, err := w.svc.SetSettings(w.t.Context(), w.member, protocol.AssistantSettingsParams{UseAssistant: &on})
	if err != nil || got.UseAssistant != on {
		w.t.Fatalf("turn the assistant %v = %+v, %v", on, got, err)
	}
}

// TestAnAssistantOnButUnusedStartsNothing: a member who never prompted has
// the assistant on, and nothing is started or kept ready for them.
func TestAnAssistantOnButUnusedStartsNothing(t *testing.T) {
	w := newIdleWorld(t)
	w.boot()
	st, err := w.svc.Status(t.Context(), w.member)
	if err != nil || !st.UseAssistant {
		t.Fatalf("status = %+v, %v, want the assistant on", st, err)
	}
	time.Sleep(100 * time.Millisecond)
	if n, p := len(w.host.started()), w.host.preparedCount(); n != 0 || p != 0 {
		t.Fatalf("%d adapters started, %d containers prepared; want none before the first prompt", n, p)
	}
}

// TestAnAssistantOffStartsNothing: with the switch off, a start, a prompt
// and a sign-in are refused with the error naming the setting, nothing is
// started or kept ready, and the choice is stored.
func TestAnAssistantOffStartsNothing(t *testing.T) {
	w := newIdleWorld(t)
	w.boot()
	useAssistant(w, false)
	const want = "the assistant is off: turn on Settings → Assistant → Use the Assistant to use it"
	if _, err := w.svc.Start(t.Context(), w.member, protocol.AssistantStartParams{Agent: "claude"}); !errors.Is(err, ErrOff) || err.Error() != want {
		t.Fatalf("start = %v, want %q", err, want)
	}
	if _, err := w.svc.Prompt(t.Context(), w.member, "run echo one", "k0", nil, Door("")); !errors.Is(err, ErrOff) {
		t.Fatalf("prompt = %v, want ErrOff", err)
	}
	signed := false
	if err := w.svc.SignIn(t.Context(), w.member, func(ctx context.Context) error { signed = true; return nil }); !errors.Is(err, ErrOff) || signed {
		t.Fatalf("sign-in = %v, ran %v; want ErrOff and nothing run", err, signed)
	}
	if n, p := len(w.host.started()), w.host.preparedCount(); n != 0 || p != 0 {
		t.Fatalf("%d adapters started, %d containers prepared; want none", n, p)
	}
	stored, err := w.db.AssistantSettings(t.Context(), w.member)
	if err != nil || !stored.Off {
		t.Fatalf("stored settings = %+v, %v, want off", stored, err)
	}
	st, err := w.svc.Status(t.Context(), w.member)
	if err != nil || st.UseAssistant {
		t.Fatalf("status = %+v, %v, want the assistant off", st, err)
	}
}

// TestTurningTheAssistantOffStopsItAndRemovesItsContainers: turning it off
// ends the running turn, stops the adapter without starting the next, and
// destroys the container it ran in and the one kept ready; turning it on
// again starts nothing until the next prompt.
func TestTurningTheAssistantOffStopsItAndRemovesItsContainers(t *testing.T) {
	w := newQueueWorld(t)
	deadline := time.Now().Add(10 * time.Second)
	for w.host.preparedCount() < 1 {
		if time.Now().After(deadline) {
			t.Fatal("no container prepared after the start")
		}
		time.Sleep(5 * time.Millisecond)
	}
	running := w.prompt(acpmock.PromptWait, "k0")
	useAssistant(w, false)
	if !w.host.started()[0].stopped() {
		t.Fatal("the adapter still runs after the assistant was turned off")
	}
	if running, ready := w.host.containers(); running || ready {
		t.Fatalf("after turning it off: container running %v, ready %v; want neither", running, ready)
	}
	w.until(running.ID, protocol.AssistantQueueFailed)
	if _, err := w.svc.Prompt(t.Context(), w.member, "run echo one", "k1", nil, Door("")); !errors.Is(err, ErrOff) {
		t.Fatalf("prompt while off = %v, want ErrOff", err)
	}

	useAssistant(w, true)
	time.Sleep(100 * time.Millisecond)
	if n, p := len(w.host.started()), w.host.preparedCount(); n != 1 || p != 1 {
		t.Fatalf("%d adapters started, %d containers prepared after turning it on; want the first only", n, p)
	}
	if e := w.prompt("run echo two", "k2"); w.until(e.ID, protocol.AssistantQueueDone).Reply != "two\n" {
		t.Fatal("the first prompt after turning the assistant on did not run")
	}
}

// TestTurningTheAssistantOffKeepsTheConversation: off stops and hides but
// deletes nothing. The conversation's items, its stored agent, harness
// session and generation stay, and once it is on again the next turn goes
// on in the same conversation.
func TestTurningTheAssistantOffKeepsTheConversation(t *testing.T) {
	w := newQueueWorld(t)
	first := w.prompt("run echo one", "k0")
	w.until(first.ID, protocol.AssistantQueueDone)
	before, err := w.db.GetAssistantSession(t.Context(), w.member)
	if err != nil || before.HarnessSessionID == "" {
		t.Fatalf("session before = %+v, %v", before, err)
	}
	items := func() []string {
		t.Helper()
		page, readErr := w.svc.History(w.member, 0, protocol.ACPHistoryMaxLimit)
		if readErr != nil {
			t.Fatal(readErr)
		}
		var out []string
		for _, it := range page.Items {
			if it.Message != nil {
				out = append(out, it.Message.Text)
			}
		}
		return out
	}
	kept := items()
	if !slices.Contains(kept, "run echo one") {
		t.Fatalf("transcript before = %q, want the first prompt", kept)
	}

	useAssistant(w, false)
	if got := items(); !slices.Equal(got, kept) {
		t.Fatalf("transcript while off = %q, want %q", got, kept)
	}
	after, err := w.db.GetAssistantSession(t.Context(), w.member)
	if err != nil || after.Agent != before.Agent || after.HarnessSessionID != before.HarnessSessionID || after.Generation != before.Generation {
		t.Fatalf("session while off = %+v, %v; want %+v kept", after, err, before)
	}

	useAssistant(w, true)
	second := w.prompt("run echo two", "k1")
	w.until(second.ID, protocol.AssistantQueueDone)
	again, err := w.db.GetAssistantSession(t.Context(), w.member)
	if err != nil || again.HarnessSessionID != before.HarnessSessionID || again.Generation != before.Generation {
		t.Fatalf("session after turning it on = %+v, %v; want the same conversation as %+v", again, err, before)
	}
	if got := items(); !slices.Contains(got, "run echo one") || !slices.Contains(got, "run echo two") {
		t.Fatalf("transcript after turning it on = %q, want both turns", got)
	}
}

// endsRequest cancels the request that stored the settings right after
// they are stored, as a client that disconnects then does.
type endsRequest struct {
	Store
	cancel atomic.Pointer[context.CancelFunc]
}

func (e *endsRequest) PutAssistantSettings(ctx context.Context, id domain.MemberID, st store.AssistantSettings) error {
	err := e.Store.PutAssistantSettings(ctx, id, st)
	if cancel := e.cancel.Load(); cancel != nil {
		(*cancel)()
	}
	return err
}

// TestTurningTheAssistantOffFinishesAfterTheRequestEnds: a request that
// ends once "off" is stored still stops the assistant and destroys its
// containers.
func TestTurningTheAssistantOffFinishesAfterTheRequestEnds(t *testing.T) {
	w := newIdleWorld(t)
	ends := &endsRequest{}
	w.wrap = func(st Store) Store { ends.Store = st; return ends }
	w.start()
	ctx, cancel := context.WithCancel(t.Context())
	ends.cancel.Store(&cancel)
	off := false
	if _, err := w.svc.SetSettings(ctx, w.member, protocol.AssistantSettingsParams{UseAssistant: &off}); err != nil {
		t.Fatalf("turn the assistant off = %v", err)
	}
	if ctx.Err() == nil {
		t.Fatal("the request did not end once the settings were stored")
	}
	if !w.host.started()[0].stopped() {
		t.Fatal("the adapter still runs after the request that turned the assistant off ended")
	}
	if running, ready := w.host.containers(); running || ready {
		t.Fatalf("container running %v, ready %v; want neither", running, ready)
	}
}

// TestTurningTheAssistantOffDoesNotWaitForAStart: a cold sign-in or start
// holds m.op through its install; turning the assistant off destroys the
// containers, which ends it, without waiting for m.op.
func TestTurningTheAssistantOffDoesNotWaitForAStart(t *testing.T) {
	w := newQueueWorld(t)
	if running, _ := w.host.containers(); !running {
		t.Fatal("no container runs after the start")
	}
	m := w.svc.member(w.member)
	m.op.Lock()
	unlock := sync.OnceFunc(m.op.Unlock)
	defer unlock()
	done := make(chan error, 1)
	off := false
	go func() {
		_, err := w.svc.SetSettings(context.WithoutCancel(t.Context()), w.member, protocol.AssistantSettingsParams{UseAssistant: &off})
		done <- err
	}()
	deadline := time.Now().Add(10 * time.Second)
	for running, ready := w.host.containers(); running || ready; running, ready = w.host.containers() {
		if time.Now().After(deadline) {
			t.Fatal("the containers stayed while a start held m.op")
		}
		time.Sleep(5 * time.Millisecond)
	}
	unlock()
	if err := <-done; err != nil {
		t.Fatalf("turn the assistant off = %v", err)
	}
	if !w.host.started()[0].stopped() {
		t.Fatal("the adapter still runs after the assistant was turned off")
	}
}

// TestAStartFinishesTurningTheAssistantOff: a server that stopped after
// storing "off" but before the cleanup destroys the containers when it
// starts again.
func TestAStartFinishesTurningTheAssistantOff(t *testing.T) {
	w := newQueueWorld(t)
	if running, _ := w.host.containers(); !running {
		t.Fatal("no container runs after the start")
	}
	st, err := w.db.AssistantSettings(t.Context(), w.member)
	if err != nil {
		t.Fatal(err)
	}
	st.Off = true
	if err = w.db.PutAssistantSettings(t.Context(), w.member, st); err != nil {
		t.Fatal(err)
	}
	w.crash()
	w.boot()
	if running, ready := w.host.containers(); running || ready {
		t.Fatalf("after the restart: container running %v, ready %v; want neither", running, ready)
	}
}

// TestTurningTheAssistantOffForgetsAnAdapterGoneWithItsContainer: Docker
// forgets an exec with its container, so once turning off destroys the
// container the adapter ran in, stopping it finds nothing. That is a
// stopped adapter: the member gets no error and its record is cleared.
func TestTurningTheAssistantOffForgetsAnAdapterGoneWithItsContainer(t *testing.T) {
	w := newQueueWorld(t)
	first := w.prompt("run echo one", "k0")
	w.until(first.ID, protocol.AssistantQueueDone)
	deadline := time.Now().Add(10 * time.Second)
	for len(w.host.started()) < 2 {
		if time.Now().After(deadline) {
			t.Fatal("the next adapter did not start after the turn")
		}
		time.Sleep(5 * time.Millisecond)
	}
	for {
		row, err := w.db.GetAssistantSession(t.Context(), w.member)
		if err != nil {
			t.Fatal(err)
		}
		if row.ExecIdentity != "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the next adapter was never recorded")
		}
		time.Sleep(5 * time.Millisecond)
	}
	w.host.mu.Lock()
	w.host.goneWithContainer = true
	w.host.mu.Unlock()
	off := false
	if _, err := w.svc.SetSettings(t.Context(), w.member, protocol.AssistantSettingsParams{UseAssistant: &off}); err != nil {
		t.Fatalf("turn the assistant off = %v, want no error", err)
	}
	row, err := w.db.GetAssistantSession(t.Context(), w.member)
	if err != nil || row.ExecIdentity != "" {
		t.Fatalf("session after turning off = %+v, %v; want no adapter recorded", row, err)
	}
}

// TestStoppingAnAdapterShowsEveryErrorButAGoneExec: only an exec gone with
// its container counts as stopped; any other stop error is returned.
func TestStoppingAnAdapterShowsEveryErrorButAGoneExec(t *testing.T) {
	gone := &mockExec{done: make(chan struct{})}
	gone.gone.Store(true)
	if err := stopExec(gone); err != nil {
		t.Fatalf("stop an exec gone with its container = %v, want nil", err)
	}
	daemon := errors.New("Cannot connect to the Docker daemon")
	if err := stopExec(&mockExec{done: make(chan struct{}), stopErr: daemon}); !errors.Is(err, daemon) {
		t.Fatalf("stop an exec the daemon cannot reach = %v, want %v", err, daemon)
	}
}
