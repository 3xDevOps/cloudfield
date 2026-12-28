package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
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
	// Each later adapter gets it as it starts, before any prompt. Every
	// turn ends its adapter, so adapter n takes turn n+1.
	live := w.adapter(1)
	if live.acp.Model() != "sonnet" {
		t.Fatalf("model of the next session = %q, want sonnet", live.acp.Model())
	}

	none := ""
	if got, err = w.svc.SetSettings(t.Context(), w.member, protocol.AssistantSettingsParams{Model: &none}); err != nil || got.Model != "" || got.ModelAgent != "" {
		t.Fatalf("choose the default = %+v, %v", got, err)
	}
	w.until(w.prompt("run echo two", "k2").ID, protocol.AssistantQueueDone)
	if live.acp.Model() != live.defaultModel || live.defaultModel == "" {
		t.Fatalf("model of the turn after choosing the default = %q, want the agent's default %q", live.acp.Model(), live.defaultModel)
	}
	if next := w.adapter(2); next.acp.Model() != live.defaultModel {
		t.Fatalf("model of the adapter after it = %q, want the agent's default %q", next.acp.Model(), live.defaultModel)
	}
}

// An adapter that never answers the model change holds no turn: the change
// gives up, says why, and the prompt goes on.
func TestModelChangeThatNeverAnswersIsBounded(t *testing.T) {
	was := modelTimeout
	modelTimeout = 100 * time.Millisecond
	t.Cleanup(func() { modelTimeout = was })
	w := newQueueWorld(t)
	sonnet := "sonnet"
	if _, err := w.svc.SetSettings(t.Context(), w.member, protocol.AssistantSettingsParams{Model: &sonnet, ModelAgent: "claude"}); err != nil {
		t.Fatal(err)
	}
	held := make(chan struct{})
	t.Cleanup(func() { close(held) })
	w.host.mu.Lock()
	w.host.holdSetOption = held
	w.host.mu.Unlock()
	w.crash()
	w.start()
	w.until(w.prompt("run echo one", "k1").ID, protocol.AssistantQueueDone)
	notes := w.modelNotices()
	if len(notes) != 1 || !strings.HasPrefix(notes[0], `Setting "sonnet" failed, so the assistant answers on `) || !strings.Contains(notes[0], "the agent did not answer session/") {
		t.Fatalf("notices = %q, want one with the timeout", notes)
	}
}

// modelNotices are the descriptions of the Model not set notices in the
// member's conversation.
func (w *queueWorld) modelNotices() []string {
	w.t.Helper()
	page, err := w.svc.History(w.member, 0, 200)
	if err != nil {
		w.t.Fatal(err)
	}
	var notes []string
	for _, it := range page.Items {
		if it.Kind == acphost.KindNotice && it.Notice.Title == "Model not set" {
			notes = append(notes, it.Notice.Description)
		}
	}
	return notes
}

// An adapter that loads the conversation reports the model last set on it;
// Agent default still means the model a new session reported.
func TestDefaultModelSurvivesALoadedSession(t *testing.T) {
	w := newQueueWorld(t)
	def := w.svc.member(w.member).live().defaultModel
	if def == "" || def == "sonnet" {
		t.Fatalf("default of the first session = %q, want the fixture's", def)
	}
	sonnet := "sonnet"
	if _, err := w.svc.SetSettings(t.Context(), w.member, protocol.AssistantSettingsParams{Model: &sonnet, ModelAgent: "claude"}); err != nil {
		t.Fatal(err)
	}
	w.until(w.prompt("run echo one", "k1").ID, protocol.AssistantQueueDone)
	none := ""
	if _, err := w.svc.SetSettings(t.Context(), w.member, protocol.AssistantSettingsParams{Model: &none}); err != nil {
		t.Fatal(err)
	}
	// A server restart: the next adapter loads the conversation on sonnet.
	w.crash()
	w.start()
	live := w.svc.member(w.member).live()
	if live.defaultModel != def || live.acp.Model() != def {
		t.Fatalf("loaded session: default %q, model %q; want both %q", live.defaultModel, live.acp.Model(), def)
	}
}

