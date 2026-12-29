package sshd

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/assistant"
	"github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
	"github.com/cloudfield-ai/cloudfield/internal/carry/reason"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	grants "github.com/cloudfield-ai/cloudfield/internal/grant"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func cardItems(t *testing.T, e *testEnv, member domain.MemberID) []protocol.AttentionItem {
	t.Helper()
	res, perr := e.srv.attentionList(context.Background(), member, json.RawMessage(`{}`))
	if perr != nil {
		t.Fatal(perr)
	}
	var items []protocol.AttentionItem
	for _, it := range res.(protocol.AttentionListResult).Items {
		if it.Kind == protocol.AttentionKindAssistantCard {
			items = append(items, it)
		}
	}
	return items
}

// TestDailyCardIsANeedsYouItemOfItsMemberOnly: a waiting card with a daily
// payload is a Needs you item of its member, from the moment it is stored,
// naming the card to open and why the member's level did not pass it
// alone; another member, a card without the payload and
// a decided card list none.
func TestDailyCardIsANeedsYouItemOfItsMemberOnly(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	_, other := addMember(t, e, "Grace", domain.RoleCollaborator, false)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	daily := &protocol.DailyCard{Title: "Commit in session run-1", Target: protocol.DailyTarget{Kind: protocol.DailyTargetRun, ID: "run-1", Label: "Fix login"}}
	for _, c := range []struct {
		id, state string
		daily     *protocol.DailyCard
	}{
		{"card-daily", protocol.AssistantCardPending, daily},
		{"card-plain", protocol.AssistantCardPending, nil},
		{"card-declined", protocol.AssistantCardDeclined, daily},
	} {
		raw, err := json.Marshal(protocol.AssistantConfirmation{ID: c.id, Method: "test.daily", Daily: c.daily, NotAlone: "Ada controls this session, so it is theirs to answer."})
		if err != nil {
			t.Fatal(err)
		}
		if err = e.db.AddAssistantCard(ctx, &store.AssistantCard{ID: c.id, MemberID: e.member.ID, Method: "test.daily", Params: "{}",
			Card: string(raw), Origin: "{}", State: c.state, CreatedAt: now, ExpiresAt: now.Add(10 * time.Minute)}); err != nil {
			t.Fatal(err)
		}
	}
	items := cardItems(t, e, e.member.ID)
	want := protocol.AttentionItem{Kind: protocol.AttentionKindAssistantCard, Title: "Commit in session run-1", Reason: "Fix login",
		Since: now.Format(time.RFC3339), Card: &protocol.AttentionCard{ID: "card-daily", ExpiresAt: now.Add(10 * time.Minute).Format(time.RFC3339),
			NotAlone: "Ada controls this session, so it is theirs to answer."}}
	if len(items) != 1 || items[0].Title != want.Title || items[0].Reason != want.Reason || *items[0].Card != *want.Card {
		t.Fatalf("the member's card items = %+v, want %+v", items, want)
	}
	if items := cardItems(t, e, other.ID); len(items) != 0 {
		t.Fatalf("another member lists %+v", items)
	}
}

// TestConnectorAndAssistantListNoAssistantCard: a connector's Needs you
// read, and the Assistant's own, with a waiting daily card equal the same
// read without it.
func TestConnectorAndAssistantListNoAssistantCard(t *testing.T) {
	t.Parallel()
	e := newDailyEnv(t, true)
	readers := map[string]*Local{
		"connector": e.srv.ConnectorLocal(ConnectorGrant{Member: e.member.ID}, "con-test", "ChatGPT", []string{ConnectorScopeRead}),
		"assistant": e.srv.AssistantLocal(e.member.ID),
	}
	read := func() map[string]string {
		out := map[string]string{}
		for name, l := range readers {
			raw, perr := l.Call(t.Context(), protocol.MethodAttentionList, json.RawMessage(`{}`))
			if perr != nil {
				t.Fatalf("%s: %+v", name, perr)
			}
			out[name] = string(raw)
		}
		return out
	}
	without := read()
	now := time.Now().UTC()
	raw, err := json.Marshal(protocol.AssistantConfirmation{ID: "card-daily", Method: "test.daily",
		Daily: &protocol.DailyCard{Title: "Commit in session run-1", Target: protocol.DailyTarget{Kind: protocol.DailyTargetRun, ID: "run-1", Label: "Fix login"}}})
	if err != nil {
		t.Fatal(err)
	}
	if err = e.db.AddAssistantCard(t.Context(), &store.AssistantCard{ID: "card-daily", MemberID: e.member.ID, Method: "test.daily", Params: "{}",
		Card: string(raw), Origin: "{}", State: protocol.AssistantCardPending, CreatedAt: now, ExpiresAt: now.Add(10 * time.Minute)}); err != nil {
		t.Fatal(err)
	}
	if len(cardItems(t, e, e.member.ID)) != 1 {
		t.Fatal("the person's own Needs you does not list the card")
	}
	for name, got := range read() {
		if got != without[name] {
			t.Errorf("%s lists %s with the card waiting, want %s", name, got, without[name])
		}
	}
}

// noHost is an assistant host for a service that starts no session.
type noHost struct{ assistant.Host }

