package store

import (
	"context"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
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
	r := &domain.Run{WorkspaceID: w, MemberID: m, Task: what, Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning}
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
	db.SetCarryLaunch(LaunchRule(time.Now))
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
	db.SetCarryLaunch(LaunchRule(time.Now))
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
	db.SetCarryLaunch(LaunchRule(func() time.Time { return now }))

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
