package acphost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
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

func TestClaudeProfilePromptErrors(t *testing.T) {
	const missing = "Internal error: API Error: Credentials file not found at /home/a/.config/anthropic/credentials/work.json: Error: ENOENT: no such file or directory"
	for _, tc := range []struct {
		name, message string
		claude, auth  bool
	}{
		{"named profile", missing, true, true},
		{"expired profile", "Internal error: Login expired · Run /login to sign in again, or re-authenticate your Anthropic profile", true, true},
		{"another agent", missing, false, false},
		{"unrelated file", "Internal error: API Error: Credentials file not found at /workspace/settings.json: Error: ENOENT: no such file or directory", true, false},
		{"other internal error", "Internal error: API Error: overloaded", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newMockAgent(t, loadFixture(t, "claude"))
			m.onPrompt = func(*mockAgent, promptCall) (any, *acp.RequestError) {
				return nil, &acp.RequestError{Code: -32603, Message: tc.message}
			}
			s, rec := startMock(t, m, Config{ClaudeCode: tc.claude})
			_, err := s.Prompt(t.Context(), textPrompt("go"), false, nil)
			rec.waitIdle(t)
			rec.mu.Lock()
			defer rec.mu.Unlock()
			for _, got := range []error{err, rec.failed} {
				if !Refused(got) || !strings.Contains(got.Error(), tc.message) || strings.Contains(got.Error(), "Authentication required") || AuthRequired(got) != tc.auth {
					t.Fatalf("refusal = %v, want original error and auth required = %t", got, tc.auth)
				}
			}
		})
	}
}

func TestMailWakeRefusalSurvivesAQueuedPrompt(t *testing.T) {
	m := newMockAgent(t, loadFixture(t, "claude"))
	release := make(chan struct{})
	m.onPrompt = func(m *mockAgent, _ promptCall) (any, *acp.RequestError) {
		m.update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "sign-in failed"}})
		<-release
		return nil, acp.NewAuthRequired(nil)
	}
	var results []bool
	s, rec := startMock(t, m, Config{OnMailWakeEnd: func(refused bool) { results = append(results, refused) }})
	if ok, err := s.PromptIdle(WithMailWake(t.Context()), textPrompt("mail"), nil); err != nil || !ok {
		t.Fatalf("wake = %t, %v", ok, err)
	}
	r, err := s.Prompt(t.Context(), textPrompt("from the member"), false, nil)
	close(release)
	if err != nil || r.Outcome != OutcomeQueued {
		t.Fatalf("member prompt = %+v, %v", r, err)
	}
	if reason := rec.waitIdle(t); reason != "error" || len(results) != 1 || !results[0] {
		t.Fatalf("end = %s, mail outcomes = %v, want just the refused wake", reason, results)
	}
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
