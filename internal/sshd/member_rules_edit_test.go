package sshd

import (
	"context"
	"encoding/json"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/preference"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

func newRulesStoreEnv(t *testing.T) (*testEnv, *store.DB) {
	t.Helper()
	var db *store.DB
	return newTestEnv(t, rulesStoreConfig(t, &db)), db
}

// rulesStoreConfig serves the rules and memory methods from the test's
// store, which it sets *db to.
func rulesStoreConfig(t *testing.T, db **store.DB) func(*Config) {
	return func(c *Config) {
		var ok bool
		if *db, ok = testDBOK(c.Store); !ok {
			t.Fatalf("store is %T, want *store.DB", c.Store)
		}
		c.AssistantMemory = true
		(*db).SetAssistantMemory(true)
		c.Services.MemberRules = *db
		c.Services.Preferences = preference.New(*db, filepath.Join(t.TempDir(), "preference-tombstones"))
	}
}

// A typed rule that turns other rules off by merging them needs the person
// present; one that only adds does not.
func TestRulesAddWithMergesNeedsThePerson(t *testing.T) {
	t.Parallel()
	e, rules := newRulesEnv(t)
	_, a := addMember(t, e, "Member A", domain.RoleCollaborator, false)
	noDevice := memoryCaller(t, e, a.ID, "")
	merge := protocol.RulesAddParams{Words: "ask me before merging anything", Merges: []string{"rul-1"}}
	if perr := noDevice(protocol.MethodMemberRulesAdd, merge, nil); perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("add with merges and no device = %v; want denied", perr)
	}
	for _, c := range rules.took() {
		if c == "add" {
			t.Fatal("a refused merge saved a rule")
		}
	}
	if perr := noDevice(protocol.MethodMemberRulesAdd, protocol.RulesAddParams{Words: "ask me before merging anything"}, nil); perr != nil {
		t.Fatalf("add with no device = %v", perr)
	}
}

// Edit of a rule's end alone, and Keep of a lapsed rule, each leave the
// rule enforced until the end the person set.
func TestRulesEditAndKeepSetTheEnd(t *testing.T) {
	t.Parallel()
	e, db := newRulesStoreEnv(t)
	_, a := addMember(t, e, "Member A", domain.RoleCollaborator, false)
	asA := memoryCaller(t, e, a.ID, "dev-a")
	now := time.Now().UTC()
	friday := now.Add(48 * time.Hour)
	rule, err := db.AddMemberRule(t.Context(), store.RuleWrite{Member: a.ID, Words: "ask me about database migrations first", Source: "message",
		SaidAt: now, UntilAt: &friday, Predicate: json.RawMessage(`{"capability":"act.message"}`), Actor: store.RuleActor{Via: "dashboard"}})
	if err != nil {
		t.Fatal(err)
	}
	var res protocol.MemberRuleResult
	if perr := asA(protocol.MethodMemberRulesEdit, map[string]any{"id": rule.ID, "expected_changed_at": rule.ChangedAt, "until": nil}, &res); perr != nil {
		t.Fatalf("Edit of the end = %v", perr)
	}
	if res.Rule.ID == rule.ID || res.Rule.UntilAt != nil || res.Rule.Enforcement != protocol.MemberRuleEnforced {
		t.Fatalf("after Edit of the end = %+v; want a new enforced version with no end", res.Rule)
	}

	past := now.Add(-time.Minute)
	lapsing, err := db.AddMemberRule(t.Context(), store.RuleWrite{Member: a.ID, Words: "ask me before you close a session", Source: "message",
		SaidAt: now, UntilAt: &past, Predicate: json.RawMessage(`{"capability":"act.close"}`), Actor: store.RuleActor{Via: "dashboard"}})
	if err != nil {
		t.Fatal(err)
	}
	var read protocol.RulesReadResult
	if perr := asA(protocol.MethodMemberRulesRead, protocol.MemberRuleIDParams{ID: lapsing.ID}, &read); perr != nil || !read.Rule.Lapsed {
		t.Fatalf("read = %+v, %v; want lapsed", read.Rule, perr)
	}
	next := now.Add(7 * 24 * time.Hour).Format(time.DateOnly)
	keep := map[string]any{"id": lapsing.ID, "expected_changed_at": read.Rule.ChangedAt, "until": map[string]string{"at": next}}
	if perr := asA(protocol.MethodMemberRulesEdit, keep, &res); perr != nil {
		t.Fatalf("Keep = %v", perr)
	}
	if res.Rule.State != "active" || res.Rule.Enforcement != protocol.MemberRuleEnforced || res.Rule.UntilAt == nil || !res.Rule.UntilAt.After(now) {
		t.Fatalf("after Keep = %+v; want active and enforced until %s", res.Rule, next)
	}
	enforced, err := db.EnforcedNarrowings(t.Context(), a.ID, now.Add(72*time.Hour))
	if err != nil || len(enforced) != 2 {
		t.Fatalf("enforced after Edit and Keep = %+v, %v; want both", enforced, err)
	}
}

// A preference edited or deleted on today's preferences page leaves the
// instruction files rewritten from the records before the call returns.
func TestPreferenceChangesRewriteInstructionFiles(t *testing.T) {
	t.Parallel()
	var db *store.DB
	var rewrites atomic.Int32
	e := newTestEnv(t, func(c *Config) {
		rulesStoreConfig(t, &db)(c)
		c.RewriteMemoryFiles = func(context.Context, domain.MemberID) error {
			rewrites.Add(1)
			return nil
		}
	})
	_, a := addMember(t, e, "Member A", domain.RoleCollaborator, false)
	asA := memoryCaller(t, e, a.ID, "dev-a")
	var added protocol.PreferenceResult
	if perr := asA(protocol.MethodPreferenceAdd, protocol.PreferenceAddParams{Text: "prefer squash merges"}, &added); perr != nil {
		t.Fatal(perr)
	}
	text := "prefer rebase merges"
	var updated protocol.PreferenceResult
	if perr := asA(protocol.MethodPreferenceUpdate, protocol.PreferenceUpdateParams{ID: added.Preference.ID, Text: &text,
		ExpectedUpdatedAt: added.Preference.UpdatedAt}, &updated); perr != nil {
		t.Fatal(perr)
	}
	if n := rewrites.Load(); n != 1 {
		t.Fatalf("rewrites after an edit = %d; want 1", n)
	}
	if perr := asA(protocol.MethodPreferenceDelete, protocol.PreferenceDeleteParams{ID: added.Preference.ID,
		ExpectedUpdatedAt: updated.Preference.UpdatedAt}, nil); perr != nil {
		t.Fatal(perr)
	}
	if n := rewrites.Load(); n != 2 {
		t.Fatalf("rewrites after a delete = %d; want 2", n)
	}
}
