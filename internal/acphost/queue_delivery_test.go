package acphost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"
)

type deliveries chan error

func (d deliveries) report(_ bool, err error) { d <- err }

func (d deliveries) next(t *testing.T) error {
	t.Helper()
	select {
	case err := <-d:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("no delivery report")
		return nil
	}
}

func (d deliveries) none(t *testing.T) {
	t.Helper()
	select {
	case err := <-d:
		t.Fatalf("reported before the agent took the prompt: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestQueuedPromptReportsDeliveryOrRefusal(t *testing.T) {
	t.Parallel()
	m := newMockAgent(t, loadFixture(t, "claude"))
	release := make(chan struct{})
	m.onPrompt = func(m *mockAgent, call promptCall) (any, *acp.RequestError) {
		switch {
		case strings.Contains(string(call.params.Prompt), "first"):
			<-release
		case strings.Contains(string(call.params.Prompt), "refused"):
			return nil, &acp.RequestError{Code: -32000, Message: "Authentication required"}
		}
		m.update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "ok"}})
		return map[string]any{"stopReason": "end_turn"}, nil
	}
	s, rec := startMock(t, m, Config{})
	if _, err := s.Prompt(context.Background(), textPrompt("first"), false, nil); err != nil {
		t.Fatal(err)
	}
	taken, refused := make(deliveries, 1), make(deliveries, 1)
	if r, err := s.Prompt(context.Background(), textPrompt("taken"), false, taken.report); err != nil || r.Outcome != OutcomeQueued {
		t.Fatalf("taken: %+v %v", r, err)
	}
	if r, err := s.Prompt(context.Background(), textPrompt("refused"), false, refused.report); err != nil || r.Outcome != OutcomeQueued {
		t.Fatalf("refused: %+v %v", r, err)
	}
	taken.none(t)
	close(release)
	if err := taken.next(t); err != nil {
		t.Fatalf("taken prompt: %v", err)
	}
	if err := refused.next(t); err == nil || !strings.Contains(err.Error(), "the agent refused the prompt") || !strings.Contains(err.Error(), "Authentication required") {
		t.Fatalf("refused prompt: %v", err)
	}
	rec.waitIdle(t)
}

