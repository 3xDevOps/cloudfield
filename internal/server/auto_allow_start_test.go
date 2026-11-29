package server

import (
	"database/sql"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// A right to steer taken while the server was down ends the choices it
// covered at the next start, on a closed session too, which can be
// reopened. A session the start cannot judge keeps neither the server down
// nor the sessions after it from being judged.
func TestStartEndsAChoiceWhoseChooserMayNoLongerSteer(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	cfg := Config{DataDir: root, Runtime: workspaceDeletionRuntime{}, StandardImage: "busybox:1.36"}
	s, err := New(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	ada := &domain.Member{DisplayName: "Ada", TailnetLogin: "ada@example.test", Role: domain.RoleSuperAdmin}
	bob := &domain.Member{DisplayName: "Bob", TailnetLogin: "bob@example.test", Role: domain.RoleCollaborator}
	for _, m := range []*domain.Member{ada, bob} {
		if err := s.db.CreateMember(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	ws := &domain.Workspace{Name: "w", BaseBranch: "main", OwnerID: ada.ID}
	if err := s.db.CreateWorkspace(ctx, ws); err != nil {
		t.Fatal(err)
	}
	if err := s.db.GrantWorkspace(ctx, ws.ID, bob.ID, ada.ID); err != nil {
		t.Fatal(err)
	}
	var runs []*domain.Run
	for range 2 {
		run := &domain.Run{WorkspaceID: ws.ID, MemberID: ada.ID, Task: "t", Harness: "codex", Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning}
		if err := s.db.CreateRun(ctx, run); err != nil {
			t.Fatal(err)
		}
		if err := s.db.SetRunAutoAllow(ctx, store.AutoAllowRow{RunID: run.ID, On: true, SetBy: bob.ID, SetAt: time.Now(),
			Source: domain.AutoAllowSourceCard, Client: domain.AutoAllowClientDashboard}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.UpdateRunStatus(ctx, run.ID, domain.RunInterrupted, "server stopped", "", nil, nil); err != nil {
			t.Fatal(err)
		}
		runs = append(runs, run)
	}
	bad, run := runs[0], runs[1]
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(StorePath(root))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.SetMemberRole(ctx, bob.ID, domain.RoleViewer, ""); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite", "file:"+StorePath(root))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`UPDATE runs SET fallback_order = 'not json' WHERE id = ?`, bad.ID); err != nil {
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}

	s, err = New(ctx, cfg)
	if err != nil {
		t.Fatalf("a start with a session it cannot read: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if a, err := s.db.RunAutoAllow(ctx, run.ID); err != nil || a.On || a.From != domain.AutoAllowSession || a.SetBy != bob.ID || a.Source != domain.AutoAllowSourceSteerLost {
		t.Fatalf("after a start with Bob a viewer: %+v, %v", a, err)
	}
}
