package coord

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

type fakeWaker struct {
	mu      sync.Mutex
	idle    map[domain.RunID]bool
	inTurn  map[domain.RunID]bool
	prompts []string
	// steerOnly is, for each prompt, whether it may start no turn.
	steerOnly []bool
	woken     chan string
	budget    time.Duration
	// refuse makes the agent fail every prompt it is handed, leaving the
	// session idle.
	refuse bool
	// The agent session every run shares: when it was opened, its
	// conversation, its latest turn, whether that turn is in flight and
	// how each ended.
	opened       time.Time
	conversation string
	turn         int64
	inFlight     bool
	stops        map[int64]string
	// unbuilt are the sessions with no sandbox, and startErr the error
	// their last start left.
	unbuilt  map[domain.RunID]bool
	startErr string
	// refused is what ProviderRefused answers; the session is unwakeable
	// while it is set, as the scheduler's is.
	refused int
}

func (w *fakeWaker) ProviderRefused(domain.RunID) (int, time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.refused, time.Time{}
}

func (w *fakeWaker) Sandbox(run domain.RunID) protocol.RunSandbox {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.unbuilt[run] {
		return protocol.RunSandbox{State: protocol.SandboxNone, Error: w.startErr}
	}
	return protocol.RunSandbox{State: protocol.SandboxAwake}
}

func newFakeWaker() *fakeWaker {
	return &fakeWaker{idle: make(map[domain.RunID]bool), inTurn: make(map[domain.RunID]bool), unbuilt: make(map[domain.RunID]bool), woken: make(chan string, 16)}
}

// steerable makes run a session that takes prompts mid-turn.
func (w *fakeWaker) steerable(run domain.RunID) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.inTurn[run] = true
}

func (w *fakeWaker) InTurn(run domain.RunID) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.inTurn[run]
}

func (w *fakeWaker) AgentTurn(domain.RunID) (time.Time, string, int64, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.opened, w.conversation, w.turn, w.inFlight
}

func (w *fakeWaker) AgentTurnStop(_ domain.RunID, opened time.Time, turn int64) (string, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	reason, ok := w.stops[turn]
	if ok && reason == "" {
		// As the host logs an autonomous turn's guessed end.
		return "end_turn", false
	}
	return reason, ok && opened.Equal(w.opened)
}

func (w *fakeWaker) AgentConversation(domain.RunID) string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.conversation
}

// startTurn puts a new turn of the agent in flight.
func (w *fakeWaker) startTurn() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.turn++
	w.inFlight = true
}

// stopTurn ends the turn in flight with reason; with none, as an
// autonomous turn's, its end is not told.
func (w *fakeWaker) stopTurn(reason string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.stops == nil {
		w.stops = map[int64]string{}
	}
	w.inFlight = false
	w.stops[w.turn] = reason
}

// reopen opens the agent session again, in conversation.
func (w *fakeWaker) reopen(conversation string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.opened, w.conversation = w.opened.Add(time.Minute), conversation
}

func (*fakeWaker) TypedWake(domain.RunID) bool { return false }
func (*fakeWaker) Printing(domain.RunID) bool  { return false }

func (w *fakeWaker) endTurn(run domain.RunID) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.idle[run] = true
}

func (w *fakeWaker) Wakeable(run domain.RunID) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.idle[run] || w.inTurn[run]
}

func (w *fakeWaker) Wake(ctx context.Context, run domain.RunID, prompt string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.idle[run] && !w.inTurn[run] {
		return errors.New("busy")
	}
	if deadline, ok := ctx.Deadline(); ok {
		w.budget = time.Until(deadline)
	}
	w.idle[run] = w.refuse
	w.prompts = append(w.prompts, prompt)
	w.steerOnly = append(w.steerOnly, domain.SteerOnly(ctx))
	w.woken <- prompt
	if w.refuse {
		return fmt.Errorf("acphost: %w: Session not found", domain.ErrPromptRefused)
	}
	delete(w.unbuilt, run)
	return nil
}

func (w *fakeWaker) count() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.prompts)
}

func (w *fakeWaker) next(t *testing.T) string {
	t.Helper()
	select {
	case prompt := <-w.woken:
		return prompt
	case <-time.After(5 * time.Second):
		t.Fatal("no enhanced wake")
		return ""
	}
}

func TestEnhancedWakeOncePerUnreadSet(t *testing.T) {
	waker := newFakeWaker()
	h := newHarness(t, 2, func(c *Config) {
		c.WakeAdmission = allowHookWake
		c.Waker = waker
	})
	a, b := h.run(0), h.run(1)
	h.peers.pair(a, b, "shared.go")
	waker.endTurn(b)
	ctx := context.Background()

	if _, err := h.svc.Send(ctx, a, sendParams(b, "first")); err != nil {
		t.Fatal(err)
	}
	if got, want := waker.next(t), protocol.CoordInboxContext(1)+protocol.CoordReportReminder; got != want {
		t.Fatalf("wake prompt %q, want %q", got, want)
	}

	waker.endTurn(b)
	h.svc.wakeEnhanced(b)
	if n := waker.count(); n != 1 {
		t.Fatalf("an unchanged unread set woke the session again: %d wakes", n)
	}
	h.svc.EnhancedSessionOpened(b)
	h.svc.wakeEnhanced(b)
	if n := waker.count(); n != 1 {
		t.Fatalf("a reconnect woke the session again for mail it took: %d wakes", n)
	}

	if _, err := h.svc.Send(ctx, a, sendParams(b, "second")); err != nil {
		t.Fatal(err)
	}
	if got, want := waker.next(t), protocol.CoordInboxContext(2)+protocol.CoordReportReminder; got != want {
		t.Fatalf("a new message must re-arm the wake: prompt %q, want %q", got, want)
	}
}