func TestPromptsAreReportedInTheOrderTheAgentTookThem(t *testing.T) {
	m := newMockAgent(t, loadFixture(t, "claude"))
	release := make(chan struct{})
	m.onPrompt = func(_ *mockAgent, call promptCall) (any, *acp.RequestError) {
		if strings.Contains(string(call.params.Prompt), "first") {
			<-release
		}
		return map[string]any{"stopReason": "end_turn"}, nil
	}
	m.onSteer = func(*mockAgent, json.RawMessage) (any, *acp.RequestError) {
		return map[string]any{"outcome": OutcomeInjected}, nil
	}
	s, rec := startMock(t, m, Config{})
	reports := make(chan string, 3)
	report := func(name string) func(bool, error) {
		return func(queued bool, err error) { reports <- fmt.Sprintf("%s queued=%v err=%v", name, queued, err) }
	}
	next := func(want string) {
		t.Helper()
		select {
		case got := <-reports:
			if got != want {
				t.Fatalf("report %q, want %q", got, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("no report, want %q", want)
		}
	}

	go func() { _, _ = s.Prompt(context.Background(), textPrompt("first"), false, report("first")) }()
	for deadline := time.Now().Add(5 * time.Second); !m.called(acp.AgentMethodSessionPrompt); {
		if time.Now().After(deadline) {
			t.Fatal("the first prompt never reached the agent")
		}
		time.Sleep(time.Millisecond)
	}
	if r, err := s.Prompt(context.Background(), textPrompt("steered"), true, report("steered")); err != nil || r.Outcome != OutcomeInjected {
		t.Fatalf("steered: %+v %v", r, err)
	}
	if r, err := s.Prompt(context.Background(), textPrompt("queued"), false, report("queued")); err != nil || r.Outcome != OutcomeQueued {
		t.Fatalf("queued: %+v %v", r, err)
	}
	next("first queued=false err=<nil>")
	next("steered queued=false err=<nil>")
	select {
	case got := <-reports:
		t.Fatalf("reported before the agent took the queued prompt: %s", got)
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	next("queued queued=true err=<nil>")
	rec.waitIdle(t)
}

// The agent may answer a steer only after the turn it joined has ended and the
// next queued turn has started; that answer says nothing about the new turn.
func TestLateSteerAnswerDoesNotAcceptTheNextTurn(t *testing.T) {
	m := newMockAgent(t, loadFixture(t, "claude"))
	releaseFirst, answerSteer, refuseQueued := make(chan struct{}), make(chan struct{}), make(chan struct{})
	m.onPrompt = func(m *mockAgent, call promptCall) (any, *acp.RequestError) {
		if strings.Contains(string(call.params.Prompt), "queued") {
			<-refuseQueued
			return nil, &acp.RequestError{Code: -32000, Message: "Authentication required"}
		}
		m.update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "working"}})
		<-releaseFirst
		return map[string]any{"stopReason": "end_turn"}, nil
	}
	m.onSteer = func(*mockAgent, json.RawMessage) (any, *acp.RequestError) {
		<-answerSteer
		return map[string]any{"outcome": OutcomeInjected}, nil
	}
	s, rec := startMock(t, m, Config{})
	if _, err := s.Prompt(context.Background(), textPrompt("first"), false, nil); err != nil {
		t.Fatal(err)
	}
	queued := make(deliveries, 1)
	if r, err := s.Prompt(context.Background(), textPrompt("queued"), false, queued.report); err != nil || r.Outcome != OutcomeQueued {
		t.Fatalf("queued: %+v %v", r, err)
	}
	steered := make(chan error, 1)
	go func() {
		_, err := s.Prompt(context.Background(), textPrompt("steered"), true, nil)
		steered <- err
	}()
	received := func(method string, n int) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
			m.mu.Lock()
			got := 0
			for _, called := range m.methods {
				if called == method {
					got++
				}
			}
			m.mu.Unlock()
			if got >= n {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("the agent received %d %s, want %d", got, method, n)
			}
		}
	}
	received(methodSteering, 1)
	close(releaseFirst)
	received(acp.AgentMethodSessionPrompt, 2)
	close(answerSteer)
	if err := <-steered; err != nil {
		t.Fatal(err)
	}
	queued.none(t)
	close(refuseQueued)
	if err := queued.next(t); err == nil || !strings.Contains(err.Error(), "Authentication required") {
		t.Fatalf("queued prompt reported %v, want the agent's refusal", err)
	}
	rec.waitIdle(t)
}

// The session that adopts a detached one's agent takes the prompts the
// detached one had queued: with no turn running the first starts one, and
// the rest follow in order. The detached session reports none of them.
func TestRequeuedPromptsStartATurnAndFollowInOrder(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var took []string
	recorder := func(name string) func(*mockAgent, promptCall) (any, *acp.RequestError) {
		return func(_ *mockAgent, call promptCall) (any, *acp.RequestError) {
			mu.Lock()
			took = append(took, name+": "+string(call.params.Prompt))
			mu.Unlock()
			if strings.Contains(string(call.params.Prompt), "first") {
				<-call.ctx.Done()
				return nil, acp.NewRequestCancelled(nil)
			}
			return map[string]any{"stopReason": "end_turn"}, nil
		}
	}
	detachedAgent, adoptingAgent := newMockAgent(t, loadFixture(t, "claude")), newMockAgent(t, loadFixture(t, "claude"))
	detachedAgent.onPrompt, adoptingAgent.onPrompt = recorder("detached"), recorder("adopting")
	detached, _ := startMock(t, detachedAgent, Config{})
	adopting, rec := startMock(t, adoptingAgent, Config{})
	if _, err := detached.Prompt(context.Background(), textPrompt("first"), false, nil); err != nil {
		t.Fatal(err)
	}
	second, third := make(deliveries, 2), make(deliveries, 2)
	for _, p := range []struct {
		text string
		d    deliveries
	}{{"second", second}, {"third", third}} {
		if r, err := detached.Prompt(context.Background(), textPrompt(p.text), false, p.d.report); err != nil || r.Outcome != OutcomeQueued {
			t.Fatalf("%s: %+v %v", p.text, r, err)
		}
	}
	queued := detached.Detach()
	if len(queued) != 2 || queued[0].Text() != "second" || queued[1].Text() != "third" {
		t.Fatalf("Detach returned %d prompts, want second and third in order", len(queued))
	}
	_ = detachedAgent.stdout.Close()
	<-detached.Done()
	if !adopting.Requeue(queued) {
		t.Fatal("a live session refused the requeued prompts")
	}
	if err := second.next(t); err != nil {
		t.Fatalf("second: %v", err)
	}
	if err := third.next(t); err != nil {
		t.Fatalf("third: %v", err)
	}
	rec.waitIdle(t)
	second.none(t)
	third.none(t)
	mu.Lock()
	defer mu.Unlock()
	if len(took) != 3 || !strings.HasPrefix(took[0], "detached: ") || !strings.Contains(took[0], "first") ||
		!strings.HasPrefix(took[1], "adopting: ") || !strings.Contains(took[1], "second") ||
		!strings.HasPrefix(took[2], "adopting: ") || !strings.Contains(took[2], "third") {
		t.Fatalf("the agents took %q; want first on the detached one, then second and third on the adopting one", took)
	}
}

