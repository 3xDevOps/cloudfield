package sshd

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func newRealRulesEnv(t *testing.T) (*testEnv, *store.DB) {
	t.Helper()
	var db *store.DB
	e := newTestEnv(t, func(c *Config) {
		var ok bool
		if db, ok = testDBOK(c.Store); !ok {
			t.Fatalf("store is %T, want *store.DB", c.Store)
		}
		c.AssistantMemory = true
		db.SetAssistantMemory(true)
		c.Services.MemberRules = db
	})
	return e, db
}

// A narrowing on launches in shop lists the approval rule that passes
// launches in shop, and no approval rule of another action or workspace;
// each rule lists the cards that wait on the member because of it, with
// their session and since when.
func TestRulesListOverrides(t *testing.T) {
	t.Parallel()
	e, db := newRealRulesEnv(t)
	ctx := t.Context()
	_, a := addMember(t, e, "Member A", domain.RoleAdmin, false)
	shop := &domain.Workspace{Name: "shop", BaseBranch: "main", OwnerID: a.ID}
	other := &domain.Workspace{Name: "other", BaseBranch: "main", OwnerID: a.ID}
	for _, ws := range []*domain.Workspace{shop, other} {
		if err := db.CreateWorkspace(ctx, ws); err != nil {
			t.Fatal(err)
		}
	}
	approve := func(method string, ws domain.WorkspaceID) string {
		t.Helper()
		r, err := db.AddAssistantRule(ctx, a.ID, store.AssistantRuleKey{Method: method, WorkspaceID: string(ws)}, "launches in "+string(ws), "s")
		if err != nil {
			t.Fatal(err)
		}
		return r.ID
	}
	launches := approve(protocol.MethodRunLaunch, shop.ID)
	approve(protocol.MethodRunInject, shop.ID)
	approve(protocol.MethodRunLaunch, other.ID)
	rule, err := db.AddMemberRule(ctx, store.RuleWrite{Member: a.ID, Words: "ask me before you launch anything in shop", Source: "message",
		SaidAt: time.Now(), Workspace: shop.ID, Predicate: json.RawMessage(`{"capability":"act.launch"}`), Actor: store.RuleActor{Via: "dashboard"}})
	if err != nil {
		t.Fatal(err)
	}
	run := &domain.Run{WorkspaceID: shop.ID, MemberID: a.ID, Task: "t", Harness: "codex", Mode: domain.LaunchHeadless, Status: domain.RunRunning}
	if err = db.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	since := time.Now().Add(-time.Hour).UTC().Truncate(time.Millisecond)
	card, err := json.Marshal(protocol.AssistantConfirmation{ID: "card-1", Method: protocol.MethodRunRelaunch,
		Params: json.RawMessage(`{"run_id":"` + string(run.ID) + `"}`), AskedBy: &protocol.AssistantAskedBy{RuleID: rule.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if err = db.AddAssistantCard(ctx, &store.AssistantCard{ID: "card-1", MemberID: a.ID, Method: protocol.MethodRunRelaunch,
		Params: `{"run_id":"` + string(run.ID) + `"}`, Card: string(card), State: protocol.AssistantCardPending, CreatedAt: since,
		ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}

	var list protocol.RulesListResult
	if perr := memoryCaller(t, e, a.ID, "dev-a")(protocol.MethodMemberRulesList, protocol.RulesListParams{}, &list); perr != nil {
		t.Fatal(perr)
	}
	if len(list.Rules) != 1 {
		t.Fatalf("rules = %+v", list.Rules)
	}
	got := list.Rules[0]
	if !slices.Equal(got.Overrides, []string{launches}) {
		t.Fatalf("overrides = %v; want only the approval rule for launches in shop, %s", got.Overrides, launches)
	}
	want := protocol.MemberRuleWaiting{Count: 1, OldestAt: since, Items: []protocol.MemberRuleWaitingItem{
		{Kind: "card", ID: "card-1", RunID: string(run.ID), WorkspaceID: string(shop.ID), Since: since}}}
	if got.Waiting == nil || got.Waiting.Count != want.Count || !got.Waiting.OldestAt.Equal(since) || len(got.Waiting.Items) != 1 ||
		got.Waiting.Items[0].ID != "card-1" || got.Waiting.Items[0].RunID != string(run.ID) ||
		got.Waiting.Items[0].WorkspaceID != string(shop.ID) || !got.Waiting.Items[0].Since.Equal(since) {
		t.Fatalf("waiting = %+v; want %+v", got.Waiting, want)
	}
}

// A rule lists as overridden only the approval rules of workspaces the
// member reaches.
func TestRulesListOverridesOnlyReachedWorkspaces(t *testing.T) {
	t.Parallel()
	var db *store.DB
	e := newScopedTestEnv(t, rulesStoreConfig(t, &db))
	ctx := t.Context()
	_, owner := addMember(t, e, "Member B", domain.RoleAdmin, false)
	_, a := addMember(t, e, "Member A", domain.RoleCollaborator, false)
	shop := &domain.Workspace{Name: "shop", BaseBranch: "main", OwnerID: owner.ID}
	billing := &domain.Workspace{Name: "billing", BaseBranch: "main", OwnerID: owner.ID}
	for _, ws := range []*domain.Workspace{shop, billing} {
		if err := db.CreateWorkspace(ctx, ws); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.GrantWorkspace(ctx, shop.ID, a.ID, owner.ID); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, ws := range []*domain.Workspace{shop, billing} {
		r, err := db.AddAssistantRule(ctx, a.ID, store.AssistantRuleKey{Method: protocol.MethodRunInject, WorkspaceID: string(ws.ID)}, "messages in "+ws.Name, "s")
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, r.ID)
	}
	if _, err := db.AddMemberRule(ctx, store.RuleWrite{Member: a.ID, Words: "ask me before you message any session", Source: "message",
		SaidAt: time.Now(), Predicate: json.RawMessage(`{"capability":"act.message"}`), Actor: store.RuleActor{Via: "dashboard"}}); err != nil {
		t.Fatal(err)
	}
	var list protocol.RulesListResult
	if perr := memoryCaller(t, e, a.ID, "dev-a")(protocol.MethodMemberRulesList, protocol.RulesListParams{}, &list); perr != nil {
		t.Fatal(perr)
	}
	if len(list.Rules) != 1 || !slices.Equal(list.Rules[0].Overrides, ids[:1]) {
		t.Fatalf("rules = %+v; want overrides %v, the approval in shop only", list.Rules, ids[:1])
	}
}
