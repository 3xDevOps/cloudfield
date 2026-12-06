package assistant

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func TestModelChoiceReachesTheAgent(t *testing.T) {
	w := newQueueWorld(t)
	sonnet := "sonnet"
	got, err := w.svc.SetSettings(t.Context(), w.member, protocol.AssistantSettingsParams{Model: &sonnet, ModelAgent: "claude"})
	if err != nil || got.Model != "sonnet" || got.ModelAgent != "claude" {
		t.Fatalf("choose sonnet = %+v, %v", got, err)
	}
	// The adapter running now started before the choice: the next turn
	// applies it without a restart.
	running := w.svc.member(w.member).live()
	w.until(w.prompt("run echo one", "k1").ID, protocol.AssistantQueueDone)
	if !slices.Contains(w.host.started()[w.from].agent.Methods(), acp.AgentMethodSessionSetConfigOption) {
		t.Fatalf("methods = %v, want the model set on the adapter that took the turn", w.host.started()[w.from].agent.Methods())
	}
	if running.acp.Model() != "sonnet" {
		t.Fatalf("model of the turn's session = %q, want sonnet", running.acp.Model())
	}
	// Each later adapter gets it as it starts, before any prompt.
	w.until(w.prompt("run echo two", "k2").ID, protocol.AssistantQueueDone)
	live := w.nextLive(running)
	if live.acp.Model() != "sonnet" {
		t.Fatalf("model of the next session = %q, want sonnet", live.acp.Model())
	}

	none := ""
	if got, err = w.svc.SetSettings(t.Context(), w.member, protocol.AssistantSettingsParams{Model: &none}); err != nil || got.Model != "" || got.ModelAgent != "" {
		t.Fatalf("choose the default = %+v, %v", got, err)
	}
	start := live.startModel
	w.until(w.prompt("run echo three", "k3").ID, protocol.AssistantQueueDone)
	if live.acp.Model() != start {
		t.Fatalf("model after choosing the default = %q, want %q, the one the session started on", live.acp.Model(), start)
	}
}

// nextLive waits for the member's live session to be one other than old.
func (w *queueWorld) nextLive(old *session) *session {
	w.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if live := w.svc.member(w.member).live(); live != nil && live != old {
			return live
		}
		if time.Now().After(deadline) {
			w.t.Fatal("no new session started")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestUnknownModelIsRefused(t *testing.T) {
	w := newQueueWorld(t)
	for _, tc := range []struct{ agent, model, want string }{
		{"claude", "gpt-9", `assistant: unknown model: claude does not offer "gpt-9"; it offers opus, sonnet`},
		{"", "sonnet", `assistant: unknown model: model_agent must name the agent model "sonnet" is for`},
	} {
		_, err := w.svc.SetSettings(t.Context(), w.member, protocol.AssistantSettingsParams{Model: &tc.model, ModelAgent: tc.agent})
		if !errors.Is(err, ErrUnknownModel) || err.Error() != tc.want {
			t.Errorf("choose %q for %q = %v, want %s", tc.model, tc.agent, err, tc.want)
		}
	}
	if st, err := w.db.AssistantSettings(t.Context(), w.member); err != nil || st.Model != "" {
		t.Fatalf("stored = %+v, %v; want no model", st, err)
	}
}

func TestModelFailureIsNotedOnce(t *testing.T) {
	w := newQueueWorld(t)
	m := w.svc.member(w.member)
	live := m.live()
	failed, cancel := context.WithCancel(t.Context())
	cancel()
	m.op.Lock()
	w.svc.applyModel(failed, m, live)
	w.svc.applyModel(failed, m, live)
	m.op.Unlock()
	page, err := w.svc.History(w.member, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	var notes []string
	for _, it := range page.Items {
		if it.Kind == acphost.KindNotice && it.Notice.Title == "Model not set" {
			notes = append(notes, it.Notice.Description)
		}
	}
	if len(notes) != 1 || !strings.HasPrefix(notes[0], "Reading your model setting failed, so the assistant answers on ") || !strings.Contains(notes[0], "context canceled") {
		t.Fatalf("notices = %q, want one with the real error", notes)
	}
	// The assistant still answers.
	w.until(w.prompt("run echo one", "k1").ID, protocol.AssistantQueueDone)
}
