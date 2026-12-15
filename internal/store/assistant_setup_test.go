package store

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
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
	if l.BaseVersion != 0 && l.BaseVersion != f.version {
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
// turns that chip's rule off; a chip kept keeps its rule.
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
	if len(r.RuleIDs) != 1 || r.RuleIDs["ci"] != "rule-ci-"+ci.Words || !slices.Equal(r.Chips, []string{"ci"}) {
		t.Fatalf("record = %+v, want the CI rule alone", r)
	}
	r, err = db.SaveAssistantSetup(ctx, x, SetupSave{Member: m, BaseVersion: r.Version, FormVersion: 1, Path: SetupPathNew, Outcome: "answered",
		Level: &SetupLevel{Level: "carry", BaseVersion: 2}, Rules: []SetupRule{}, Wording: []byte("{}"), Digest: "d", Writer: GrantWriter{By: m, Via: "cli"}, At: time.Now()})
	if err != nil || len(r.RuleIDs) != 0 || len(r.Chips) != 0 || !slices.Contains(x.off, "rule-ci-"+ci.Words) {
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
