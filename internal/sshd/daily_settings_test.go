package sshd

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

type fakePrefs struct {
	WatchService
	prefs protocol.NotifyPrefs
}

func (f *fakePrefs) Prefs(context.Context, domain.MemberID) (protocol.NotifyPrefs, error) {
	return f.prefs, nil
}

func setGrant(t *testing.T, e *testEnv, caps ...string) {
	t.Helper()
	if _, perr := e.srv.Local(e.member.ID).Call(t.Context(), protocol.MethodGrantSet, repoParams(t, protocol.GrantSetParams{WorkspaceID: string(e.ws.ID), Capabilities: caps, BaseVersion: grantVersion(t, e)})); perr != nil {
		t.Fatal(perr)
	}
}

func grantVersion(t *testing.T, e *testEnv) int {
	t.Helper()
	g, err := e.db.GetGrant(t.Context(), e.member.ID, e.ws.ID)
	if err != nil || g == nil {
		return 0
	}
	return g.Version
}

func connectorCtxCall(t *testing.T, e *testEnv, method string, params any) *protocol.Error {
	t.Helper()
	connector := e.srv.ConnectorLocal(ConnectorGrant{Member: e.member.ID}, "con-1", "ChatGPT", []string{ConnectorScopeRead, ConnectorScopeWrite})
	_, perr := connector.Call(t.Context(), method, repoParams(t, params))
	return perr
}

const memberOnlyText = "only you can change what the Assistant may do without asking"

// TestNarrowingPassesOnlyWithSwitch: grant.revoke and
// assistant.rules.revoke from the Assistant are refused as by hand with
// assistant-actions off, run from an approved card with it on, and are
// refused from a connector either way.
func TestNarrowingPassesOnlyWithSwitch(t *testing.T) {
	t.Parallel()
	for _, actions := range []bool{false, true} {
		e := workspaceCardEnv(t)
		e.srv.cfg.AssistantActions = actions
		e.srv.cfg.Services.Assistant = rulesOnly{calls: make(chan string, 8)}
		setGrant(t, e, "observe")
		rule, err := e.db.AddAssistantRule(t.Context(), e.member.ID, store.AssistantRuleKey{Method: protocol.MethodRunKill, WorkspaceID: string(e.ws.ID)}, "Stop sessions in proj", "run.kill in proj")
		if err != nil {
			t.Fatal(err)
		}
		for method, params := range map[string]any{
			protocol.MethodGrantRevoke:         protocol.GrantWorkspaceParams{WorkspaceID: string(e.ws.ID)},
			protocol.MethodAssistantRuleRevoke: protocol.AssistantRuleRevokeParams{ID: rule.ID},
		} {
			if perr := connectorCtxCall(t, e, method, params); perr == nil || perr.Code != protocol.CodeDenied {
				t.Errorf("%s from a connector with assistant-actions %v = %+v, want refused", method, actions, perr)
			}
			var card protocol.DailyCard
			if actions {
				card = mustAdminCard(t, e, e.member.ID, method, params)
			}
			perr := runAdminCard(t, e, e.member.ID, method, params, card)
			if !actions && (perr == nil || !strings.Contains(perr.Message, memberOnlyText)) {
				t.Errorf("%s from the Assistant with assistant-actions off = %+v, want refused", method, perr)
			}
			if actions && perr != nil {
				t.Errorf("%s from the Assistant on its card = %+v", method, perr)
			}
		}
		if perr := connectorCtxCall(t, e, protocol.MethodAssistantRules, struct{}{}); perr == nil || perr.Code != protocol.CodeDenied {
			t.Errorf("assistant.rules from a connector with assistant-actions %v = %+v, want refused", actions, perr)
		}
		_, perr := e.srv.AssistantLocal(e.member.ID).Call(t.Context(), protocol.MethodAssistantRules, nil)
		if !actions && (perr == nil || !strings.Contains(perr.Message, memberOnlyText)) {
			t.Errorf("assistant.rules from the Assistant with assistant-actions off = %+v, want refused", perr)
		}
		if actions && perr != nil {
			t.Errorf("assistant.rules from the Assistant with assistant-actions on = %+v", perr)
		}
	}
}

// With assistant-actions on, the handlers of grant.set, ceiling.set,
// delegate.resume and an always approval refuse the Assistant, even under
// a running card.
func TestGrantSetStaysRefusedFromAssistant(t *testing.T) {
	t.Parallel()
	e := workspaceCardEnv(t)
	perr := runAdminCard(t, e, e.member.ID, protocol.MethodGrantSet, protocol.GrantSetParams{WorkspaceID: string(e.ws.ID), Capabilities: []string{"observe"}}, anyCard)
	refusedWith(t, "grant.set", perr, memberOnlyText)
}

