package sshd

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func draftedAt(t *testing.T, params json.RawMessage) time.Time {
	t.Helper()
	var p protocol.DailyEnvironmentParams
	if err := json.Unmarshal(params, &p); err != nil {
		t.Fatal(err)
	}
	return p.DraftedAt
}

// TestRecipeDraftTimeIsTheServers: a recipe card's draft time is the
// server's minute when the card is first made, and a card read again with
// its pinned params keeps it.
func TestRecipeDraftTimeIsTheServers(t *testing.T) {
	t.Parallel()
	e, _, _ := newEnvironmentEnv(t)
	clock := &testClock{now: time.Date(2031, 3, 4, 10, 0, 30, 0, time.UTC)}
	e.srv.draftNow = clock.Now
	card := mustEnvCard(t, e, protocol.DailyEnvironmentParams{Action: protocol.DailyEnvironmentDraftRecipe})
	if got, want := draftedAt(t, card.Params), time.Date(2031, 3, 4, 10, 0, 0, 0, time.UTC); !got.Equal(want) {
		t.Fatalf("drafted_at = %s, want the server's minute %s", got, want)
	}
	clock.set(clock.Now().Add(time.Hour))
	again := mustEnvCard(t, e, card.Params)
	if !draftedAt(t, again.Params).Equal(draftedAt(t, card.Params)) {
		t.Fatalf("card read again drafted at %s, want %s", draftedAt(t, again.Params), draftedAt(t, card.Params))
	}
}

// TestRecipeNeverStartsAndSurvivesMinuteChange: a recipe is drafted only in
// an environment already running, never by starting one, and a card read
// again or run a minute later drafts it as the card did.
func TestRecipeNeverStartsAndSurvivesMinuteChange(t *testing.T) {
	t.Parallel()
	e, runs, homes := newEnvironmentEnv(t)
	clock := &testClock{now: time.Date(2031, 3, 4, 10, 0, 30, 0, time.UTC)}
	e.srv.draftNow = clock.Now
	recipe := protocol.DailyEnvironmentParams{Action: protocol.DailyEnvironmentDraftRecipe}
	runs.set(false, recipeA)
	if _, perr := envCard(t, e, e.member.ID, recipe); perr == nil {
		t.Fatal("recipe card in a stopped environment, want refused")
	}
	runs.set(true, recipeA)
	card := mustEnvCard(t, e, recipe)
	clock.set(clock.Now().Add(time.Minute))
	if again := mustEnvCard(t, e, card.Params); !reflect.DeepEqual(again, card) {
		t.Fatalf("card read a minute later = %+v, want %+v", again.Card.Body, card.Card.Body)
	}
	if _, perr := runEnvCard(t, e, e.member.ID, card); perr != nil {
		t.Fatalf("unchanged recipe a minute later = %+v, want saved", perr)
	}
	read, err := homes.HomeRead(t.Context(), e.member.ID, protocol.EnvRecipePath)
	if err != nil || !strings.Contains(string(read.Content), "# drafted 2031-03-04T10:00:00Z\n") {
		t.Fatalf("recipe = %q, %v; want it drafted as of the card", read.Content, err)
	}
	if got := runsRecorded(e, "env-draft-start"); len(got) != 0 {
		t.Fatalf("drafting started the environment: %v", got)
	}
}

// TestAssistantNeverDeletesAnAgentDefinition: from the Assistant,
// agent_remove removes a shipped agent's install only; a member's own
// definition is refused with the person-only sentence, at the card and at
// the run, and stays.
func TestAssistantNeverDeletesAnAgentDefinition(t *testing.T) {
	t.Parallel()
	e, _, _ := newEnvironmentEnv(t)
	defineAgent(t, e, "mine", `{"Name":"mine","Executable":"mine","TUIArgs":["mine"],"HeadlessArgs":["mine"]}`)
	_, personOnly := envCard(t, e, e.member.ID, map[string]any{"action": "agent_register"})
	remove := protocol.DailyEnvironmentParams{Action: protocol.DailyEnvironmentAgentRemove, Agent: "mine"}
	if _, perr := envCard(t, e, e.member.ID, remove); perr == nil || personOnly == nil || perr.Code != personOnly.Code || perr.Message != personOnly.Message {
		t.Errorf("remove of a definition = %+v, want %+v", perr, personOnly)
	}
	remove.Pin = "pin-made-up"
	raw, err := json.Marshal(remove)
	if err != nil {
		t.Fatal(err)
	}
	if _, perr := runEnvCard(t, e, e.member.ID, protocol.DailyEnvironmentCardResult{Params: raw}); perr == nil || personOnly == nil || perr.Code != personOnly.Code || perr.Message != personOnly.Message {
		t.Errorf("run of a definition's removal = %+v, want %+v", perr, personOnly)
	}
	if _, err = e.db.GetHarnessDefinition(t.Context(), e.member.ID, "mine"); err != nil {
		t.Fatalf("mine after refused removals: %v", err)
	}
}

// TestRecipeRefusalsAreFixedSentences: a drafted recipe the Assistant
// cannot show or save gets one answer, whatever about the recipe is the
// reason.
func TestRecipeRefusalsAreFixedSentences(t *testing.T) {
	t.Parallel()
	e, runs, homes := newEnvironmentEnv(t)
	e.srv.draftNow = (&testClock{now: time.Date(2031, 3, 4, 10, 0, 30, 0, time.UTC)}).Now
	const drafted = "# drafted 2031-03-04T10:00:00Z\n"
	reasons := []struct{ name, old, draft string }{
		{"secret in the draft", "#!/bin/sh\n", recipeA + "export KEY=" + madeUpKey + "\n"},
		{"draft the recipe holds", recipeA + drafted, recipeA},
		{"control character in the draft", "#!/bin/sh\n", recipeA + "echo \x1b[31mred\n"},
		{"CR LF recipe replaced", "#!/bin/sh\r\nset -e\r\n", recipeA},
	}
	var first *protocol.Error
	for _, r := range reasons {
		homeFile(t, homes, e.member.ID, protocol.EnvRecipePath, r.old)
		runs.set(true, r.draft)
		_, perr := envCard(t, e, e.member.ID, protocol.DailyEnvironmentParams{Action: protocol.DailyEnvironmentDraftRecipe})
		if first == nil {
			first = perr
		}
		if perr == nil || first == nil || perr.Code != first.Code || perr.Message != first.Message || strings.Contains(perr.Message, madeUpKey) {
			t.Errorf("%s = %+v; %s = %+v; want the same code and sentence", r.name, perr, reasons[0].name, first)
		}
	}
}
