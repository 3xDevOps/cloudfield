package acphost

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"
)

// steerQueuedAgent runs a first turn until release closes and records the
// text of every prompt and steer the agent receives.
type steerQueuedAgent struct {
	*mockAgent
	release chan struct{}
	mu      sync.Mutex
	took    []string
	// confirmed lists the tags Config.Confirm got, in order.
	confirmed []string
}

func newSteerQueuedAgent(t *testing.T, fix fixture, onSteer func(*mockAgent, json.RawMessage) (any, *acp.RequestError)) *steerQueuedAgent {
	a := &steerQueuedAgent{mockAgent: newMockAgent(t, fix), release: make(chan struct{})}
	a.onPrompt = func(_ *mockAgent, call promptCall) (any, *acp.RequestError) {
		a.record("prompt", call.params.Prompt)
		if strings.Contains(string(call.params.Prompt), "first") {
			<-a.release
		}
		return map[string]any{"stopReason": "end_turn"}, nil
	}
	a.onSteer = func(m *mockAgent, params json.RawMessage) (any, *acp.RequestError) {
		var p struct {
			Prompt json.RawMessage `json:"prompt"`
		}
		_ = json.Unmarshal(params, &p)
		a.record("steer", p.Prompt)
		return onSteer(m, params)
	}
	return a
}

func (a *steerQueuedAgent) record(how string, prompt json.RawMessage) {
	var blocks []acp.ContentBlock
	_ = json.Unmarshal(prompt, &blocks)
	a.mu.Lock()
	defer a.mu.Unlock()
	a.took = append(a.took, how+" "+blocksText(blocks))
}

func (a *steerQueuedAgent) received() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.took...)
}

func (a *steerQueuedAgent) await(t *testing.T, want ...string) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		got := a.received()
		if strings.Join(got, "|") == strings.Join(want, "|") {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the agent received %q, want %q", got, want)
		}
	}
}

func injected(*mockAgent, json.RawMessage) (any, *acp.RequestError) {
	return map[string]any{"outcome": OutcomeInjected}, nil
}

// queueBehindFirst starts the first turn and queues each text under its own
// tag, returning their delivery reports.
func queueBehindFirst(t *testing.T, s *Session, a *steerQueuedAgent, texts ...string) map[string]deliveries {
	t.Helper()
	if _, err := s.Prompt(context.Background(), textPrompt("first"), false, nil); err != nil {
		t.Fatal(err)
	}
	a.await(t, "prompt first")
	reports := map[string]deliveries{}
	for _, text := range texts {
		reports[text] = make(deliveries, 2)
		if r, err := s.Prompt(WithTag(context.Background(), text), textPrompt(text), false, reports[text].report); err != nil || r.Outcome != OutcomeQueued {
			t.Fatalf("queue %s: %+v %v", text, r, err)
		}
	}
	return reports
}

func TestLateOverlapNoticeNeverStartsAnotherTurn(t *testing.T) {
	t.Parallel()
	a := newSteerQueuedAgent(t, loadFixture(t, "claude"), func(*mockAgent, json.RawMessage) (any, *acp.RequestError) {
		return map[string]any{"outcome": "promptRequired"}, nil
	})
	s, _ := startMock(t, a.mockAgent, Config{})
	if sent, err := s.SteerNotice(t.Context(), "idle"); sent || err != nil {
		t.Fatalf("idle steer: %v, %v", sent, err)
	}
	queueBehindFirst(t, s, a)
	defer close(a.release)
	if sent, err := s.SteerNotice(t.Context(), "overlap"); sent || err != nil || s.State().Queued != 0 {
		t.Fatalf("late steer: sent=%v err=%v queued=%d", sent, err, s.State().Queued)
	}
	a.await(t, "prompt first", "steer overlap")
}

