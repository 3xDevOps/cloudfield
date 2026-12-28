package store

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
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
		run := mustCreateRun(t, db, w.ID, m.ID, status)
		if err := db.SetRunCheckout(ctx, run.ID, "/old/checkout", "feature-"+string(run.ID)); err != nil {
			t.Fatal(err)
		}
		sessions = append(sessions, run)
	}
	at := time.Now().UTC().Add(-time.Hour)
	if err := db.SetRunSandboxReleased(ctx, sessions[0].ID, at); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := db.ReconcileRestore(ctx, t.TempDir()); err != nil {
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
			if after.Worktree != "" || after.Status != want || after.SandboxReleasedAt == nil || i == 0 && !after.SandboxReleasedAt.Equal(at) {
				t.Errorf("%s restored as %s, released %v", before.Status, after.Status, after.SandboxReleasedAt)
			}
		}
	}
}

func TestReconcileRestoreWaitsForEnrolledHosts(t *testing.T) {
	db := openTestDB(t)
	h := mustJoinHost(t, db, testKey(t, "worker"))
	if err := db.ReconcileRestore(t.Context(), t.TempDir()); err == nil || !strings.Contains(err.Error(), "worker reconciliation") {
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
	if err := db.ReconcileRestore(ctx, t.TempDir()); err == nil || !strings.Contains(err.Error(), "worker reconciliation") {
		t.Fatalf("restore with remote spare = %v", err)
	}
}

func TestRestoreLaunchState(t *testing.T) {
	db := openTestDB(t)
	ctx := t.Context()
	w, m := mustCreateWorkspace(t, db), mustCreateMember(t, db)
	extra := mustCreateWorkspace(t, db)
	target := t.TempDir()
	for _, tc := range []struct {
		mode                domain.LaunchMode
		branch, extraBranch string
		want                domain.RunStatus
	}{
		{domain.LaunchTUI, "", "lib", domain.RunInterrupted},
		{domain.LaunchTUI, "partial", "", domain.RunInterrupted},
		{domain.LaunchHeadless, "background", "lib", domain.RunInterrupted},
		{domain.LaunchTUI, "live", "lib", domain.RunNeedsAttention},
	} {
		run := &domain.Run{WorkspaceID: w.ID, MemberID: m.ID, Status: domain.RunRunning, Mode: tc.mode, Harness: "claude", Branch: tc.branch, Worktree: "/old/checkout"}
		if err := db.CreateRun(ctx, run); err != nil {
			t.Fatal(err)
		}
		if err := db.SetRunRepos(ctx, run.ID, []domain.RunRepo{{WorkspaceID: extra.ID, Name: "lib", Path: "/repos/lib", Worktree: "/old/lib", Branch: tc.extraBranch}}); err != nil {
			t.Fatal(err)
		}
		if err := db.ReconcileRestore(ctx, target); err != nil {
			t.Fatal(err)
		}
		got, err := db.GetRun(ctx, run.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status != tc.want || (got.FinishedAt != nil) != tc.want.Terminal() || got.Worktree != "" || len(got.Extras) != 1 || got.Extras[0].Worktree != filepath.Join(target, "checkouts", string(domain.RepoKey(run.ID, 1))) {
			t.Fatalf("restored %s: %+v", tc.branch, got)
		}
	}
}