// A conversation from before the server kept defaults takes the model its
// first load reports as the default.
func TestDefaultModelOfAnEarlierConversation(t *testing.T) {
	w := newQueueWorld(t)
	def := w.svc.member(w.member).live().defaultModel
	w.crash()
	row, err := w.db.GetAssistantSession(t.Context(), w.member)
	if err != nil {
		t.Fatal(err)
	}
	row.DefaultModel = ""
	if err = w.db.PutAssistantSession(t.Context(), row); err != nil {
		t.Fatal(err)
	}
	w.start()
	sonnet := "sonnet"
	if _, err = w.svc.SetSettings(t.Context(), w.member, protocol.AssistantSettingsParams{Model: &sonnet, ModelAgent: "claude"}); err != nil {
		t.Fatal(err)
	}
	w.until(w.prompt("run echo one", "k1").ID, protocol.AssistantQueueDone)
	none := ""
	if _, err = w.svc.SetSettings(t.Context(), w.member, protocol.AssistantSettingsParams{Model: &none}); err != nil {
		t.Fatal(err)
	}
	live := w.adapter(1)
	w.until(w.prompt("run echo two", "k2").ID, protocol.AssistantQueueDone)
	if live.defaultModel != def || live.acp.Model() != def {
		t.Fatalf("after Agent default: default %q, model %q; want both %q", live.defaultModel, live.acp.Model(), def)
	}
}

// A model stored earlier that the agent no longer lists is kept as it is
// and still asked for; the agent's answer decides.
func TestUnlistedStoredModelIsKept(t *testing.T) {
	w := newQueueWorld(t)
	st, err := w.db.AssistantSettings(t.Context(), w.member)
	if err != nil {
		t.Fatal(err)
	}
	st.Model, st.ModelAgent = "claude-retired-4", "claude"
	if err = w.db.PutAssistantSettings(t.Context(), w.member, st); err != nil {
		t.Fatal(err)
	}
	if got, err := w.svc.Settings(t.Context(), w.member); err != nil || got.Model != "claude-retired-4" || got.ModelAgent != "claude" {
		t.Fatalf("settings = %+v, %v; want the stored model as it is", got, err)
	}
	running := w.svc.member(w.member).live()
	w.until(w.prompt("run echo one", "k1").ID, protocol.AssistantQueueDone)
	if running.acp.Model() != "claude-retired-4" {
		t.Fatalf("model = %q, want the stored one asked for", running.acp.Model())
	}
}

// Agent default never depends on the model list.
func TestDefaultNeedsNoModelList(t *testing.T) {
	svc := New(Config{Dir: t.TempDir(), Store: newMemStore(), Caller: func(domain.MemberID) tools.Caller { return failingModels{} }})
	t.Cleanup(func() { _ = svc.Close() })
	member := domain.MemberID("mem-a")
	sonnet := "sonnet"
	if _, err := svc.SetSettings(t.Context(), member, protocol.AssistantSettingsParams{Model: &sonnet, ModelAgent: "claude"}); err == nil ||
		!strings.Contains(err.Error(), "agent.models: probe failed") {
		t.Fatalf("choose sonnet with the list failing = %v, want the list's error", err)
	}
	none := ""
	if got, err := svc.SetSettings(t.Context(), member, protocol.AssistantSettingsParams{Model: &none}); err != nil || got.Model != "" {
		t.Fatalf("choose the default with the list failing = %+v, %v", got, err)
	}
}

