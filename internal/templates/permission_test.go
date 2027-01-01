package templates

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/secretstore"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

// A template's permission reaches its launches by hand and by schedule,
// a spelled-out default is the same template as none, and an unknown tier
// is refused.
func TestTemplatePermissionReachesEveryLaunch(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db, err := storetest.Open(filepath.Join(t.TempDir(), "cloudfield.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = db.Close() }()
	bus, err := events.NewInProc(ctx, nil)
	if err != nil {
		t.Fatalf("bus: %v", err)
	}
	defer func() { _ = bus.Close() }()
	m := &domain.Member{DisplayName: "Ada", PublicKey: testPublicKey, Color: "#e6194b", Role: domain.RoleSuperAdmin}
	if err = db.CreateMember(ctx, m); err != nil {
		t.Fatalf("create member: %v", err)
	}
	ws := &domain.Workspace{Name: "proj", Environment: domain.WorkspaceEnvironment{}, BaseBranch: domain.DefaultBaseBranch}
	if err = db.CreateWorkspace(ctx, ws); err != nil {
		t.Fatalf("create workspace: %v", err)
	}
	clock := &fakeClock{t: time.Date(2026, 8, 13, 2, 59, 0, 0, time.UTC)}
	runs := &recordingLauncher{}
	svc, err := New(Config{Store: storetest.Unscoped{DB: db}, Bus: bus, Runs: runs, Keys: secretstore.New(t.TempDir()), Interval: time.Hour, Now: clock.now})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	tpl := &store.Template{WorkspaceID: ws.ID, Name: "deploy", Task: "deploy", Harness: "claude"}
	if err = svc.Save(ctx, tpl); err != nil {
		t.Fatalf("save: %v", err)
	}
	plain := Version(tpl)
	tpl.Permission = domain.PermissionDefault
	if err = svc.Save(ctx, tpl); err != nil || Version(tpl) != plain {
		t.Fatalf("save with default = %v, version %s, want %s", err, Version(tpl), plain)
	}
	tpl.Permission = "admin"
	if err = svc.Save(ctx, tpl); !errors.Is(err, ErrInvalidDefinition) {
		t.Fatalf("save with an unknown tier = %v, want ErrInvalidDefinition", err)
	}
	tpl.Permission = domain.PermissionRoot
	if err = svc.Save(ctx, tpl); err != nil || Version(tpl) == plain {
		t.Fatalf("save with root = %v, version %s, want a new one", err, Version(tpl))
	}

	// A client older than tiers names none when it edits the task.
	old := &store.Template{WorkspaceID: ws.ID, Name: "deploy", Task: "deploy main", Harness: "claude"}
	if err = svc.Save(ctx, old); err != nil {
		t.Fatalf("save without a tier: %v", err)
	}

	if _, err = svc.Launch(ctx, ws.ID, "deploy", m.ID, nil, "", domain.LaunchOptions{}); err != nil {
		t.Fatalf("launch: %v", err)
	}
	if _, err = svc.SaveSchedule(ctx, ws.ID, "deploy", "0 3 * * *", m.ID, true); err != nil {
		t.Fatalf("schedule: %v", err)
	}
	clock.set(time.Date(2026, 8, 13, 3, 0, 0, 0, time.UTC))
	if err = svc.scan(ctx, true); err != nil {
		t.Fatalf("scan: %v", err)
	}
	old.Permission = domain.PermissionDefault
	if err = svc.Save(ctx, old); err != nil {
		t.Fatalf("save with default over root: %v", err)
	}
	if _, err = svc.Launch(ctx, ws.ID, "deploy", m.ID, nil, "", domain.LaunchOptions{}); err != nil {
		t.Fatalf("launch: %v", err)
	}
	if want := []domain.Permission{domain.PermissionRoot, domain.PermissionRoot, ""}; !slices.Equal(runs.tiers, want) {
		t.Fatalf("launched with %q, want %q", runs.tiers, want)
	}
}
