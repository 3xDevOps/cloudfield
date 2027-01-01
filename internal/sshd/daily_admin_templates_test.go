package sshd

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	grants "github.com/cloudfield-ai/cloudfield/internal/grant"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func adminCardFor(t *testing.T, e *testEnv, member domain.MemberID, method string, params any) (protocol.DailyCard, *protocol.Error) {
	t.Helper()
	var card protocol.DailyCard
	raw, perr := e.srv.AssistantLocal(member).Call(t.Context(), protocol.MethodDailyAdminCard, repoParams(t, protocol.DailyAdminCardParams{Method: method, Params: repoParams(t, params)}))
	if perr == nil {
		if err := json.Unmarshal(raw, &card); err != nil {
			t.Fatal(err)
		}
	}
	return card, perr
}

func cardLine(card protocol.DailyCard, label string) string {
	for _, l := range card.Lines {
		if l.Label == label {
			return l.Value
		}
	}
	return ""
}

// templateCardEnv is a workspace with template nightly, scheduled by Bob,
// a collaborator.
func templateCardEnv(t *testing.T) (*testEnv, domain.MemberID) {
	t.Helper()
	return templateCardEnvAt(t, &testClock{now: time.Date(2026, 12, 15, 3, 0, 0, 0, time.UTC)})
}

func templateCardEnvAt(t *testing.T, clock *testClock) (*testEnv, domain.MemberID) {
	t.Helper()
	e := templateEnv(t, clock, func(c *Config) { c.AssistantActions = true })
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	ws := string(e.ws.ID)
	if _, perr := e.srv.dispatch(t.Context(), e.member.ID, protocol.MethodTemplateSave, repoParams(t, protocol.TemplateSaveParams{WorkspaceID: ws, Name: "nightly", Task: "upgrade deps", Harness: "claude", Mode: "headless"})); perr != nil {
		t.Fatal(perr)
	}
	if _, perr := e.srv.dispatch(t.Context(), bob.ID, protocol.MethodScheduleSave, repoParams(t, protocol.ScheduleSaveParams{WorkspaceID: ws, Template: "nightly", Cron: "0 3 * * 1-5"})); perr != nil {
		t.Fatal(perr)
	}
	return e, bob.ID
}

func TestScheduleCardSaysEachRunUsesTheTemplateAsSaved(t *testing.T) {
	t.Parallel()
	e, bob := templateCardEnv(t)
	card, perr := adminCardFor(t, e, bob, protocol.MethodScheduleSave, protocol.ScheduleSaveParams{WorkspaceID: string(e.ws.ID), Template: "nightly", Cron: "0 4 * * *"})
	if perr != nil {
		t.Fatal(perr)
	}
	admin := e.member.DisplayName
	for label, want := range map[string]string{
		"When":     "0 4 * * *; next ",
		"Runs as":  "you, on your claude login",
		"Agent":    "claude · headless · model default · effort default",
		"Each run": "Each run uses the template as it is saved at that run. Who may change it: " + admin + ".",
		"Replaces": "0 3 * * 1-5 (set by you)",
	} {
		if got := cardLine(card, label); !strings.HasPrefix(got, want) {
			t.Errorf("line %s = %q, want %q", label, got, want)
		}
	}
	if card.Warning != "This schedule starts a session on its own at each time below. You will not be asked again." || card.Confirm != "Save schedule" {
		t.Errorf("warning %q, confirm %q", card.Warning, card.Confirm)
	}
	if card.Body == nil || card.Body.Text != "upgrade deps" || card.Target.Label != e.ws.Name {
		t.Errorf("card = %+v, want the whole task in %s", card, e.ws.Name)
	}
}

