package store

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

func applyLevel(t *testing.T, db *DB, c LevelChange) (int, error) {
	t.Helper()
	ctx := context.Background()
	tx, err := db.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	version, err := db.ApplyLevelTx(ctx, tx, c)
	if err != nil {
		return 0, err
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return version, nil
}

// levelMember is a member who owns n new workspaces.
func levelMember(t *testing.T, db *DB, n int) (*domain.Member, []domain.WorkspaceID) {
	t.Helper()
	m := mustCreateMember(t, db)
	var out []domain.WorkspaceID
	for range n {
		w := mustCreateWorkspace(t, db)
		if _, err := db.db.Exec(`UPDATE workspaces SET owner_member_id = ? WHERE id = ?`, m.ID, w.ID); err != nil {
			t.Fatal(err)
		}
		out = append(out, w.ID)
	}
	slices.Sort(out)
	return m, out
}

func levelChange(m domain.MemberID, l Level) LevelChange {
	return LevelChange{Member: m, Level: l, StepsOn: []int{1}, Words: "How much should your Assistant do alone? " + string(l),
		SourceRef: "setup:v1:q2", Writer: GrantWriter{By: m, Via: "dashboard", Device: "dev-phone"}}
}

func TestPresetsMatchThePlanTableForEachStepSet(t *testing.T) {
	t.Parallel()
	step1 := []GrantCapability{CapAnswerPermissions, CapAnswerQuestions, CapObserve}
	step2 := []GrantCapability{CapActLaunch, CapActMessage, CapActPRCreate, CapActSteer}
	sorted := func(sets ...[]GrantCapability) []GrantCapability {
		out := []GrantCapability{}
		for _, s := range sets {
			out = append(out, s...)
		}
		slices.Sort(out)
		return out
	}
	for _, tc := range []struct {
		level Level
		steps []int
		want  []GrantCapability
	}{
		{LevelAskEverything, []int{1, 2, 3, 4}, sorted()},
		{LevelAnswerRoutine, []int{1}, sorted(step1)},
		{LevelAnswerRoutine, []int{1, 2, 3, 4}, sorted(step1)},
		{LevelKeepMoving, []int{1}, sorted(step1)},
		{LevelKeepMoving, []int{1, 2}, sorted(step1, step2)},
		{LevelCarry, []int{1}, sorted(step1)},
		{LevelCarry, []int{1, 2}, sorted(step1, step2)},
		{LevelCarry, []int{1, 2, 3}, sorted(step1, step2, []GrantCapability{CapActClose})},
		{LevelCarry, []int{1, 2, 3, 4}, sorted(step1, step2, []GrantCapability{CapActClose})},
		{Level("most"), []int{1, 2, 3, 4}, sorted()},
	} {
		got := Preset(tc.level, tc.steps)
		if !slices.Equal(got, tc.want) {
			t.Errorf("Preset(%s, %v) = %v, want %v", tc.level, tc.steps, got, tc.want)
		}
		if slices.Contains(got, CapMergeWhen) || slices.Contains(got, CapDirectiveBroadcast) {
			t.Errorf("Preset(%s, %v) holds %v", tc.level, tc.steps, got)
		}
		for _, c := range got {
			step := slices.IndexFunc([]int{1, 2, 3}, func(s int) bool { return slices.Contains(StepCapabilities(s), c) }) + 1
			if !slices.Contains(tc.steps, step) {
				t.Errorf("Preset(%s, %v) holds %s of step %d, which is off", tc.level, tc.steps, c, step)
			}
		}
	}
	for i, l := range Levels {
		if l.Rank() != i {
			t.Errorf("%s rank %d, want %d", l, l.Rank(), i)
		}
	}
}

func TestApplyLevelWritesEveryWorkspaceInOneTransaction(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m, ws := levelMember(t, db, 3)
	if _, err := db.db.Exec(`CREATE TRIGGER refuse_third BEFORE INSERT ON delegate_grant_versions
		WHEN (SELECT workspace_id FROM delegate_grants WHERE id = NEW.grant_id) = '` + string(ws[2]) + `'
		BEGIN SELECT RAISE(ABORT, 'the third workspace refuses'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := applyLevel(t, db, levelChange(m.ID, LevelCarry)); err == nil || !strings.Contains(err.Error(), "the third workspace refuses") {
		t.Fatalf("ApplyLevelTx with the third workspace refusing = %v", err)
	}
	if l, err := db.MemberLevel(ctx, m.ID); err != nil || l != nil {
		t.Fatalf("level after the failure = %+v, %v; want none", l, err)
	}
	for _, w := range ws {
		if g, err := db.GetGrant(ctx, m.ID, w); !errors.Is(err, ErrNotFound) {
			t.Fatalf("grant in %s after the failure = %+v, %v; want none", w, g, err)
		}
	}
	if rows, _, err := db.LevelHistory(ctx, m.ID, "", 0); err != nil || len(rows) != 0 {
		t.Fatalf("changes after the failure = %+v, %v; want none", rows, err)
	}
	if entries, err := db.ListAudit(ctx, AuditQuery{Member: m.ID, Limit: 10}); err != nil || len(entries) != 0 {
		t.Fatalf("audit after the failure = %+v, %v; want none", entries, err)
	}

	if _, err := db.db.Exec(`DROP TRIGGER refuse_third`); err != nil {
		t.Fatal(err)
	}
	version, err := applyLevel(t, db, levelChange(m.ID, LevelCarry))
	if err != nil || version != 1 {
		t.Fatalf("ApplyLevelTx = %d, %v; want version 1", version, err)
	}
	for _, w := range ws {
		g, gerr := db.GetGrant(ctx, m.ID, w)
		if gerr != nil || g.Level != LevelCarry || g.LevelVersion != 1 || g.WrittenVia != LevelVia || g.WrittenDevice != "dev-phone" ||
			!slices.Equal(g.Capabilities, Preset(LevelCarry, []int{1})) {
			t.Fatalf("grant in %s = %+v, %v", w, g, gerr)
		}
	}
	entries, err := db.ListAudit(ctx, AuditQuery{Member: m.ID, Limit: 10})
	if err != nil || len(entries) != 3 || entries[0].Method != AuditGrantSet {
		t.Fatalf("audit = %+v, %v; want three grant.set entries", entries, err)
	}

	if _, err = applyLevel(t, db, levelChange(m.ID, LevelCarry)); err != nil {
		t.Fatal(err)
	}
	if g, err := db.GetGrant(ctx, m.ID, ws[0]); err != nil || g.Version != 1 {
		t.Fatalf("grant after saving the same level again = %+v, %v; want version 1", g, err)
	}
}

func TestApplyLevelStaleBaseReturnsTheSavedLevel(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	m, _ := levelMember(t, db, 1)
	first := levelChange(m.ID, LevelKeepMoving)
	first.FirstSave = true
	if _, err := applyLevel(t, db, first); err != nil {
		t.Fatal(err)
	}
	laptop := levelChange(m.ID, LevelAnswerRoutine)
	laptop.BaseVersion = 1
	if v, err := applyLevel(t, db, laptop); err != nil || v != 2 {
		t.Fatalf("save from base 1 = %d, %v", v, err)
	}
	phone := levelChange(m.ID, LevelCarry)
	phone.BaseVersion = 1
	_, err := applyLevel(t, db, phone)
	var conflict *LevelConflictError
	if !errors.Is(err, ErrConflict) || !errors.As(err, &conflict) || conflict.Saved == nil ||
		conflict.Saved.Level != LevelAnswerRoutine || conflict.Saved.Version != 2 {
		t.Fatalf("save from a stale base = %v; want the saved answer_routine at version 2", err)
	}

	second := levelChange(m.ID, LevelCarry)
	second.FirstSave = true
	if _, err = applyLevel(t, db, second); !errors.As(err, &conflict) || conflict.Saved == nil || conflict.Saved.Version != 2 {
		t.Fatalf("a first save over a saved level = %v; want the saved level at version 2", err)
	}
	stale := levelChange(m.ID, LevelCarry)
	stale.StepsOn = []int{1, 2}
	if _, err = applyLevel(t, db, stale); !errors.Is(err, ErrConflict) {
		t.Fatalf("save shown with other steps switched on = %v; want ErrConflict", err)
	}
	long := levelChange(m.ID, LevelCarry)
	long.Words = strings.Repeat("é", MaxLevelWords+1)
	if _, err = applyLevel(t, db, long); err == nil {
		t.Fatal("saved words longer than the limit")
	}
	unknown := levelChange(m.ID, Level("most"))
	if _, err = applyLevel(t, db, unknown); err == nil {
		t.Fatal("saved an unknown level")
	}
	if l, err := db.MemberLevel(context.Background(), m.ID); err != nil || l.Version != 2 || l.Level != LevelAnswerRoutine {
		t.Fatalf("level after the refusals = %+v, %v", l, err)
	}
}

func TestAskEverythingIsAnEmptyUnrevokedVersion(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m, ws := levelMember(t, db, 1)
	if _, err := applyLevel(t, db, levelChange(m.ID, LevelCarry)); err != nil {
		t.Fatal(err)
	}
	if _, err := applyLevel(t, db, levelChange(m.ID, LevelAskEverything)); err != nil {
		t.Fatal(err)
	}
	g, err := db.GetGrant(ctx, m.ID, ws[0])
	if err != nil || g.Revoked || len(g.Capabilities) != 0 || g.Level != LevelAskEverything || g.Version != 2 || g.LevelVersion != 2 {
		t.Fatalf("grant at ask_everything = %+v, %v; want version 2, no capability, not revoked", g, err)
	}
}

func TestSetGrantStillRefusesAnEmptyList(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	m, ws := levelMember(t, db, 1)
	if _, err := db.SetGrant(context.Background(), GrantChange{Member: m.ID, Workspace: ws[0], Writer: GrantWriter{By: m.ID, Via: "cli"}}); err == nil {
		t.Fatal("SetGrant wrote an empty list")
	}
	if _, err := applyLevel(t, db, levelChange(m.ID, LevelAskEverything)); err != nil {
		t.Fatal(err)
	}
	g, err := db.GetGrant(context.Background(), m.ID, ws[0])
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.SetGrant(context.Background(), GrantChange{Member: m.ID, Workspace: ws[0], BaseVersion: g.Version,
		Writer: GrantWriter{By: m.ID, Via: "cli"}}); err == nil {
		t.Fatal("SetGrant wrote an empty list over a level grant")
	}
	custom, err := db.SetGrant(context.Background(), GrantChange{Member: m.ID, Workspace: ws[0], BaseVersion: g.Version,
		Capabilities: []GrantCapability{CapObserve}, Writer: GrantWriter{By: m.ID, Via: "cli"}})
	if err != nil || custom.Level != "" || custom.LevelVersion != 0 {
		t.Fatalf("a grant set by capabilities = %+v, %v; want no level", custom, err)
	}
}

func TestWithheldAbilityStaysOutUntilFine(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m, ws := levelMember(t, db, 1)
	on := db.WithStepsOn([]int{2, 1})
	c := levelChange(m.ID, LevelKeepMoving)
	c.StepsOn, c.Accept = []int{1, 2}, []int{1}
	if _, err := applyLevel(t, on, c); err != nil {
		t.Fatal(err)
	}
	g, err := on.GetGrant(ctx, m.ID, ws[0])
	if err != nil || !slices.Equal(g.Capabilities, Preset(LevelKeepMoving, []int{1})) {
		t.Fatalf("grant before step 2 is accepted = %+v, %v; want only step 1", g, err)
	}

	tx, err := on.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	version, err := on.AnswerStepTx(ctx, tx, m.ID, []int{1, 2}, "Send messages and start sessions? Fine", "ability:act.message",
		GrantWriter{By: m.ID, Via: "dashboard", Device: "dev-phone"})
	if err != nil || version != 2 {
		t.Fatalf("AnswerStepTx = %d, %v", version, err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	g, err = on.GetGrant(ctx, m.ID, ws[0])
	if err != nil || !slices.Equal(g.Capabilities, Preset(LevelKeepMoving, []int{1, 2})) || g.LevelVersion != 2 {
		t.Fatalf("grant after Fine = %+v, %v; want steps 1 and 2", g, err)
	}
	l, err := on.MemberLevel(ctx, m.ID)
	if err != nil || l.Level != LevelKeepMoving || !slices.Equal(l.Accept, []int{1, 2}) {
		t.Fatalf("level after Fine = %+v, %v", l, err)
	}

	other := mustCreateMember(t, db)
	tx, err = on.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err = on.AnswerStepTx(ctx, tx, other.ID, []int{1, 2}, "Fine", "ability:act.message", GrantWriter{By: other.ID, Via: "dashboard"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("AnswerStepTx with no level = %v; want ErrNotFound", err)
	}
}

func TestApplyLevelLeavesARevokedWorkspaceRevoked(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m, ws := levelMember(t, db, 2)
	if _, err := applyLevel(t, db, levelChange(m.ID, LevelAnswerRoutine)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.RevokeGrant(ctx, m.ID, ws[0], GrantWriter{By: m.ID, Via: "cli"}); err != nil {
		t.Fatal(err)
	}
	if _, err := applyLevel(t, db, levelChange(m.ID, LevelCarry)); err != nil {
		t.Fatal(err)
	}
	if g, err := db.GetGrant(ctx, m.ID, ws[0]); err != nil || !g.Revoked || g.Version != 2 {
		t.Fatalf("revoked workspace after a level save = %+v, %v; want revoked at version 2", g, err)
	}
	if g, err := db.GetGrant(ctx, m.ID, ws[1]); err != nil || g.Level != LevelCarry || g.Version != 2 {
		t.Fatalf("other workspace after a level save = %+v, %v; want carry at version 2", g, err)
	}
	if wrote, err := db.EnsureLevelGrant(ctx, m.ID, ws[0]); err != nil || wrote {
		t.Fatalf("EnsureLevelGrant in a revoked workspace = %v, %v; want nothing written", wrote, err)
	}
}

// TestApplyLevelLeavesAHandSetGrant: a grant a person set by capabilities
// holds no level, and no level save or ensure replaces or changes it.
func TestApplyLevelLeavesAHandSetGrant(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m, ws := levelMember(t, db, 2)
	hand, err := db.SetGrant(ctx, GrantChange{Member: m.ID, Workspace: ws[0], Capabilities: []GrantCapability{CapObserve},
		Writer: GrantWriter{By: m.ID, Via: "cli"}})
	if err != nil || hand.Level != "" {
		t.Fatalf("hand-set grant = %+v, %v; want one with no level", hand, err)
	}
	for _, l := range []Level{LevelCarry, LevelAskEverything} {
		if _, err = applyLevel(t, db, levelChange(m.ID, l)); err != nil {
			t.Fatal(err)
		}
		g, gerr := db.GetGrant(ctx, m.ID, ws[0])
		if gerr != nil || g.Version != hand.Version || g.Level != "" || !slices.Equal(g.Capabilities, hand.Capabilities) {
			t.Fatalf("hand-set grant after saving %s = %+v, %v; want it unchanged", l, g, gerr)
		}
		if g, gerr = db.GetGrant(ctx, m.ID, ws[1]); gerr != nil || g.Level != l {
			t.Fatalf("other workspace after saving %s = %+v, %v; want the level's grant", l, g, gerr)
		}
	}
	if wrote, err := db.EnsureLevelGrant(ctx, m.ID, ws[0]); err != nil || wrote {
		t.Fatalf("EnsureLevelGrant over a hand-set grant = %v, %v; want nothing written", wrote, err)
	}
}

// TestEnsureLevelGrantWritesNothingWithEveryStepOff: with no step on, as
// while assistant-carry-answers is off, a reached workspace gets no level
// grant.
func TestEnsureLevelGrantWritesNothingWithEveryStepOff(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m, ws := levelMember(t, db, 1)
	if _, err := applyLevel(t, db, levelChange(m.ID, LevelCarry)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.db.Exec(`DELETE FROM delegate_grants WHERE member_id = ?`, m.ID); err != nil {
		t.Fatal(err)
	}
	if wrote, err := db.WithStepsOn([]int{}).EnsureLevelGrant(ctx, m.ID, ws[0]); err != nil || wrote {
		t.Fatalf("EnsureLevelGrant with every step off = %v, %v; want nothing written", wrote, err)
	}
	if g, err := db.GetGrant(ctx, m.ID, ws[0]); !errors.Is(err, ErrNotFound) {
		t.Fatalf("grant with every step off = %+v, %v; want none", g, err)
	}
	if wrote, err := db.EnsureLevelGrant(ctx, m.ID, ws[0]); err != nil || !wrote {
		t.Fatalf("EnsureLevelGrant with step 1 on = %v, %v; want the level's grant", wrote, err)
	}
}

func TestLevelChangeRecordsWordsDoorDevice(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m, _ := levelMember(t, db, 0)
	for i, l := range []Level{LevelCarry, LevelKeepMoving, LevelAskEverything} {
		c := levelChange(m.ID, l)
		if i == 2 {
			c.SourceRef, c.Writer = "settings", GrantWriter{By: m.ID, Via: "cli", Device: "dev-laptop"}
		}
		if _, err := applyLevel(t, db, c); err != nil {
			t.Fatal(err)
		}
	}
	rows, next, err := db.LevelHistory(ctx, m.ID, "", 2)
	if err != nil || len(rows) != 2 || next != "2" {
		t.Fatalf("first page = %+v, %q, %v", rows, next, err)
	}
	newest := rows[0]
	if newest.Version != 3 || newest.From != LevelKeepMoving || newest.To != LevelAskEverything || newest.SourceRef != "settings" ||
		newest.Via != "cli" || newest.Device != "dev-laptop" || newest.Words != "How much should your Assistant do alone? ask_everything" {
		t.Fatalf("newest change = %+v", newest)
	}
	rows, next, err = db.LevelHistory(ctx, m.ID, next, 2)
	if err != nil || len(rows) != 1 || next != "" || rows[0].Version != 1 || rows[0].From != "" || rows[0].To != LevelCarry ||
		rows[0].Via != "dashboard" || rows[0].Device != "dev-phone" {
		t.Fatalf("last page = %+v, %q, %v", rows, next, err)
	}
	if _, _, err = db.LevelHistory(ctx, m.ID, "x", 2); err == nil {
		t.Fatal("LevelHistory took a cursor it never returned")
	}
}

func TestEnsureLevelGrantIsIdempotent(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m, _ := levelMember(t, db, 0)
	later := mustCreateWorkspace(t, db)
	if wrote, err := db.EnsureLevelGrant(ctx, m.ID, later.ID); err != nil || wrote {
		t.Fatalf("EnsureLevelGrant with no level = %v, %v", wrote, err)
	}
	c := levelChange(m.ID, LevelKeepMoving)
	if _, err := applyLevel(t, db, c); err != nil {
		t.Fatal(err)
	}
	if wrote, err := db.EnsureLevelGrant(ctx, m.ID, later.ID); err != nil || wrote {
		t.Fatalf("EnsureLevelGrant in a workspace the member does not reach = %v, %v", wrote, err)
	}
	if err := db.GrantWorkspace(ctx, later.ID, m.ID, ""); err != nil {
		t.Fatal(err)
	}
	for i, want := range []bool{true, false} {
		wrote, err := db.EnsureLevelGrant(ctx, m.ID, later.ID)
		if err != nil || wrote != want {
			t.Fatalf("EnsureLevelGrant call %d = %v, %v; want %v", i+1, wrote, err, want)
		}
	}
	g, err := db.GetGrant(ctx, m.ID, later.ID)
	if err != nil || g.Version != 1 || g.Level != LevelKeepMoving || g.LevelVersion != 1 || g.WrittenVia != LevelVia ||
		!slices.Equal(g.Capabilities, Preset(LevelKeepMoving, []int{1})) {
		t.Fatalf("grant in the joined workspace = %+v, %v", g, err)
	}
}

// TestNarrowingReachesAWorkspaceTheMemberLeft: a level saved while the
// member is out of a workspace rewrites the grant a level wrote there, so
// a rejoin finds the narrower level; a grant set by capabilities and a
// revoked one there stay as they are.
func TestNarrowingReachesAWorkspaceTheMemberLeft(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m, _ := levelMember(t, db, 0)
	var left []domain.WorkspaceID
	for range 3 {
		w := mustCreateWorkspace(t, db)
		if err := db.GrantWorkspace(ctx, w.ID, m.ID, ""); err != nil {
			t.Fatal(err)
		}
		left = append(left, w.ID)
	}
	level, custom, revoked := left[0], left[1], left[2]
	if _, err := applyLevel(t, db, levelChange(m.ID, LevelCarry)); err != nil {
		t.Fatal(err)
	}
	w := GrantWriter{By: m.ID, Via: "cli"}
	if _, err := db.SetGrant(ctx, GrantChange{Member: m.ID, Workspace: custom, Capabilities: []GrantCapability{CapAnswerQuestions},
		BaseVersion: 1, Writer: w}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.RevokeGrant(ctx, m.ID, revoked, w); err != nil {
		t.Fatal(err)
	}
	for _, ws := range left {
		if err := db.RevokeWorkspaceGrant(ctx, ws, m.ID, ""); err != nil {
			t.Fatal(err)
		}
	}
	narrow := levelChange(m.ID, LevelAskEverything)
	narrow.BaseVersion = 1
	if _, err := applyLevel(t, db, narrow); err != nil {
		t.Fatal(err)
	}
	check := func(step string) {
		t.Helper()
		g, err := db.GetGrant(ctx, m.ID, level)
		if err != nil || g.Level != LevelAskEverything || g.LevelVersion != 2 || len(g.Capabilities) != 0 || g.Revoked {
			t.Fatalf("%s: level grant = %+v, %v; want ask_everything with no capability", step, g, err)
		}
		g, err = db.GetGrant(ctx, m.ID, custom)
		if err != nil || g.Level != "" || !slices.Equal(g.Capabilities, []GrantCapability{CapAnswerQuestions}) {
			t.Fatalf("%s: grant set by capabilities = %+v, %v; want it unchanged", step, g, err)
		}
		g, err = db.GetGrant(ctx, m.ID, revoked)
		if err != nil || !g.Revoked {
			t.Fatalf("%s: revoked grant = %+v, %v; want it revoked", step, g, err)
		}
	}
	check("out of the workspaces")
	for _, ws := range left {
		if err := db.GrantWorkspace(ctx, ws, m.ID, ""); err != nil {
			t.Fatal(err)
		}
		if wrote, err := db.EnsureLevelGrant(ctx, m.ID, ws); err != nil || wrote {
			t.Fatalf("EnsureLevelGrant after the rejoin = %v, %v; want no write", wrote, err)
		}
	}
	check("rejoined")
}

// TestNoStepSwitchedOnWritesNoCapability: with every step switched off, a
// level save and a first need in a joined workspace write a level grant
// that holds nothing.
func TestNoStepSwitchedOnWritesNoCapability(t *testing.T) {
	t.Parallel()
	db := openTestDB(t).WithStepsOn([]int{})
	ctx := context.Background()
	if on := db.StepsOn(); on == nil || len(on) != 0 {
		t.Fatalf("StepsOn with every step off = %v; want none", on)
	}
	m, ws := levelMember(t, db, 1)
	c := levelChange(m.ID, LevelCarry)
	c.StepsOn = nil
	if _, err := applyLevel(t, db, c); err != nil {
		t.Fatal(err)
	}
	later := mustCreateWorkspace(t, db)
	if err := db.GrantWorkspace(ctx, later.ID, m.ID, ""); err != nil {
		t.Fatal(err)
	}
	if wrote, err := db.EnsureLevelGrant(ctx, m.ID, later.ID); err != nil || !wrote {
		t.Fatalf("EnsureLevelGrant = %v, %v", wrote, err)
	}
	for _, w := range []domain.WorkspaceID{ws[0], later.ID} {
		if g, err := db.GetGrant(ctx, m.ID, w); err != nil || g.Level != LevelCarry || len(g.Capabilities) != 0 {
			t.Fatalf("grant in %s = %+v, %v; want carry with no capability", w, g, err)
		}
	}
}

// TestStepSwitchedOffKeepsItsAcceptance: after a step the member accepted
// is switched off, Settings saves a level with the acceptance it kept; a
// step switched off that they never accepted is still refused.
func TestStepSwitchedOffKeepsItsAcceptance(t *testing.T) {
	t.Parallel()
	base := openTestDB(t)
	ctx := context.Background()
	m, ws := levelMember(t, base, 1)
	both := levelChange(m.ID, LevelCarry)
	both.StepsOn, both.Accept = []int{1, 2}, []int{1, 2}
	if _, err := applyLevel(t, base.WithStepsOn([]int{1, 2}), both); err != nil {
		t.Fatal(err)
	}
	one := base.WithStepsOn([]int{1})
	narrow := levelChange(m.ID, LevelAskEverything)
	narrow.Accept, narrow.BaseVersion = []int{1, 2}, 1
	if _, err := applyLevel(t, one, narrow); err != nil {
		t.Fatalf("a level saved with the kept acceptance of a step switched off: %v", err)
	}
	if l, err := one.MemberLevel(ctx, m.ID); err != nil || !slices.Equal(l.Accept, []int{1, 2}) {
		t.Fatalf("level = %+v, %v; want steps 1 and 2 still accepted", l, err)
	}
	if g, err := one.GetGrant(ctx, m.ID, ws[0]); err != nil || len(g.Capabilities) != 0 {
		t.Fatalf("grant = %+v, %v; want ask_everything with no capability", g, err)
	}
	wider := levelChange(m.ID, LevelCarry)
	wider.Accept, wider.BaseVersion = []int{1, 2, 3}, 2
	if _, err := applyLevel(t, one, wider); err == nil || !strings.Contains(err.Error(), "step 3 is not switched on") {
		t.Fatalf("accepting a step switched off that was never accepted = %v; want refused", err)
	}
}