func TestCeilingSetStaysRefusedFromAssistant(t *testing.T) {
	t.Parallel()
	e := workspaceCardEnv(t)
	perr := runAdminCard(t, e, e.member.ID, protocol.MethodCeilingSet, protocol.CeilingSetParams{WorkspaceID: string(e.ws.ID), Capabilities: []string{"observe"}}, anyCard)
	refusedWith(t, "ceiling.set", perr, memberOnlyText)
}

func TestDelegateResumeStaysRefusedFromAssistant(t *testing.T) {
	t.Parallel()
	e := workspaceCardEnv(t)
	refusedWith(t, "delegate.resume", runAdminCard(t, e, e.member.ID, protocol.MethodDelegateResume, struct{}{}, anyCard), memberOnlyText)
}

func TestAssistantConfirmStaysRefusedFromAssistant(t *testing.T) {
	t.Parallel()
	e := workspaceCardEnv(t)
	e.srv.cfg.Services.Assistant = rulesOnly{calls: make(chan string, 8)}
	perr := runAdminCard(t, e, e.member.ID, protocol.MethodAssistantConfirm, protocol.AssistantConfirmParams{ConfirmationID: "c1", Approve: true, Always: true}, anyCard)
	refusedWith(t, "assistant.confirm with always", perr, memberOnlyText)
}

func TestProfileOfAnotherMemberRefusedFromAssistant(t *testing.T) {
	t.Parallel()
	e := workspaceCardEnv(t)
	asSuperAdmin(t, e)
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	for method, params := range map[string]any{
		protocol.MethodMemberRename: protocol.MemberRenameParams{MemberID: string(bob.ID), DisplayName: "Robert"},
		protocol.MethodMemberColor:  protocol.MemberColorParams{MemberID: string(bob.ID), Color: "#3cb44b"},
		protocol.MethodMemberGit:    protocol.MemberGitParams{MemberID: string(bob.ID), Name: "Robert"},
	} {
		_, perr := adminCardFor(t, e, e.member.ID, method, params)
		refusedWith(t, method+" card", perr, profileOthers)
		refusedWith(t, method+" from the Assistant", runAdminCard(t, e, e.member.ID, method, params, anyCard), profileOthers)
		if _, perr = e.srv.Local(e.member.ID).Call(t.Context(), method, repoParams(t, params)); perr != nil {
			t.Errorf("a super admin's own %s = %+v", method, perr)
		}
	}
	if m, _ := e.db.GetMember(t.Context(), e.member.ID); m.DisplayName != "Ada" {
		t.Fatalf("own name = %q", m.DisplayName)
	}
}