func TestSteerQueuedDeliversOnceAndKeepsTheRestInOrder(t *testing.T) {
	t.Parallel()
	a := newSteerQueuedAgent(t, loadFixture(t, "claude"), injected)
	s, rec := startMock(t, a.mockAgent, Config{})
	reports := queueBehindFirst(t, s, a, "a", "b", "c")
	if r, err := s.SteerQueued(context.Background(), "b"); err != nil || r.Outcome != OutcomeInjected {
		t.Fatalf("SteerQueued = %+v, %v", r, err)
	}
	if err := reports["b"].next(t); err != nil {
		t.Fatalf("b reported %v", err)
	}
	if _, err := s.SteerQueued(context.Background(), "b"); !errors.Is(err, ErrNotQueued) {
		t.Fatalf("a second SteerQueued = %v, want ErrNotQueued", err)
	}
	if got := s.State().Queued; got != 2 {
		t.Fatalf("queued = %d, want a and c", got)
	}
	close(a.release)
	a.await(t, "prompt first", "steer b", "prompt a", "prompt c")
	for _, text := range []string{"a", "c"} {
		if err := reports[text].next(t); err != nil {
			t.Fatalf("%s reported %v", text, err)
		}
	}
	rec.waitIdle(t)
	reports["b"].none(t)
}

func TestSteerQueuedSendsNothingForAPromptNotQueued(t *testing.T) {
	t.Parallel()
	a := newSteerQueuedAgent(t, loadFixture(t, "claude"), injected)
	s, _ := startMock(t, a.mockAgent, Config{})
	reports := queueBehindFirst(t, s, a, "a")
	for _, tag := range []string{"missing", ""} {
		if _, err := s.SteerQueued(context.Background(), tag); !errors.Is(err, ErrNotQueued) {
			t.Fatalf("SteerQueued(%q) = %v, want ErrNotQueued", tag, err)
		}
	}
	if a.called(methodSteering) || s.State().Queued != 1 {
		t.Fatalf("steered %v, queued %d; want nothing sent and a still queued", a.called(methodSteering), s.State().Queued)
	}
	close(a.release)
	if err := reports["a"].next(t); err != nil {
		t.Fatal(err)
	}
}

func TestSteerQueuedLeavesThePromptQueuedForAnAgentWithoutSteering(t *testing.T) {
	t.Parallel()
	fix := loadFixture(t, "claude")
	var init map[string]json.RawMessage
	if err := json.Unmarshal(fix.Initialize, &init); err != nil {
		t.Fatal(err)
	}
	delete(init, "_meta")
	var err error
	if fix.Initialize, err = json.Marshal(init); err != nil {
		t.Fatal(err)
	}
	a := newSteerQueuedAgent(t, fix, injected)
	s, _ := startMock(t, a.mockAgent, Config{})
	if s.Info().Steering {
		t.Fatal("the fixture still advertises steering")
	}
	reports := queueBehindFirst(t, s, a, "a")
	if _, err := s.SteerQueued(context.Background(), "a"); !errors.Is(err, ErrNoSteering) {
		t.Fatalf("SteerQueued = %v, want ErrNoSteering", err)
	}
	if s.State().Queued != 1 {
		t.Fatal("the prompt left the queue")
	}
	close(a.release)
	a.await(t, "prompt first", "prompt a")
	if err := reports["a"].next(t); err != nil {
		t.Fatal(err)
	}
}

// The turn ends while the steer is on its way, so the agent answers
// promptRequired: the prompt starts the next turn, once.
func TestSteerQueuedStartsATurnWhenTheTurnEndedMeanwhile(t *testing.T) {
	t.Parallel()
	answer := make(chan struct{})
	a := newSteerQueuedAgent(t, loadFixture(t, "claude"), func(*mockAgent, json.RawMessage) (any, *acp.RequestError) {
		<-answer
		return map[string]any{"outcome": "promptRequired"}, nil
	})
	s, rec := startMock(t, a.mockAgent, Config{})
	reports := queueBehindFirst(t, s, a, "a")
	steered := make(chan error, 1)
	go func() {
		r, err := s.SteerQueued(context.Background(), "a")
		if err == nil && r.Outcome != OutcomeSent {
			err = errors.New("outcome " + r.Outcome)
		}
		steered <- err
	}()
	a.await(t, "prompt first", "steer a")
	close(a.release)
	rec.waitIdle(t)
	close(answer)
	if err := <-steered; err != nil {
		t.Fatal(err)
	}
	if err := reports["a"].next(t); err != nil {
		t.Fatal(err)
	}
	rec.waitIdle(t)
	a.await(t, "prompt first", "steer a", "prompt a")
	reports["a"].none(t)
}

