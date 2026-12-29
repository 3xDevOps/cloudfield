package grant

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

// TestLevelGrantPassesOnlyWhatAStepSwitchedOnHolds: a grant a level wrote
// while step 1 was on passes answer.questions only while a step switched
// on holds it, as after a restart with every step off; a grant set by
// capabilities passes either way.
func TestLevelGrantPassesOnlyWhatAStepSwitchedOnHolds(t *testing.T) {
	t.Parallel()
	db, err := storetest.Open(filepath.Join(t.TempDir(), "cloudfield.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()
	ws := &domain.Workspace{Name: "proj"}
	if err = db.CreateWorkspace(ctx, ws); err != nil {
		t.Fatal(err)
	}
	var members []domain.MemberID
	for _, name := range []string{"ada", "bob"} {
		m := &domain.Member{DisplayName: name, TailnetLogin: name + "@example.com", Color: "#e6194b", Role: domain.RoleCollaborator}
		if err = db.CreateMember(ctx, m); err != nil {
			t.Fatal(err)
		}
		if err = db.GrantWorkspace(ctx, ws.ID, m.ID, ""); err != nil {
			t.Fatal(err)
		}
		members = append(members, m.ID)
	}
	level, custom := members[0], members[1]
	saved, err := db.SaveLevel(ctx, store.LevelChange{Member: level, Level: store.LevelCarry, StepsOn: []int{1}, Accept: []int{1},
		SourceRef: "settings", Writer: store.GrantWriter{By: level, Via: "cli"}})
	if err != nil || saved.Level != store.LevelCarry || saved.Version != 1 {
		t.Fatalf("SaveLevel = %+v, %v; want carry v1", saved, err)
	}
	if _, err = db.SetGrant(ctx, store.GrantChange{Member: custom, Workspace: ws.ID,
		Capabilities: []store.GrantCapability{store.CapAnswerQuestions}, Writer: store.GrantWriter{By: custom, Via: "cli"}}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		db     *store.DB
		member domain.MemberID
		want   Kind
	}{
		{"level grant, step 1 on", db, level, Pass},
		{"level grant, every step off", db.WithStepsOn([]int{}), level, Rules},
		{"grant by capabilities, step 1 on", db, custom, Pass},
		{"grant by capabilities, every step off", db.WithStepsOn([]int{}), custom, Pass},
	} {
		a, aerr := tc.db.DelegateAuthority(ctx, tc.member, ws.ID)
		if aerr != nil {
			t.Fatal(aerr)
		}
		if got := Holds(a, ws.ID, store.CapAnswerQuestions, time.Now()); got.Kind != tc.want {
			t.Errorf("%s: Holds = %v (%s); want %v", tc.name, got.Kind, got.Reason, tc.want)
		}
		if got := Observes(a, time.Now()); got != (tc.want == Pass) {
			t.Errorf("%s: Observes = %v", tc.name, got)
		}
	}
}
