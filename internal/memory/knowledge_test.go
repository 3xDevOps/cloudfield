package memory

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func wantDenied(t *testing.T, what string, err error, contains string) {
	t.Helper()
	var perr *protocol.Error
	if !errors.As(err, &perr) || perr.Code != protocol.CodeDenied || !strings.Contains(perr.Message, contains) {
		t.Errorf("%s = %v; want denied with %q", what, err, contains)
	}
}

// A collaborator's workspace rule waits for an admin, whose own write is
// active at once; a session only proposes, and other sessions do not see
// its proposal.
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
		"knowledge.activate: permission denied: a collaborator may propose a workspace rule; a workspace admin makes it active (knowledge.activate "+proposed.Item.ID+" at the version reviewed, docs/knowledge.md)")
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
	wantDenied(t, "a collaborator's withdrawal of the admin's rule", err,
		"knowledge.invalidate: permission denied: a collaborator may propose a workspace rule; a workspace admin withdraws it (knowledge.invalidate "+own.Item.ID+", docs/knowledge.md)")
	_, err = f.svc.KnowledgeWrite(ctx, f.dana.ID, protocol.KnowledgeWriteParams{WorkspaceID: ws, ID: own.Item.ID, ExpectedVersion: 1, Type: "rule", Text: "Force-push when you like"})
	wantDenied(t, "a collaborator's edit of the admin's rule", err,
		"knowledge.write: permission denied: a collaborator may propose a workspace rule; a workspace admin edits it (knowledge.write "+own.Item.ID+" with expected_version, docs/knowledge.md)")
	_, err = f.svc.KnowledgeWrite(ctx, admin.ID, protocol.KnowledgeWriteParams{WorkspaceID: ws, ID: own.Item.ID, ExpectedVersion: 1, Type: "rule", Scope: "repository", ScopeRef: "org/api", Text: "Never force-push main"})
	wantError(t, err, protocol.CodeInvalidParams, "knowledge.write: an edit changes only the text; supersede an active directive to change its expiry; for a proposal, withdraw it and propose again with the new expiry; to change the scope, write a new rule and withdraw this one")
	edited, err := f.svc.KnowledgeWrite(ctx, admin.ID, protocol.KnowledgeWriteParams{WorkspaceID: ws, ID: own.Item.ID, ExpectedVersion: 1, Type: "rule", Text: "Never force-push main or release"})
	if err != nil || edited.Item.Version != 2 || edited.Item.ApprovedBy != string(admin.ID) {
		t.Fatalf("admin's edit = %+v, %v; want v2 approved by the admin", edited.Item, err)
	}
	if _, err = f.svc.KnowledgeWrite(ctx, admin.ID, protocol.KnowledgeWriteParams{WorkspaceID: ws, ID: own.Item.ID, ExpectedVersion: 1, Type: "rule", Text: "Stale"}); err == nil {
		t.Error("an edit of v1 after v2 was saved; want a conflict")
	}
	if _, err = f.svc.KnowledgePropose(ctx, admin.ID, protocol.KnowledgeWriteParams{WorkspaceID: ws, ID: own.Item.ID, ExpectedVersion: 2, Type: "rule", Text: "Force-push when you like"}); err == nil {
		t.Error("an admin's proposal against an active rule was stored; want refused")
	}
	if shown, showErr := f.svc.KnowledgeShow(ctx, admin.ID, protocol.KnowledgeShowParams{WorkspaceID: ws, ID: own.Item.ID}); showErr != nil || shown.Item.Version != 2 {
		t.Errorf("the rule after a refused proposal = %+v, %v; want v2 still", shown.Item, showErr)
	}
	if _, err = f.svc.KnowledgeWrite(ctx, admin.ID, protocol.KnowledgeWriteParams{WorkspaceID: ws, Type: "rule", Text: "never force-push  MAIN or release"}); err == nil {
		t.Error("a second rule equal to an active one was stored; want a conflict")
	}
	_, err = f.svc.KnowledgeInvalidate(ctx, admin.ID, protocol.KnowledgeInvalidateParams{WorkspaceID: ws, ID: mine.Item.ID, Reason: "token=" + genericSecret})
	wantDenied(t, "a withdrawal reason holding a secret", err, "of reason; remove the secret and retry")
	_, err = f.svc.KnowledgeWrite(ctx, admin.ID, protocol.KnowledgeWriteParams{WorkspaceID: ws, Type: "rule", Scope: "path", ScopeRef: "<cloudfield-context>", Text: "Path rule"})
	wantDenied(t, "a scope_ref holding a pack tag", err, "scope_ref cannot contain <cloudfield-context")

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
	if _, err = f.svc.KnowledgeInvalidate(ctx, admin.ID, protocol.KnowledgeInvalidateParams{WorkspaceID: ws, ID: byAgent.Item.ID, Reason: "no"}); err != nil {
		t.Fatal(err)
	}
	if _, err = f.agent(r2, protocol.MethodKnowledgeShow, protocol.KnowledgeShowParams{ID: byAgent.Item.ID}); err == nil {
		t.Error("another session read r1's rejected proposal; want not found")
	}
	raw, err = f.agent(r2, protocol.MethodKnowledgeList, protocol.KnowledgeListParams{State: "invalidated"})
	if err != nil || strings.Contains(string(raw), byAgent.Item.ID) {
		t.Errorf("another session's rejected rules = %s, %v; want none of r1's", raw, err)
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
	wantDenied(t, "a collaborator's go", err, "a workspace admin supersedes it (knowledge.supersede "+hold.Item.ID+", docs/knowledge.md)")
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
	for _, text := range []string{"Use tabs", "Write tests first"} {
		if err = f.db.AddPreference(ctx, &store.Preference{MemberID: f.dana.ID, Text: text, Enabled: text == "Use tabs", Source: "settings"}); err != nil {
			t.Fatal(err)
		}
	}
	p.State, p.Limit = "stopped", 0
	if stopped, listErr := f.svc.KnowledgeList(ctx, f.dana.ID, p); listErr != nil || len(stopped.Items) != 1 || stopped.Items[0].Body != "Write tests first" {
		t.Errorf("Dana's stopped preferences = %+v, %v; want the one she stopped", stopped.Items, listErr)
	}
	p.State, p.Limit = "", 1
	if one, listErr := f.svc.KnowledgeList(ctx, f.dana.ID, p); listErr != nil || len(one.Items) != 1 || one.Items[0].State != "active" {
		t.Errorf("one of Dana's preferences = %+v, %v; want one active", one.Items, listErr)
	}
	p.State, p.Limit = "proposed", 0
	if _, err = f.svc.KnowledgeList(ctx, f.dana.ID, p); err == nil {
		t.Error("listing proposed preferences succeeded; want refused, as a preference is active or stopped")
	}
}

