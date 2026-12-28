package sshd

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/preference"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// With -assistant-memory off after rules were saved, and no Assistant on
// the server at all, the Rules page lists and reads the member's rules,
// turns one Off, forgets a rule's words and lifts the restriction kept;
// what would add, relax or bring back a rule answers the off text, and a
// member who saved no rule is answered the off text for every method.
func TestRulesMethodsWorkWithAssistantOff(t *testing.T) {
	t.Parallel()
	var db *store.DB
	e := newTestEnv(t, func(c *Config) {
		var ok bool
		if db, ok = testDBOK(c.Store); !ok {
			t.Fatalf("store is %T, want *store.DB", c.Store)
		}
		c.Services.Assistant = nil
		c.Services.MemberRules = db
		c.Services.Preferences = preference.New(db, filepath.Join(t.TempDir(), "preference-tombstones"))
	})
	_, a := addMember(t, e, "Member A", domain.RoleCollaborator, false)
	_, b := addMember(t, e, "Member B", domain.RoleCollaborator, false)
	now := time.Now().UTC()
	enforced, err := db.AddMemberRule(t.Context(), store.RuleWrite{Member: a.ID, Words: "ask me before you message any session", Source: "message",
		SaidAt: now, Predicate: json.RawMessage(`{"capability":"act.message"}`), Actor: store.RuleActor{Via: "dashboard"}})
	if err != nil {
		t.Fatal(err)
	}
	judged, err := db.AddMemberRule(t.Context(), store.RuleWrite{Member: a.ID, Words: "keep every summary under five lines", Source: "settings",
		SaidAt: now, Actor: store.RuleActor{Via: "dashboard"}})
	if err != nil {
		t.Fatal(err)
	}
	asA := memoryCaller(t, e, a.ID, "dev-a")

	var list protocol.RulesListResult
	if perr := asA(protocol.MethodMemberRulesList, protocol.RulesListParams{}, &list); perr != nil || len(list.Rules) != 2 {
		t.Fatalf("list = %+v, %v", list.Rules, perr)
	}
	var read protocol.RulesReadResult
	if perr := asA(protocol.MethodMemberRulesRead, protocol.MemberRuleIDParams{ID: judged.ID}, &read); perr != nil || read.Rule.Words != judged.Words {
		t.Fatalf("read = %+v, %v", read.Rule, perr)
	}
	var res protocol.MemberRuleResult
	if perr := asA(protocol.MethodMemberRulesSetState, protocol.RulesSetStateParams{ID: judged.ID, ExpectedChangedAt: judged.ChangedAt, State: "off"}, &res); perr != nil ||
		res.Rule.State != "off" {
		t.Fatalf("Off = %+v, %v", res.Rule, perr)
	}
	var listed protocol.MemberRule
	for _, r := range list.Rules {
		if r.ID == enforced.ID {
			listed = r
		}
	}
	if listed.EntryID != enforced.EntryID || listed.EntryVersion == 0 || !strings.HasPrefix(listed.EntryPath, "rules/") {
		t.Fatalf("listed rule names entry %q version %d; want %q and its version", listed.EntryID, listed.EntryVersion, enforced.EntryID)
	}
	if perr := asA(protocol.MethodAssistantMemoryForget, protocol.AssistantMemoryForgetParams{ID: listed.EntryID, ExpectedVersion: listed.EntryVersion}, nil); perr != nil {
		t.Fatalf("Forget preview of a rule's words = %v", perr)
	}
	if perr := asA(protocol.MethodAssistantMemoryForget, protocol.AssistantMemoryForgetParams{ID: listed.EntryID, ExpectedVersion: listed.EntryVersion, Confirm: true}, nil); perr != nil {
		t.Fatalf("Forget of a rule's words = %v", perr)
	}
	held, err := db.GetMemberRule(t.Context(), a.ID, enforced.ID)
	if err != nil || !held.Held || held.Words != "" || held.State != "active" {
		t.Fatalf("after Forget = %+v, %v; want the restriction kept without words", held, err)
	}
	if perr := asA(protocol.MethodMemberRulesLiftHold, protocol.MemberRuleIDParams{ID: enforced.ID}, &res); perr != nil || res.Rule.State != "retired" {
		t.Fatalf("Lift = %+v, %v", res.Rule, perr)
	}

	off := "the Assistant's memory is not switched on on this server"
	for method, params := range map[string]any{
		protocol.MethodMemberRulesAdd:      protocol.RulesAddParams{Words: "ask me before closing a session"},
		protocol.MethodMemberRulesEdit:     protocol.RulesEditParams{ID: judged.ID, ExpectedChangedAt: res.Rule.ChangedAt},
		protocol.MethodMemberRulesSetState: protocol.RulesSetStateParams{ID: judged.ID, ExpectedChangedAt: res.Rule.ChangedAt, State: "active"},
		protocol.MethodMemberRulesUndo:     protocol.MemberRuleIDParams{ID: judged.ID},
		protocol.MethodMemberRulesRemove:   protocol.MemberRuleIDParams{ID: judged.ID},
	} {
		if perr := asA(method, params, nil); perr == nil || perr.Message != method+": "+off {
			t.Errorf("%s while off = %v; want the off text", method, perr)
		}
	}
	asB := memoryCaller(t, e, b.ID, "dev-b")
	for method, params := range ruleMethodParams {
		if perr := asB(method, json.RawMessage(params), nil); perr == nil || !strings.HasSuffix(perr.Message, off) {
			t.Errorf("%s for a member with no rule = %v; want the off text", method, perr)
		}
	}
}