// A steer the agent answered with an error may have reached it: the prompt
// is not queued again, so the turn's end does not send it a second time.
func TestSteerQueuedDoesNotQueueAgainAfterAFailedSteer(t *testing.T) {
	t.Parallel()
	a := newSteerQueuedAgent(t, loadFixture(t, "claude"), func(*mockAgent, json.RawMessage) (any, *acp.RequestError) {
		return nil, &acp.RequestError{Code: -32603, Message: "steer failed"}
	})
	s, rec := startMock(t, a.mockAgent, Config{})
	reports := queueBehindFirst(t, s, a, "a", "b")
	if _, err := s.SteerQueued(context.Background(), "a"); err == nil || !strings.Contains(err.Error(), "steer failed") {
		t.Fatalf("SteerQueued = %v, want the agent's error", err)
	}
	if s.State().Queued != 1 {
		t.Fatalf("queued = %d, want b alone", s.State().Queued)
	}
	close(a.release)
	if err := reports["b"].next(t); err != nil {
		t.Fatal(err)
	}
	rec.waitIdle(t)
	a.await(t, "prompt first", "steer a", "prompt b")
	reports["a"].none(t)
}

// A detach while the steer is out hands on the queue without the prompt;
// the agent then refuses the steer, so the prompt is reported unsent rather
// than left with nobody to send or settle it.
func TestSteerQueuedReportsThePromptUnsentWhenTheSessionDetachedMeanwhile(t *testing.T) {
	t.Parallel()
	answer := make(chan struct{})
	a := newSteerQueuedAgent(t, loadFixture(t, "claude"), func(*mockAgent, json.RawMessage) (any, *acp.RequestError) {
		<-answer
		return map[string]any{"outcome": "promptRequired"}, nil
	})
	s, _ := startMock(t, a.mockAgent, Config{})
	defer close(a.release)
	reports := queueBehindFirst(t, s, a, "a")
	steered := make(chan error, 1)
	go func() {
		_, err := s.SteerQueued(context.Background(), "a")
		steered <- err
	}()
	a.await(t, "prompt first", "steer a")
	if handed := s.Detach(); len(handed) != 0 {
		t.Fatalf("Detach handed on %d prompts, want none", len(handed))
	}
	close(answer)
	if err := <-steered; !errors.Is(err, ErrPromptUnsent) {
		t.Fatalf("SteerQueued = %v, want ErrPromptUnsent", err)
	}
	if err := reports["a"].next(t); !errors.Is(err, ErrClosed) {
		t.Fatalf("a reported %v, want ErrClosed", err)
	}
}

// A queued prompt's notice is recorded once: its mark travels with it to
// the session that adopts it, and a prompt no longer queued gets none.
func TestNoticeQueuedRecordsOncePerPrompt(t *testing.T) {
	t.Parallel()
	detachedAgent := newSteerQueuedAgent(t, loadFixture(t, "claude"), injected)
	adoptingAgent := newSteerQueuedAgent(t, loadFixture(t, "claude"), injected)
	detached, _ := startMock(t, detachedAgent.mockAgent, Config{})
	adopting, _ := startMock(t, adoptingAgent.mockAgent, Config{})
	defer close(detachedAgent.release)
	defer close(adoptingAgent.release)
	queueBehindFirst(t, detached, detachedAgent, "a")
	n := Notice{Severity: "info", Title: "Message queued behind the turn", Description: "a"}
	if ok, err := detached.NoticeQueued("a", n); !ok || err != nil {
		t.Fatalf("first notice = %v, %v; want recorded", ok, err)
	}
	if ok, err := detached.NoticeQueued("a", n); ok || err != nil {
		t.Fatalf("second notice = %v, %v; want none", ok, err)
	}
	if ok, err := detached.NoticeQueued("gone", n); ok || err != nil {
		t.Fatalf("notice of a prompt not queued = %v, %v; want none", ok, err)
	}
	queued := detached.Detach()
	if _, err := adopting.Prompt(context.Background(), textPrompt("first"), false, nil); err != nil {
		t.Fatal(err)
	}
	adoptingAgent.await(t, "prompt first")
	if !adopting.Requeue(queued) {
		t.Fatal("the adopting session refused the prompts")
	}
	if b := adopting.QueuedBehind(); len(b) != 1 || !b[0].Noticed {
		t.Fatalf("adopted queue = %+v, want a noticed", b)
	}
	if ok, err := adopting.NoticeQueued("a", n); ok || err != nil {
		t.Fatalf("notice after adoption = %v, %v; want none", ok, err)
	}
	if got := ofKind(items(t, adopting), KindNotice); len(got) != 0 {
		t.Fatalf("the adopting session recorded %d notices", len(got))
	}
}

