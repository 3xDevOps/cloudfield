package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// fakeSetupTx stands in for the level and rule writers. Each write lands
// in the caller's transaction as an audit entry, so a rollback shows.
type fakeSetupTx struct {
	levelErr, ruleErr error
	levels            []SetupLevel
	added             []SetupRule
	off               []string
	version           int
}

func (f *fakeSetupTx) ApplyLevel(ctx context.Context, tx *sql.Tx, m domain.MemberID, l SetupLevel, w GrantWriter) (int, error) {
	if f.levelErr != nil {
		return 0, f.levelErr
	}
	// As SetupTx.ApplyLevel requires: base 0 is a first save, refused once a
	// level is saved.
	if l.BaseVersion != f.version {
		return 0, ErrConflict
	}
	f.levels = append(f.levels, l)
	f.version++
	return f.version, addAudit(ctx, tx, &AuditEntry{At: time.Now(), Member: m, Via: w.Via, Method: "fake.level", Target: l.Level})
}

func (f *fakeSetupTx) AddRule(ctx context.Context, tx *sql.Tx, m domain.MemberID, r SetupRule, w GrantWriter) (string, error) {
	if f.ruleErr != nil {
		return "", f.ruleErr
	}
	f.added = append(f.added, r)
	return "rule-" + r.Key + "-" + r.Words, addAudit(ctx, tx, &AuditEntry{At: time.Now(), Member: m, Via: w.Via, Method: "fake.rule", Target: r.Key})
}

func (f *fakeSetupTx) RuleOff(_ context.Context, _ *sql.Tx, _ domain.MemberID, ruleID string, _ GrantWriter) error {
	f.off = append(f.off, ruleID)
	return nil
}

// RuleSeen reads a fake rule from its id, "rule-<key>-<words>".
func (f *fakeSetupTx) RuleSeen(_ context.Context, _ *sql.Tx, _ domain.MemberID, ruleID string) (RuleSeen, error) {
	state := "active"
	if slices.Contains(f.off, ruleID) {
		state = "off"
	}
	return RuleSeen{Words: strings.SplitN(ruleID, "-", 3)[2], State: state}, nil
}

func setupSave(m domain.MemberID, base int, level *SetupLevel, rules ...SetupRule) SetupSave {
	s := SetupSave{Member: m, BaseVersion: base, FormVersion: 1, Path: SetupPathNew, Outcome: "answered", Level: level,
		Wording: []byte(`{"q2":"How much should I do without asking?"}`), Digest: "d1",
		Writer: GrantWriter{By: m, Via: "dashboard", Device: "dev-1"}, At: time.Now()}
	if rules != nil {
		s.Rules = rules
		for _, r := range rules {
			s.Chips = append(s.Chips, r.Key)
		}
	}
	return s
}

func auditMethods(t *testing.T, db *DB, m domain.MemberID) []string {
	t.Helper()
	entries, err := db.ListAudit(context.Background(), AuditQuery{Member: m, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Method)
	}
	return out
}

// TestSetupSaveIsOneTransaction: a rule writer failing after the level was
// written rolls back the level, the record and the audit entry together.
func TestSetupSaveIsOneTransaction(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	m := mustCreateMember(t, db).ID
	ctx := context.Background()
	x := &fakeSetupTx{ruleErr: errors.New("rule store down")}
	level := &SetupLevel{Level: "carry", Source: "setup", StepsOn: []int{1}, Accept: []int{1}}
	_, err := db.SaveAssistantSetup(ctx, x, setupSave(m, 0, level, SetupRule{Key: "ci", Words: "Ask me first about CI changes"}))
	if err == nil || !errors.Is(err, x.ruleErr) {
		t.Fatalf("save with a failing rule writer = %v, want its error", err)
	}
	if len(x.levels) != 1 {
		t.Fatalf("levels applied = %d, want the level written before the rule failed", len(x.levels))
	}
	if _, gerr := db.AssistantSetup(ctx, m); !errors.Is(gerr, ErrNotFound) {
		t.Fatalf("record after a failed save = %v, want none", gerr)
	}
	if got := auditMethods(t, db, m); len(got) != 0 {
		t.Fatalf("audit after a failed save = %v, want nothing", got)
	}

	x.ruleErr = nil
	x.version = 0
	r, err := db.SaveAssistantSetup(ctx, x, setupSave(m, 0, level, SetupRule{Key: "ci", Words: "Ask me first about CI changes"}))
	if err != nil || r.Version != 1 || r.Outcome != "answered" || r.TakenAt == nil || r.AnsweredAt == nil {
		t.Fatalf("save = %+v, %v", r, err)
	}
	if got := auditMethods(t, db, m); !slices.Contains(got, AuditSetupSave) || !slices.Contains(got, "fake.level") || !slices.Contains(got, "fake.rule") {
		t.Fatalf("audit after a save = %v, want the setup entry beside the level and rule writes", got)
	}
}