func TestConnectorRevokeOnlyOwnFromAssistant(t *testing.T) {
	t.Parallel()
	e := workspaceCardEnv(t)
	asSuperAdmin(t, e)
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	now := time.Now()
	conn := &store.Connector{Member: bob.ID, ClientID: "client", ClientName: "Claude", RedirectHost: "claude.ai", Resource: "https://cloudfield.test/mcp",
		Scopes: []string{ConnectorScopeRead}, CreatedAt: now}
	if err := e.store.(store.ConnectorStore).CreateConnector(t.Context(), conn, store.ConnectorTokens{Access: "a", AccessExpiresAt: now.Add(time.Hour),
		Refresh: "r", RefreshExpiresAt: now.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	params := protocol.ConnectorRevokeParams{ConnectorID: conn.ID}
	_, perr := adminCardFor(t, e, e.member.ID, protocol.MethodConnectorRevoke, params)
	refusedWith(t, "card", perr, connectorOthers)
	refusedWith(t, "the Assistant's revoke", runAdminCard(t, e, e.member.ID, protocol.MethodConnectorRevoke, params, anyCard), connectorOthers)
	if _, err := e.store.(store.ConnectorStore).GetConnector(t.Context(), conn.ID); err != nil {
		t.Fatalf("Bob's connector: %v", err)
	}
}

func TestGrantRevokeCardPinsVersion(t *testing.T) {
	t.Parallel()
	e := workspaceCardEnv(t)
	setGrant(t, e, "observe")
	params := protocol.GrantWorkspaceParams{WorkspaceID: string(e.ws.ID)}
	card := mustAdminCard(t, e, e.member.ID, protocol.MethodGrantRevoke, params)
	if card.Title != "Revoke my grant in proj" || cardLine(card, "Now") != "observe" || cardFact(card, "grant_version") != "version 1" {
		t.Fatalf("card = %+v", card)
	}
	setGrant(t, e, "observe", "answer.questions")
	perr := runAdminCard(t, e, e.member.ID, protocol.MethodGrantRevoke, params, card)
	if perr == nil || perr.Code != protocol.CodeConflict || !strings.Contains(perr.Message, "Your grant changed after the card was made. It was version 1; it is now version 2.") {
		t.Fatalf("revoke after the grant changed = %+v, want refused", perr)
	}
	if g, _ := e.db.GetGrant(t.Context(), e.member.ID, e.ws.ID); g == nil || g.Revoked {
		t.Fatalf("grant = %+v, want kept", g)
	}
}

// TestDailyGrantRevocationRecordsApprovingCardInSecurityAudit: a grant
// revoked from a card names that card in the grant's history and on its
// security audit entry.
func TestDailyGrantRevocationRecordsApprovingCardInSecurityAudit(t *testing.T) {
	t.Parallel()
	e := workspaceCardEnv(t)
	setGrant(t, e, "observe")
	params := protocol.GrantWorkspaceParams{WorkspaceID: string(e.ws.ID)}
	card := mustAdminCard(t, e, e.member.ID, protocol.MethodGrantRevoke, params)
	if perr := runAdminCard(t, e, e.member.ID, protocol.MethodGrantRevoke, params, card); perr != nil {
		t.Fatal(perr)
	}
	g, err := e.db.GetGrant(t.Context(), e.member.ID, e.ws.ID)
	if err != nil || !g.Revoked || !strings.HasPrefix(g.FromCard, "card-") {
		t.Fatalf("grant = %+v, %v; want revoked from the card", g, err)
	}
	entries, err := e.db.ListAudit(t.Context(), store.AuditQuery{Method: store.AuditGrantRevoke, Security: true, Limit: 1})
	if err != nil || len(entries) != 1 || entries[0].CardID != g.FromCard || entries[0].Approval != store.ApprovalCard {
		t.Fatalf("security audit = %+v, %v; want card %s", entries, err, g.FromCard)
	}
}

func TestRuleRevokeCardShowsWholeRule(t *testing.T) {
	t.Parallel()
	e := workspaceCardEnv(t)
	wording := "Stop any session in proj that has run for more than two hours without a commit"
	rule, err := e.db.AddAssistantRule(t.Context(), e.member.ID, store.AssistantRuleKey{Method: protocol.MethodRunKill, WorkspaceID: string(e.ws.ID)}, wording, "run.kill in proj")
	if err != nil {
		t.Fatal(err)
	}
	card := mustAdminCard(t, e, e.member.ID, protocol.MethodAssistantRuleRevoke, protocol.AssistantRuleRevokeParams{ID: rule.ID})
	if cardLine(card, "Rule") != wording || cardLine(card, "Covers") != "run.kill in proj" || cardLine(card, "Method") != protocol.MethodRunKill {
		t.Fatalf("card = %+v", card)
	}
	if _, perr := adminCardFor(t, e, e.member.ID, protocol.MethodAssistantRuleRevoke, protocol.AssistantRuleRevokeParams{ID: "rule-gone"}); perr == nil || perr.Message != "That rule no longer exists." {
		t.Fatalf("card for a rule gone = %+v", perr)
	}
}

func TestInvitationRevokeCardNamesInvitee(t *testing.T) {
	t.Parallel()
	e := workspaceCardEnv(t)
	inv := &domain.Invitation{Provider: "github", Login: "newcomer", Role: domain.RoleCollaborator, CreatedBy: e.member.ID, ExpiresAt: time.Now().Add(time.Hour)}
	if err := e.store.(store.IdentityStore).CreateInvitation(t.Context(), inv); err != nil {
		t.Fatal(err)
	}
	card := mustAdminCard(t, e, e.member.ID, protocol.MethodMemberInvitationRevoke, protocol.MemberInvitationRevokeParams{InvitationID: string(inv.ID)})
	if card.Title != "Revoke the invitation for newcomer" || cardLine(card, "Invited") != "newcomer as collaborator" || cardLine(card, "Made by") != "you" {
		t.Fatalf("card = %+v", card)
	}
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	if _, perr := adminCardFor(t, e, bob.ID, protocol.MethodMemberInvitationRevoke, protocol.MemberInvitationRevokeParams{InvitationID: string(inv.ID)}); perr == nil {
		t.Fatal("Bob's card for another member's invitation was made")
	}
}

// TestAccountRevokeStaysWithThePerson: stopping an account share moves the
// teammate's sessions to another login, so only the member does it.
func TestAccountRevokeStaysWithThePerson(t *testing.T) {
	t.Parallel()
	e := workspaceCardEnv(t)
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	params := protocol.AccountMemberParams{MemberID: string(bob.ID)}
	if _, perr := e.srv.Local(e.member.ID).Call(t.Context(), protocol.MethodAccountShare, repoParams(t, params)); perr != nil {
		t.Fatal(perr)
	}
	if _, perr := adminCardFor(t, e, e.member.ID, protocol.MethodAccountRevoke, params); perr == nil {
		t.Error("account.revoke card made")
	}
	refusedWith(t, "account.revoke", runAdminCard(t, e, e.member.ID, protocol.MethodAccountRevoke, params, anyCard),
		"account.revoke: only you stop sharing your account, with cloudfield account revoke; the Assistant does not")
	if _, perr := e.srv.Local(e.member.ID).Call(t.Context(), protocol.MethodAccountRevoke, repoParams(t, params)); perr != nil {
		t.Fatalf("account.revoke by hand: %v", perr)
	}
}

func addLogins(t *testing.T, e *testEnv, names ...string) {
	t.Helper()
	for _, name := range names {
		if _, err := e.db.AddAgentLogin(t.Context(), domain.AgentLogin{MemberID: e.member.ID, Agent: "claude", ID: domain.LoginID("l-" + name), Name: name, Shared: true, CreatedAt: time.Now()}, ""); err != nil {
			t.Fatal(err)
		}
	}
}

// TestAssistantNeverChangesWhichLoginPays: the order, automatic use and
// removal of a login decide which login a session uses and bills, so only
// the member changes them, even with a card.
func TestAssistantNeverChangesWhichLoginPays(t *testing.T) {
	t.Parallel()
	e := workspaceCardEnv(t)
	addLogins(t, e, "work", "home")
	calls := map[string]any{
		protocol.MethodAgentLoginOrder:        protocol.AgentLoginOrderParams{Agent: "claude", LoginIDs: []string{"l-home", "l-work", "default"}},
		protocol.MethodAgentLoginAutomatic:    protocol.AgentLoginAutomaticParams{Agent: "claude", LoginID: "l-work", Automatic: new(false)},
		protocol.MethodAgentLoginRemove:       protocol.AgentLoginParams{Agent: "claude", LoginID: "l-work"},
		protocol.MethodAgentLoginUsageCredits: protocol.AgentLoginUsageCreditsParams{Agent: "claude", LoginID: "l-work", UsageCredits: new(true)},
		protocol.MethodAgentLoginUsageLimit:   protocol.AgentLoginUsageLimitParams{Agent: "claude", LoginID: "l-work", UsageLimit: new(60)},
	}
	for _, method := range []string{protocol.MethodAgentLoginOrder, protocol.MethodAgentLoginAutomatic, protocol.MethodAgentLoginRemove, protocol.MethodAgentLoginUsageCredits, protocol.MethodAgentLoginUsageLimit} {
		if _, perr := adminCardFor(t, e, e.member.ID, method, calls[method]); perr == nil {
			t.Errorf("%s card made", method)
		}
		refusedWith(t, method, runAdminCard(t, e, e.member.ID, method, calls[method], anyCard),
			method+": only you change which login your sessions use and bill, on the Agents page; the Assistant does not")
	}
	for _, method := range []string{protocol.MethodAgentLoginOrder, protocol.MethodAgentLoginAutomatic} {
		if _, perr := e.srv.Local(e.member.ID).Call(t.Context(), method, repoParams(t, calls[method])); perr != nil {
			t.Fatalf("%s by hand: %v", method, perr)
		}
	}
}

func TestNotifyPrefsCardSaysWhatStillPushes(t *testing.T) {
	t.Parallel()
	e := workspaceCardEnv(t)
	e.srv.cfg.Services.Watches = &fakePrefs{prefs: protocol.NotifyPrefs{Push: new(true), Level: protocol.NotifyAll}}
	off := mustAdminCard(t, e, e.member.ID, protocol.MethodNotifyPrefsSet, protocol.NotifyPrefs{Push: new(false)})
	if cardLine(off, "Push") != "on → off" || off.Warning != "Cards waiting for you still push." {
		t.Fatalf("push off card = %+v", off)
	}
	level := mustAdminCard(t, e, e.member.ID, protocol.MethodNotifyPrefsSet, protocol.NotifyPrefs{Level: protocol.NotifyBlockers})
	if level.Warning != "" || cardLine(level, "Push") != "" {
		t.Fatalf("level card = %+v", level)
	}
}
