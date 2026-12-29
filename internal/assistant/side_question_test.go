package assistant

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
	"github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

type questionHost struct {
	*mockHost
	prepare func(context.Context, domain.MemberID) (runtime.ExecIdentity, error)
	answer  func(context.Context, runtime.ExecIdentity, string, []byte) (string, error)
	noLogin bool
}

func (h *questionHost) AssistantLoginFound(_ domain.MemberID, agent string) (bool, error) {
	return agent == "claude" && !h.noLogin, nil
}

func (h *questionHost) PrepareAssistantSideQuestion(ctx context.Context, member domain.MemberID) (runtime.ExecIdentity, error) {
	if h.prepare != nil {
		return h.prepare(ctx, member)
	}
	h.mu.Lock()
	h.running = true
	h.mu.Unlock()
	return runtime.ExecIdentity{ContainerID: "fresh-" + runtime.ID(member)}, nil
}

func (h *questionHost) AnswerAssistantSideQuestion(ctx context.Context, id runtime.ExecIdentity, model string, prompt []byte) (string, error) {
	return h.answer(ctx, id, model, prompt)
}

func questionAssistant(t *testing.T, h *questionHost) (*Service, domain.MemberID) {
	t.Helper()
	w := newIdleWorld(t)
	h.mockHost = w.host
	s := New(Config{Dir: w.dir, Store: w.db, Host: h, Caller: func(domain.MemberID) tools.Caller { return agentLister{} }})
	t.Cleanup(func() { _ = s.Close() })
	return s, w.member
}