// Withdrawing an active rule needs the role that makes it active, which an
// approver loses with the workspace; an author may still reject their own
// proposal.
func TestKnowledgeWithdrawNeedsTheRoleNow(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	scoped, err := New(Config{Store: f.db, Bus: f.bus, Log: f.log})
	if err != nil {
		t.Fatal(err)
	}
	ada, bo := f.member("Ada", domain.RoleAdmin), f.member("Bo", domain.RoleAdmin)
	if _, err = f.db.SetWorkspaceOwner(ctx, f.ws.ID, ada.ID, ""); err != nil {
		t.Fatal(err)
	}
	if err = f.db.GrantWorkspace(ctx, f.ws.ID, f.dana.ID, ""); err != nil {
		t.Fatal(err)
	}
	ws := string(f.ws.ID)
	rule, err := scoped.KnowledgeWrite(ctx, ada.ID, protocol.KnowledgeWriteParams{WorkspaceID: ws, Type: "rule", Text: "Run make lint before every push"})
	if err != nil || rule.Item.State != "active" {
		t.Fatalf("the owner's rule = %+v, %v; want active", rule.Item, err)
	}
	if _, err = f.db.SetWorkspaceOwner(ctx, f.ws.ID, bo.ID, ""); err != nil {
		t.Fatal(err)
	}
	_, err = scoped.KnowledgeInvalidate(ctx, ada.ID, protocol.KnowledgeInvalidateParams{WorkspaceID: ws, ID: rule.Item.ID, Reason: "mine"})
	wantDenied(t, "the former owner's withdrawal", err, "a workspace admin withdraws it (knowledge.invalidate "+rule.Item.ID+", docs/knowledge.md)")
	if _, err = scoped.KnowledgeInvalidate(ctx, bo.ID, protocol.KnowledgeInvalidateParams{WorkspaceID: ws, ID: rule.Item.ID, Reason: "stale"}); err != nil {
		t.Fatal(err)
	}
	_, err = scoped.KnowledgeRestore(ctx, ada.ID, protocol.KnowledgeRestoreParams{WorkspaceID: ws, ID: rule.Item.ID})
	wantDenied(t, "the former owner's restore", err, "a workspace admin restores it (knowledge.restore "+rule.Item.ID+", docs/knowledge.md)")

	proposed, err := scoped.KnowledgeWrite(ctx, f.dana.ID, protocol.KnowledgeWriteParams{WorkspaceID: ws, Type: "rule", Text: "Squash before merge"})
	if err != nil || proposed.Item.State != "proposed" {
		t.Fatalf("a collaborator's rule = %+v, %v; want proposed", proposed.Item, err)
	}
	rejected, err := scoped.KnowledgeInvalidate(ctx, f.dana.ID, protocol.KnowledgeInvalidateParams{WorkspaceID: ws, ID: proposed.Item.ID, Reason: "changed my mind"})
	if err != nil || rejected.Item.State != "invalidated" {
		t.Errorf("the author's rejection of their proposal = %+v, %v; want invalidated", rejected, err)
	}
}