// TestSetupSecondDeviceGetsSavedAnswers: a save against a setup or level
// version another device moved past writes nothing and is a conflict.
func TestSetupSecondDeviceGetsSavedAnswers(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	m := mustCreateMember(t, db).ID
	ctx := context.Background()
	x := &fakeSetupTx{}
	first, err := db.SaveAssistantSetup(ctx, x, setupSave(m, 0, &SetupLevel{Level: "routine"}))
	if err != nil {
		t.Fatal(err)
	}
	if _, serr := db.SaveAssistantSetup(ctx, x, setupSave(m, 0, &SetupLevel{Level: "ask"})); !errors.Is(serr, ErrSetupConflict) {
		t.Fatalf("second device on setup version 0 = %v, want ErrSetupConflict", serr)
	}
	x.version++ // the level changed from Settings since the form was read
	if _, serr := db.SaveAssistantSetup(ctx, x, setupSave(m, first.Version, &SetupLevel{Level: "ask", BaseVersion: 1})); !errors.Is(serr, ErrSetupConflict) {
		t.Fatalf("second device on level version 1 = %v, want ErrSetupConflict", serr)
	}
	if len(x.levels) != 1 || x.levels[0].Level != "routine" {
		t.Fatalf("levels = %+v, want only the first device's", x.levels)
	}
	got, err := db.AssistantSetup(ctx, m)
	if err != nil || got.Version != first.Version || !got.ChangedAt.Equal(first.ChangedAt) {
		t.Fatalf("record after the conflicts = %+v, %v; want the first save", got, err)
	}
}

// TestSetupUntickedChipTurnsRuleOff: a save without a chip it held before
// turns that chip's rule off and keeps it mapped; a chip kept keeps its
// rule.
func TestSetupUntickedChipTurnsRuleOff(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	m := mustCreateMember(t, db).ID
	ctx := context.Background()
	x := &fakeSetupTx{}
	ci := SetupRule{Key: "ci", Words: "Ask me first about CI changes"}
	mig := SetupRule{Key: "migrations", Words: "Ask me first about database migrations"}
	r, err := db.SaveAssistantSetup(ctx, x, setupSave(m, 0, &SetupLevel{Level: "carry"}, ci, mig))
	if err != nil || len(r.RuleIDs) != 2 {
		t.Fatalf("first save = %+v, %v", r, err)
	}
	r, err = db.SaveAssistantSetup(ctx, x, setupSave(m, r.Version, &SetupLevel{Level: "carry", BaseVersion: 1}, ci))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(x.off, []string{"rule-migrations-" + mig.Words}) {
		t.Fatalf("rules turned off = %v, want the migrations rule alone", x.off)
	}
	want := map[string]string{"ci": "rule-ci-" + ci.Words, "migrations": "rule-migrations-" + mig.Words}
	if !maps.Equal(r.RuleIDs, want) || !slices.Equal(r.Chips, []string{"ci"}) {
		t.Fatalf("record = %+v, want the CI chip alone and both rules mapped", r)
	}
	r, err = db.SaveAssistantSetup(ctx, x, SetupSave{Member: m, BaseVersion: r.Version, FormVersion: 1, Path: SetupPathNew, Outcome: "answered",
		Level: &SetupLevel{Level: "carry", BaseVersion: 2}, Rules: []SetupRule{}, Wording: []byte("{}"), Digest: "d", Writer: GrantWriter{By: m, Via: "cli"}, At: time.Now()})
	if err != nil || !maps.Equal(r.RuleIDs, want) || len(r.Chips) != 0 || !slices.Contains(x.off, "rule-ci-"+ci.Words) {
		t.Fatalf("save with no chip = %+v, %v, off %v; want every setup rule off", r, err, x.off)
	}
}