// A prompt that waited for a turn to end is built again by its sender as
// it is sent: at a steer of it, and at the turn it starts in the session
// that adopts it; each says once when the agent has it. A prompt that
// started its turn at once is sent as given.
func TestAQueuedPromptIsBuiltAgainWhenSent(t *testing.T) {
	t.Parallel()
	detachedAgent := newSteerQueuedAgent(t, loadFixture(t, "claude"), injected)
	adoptingAgent := newSteerQueuedAgent(t, loadFixture(t, "claude"), injected)
	detached, _ := startMock(t, detachedAgent.mockAgent, Config{})
	adopting, _ := startMock(t, adoptingAgent.mockAgent, Config{})
	defer close(detachedAgent.release)
	var done atomic.Int32
	rebuild := WithRebuild(context.Background(), func(_ context.Context, blocks []acp.ContentBlock) ([]acp.ContentBlock, func()) {
		return append(slices.Clip(blocks), acp.TextBlock(" as it stands")), func() { done.Add(1) }
	})
	if _, err := detached.Prompt(rebuild, textPrompt("first"), false, nil); err != nil {
		t.Fatal(err)
	}
	detachedAgent.await(t, "prompt first")
	for _, text := range []string{"a", "b"} {
		if r, err := detached.Prompt(WithTag(rebuild, text), textPrompt(text), false, nil); err != nil || r.Outcome != OutcomeQueued {
			t.Fatalf("queue %s: %+v %v", text, r, err)
		}
	}
	if r, err := detached.SteerQueued(context.Background(), "b"); err != nil || r.Outcome != OutcomeInjected {
		t.Fatalf("SteerQueued = %+v, %v", r, err)
	}
	detachedAgent.await(t, "prompt first", "steer b as it stands")
	queued := detached.Detach()
	if _, err := adopting.Prompt(context.Background(), textPrompt("first"), false, nil); err != nil {
		t.Fatal(err)
	}
	adoptingAgent.await(t, "prompt first")
	if !adopting.Requeue(queued) {
		t.Fatal("the adopting session refused the prompts")
	}
	close(adoptingAgent.release)
	adoptingAgent.await(t, "prompt first", "prompt a as it stands")
	waitFor(t, "each rebuilt prompt's end", func() bool { return done.Load() == 2 })
}

