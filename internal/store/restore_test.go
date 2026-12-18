package store

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

func TestControllerEpoch(t *testing.T) {
	dir := t.TempDir()
	if epoch, err := ControllerEpoch(dir); epoch != 0 || err != nil {
		t.Fatalf("initial epoch = %d, %v", epoch, err)
	}
	file := filepath.Join(dir, "controller-epoch")
	for _, value := range []string{"", "0\n", "1", "3\n4\n", "18446744073709551616\n", "42\n"} {
		if err := os.WriteFile(file, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
		epoch, err := ControllerEpoch(dir)
		if value == "42\n" {
			if epoch != 42 || err != nil {
				t.Fatalf("epoch = %d, %v", epoch, err)
			}
		} else if err == nil {
			t.Errorf("accepted %q", value)
		}
	}
}

func TestReconcileRestore(t *testing.T) {
	db := openTestDB(t)
	ctx := t.Context()
	w, m := mustCreateWorkspace(t, db), mustCreateMember(t, db)
	var sessions []*domain.Run
	for _, status := range domain.AllRunStatuses {
		sessions = append(sessions, mustCreateRun(t, db, w.ID, m.ID, status))
	}
	at := time.Now().UTC().Add(-time.Hour)
	if err := db.SetRunSandboxReleased(ctx, sessions[0].ID, at); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := db.ReconcileRestore(ctx); err != nil {
			t.Fatal(err)
		}
		for i, before := range sessions {
			after, err := db.GetRun(ctx, before.ID)
			if err != nil {
				t.Fatal(err)
			}
			want := domain.RunNeedsAttention
			if before.Status.Terminal() {
				want = before.Status
			}
			if after.Status != want || after.SandboxReleasedAt == nil || i == 0 && !after.SandboxReleasedAt.Equal(at) {
				t.Errorf("%s restored as %s, released %v", before.Status, after.Status, after.SandboxReleasedAt)
			}
		}
	}
}

func TestReconcileRestoreWaitsForEnrolledHosts(t *testing.T) {
	db := openTestDB(t)
	h := mustJoinHost(t, db, testKey(t, "worker"))
	if err := db.ReconcileRestore(t.Context()); err == nil || !strings.Contains(err.Error(), "worker reconciliation") {
		t.Fatalf("restore = %v", err)
	}
	if got, err := db.GetHost(t.Context(), h.ID); err != nil || got.LostAt != nil || got.RemovedAt != nil {
		t.Fatalf("host changed: %v, %v", got, err)
	}
}

func TestReconcileRestoreWaitsForRemoteSpare(t *testing.T) {
	db := openTestDB(t)
	ctx := t.Context()
	spare := &domain.Run{
		WorkspaceID: mustCreateWorkspace(t, db).ID, MemberID: mustCreateMember(t, db).ID,
		Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunQueued, Spare: true, Machine: "host-a",
	}
	if err := db.CreateRun(ctx, spare); err != nil {
		t.Fatal(err)
	}
	if err := db.ReconcileRestore(ctx); err == nil || !strings.Contains(err.Error(), "worker reconciliation") {
		t.Fatalf("restore with remote spare = %v", err)
	}
}