// TestNeedsYouReadRunsNothingInTheMembersEnvironment: a person's Needs
// you read with a waiting recipe card lists the card as stored and makes
// no call into the member's environment; the card's facts are read again
// only when it is approved.
func TestNeedsYouReadRunsNothingInTheMembersEnvironment(t *testing.T) {
	t.Parallel()
	e, _, _ := newEnvironmentEnv(t)
	svc := assistant.New(assistant.Config{Dir: t.TempDir(), Store: e.db, Host: noHost{}, Access: true, Actions: true,
		Caller: func(m domain.MemberID) tools.Caller { return e.srv.AssistantLocal(m) }})
	t.Cleanup(func() { _ = svc.Close() })
	e.srv.cfg.Services.Assistant = svc
	card := mustEnvCard(t, e, protocol.DailyEnvironmentParams{Action: protocol.DailyEnvironmentDraftRecipe})
	raw, err := json.Marshal(protocol.AssistantConfirmation{ID: "card-recipe", Method: protocol.MethodDailyEnvironment, Params: card.Params, Daily: &card.Card})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err = e.db.AddAssistantCard(t.Context(), &store.AssistantCard{ID: "card-recipe", MemberID: e.member.ID, Method: protocol.MethodDailyEnvironment,
		Params: string(card.Params), Card: string(raw), Origin: "{}", State: protocol.AssistantCardPending, CreatedAt: now, ExpiresAt: now.Add(10 * time.Minute)}); err != nil {
		t.Fatal(err)
	}
	drafts := len(runsRecorded(e, "env-draft:"))
	if items := cardItems(t, e, e.member.ID); len(items) != 1 || items[0].Card.ID != "card-recipe" {
		t.Fatalf("Needs you lists %+v, want the recipe card", items)
	}
	if got := runsRecorded(e, "env-draft:"); len(got) != drafts {
		t.Fatalf("a Needs you read drafted in the environment: %v", got[drafts:])
	}
}

// Only a blocking question stands in for its pending approval.
func TestDailyAnswerCardLeavesOneNeedsYouRow(t *testing.T) {
	t.Parallel()
	e := newDailyEnv(t, true)
	questions := questionService(t, e)
	id := askOwner(t, questions, e.run.ID, "k1", protocol.CoordQuestionChoice{Urgency: protocol.QuestionUrgencyBlocking})
	optional := askOwner(t, questions, e.run.ID, "k2", protocol.CoordQuestionChoice{})
	now := time.Now().UTC()
	notAlone := grants.HeldSentence(reason.Level, string(store.LevelAnswerRoutine))
	for card, target := range map[string]string{"card-answer": id, "card-gone": "q-not-listed", "card-optional": optional} {
		raw, err := json.Marshal(protocol.AssistantConfirmation{ID: card, Method: protocol.MethodQuestionAnswer, NotAlone: notAlone,
			Daily: &protocol.DailyCard{Title: "Answer Fix login's question", Target: protocol.DailyTarget{Kind: protocol.DailyTargetQuestion, ID: target, Label: "Fix login"}}})
		if err != nil {
			t.Fatal(err)
		}
		if err = e.db.AddAssistantCard(t.Context(), &store.AssistantCard{ID: card, MemberID: e.member.ID, Method: protocol.MethodQuestionAnswer, Params: "{}",
			Card: string(raw), Origin: "{}", State: protocol.AssistantCardPending, CreatedAt: now, ExpiresAt: now.Add(10 * time.Minute)}); err != nil {
			t.Fatal(err)
		}
	}
	res, perr := e.srv.attentionList(t.Context(), e.member.ID, json.RawMessage(`{}`))
	if perr != nil {
		t.Fatal(perr)
	}
	var asks, cards []string
	for _, it := range res.(protocol.AttentionListResult).Items {
		switch {
		case it.Kind == protocol.AttentionKindAsk && it.Question != nil:
			asks = append(asks, it.Question.ID)
			if it.Question.NotAlone != notAlone {
				t.Fatalf("question %s's row has the reason %q, want its card's %q", it.Question.ID, it.Question.NotAlone, notAlone)
			}
		case it.Kind == protocol.AttentionKindAssistantCard:
			cards = append(cards, it.Card.ID)
		}
	}
	if len(asks) != 1 || asks[0] != id || len(cards) != 2 || !slices.Contains(cards, "card-gone") || !slices.Contains(cards, "card-optional") {
		t.Fatalf("Needs you lists questions %v and cards %v; want question %s and the two approvals without a blocking question", asks, cards, id)
	}
	for name, l := range map[string]*Local{
		"assistant": e.srv.AssistantLocal(e.member.ID),
		"connector": e.srv.ConnectorLocal(ConnectorGrant{Member: e.member.ID}, "con-test", "ChatGPT", []string{ConnectorScopeRead}),
	} {
		raw, perr := l.Call(t.Context(), protocol.MethodAttentionList, json.RawMessage(`{}`))
		if perr != nil {
			t.Fatalf("%s: %+v", name, perr)
		}
		if !strings.Contains(string(raw), id) || strings.Contains(string(raw), "not_alone") {
			t.Fatalf("the %s's read of question %s: %s; want it listed with no card's reason", name, id, raw)
		}
	}
}