// TestSetupExistingMember: approval choices, rules and grants made before
// the setup questions mark a member as existing.
func TestSetupExistingMember(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db).ID
	if existing, err := db.SetupExisting(ctx, m); err != nil || existing {
		t.Fatalf("new member existing = %v, %v", existing, err)
	}
	settings, err := db.AssistantSettings(ctx, m)
	if err != nil {
		t.Fatal(err)
	}
	settings.ApprovalChosen = true
	if err := db.PutAssistantSettings(ctx, m, settings); err != nil {
		t.Fatal(err)
	}
	if existing, err := db.SetupExisting(ctx, m); err != nil || !existing {
		t.Fatalf("member with an approval choice existing = %v, %v", existing, err)
	}
}

// TestSetupAnswersGrantNeedsALiveGrant: only a current grant version that
// is neither revoked nor expired counts toward the existing member's
// prefill.
func TestSetupAnswersGrantNeedsALiveGrant(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	w, m := mustCreateWorkspace(t, db), mustCreateMember(t, db)
	writer := GrantWriter{By: m.ID, Via: "dashboard", Device: "dev-1"}
	now := time.Now()
	expires := now.Add(time.Hour)
	if _, err := db.SetGrant(ctx, GrantChange{Member: m.ID, Workspace: w.ID, Capabilities: []GrantCapability{CapAnswerQuestions},
		ExpiresAt: &expires, Writer: writer}); err != nil {
		t.Fatal(err)
	}
	if held, err := db.SetupAnswersGrant(ctx, m.ID, now); err != nil || !held {
		t.Fatalf("live grant = %v, %v; want held", held, err)
	}
	if held, err := db.SetupAnswersGrant(ctx, m.ID, expires.Add(time.Second)); err != nil || held {
		t.Fatalf("expired grant = %v, %v; want not held", held, err)
	}
	if _, err := db.RevokeGrant(ctx, m.ID, w.ID, writer); err != nil {
		t.Fatal(err)
	}
	if held, err := db.SetupAnswersGrant(ctx, m.ID, now); err != nil || held {
		t.Fatalf("revoked grant = %v, %v; want not held", held, err)
	}
}

// TestSetupFirstLevelSaveAfterSettings: a form read before any level was
// saved writes nothing once Settings saved one.
func TestSetupFirstLevelSaveAfterSettings(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	m := mustCreateMember(t, db).ID
	x := &fakeSetupTx{version: 1}
	if _, err := db.SaveAssistantSetup(context.Background(), x, setupSave(m, 0, &SetupLevel{Level: "carry"})); !errors.Is(err, ErrSetupConflict) {
		t.Fatalf("first-save level over a saved one = %v, want ErrSetupConflict", err)
	}
	if len(x.levels) != 0 {
		t.Fatalf("levels = %+v, want none", x.levels)
	}
}

