package sshd

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/assistant/setup"
	"github.com/cloudfield-ai/cloudfield/internal/carry/reason"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// storeSetupEnv is a setup env whose methods read and write the real
// store through StoreSetup.
func storeSetupEnv(t *testing.T, carry func(context.Context, domain.MemberID, string) (reason.Reason, string, error)) (*setupEnv, StoreSetup) {
	t.Helper()
	se := newSetupEnv(t, true)
	w := StoreSetup{DB: se.e.db, Carry: carry, MemoryOn: true}
	se.e.srv.cfg.Setup = w
	return se, w
}

// TestStoreSetupReadsLevelAndCaps: the wiring reads the member's saved
// level, and each workspace whose ceiling allows less than the top level
// with who set it and the admins who may change it.
func TestStoreSetupReadsLevelAndCaps(t *testing.T) {
	t.Parallel()
	se, w := storeSetupEnv(t, nil)
	ctx := context.Background()
	m := se.e.member.ID
	if level, version, err := w.MemberLevel(ctx, m); err != nil || level != "" || version != 0 {
		t.Fatalf("level before any save = %q, %d, %v; want none", level, version, err)
	}
	web := &domain.Workspace{Name: "web", BaseBranch: "main", OwnerID: m}
	if err := se.e.db.CreateWorkspace(ctx, web); err != nil {
		t.Fatal(err)
	}
	_, admin := addMember(t, se.e, "mara", domain.RoleSuperAdmin, false)
	addMember(t, se.e, "jon", domain.RoleAdmin, false)
	n, caps, err := w.SetupCaps(ctx, m)
	if err != nil || len(caps) != 0 || n == 0 {
		t.Fatalf("caps before a ceiling = %d, %+v, %v; want workspaces and no caps", n, caps, err)
	}
	if _, err = se.e.db.SetCeilingLevel(ctx, web.ID, store.LevelAnswerRoutine, 0, store.GrantWriter{By: admin.ID, Via: "dashboard"}); err != nil {
		t.Fatal(err)
	}
	n2, caps, err := w.SetupCaps(ctx, m)
	if err != nil || n2 != n || len(caps) != 1 {
		t.Fatalf("caps = %d, %+v, %v; want one of %d workspaces", n2, caps, err, n)
	}
	c := caps[0]
	if c.Workspace != "web" || c.Level != setup.LevelRoutine || c.By != admin.DisplayName || c.At.IsZero() {
		t.Fatalf("cap = %+v", c)
	}
	if !slices.Contains(c.Admins, admin.DisplayName) || !slices.Contains(c.Admins, se.e.member.DisplayName) || slices.Contains(c.Admins, "jon") {
		t.Fatalf("admins = %v, want the owner and the super admin, not jon, an admin without this workspace", c.Admins)
	}
	if _, err = se.e.db.SaveLevel(ctx, store.LevelChange{Member: m, Level: store.LevelKeepMoving, StepsOn: se.e.db.StepsOn(), SourceRef: "settings",
		Writer: store.GrantWriter{By: m, Via: "dashboard"}}); err != nil {
		t.Fatal(err)
	}
	if level, version, err := w.MemberLevel(ctx, m); err != nil || level != setup.LevelMoving || version != 1 {
		t.Fatalf("level = %q, %d, %v; want keep_moving at 1", level, version, err)
	}
}

// TestStoreSetupSavesTheLevel: a setup save through the wiring writes the
// member's level in the level store.
func TestStoreSetupSavesTheLevel(t *testing.T) {
	t.Parallel()
	se, w := storeSetupEnv(t, nil)
	m := se.e.member.ID
	f := se.get(t, m)
	res, perr := se.save(se.device(m), m, saveParams(f, 0, "answered", &protocol.SetupAnswers{Level: setup.LevelRoutine, Chips: []string{}}))
	if perr != nil || res.State != protocol.SetupStateSaved {
		t.Fatalf("save = %+v, %v; want saved", res, perr)
	}
	if level, version, err := w.MemberLevel(context.Background(), m); err != nil || level != setup.LevelRoutine || version != 1 {
		t.Fatalf("level = %q, %d, %v; want answer_routine at 1", level, version, err)
	}
}