func TestTemplateCardsListTheSchedulesOnTheTemplate(t *testing.T) {
	t.Parallel()
	e, _ := templateCardEnv(t)
	ws := string(e.ws.ID)
	save, perr := adminCardFor(t, e, e.member.ID, protocol.MethodTemplateSave, protocol.TemplateSaveParams{WorkspaceID: ws, Name: "nightly", Task: "upgrade all deps", Harness: "claude", Mode: "headless"})
	if perr != nil {
		t.Fatal(perr)
	}
	if got := cardLine(save, "Schedules"); got != "0 3 * * 1-5, runs as Bob" {
		t.Errorf("save card schedules = %q", got)
	}
	if save.Body == nil || save.Body.Kind != protocol.DailyBodyDiff || !strings.Contains(save.Body.Text, "-upgrade deps\n\\ No newline at end of file\n+upgrade all deps\n") {
		t.Errorf("save card body = %+v, want the task's diff", save.Body)
	}
	del, perr := adminCardFor(t, e, e.member.ID, protocol.MethodTemplateDelete, protocol.TemplateDeleteParams{WorkspaceID: ws, Name: "nightly"})
	if perr != nil {
		t.Fatal(perr)
	}
	if cardLine(del, "Schedules") != "0 3 * * 1-5, runs as Bob" || !strings.Contains(del.Lost, "deletes its schedule and web request triggers with it") {
		t.Errorf("delete card = %+v, want Bob's schedule and that it is deleted with the template", del.Lines)
	}
}

func TestTemplateCardRefusedBelowAdmin(t *testing.T) {
	t.Parallel()
	e, bob := templateCardEnv(t)
	_, perr := adminCardFor(t, e, bob, protocol.MethodTemplateSave, protocol.TemplateSaveParams{WorkspaceID: string(e.ws.ID), Name: "nightly", Task: "x", Harness: "claude"})
	if perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("collaborator's template card = %+v, want denied", perr)
	}
}

func TestScheduleCardRefusedForAnotherMembersSchedule(t *testing.T) {
	t.Parallel()
	e, _ := templateCardEnv(t)
	_, cody := addMember(t, e, "Cody", domain.RoleCollaborator, false)
	_, perr := adminCardFor(t, e, cody.ID, protocol.MethodScheduleDelete, protocol.ScheduleDeleteParams{WorkspaceID: string(e.ws.ID), Template: "nightly"})
	if perr == nil || perr.Code != protocol.CodeDenied || perr.Message != "Only the schedule's creator or a workspace admin may change it." {
		t.Fatalf("Cody's card for Bob's schedule = %+v, want denied", perr)
	}
}

func TestAdminParamsUnknownFieldRefused(t *testing.T) {
	t.Parallel()
	e, _ := templateCardEnv(t)
	_, perr := adminCardFor(t, e, e.member.ID, protocol.MethodScheduleSave, map[string]any{"workspace_id": string(e.ws.ID), "template": "nightly", "cron": "0 4 * * *", "member_id": "someone"})
	if perr == nil || perr.Code != protocol.CodeInvalidParams || !strings.Contains(perr.Message, "member_id") {
		t.Fatalf("card with an unknown field = %+v, want refused", perr)
	}
}

// TestScheduleCardAcceptsTheRulesTheSchedulerAccepts: the schedule card
// parses a rule as schedule.save does, and refuses each rule it refuses
// with the same words.
func TestScheduleCardAcceptsTheRulesTheSchedulerAccepts(t *testing.T) {
	t.Parallel()
	e, _ := templateCardEnv(t)
	for _, spec := range []string{"TZ=UTC", "CRON_TZ=Europe/Berlin", "0 0 31 4 *", "not a rule", "CRON_TZ=Europe/Berlin 0 9 * * *", "@every 1h"} {
		p := protocol.ScheduleSaveParams{WorkspaceID: string(e.ws.ID), Template: "nightly", Cron: spec}
		_, cardErr := adminCardFor(t, e, e.member.ID, protocol.MethodScheduleSave, p)
		_, saveErr := e.srv.dispatch(t.Context(), e.member.ID, protocol.MethodScheduleSave, repoParams(t, p))
		if (cardErr == nil) != (saveErr == nil) || cardErr != nil && (cardErr.Code != saveErr.Code || cardErr.Message != saveErr.Message) {
			t.Errorf("cron %q: card %+v, schedule.save %+v, want the same answer", spec, cardErr, saveErr)
		}
	}
}