// A session whose agent went away takes no requeued prompt, and reports
// none: its caller tells their senders.
func TestAClosedSessionRefusesRequeuedPrompts(t *testing.T) {
	t.Parallel()
	detachedAgent, closedAgent := newMockAgent(t, loadFixture(t, "claude")), newMockAgent(t, loadFixture(t, "claude"))
	detachedAgent.onPrompt = func(_ *mockAgent, call promptCall) (any, *acp.RequestError) {
		<-call.ctx.Done()
		return nil, acp.NewRequestCancelled(nil)
	}
	detached, _ := startMock(t, detachedAgent, Config{})
	closed, _ := startMock(t, closedAgent, Config{})
	if _, err := detached.Prompt(context.Background(), textPrompt("first"), false, nil); err != nil {
		t.Fatal(err)
	}
	kept := make(deliveries, 1)
	if r, err := detached.Prompt(context.Background(), textPrompt("kept"), false, kept.report); err != nil || r.Outcome != OutcomeQueued {
		t.Fatalf("kept: %+v %v", r, err)
	}
	queued := detached.Detach()
	_ = closedAgent.stdout.Close()
	<-closed.Done()
	if closed.Requeue(queued) {
		t.Fatal("a closed session took the requeued prompts")
	}
	if st := closed.State(); st.Queued != 0 || st.TurnInFlight {
		t.Fatalf("the closed session after the refusal: %+v", st)
	}
	kept.none(t)
	if closedAgent.called(acp.AgentMethodSessionPrompt) {
		t.Fatal("the closed session's agent was prompted")
	}
}

func TestQueuedPromptReportsTheConnectionClosing(t *testing.T) {
	m := newMockAgent(t, loadFixture(t, "codex"))
	started := make(chan struct{})
	m.onPrompt = func(m *mockAgent, call promptCall) (any, *acp.RequestError) {
		m.update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "working"}})
		close(started)
		<-call.ctx.Done()
		return nil, acp.NewRequestCancelled(nil)
	}
	s, _ := startMock(t, m, Config{})
	if _, err := s.Prompt(context.Background(), textPrompt("first"), false, nil); err != nil {
		t.Fatal(err)
	}
	<-started
	lost := make(deliveries, 1)
	if r, err := s.Prompt(context.Background(), textPrompt("second"), false, lost.report); err != nil || r.Outcome != OutcomeQueued {
		t.Fatalf("second: %+v %v", r, err)
	}
	_ = m.stdout.Close()
	if err := lost.next(t); !errors.Is(err, ErrClosed) {
		t.Fatalf("lost prompt: %v", err)
	}
}

