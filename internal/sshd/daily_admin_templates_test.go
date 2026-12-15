package sshd

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func adminCardFor(t *testing.T, e *testEnv, member domain.MemberID, method string, params any) (protocol.DailyCard, *protocol.Error) {
	t.Helper()
	var card protocol.DailyCard
	raw, perr := e.srv.dispatch(t.Context(), member, protocol.MethodDailyAdminCard, repoParams(t, protocol.DailyAdminCardParams{Method: method, Params: repoParams(t, params)}))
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
	e := templateEnv(t, &testClock{now: time.Date(2026, 12, 15, 3, 0, 0, 0, time.UTC)})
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
	if cardLine(del, "Schedules") != "0 3 * * 1-5, runs as Bob" || !strings.Contains(del.Lost, "deletes its schedule with it") {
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
