package carry_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/carry/carrytest"
	"github.com/cloudfield-ai/cloudfield/internal/carry/reason"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

type fixture struct {
	db       *store.DB
	svc      *carry.Service
	marks    *carrytest.Marks
	sink     *carrytest.Sink
	sessions *carrytest.Sessions
	merger   *carrytest.Merger
	ws       *domain.Workspace
	owner    *domain.Member
	other    *domain.Member
	now      time.Time
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	db, err := storetest.Open(filepath.Join(t.TempDir(), "cloudfield.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	f := &fixture{
		db: db, marks: &carrytest.Marks{}, sink: &carrytest.Sink{},
		merger: &carrytest.Merger{Result: "merged"}, now: time.Unix(1_800_000_000, 0),
	}
	f.ws = &domain.Workspace{Name: "app", Origin: "https://github.com/acme/app"}
	if err := db.CreateWorkspace(ctx, f.ws); err != nil {
		t.Fatal(err)
	}
	f.owner = f.member(t, "Ada", "ada@example.test")
	f.other = f.member(t, "Bob", "bob@example.test")
	f.sessions = &carrytest.Sessions{
		Read:  db.GetRun,
		Names: map[domain.MemberID]string{f.owner.ID: "Ada", f.other.ID: "Bob"},
	}
	f.svc = carry.NewService(db, f.marks, f.sink)
	f.svc.SetSessions(f.sessions)
	f.svc.SetMerger(f.merger)
	f.svc.SetNow(func() time.Time { return f.now })
	return f
}

func (f *fixture) member(t *testing.T, name, login string) *domain.Member {
	t.Helper()
	m := &domain.Member{DisplayName: name, TailnetLogin: login, Color: "#e6194b", Role: domain.RoleCollaborator}
	if err := f.db.CreateMember(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	return m
}

func (f *fixture) run(t *testing.T, owner domain.MemberID) *domain.Run {
	t.Helper()
	r := &domain.Run{
		WorkspaceID: f.ws.ID, MemberID: owner, HomeMemberID: owner, Task: "fix the login form",
		Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning, Branch: "fix-login-form",
	}
	if err := f.db.CreateRun(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	return r
}

// start records a sandbox start of run as the confinement decision does.
func (f *fixture) start(t *testing.T, run domain.RunID, sandbox string, confined bool, code reason.Reason) {
	t.Helper()
	f.now = f.now.Add(time.Minute)
	if err := f.db.RecordCarrySandbox(context.Background(), store.CarrySandbox{
		RunID: run, Sandbox: sandbox, Confined: confined, Reason: string(code), StartedAt: f.now,
	}); err != nil {
		t.Fatal(err)
	}
}

// confined is a carried run whose sandbox started confined.
func (f *fixture) confined(t *testing.T, owner domain.MemberID) *domain.Run {
	t.Helper()
	r := f.run(t, owner)
	f.marks.Mark(r.ID, true)
	f.start(t, r.ID, "sb-"+string(r.ID), true, "")
	return r
}

func person(m *domain.Member) carry.Caller {
	return carry.Caller{Member: m.ID, Device: "dev-laptop", Person: true}
}