// While the agent waits for an answer to its request nothing is steered: a
// message sent for the turn, and one Deliver now asked for, wait and join
// the turn once the agent works on with the answer. One sent to wait for
// the turn's end still does.
func TestASteerWaitsForTheAgentsRequestToBeAnswered(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		steer func(*mockAgent, json.RawMessage) (any, *acp.RequestError)
		fails bool
	}{
		"injected": {steer: injected},
		"failed": {fails: true, steer: func(*mockAgent, json.RawMessage) (any, *acp.RequestError) {
			return nil, &acp.RequestError{Code: -32603, Message: "steer failed"}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := newSteerQueuedAgent(t, loadFixture(t, "claude"), tc.steer)
			prompt, working := a.onPrompt, make(chan struct{})
			a.onPrompt = func(m *mockAgent, call promptCall) (any, *acp.RequestError) {
				if strings.Contains(string(call.params.Prompt), "first") {
					a.record("prompt", call.params.Prompt)
					if _, err := m.request(call.ctx, acp.ClientMethodSessionRequestPermission, m.permissionRequest()); err != nil {
						t.Error(err)
					}
					a.record("answered", nil)
					<-working
					m.chunk("on with it")
					<-a.release
					return map[string]any{"stopReason": "end_turn"}, nil
				}
				return prompt(m, call)
			}
			s, rec := startMock(t, a.mockAgent, Config{})
			reports := queueBehindFirst(t, s, a, "later", "now")
			for deadline := time.Now().Add(5 * time.Second); len(s.State().Pending) == 0; time.Sleep(time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatal("no request opened")
				}
			}
			if _, err := s.SteerQueued(context.Background(), "now"); !errors.Is(err, ErrRequestOpen) {
				t.Fatalf("SteerQueued = %v, want ErrRequestOpen", err)
			}
			sent := make(deliveries, 2)
			if r, err := s.Prompt(WithTag(context.Background(), "sent"), textPrompt("sent"), true, sent.report); err != nil || r.Outcome != OutcomeQueued {
				t.Fatalf("steer = %+v, %v; want queued", r, err)
			}
			a.await(t, "prompt first")
			if err := s.Answer(s.State().Pending[0].ID, "allow", nil); err != nil {
				t.Fatal(err)
			}
			a.await(t, "prompt first", "answered ")
			// Sent before the agent works on, it does not pass the ones that wait.
			after := make(deliveries, 2)
			if r, err := s.Prompt(WithTag(context.Background(), "after"), textPrompt("after"), true, after.report); err != nil || r.Outcome != OutcomeQueued {
				t.Fatalf("steer after the answer = %+v, %v; want queued", r, err)
			}
			close(working)
			a.await(t, "prompt first", "answered ", "steer now", "steer sent", "steer after")
			for _, d := range []deliveries{reports["now"], sent, after} {
				if err := d.next(t); errors.Is(err, ErrPromptUnaccepted) != tc.fails || (err != nil) != tc.fails {
					t.Fatalf("reported %v, want a failure %v", err, tc.fails)
				}
			}
			close(a.release)
			a.await(t, "prompt first", "answered ", "steer now", "steer sent", "steer after", "prompt later")
			rec.waitIdle(t)
		})
	}
}

// A steer that waits for a request to be answered stays queued, with nothing
// sent, when the agent asks again at once, and when the turn is interrupted:
// it then starts a turn of its own, though the agent still reports on the
// one that ends.
func TestAWaitingSteerIsNotSentIntoAnotherRequestOrAnInterruptedTurn(t *testing.T) {
	t.Parallel()
	a := newSteerQueuedAgent(t, loadFixture(t, "claude"), injected)
	prompt := a.onPrompt
	a.onPrompt = func(m *mockAgent, call promptCall) (any, *acp.RequestError) {
		if !strings.Contains(string(call.params.Prompt), "first") {
			return prompt(m, call)
		}
		a.record("prompt", call.params.Prompt)
		for range 5 {
			if _, err := m.request(call.ctx, acp.ClientMethodSessionRequestPermission, m.permissionRequest()); err != nil {
				t.Error(err)
			}
		}
		m.chunk("stopping")
		<-a.release
		return map[string]any{"stopReason": "cancelled"}, nil
	}
	s, rec := startMock(t, a.mockAgent, Config{})
	queueBehindFirst(t, s, a)
	pending := func() string {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
			if open := s.State().Pending; len(open) > 0 {
				return open[0].ID
			}
			if time.Now().After(deadline) {
				t.Fatal("no request opened")
			}
		}
	}
	id := pending()
	if r, err := s.Prompt(WithTag(context.Background(), "held"), textPrompt("held"), true, nil); err != nil || r.Outcome != OutcomeQueued {
		t.Fatalf("steer = %+v, %v; want queued", r, err)
	}
	for range 4 {
		if err := s.Answer(id, "allow", nil); err != nil {
			t.Fatal(err)
		}
		id = pending()
	}
	if err := s.Cancel(t.Context()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the interrupted turn's last output", func() bool { return strings.Contains(messageText(items(t, s), "assistant"), "stopping") })
	time.Sleep(20 * time.Millisecond)
	a.await(t, "prompt first")
	close(a.release)
	a.await(t, "prompt first", "prompt held")
	rec.waitIdle(t)
}