// A list kept from before a failed listing still decides, and a refusal
// says the listing failed.
func TestUnknownModelNamesAFailedListing(t *testing.T) {
	svc := New(Config{Dir: t.TempDir(), Store: newMemStore(), Caller: func(domain.MemberID) tools.Caller { return staleModels{} }})
	t.Cleanup(func() { _ = svc.Close() })
	member := domain.MemberID("mem-a")
	for model, want := range map[string]string{
		"sonnet": "",
		"gpt-9":  `assistant: unknown model: claude does not offer "gpt-9" in the list it last gave (opus, sonnet), and listing it again failed: claude models: no answer`,
	} {
		_, err := svc.SetSettings(t.Context(), member, protocol.AssistantSettingsParams{Model: &model, ModelAgent: "claude"})
		if got := fmt.Sprint(err); want == "" && err != nil || want != "" && got != want {
			t.Errorf("choose %q = %v, want %q", model, err, want)
		}
	}
}

type staleModels struct{}

func (staleModels) Call(context.Context, string, json.RawMessage) (json.RawMessage, *protocol.Error) {
	return json.RawMessage(`{"models":[{"id":"opus","name":"Opus 5.5"},{"id":"sonnet","name":"Sonnet 5.5"}],"source":"agent","error":"claude models: no answer"}`), nil
}

type failingModels struct{}

func (failingModels) Call(context.Context, string, json.RawMessage) (json.RawMessage, *protocol.Error) {
	return nil, &protocol.Error{Code: protocol.CodeInternal, Message: "agent.models: probe failed"}
}

// adapter waits for the n-th adapter started since the service started to
// be the member's live session, and returns it.
func (w *queueWorld) adapter(n int) *session {
	w.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		started := w.host.started()
		if live := w.svc.member(w.member).live(); live != nil && len(started) > w.from+n && live.exec == runtime.ManagedExec(started[w.from+n]) {
			return live
		}
		if time.Now().After(deadline) {
			w.t.Fatalf("adapter %d is not the live session", n)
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
	failed, cancel := context.WithCancel(t.Context())
	cancel()
	fail := func(times int) []string {
		t.Helper()
		m := w.svc.member(w.member)
		live := m.live()
		m.op.Lock()
		for range times {
			if err := w.svc.applyModel(failed, m, live); err != nil {
				t.Fatalf("applyModel off the Codex sandbox = %v, want the failure noted", err)
			}
		}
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
		return notes
	}
	check := func(notes []string) {
		t.Helper()
		if len(notes) != 1 || !strings.HasPrefix(notes[0], "Reading your model setting failed, so the assistant answers on ") || !strings.Contains(notes[0], "context canceled") {
			t.Fatalf("notices = %q, want one with the real error", notes)
		}
	}
	check(fail(2))
	// The assistant still answers.
	w.until(w.prompt("run echo one", "k1").ID, protocol.AssistantQueueDone)
}

// A model the agent keeps refusing is noted once in a conversation, and
// again in the next one.
func TestModelRefusalIsNotedInEachConversation(t *testing.T) {
	was := modelTimeout
	modelTimeout = 100 * time.Millisecond
	t.Cleanup(func() { modelTimeout = was })
	w := newQueueWorld(t)
	sonnet := "sonnet"
	if _, err := w.svc.SetSettings(t.Context(), w.member, protocol.AssistantSettingsParams{Model: &sonnet, ModelAgent: "claude"}); err != nil {
		t.Fatal(err)
	}
	held := make(chan struct{})
	t.Cleanup(func() { close(held) })
	w.host.mu.Lock()
	w.host.holdSetOption = held
	w.host.mu.Unlock()
	w.crash()
	w.start()
	w.until(w.prompt("run echo one", "k1").ID, protocol.AssistantQueueDone)
	if notes := w.modelNotices(); len(notes) != 1 {
		t.Fatalf("notices in the first conversation = %q, want one", notes)
	}
	if _, err := w.svc.Reset(t.Context(), w.member); err != nil {
		t.Fatal(err)
	}
	if live, err := w.svc.ensure(t.Context(), w.member, "claude"); err != nil || live == nil {
		t.Fatalf("start after the reset = %v, %v", live, err)
	}
	if notes := w.modelNotices(); len(notes) != 1 || !strings.HasPrefix(notes[0], `Setting "sonnet" failed`) {
		t.Fatalf("notices in the new conversation = %q, want one", notes)
	}
}
