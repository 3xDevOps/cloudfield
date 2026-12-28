package store

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func TestAwakeSettingsRoundTrip(t *testing.T) {
	t.Parallel()
	d := openTestDB(t)
	ctx := t.Context()
	got, err := d.AwakeSettings(ctx)
	if err != nil || got != (domain.AwakeSettings{}) {
		t.Fatalf("settings on a new server = %+v, %v; want none set", got, err)
	}
	want := domain.AwakeSettings{
		MaxAwakeSessions: 4, MaxWaitingStarts: 12, StartWait: 90 * time.Minute, CPUFloor: 0.25, HostCPUReserve: 1.5,
		SessionSliceWeight: 300, MaxSpares: 4, StartBrakes: true,
	}
	if err = d.SetAwakeSettings(ctx, "", want); err != nil {
		t.Fatal(err)
	}
	if got, err = d.AwakeSettings(ctx); err != nil || got != want {
		t.Fatalf("settings read back = %+v, %v; want %+v", got, err, want)
	}
	if err = d.SetAwakeSettings(ctx, "mem-nobody", domain.AwakeSettings{}); !errors.Is(err, ErrConflict) {
		t.Fatalf("set by a member who is no super admin = %v; want it refused", err)
	}
	if got, err = d.AwakeSettings(ctx); err != nil || got != want {
		t.Fatalf("settings after the refused set = %+v, %v; want them kept", got, err)
	}
}

func TestCountBuildersCountsEachMemberWhoMayStartASessionOnce(t *testing.T) {
	t.Parallel()
	d := openTestDB(t)
	ctx := t.Context()
	n := 0
	member := func(role domain.Role, pending bool, grants ...domain.WorkspaceID) {
		t.Helper()
		n++
		m := &domain.Member{DisplayName: fmt.Sprint("m", n), PublicKey: testKey(t, fmt.Sprint("m", n, "@laptop")), Color: "#e6194b", Role: role, Pending: pending}
		if err := d.CreateMember(ctx, m); err != nil {
			t.Fatal(err)
		}
		for _, ws := range grants {
			if _, err := d.db.ExecContext(ctx, `INSERT INTO workspace_grants (workspace_id, member_id, granted_by, created_at) VALUES (?, ?, '', 1)`, ws, m.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
	count := func(want int, when string) {
		t.Helper()
		if got, err := d.CountBuilders(ctx); err != nil || got != want {
			t.Fatalf("builders %s = %d, %v; want %d", when, got, err, want)
		}
	}
	member(domain.RoleSuperAdmin, false)
	count(0, "on a server with no workspace")
	a, b := mustCreateWorkspace(t, d), mustCreateWorkspace(t, d)
	count(1, "with a super admin and a workspace")
	member(domain.RoleCollaborator, false, a.ID, b.ID)
	count(2, "with a collaborator who has access to two workspaces")
	member(domain.RoleCollaborator, false)
	member(domain.RoleViewer, false, a.ID)
	member(domain.RoleViewer, false, a.ID, b.ID)
	member(domain.RoleCollaborator, true, a.ID)
	count(2, "after a collaborator with no access, two viewers and a pending member")
}