func TestSideQuestionUsesLiveModelWithoutPromptingAssistant(t *testing.T) {
	h := &questionHost{}
	s, id := questionAssistant(t, h)
	live, err := s.ensure(t.Context(), id, "claude")
	if err != nil {
		t.Fatal(err)
	}
	before, err := s.stored(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	model := live.acp.Model()
	if model == "" {
		t.Fatal("mock adapter reported no model")
	}
	// A pending model choice must not be applied by a side question.
	if err = s.cfg.Store.PutAssistantSettings(t.Context(), id, store.AssistantSettings{ModelAgent: "claude", Model: "pending"}); err != nil {
		t.Fatal(err)
	}
	exec := h.started()[0]
	h.prepare = func(_ context.Context, member domain.MemberID) (runtime.ExecIdentity, error) {
		if !exec.stopped() || member != id {
			t.Fatal("did not stop the idle adapter before preparing the asker's clean container")
		}
		return runtime.ExecIdentity{ContainerID: "verified"}, nil
	}
	h.answer = func(_ context.Context, identity runtime.ExecIdentity, got string, p []byte) (string, error) {
		if identity.ContainerID != "verified" || got != model || string(p) != "private question" {
			t.Error("question did not use the asker's execution identity, running model and prompt")
		}
		return "separate answer", nil
	}
	got, err := s.AnswerSideQuestion(t.Context(), id, []byte("private question"))
	if err != nil || got != "separate answer" {
		t.Fatalf("side answer = %q, %v", got, err)
	}
	after, err := s.stored(t.Context(), id)
	if err != nil || after.Agent != before.Agent || after.Generation != before.Generation || after.HarnessSessionID != before.HarnessSessionID || after.ExecIdentity != "" {
		t.Fatalf("conversation changed: %+v -> %+v, %v", before, after, err)
	}
	if len(exec.agent.Prompts()) != 0 || len(h.started()) != 1 {
		t.Fatal("side question started or prompted an adapter")
	}
	if running, _ := h.containers(); running {
		t.Fatal("side container survived the answer")
	}
}

func TestSideQuestionDoesNotStartOrSwitchAgents(t *testing.T) {
	db := newMemStore()
	h := &questionHost{mockHost: &mockHost{}}
	s := New(Config{Store: db, Host: h})
	t.Cleanup(func() { _ = s.Close() })
	const id = "asker"
	db.rows[id] = &store.AssistantSession{MemberID: id, Agent: "codex", Generation: 4, HarnessSessionID: "keep"}
	check := func(want error) {
		t.Helper()
		if got, err := s.AnswerSideQuestion(t.Context(), id, []byte("ask")); got != "" || !errors.Is(err, want) {
			t.Fatalf("answer = %q, %v; want %v", got, err, want)
		}
	}
	check(errSideQuestionSetup)
	m := s.member(id)
	other := &session{agent: "codex", acp: &acphost.Session{}}
	m.sess = other
	t.Cleanup(func() { m.sess = nil })
	check(errSideQuestionSetup)
	if m.sess != other {
		t.Fatal("live non-Claude assistant changed")
	}
	m.sess = nil
	if row := db.rows[id]; row.Agent != "codex" || row.Generation != 4 || row.HarnessSessionID != "keep" || len(h.started()) != 0 {
		t.Fatal("another conversation was changed or an adapter started")
	}
	db.settings[id] = store.AssistantSettings{Off: true}
	check(ErrOff)
	delete(db.settings, id)
	db.rows[id].Agent = "claude"
	db.queue = []store.AssistantQueueEntry{{MemberID: id, Generation: 4, State: protocol.AssistantQueueQueued}}
	check(errSideQuestionBusy)
	if err := s.Fence(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	check(ErrRemoving)
}

func TestSideQuestionColdIdle(t *testing.T) {
	h := &questionHost{}
	s, id := questionAssistant(t, h)
	if err := s.cfg.Store.PutAssistantSettings(t.Context(), id, store.AssistantSettings{ModelAgent: "claude", Model: "sonnet"}); err != nil {
		t.Fatal(err)
	}
	h.answer = func(_ context.Context, identity runtime.ExecIdentity, model string, _ []byte) (string, error) {
		if identity.ContainerID != "fresh-"+runtime.ID(id) || model != "sonnet" {
			t.Fatal("cold request used the wrong member or model")
		}
		return "answer", nil
	}
	if got, err := s.AnswerSideQuestion(t.Context(), id, []byte("ask")); got != "answer" || err != nil {
		t.Fatalf("cold answer = %q, %v", got, err)
	}
	if _, err := s.cfg.Store.GetAssistantSession(t.Context(), id); !errors.Is(err, store.ErrNotFound) || len(h.started()) != 0 {
		t.Fatal("cold question started an Assistant conversation")
	}
	if entries, err := s.cfg.Store.AssistantQueue(t.Context(), id); err != nil || len(entries) != 0 {
		t.Fatalf("side question entered the queue: %+v, %v", entries, err)
	}
}

func TestSideQuestionAfterAssistantServerRestart(t *testing.T) {
	h := &questionHost{}
	s, id := questionAssistant(t, h)
	if err := s.cfg.Store.PutAssistantSession(t.Context(), &store.AssistantSession{MemberID: id, Agent: "claude", ExecIdentity: `{"container_id":"old","exec_id":"gone"}`}); err != nil {
		t.Fatal(err)
	}
	h.answer = func(context.Context, runtime.ExecIdentity, string, []byte) (string, error) { return "answer", nil }
	for range 2 {
		if got, err := s.AnswerSideQuestion(t.Context(), id, []byte("ask")); err != nil || got != "answer" {
			t.Fatalf("side question after restart = %q, %v", got, err)
		}
	}
}

func TestSideQuestionRejectsStaleContainer(t *testing.T) {
	h := &questionHost{}
	s, id := questionAssistant(t, h)
	live, err := s.ensure(t.Context(), id, "claude")
	if err != nil {
		t.Fatal(err)
	}
	h.prepare = func(context.Context, domain.MemberID) (runtime.ExecIdentity, error) {
		return live.exec.Identity(), nil
	}
	h.answer = func(context.Context, runtime.ExecIdentity, string, []byte) (string, error) {
		t.Fatal("sent context into the old adapter's writable container")
		return "", nil
	}
	if _, err := s.AnswerSideQuestion(t.Context(), id, []byte("ask")); !errors.Is(err, errSideQuestionFailed) {
		t.Fatalf("stale container = %v", err)
	}
}

func TestSideQuestionRejectsUnsafeStarts(t *testing.T) {
	h := &questionHost{noLogin: true}
	s, id := questionAssistant(t, h)
	check := func(want error) {
		t.Helper()
		if got, err := s.AnswerSideQuestion(t.Context(), id, []byte("ask")); got != "" || err != want {
			t.Fatalf("answer = %q, %v; want %v", got, err, want)
		}
	}
	h.prepare = func(context.Context, domain.MemberID) (runtime.ExecIdentity, error) {
		t.Fatal("prepared without a login or during a sign-in")
		return runtime.ExecIdentity{}, nil
	}
	check(errSideQuestionSetup)
	h.noLogin = false
	if err := s.SignIn(t.Context(), id, func(context.Context) error {
		check(errSideQuestionBusy)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	private := errors.New("issuer rejected private@example.com")
	h.prepare = func(context.Context, domain.MemberID) (runtime.ExecIdentity, error) {
		return runtime.ExecIdentity{}, private
	}
	check(errSideQuestionFailed)
	h.prepare = nil
	h.answer = func(context.Context, runtime.ExecIdentity, string, []byte) (string, error) {
		return "partial", private
	}
	check(errSideQuestionCLI)
	if running, _ := h.containers(); running {
		t.Fatal("failed question left the container running")
	}
	if err := s.cfg.Store.PutAssistantSession(t.Context(), &store.AssistantSession{MemberID: id, Agent: "claude", ExecIdentity: "unknown"}); err != nil {
		t.Fatal(err)
	}
	check(errSideQuestionFailed)
}

// Even a preparation which succeeds after cancellation must not receive
// the prompt, and the fresh container must still be removed.
func TestSideQuestionOffDuringPreparation(t *testing.T) {
	started := make(chan struct{})
	h := &questionHost{}
	s, id := questionAssistant(t, h)
	h.prepare = func(ctx context.Context, _ domain.MemberID) (runtime.ExecIdentity, error) {
		close(started)
		<-ctx.Done()
		h.mu.Lock()
		h.running = true
		h.mu.Unlock()
		return runtime.ExecIdentity{ContainerID: "late"}, nil
	}
	h.answer = func(context.Context, runtime.ExecIdentity, string, []byte) (string, error) {
		t.Error("sent a question after turn-off")
		return "", nil
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := s.AnswerSideQuestion(ctx, id, []byte("ask"))
		result <- err
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	off := false
	if _, err := s.SetSettings(ctx, id, protocol.AssistantSettingsParams{UseAssistant: &off}); err != nil {
		t.Fatal(err)
	}
	if err := <-result; !errors.Is(err, ErrOff) {
		t.Fatalf("question error = %v, want ErrOff", err)
	}
	if running, _ := h.containers(); running {
		t.Fatal("late container survived turn-off")
	}
}

func TestSideQuestionDoesNotInterruptRunningPrompt(t *testing.T) {
	h := &questionHost{}
	s, id := questionAssistant(t, h)
	if _, err := s.Prompt(t.Context(), id, acpmock.PromptWait, "key", nil, Door(protocol.AssistantDoorPhone)); err != nil {
		t.Fatal(err)
	}
	live := s.member(id).live()
	if _, err := s.AnswerSideQuestion(t.Context(), id, []byte("ask")); !errors.Is(err, errSideQuestionBusy) {
		t.Fatalf("question during prompt = %v", err)
	}
	if live == nil || s.member(id).live() != live || !live.acp.State().TurnInFlight {
		t.Fatal("side question disrupted a running turn")
	}
}

func TestSideQuestionConcurrentCancellation(t *testing.T) {
	for _, action := range []string{"fence", "shutdown", "caller", "sign-in", "reset", "off", "prompt"} {
		t.Run(action, func(t *testing.T) {
			started := make(chan struct{})
			h := &questionHost{answer: func(ctx context.Context, _ runtime.ExecIdentity, _ string, _ []byte) (string, error) {
				close(started)
				<-ctx.Done()
				return "late answer", nil
			}}
			s, id := questionAssistant(t, h)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			result := make(chan error, 1)
			go func() {
				answer, err := s.AnswerSideQuestion(ctx, id, []byte("ask"))
				if answer != "" {
					err = errors.New("late answer escaped cancellation")
				}
				result <- err
			}()
			select {
			case <-started:
			case err := <-result:
				t.Fatalf("question failed to start: %v", err)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if _, err := s.AnswerSideQuestion(ctx, id, []byte("second")); !errors.Is(err, errSideQuestionBusy) {
				t.Fatalf("concurrent question = %v", err)
			}
			want := ErrNotRunning
			var err error
			switch action {
			case "caller":
				want = context.Canceled
				cancel()
			case "shutdown":
				want = ErrClosed
				err = s.Close()
			case "fence":
				want = ErrRemoving
				err = s.Fence(ctx, id)
			case "reset":
				_, err = s.Reset(ctx, id)
			case "sign-in":
				err = s.SignIn(ctx, id, func(context.Context) error {
					if running, _ := h.containers(); running {
						t.Fatal("sign-in raced side container cleanup")
					}
					return nil
				})
			case "off":
				want = ErrOff
				off := false
				_, err = s.SetSettings(ctx, id, protocol.AssistantSettingsParams{UseAssistant: &off})
			case "prompt":
				want = context.Canceled
				changes, stop := s.Changes(id)
				defer stop()
				sent := make(chan error, 1)
				go func() {
					_, promptErr := s.Prompt(t.Context(), id, acpmock.PromptWait, "key", nil, Door(protocol.AssistantDoorPhone))
					sent <- promptErr
				}()
				select {
				case <-changes:
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
				if len(h.started()) != 0 {
					t.Fatal("normal prompt started during a side question")
				}
				cancel()
				err = <-sent
				if len(h.started()) != 1 || len(h.started()[0].agent.Prompts()) != 1 {
					t.Fatal("normal prompt was not delivered after cleanup")
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := <-result; !errors.Is(err, want) {
				t.Fatalf("question error = %v, want %v", err, want)
			}
		})
	}
}