type blockedKeeper struct {
	net.Conn
	writing chan struct{}
}

func (w blockedKeeper) Write(p []byte) (int, error) {
	select {
	case w.writing <- struct{}{}:
	default:
	}
	return w.Conn.Write(p)
}
func (w blockedKeeper) WriteTagged(p []byte, tag string, turn int64) (int, error) {
	return w.Write(p)
}
func (w blockedKeeper) Handled(uint64) {}
func (w blockedKeeper) AbortWrite()    { _ = w.Close() }

func TestSteerDeadlineIncludesEarlierWrite(t *testing.T) {
	near, far := net.Pipe()
	defer func() { _ = far.Close() }()
	out, in := io.Pipe()
	defer func() { _ = out.Close() }()
	w := blockedKeeper{near, make(chan struct{}, 1)}
	c := &Conn{w: &agentInput{WriteCloser: w, output: in}}
	c.rpc = acp.NewConnection(nil, c.w, out)
	c.sessionID.Store("session")
	go func() { _ = c.rpc.SendNotification(t.Context(), "earlier", nil) }()
	<-w.writing
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := c.steer(ctx, nil, "queued"); done <- err }()
	select {
	case err := <-done:
		if err == nil || ctx.Err() == nil {
			t.Fatalf("steer = %v, deadline = %v", err, ctx.Err())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("steer still waits behind the earlier write")
	}
}

func TestConcurrentSteerCannotCancelEarlierWrite(t *testing.T) {
	near, far := net.Pipe()
	defer func() { _ = far.Close() }()
	out, in := io.Pipe()
	defer func() { _ = out.Close() }()
	w := blockedKeeper{near, make(chan struct{}, 1)}
	c := &Conn{w: &agentInput{WriteCloser: w, output: in}}
	c.rpc = acp.NewConnection(nil, c.w, out)
	c.sessionID.Store("session")
	first, stop := context.WithTimeout(t.Context(), 3*time.Second)
	defer stop()
	done := make(chan error, 1)
	go func() { _, err := c.steer(first, nil, "waiting"); done <- err }()
	<-w.writing
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if _, err := c.steer(ctx, nil, "now"); !errors.Is(err, context.DeadlineExceeded) || first.Err() != nil {
		t.Errorf("second steer = %v, first context = %v", err, first.Err())
	}
	if err := far.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Error(err)
	} else if _, err := far.Read(make([]byte, 1)); err != nil {
		t.Errorf("earlier write interrupted by second steer: %v", err)
	}
	stop()
	<-done
}

func TestSteerQueuedExpiresBehindNoticeAndDrainsOnce(t *testing.T) {
	a := newSteerQueuedAgent(t, loadFixture(t, "claude"), injected)
	var taken atomic.Int32
	s, rec := startMock(t, a.mockAgent, Config{Take: func(string) error {
		taken.Add(1)
		return nil
	}})
	reports := queueBehindFirst(t, s, a, "queued")
	notice := make(chan error, 1)
	func() {
		s.conn.w.mu.Lock()
		defer s.conn.w.mu.Unlock()
		go func() {
			_, err := s.SteerNotice(t.Context(), "notice")
			notice <- err
		}()
		waitFor(t, "the notice to reserve the write", func() bool {
			if !s.conn.steerWrite.TryLock() {
				return true
			}
			s.conn.steerWrite.Unlock()
			return false
		})
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer cancel()
		if _, err := s.SteerQueued(ctx, "queued"); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("queued steer = %v, want deadline exceeded", err)
		}
		if taken.Load() != 0 || s.State().Queued != 1 {
			t.Errorf("before drain: taken %d, queued %d", taken.Load(), s.State().Queued)
		}
	}()
	if err := <-notice; err != nil {
		t.Error(err)
	}
	close(a.release)
	rec.waitIdle(t)
	a.await(t, "prompt first", "steer notice", "prompt queued")
	if err := reports["queued"].next(t); err != nil || taken.Load() != 1 {
		t.Fatalf("drain: taken %d, delivery %v", taken.Load(), err)
	}
	reports["queued"].none(t)
}
