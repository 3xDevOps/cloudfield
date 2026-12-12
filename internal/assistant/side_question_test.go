package assistant

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/assistant/tools"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
)

type questionHost struct {
	*mockHost
	answer func(context.Context, runtime.ExecIdentity, string, []byte) (string, error)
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
	if _, err := s.ensure(t.Context(), w.member, "claude"); err != nil {
		t.Fatal(err)
	}
	return s, w.member
}

func TestSideQuestionUsesLiveModelWithoutPromptingAssistant(t *testing.T) {
	h := &questionHost{}
	s, id := questionAssistant(t, h)
	live := s.member(id).live()
	model := live.acp.Model()
	if model == "" {
		t.Fatal("mock adapter reported no model")
	}
	// A pending model choice must not be applied by a side question.
	if err := s.cfg.Store.PutAssistantSettings(t.Context(), id, store.AssistantSettings{ModelAgent: "claude", Model: "pending"}); err != nil {
		t.Fatal(err)
	}
	exec := h.started()[0]
	before := slices.Clone(exec.agent.Methods())
	h.answer = func(_ context.Context, identity runtime.ExecIdentity, got string, p []byte) (string, error) {
		if identity != exec.Identity() || got != model || string(p) != "private question" {
			t.Error("question did not use the asker's execution identity, running model and prompt")
		}
		return "separate answer", nil
	}
	got, err := s.AnswerSideQuestion(t.Context(), id, []byte("private question"))
	if err != nil || got != "separate answer" {
		t.Fatalf("side answer = %q, %v", got, err)
	}
	if s.member(id).live() != live || !slices.Equal(before, exec.agent.Methods()) {
		t.Fatal("side question changed the adapter or sent it an ACP request")
	}
	h.answer = func(context.Context, runtime.ExecIdentity, string, []byte) (string, error) {
		return "partial", errors.New("stderr: private@example.com")
	}
	got, err = s.AnswerSideQuestion(t.Context(), id, []byte("another"))
	if got != "" || err == nil || strings.Contains(err.Error(), "stderr") || strings.Contains(err.Error(), "private@example.com") {
		t.Fatalf("unsafe failure: %q, %v", got, err)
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
	if err := s.Fence(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	check(ErrRemoving)
}

func TestSideQuestionConcurrentCancellation(t *testing.T) {
	for _, action := range []string{"fence", "shutdown", "caller"} {
		t.Run(action, func(t *testing.T) {
			started := make(chan struct{}, 2)
			h := &questionHost{answer: func(ctx context.Context, _ runtime.ExecIdentity, _ string, _ []byte) (string, error) {
				started <- struct{}{}
				<-ctx.Done()
				return "late answer", nil
			}}
			s, id := questionAssistant(t, h)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			results := make(chan error, 2)
			for range 2 {
				go func() {
					answer, err := s.AnswerSideQuestion(ctx, id, []byte("ask"))
					if answer != "" {
						err = errors.New("late answer escaped cancellation")
					}
					results <- err
				}()
			}
			for range 2 {
				select {
				case <-started:
				case <-ctx.Done():
					t.Fatal("questions did not run concurrently")
				}
			}
			want := ErrRemoving
			switch action {
			case "caller":
				want = context.Canceled
				cancel()
			case "shutdown":
				want = ErrClosed
				if err := s.Close(); err != nil {
					t.Fatal(err)
				}
			case "fence":
				if err := s.Fence(ctx, id); err != nil {
					t.Fatal(err)
				}
			}
			for range 2 {
				if err := <-results; !errors.Is(err, want) {
					t.Fatalf("question error = %v, want %v", err, want)
				}
			}
		})
	}
}