// Mail an agent read inside a turn that ended with end_turn does not wake it
// again. The wake survives whenever the read may not have reached the agent.
func TestMailReadInATurnThatEndedNormallyDoesNotWake(t *testing.T) {
	type step func(h *coordHarness, w *fakeWaker, b domain.RunID)
	var lookingUp func()
	read := func(h *coordHarness, _ *fakeWaker, b domain.RunID) {
		got, rpcErr := h.svc.Inbox(context.Background(), b, protocol.CoordInboxParams{})
		if rpcErr != nil || len(got.Messages) != 1 {
			h.t.Fatalf("the read = %+v, %v, want the one message", got, rpcErr)
		}
	}
	readFull := func(h *coordHarness, _ *fakeWaker, b domain.RunID) {
		for range protocol.CoordMaxUnread - 1 {
			if err := h.db.AppendRunMessage(context.Background(), &store.RunMessage{
				WorkspaceID: h.workspace, FromRun: h.run(0), ToRun: b, Body: "x",
			}, protocol.CoordMaxUnread); err != nil {
				h.t.Fatal(err)
			}
		}
		got, rpcErr := h.svc.Inbox(context.Background(), b, protocol.CoordInboxParams{})
		if rpcErr != nil || len(got.Messages) != protocol.CoordMaxUnread {
			h.t.Fatalf("the read returned %d messages, %v, want the full inbox", len(got.Messages), rpcErr)
		}
	}
	readAcrossTurns := func(h *coordHarness, w *fakeWaker, b domain.RunID) {
		lookingUp = func() { w.stopTurn("cancelled"); w.startTurn() }
		read(h, w, b)
	}
	written := func(h *coordHarness, _ *fakeWaker, b domain.RunID) {
		h.svc.mu.Lock()
		noted := h.svc.enhancedReads[b]
		h.svc.mu.Unlock()
		h.svc.readWritten(b, noted)
	}
	readTwice := func(h *coordHarness, w *fakeWaker, b domain.RunID) {
		read(h, w, b)
		h.svc.mu.Lock()
		first := h.svc.enhancedReads[b]
		h.svc.mu.Unlock()
		read(h, w, b)
		h.svc.readWritten(b, first)
	}
	cleared := func(h *coordHarness, _ *fakeWaker, b domain.RunID) { h.svc.ConversationCleared(b) }
	start := func(_ *coordHarness, w *fakeWaker, _ domain.RunID) { w.startTurn() }
	stop := func(reason string) step {
		return func(_ *coordHarness, w *fakeWaker, _ domain.RunID) { w.stopTurn(reason) }
	}
	offer := func(h *coordHarness, w *fakeWaker, b domain.RunID) {
		w.endTurn(b)
		h.svc.wakeEnhanced(b)
	}
	reopen := func(conversation string) step {
		return func(h *coordHarness, w *fakeWaker, b domain.RunID) {
			w.reopen(conversation)
			h.svc.EnhancedSessionOpened(b)
		}
	}
	for _, tc := range []struct {
		name  string
		steps []step
		wakes int
	}{
		{name: "turn ended normally", steps: []step{start, read, written, stop("end_turn")}},
		{name: "resumed after the turn ended normally", steps: []step{start, read, written, stop("end_turn"), offer, reopen("conversation")}},
		{name: "turn cancelled", wakes: 1, steps: []step{start, read, written, stop("cancelled")}},
		{name: "turn stopped on a limit", wakes: 1, steps: []step{start, read, written, stop("max_tokens")}},
		{name: "cancelled turn followed at once by a queued one", wakes: 1, steps: []step{start, read, written, stop("cancelled"), start, stop("end_turn")}},
		{name: "queued turn started while the read looked up its run", wakes: 1, steps: []step{start, readAcrossTurns, written, stop("end_turn")}},
		{name: "response never written", wakes: 1, steps: []step{start, read, stop("end_turn")}},
		{name: "only an earlier read's response written", wakes: 1, steps: []step{start, readTwice, stop("end_turn")}},
		{name: "read after a turn ended", wakes: 1, steps: []step{start, stop("end_turn"), read, written}},
		{name: "turn whose end is not known", wakes: 1, steps: []step{start, read, written, stop("")}},
		{name: "conversation cleared after the turn", wakes: 1, steps: []step{start, read, written, stop("end_turn"), offer, cleared}},
		{name: "read answered after its turn ended", wakes: 1, steps: []step{start, read, stop("end_turn"), start, written, stop("end_turn")}},
		{name: "agent session reopened during the turn", wakes: 1, steps: []step{start, read, written, reopen("conversation"), stop("end_turn")}},
		{name: "inbox left full by the read", wakes: 1, steps: []step{start, readFull, written, stop("end_turn")}},
		{name: "conversation started anew after the turn", wakes: 1, steps: []step{start, read, written, stop("end_turn"), offer, reopen("another")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			waker := newFakeWaker()
			waker.opened, waker.conversation = time.Now(), "conversation"
			h := newHarness(t, 2, func(c *Config) {
				c.WakeAdmission = allowHookWake
				c.Waker = waker
				get := c.Store.GetRun
				c.Self = func(ctx context.Context, run domain.RunID) (*domain.Run, error) {
					if f := lookingUp; f != nil {
						lookingUp = nil
						f()
					}
					return get(ctx, run)
				}
			})
			a, b := h.run(0), h.run(1)
			h.peers.pair(a, b, "shared.go")
			ctx := context.Background()
			if _, err := h.svc.Send(ctx, a, sendParams(b, "first")); err != nil {
				t.Fatal(err)
			}
			for _, s := range tc.steps {
				s(h, waker, b)
			}
			offer(h, waker, b)
			if n := waker.count(); n != tc.wakes {
				t.Fatalf("%d wakes for mail read once and not acknowledged, want %d", n, tc.wakes)
			}
			if tc.wakes > 0 {
				return
			}
			if _, err := h.svc.Send(ctx, a, sendParams(b, "second")); err != nil {
				t.Fatal(err)
			}
			if got, want := waker.next(t), protocol.CoordInboxContext(2)+protocol.CoordReportReminder; got != want {
				t.Fatalf("new mail must wake: prompt %q, want %q", got, want)
			}
		})
	}
}

