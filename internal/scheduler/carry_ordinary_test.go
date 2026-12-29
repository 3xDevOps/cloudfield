package scheduler

import (
	"database/sql"
	"net/url"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

// TestAnOrdinarySessionReadsNoCarryWithTheConfiner: with the server's
// carry wiring, the real Confiner over the store's marks and a tree
// another member carried, an ordinary session's launch, status writes,
// title write, Confiner.Wanted and memory refusal check call no carry
// method of the store after the Confiner's load but the refusal check's
// own WroteCarried, and run no statement on the carry tables or
// runs.carried_writer, which this test renames.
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
	svc := carry.NewService(counted, counted, nil)
	svc.SetSessions(e.sched.CarrySessions())
	svc.SetStarter(e.sched)
	e.sched.SetCarryStarts(svc)
	confiner := carry.NewConfiner(svc, counted, noLFS{}, noForge{}, noCI{})
	if err := confiner.Load(ctx); err != nil {
		t.Fatal(err)
	}
	e.sched.SetConfiner(confiner)
	loaded := len(counted.called())

	// The scheduler writes in the background meanwhile; the renames wait for
	// its writes as the store's own connections do.
	raw, oerr := sql.Open("sqlite", "file:"+url.PathEscape(filepath.Join(filepath.Dir(e.cfg.StateDir), "cloudfield.db"))+"?_pragma=busy_timeout(5000)")
	if oerr != nil {
		t.Fatal(oerr)
	}
	defer func() { _ = raw.Close() }()
	for _, stmt := range []string{
		`ALTER TABLE carried_trees RENAME TO hidden_carried_trees`,
		`ALTER TABLE carry_sandboxes RENAME TO hidden_carry_sandboxes`,
		`ALTER TABLE runs RENAME COLUMN carried_writer TO hidden_carried_writer`,
	} {
		if _, xerr := raw.ExecContext(ctx, stmt); xerr != nil {
			t.Fatal(xerr)
		}
	}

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
	if wanted, werr := confiner.Wanted(ctx, run); werr != nil || wanted {
		t.Fatalf("Confiner.Wanted of an ordinary session = %v, %v; want false with no carry statement", wanted, werr)
	}
	if refused, rerr := svc.RefuseMemory(ctx, run.ID, "memory.add"); rerr != nil || refused != "" {
		t.Fatalf("memory refusal of an ordinary session = %q, %v; want none with no carry statement", refused, rerr)
	}
	if calls := counted.called()[loaded:]; !slices.Equal(calls, []string{"WroteCarried"}) {
		t.Fatalf("an ordinary session called the store for %v, want only the refusal check's WroteCarried", slices.Compact(calls))
	}
}