// runAdminCard runs method as member's Assistant under a running card that
// showed card.
func runAdminCard(t *testing.T, e *testEnv, member domain.MemberID, method string, params any, card protocol.DailyCard) *protocol.Error {
	t.Helper()
	_, perr := runAdminCardReply(t, e, member, method, params, card)
	return perr
}

// runAdminCardReply is runAdminCard with the call's reply.
func runAdminCardReply(t *testing.T, e *testEnv, member domain.MemberID, method string, params any, card protocol.DailyCard) (json.RawMessage, *protocol.Error) {
	t.Helper()
	raw := repoParams(t, params)
	shown, err := json.Marshal(protocol.AssistantConfirmation{Method: method, Params: raw, Daily: &card})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	id := fmt.Sprintf("card-%d", now.UnixNano())
	if err = e.db.AddAssistantCard(t.Context(), &store.AssistantCard{ID: id, MemberID: member, Method: method, Params: string(raw), Card: string(shown), Origin: "{}",
		State: protocol.AssistantCardRunning, CreatedAt: now, ExpiresAt: now.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	return e.srv.AssistantLocal(member).Call(grants.WithVoucher(t.Context(), grants.Voucher{Card: id}), method, raw)
}

func mustAdminCard(t *testing.T, e *testEnv, member domain.MemberID, method string, params any) protocol.DailyCard {
	t.Helper()
	card, perr := adminCardFor(t, e, member, method, params)
	if perr != nil {
		t.Fatalf("%s card: %+v", method, perr)
	}
	return card
}

func cardFact(card protocol.DailyCard, name string) string {
	for _, f := range card.Facts {
		if f.Name == name {
			return f.Value
		}
	}
	return ""
}

func saveTemplate(t *testing.T, e *testEnv, p protocol.TemplateSaveParams) {
	t.Helper()
	p.WorkspaceID = string(e.ws.ID)
	if _, perr := e.srv.dispatch(t.Context(), e.member.ID, protocol.MethodTemplateSave, repoParams(t, p)); perr != nil {
		t.Fatalf("template.save %s: %+v", p.Name, perr)
	}
}

// TestTemplateDeleteRefusesScheduleAddedAfterRecheck: a template delete
// from a card runs only while the template's version and schedule are the
// ones the card showed, checked with the delete under one lock.
func TestTemplateDeleteRefusesScheduleAddedAfterRecheck(t *testing.T) {
	t.Parallel()
	e, bob := templateCardEnv(t)
	saveTemplate(t, e, protocol.TemplateSaveParams{Name: "weekly", Task: "tidy the docs", Harness: "claude"})
	del := protocol.TemplateDeleteParams{WorkspaceID: string(e.ws.ID), Name: "weekly"}
	card := mustAdminCard(t, e, e.member.ID, protocol.MethodTemplateDelete, del)
	if _, perr := e.srv.dispatch(t.Context(), bob, protocol.MethodScheduleSave, repoParams(t, protocol.ScheduleSaveParams{WorkspaceID: string(e.ws.ID), Template: "weekly", Cron: "0 5 * * *"})); perr != nil {
		t.Fatal(perr)
	}
	if perr := runAdminCard(t, e, e.member.ID, protocol.MethodTemplateDelete, del, card); perr == nil || perr.Code != protocol.CodeConflict || !strings.Contains(perr.Message, "Schedule changed after the card was made") {
		t.Fatalf("delete after a schedule was added = %+v, want refused", perr)
	}
	list, err := e.srv.cfg.Services.Templates.Schedules(t.Context(), e.ws.ID)
	if err != nil || len(list) != 2 {
		t.Fatalf("schedules = %d, %v, want Bob's kept", len(list), err)
	}
	card = mustAdminCard(t, e, e.member.ID, protocol.MethodTemplateDelete, del)
	if perr := runAdminCard(t, e, e.member.ID, protocol.MethodTemplateDelete, del, card); perr != nil {
		t.Fatalf("delete as the card shows it = %+v", perr)
	}
}

func TestTemplateSaveCardRefusesChangedVersion(t *testing.T) {
	t.Parallel()
	e, _ := templateCardEnv(t)
	save := protocol.TemplateSaveParams{WorkspaceID: string(e.ws.ID), Name: "nightly", Task: "upgrade all deps", Harness: "claude", Mode: "headless"}
	card := mustAdminCard(t, e, e.member.ID, protocol.MethodTemplateSave, save)
	saveTemplate(t, e, protocol.TemplateSaveParams{Name: "nightly", Task: "upgrade deps and test", Harness: "claude"})
	if perr := runAdminCard(t, e, e.member.ID, protocol.MethodTemplateSave, save, card); perr == nil || perr.Code != protocol.CodeConflict || !strings.Contains(perr.Message, "Template version changed after the card was made") {
		t.Fatalf("save after the template was saved again = %+v, want refused", perr)
	}
	list, err := e.srv.cfg.Services.Templates.List(t.Context(), e.ws.ID)
	if err != nil || len(list) != 1 || list[0].Task != "upgrade deps and test" {
		t.Fatalf("templates = %+v, %v, want the other save kept", list, err)
	}
}

func TestTemplateCardsPinTheVersionAndScheduleTheyShow(t *testing.T) {
	t.Parallel()
	e, bob := templateCardEnv(t)
	ws := string(e.ws.ID)
	save := protocol.TemplateSaveParams{WorkspaceID: ws, Name: "nightly", Task: "upgrade all deps", Harness: "claude"}
	before := mustAdminCard(t, e, e.member.ID, protocol.MethodTemplateSave, save)
	saveTemplate(t, e, protocol.TemplateSaveParams{Name: "nightly", Task: "upgrade deps", Harness: "claude", BudgetUSD: 3})
	if _, perr := e.srv.dispatch(t.Context(), bob, protocol.MethodScheduleSave, repoParams(t, protocol.ScheduleSaveParams{WorkspaceID: ws, Template: "nightly", Cron: "0 6 * * *"})); perr != nil {
		t.Fatal(perr)
	}
	after := mustAdminCard(t, e, e.member.ID, protocol.MethodTemplateSave, save)
	for _, name := range []string{"template_budget", "schedule"} {
		if cardFact(before, name) == "" || cardFact(before, name) == cardFact(after, name) {
			t.Errorf("fact %s = %q before, %q after, want it to follow the template", name, cardFact(before, name), cardFact(after, name))
		}
	}
	saveTemplate(t, e, protocol.TemplateSaveParams{Name: "nightly", Task: "upgrade deps now", Harness: "claude", BudgetUSD: 3})
	if again := mustAdminCard(t, e, e.member.ID, protocol.MethodTemplateDelete, protocol.TemplateDeleteParams{WorkspaceID: ws, Name: "nightly"}); cardFact(again, "template_version") == cardFact(after, "template_version") {
		t.Errorf("template_version did not follow a new save: %q", cardFact(again, "template_version"))
	}
}

// TestDailyCardDigestsUse32HexDigits: the template version a template
// card shows and compares is 32 hex digits.
func TestDailyCardDigestsUse32HexDigits(t *testing.T) {
	t.Parallel()
	e, _ := templateCardEnv(t)
	saveTemplate(t, e, protocol.TemplateSaveParams{Name: "nightly", Task: "upgrade deps", Harness: "claude"})
	card := mustAdminCard(t, e, e.member.ID, protocol.MethodTemplateDelete, protocol.TemplateDeleteParams{WorkspaceID: string(e.ws.ID), Name: "nightly"})
	if v := cardFact(card, "template_version"); len(v) != 32 || strings.Trim(v, "0123456789abcdef") != "" {
		t.Fatalf("template_version = %q, want 32 hex digits", v)
	}
}

func TestScheduleCardShowsRenderedTaskOrRefuses(t *testing.T) {
	t.Parallel()
	e, _ := templateCardEnv(t)
	saveTemplate(t, e, protocol.TemplateSaveParams{Name: "deploy", Task: "deploy {{target}}", Harness: "claude", Permission: "root", Params: map[string]string{"target": "production"}})
	saveTemplate(t, e, protocol.TemplateSaveParams{Name: "release", Task: "cut release {{version}}", Harness: "claude"})
	card := mustAdminCard(t, e, e.member.ID, protocol.MethodScheduleSave, protocol.ScheduleSaveParams{WorkspaceID: string(e.ws.ID), Template: "deploy", Cron: "0 4 * * *"})
	if card.Body == nil || card.Body.Text != "deploy production" {
		t.Errorf("schedule card body = %+v, want the task as it runs", card.Body)
	}
	if got := cardLine(card, "Permission"); got != "root" {
		t.Errorf("schedule card permission = %q, want root", got)
	}
	p := protocol.ScheduleSaveParams{WorkspaceID: string(e.ws.ID), Template: "release", Cron: "0 4 * * *"}
	_, cardErr := adminCardFor(t, e, e.member.ID, protocol.MethodScheduleSave, p)
	_, saveErr := e.srv.dispatch(t.Context(), e.member.ID, protocol.MethodScheduleSave, repoParams(t, p))
	if cardErr == nil || saveErr == nil || cardErr.Code != saveErr.Code || cardErr.Message != saveErr.Message {
		t.Errorf("schedule card for a template with no default = %+v, schedule.save %+v, want the same refusal", cardErr, saveErr)
	}
}

func TestTemplateSaveCardShowsEveryChangedFieldBeforeAndAfter(t *testing.T) {
	t.Parallel()
	e, _ := templateCardEnv(t)
	saveTemplate(t, e, protocol.TemplateSaveParams{Name: "release", Task: "cut release {{version}}", Harness: "claude", Params: map[string]string{"version": "1.0"}, BudgetUSD: 5})
	card := mustAdminCard(t, e, e.member.ID, protocol.MethodTemplateSave, protocol.TemplateSaveParams{WorkspaceID: string(e.ws.ID), Name: "release", Task: "cut release {{version}}", Harness: "claude", Model: "opus", Permission: "root"})
	for label, want := range map[string]string{
		"Permission":         "default → root",
		"Agent":              "claude · headless · model default · effort default → claude · headless · model opus · effort default",
		"Parameter defaults": "version=1.0 → none",
		"Budget hint":        "$5.00 a run → none",
	} {
		if got := cardLine(card, label); got != want {
			t.Errorf("line %s = %q, want %q", label, got, want)
		}
	}
	if card.Body == nil || card.Body.Label != "Task, unchanged" || card.Body.Text != "cut release {{version}}" {
		t.Errorf("body = %+v", card.Body)
	}
}

func TestTemplateCardRefusesInvalidDefinition(t *testing.T) {
	t.Parallel()
	e, _ := templateCardEnv(t)
	for _, p := range []protocol.TemplateSaveParams{
		{Name: "odd", Task: "x", Harness: "claude", Mode: "sideways"},
		{Name: "odd", Task: "x", Harness: "claude", Params: map[string]string{"target": "prod"}},
		{Name: "bad name!", Task: "x", Harness: "claude"},
	} {
		p.WorkspaceID = string(e.ws.ID)
		_, cardErr := adminCardFor(t, e, e.member.ID, protocol.MethodTemplateSave, p)
		_, saveErr := e.srv.dispatch(t.Context(), e.member.ID, protocol.MethodTemplateSave, repoParams(t, p))
		if cardErr == nil || saveErr == nil || cardErr.Code != saveErr.Code || cardErr.Message != saveErr.Message {
			t.Errorf("%+v: card %+v, template.save %+v, want the same refusal", p, cardErr, saveErr)
		}
	}
}

// TestScheduleCardShowsNextRun: the next run is the instant the scheduler
// computes on its own clock.
func TestScheduleCardShowsNextRun(t *testing.T) {
	t.Parallel()
	e, _ := templateCardEnvAt(t, &testClock{now: time.Date(2031, 3, 4, 3, 30, 0, 0, time.UTC)})
	card := mustAdminCard(t, e, e.member.ID, protocol.MethodScheduleSave, protocol.ScheduleSaveParams{WorkspaceID: string(e.ws.ID), Template: "nightly", Cron: "CRON_TZ=UTC 0 4 * * *"})
	if got := cardLine(card, "When"); got != "CRON_TZ=UTC 0 4 * * *; next 2031-03-04 04:00 UTC" {
		t.Errorf("When = %q", got)
	}
}

func TestIntervalScheduleSurvivesApprovalDelay(t *testing.T) {
	t.Parallel()
	clock := &testClock{now: time.Date(2031, 3, 4, 3, 30, 0, 0, time.UTC)}
	e, _ := templateCardEnvAt(t, clock)
	p := protocol.ScheduleSaveParams{WorkspaceID: string(e.ws.ID), Template: "nightly", Cron: "@every 1h"}
	card := mustAdminCard(t, e, e.member.ID, protocol.MethodScheduleSave, p)
	clock.set(clock.Now().Add(90 * time.Second))
	if later := mustAdminCard(t, e, e.member.ID, protocol.MethodScheduleSave, p); !reflect.DeepEqual(card, later) {
		t.Errorf("card after 90 s = %+v, want %+v", later.Lines, card.Lines)
	}
	if got := cardLine(card, "When"); got != "@every 1h; first run 1h after it is saved" {
		t.Errorf("When = %q", got)
	}
}

// noteCardEnv is a team memory whose admin is the env's member, with Bob
// and Cody, collaborators, and a member note of Bob's.
func noteCardEnv(t *testing.T) (e *testEnv, bob, cody domain.MemberID, note protocol.MemoryItem) {
	t.Helper()
	e, _, _ = newMemoryEnv(t)
	e.srv.cfg.AssistantActions = true
	_, b := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	_, c := addMember(t, e, "Cody", domain.RoleCollaborator, false)
	raw, perr := e.srv.dispatch(t.Context(), b.ID, protocol.MethodMemoryAdd, repoParams(t, protocol.MemoryAddParams{WorkspaceID: string(e.ws.ID),
		Kind: protocol.MemoryKindGotcha, Text: "Run the migrations before the tests.\n\nThe tests read the new columns.", Scope: protocol.MemoryScopeMember}))
	if perr != nil {
		t.Fatal(perr)
	}
	var added protocol.MemoryAddResult
	if err := json.Unmarshal(raw, &added); err != nil {
		t.Fatal(err)
	}
	return e, b.ID, c.ID, added.Item
}

func TestNoteRemoveCardShowsAndPinsTheWholeNote(t *testing.T) {
	t.Parallel()
	e, bob, _, note := noteCardEnv(t)
	card := mustAdminCard(t, e, bob, protocol.MethodMemoryRm, protocol.MemoryRmParams{WorkspaceID: string(e.ws.ID), ID: note.ID})
	if card.Body == nil || card.Body.Text != note.Title+"\n\n"+note.Body {
		t.Fatalf("note card body = %+v, want the whole note", card.Body)
	}
	if fact := cardFact(card, "note"); len(fact) != 32 || fact != cardDigest(sha256Hex([]byte(card.Body.Text))) {
		t.Errorf("note fact = %q, want the SHA-256 of the text shown", fact)
	}
	if card.Confirm != "Remove note" || !strings.Contains(card.Lost, "deleted for everyone") {
		t.Errorf("confirm %q, lost %q", card.Confirm, card.Lost)
	}
}

func TestNoteRemoveCardRefusesASessionsNotes(t *testing.T) {
	t.Parallel()
	e, bob, _, note := noteCardEnv(t)
	for _, p := range []protocol.MemoryRmParams{{WorkspaceID: string(e.ws.ID), RunID: string(e.run.ID)}, {WorkspaceID: string(e.ws.ID)}, {WorkspaceID: string(e.ws.ID), ID: note.ID, RunID: string(e.run.ID)}} {
		if _, perr := adminCardFor(t, e, bob, protocol.MethodMemoryRm, p); perr == nil || perr.Code != protocol.CodeInvalidParams || !strings.Contains(perr.Message, "removes one team note by id") {
			t.Errorf("%+v = %+v, want refused", p, perr)
		}
	}
}

func TestNoteRemoveCardChecksOwner(t *testing.T) {
	t.Parallel()
	e, _, cody, note := noteCardEnv(t)
	p := protocol.MemoryRmParams{WorkspaceID: string(e.ws.ID), ID: note.ID}
	_, cardErr := adminCardFor(t, e, cody, protocol.MethodMemoryRm, p)
	if cardErr == nil || cardErr.Code != protocol.CodeDenied || !strings.Contains(cardErr.Message, "only they or an admin may remove it") {
		t.Fatalf("Cody's card for Bob's member note = %+v, want denied", cardErr)
	}
	mustAdminCard(t, e, e.member.ID, protocol.MethodMemoryRm, p)
}

// TestDailyCardReadsAnswerOnlyTheAssistantWithActionsOn: the card reads
// answer the member's Assistant while assistant-actions is on, and refuse
// the member's own control channel, a connector, and the Assistant with
// the option off.
func TestDailyCardReadsAnswerOnlyTheAssistantWithActionsOn(t *testing.T) {
	t.Parallel()
	checkout, _ := newCheckoutEnv(t)
	admin, _ := templateCardEnv(t)
	for _, tc := range []struct {
		e      *testEnv
		method string
		params json.RawMessage
	}{
		{checkout, protocol.MethodDailyCheckoutCard, repoParams(t, protocol.DailyCheckoutParams{Action: protocol.DailyCheckoutWrite, RunID: string(checkout.run.ID), Path: "a.txt",
			Edits: []protocol.DailyEdit{{Old: "one", New: "1"}}})},
		{admin, protocol.MethodDailyAdminCard, repoParams(t, protocol.DailyAdminCardParams{Method: protocol.MethodTemplateDelete,
			Params: repoParams(t, protocol.TemplateDeleteParams{WorkspaceID: string(admin.ws.ID), Name: "nightly"})})},
	} {
		member := tc.e.member.ID
		connector := tc.e.srv.ConnectorLocal(ConnectorGrant{Member: member}, "con-1", "ChatGPT", []string{ConnectorScopeRead, ConnectorScopeWrite})
		doors := []struct {
			name string
			call func() *protocol.Error
		}{
			{"the member's control channel", func() *protocol.Error {
				_, perr := tc.e.srv.dispatch(t.Context(), member, tc.method, tc.params)
				return perr
			}},
			{"a connector", func() *protocol.Error {
				_, perr := connector.Call(t.Context(), tc.method, tc.params)
				return perr
			}},
			{"the Assistant with assistant-actions off", func() *protocol.Error {
				tc.e.srv.cfg.AssistantActions = false
				defer func() { tc.e.srv.cfg.AssistantActions = true }()
				_, perr := tc.e.srv.AssistantLocal(member).Call(t.Context(), tc.method, tc.params)
				return perr
			}},
		}
		for _, door := range doors {
			if perr := door.call(); perr == nil || perr.Code != protocol.CodeDenied {
				t.Errorf("%s from %s = %+v, want denied", tc.method, door.name, perr)
			}
		}
		if _, perr := tc.e.srv.AssistantLocal(member).Call(t.Context(), tc.method, tc.params); perr != nil {
			t.Errorf("%s from the Assistant = %+v, want its card", tc.method, perr)
		}
	}
}

// TestFactsStillNamesAChangedDigestFactWithoutItsValues: the check a
// daily call makes as it runs names a changed digest fact, never its
// values.
func TestFactsStillNamesAChangedDigestFactWithoutItsValues(t *testing.T) {
	t.Parallel()
	was := []protocol.DailyFact{{Name: "variables", Label: "The variables it changes (SHA-256)", Value: cardDigest(sha256Hex([]byte("one")))}}
	now := []protocol.DailyFact{{Name: "variables", Label: "The variables it changes (SHA-256)", Value: cardDigest(sha256Hex([]byte("two")))}}
	want := "Nothing was run: The variables it changes (SHA-256) changed after the card was made."
	if perr := factsStill(was, now); perr == nil || perr.Code != protocol.CodeConflict || perr.Message != want {
		t.Fatalf("factsStill = %+v, want %q", perr, want)
	}
}
