package sshd

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/store/storetest"
)

func TestPresentRuleParkedRequestSavedByAdd(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	who := &fakeWhoIs{}
	var mu sync.Mutex
	var screens []protocol.Screen
	e := newTestEnv(t, func(c *Config) {
		db := c.Store.(storetest.Unscoped).DB
		db.SetAssistantMemory(true)
		c.WhoIs, c.Services.MemberRules = who, db
		c.RecordScreens = func(_ context.Context, _ domain.MemberID, s []protocol.Screen) error {
			mu.Lock()
			defer mu.Unlock()
			screens = append(screens, s...)
			return nil
		}
	})
	a := addTailnetMember(t, e, "member-a@example.com", domain.RoleCollaborator)
	b := addTailnetMember(t, e, "member-b@example.com", domain.RoleCollaborator)
	req := store.PresentRequest{MemberID: a.ID, WorkspaceID: string(e.ws.ID), Kind: "rule", Key: "k1", PayloadHash: "hash-k1",
		Subject: `{"workspace":"` + string(e.ws.ID) + `"}`, Reason: "You asked to be asked first.",
		Body:  `{"words":"ask me before you merge anything into main","predicate":{"capability":"merge.when"},"scope":{}}`,
		State: protocol.PresentParked, Origin: "conversation", ContextLevel: "outside", CreatedAt: time.Now()}
	if err := e.db.AddPresentRequest(ctx, &req); err != nil {
		t.Fatal(err)
	}
	add := func(m *domain.Member, login, hash string) (json.RawMessage, *protocol.Error) {
		t.Helper()
		who.set(WhoIsIdentity{Login: login, NodeID: "node-" + login}, nil)
		_, node, err := e.srv.TailnetNode(ctx, "100.64.0.7:41000")
		if err != nil {
			t.Fatal(err)
		}
		params, _ := json.Marshal(protocol.RulesAddParams{RequestID: req.ID, PayloadHash: hash})
		return e.srv.TailnetLocal(m.ID, node).Call(ctx, protocol.MethodMemberRulesAdd, params)
	}
	notFound := protocol.MethodMemberRulesAdd + ": request " + req.ID + " not found"
	if _, perr := add(b, "member-b@example.com", req.PayloadHash); perr == nil || perr.Code != protocol.CodeNotFound || perr.Message != notFound {
		t.Fatalf("another member's request = %v; want %q", perr, notFound)
	}
	if _, perr := add(a, "member-a@example.com", "another-hash"); perr == nil || perr.Code != protocol.CodeNotFound || perr.Message != notFound {
		t.Fatalf("a request read under another hash = %v; want not found", perr)
	}
	raw, perr := add(a, "member-a@example.com", req.PayloadHash)
	if perr != nil {
		t.Fatal(perr)
	}
	var res protocol.MemberRuleResult
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatal(err)
	}
	if res.Rule.Enforcement != protocol.MemberRuleEnforced || res.Rule.Words != "ask me before you merge anything into main" {
		t.Fatalf("saved = %+v", res.Rule)
	}
	r, err := e.db.GetMemberRule(ctx, a.ID, res.Rule.ID)
	if err != nil || r.Source != "message" || r.SourceRef != req.ID {
		t.Fatalf("stored = %+v, %v", r, err)
	}
	if _, perr = add(a, "member-a@example.com", req.PayloadHash); perr == nil || perr.Code != protocol.CodeNotFound || perr.Message != notFound {
		t.Fatalf("a request saved twice = %v; want not found", perr)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(screens) != 1 || screens[0].RequestID != req.ID || screens[0].State != protocol.PresentShown || screens[0].RuleID != r.ID {
		t.Fatalf("screens = %+v; want the chip replaced by the saved rule", screens)
	}
}

// Save rule refuses a predicate.repo the member does not reach, and the
// Rules page names only workspaces the member reaches, marking the rest.
func TestRulesKeepToWorkspacesTheMemberReaches(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	var db *store.DB
	e := newScopedTestEnv(t, rulesStoreConfig(t, &db))
	_, a := addMember(t, e, "Member A", domain.RoleCollaborator, false)
	asA := memoryCaller(t, e, a.ID, "dev-a")
	billing := &domain.Workspace{Name: "billing", BaseBranch: domain.DefaultBaseBranch}
	if err := db.CreateWorkspace(ctx, billing); err != nil {
		t.Fatal(err)
	}
	req := store.PresentRequest{MemberID: a.ID, WorkspaceID: string(e.ws.ID), Kind: "rule", Key: "k1", PayloadHash: "hash-k1", Subject: "{}",
		Body:  `{"words":"ask me before you merge into billing","predicate":{"capability":"merge.when","repo":"` + string(billing.ID) + `"},"scope":{}}`,
		State: protocol.PresentParked, Origin: "conversation", ContextLevel: "outside", CreatedAt: time.Now()}
	if err := db.AddPresentRequest(ctx, &req); err != nil {
		t.Fatal(err)
	}
	perr := asA(protocol.MethodMemberRulesAdd, protocol.RulesAddParams{RequestID: req.ID, PayloadHash: req.PayloadHash}, nil)
	if perr == nil || perr.Code != protocol.CodeInvalidParams {
		t.Fatalf("Save rule with a repo not reached = %v; want invalid params", perr)
	}

	now := time.Now().UTC()
	if _, err := db.AddMemberRule(ctx, store.RuleWrite{Member: a.ID, Words: "ask me before billing deploys", Source: "message",
		SaidAt: now, Workspace: billing.ID, Actor: store.RuleActor{Via: "dashboard"}}); err != nil {
		t.Fatal(err)
	}
	var list protocol.RulesListResult
	if perr = asA(protocol.MethodMemberRulesList, protocol.RulesListParams{}, &list); perr != nil || len(list.Rules) != 1 {
		t.Fatalf("list = %+v, %v", list, perr)
	}
	if r := list.Rules[0]; r.WorkspaceName != "" || !r.Unreached {
		t.Fatalf("rule in a workspace not reached shows name %q unreached %v; want no name, unreached", r.WorkspaceName, r.Unreached)
	}
}