// TestStoreSetupSavesRules: ticked chips and the typed line become the
// member's own rules, and the typed line reads back in its words.
func TestStoreSetupSavesRules(t *testing.T) {
	t.Parallel()
	se, _ := storeSetupEnv(t, nil)
	m := se.e.member.ID
	ctx := context.Background()
	f := se.get(t, m)
	res, perr := se.save(se.device(m), m, saveParams(f, 0, "answered", &protocol.SetupAnswers{Level: setup.LevelCarry, Chips: []string{"ci"}, Typed: "Ask me before touching billing"}))
	if perr != nil || res.State != protocol.SetupStateSaved {
		t.Fatalf("save = %+v, %v; want saved", res, perr)
	}
	rules, err := se.e.db.ListMemberRules(ctx, m, store.RuleList{})
	if err != nil || len(rules) != 2 {
		t.Fatalf("rules = %+v, %v; want the chip and the typed line", rules, err)
	}
	again := se.get(t, m)
	if !slices.Equal(again.Prefill.Chips, []string{"ci"}) || again.Prefill.Typed != "Ask me before touching billing" {
		t.Fatalf("prefill = %+v, want the saved chip and line", again.Prefill)
	}
	ciRule := ""
	for _, r := range rules {
		if r.Words == "Ask me first about CI changes" {
			ciRule = r.ID
		}
	}
	for _, chips := range [][]string{{}, {"ci"}} {
		f = se.get(t, m)
		res, perr = se.save(se.device(m), m, saveParams(f, res.Record.Version, "answered", &protocol.SetupAnswers{Level: setup.LevelCarry, Chips: chips}))
		if perr != nil || res.State != protocol.SetupStateSaved {
			t.Fatalf("save with chips %v = %+v, %v; want saved", chips, res, perr)
		}
		got, err := se.e.db.GetMemberRule(ctx, m, ciRule)
		if want := map[bool]string{false: "off", true: "active"}[len(chips) > 0]; err != nil || got.State != want {
			t.Fatalf("CI rule after chips %v = %+v, %v; want %s", chips, got, err, want)
		}
	}
}

// TestStoreSetupTurnsOnOnlyRulesTheMemberTicks: a rule the member turned
// off on the Rules page arrives unticked, stays off through a save that
// changes only the level, and comes back on when the member ticks it.
func TestStoreSetupTurnsOnOnlyRulesTheMemberTicks(t *testing.T) {
	t.Parallel()
	se, _ := storeSetupEnv(t, nil)
	m := se.e.member.ID
	ctx := context.Background()
	const billing = "Ask me before touching billing"
	f := se.get(t, m)
	res, perr := se.save(se.device(m), m, saveParams(f, 0, "answered", &protocol.SetupAnswers{Level: setup.LevelCarry, Chips: []string{"migrations"}, Typed: billing}))
	if perr != nil || res.State != protocol.SetupStateSaved {
		t.Fatalf("save = %+v, %v; want saved", res, perr)
	}
	rules, err := se.e.db.ListMemberRules(ctx, m, store.RuleList{})
	if err != nil || len(rules) != 2 {
		t.Fatalf("rules = %+v, %v; want the chip and the typed line", rules, err)
	}
	for _, r := range rules {
		if _, err := se.e.db.SetMemberRuleState(ctx, m, r.ID, r.ChangedAt, "off", store.RuleActor{Via: "dashboard"}, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	states := func() []string {
		var out []string
		for _, r := range rules {
			got, err := se.e.db.GetMemberRule(ctx, m, r.ID)
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, got.State)
		}
		return out
	}
	audits := func() int {
		entries, err := se.e.db.ListAudit(ctx, store.AuditQuery{Member: m, Method: store.AuditRuleOn, Limit: 50})
		if err != nil {
			t.Fatal(err)
		}
		return len(entries)
	}
	f = se.get(t, m)
	if len(f.Prefill.Chips) != 0 || f.Prefill.Typed != "" {
		t.Fatalf("prefill = %+v, want nothing ticked: both rules are off", f.Prefill)
	}
	res, perr = se.save(se.device(m), m, saveParams(f, res.Record.Version, "answered", &protocol.SetupAnswers{Level: setup.LevelRoutine}))
	if perr != nil || res.State != protocol.SetupStateSaved {
		t.Fatalf("level-only save = %+v, %v; want saved", res, perr)
	}
	if got := states(); !slices.Equal(got, []string{"off", "off"}) || audits() != 0 {
		t.Fatalf("after a level-only save states = %v, %d on entries; want both off, none", got, audits())
	}
	f = se.get(t, m)
	res, perr = se.save(se.device(m), m, saveParams(f, res.Record.Version, "answered", &protocol.SetupAnswers{Level: setup.LevelRoutine, Chips: []string{"migrations"}, Typed: billing}))
	if perr != nil || res.State != protocol.SetupStateSaved {
		t.Fatalf("retick save = %+v, %v; want saved", res, perr)
	}
	if got := states(); !slices.Equal(got, []string{"active", "active"}) || audits() != 2 {
		t.Fatalf("after ticking again states = %v, %d on entries; want both active, two", got, audits())
	}
}

// TestStoreSetupWithoutCarryListsNoAgents: until the scheduler answers
// CarryReason, no agent is listed as starting ordinary sessions; with it,
// its answer is listed.
func TestStoreSetupWithoutCarryListsNoAgents(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		carry func(context.Context, domain.MemberID, string) (reason.Reason, string, error)
		want  int
	}{
		{name: "no scheduler", want: 0},
		{name: "scheduler", carry: func(context.Context, domain.MemberID, string) (reason.Reason, string, error) {
			return reason.HomeLinks, "", nil
		}, want: 1},
		{name: "failing scheduler", carry: func(context.Context, domain.MemberID, string) (reason.Reason, string, error) {
			return "", "", errors.New("read login: file too large")
		}, want: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			se, _ := storeSetupEnv(t, tc.carry)
			m := se.e.member.ID
			if _, err := se.e.db.AddAgentLogin(context.Background(), domain.AgentLogin{MemberID: m, Agent: "codex", ID: "lgn-setupw0001",
				Name: "work", CreatedAt: time.Now()}, ""); err != nil {
				t.Fatal(err)
			}
			if f := se.get(t, m); len(f.Ordinary) != tc.want {
				t.Fatalf("ordinary = %+v, want %d lines", f.Ordinary, tc.want)
			}
		})
	}
}