func TestQueuedPromptReportsABrokenAgentInputAsClosed(t *testing.T) {
	m := newMockAgent(t, loadFixture(t, "codex"))
	release := make(chan struct{})
	m.onPrompt = func(m *mockAgent, call promptCall) (any, *acp.RequestError) {
		m.update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "working"}})
		<-release
		return map[string]any{"stopReason": "end_turn"}, nil
	}
	s, _ := startMock(t, m, Config{})
	if _, err := s.Prompt(context.Background(), textPrompt("first"), false, nil); err != nil {
		t.Fatal(err)
	}
	lost := make(deliveries, 1)
	if r, err := s.Prompt(context.Background(), textPrompt("second"), false, lost.report); err != nil || r.Outcome != OutcomeQueued {
		t.Fatalf("second: %+v %v", r, err)
	}
	_ = m.stdin.Close()
	close(release)
	if err := lost.next(t); !errors.Is(err, ErrClosed) {
		t.Fatalf("lost prompt: %v", err)
	}
}

func TestBrokenAgentInputSettlesTheQueueWhileItsOutputStaysOpen(t *testing.T) {
	m := newMockAgent(t, loadFixture(t, "codex"))
	release := make(chan struct{})
	m.onPrompt = func(m *mockAgent, call promptCall) (any, *acp.RequestError) {
		m.update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "working"}})
		<-release
		return map[string]any{"stopReason": "end_turn"}, nil
	}
	path := filepath.Join(t.TempDir(), "run.items.jsonl")
	s, _ := startMock(t, m, Config{LogPath: path})
	if _, err := s.Prompt(context.Background(), textPrompt("first"), false, nil); err != nil {
		t.Fatal(err)
	}
	sent, waiting := make(deliveries, 1), make(deliveries, 1)
	for _, p := range []struct {
		text   string
		report deliveries
	}{{"second", sent}, {"third", waiting}} {
		if r, err := s.Prompt(context.Background(), textPrompt(p.text), false, p.report.report); err != nil || r.Outcome != OutcomeQueued {
			t.Fatalf("%s: %+v %v", p.text, r, err)
		}
	}
	_ = m.stdin.Close()
	close(release)
	for _, d := range []deliveries{sent, waiting} {
		select {
		case err := <-d:
			if !errors.Is(err, ErrClosed) {
				t.Fatalf("lost prompt: %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("a queued prompt waited for the agent's output to close")
		}
	}
	<-s.Done()
	log, err := OpenLogReadOnly(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = log.Close() }()
	its, err := log.ReadAfter(0, 0)
	if err != nil {
		t.Fatal(err)
	}
	var notice bool
	for _, it := range its {
		if it.Kind == KindNotice && strings.HasPrefix(it.Notice.Title, "Message not delivered") && it.Notice.Description == "third" {
			notice = true
		}
	}
	if !notice {
		t.Fatal("no Message not delivered notice for the third prompt")
	}
}

// withholdingAgent is an agent whose first turn runs until release closes,
// and the prompts it took.
func withholdingAgent(t *testing.T) (*mockAgent, chan struct{}, func() []string) {
	t.Helper()
	m := newMockAgent(t, loadFixture(t, "claude"))
	release := make(chan struct{})
	var mu sync.Mutex
	var took []string
	m.onPrompt = func(_ *mockAgent, call promptCall) (any, *acp.RequestError) {
		mu.Lock()
		took = append(took, string(call.params.Prompt))
		mu.Unlock()
		if strings.Contains(string(call.params.Prompt), "first") {
			<-release
		}
		return map[string]any{"stopReason": "end_turn"}, nil
	}
	return m, release, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), took...)
	}
}

func tookText(took []string, text string) bool {
	for _, p := range took {
		if strings.Contains(p, text) {
			return true
		}
	}
	return false
}

