package store

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// levelGrantMember is a member with a saved level and the grant it writes
// in a new workspace they reach.
func levelGrantMember(t *testing.T, db *DB) (*domain.Workspace, *domain.Member, *Grant) {
	t.Helper()
	ctx := context.Background()
	w, m := mustCreateWorkspace(t, db), mustCreateMember(t, db)
	if err := db.GrantWorkspace(ctx, w.ID, m.ID, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SaveLevel(ctx, LevelChange{Member: m.ID, Level: LevelKeepMoving, StepsOn: db.StepsOn(), SourceRef: "settings",
		Writer: GrantWriter{By: m.ID, Via: "dashboard"}, FirstSave: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.EnsureLevelGrant(ctx, m.ID, w.ID); err != nil {
		t.Fatal(err)
	}
	g, err := db.GetGrant(ctx, m.ID, w.ID)
	if err != nil {
		t.Fatalf("the level wrote no grant in the workspace: %v", err)
	}
	return w, m, g
}

func launchOf(t *testing.T, db *DB, w domain.WorkspaceID, m domain.MemberID, wantCarried bool, what string) {
	t.Helper()
	ctx := context.Background()
	r := &domain.Run{WorkspaceID: w, MemberID: m, Task: what, Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning, InPerson: true}
	if got, err := db.CarriedAtLaunch(ctx, r); err != nil || got != wantCarried {
		t.Fatalf("%s: carried at launch = %v, %v; want %v", what, got, err, wantCarried)
	}
	if err := db.CreateRun(ctx, r); err != nil {
		t.Fatal(err)
	}
	mustMarked(t, db, r.ID, wantCarried, what)
}

// TestInvitationAloneDoesNotCarry: a setup shown, its card shown or kept,
// with a grant that answers questions but no level, carries no launch.
func TestInvitationAloneDoesNotCarry(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	db.SetCarryLaunch(db.LaunchRule(time.Now))
	for _, outcome := range []string{"shown", "card_shown", "kept"} {
		w, m := mustCreateWorkspace(t, db), mustCreateMember(t, db)
		if _, err := db.SetGrant(ctx, GrantChange{Member: m.ID, Workspace: w.ID, Capabilities: []GrantCapability{CapAnswerQuestions},
			Writer: GrantWriter{By: m.ID, Via: "dashboard"}}); err != nil {
			t.Fatal(err)
		}
		s := setupSave(m.ID, 0, nil)
		s.Outcome = outcome
		if _, err := db.SaveAssistantSetup(ctx, &ruleStoreSetupTx{db: db}, s); err != nil {
			t.Fatalf("%s: %v", outcome, err)
		}
		launchOf(t, db, w.ID, m.ID, false, "setup "+outcome)
	}
}

// TestLaunchCarriesARootOfAMemberWithALevelAndGrant: the mark names the
// grant and version the launch was carried under.
func TestLaunchCarriesARootOfAMemberWithALevelAndGrant(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	db.SetCarryLaunch(db.LaunchRule(time.Now))
	w, m, g := levelGrantMember(t, db)
	r := mustCreateRun(t, db, w.ID, m.ID, domain.RunRunning)
	mustMarked(t, db, r.ID, true, "a root of a member with a level and a grant")
	tree, err := db.CarriedTreeOf(ctx, m.ID, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if tree.Source != CarrySourceLaunch || tree.GrantID != g.ID || tree.GrantVersion != g.Version {
		t.Fatalf("mark = %+v; want source launch under grant %s v%d", tree, g.ID, g.Version)
	}
}

// TestLaunchRuleSkipsAssistantOffRevokedExpiredOrOtherWorkspace: each of
// these launches carries nothing, and a launch during a Pause is carried.
func TestLaunchRuleSkipsAssistantOffRevokedExpiredOrOtherWorkspace(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	now := time.Now()
	db.SetCarryLaunch(db.LaunchRule(func() time.Time { return now }))

	w, m, _ := levelGrantMember(t, db)
	settings, err := db.AssistantSettings(ctx, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	settings.Off = true
	if err = db.PutAssistantSettings(ctx, m.ID, settings); err != nil {
		t.Fatal(err)
	}
	launchOf(t, db, w.ID, m.ID, false, "Assistant off")

	w, m, _ = levelGrantMember(t, db)
	if _, err = db.PauseDelegates(ctx, m.ID, GrantWriter{By: m.ID, Via: "dashboard"}); err != nil {
		t.Fatal(err)
	}
	launchOf(t, db, w.ID, m.ID, true, "paused, which stops acting, not marking")

	w, m, _ = levelGrantMember(t, db)
	if _, err = db.RevokeGrant(ctx, m.ID, w.ID, GrantWriter{By: m.ID, Via: "dashboard"}); err != nil {
		t.Fatal(err)
	}
	launchOf(t, db, w.ID, m.ID, false, "revoked")

	w, m, g := levelGrantMember(t, db)
	expires := now.Add(time.Hour)
	if _, err = db.SetGrant(ctx, GrantChange{Member: m.ID, Workspace: w.ID, BaseVersion: g.Version, Capabilities: []GrantCapability{CapAnswerQuestions},
		ExpiresAt: &expires, Writer: GrantWriter{By: m.ID, Via: "dashboard"}}); err != nil {
		t.Fatal(err)
	}
	launchOf(t, db, w.ID, m.ID, true, "live until an hour from now")
	now = expires.Add(time.Second)
	launchOf(t, db, w.ID, m.ID, false, "expired")
	now = time.Now()

	_, m, _ = levelGrantMember(t, db)
	launchOf(t, db, mustCreateWorkspace(t, db).ID, m.ID, false, "a workspace with no grant")

	w, m, g = levelGrantMember(t, db)
	if _, err = db.SetGrant(ctx, GrantChange{Member: m.ID, Workspace: w.ID, BaseVersion: g.Version, Capabilities: []GrantCapability{CapObserve},
		Writer: GrantWriter{By: m.ID, Via: "dashboard"}}); err != nil {
		t.Fatal(err)
	}
	launchOf(t, db, w.ID, m.ID, false, "a grant that answers no question")
}

// TestASpareIsNotClaimedForASessionCarriedByThen: a claim reads the launch
// rule and the tree again. A root spare whose member saved a level and
// grant after the launch chose the spare, or a subsession spare whose tree
// was carried or whose parent started confined since, is not claimed: it
// stays a spare, with no mark of its own.
func TestASpareIsNotClaimedForASessionCarriedByThen(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	spareOf := func(w domain.WorkspaceID, m domain.MemberID, id domain.RunID) *domain.Run {
		r := &domain.Run{ID: id, WorkspaceID: w, MemberID: m, Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunQueued, Spare: true}
		var err error
		if id == "" {
			err = db.CreateRun(ctx, r)
		} else {
			err = db.CreateRunWithID(ctx, r)
		}
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	claim := func(r *domain.Run) error {
		return db.ClaimSpareRun(ctx, &domain.Run{ID: r.ID, Mode: domain.LaunchTUI, Status: domain.RunQueued, Task: "claimed", InPerson: true})
	}
	db.SetCarryLaunch(db.LaunchRule(time.Now))
	w, m, _ := levelGrantMember(t, db)
	if err := claim(spareOf(w.ID, m.ID, "")); !errors.Is(err, ErrSpareCarried) {
		t.Fatalf("claim of a root spare the launch rule carries = %v, want ErrSpareCarried", err)
	}

	plain, ada := mustCreateWorkspace(t, db), mustCreateMember(t, db)
	if err := db.GrantWorkspace(ctx, plain.ID, ada.ID, ""); err != nil {
		t.Fatal(err)
	}
	parent := mustCreateRun(t, db, plain.ID, ada.ID, domain.RunRunning)
	reserve := func(key string) *domain.Run {
		c, _, err := db.ReserveChild(ctx, &domain.ChildReservation{ParentRunID: parent.ID, RootRunID: parent.ID, TreeKey: string(parent.ID),
			WorkspaceID: plain.ID, OwnerID: ada.ID, AccountID: ada.ID, Harness: "claude", Mode: domain.LaunchTUI, Purpose: key, Task: key,
			IdempotencyKey: key, RequestHash: key})
		if err != nil {
			t.Fatal(err)
		}
		return spareOf(plain.ID, ada.ID, c.RunID)
	}
	ordinary := reserve("ordinary")
	if err := claim(ordinary); err != nil {
		t.Fatalf("claim of a subsession spare of an ordinary tree = %v", err)
	}
	if err := db.RecordCarrySandbox(ctx, CarrySandbox{RunID: parent.ID, Sandbox: "sb-1", Confined: true, StartedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := claim(reserve("confined parent")); !errors.Is(err, ErrSpareCarried) {
		t.Fatalf("claim of a subsession spare whose parent started confined = %v, want ErrSpareCarried", err)
	}
	if err := db.RecordCarrySandbox(ctx, CarrySandbox{RunID: parent.ID, Sandbox: "sb-2", StartedAt: time.Now().Add(time.Second)}); err != nil {
		t.Fatal(err)
	}
	mustSetCarried(t, db, ada.ID, parent.ID, CarriedCarried, 0)
	if err := claim(reserve("carried tree")); !errors.Is(err, ErrSpareCarried) {
		t.Fatalf("claim of a subsession spare of a tree carried since = %v, want ErrSpareCarried", err)
	}
	db.SetCarryLaunch(nil)
	if err := claim(reserve("carried tree, carrying off")); err != nil {
		t.Fatalf("claim of a subsession spare of a tree carried, with no launch rule = %v", err)
	}
}

// TestOnlyALaunchMadeInPersonIsCarried: a root of a member with a level
// and a grant that no person launched in person, such as a connector's or
// a schedule's, starts ordinary and is asked of no launch rule.
func TestOnlyALaunchMadeInPersonIsCarried(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	db.SetCarryLaunch(db.LaunchRule(time.Now))
	w, m, _ := levelGrantMember(t, db)
	r := &domain.Run{WorkspaceID: w.ID, MemberID: m.ID, Task: "connector", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning, Via: "ChatGPT"}
	if got, err := db.CarriedAtLaunch(ctx, r); err != nil || got {
		t.Fatalf("carried at launch, not in person = %v, %v; want false", got, err)
	}
	if err := db.CreateRun(ctx, r); err != nil {
		t.Fatal(err)
	}
	mustMarked(t, db, r.ID, false, "a launch not made in person")
	launchOf(t, db, w.ID, m.ID, true, "a launch made in person")
}

// TestALaunchInAWorkspaceJoinedAfterTheLevelIsCarried: a member who saved
// their level, then joined a workspace, launches there in person carried,
// under the level's grant written by the launch; a grant they set by hand
// stays as set.
func TestALaunchInAWorkspaceJoinedAfterTheLevelIsCarried(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	db.SetCarryLaunch(db.LaunchRule(time.Now))
	_, m, _ := levelGrantMember(t, db)
	joined := mustCreateWorkspace(t, db)
	if err := db.GrantWorkspace(ctx, joined.ID, m.ID, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := db.GetGrant(ctx, m.ID, joined.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("the joined workspace's grant before a launch: %v; want none", err)
	}
	launchOf(t, db, joined.ID, m.ID, true, "a launch in a workspace joined after the level")
	if g, err := db.GetGrant(ctx, m.ID, joined.ID); err != nil || g.Level == "" {
		t.Fatalf("the joined workspace's grant after a launch = %+v, %v; want the level's", g, err)
	}

	handSet := mustCreateWorkspace(t, db)
	if err := db.GrantWorkspace(ctx, handSet.ID, m.ID, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SetGrant(ctx, GrantChange{Member: m.ID, Workspace: handSet.ID, Capabilities: []GrantCapability{CapObserve},
		Writer: GrantWriter{By: m.ID, Via: "dashboard"}}); err != nil {
		t.Fatal(err)
	}
	launchOf(t, db, handSet.ID, m.ID, false, "a launch where the member set the grant by hand")
	if g, err := db.GetGrant(ctx, m.ID, handSet.ID); err != nil || g.Level != "" {
		t.Fatalf("the hand-set grant after a launch = %+v, %v; want it as set", g, err)
	}
}

// TestTheLaunchRuleIsReadAsItStands: CarryRuleHolds applies the launch
// rule to a member's launch in a workspace without writing the level's
// grant where the member has none, and answers no while no rule is set.
func TestTheLaunchRuleIsReadAsItStands(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	ws, m, _ := levelGrantMember(t, db)
	if ok, err := db.CarryRuleHolds(ctx, m.ID, ws.ID); err != nil || ok {
		t.Fatalf("with no launch rule set = %v, %v; want no", ok, err)
	}
	db.SetCarryLaunch(db.LaunchRule(time.Now))
	if ok, err := db.CarryRuleHolds(ctx, m.ID, ws.ID); err != nil || !ok {
		t.Fatalf("where the member's grant answers questions = %v, %v; want yes", ok, err)
	}
	joined := mustCreateWorkspace(t, db)
	if err := db.GrantWorkspace(ctx, joined.ID, m.ID, ""); err != nil {
		t.Fatal(err)
	}
	if ok, err := db.CarryRuleHolds(ctx, m.ID, joined.ID); err != nil || ok {
		t.Fatalf("in a workspace with no grant = %v, %v; want no", ok, err)
	}
	if _, err := db.GetGrant(ctx, m.ID, joined.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("the grant after reading the rule: %v; want none written", err)
	}
}

// TestAnOrdinarySpareClaimReadsNothingOfCarrying: with no launch rule, or
// for a launch not made in person, the claim of a root spare or of a
// subsession spare of a tree outside the carry scope makes no statement,
// which this test sees by hiding run_children and the carry tables for
// the claim's check; a subsession spare whose parent started confined is
// still read.
func TestAnOrdinarySpareClaimReadsNothingOfCarrying(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	ws, ada := mustCreateWorkspace(t, db), mustCreateMember(t, db)
	root := mustCreateRun(t, db, ws.ID, ada.ID, domain.RunQueued)
	plain := mustCreateRun(t, db, ws.ID, ada.ID, domain.RunRunning)
	sub := childOf(t, db, plain, ada.ID, "ordinary-child")
	confined := mustCreateRun(t, db, ws.ID, ada.ID, domain.RunRunning)
	if err := db.RecordCarrySandbox(ctx, CarrySandbox{RunID: confined.ID, Sandbox: "sb-1", Confined: true, StartedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	inConfined := childOf(t, db, confined, ada.ID, "confined-child")
	check := func(id domain.RunID, inPerson bool) error {
		tx, err := db.db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback() }()
		for _, stmt := range []string{
			`ALTER TABLE run_children RENAME TO hidden_run_children`,
			`ALTER TABLE carried_trees RENAME TO hidden_carried_trees`,
			`ALTER TABLE carry_sandboxes RENAME TO hidden_carry_sandboxes`,
		} {
			if _, err = tx.ExecContext(ctx, stmt); err != nil {
				t.Fatal(err)
			}
		}
		return db.carriedAtClaim(ctx, tx, id, inPerson)
	}
	var calls int
	for _, c := range []struct {
		rule     CarryLaunch
		inPerson bool
	}{{nil, true}, {nil, false}, {launchRule(true, nil, &calls), false}} {
		db.SetCarryLaunch(c.rule)
		for what, id := range map[string]domain.RunID{"a root spare": root.ID, "a subsession spare of an ordinary tree": sub.ID} {
			if err := check(id, c.inPerson); err != nil {
				t.Errorf("launch rule set %v, in person %v: the claim of %s = %v, want no statement", c.rule != nil, c.inPerson, what, err)
			}
		}
		if err := check(inConfined.ID, c.inPerson); err == nil || !strings.Contains(err.Error(), "no such table") {
			t.Errorf("launch rule set %v, in person %v: the claim of a subsession spare whose parent started confined = %v, want the carry statement's error",
				c.rule != nil, c.inPerson, err)
		}
	}
	if err := check(root.ID, true); err == nil || !strings.Contains(err.Error(), "no such table") {
		t.Errorf("the claim of a root spare launched in person with a launch rule = %v, want the carry statement's error", err)
	}
	if calls != 0 {
		t.Errorf("the launch rule ran %d times, want none", calls)
	}
}

// TestLaunchCarriesOnlyWhereTheLevelUnderTheCapAnswers: a launch is carried
// only where the level that holds under the workspace's cap answers
// questions, at launch and in the rule the strip reads. A cap that still
// allows answering carries; a tree marked before a cap stays marked.
func TestLaunchCarriesOnlyWhereTheLevelUnderTheCapAnswers(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	db.SetCarryLaunch(db.LaunchRule(time.Now))
	capWith := func(w domain.WorkspaceID, m domain.MemberID, level Level, caps []GrantCapability) {
		t.Helper()
		writer := GrantWriter{By: m, Via: "cli"}
		var err error
		if level != "" {
			_, err = db.SetCeilingLevel(ctx, w, level, 0, writer)
		} else {
			_, err = db.SetCeiling(ctx, w, caps, 0, writer)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		what    string
		level   Level
		caps    []GrantCapability
		carried bool
	}{
		{"cap at Ask me everything", LevelAskEverything, nil, false},
		{"cap by capabilities without answering", "", []GrantCapability{CapObserve}, false},
		{"cap by capabilities that answers", "", Preset(LevelAnswerRoutine, db.StepsOn()), true},
		{"cap at Answer the routine", LevelAnswerRoutine, nil, true},
	} {
		w, m, _ := levelGrantMember(t, db)
		before := mustCreateRun(t, db, w.ID, m.ID, domain.RunRunning)
		capWith(w.ID, m.ID, c.level, c.caps)
		if holds, err := db.CarryRuleHolds(ctx, m.ID, w.ID); err != nil || holds != c.carried {
			t.Errorf("%s: rule holds = %v, %v; want %v", c.what, holds, err, c.carried)
		}
		launchOf(t, db, w.ID, m.ID, c.carried, c.what)
		mustMarked(t, db, before.ID, true, c.what+": marked before the cap")
	}

	w, m := mustCreateWorkspace(t, db), mustCreateMember(t, db)
	if _, err := db.SaveLevel(ctx, LevelChange{Member: m.ID, Level: LevelKeepMoving, StepsOn: db.StepsOn(), SourceRef: "settings",
		Writer: GrantWriter{By: m.ID, Via: "dashboard"}, FirstSave: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SetGrant(ctx, GrantChange{Member: m.ID, Workspace: w.ID, Capabilities: []GrantCapability{CapAnswerQuestions},
		Writer: GrantWriter{By: m.ID, Via: "cli"}}); err != nil {
		t.Fatal(err)
	}
	capWith(w.ID, m.ID, "", []GrantCapability{CapObserve})
	launchOf(t, db, w.ID, m.ID, false, "a grant set by hand under a cap without answering")
}
