package sshd

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/assistant"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// askAgainAssistant records the cards asked again for, refusing a card
// already asked.
type askAgainAssistant struct {
	AssistantService
	asked    map[string]time.Time
	prompted []string
}

func (a *askAgainAssistant) Prompt(_ context.Context, _ domain.MemberID, text, _ string, _ *protocol.AssistantViewContext, _ assistant.Origin) (assistant.Entry, error) {
	a.prompted = append(a.prompted, text)
	return assistant.Entry{AssistantQueueEntry: protocol.AssistantQueueEntry{ID: "turn-1", State: protocol.AssistantQueueQueued, Text: text}}, nil
}

func (a *askAgainAssistant) AskAgain(_ context.Context, _ domain.MemberID, card, text, _ string, _ *protocol.AssistantViewContext, _ assistant.Origin) (assistant.Entry, error) {
	if at, ok := a.asked[card]; ok {
		return assistant.Entry{}, &assistant.AskedAgainError{Card: card, At: at}
	}
	a.asked[card] = time.Date(2026, 12, 16, 18, 46, 0, 0, time.UTC)
	return assistant.Entry{AssistantQueueEntry: protocol.AssistantQueueEntry{ID: "turn-1", State: protocol.AssistantQueueQueued, Text: text}}, nil
}

// TestOnlyTheMembersPanelAsksAgainForACard: ask_again on assistant.prompt
// goes to the member's own Assistant panel only: a connector and the
// Assistant's own tool socket are refused, and a second ask is refused
// with the time of the first.
func TestOnlyTheMembersPanelAsksAgainForACard(t *testing.T) {
	svc := &askAgainAssistant{asked: map[string]time.Time{}}
	e := newTestEnv(t, func(c *Config) { c.Services.Assistant, c.AssistantActions = svc, true })
	raw, _ := json.Marshal(protocol.AssistantPromptParams{Text: "Ask again: Resume session", IdempotencyKey: "k1", AskAgain: "card-1"})
	for name, ctx := range map[string]context.Context{
		"a connector":   context.WithValue(t.Context(), connIdentityKey{}, connIdentity{member: e.member.ID, connector: "con-1", connectorClient: "ChatGPT"}),
		"the Assistant": context.WithValue(t.Context(), assistantCallKey{}, true),
	} {
		if _, perr := e.srv.assistantPrompt(ctx, e.member.ID, raw); perr == nil || perr.Code != protocol.CodeDenied {
			t.Fatalf("ask again from %s = %v; want it refused", name, perr)
		}
	}
	if len(svc.asked) != 0 {
		t.Fatalf("cards asked again = %v; want none", svc.asked)
	}
	if _, perr := e.srv.assistantPrompt(t.Context(), e.member.ID, raw); perr != nil {
		t.Fatalf("ask again from the member's panel: %v", perr)
	}
	_, perr := e.srv.assistantPrompt(t.Context(), e.member.ID, raw)
	if want := "assistant.prompt: card card-1 was already asked again at 2026-12-16T18:46:00Z"; perr == nil || perr.Code != protocol.CodeConflict || perr.Message != want {
		t.Fatalf("second ask again = %v; want %q", perr, want)
	}
}

// TestAskAgainWithTheOptionOffIsAPrompt: with the server's
// assistant-actions option off, an Ask again is the prompt it carries,
// marking no card.
func TestAskAgainWithTheOptionOffIsAPrompt(t *testing.T) {
	svc := &askAgainAssistant{asked: map[string]time.Time{}}
	e := newTestEnv(t, func(c *Config) { c.Services.Assistant = svc })
	raw, _ := json.Marshal(protocol.AssistantPromptParams{Text: "Ask again: Resume session", IdempotencyKey: "k1", AskAgain: "card-1"})
	for range 2 {
		if _, perr := e.srv.assistantPrompt(t.Context(), e.member.ID, raw); perr != nil {
			t.Fatalf("ask again with the option off: %v", perr)
		}
	}
	if len(svc.asked) != 0 || len(svc.prompted) != 2 {
		t.Fatalf("cards asked again = %v, prompts = %q; want two prompts and no card marked", svc.asked, svc.prompted)
	}
}

// TestAskedAgainConflictCarriesItsTime: the answer to a second ask again
// carries when the card was asked again, for the dashboard to show.
func TestAskedAgainConflictCarriesItsTime(t *testing.T) {
	at := time.Date(2026, 12, 16, 18, 46, 0, 0, time.UTC)
	perr := assistantError(&assistant.AskedAgainError{Card: "card-1", At: at})
	var data struct {
		AskedAgainAt time.Time `json:"asked_again_at"`
	}
	if perr.Code != protocol.CodeConflict || json.Unmarshal(perr.Data, &data) != nil || !data.AskedAgainAt.Equal(at) {
		t.Fatalf("conflict = %+v; want -32003 with asked_again_at %v", perr, at)
	}
}
