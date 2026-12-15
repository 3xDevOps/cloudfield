package scheduler

import (
	"slices"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/store/storetest"
)

// TestAnOrdinarySessionReadsNoCarryWithTheConfiner: with the server's
// carry wiring, the real Confiner and a tree another member carried, an
// ordinary session's launch, status writes and title write call no carry
// method of the store after the Confiner's load.
func TestAnOrdinarySessionReadsNoCarryWithTheConfiner(t *testing.T) {
	t.Parallel()
	var counted *carryCounted
	e := newTestEnv(t, func(cfg *Config) {
		counted = &carryCounted{Unscoped: cfg.Store.(storetest.Unscoped)}
		cfg.Store = counted
	})
	ctx := t.Context()
	cy := &domain.Member{DisplayName: "Cy", PublicKey: testPublicKey(t), Color: "#3cb44b", Role: domain.RoleCollaborator}
	if err := e.db.CreateMember(ctx, cy); err != nil {
		t.Fatal(err)
	}
	carried := &domain.Run{WorkspaceID: e.ws.ID, MemberID: cy.ID, AccountMemberID: cy.ID, Task: "t", Harness: "claude",
		Mode: domain.LaunchTUI, Status: domain.RunCompleted}
	if err := e.db.CreateRun(ctx, carried); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.SetCarriedTree(ctx, store.CarryWrite{Member: cy.ID, Run: carried.ID, To: store.CarriedCarried,
		Source: store.CarrySourcePerson, Device: "dev-test", At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	svc := carry.NewService(counted, carry.NoMarks{}, nil)
	svc.SetSessions(e.sched.CarrySessions())
	svc.SetStarter(e.sched)
	e.sched.SetCarryStarts(svc)
	confiner := carry.NewConfiner(svc, counted, noLFS{}, noForge{}, noCI{})
	if err := confiner.Load(ctx); err != nil {
		t.Fatal(err)
	}
	e.sched.SetConfiner(confiner)
	loaded := len(counted.called())

	run, _ := e.launchFake(t, "fix it")
	waitFor(t, "the session running", func() bool {
		row, err := e.db.GetRun(ctx, run.ID)
		return err == nil && row.Status == domain.RunRunning
	})
	e.sched.SetRunTitle(run.ID, "an agent's title")
	e.sched.flushRunTitle(run.ID)
	waitFor(t, "the title written", func() bool {
		row, err := e.db.GetRun(ctx, run.ID)
		return err == nil && row.Title == "an agent's title"
	})
	if calls := counted.called()[loaded:]; len(calls) != 0 {
		t.Fatalf("an ordinary session called the store for %v, want no carry method", slices.Compact(calls))
	}
}