// TestStoreSetupLeavesAGrantSetAnotherWay: a save that keeps the member's
// level applies no level, so a grant set by capabilities stays as it was.
func TestStoreSetupLeavesAGrantSetAnotherWay(t *testing.T) {
	t.Parallel()
	se, _ := storeSetupEnv(t, nil)
	m := se.e.member.ID
	ctx := context.Background()
	app := &domain.Workspace{Name: "app", BaseBranch: "main", OwnerID: m}
	if err := se.e.db.CreateWorkspace(ctx, app); err != nil {
		t.Fatal(err)
	}
	f := se.get(t, m)
	res, perr := se.save(se.device(m), m, saveParams(f, 0, "answered", &protocol.SetupAnswers{Level: setup.LevelCarry, Chips: []string{}}))
	if perr != nil || res.State != protocol.SetupStateSaved {
		t.Fatalf("save = %+v, %v; want saved", res, perr)
	}
	g, err := se.e.db.GetGrant(ctx, m, app.ID)
	if err != nil {
		t.Fatal(err)
	}
	expires := time.Now().Add(72 * time.Hour)
	if g, err = se.e.db.SetGrant(ctx, store.GrantChange{Member: m, Workspace: app.ID, Capabilities: []store.GrantCapability{store.CapObserve},
		ExpiresAt: &expires, BaseVersion: g.Version, Writer: store.GrantWriter{By: m, Via: "cli"}}); err != nil {
		t.Fatal(err)
	}
	f = se.get(t, m)
	res, perr = se.save(se.device(m), m, saveParams(f, res.Record.Version, "answered", &protocol.SetupAnswers{Level: setup.LevelCarry, Chips: []string{"ci"}}))
	if perr != nil || res.State != protocol.SetupStateSaved {
		t.Fatalf("chips-only save = %+v, %v; want saved", res, perr)
	}
	after, err := se.e.db.GetGrant(ctx, m, app.ID)
	if err != nil || after.Version != g.Version || !slices.Equal(after.Capabilities, []store.GrantCapability{store.CapObserve}) || after.ExpiresAt == nil {
		t.Fatalf("grant = %+v, %v; want the grant set by capabilities as it was", after, err)
	}
}

// TestStoreSetupFollowsARuleTurnedOnInRules: a chip unticked in the setup
// whose rule is turned back on in Settings > Rules arrives ticked.
func TestStoreSetupFollowsARuleTurnedOnInRules(t *testing.T) {
	t.Parallel()
	se, _ := storeSetupEnv(t, nil)
	m := se.e.member.ID
	ctx := context.Background()
	f := se.get(t, m)
	res, perr := se.save(se.device(m), m, saveParams(f, 0, "answered", &protocol.SetupAnswers{Level: setup.LevelCarry, Chips: []string{"ci"}}))
	if perr != nil {
		t.Fatal(perr)
	}
	rules, err := se.e.db.ListMemberRules(ctx, m, store.RuleList{})
	if err != nil || len(rules) != 1 {
		t.Fatalf("rules = %+v, %v; want the CI rule", rules, err)
	}
	id := rules[0].ID
	f = se.get(t, m)
	if res, perr = se.save(se.device(m), m, saveParams(f, res.Record.Version, "answered", &protocol.SetupAnswers{Level: setup.LevelCarry, Chips: []string{}})); perr != nil {
		t.Fatal(perr)
	}
	r, err := se.e.db.GetMemberRule(ctx, m, id)
	if err != nil || r.State != "off" {
		t.Fatalf("rule after untick = %+v, %v; want off", r, err)
	}
	if _, err = se.e.db.SetMemberRuleState(ctx, m, id, r.ChangedAt, "active", store.RuleActor{Via: "dashboard"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if f = se.get(t, m); !slices.Equal(f.Prefill.Chips, []string{"ci"}) || len(f.Locked) != 0 {
		t.Fatalf("prefill = %+v, locked = %v; want the CI chip ticked", f.Prefill, f.Locked)
	}
}
