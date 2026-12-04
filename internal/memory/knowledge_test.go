package memory

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

func wantDenied(t *testing.T, what string, err error, contains string) {
	t.Helper()
	var perr *protocol.Error
	if !errors.As(err, &perr) || perr.Code != protocol.CodeDenied || !strings.Contains(perr.Message, contains) {
		t.Errorf("%s = %v; want denied with %q", what, err, contains)
	}
}

// Decision 1: a collaborator's workspace rule waits for an admin, whose
// own write is active at once; a session only proposes, and other sessions
// do not see its proposal.
func TestKnowledgeRuleRoles(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	admin := f.member("Ada", domain.RoleAdmin)
	ws := string(f.ws.ID)
	rule := protocol.KnowledgeWriteParams{WorkspaceID: ws, Type: "rule", Text: "Run make lint before every push"}

	proposed, err := f.svc.KnowledgeWrite(ctx, f.dana.ID, rule)
	if err != nil {
		t.Fatal(err)
	}
	if proposed.Item.State != "proposed" {
		t.Fatalf("a collaborator's workspace rule is %s; want proposed", proposed.Item.State)
	}
	_, err = f.svc.KnowledgeActivate(ctx, f.dana.ID, protocol.KnowledgeActivateParams{WorkspaceID: ws, ID: proposed.Item.ID, Version: 1})
	wantDenied(t, "a collaborator's activate", err,
		"knowledge.activate: permission denied: a collaborator may propose a workspace rule; a workspace admin makes it active (cloudfield knowledge activate "+proposed.Item.ID+")")
	active, err := f.svc.KnowledgeActivate(ctx, admin.ID, protocol.KnowledgeActivateParams{WorkspaceID: ws, ID: proposed.Item.ID, Version: 1})
	if err != nil || active.Item.State != "active" || active.Item.Trust != "authority" || active.Item.ApprovedBy != string(admin.ID) {
		t.Fatalf("admin's activate = %+v, %v; want active authority approved by the admin", active.Item, err)
	}
	own, err := f.svc.KnowledgeWrite(ctx, admin.ID, protocol.KnowledgeWriteParams{WorkspaceID: ws, Type: "rule", Text: "Never force-push main"})
	if err != nil || own.Item.State != "active" {
		t.Fatalf("an admin's write = %+v, %v; want active at once", own.Item, err)
	}
	mine, err := f.svc.KnowledgeWrite(ctx, f.dana.ID, protocol.KnowledgeWriteParams{WorkspaceID: ws, Type: "rule", Scope: "member", Text: "Answer me in short lines"})
	if err != nil || mine.Item.State != "active" || mine.Item.ScopeRef != string(f.dana.ID) {
		t.Fatalf("a member's rule for themselves = %+v, %v; want active for them", mine.Item, err)
	}
	_, err = f.svc.KnowledgeInvalidate(ctx, f.dana.ID, protocol.KnowledgeInvalidateParams{WorkspaceID: ws, ID: own.Item.ID})
	wantDenied(t, "a collaborator's withdrawal of the admin's rule", err, "a workspace admin makes it active")
	edited, err := f.svc.KnowledgeWrite(ctx, admin.ID, protocol.KnowledgeWriteParams{WorkspaceID: ws, ID: own.Item.ID, ExpectedVersion: 1, Type: "rule", Text: "Never force-push main or release"})
	if err != nil || edited.Item.Version != 2 || edited.Item.ApprovedBy != string(admin.ID) {
		t.Fatalf("admin's edit = %+v, %v; want v2 approved by the admin", edited.Item, err)
	}
	if _, err = f.svc.KnowledgeWrite(ctx, admin.ID, protocol.KnowledgeWriteParams{WorkspaceID: ws, ID: own.Item.ID, ExpectedVersion: 1, Type: "rule", Text: "Stale"}); err == nil {
		t.Error("an edit of v1 after v2 was saved; want a conflict")
	}

	r1, r2 := f.run(f.dana, "claude", "one"), f.run(f.dana, "codex", "two")
	raw, err := f.agent(r1, protocol.MethodKnowledgeWrite, protocol.KnowledgeWriteParams{Type: "rule", Text: "Agents should batch commits"})
	if err != nil {
		t.Fatal(err)
	}
	var byAgent protocol.KnowledgeItemResult
	if err = json.Unmarshal(raw, &byAgent); err != nil {
		t.Fatal(err)
	}
	if byAgent.Item.State != "proposed" || byAgent.Item.Source != "agent" || byAgent.Item.RunID != string(r1.ID) {
		t.Errorf("an agent's rule = %+v; want a proposal from its session", byAgent.Item)
	}
	if _, err = f.agent(r2, protocol.MethodKnowledgeShow, protocol.KnowledgeShowParams{ID: byAgent.Item.ID}); err == nil {
		t.Error("another session read r1's proposal; want not found")
	}
	if _, err = f.agent(r1, protocol.MethodKnowledgeShow, protocol.KnowledgeShowParams{ID: byAgent.Item.ID}); err != nil {
		t.Errorf("r1 reading its own proposal: %v", err)
	}
	if _, err = f.agent(r1, protocol.MethodKnowledgeActivate, protocol.KnowledgeActivateParams{ID: byAgent.Item.ID, Version: 1}); err == nil {
		t.Error("a session activated a rule; want method not found")
	}
	if _, err = f.agent(r1, protocol.MethodKnowledgeList, protocol.KnowledgeListParams{Type: "preference"}); err == nil {
		t.Error("a session listed its owner's preferences; want refused")
	}
}