// TestSetupAuditNamesEachDevice: every setup save's audit entry names the
// device it came from, not only the last one.
func TestSetupAuditNamesEachDevice(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	m := mustCreateMember(t, db).ID
	ctx := context.Background()
	x := &fakeSetupTx{}
	first := setupSave(m, 0, &SetupLevel{Level: "routine"})
	first.Writer.Device = "dev-laptop"
	r, err := db.SaveAssistantSetup(ctx, x, first)
	if err != nil {
		t.Fatal(err)
	}
	second := setupSave(m, r.Version, &SetupLevel{Level: "ask", BaseVersion: 1})
	second.Writer.Device = "dev-phone"
	if _, err = db.SaveAssistantSetup(ctx, x, second); err != nil {
		t.Fatal(err)
	}
	entries, err := db.ListAudit(ctx, AuditQuery{Member: m, Method: AuditSetupSave, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	var targets []string
	for _, e := range entries {
		targets = append(targets, e.Target)
	}
	if len(targets) != 2 || !slices.ContainsFunc(targets, func(t string) bool { return strings.HasSuffix(t, "device dev-laptop") }) ||
		!slices.ContainsFunc(targets, func(t string) bool { return strings.HasSuffix(t, "device dev-phone") }) {
		t.Fatalf("setup audit targets = %q, want one entry per device", targets)
	}
}

// TestSetupAgentsLaunchDefaultFirst: the agents the setup checks are the
// launch default, then each agent with a login, once each, up to the limit.
func TestSetupAgentsLaunchDefaultFirst(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db).ID
	if got, err := db.SetupAgents(ctx, m, 5); err != nil || len(got) != 0 {
		t.Fatalf("agents with nothing saved = %v, %v; want none", got, err)
	}
	for i, agent := range []string{"opencode", "claude", "codex"} {
		if _, err := db.AddAgentLogin(ctx, domain.AgentLogin{MemberID: m, Agent: agent, ID: domain.LoginID(fmt.Sprintf("lgn-setup%05d", i)),
			Name: "work", CreatedAt: time.Now()}, ""); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.PutLaunchDefaults(ctx, m, LaunchDefaults{Agent: "codex", Source: "member"}, 0); err != nil {
		t.Fatal(err)
	}
	got, err := db.SetupAgents(ctx, m, 5)
	if err != nil || !slices.Equal(got, []string{"codex", "claude", "opencode"}) {
		t.Fatalf("agents = %v, %v; want the launch default first, then by name", got, err)
	}
	if got, err = db.SetupAgents(ctx, m, 2); err != nil || !slices.Equal(got, []string{"codex", "claude"}) {
		t.Fatalf("agents up to 2 = %v, %v", got, err)
	}
}

type levelStoreSetupTx struct {
	fakeSetupTx
	db *DB
}

func (x *levelStoreSetupTx) ApplyLevel(ctx context.Context, tx *sql.Tx, m domain.MemberID, l SetupLevel, w GrantWriter) (int, error) {
	return x.db.ApplySetupLevel(ctx, tx, m, l, w)
}

// TestSetupLevelOnTheLevelStore: a setup save writes the member's level
// through the level store; a first save is refused once Settings saved a
// level, and a save from a stale level version is refused.
func TestSetupLevelOnTheLevelStore(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	m := mustCreateMember(t, db).ID
	ctx := context.Background()
	x := &levelStoreSetupTx{db: db}
	level := func(name string, base int) *SetupLevel {
		return &SetupLevel{Level: name, BaseVersion: base, SourceRef: "setup:v1:q2", Words: "How much should I do without asking?", StepsOn: db.StepsOn()}
	}
	r, err := db.SaveAssistantSetup(ctx, x, setupSave(m, 0, level("carry", 0)))
	if err != nil {
		t.Fatal(err)
	}
	if got, gerr := db.MemberLevel(ctx, m); gerr != nil || got == nil || got.Level != "carry" || got.Version != 1 {
		t.Fatalf("level = %+v, %v; want carry at version 1", got, gerr)
	}
	if _, err = db.SaveLevel(ctx, LevelChange{Member: m, Level: "ask_everything", StepsOn: db.StepsOn(), SourceRef: "settings", Writer: GrantWriter{By: m, Via: "dashboard"}, BaseVersion: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err = db.SaveAssistantSetup(ctx, x, setupSave(m, r.Version, level("carry", 0))); !errors.Is(err, ErrSetupConflict) {
		t.Fatalf("first-save level over a saved one = %v, want ErrSetupConflict", err)
	}
	if _, err = db.SaveAssistantSetup(ctx, x, setupSave(m, r.Version, level("carry", 1))); !errors.Is(err, ErrSetupConflict) {
		t.Fatalf("level from a stale version = %v, want ErrSetupConflict", err)
	}
	if _, err = db.SaveAssistantSetup(ctx, x, setupSave(m, r.Version, level("answer_routine", 2))); err != nil {
		t.Fatal(err)
	}
	if got, _ := db.MemberLevel(ctx, m); got.Level != "answer_routine" || got.Version != 3 {
		t.Fatalf("level = %+v, want answer_routine at version 3", got)
	}
}

type ruleStoreSetupTx struct {
	fakeSetupTx
	db *DB
}

func (x *ruleStoreSetupTx) AddRule(ctx context.Context, tx *sql.Tx, m domain.MemberID, r SetupRule, w GrantWriter) (string, error) {
	return x.db.AddSetupRule(ctx, tx, m, r, w)
}

func (x *ruleStoreSetupTx) RuleOff(ctx context.Context, tx *sql.Tx, m domain.MemberID, id string, w GrantWriter) error {
	return x.db.SetupRuleOff(ctx, tx, m, id, w)
}

func (x *ruleStoreSetupTx) RuleSeen(ctx context.Context, tx *sql.Tx, m domain.MemberID, id string) (RuleSeen, error) {
	return x.db.SetupRuleSeen(ctx, tx, m, id)
}

// TestSetupRuleOnTheRuleStore: a setup save writes each ticked chip as the
// member's own enforced rule, from the setup and with its paths, and the
// typed line as a judged one; saving the same answers again writes no
// second rule.
func TestSetupRuleOnTheRuleStore(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	m := mustCreateMember(t, db).ID
	ctx := context.Background()
	x := &ruleStoreSetupTx{db: db}
	ci := SetupRule{Key: "ci", Words: "Ask me first about CI changes", SourceRef: "setup:v1:q3:ci", PathGlobs: []string{".github/workflows/**"}}
	typed := SetupRule{Key: "typed", Words: "Ask me before touching billing", SourceRef: "setup:v1:q3:typed"}
	r, err := db.SaveAssistantSetup(ctx, x, setupSave(m, 0, nil, ci, typed))
	if err != nil {
		t.Fatal(err)
	}
	rules, err := db.ListMemberRules(ctx, m, RuleList{})
	if err != nil {
		t.Fatal(err)
	}
	if len(rules) != 2 {
		t.Fatalf("rules = %+v, want two", rules)
	}
	byWords := map[string]MemberRule{}
	for _, rule := range rules {
		byWords[rule.Words] = rule
	}
	got := byWords[ci.Words]
	if got.Source != "setup" || got.SourceRef != ci.SourceRef || got.Enforcement != "enforced" || got.Direction != "narrow" ||
		string(got.Predicate) != `{"path_glob":[".github/workflows/**"]}` || got.State != "active" {
		t.Fatalf("chip rule = %+v", got)
	}
	if j := byWords[typed.Words]; j.Source != "setup" || j.Enforcement != "judged" || j.Predicate != nil {
		t.Fatalf("typed rule = %+v", j)
	}
	if r.RuleIDs["ci"] != got.ID {
		t.Fatalf("record rule ids = %v, want ci → %s", r.RuleIDs, got.ID)
	}
	if !slices.Contains(auditMethods(t, db, m), AuditRuleAdd) {
		t.Fatalf("audit = %v, want the rule's own entry", auditMethods(t, db, m))
	}
	if _, err = db.SaveAssistantSetup(ctx, x, setupSave(m, r.Version, nil, ci, typed)); err != nil {
		t.Fatal(err)
	}
	if again, _ := db.ListMemberRules(ctx, m, RuleList{}); len(again) != 2 {
		t.Fatalf("rules after the same answers = %d, want 2", len(again))
	}
}

// TestSetupRetickTurnsTheRuleBackOn: unticking a chip turns its rule off;
// ticking it again turns that same rule back on rather than writing a
// second one.
func TestSetupRetickTurnsTheRuleBackOn(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	m := mustCreateMember(t, db).ID
	ctx := context.Background()
	x := &ruleStoreSetupTx{db: db}
	ci := SetupRule{Key: "ci", Words: "Ask me first about CI changes", SourceRef: "setup:v1:q3:ci", PathGlobs: []string{".github/workflows/**"}}
	r, err := db.SaveAssistantSetup(ctx, x, setupSave(m, 0, nil, ci))
	if err != nil {
		t.Fatal(err)
	}
	id := r.RuleIDs["ci"]
	if r, err = db.SaveAssistantSetup(ctx, x, setupSave(m, r.Version, nil, []SetupRule{}...)); err != nil {
		t.Fatal(err)
	}
	if got, gerr := db.GetMemberRule(ctx, m, id); gerr != nil || got.State != "off" {
		t.Fatalf("rule after untick = %+v, %v; want off", got, gerr)
	}
	if r, err = db.SaveAssistantSetup(ctx, x, setupSave(m, r.Version, nil, ci)); err != nil {
		t.Fatal(err)
	}
	if r.RuleIDs["ci"] != id {
		t.Fatalf("rule ids = %v, want ci → %s again", r.RuleIDs, id)
	}
	rules, err := db.ListMemberRules(ctx, m, RuleList{})
	if err != nil {
		t.Fatal(err)
	}
	if len(rules) != 1 || rules[0].ID != id || rules[0].State != "active" {
		t.Fatalf("rules = %+v, want %s alone and active", rules, id)
	}
	if !slices.Contains(auditMethods(t, db, m), AuditRuleOn) {
		t.Fatalf("audit = %v, want the rule turned on", auditMethods(t, db, m))
	}
}

// TestSetupSaveLeavesALockedRule: a save carries a locked answer's rule
// into the record as it is, so a judged chip kept as a restriction, whose
// words are gone, is not written again.
func TestSetupSaveLeavesALockedRule(t *testing.T) {
	t.Parallel()
	db, _ := openRulesDB(t)
	m := mustCreateMember(t, db).ID
	ctx := context.Background()
	x := &ruleStoreSetupTx{db: db}
	api := SetupRule{Key: "public_api", Words: "Ask me first about public API changes", SourceRef: "setup:v1:q3:public_api"}
	r, err := db.SaveAssistantSetup(ctx, x, setupSave(m, 0, nil, api))
	if err != nil {
		t.Fatal(err)
	}
	id := r.RuleIDs["public_api"]
	rule, err := db.GetMemberRule(ctx, m, id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.db.ExecContext(ctx, `UPDATE member_rules SET left_out = 1 WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	if err = commitTx(t, db, true, func(tx *sql.Tx) error { return HoldRuleForForgetTx(ctx, tx, m, rule.EntryID) }); err != nil {
		t.Fatal(err)
	}
	if rule, _ = db.GetMemberRule(ctx, m, id); !rule.Held {
		t.Fatalf("rule = %+v, want a kept restriction", rule)
	}
	mig := SetupRule{Key: "migrations", Words: "Ask me first about database migrations", SourceRef: "setup:v1:q3:migrations", PathGlobs: []string{"**/migrations/**"}}
	s := setupSave(m, r.Version, nil, mig)
	s.Locked, s.Chips = map[string]string{"public_api": id}, []string{"migrations", "public_api"}
	if r, err = db.SaveAssistantSetup(ctx, x, s); err != nil {
		t.Fatal(err)
	}
	if r.RuleIDs["public_api"] != id || r.RuleIDs["migrations"] == "" {
		t.Fatalf("rule ids = %v, want public_api → %s and the migrations rule", r.RuleIDs, id)
	}
	if n := count(t, db, `SELECT COUNT(*) FROM member_rules WHERE member_id = ?`, m); n != 2 {
		t.Fatalf("rules = %d, want the kept restriction and the migrations rule", n)
	}
	if rule, _ = db.GetMemberRule(ctx, m, id); rule.State != "active" || !rule.Held {
		t.Fatalf("kept restriction = %+v, want it as it was", rule)
	}
}

// TestSetupSaveSeesARuleChangedInItsTransaction: a rule turned off after
// the form read it makes the save a conflict that writes nothing, though
// the record did not move.
func TestSetupSaveSeesARuleChangedInItsTransaction(t *testing.T) {
	t.Parallel()
	db, _ := openRulesDB(t)
	m := mustCreateMember(t, db).ID
	ctx := context.Background()
	x := &ruleStoreSetupTx{db: db}
	ci := SetupRule{Key: "ci", Words: "Ask me first about CI changes", SourceRef: "setup:v1:q3:ci", PathGlobs: []string{".github/workflows/**"}}
	r, err := db.SaveAssistantSetup(ctx, x, setupSave(m, 0, nil, ci))
	if err != nil {
		t.Fatal(err)
	}
	id := r.RuleIDs["ci"]
	rule, err := db.GetMemberRule(ctx, m, id)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]RuleSeen{id: {Words: rule.Words, State: rule.State, Held: rule.Held}}
	if _, err = db.SetMemberRuleState(ctx, m, id, rule.ChangedAt, "off", RuleActor{Via: "dashboard"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	s := setupSave(m, r.Version, nil, ci)
	s.Seen = seen
	if _, err = db.SaveAssistantSetup(ctx, x, s); !errors.Is(err, ErrSetupConflict) {
		t.Fatalf("save over a rule changed since the form = %v, want ErrSetupConflict", err)
	}
	if rule, _ = db.GetMemberRule(ctx, m, id); rule.State != "off" {
		t.Fatalf("rule = %s, want it left off", rule.State)
	}
	if again, _ := db.AssistantSetup(ctx, m); again.Version != r.Version {
		t.Fatalf("record version = %d, want %d", again.Version, r.Version)
	}
}

// TestSetupSwapAtTheRuleLimit: with 200 active rules, a new typed line in
// place of the old one is saved; one more rule is still refused.
func TestSetupSwapAtTheRuleLimit(t *testing.T) {
	t.Parallel()
	db, _ := openRulesDB(t)
	m := mustCreateMember(t, db).ID
	ctx := context.Background()
	x := &ruleStoreSetupTx{db: db}
	typed := SetupRule{Key: TypedRuleKey, Words: "Ask me before touching billing", SourceRef: "setup:v1:q3:typed"}
	r, err := db.SaveAssistantSetup(ctx, x, setupSave(m, 0, nil, typed))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.db.Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < ?)
		INSERT INTO member_rules (id, member_id, entry_id, words, source, said_at, direction, enforcement, state, created_at, changed_at)
		SELECT 'rul-fill' || i, ?, 'mem-fill' || i, 'ask me before step ' || i, 'settings', 1, 'narrow', 'judged', 'active', 1, 1 FROM n`,
		maxActiveRules-1, m); err != nil {
		t.Fatal(err)
	}
	old := r.RuleIDs[TypedRuleKey]
	swap := SetupRule{Key: TypedRuleKey, Words: "Ask me before deploys", SourceRef: "setup:v1:q3:typed"}
	if r, err = db.SaveAssistantSetup(ctx, x, setupSave(m, r.Version, nil, swap)); err != nil {
		t.Fatalf("swap at the limit = %v", err)
	}
	if rule, _ := db.GetMemberRule(ctx, m, old); rule.State != "off" || r.RuleIDs[TypedRuleKey] == old {
		t.Fatalf("old line %s, ids %v; want it off and the new line saved", rule.State, r.RuleIDs)
	}
	ci := SetupRule{Key: "ci", Words: "Ask me first about CI changes", SourceRef: "setup:v1:q3:ci", PathGlobs: []string{".github/workflows/**"}}
	if _, err = db.SaveAssistantSetup(ctx, x, setupSave(m, r.Version, nil, swap, ci)); !errors.Is(err, ErrRuleLimit) {
		t.Fatalf("a 201st rule = %v, want ErrRuleLimit", err)
	}
}

// TestSetupTimeIsTheFirstSetUpSave: the setup time is the first save with
// defaults, answered or kept; a later save shown, answered or defaults
// neither moves nor clears it.
func TestSetupTimeIsTheFirstSetUpSave(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	t0 := time.Now().Add(-time.Hour).Truncate(time.Second)
	saves := []struct {
		outcome string
		at      time.Time
		want    time.Time
	}{
		{"shown", t0, time.Time{}},
		{"defaults", t0.Add(time.Minute), t0.Add(time.Minute)},
		{"shown", t0.Add(2 * time.Minute), t0.Add(time.Minute)},
		{"answered", t0.Add(3 * time.Minute), t0.Add(time.Minute)},
		{"answered", t0.Add(4 * time.Minute), t0.Add(time.Minute)},
		{"defaults", t0.Add(5 * time.Minute), t0.Add(time.Minute)},
	}
	m := mustCreateMember(t, db).ID
	for i, s := range saves {
		save := setupSave(m, i, nil)
		save.Outcome, save.At = s.outcome, s.at
		if _, err := db.SaveAssistantSetup(ctx, nil, save); err != nil {
			t.Fatalf("save %d (%s): %v", i, s.outcome, err)
		}
		at, ok, err := db.SetUpAt(ctx, m)
		if err != nil {
			t.Fatal(err)
		}
		if ok != !s.want.IsZero() || !at.Equal(s.want) {
			t.Fatalf("after save %d (%s) set up at %v (%v), want %v", i, s.outcome, at, ok, s.want)
		}
	}
	answered := mustCreateMember(t, db).ID
	for i, at := range []time.Time{t0, t0.Add(2 * time.Hour)} {
		save := setupSave(answered, i, nil)
		save.At = at
		if _, err := db.SaveAssistantSetup(ctx, nil, save); err != nil {
			t.Fatal(err)
		}
	}
	if at, ok, err := db.SetUpAt(ctx, answered); err != nil || !ok || !at.Equal(t0) {
		t.Fatalf("answered twice: set up at %v (%v, %v), want %v", at, ok, err, t0)
	}
}