// A read over the session's own socket counts once its response is written.
func TestAReadOverTheSocketInATurnThatEndedNormallyDoesNotWake(t *testing.T) {
	waker := newFakeWaker()
	waker.opened, waker.conversation = time.Now(), "conversation"
	h := newHarness(t, 2, func(c *Config) {
		c.WakeAdmission = allowHookWake
		c.Waker = waker
	})
	a, b := h.run(0), h.run(1)
	h.peers.pair(a, b, "shared.go")
	if _, err := h.svc.Send(context.Background(), a, sendParams(b, "first")); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.Provision(context.Background(), b, nil); err != nil {
		t.Fatal(err)
	}
	waker.startTurn()
	var got protocol.CoordInboxResult
	if err := h.dial(t, b).Call(protocol.MethodCoordInbox, nil, &got); err != nil || len(got.Messages) != 1 {
		t.Fatalf("the read = %+v, %v, want the one message", got, err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for written := false; !written; {
		h.svc.mu.Lock()
		read := h.svc.enhancedReads[b]
		written = read != nil && read.written
		h.svc.mu.Unlock()
		if time.Now().After(deadline) {
			t.Fatal("the read was not recorded as written to the agent")
		}
		time.Sleep(5 * time.Millisecond)
	}
	waker.stopTurn("end_turn")
	waker.endTurn(b)
	h.svc.wakeEnhanced(b)
	if n := waker.count(); n != 0 {
		t.Fatalf("%d wakes for mail the agent read over its socket in a turn that ended normally, want none", n)
	}
}

// The response to an earlier read, written after a later read replaced it,
// does not mark the later read as having reached the agent.
func TestAnEarlierReadsResponseMarksOnlyItsOwnRead(t *testing.T) {
	waker := newFakeWaker()
	waker.opened, waker.conversation = time.Now(), "conversation"
	h := newHarness(t, 2, func(c *Config) {
		c.WakeAdmission = allowHookWake
		c.Waker = waker
	})
	a, b := h.run(0), h.run(1)
	h.peers.pair(a, b, "shared.go")
	if _, err := h.svc.Send(context.Background(), a, sendParams(b, "first")); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.Provision(context.Background(), b, nil); err != nil {
		t.Fatal(err)
	}
	waker.startTurn()
	recorded := func(other *turnRead) *turnRead {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
			h.svc.mu.Lock()
			read := h.svc.enhancedReads[b]
			h.svc.mu.Unlock()
			if read != nil && read != other {
				return read
			}
		}
		t.Fatal("the read was not recorded")
		return nil
	}
	inbox := []byte(`{"jsonrpc":"2.0","id":1,"method":"` + protocol.MethodCoordInbox + `"}` + "\n")
	// A pipe has no buffer, so each response's write waits for its reader.
	server1, client1 := net.Pipe()
	t.Cleanup(func() { _ = client1.Close() })
	go h.svc.serve(server1, b, time.Now())
	if _, err := client1.Write(inbox); err != nil {
		t.Fatal(err)
	}
	first := recorded(nil)
	server2, client2 := net.Pipe()
	go h.svc.serve(server2, b, time.Now())
	if _, err := client2.Write(inbox); err != nil {
		t.Fatal(err)
	}
	recorded(first)
	_ = client2.Close()
	responses := bufio.NewReader(client1)
	if _, err := responses.ReadBytes('\n'); err != nil {
		t.Fatal(err)
	}
	// Answered only after the first response's write was handled.
	if _, err := client1.Write([]byte(`{"jsonrpc":"2.0","id":2,"method":"none"}` + "\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := responses.ReadBytes('\n'); err != nil {
		t.Fatal(err)
	}
	waker.stopTurn("end_turn")
	waker.endTurn(b)
	h.svc.wakeEnhanced(b)
	if n := waker.count(); n != 1 {
		t.Fatalf("%d wakes for mail whose latest read never reached the agent, want 1", n)
	}
}

// An agent that refuses its wake, as one that lost its session does at once,
// is not woken again for the same mail until a new session opens.
func TestEnhancedWakeRefusedOncePerSession(t *testing.T) {
	waker := newFakeWaker()
	waker.refuse = true
	h := newHarness(t, 2, func(c *Config) {
		c.WakeAdmission = allowHookWake
		c.Waker = waker
	})
	a, b := h.run(0), h.run(1)
	h.peers.pair(a, b, "shared.go")
	waker.endTurn(b)
	ctx := context.Background()

	if _, err := h.svc.Send(ctx, a, sendParams(b, "first")); err != nil {
		t.Fatal(err)
	}
	waker.next(t)
	h.svc.wakeEnhanced(b)
	if n := waker.count(); n != 1 {
		t.Fatalf("a refused wake was retried for the same mail: %d wakes", n)
	}

	h.svc.EnhancedSessionOpened(b)
	h.svc.wakeEnhanced(b)
	if got, want := waker.next(t), protocol.CoordInboxContext(1)+protocol.CoordReportReminder; got != want {
		t.Fatalf("a new session must be woken for the mail: prompt %q, want %q", got, want)
	}
	h.svc.wakeEnhanced(b)
	if n := waker.count(); n != 2 {
		t.Fatalf("the new session's refusal was retried: %d wakes", n)
	}
}

func TestEnhancedWakeRefusedAfterAcceptance(t *testing.T) {
	waker := newFakeWaker()
	h := newHarness(t, 2, func(c *Config) {
		c.WakeAdmission = allowHookWake
		c.Waker = waker
	})
	a, b := h.run(0), h.run(1)
	h.peers.pair(a, b, "shared.go")
	waker.endTurn(b)
	if _, err := h.svc.Send(t.Context(), a, sendParams(b, "first")); err != nil {
		t.Fatal(err)
	}
	first := waker.next(t)
	h.svc.EnhancedWakeEnded(b, true)
	waker.endTurn(b)
	h.svc.wakeEnhanced(b)
	if waker.count() != 1 {
		t.Fatal("the failed agent received the same wake again")
	}
	h.svc.EnhancedSessionOpened(b)
	h.svc.wakeEnhanced(b)
	if got := waker.next(t); got != first {
		t.Fatalf("wake after sign-in restart = %q, want %q", got, first)
	}
	waker.endTurn(b)
	h.svc.wakeEnhanced(b)
	if n := waker.count(); n != 2 {
		t.Fatalf("got %d wakes, want one per opening", n)
	}
}

func TestSuccessfulWakeAcrossReopenSupersedesRefusal(t *testing.T) {
	waker := newFakeWaker()
	var h *coordHarness
	h = newHarness(t, 2, func(c *Config) {
		c.Waker = waker
		c.WakeAdmission = func(_ context.Context, run domain.RunID, send func() error) error {
			h.svc.EnhancedWakeEnded(run, true)
			h.svc.EnhancedSessionOpened(run)
			return send()
		}
	})
	a, b := h.run(0), h.run(1)
	h.peers.pair(a, b, "shared.go")
	waker.endTurn(b)
	if _, err := h.svc.Send(t.Context(), a, sendParams(b, "arrived during restart")); err != nil {
		t.Fatal(err)
	}
	waker.next(t)
	h.svc.EnhancedWakeEnded(b, false)
	waker.endTurn(b)
	h.svc.wakeEnhanced(b)
	if n := waker.count(); n != 1 {
		t.Fatalf("the old refusal invalidated the replacement's delivery: %d wakes", n)
	}
}

// A session the server steers mid-turn stays wakeable while its agent waits
// in cloudfield-internal inbox, which takes the mail itself.
func TestWakeLeavesMailToAnInboxWait(t *testing.T) {
	waker := newFakeWaker()
	h := newHarness(t, 2, func(c *Config) {
		c.WakeAdmission = allowHookWake
		c.Waker = waker
	})
	a, b := h.run(0), h.run(1)
	h.peers.pair(a, b, "shared.go")
	waker.endTurn(b)
	ctx := context.Background()
	taken := make(chan int, 1)
	go func() {
		got, _ := h.svc.Inbox(ctx, b, protocol.CoordInboxParams{WaitSeconds: 2})
		taken <- len(got.Messages)
	}()
	time.Sleep(50 * time.Millisecond)
	if _, err := h.svc.Send(ctx, a, sendParams(b, "first")); err != nil {
		t.Fatal(err)
	}
	if n := <-taken; n != 1 {
		t.Fatalf("the inbox wait took %d messages, want 1", n)
	}
	time.Sleep(100 * time.Millisecond)
	if n := waker.count(); n != 0 {
		t.Fatalf("mail an inbox wait took also woke the session: %d wakes", n)
	}
}

// inboxGateMail holds an inbox call at its last store call, after its final
// read, and can cancel it at the read before it sleeps.
type inboxGateMail struct {
	store.MessageStore
	store.UnackedRunMessageIDsStore
	cancelWait context.CancelFunc
	reads      atomic.Int32
	counting   chan struct{}
	resume     chan struct{}
}

func (m *inboxGateMail) DeliverRunMessages(ctx context.Context, to domain.RunID, token string, limit int) ([]*store.RunMessage, string, bool, error) {
	msgs, next, acked, err := m.MessageStore.DeliverRunMessages(ctx, to, token, limit)
	if m.reads.Add(1) == 2 && m.cancelWait != nil {
		m.cancelWait()
	}
	return msgs, next, acked, err
}

func (m *inboxGateMail) CountUndeliveredRunMessages(ctx context.Context, to domain.RunID) (int, error) {
	m.counting <- struct{}{}
	<-m.resume
	return m.MessageStore.CountUndeliveredRunMessages(context.WithoutCancel(ctx), to)
}

// Mail that arrives as an inbox wait ends empty, or is cancelled, stays owed:
// the next wake after the reader leaves prompts for it, and only once.
func TestMailArrivingAsAnInboxWaitEndsWakesTheSession(t *testing.T) {
	for _, cancelled := range []bool{false, true} {
		t.Run(fmt.Sprintf("cancelled=%t", cancelled), func(t *testing.T) {
			waker := newFakeWaker()
			gate := &inboxGateMail{counting: make(chan struct{}), resume: make(chan struct{})}
			h := newHarness(t, 2, func(c *Config) {
				gate.MessageStore = c.Mail
				gate.UnackedRunMessageIDsStore = c.Mail.(store.UnackedRunMessageIDsStore)
				c.Mail, c.WakeAdmission, c.Waker = gate, allowHookWake, waker
			})
			a, b := h.run(0), h.run(1)
			h.peers.pair(a, b, "shared.go")
			waker.endTurn(b)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if cancelled {
				gate.cancelWait = cancel
			}
			taken := make(chan int, 1)
			go func() {
				got, _ := h.svc.Inbox(ctx, b, protocol.CoordInboxParams{WaitSeconds: 1})
				taken <- len(got.Messages)
			}()
			<-gate.counting
			if _, err := h.svc.Send(t.Context(), a, sendParams(b, "as the wait ends")); err != nil {
				t.Fatal(err)
			}
			h.svc.wakeEnhanced(b)
			if n := waker.count(); n != 0 {
				t.Fatalf("mail was announced while the inbox wait could still take it: %d wakes", n)
			}
			close(gate.resume)
			if n := <-taken; n != 0 {
				t.Fatalf("the inbox wait took %d messages, want 0", n)
			}
			h.svc.wakeEnhanced(b)
			if got, want := waker.next(t), protocol.CoordInboxContext(1)+protocol.CoordReportReminder; got != want {
				t.Fatalf("wake prompt %q, want %q", got, want)
			}
			for range 3 {
				waker.endTurn(b)
				h.svc.wakeEnhanced(b)
			}
			if n := waker.count(); n != 1 {
				t.Fatalf("the same mail woke the session %d times, want 1", n)
			}
			h.svc.mu.Lock()
			defer h.svc.mu.Unlock()
			if len(h.svc.inboxConsumers) != 0 || len(h.svc.inboxWaiters) != 0 {
				t.Fatalf("the inbox wait left consumers %v, waiters %v", h.svc.inboxConsumers, h.svc.inboxWaiters)
			}
		})
	}
}

// Like the hooks, the server tells a working agent once about each new set
// of overlapping edits, and leaves an idle one alone.
func TestWakeSteersOverlapsIntoAWorkingSession(t *testing.T) {
	waker := newFakeWaker()
	h := newHarness(t, 2, func(c *Config) {
		c.WakeAdmission = allowHookWake
		c.Waker = waker
		c.PeerRisks = func(context.Context, domain.RunID, domain.RunID) map[string]string {
			return map[string]string{"shared.go": "conflict"}
		}
	})
	a, b := h.run(0), h.run(1)
	want := protocol.CoordOverlapContext(protocol.CoordOverlapState([]protocol.CoordOverlap{{
		RunID: string(a), Files: []string{"shared.go"}, Risk: "conflict", Task: "task 0", Contactable: true,
	}}))
	h.peers.pair(a, b, "shared.go")
	waker.endTurn(b)
	h.svc.wakeEnhanced(b)
	if n := waker.count(); n != 0 {
		t.Fatalf("an idle session was woken for an overlap: %d wakes", n)
	}
	waker.steerable(b)
	h.svc.wakeEnhanced(b)
	if got := waker.next(t); got != want {
		t.Fatalf("steer = %q, want the overlap notice", got)
	}
	h.svc.wakeEnhanced(b)
	if n := waker.count(); n != 1 {
		t.Fatalf("an unchanged overlap was announced again: %d wakes", n)
	}
	h.peers.clear()
	h.advance(DefaultGrace + radarRefreshInterval)
	h.svc.wakeEnhanced(b)
	h.peers.pair(a, b, "shared.go")
	h.advance(radarRefreshInterval)
	h.svc.wakeEnhanced(b)
	if got := waker.next(t); got != want {
		t.Fatalf("steer = %q, want an overlap that came back announced again", got)
	}
}

func TestEnhancedWakeSkipsBusySessionUntilIdle(t *testing.T) {
	waker := newFakeWaker()
	h := newHarness(t, 2, func(c *Config) {
		c.WakeAdmission = allowHookWake
		c.Waker = waker
	})
	a, b := h.run(0), h.run(1)
	h.peers.pair(a, b, "shared.go")
	if _, err := h.svc.Send(context.Background(), a, sendParams(b, "while busy")); err != nil {
		t.Fatal(err)
	}
	h.svc.wakeEnhanced(b)
	if n := waker.count(); n != 0 {
		t.Fatalf("a busy session was prompted %d times", n)
	}

	waker.endTurn(b)
	h.svc.WakeIdle(b)
	if got, want := waker.next(t), protocol.CoordInboxContext(1)+protocol.CoordReportReminder; got != want {
		t.Fatalf("wake at idle: prompt %q, want %q", got, want)
	}
}

// A wake for a wait says what resolved and when it was read, and once the
// wake is older than five minutes that the reading is old.
func TestEnhancedWakeForAWaitSaysWhenItWasReadAndHowOldItIs(t *testing.T) {
	for _, tc := range []struct {
		name  string
		late  time.Duration
		stale string
	}{
		{name: "delivered at once"},
		{name: "delivered late", late: 62 * time.Minute, stale: " Its wake was written 62 min ago; read the target again before acting."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			waker := newFakeWaker()
			var late atomic.Int64
			h := newHarness(t, 1, func(c *Config) {
				c.WakeAdmission = allowHookWake
				c.Waker = waker
				c.now = func() time.Time { return time.Now().UTC().Add(time.Duration(late.Load())) }
			})
			b := h.run(0)
			lead := domain.WaitNoticeLead + "pr:acme/app#7:checks resolved: passed."
			read := domain.WaitNoticeRead + "17:43Z on 2026-11-29."
			if _, err := h.svc.NotifyRun(context.Background(), b, b, "", lead+"\n"+read+"\nNext: the checks passed; continue", "wait_1", "wait:wait_1:passed"); err != nil {
				t.Fatal(err)
			}
			late.Store(int64(tc.late))
			waker.endTurn(b)
			h.svc.wakeEnhanced(b)
			want := protocol.CoordInboxContext(1) + "Your wait pr:acme/app#7:checks resolved. " + read + tc.stale + "\n" + protocol.CoordReportReminder
			if got := waker.next(t); got != want {
				t.Fatalf("wake prompt %q, want %q", got, want)
			}
		})
	}
}

func TestEnhancedWakeRetriesARefusedAdmission(t *testing.T) {
	waker := newFakeWaker()
	var mu sync.Mutex
	refusals := 0
	h := newHarness(t, 2, func(c *Config) {
		c.Waker = waker
		c.WakeAdmission = func(_ context.Context, _ domain.RunID, dispatch func() error) error {
			mu.Lock()
			defer mu.Unlock()
			if refusals == 0 {
				refusals++
				return errors.New("run is protected")
			}
			return dispatch()
		}
	})
	a, b := h.run(0), h.run(1)
	h.peers.pair(a, b, "shared.go")
	waker.endTurn(b)
	if _, err := h.svc.Send(context.Background(), a, sendParams(b, "refused once")); err != nil {
		t.Fatal(err)
	}
	if got, want := waker.next(t), protocol.CoordInboxContext(1)+protocol.CoordReportReminder; got != want {
		t.Fatalf("retried wake prompt %q, want %q", got, want)
	}
	mu.Lock()
	defer mu.Unlock()
	if refusals != 1 {
		t.Fatalf("admission refused %d times, want 1", refusals)
	}
}

func TestEnhancedWakePromptKeepsItsBudgetAfterASlowAdmission(t *testing.T) {
	waker := newFakeWaker()
	h := newHarness(t, 2, func(c *Config) {
		c.Waker = waker
		c.WakeAdmission = func(_ context.Context, _ domain.RunID, dispatch func() error) error {
			time.Sleep(time.Second) // A slow admission, as when the run is busy being prepared.
			return dispatch()
		}
	})
	a, b := h.run(0), h.run(1)
	h.peers.pair(a, b, "shared.go")
	waker.endTurn(b)
	if _, err := h.svc.Send(t.Context(), a, sendParams(b, "after a slow admission")); err != nil {
		t.Fatal(err)
	}
	waker.next(t)
	waker.mu.Lock()
	defer waker.mu.Unlock()
	if waker.budget < enhancedWakeTimeout-500*time.Millisecond {
		t.Fatalf("the prompt had %s left to confirm its turn, want close to %s", waker.budget, enhancedWakeTimeout)
	}
}

func TestEnhancedWakeSweepLandsAWakeItsRetriesGaveUpOn(t *testing.T) {
	retries := enhancedWakeRetries
	enhancedWakeRetries = []time.Duration{time.Millisecond}
	t.Cleanup(func() { enhancedWakeRetries = retries })
	// The event's own attempts, plus two sweeps, are refused.
	refuse := len(enhancedWakeRetries) + 3
	waker := newFakeWaker()
	var mu sync.Mutex
	attempts := 0
	h := newHarness(t, 2, func(c *Config) {
		c.Waker = waker
		c.WakeSweep = 100 * time.Millisecond
		c.WakeAdmission = func(_ context.Context, _ domain.RunID, dispatch func() error) error {
			mu.Lock()
			defer mu.Unlock()
			attempts++
			if attempts <= refuse {
				return errors.New("run control is busy")
			}
			return dispatch()
		}
	})
	a, b := h.run(0), h.run(1)
	h.peers.pair(a, b, "shared.go")
	if _, err := h.svc.Provision(t.Context(), b, nil); err != nil {
		t.Fatal(err)
	}
	h.start()
	waker.endTurn(b)
	if _, err := h.svc.Send(t.Context(), a, sendParams(b, "refused past its retries")); err != nil {
		t.Fatal(err)
	}
	if got, want := waker.next(t), protocol.CoordInboxContext(1)+protocol.CoordReportReminder; got != want {
		t.Fatalf("swept wake prompt %q, want %q", got, want)
	}
	mu.Lock()
	defer mu.Unlock()
	if attempts != refuse+1 {
		t.Fatalf("admission ran %d times, want %d", attempts, refuse+1)
	}
}

func TestEnhancedWakeSweepPassesARunWhoseAdmissionWaits(t *testing.T) {
	waker := newFakeWaker()
	var mu sync.Mutex
	attempts := 0
	var blocked, open domain.RunID
	h := newHarness(t, 3, func(c *Config) {
		c.Waker = waker
		c.WakeSweep = 50 * time.Millisecond
		c.WakeAdmission = func(ctx context.Context, run domain.RunID, dispatch func() error) error {
			if run == blocked {
				<-ctx.Done()
				return ctx.Err()
			}
			mu.Lock()
			attempts++
			first := attempts == 1
			mu.Unlock()
			if first {
				return errors.New("run control is busy")
			}
			return dispatch()
		}
	})
	a := h.run(0)
	blocked, open = h.run(1), h.run(2)
	h.peers.hub(a, []domain.RunID{blocked, open}, "shared.go")
	for _, run := range []domain.RunID{blocked, open} {
		if _, err := h.svc.Provision(t.Context(), run, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := h.svc.Send(t.Context(), a, sendParams(run, "mail during a turn")); err != nil {
			t.Fatal(err)
		}
	}
	h.start()
	waker.endTurn(blocked)
	waker.endTurn(open)
	// Only sweeps offer these wakes; the second offer to open must not wait for blocked.
	if got, want := waker.next(t), protocol.CoordInboxContext(1)+protocol.CoordReportReminder; got != want {
		t.Fatalf("swept wake prompt %q, want %q", got, want)
	}
	if waker.Wakeable(open) {
		t.Fatal("the sweep woke the blocked run instead")
	}
}

func TestEnhancedWakeRetriesWhenProtectionIsLifted(t *testing.T) {
	retries := enhancedWakeRetries
	enhancedWakeRetries = []time.Duration{time.Millisecond}
	t.Cleanup(func() { enhancedWakeRetries = retries })
	waker := newFakeWaker()
	var protected atomic.Bool
	protected.Store(true)
	refused := make(chan struct{}, 16)
	h := newHarness(t, 2, func(c *Config) {
		c.Waker = waker
		c.WakeSweep = time.Hour
		c.WakeAdmission = func(_ context.Context, _ domain.RunID, dispatch func() error) error {
			if protected.Load() {
				refused <- struct{}{}
				return errors.New("run is protected")
			}
			return dispatch()
		}
	})
	a, b := h.run(0), h.run(1)
	h.peers.pair(a, b, "shared.go")
	h.start()
	waker.endTurn(b)
	if _, err := h.svc.Send(t.Context(), a, sendParams(b, "held by protection")); err != nil {
		t.Fatal(err)
	}
	for range len(enhancedWakeRetries) + 1 {
		select {
		case <-refused:
		case <-time.After(5 * time.Second):
			t.Fatal("the protected wake was not attempted")
		}
	}
	protected.Store(false)
	if _, err := h.bus.Publish(t.Context(), events.Event{
		WorkspaceID: h.workspace, RunID: b, Payload: events.RunProtectedPayload{Protected: false},
	}); err != nil {
		t.Fatal(err)
	}
	if got, want := waker.next(t), protocol.CoordInboxContext(1)+protocol.CoordReportReminder; got != want {
		t.Fatalf("wake after unprotect: prompt %q, want %q", got, want)
	}
}

// A notice the server sends on its own clock is kept for a session with no
// sandbox and starts none; mail from a peer does, and the agent then reads
// both. A session that mail starts nothing for says so in the receipt.
func TestAStoredNoticeStartsNoSandbox(t *testing.T) {
	waker := newFakeWaker()
	h := newHarness(t, 2, func(c *Config) {
		c.WakeAdmission = allowHookWake
		c.Waker = waker
	})
	a, b := h.run(0), h.run(1)
	h.peers.pair(a, b, "shared.go")
	waker.endTurn(b)
	waker.mu.Lock()
	waker.unbuilt[b] = true
	waker.mu.Unlock()
	ctx := context.Background()

	if err := h.svc.NotifyStored(ctx, a, b, "Subsession idle for 1h", "", "child-idle:1"); err != nil {
		t.Fatal(err)
	}
	h.svc.wakeEnhanced(b)
	if n := waker.count(); n != 0 {
		t.Fatalf("a periodic notice started the sandbox of a session that has none: %d wakes", n)
	}
	if ids, err := h.db.ListUnackedRunMessageIDs(ctx, b, protocol.CoordMaxUnread); err != nil || len(ids) != 1 {
		t.Fatalf("unread mail = %v, %v; want the notice kept", ids, err)
	}
	receipt, rpcErr := h.svc.Send(ctx, a, sendParams(b, "are you there"))
	if rpcErr != nil || receipt.RecipientStatus != string(domain.RunRunning) {
		t.Fatalf("mail that starts the sandbox = %+v, %v; want the plain status", receipt, rpcErr)
	}
	if got, want := waker.next(t), protocol.CoordInboxContext(2)+protocol.CoordReportReminder; got != want {
		t.Fatalf("wake prompt %q, want %q", got, want)
	}

	// A pause leaves the session unwakeable without a sandbox.
	waker.mu.Lock()
	waker.unbuilt[b] = true
	waker.mu.Unlock()
	receipt, rpcErr = h.svc.Send(ctx, a, sendParams(b, "still there"))
	owner, err := h.db.GetRun(ctx, b)
	if err != nil {
		t.Fatal(err)
	}
	const stored = "running, %s, and this message starts none: it is read once its owner %s, or another member who may steer it, resumes the session with Resume or `cloudfield resume %s`"
	want := fmt.Sprintf(stored, "with no sandbox", owner.MemberID, b)
	if rpcErr != nil || receipt.RecipientStatus != want {
		t.Fatalf("receipt for mail that starts nothing = %q, %v; want %q", receipt.RecipientStatus, rpcErr, want)
	}
	waker.mu.Lock()
	waker.startErr = "no room"
	waker.mu.Unlock()
	receipt, rpcErr = h.svc.Send(ctx, a, sendParams(b, "and now"))
	if want = fmt.Sprintf(stored, "whose sandbox did not start", owner.MemberID, b); rpcErr != nil || receipt.RecipientStatus != want {
		t.Fatalf("receipt after a failed start = %q, %v; want %q", receipt.RecipientStatus, rpcErr, want)
	}
	if n := waker.count(); n != 1 {
		t.Fatalf("mail to a session nothing starts woke it: %d wakes", n)
	}
}

// A stored notice, such as a subsession's kept checkout, wakes a session
// that has its sandbox and is idle between turns, as a report does.
func TestAStoredNoticeWakesAnIdleSessionWithASandbox(t *testing.T) {
	waker := newFakeWaker()
	h := newHarness(t, 2, func(c *Config) {
		c.WakeAdmission = allowHookWake
		c.Waker = waker
	})
	child, parent := h.run(0), h.run(1)
	waker.endTurn(parent)
	if err := h.svc.NotifyStored(context.Background(), child, parent, "Cloudfield keeps the checkout of your subsession", "", "child-kept:1"); err != nil {
		t.Fatal(err)
	}
	if got, want := waker.next(t), protocol.CoordInboxContext(1)+protocol.CoordReportReminder; got != want {
		t.Fatalf("wake prompt %q, want %q", got, want)
	}
}

// A stored notice to a session that ended reaches nobody, and says so: its
// sender must not count it told.
func TestAStoredNoticeToAnEndedSessionIsAnError(t *testing.T) {
	h := newHarness(t, 2)
	child, parent := h.run(0), h.run(1)
	now := time.Now()
	if _, err := h.db.UpdateRunStatus(t.Context(), parent, domain.RunInterrupted, "", "", nil, &now); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.NotifyStored(t.Context(), child, parent, "Cloudfield keeps the checkout of your subsession", "", "child-kept:1"); err == nil {
		t.Fatal("a notice to an ended session was reported delivered")
	}
}

// The wake finishes just after the receipt reads the old sandbox state.
type wakingRecipient struct{ *fakeWaker }

func (w wakingRecipient) Sandbox(run domain.RunID) protocol.RunSandbox {
	before := w.fakeWaker.Sandbox(run)
	if before.State == protocol.SandboxNone {
		w.mu.Lock()
		delete(w.unbuilt, run)
		w.idle[run] = false
		w.mu.Unlock()
	}
	return before
}

func TestReceiptWhileTheMessageStartsASandbox(t *testing.T) {
	w := newFakeWaker()
	h := newHarness(t, 1, func(c *Config) { c.Waker = wakingRecipient{w} })
	run := h.run(0)
	w.mu.Lock()
	w.unbuilt[run], w.idle[run] = true, true
	w.mu.Unlock()
	got, err := h.svc.receiptStatus(t.Context(), protocol.MethodCoordSend, run, domain.RunRunning)
	if err != nil || got != string(domain.RunRunning) {
		t.Fatalf("receipt after the sandbox started = %q, %v, want running", got, err)
	}
}