// A session that withholds people's messages starts no turn on one queued
// behind its turn and takes no new one, while a prompt the server sends
// still runs.
func TestWithheldSessionStartsNoQueuedMessage(t *testing.T) {
	t.Parallel()
	m, release, took := withholdingAgent(t)
	var withheld atomic.Bool
	s, rec := startMock(t, m, Config{Withheld: withheld.Load})
	if _, err := s.Prompt(context.Background(), textPrompt("first"), false, nil); err != nil {
		t.Fatal(err)
	}
	person, server := make(deliveries, 1), make(deliveries, 1)
	if r, err := s.Prompt(WithTag(context.Background(), "msg-1"), textPrompt("from a person"), false, person.report); err != nil || r.Outcome != OutcomeQueued {
		t.Fatalf("person: %+v %v", r, err)
	}
	if r, err := s.Prompt(context.Background(), textPrompt("from the server"), false, server.report); err != nil || r.Outcome != OutcomeQueued {
		t.Fatalf("server: %+v %v", r, err)
	}
	withheld.Store(true)
	if _, err := s.Prompt(WithTag(context.Background(), "msg-2"), textPrompt("sent while withheld"), false, nil); !errors.Is(err, ErrWithheld) {
		t.Fatalf("a person's message while withheld: %v, want ErrWithheld", err)
	}
	close(release)
	if err := person.next(t); !errors.Is(err, ErrWithheld) {
		t.Fatalf("the person's queued message reported %v, want ErrWithheld", err)
	}
	if err := server.next(t); err != nil {
		t.Fatalf("the server's prompt: %v", err)
	}
	rec.waitIdle(t)
	if got := took(); tookText(got, "from a person") || tookText(got, "sent while withheld") || !tookText(got, "from the server") {
		t.Fatalf("the agent took %q; want the server's prompt and no person's message", got)
	}
}

// Withhold takes every person's message off the queue behind the turn and
// tells nobody until the caller does.
func TestWithholdTakesThePeoplesMessagesOffTheQueue(t *testing.T) {
	t.Parallel()
	m, release, took := withholdingAgent(t)
	s, rec := startMock(t, m, Config{})
	if _, err := s.Prompt(context.Background(), textPrompt("first"), false, nil); err != nil {
		t.Fatal(err)
	}
	person, server := make(deliveries, 1), make(deliveries, 1)
	if _, err := s.Prompt(WithTag(context.Background(), "msg-1"), textPrompt("from a person"), false, person.report); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Prompt(context.Background(), textPrompt("from the server"), false, server.report); err != nil {
		t.Fatal(err)
	}
	taken := s.Withhold()
	if len(taken) != 1 || taken[0].Tag() != "msg-1" {
		t.Fatalf("Withhold took %d prompts, want msg-1 alone", len(taken))
	}
	if st := s.State(); st.Queued != 1 {
		t.Fatalf("%d prompts left queued, want the server's", st.Queued)
	}
	person.none(t)
	taken[0].Withheld()
	if err := person.next(t); !errors.Is(err, ErrWithheld) {
		t.Fatalf("the person's message reported %v, want ErrWithheld", err)
	}
	close(release)
	if err := server.next(t); err != nil {
		t.Fatalf("the server's prompt: %v", err)
	}
	rec.waitIdle(t)
	if got := took(); tookText(got, "from a person") {
		t.Fatalf("the agent took %q", got)
	}
}

// The session that adopts a saved one's agent takes no person's message
// from it while withheld; the server's prompts still start their turn.
func TestRequeueDropsMessagesWhileWithheld(t *testing.T) {
	t.Parallel()
	detachedAgent, release, _ := withholdingAgent(t)
	adoptingAgent, _, took := withholdingAgent(t)
	detached, _ := startMock(t, detachedAgent, Config{})
	adopting, rec := startMock(t, adoptingAgent, Config{Withheld: func() bool { return true }})
	t.Cleanup(func() { close(release) })
	if _, err := detached.Prompt(context.Background(), textPrompt("first"), false, nil); err != nil {
		t.Fatal(err)
	}
	person, server := make(deliveries, 1), make(deliveries, 1)
	if _, err := detached.Prompt(WithTag(context.Background(), "msg-1"), textPrompt("from a person"), false, person.report); err != nil {
		t.Fatal(err)
	}
	if _, err := detached.Prompt(context.Background(), textPrompt("from the server"), false, server.report); err != nil {
		t.Fatal(err)
	}
	if !adopting.Requeue(detached.Detach()) {
		t.Fatal("a live session refused the requeued prompts")
	}
	if err := person.next(t); !errors.Is(err, ErrWithheld) {
		t.Fatalf("the person's message reported %v, want ErrWithheld", err)
	}
	if err := server.next(t); err != nil {
		t.Fatalf("the server's prompt: %v", err)
	}
	rec.waitIdle(t)
	if got := took(); tookText(got, "from a person") || !tookText(got, "from the server") {
		t.Fatalf("the adopting agent took %q; want the server's prompt alone", got)
	}
}