// A directive needs an expiry within 24 hours, and a go supersedes a hold.
func TestKnowledgeDirectiveHoldAndGo(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	admin := f.member("Ada", domain.RoleAdmin)
	ws := string(f.ws.ID)
	late := time.Now().Add(25 * time.Hour)
	if _, err := f.svc.KnowledgeWrite(ctx, admin.ID, protocol.KnowledgeWriteParams{WorkspaceID: ws, Type: "rule", Directive: true, ExpiresAt: &late, Text: "Hold"}); err == nil {
		t.Error("a directive expiring in 25h was stored; want refused")
	}
	until := time.Now().Add(4 * time.Hour)
	hold, err := f.svc.KnowledgeWrite(ctx, admin.ID, protocol.KnowledgeWriteParams{WorkspaceID: ws, Type: "rule", Directive: true, ExpiresAt: &until, Text: "Hold merges to main"})
	if err != nil || hold.Item.State != "active" || !hold.Item.Directive {
		t.Fatalf("hold = %+v, %v; want an active directive", hold.Item, err)
	}
	_, err = f.svc.KnowledgeSupersede(ctx, f.dana.ID, protocol.KnowledgeSupersedeParams{WorkspaceID: ws, ID: hold.Item.ID, Text: "Go"})
	wantDenied(t, "a collaborator's go", err, "a workspace admin makes it active")
	goAhead, err := f.svc.KnowledgeSupersede(ctx, admin.ID, protocol.KnowledgeSupersedeParams{WorkspaceID: ws, ID: hold.Item.ID, Text: "Merges to main may resume"})
	if err != nil || goAhead.Superseded.State != "superseded" || goAhead.Superseded.SupersededBy != goAhead.Item.ID || goAhead.Item.State != "active" {
		t.Fatalf("go = %+v, %v; want the hold superseded by an active go", goAhead, err)
	}
	listed, err := f.svc.KnowledgeList(ctx, f.dana.ID, protocol.KnowledgeListParams{WorkspaceID: ws, Type: "rule"})
	if err != nil || len(listed.Items) != 1 || listed.Items[0].ID != goAhead.Item.ID {
		t.Errorf("active rules = %+v, %v; want only the go", listed.Items, err)
	}
}

// Preferences reach only their own member through knowledge.list.
func TestKnowledgeListsOwnPreferences(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	other := f.member("Ola", domain.RoleCollaborator)
	if err := f.db.AddPreference(ctx, &store.Preference{MemberID: f.dana.ID, Text: "Keep replies short", Enabled: true, Source: "settings"}); err != nil {
		t.Fatal(err)
	}
	p := protocol.KnowledgeListParams{WorkspaceID: string(f.ws.ID), Type: protocol.KnowledgeTypePreference}
	own, err := f.svc.KnowledgeList(ctx, f.dana.ID, p)
	if err != nil || len(own.Items) != 1 || own.Items[0].Body != "Keep replies short" {
		t.Errorf("Dana's preferences = %+v, %v; want her one", own.Items, err)
	}
	theirs, err := f.svc.KnowledgeList(ctx, other.ID, p)
	if err != nil || len(theirs.Items) != 0 {
		t.Errorf("Ola's listing = %+v, %v; want none of Dana's", theirs.Items, err)
	}
}