// A rule for a session that mounts a second workspace needs a writer who
// reaches both, and reaches only readers who do.
func TestKnowledgeRunRuleNeedsTheSessionsReach(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	scoped, err := New(Config{Store: f.db, Bus: f.bus, Log: f.log})
	if err != nil {
		t.Fatal(err)
	}
	lib := &domain.Workspace{Name: "lib", BaseBranch: domain.DefaultBaseBranch}
	if err = f.db.CreateWorkspace(ctx, lib); err != nil {
		t.Fatal(err)
	}
	ada, ola := f.member("Ada", domain.RoleAdmin), f.member("Ola", domain.RoleCollaborator)
	for _, g := range []struct {
		ws domain.WorkspaceID
		m  *domain.Member
	}{{f.ws.ID, ada}, {f.ws.ID, ola}, {lib.ID, ola}} {
		if err = f.db.GrantWorkspace(ctx, g.ws, g.m.ID, ""); err != nil {
			t.Fatal(err)
		}
	}
	both := f.run(ola, "claude", "Two repositories")
	if err = f.db.SetRunRepos(ctx, both.ID, []domain.RunRepo{{WorkspaceID: lib.ID, Name: "lib", Path: "/repos/lib", BaseBranch: "main", BaseCommit: "abc"}}); err != nil {
		t.Fatal(err)
	}
	rule := protocol.KnowledgeWriteParams{WorkspaceID: string(f.ws.ID), Type: "rule", Scope: "run", ScopeRef: string(both.ID), Text: "Leave lib alone"}
	if _, err = scoped.KnowledgeWrite(ctx, ada.ID, rule); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Errorf("Ada, without lib, writing a rule for a session that mounts it = %v; want not found", err)
	}
	written, err := scoped.KnowledgeWrite(ctx, ola.ID, rule)
	if err != nil || written.Item.State != "active" {
		t.Fatalf("Ola's rule for her own session = %+v, %v; want active", written.Item, err)
	}
	if _, err = scoped.KnowledgeShow(ctx, ada.ID, protocol.KnowledgeShowParams{WorkspaceID: string(f.ws.ID), ID: written.Item.ID}); err == nil {
		t.Error("Ada, without lib, read the rule for a session that mounts it; want not found")
	}
}
