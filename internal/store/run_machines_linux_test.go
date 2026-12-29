package store

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func machineRun(t *testing.T, db *DB, machine domain.HostID) domain.RunID {
	t.Helper()
	r := &domain.Run{WorkspaceID: mustCreateWorkspace(t, db).ID, MemberID: mustCreateMember(t, db).ID, Task: "t", Harness: "claude",
		Branch: "b", Mode: domain.LaunchTUI, Status: domain.RunQueued, ChosenMachine: machine}
	if err := db.CreateRun(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	return r.ID
}

// A session given to a joined machine is placed there and nowhere else,
// and moves to another machine only once a person removed the first.
func TestASessionIsPlacedOnlyOnTheMachineItWasGivenTo(t *testing.T) {
	t.Parallel()
	db := openDurableDB(t, templateDBPath(t))
	ctx := t.Context()
	for _, id := range []string{"host-a", "host-b"} {
		if err := joinHostRow(db, id); err != nil {
			t.Fatal(err)
		}
	}
	run := machineRun(t, db, "host-a")
	if row, err := db.GetRun(ctx, run); err != nil || row.ChosenMachine != "host-a" || row.Machine != "" {
		t.Fatalf("the session's row = %+v, %v; want host-a chosen and no VM anywhere", row, err)
	}
	if err := db.AssignRunToWorkers(ctx, run, workerNow); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ReserveWorkerGeneration(ctx, run, 0, workerNow); err != nil {
		t.Fatal(err)
	}
	for _, other := range []string{"host-b", "worker-a"} {
		if err := db.PlaceRunOnWorker(ctx, run, 1, other, workerNow); !errors.Is(err, ErrConflict) {
			t.Fatalf("a place on %s: %v; want ErrConflict", other, err)
		}
	}
	if err := db.PlaceRunOnWorker(ctx, run, 1, "host-a", workerNow); err != nil {
		t.Fatal(err)
	}
	if held, err := db.HostSessions(ctx); err != nil || len(held) != 1 || held["host-a"] != 1 {
		t.Fatalf("HostSessions = %v, %v; want one on host-a", held, err)
	}
	if err := db.MoveRunMachine(ctx, run, "host-a", "host-b", workerNow); !errors.Is(err, ErrConflict) {
		t.Fatalf("a move from a machine nobody removed: %v; want ErrConflict", err)
	}
	if err := db.RemoveHost(ctx, "host-a", "", workerNow); err != nil {
		t.Fatal(err)
	}
	if err := db.MoveRunMachine(ctx, run, "host-a", "host-b", workerNow); err != nil {
		t.Fatal(err)
	}
	if machine, err := db.PlacedMachine(ctx, run); err != nil || machine != "host-b" {
		t.Fatalf("PlacedMachine after the move = %q, %v; want host-b", machine, err)
	}
}

func TestWorkspaceMachineChoicesSurviveUpgrade(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "cloudfield.db")
	raw := openLegacy(t, path, 221)
	if _, err := raw.Exec(`
		INSERT INTO workspaces (id, name, created_at) VALUES ('w1', 'one', 1), ('w2', 'two', 1), ('w3', 'three', 1);
		INSERT INTO hosts (id, name, public_key, joined_at) VALUES ('host-a', 'rack', 'key', 1);
		INSERT INTO host_workspaces (host_id, workspace_id, allowed_by, created_at) VALUES ('host-a', 'w2', 'm1', 1);
		INSERT INTO audit (ts, member_id, via, method, target, workspace_id, code, security) VALUES
			(1, 'm1', 'dashboard', 'host.workspace.set', 'host-a', 'w1', 0, 1),
			(2, 'm2', 'dashboard', 'host.workspace.set', 'host-a', 'w1', 0, 1),
			(1, 'm1', 'dashboard', 'host.workspace.set', 'host-a', 'w2', 0, 1),
			(3, 'm1', 'dashboard', 'host.workspace.set', 'host-a', '', 0, 1),
			(4, 'm1', 'dashboard', 'host.workspace.set', 'host-a', 'deleted', 0, 1);
	`); err != nil {
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	db := openDurableDB(t, path)
	for ws, want := range map[domain.WorkspaceID]bool{"w1": false, "w2": true, "w3": true} {
		if got, err := db.MachineTakes(t.Context(), "host-a", ws, "m1"); err != nil || got != want {
			t.Errorf("MachineTakes after upgrade for %s = %v, %v; want %v", ws, got, err, want)
		}
	}
}

// A session from before there were choices has none after the upgrade.
func TestAnEarlierSessionIsGivenToNoMachine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cloudfield.db")
	raw := openLegacy(t, path, 221)
	if _, err := raw.Exec(`
		INSERT INTO members (id, display_name, color, role, created_at) VALUES ('m1', 'Ada', '#e6194b', 'admin', 1);
		INSERT INTO members (id, display_name, color, role, created_at) VALUES ('m2', 'Bea', '#e6194b', 'admin', 1);
		INSERT INTO members (id, display_name, color, role, created_at) VALUES ('m3', 'Cam', '#e6194b', 'admin', 1);
		INSERT INTO workspaces (id, name, created_at) VALUES ('w1', 'proj', 1);
		INSERT INTO hosts (id, name, public_key, joined_at) VALUES ('host-a', 'rack', 'key', 1);
		INSERT INTO host_members (host_id, member_id, created_at) VALUES ('host-a', 'm1', 1);
		INSERT INTO host_members (host_id, member_id, created_at) VALUES ('host-a', 'm2', 1);
		DELETE FROM host_members WHERE member_id = 'm2';
		INSERT INTO audit (ts, member_id, via, method, target, code, security) VALUES
			(1, 'm1', 'dashboard', 'host.member.set', 'host-a', 0, 1),
			(1, 'm2', 'dashboard', 'host.member.set', 'host-a', 0, 1),
			(2, 'm2', 'dashboard', 'host.member.set', 'host-a', 0, 1),
			(3, 'm3', 'dashboard', 'host.member.set', 'host-a', 1, 0);
		INSERT INTO runs (id, workspace_id, member_id, account_member_id, task, harness, mode, status, branch, worktree, created_at)
			VALUES ('run-held', 'w1', 'm1', 'm1', 'task', 'claude', 'tui', 'running', 'b', '', 1);
	`); err != nil {
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	db := openDurableDB(t, path)
	ctx := context.Background()
	if machine, err := db.PlacedMachine(ctx, "run-held"); err != nil || machine != "" {
		t.Fatalf("PlacedMachine of an earlier session = %q, %v; want this server", machine, err)
	}
	if takes, err := db.MachineTakes(ctx, "host-a", "w1", "m3"); err != nil || !takes {
		t.Fatalf("MachineTakes without a saved choice = %v, %v; want true", takes, err)
	}
	if takes, err := db.MachineTakes(ctx, "host-a", "w1", "m1", "m2"); err != nil || takes {
		t.Fatalf("MachineTakes after a withdrawal before upgrade = %v, %v; want false", takes, err)
	}
	if takes, err := db.MachineTakes(ctx, "host-a", "w1", "m1"); err != nil || !takes {
		t.Fatalf("MachineTakes for a member who allowed it before = %v, %v; want true", takes, err)
	}
}

func TestMachineNamesAreUnique(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := t.Context()
	first, second := mustJoinHost(t, db, testKey(t, "")), mustJoinHost(t, db, testKey(t, ""))
	name := func(id domain.HostID, name string) error {
		_, err := db.UpdateHost(ctx, id, domain.HostChange{Name: &name}, "", workerNow)
		return err
	}
	if err := name(first.ID, "rack"); err != nil {
		t.Fatal(err)
	}
	if err := name(first.ID, "Rack"); err != nil {
		t.Fatalf("a machine's own name in another case: %v", err)
	}
	if err := name(second.ID, "rack"); !errors.Is(err, ErrHostNameTaken) {
		t.Fatalf("a name another machine has: %v; want ErrHostNameTaken", err)
	}
	for _, bad := range []string{"", " rack", "a\nb", strings.Repeat("x", 65)} {
		if err := name(second.ID, bad); !errors.Is(err, ErrHostName) {
			t.Fatalf("the name %q: %v; want ErrHostName", bad, err)
		}
	}
	if err := db.RemoveHost(ctx, first.ID, "", workerNow); err != nil {
		t.Fatal(err)
	}
	if err := name(second.ID, "rack"); err != nil {
		t.Fatalf("the name of a removed machine: %v", err)
	}
	unnamed := domain.HostID("host-unnamed-wxyz")
	if _, err := db.db.Exec(`INSERT INTO hosts (id, name, public_key, joined_at) VALUES (?, '', 'k', 1)`, unnamed); err != nil {
		t.Fatal(err)
	}
	if err := db.SetHostHello(ctx, unnamed, "rack", "v1", 1, ""); err != nil {
		t.Fatal(err)
	}
	if h, err := db.GetHost(ctx, unnamed); err != nil || h.Name != "rack-wxyz" {
		t.Fatalf("a machine whose hostname is taken is named %+v, %v; want rack-wxyz", h, err)
	}
}

// A VM removed before it ever started leaves the session as it was before
// that VM's create: with nothing made, or with its last release to return
// from.
func TestAnUnstartedVMLeavesTheSessionAsItWas(t *testing.T) {
	t.Parallel()
	db := openDurableDB(t, templateDBPath(t))
	ctx := t.Context()
	run := workerRun(t, db, "")
	if err := db.AssignRunToWorkers(ctx, run, workerNow); err != nil {
		t.Fatal(err)
	}
	place := func(generation int64) {
		t.Helper()
		if _, err := db.ReserveWorkerGeneration(ctx, run, generation-1, workerNow); err != nil {
			t.Fatal(err)
		}
		if err := db.PlaceRunOnWorker(ctx, run, generation, "worker-a", workerNow); err != nil {
			t.Fatal(err)
		}
	}
	wantMade := func(want int64) {
		t.Helper()
		if made, err := db.WorkerGenerationMade(ctx, run); err != nil || made != want {
			t.Fatalf("WorkerGenerationMade = %d, %v; want %d", made, err, want)
		}
	}
	place(1)
	if err := db.UnplaceUnstartedRun(ctx, run, 1, "not-started", workerNow); err != nil {
		t.Fatal(err)
	}
	wantPlacement(t, db, run, WorkerPlacement{State: WorkerUnplaced, Generation: 1}, WorkersNone)
	wantMade(0)
	place(2)
	if err := db.BeginWorkerRelease(ctx, run, 2, workerNow); err != nil {
		t.Fatal(err)
	}
	src := WorkerReturn{Generation: 2, Worker: "worker-a", Operation: "end-1", Digest: [32]byte{1}, Wake: 1}
	if err := db.UnplaceReleasedRun(ctx, run, src, workerNow); err != nil {
		t.Fatal(err)
	}
	place(3)
	if err := db.UnplaceUnstartedRun(ctx, run, 3, "not-started", workerNow); err != nil {
		t.Fatal(err)
	}
	wantMade(2)
	if got, err := db.WorkerReturnOf(ctx, run); err != nil || got != src {
		t.Fatalf("WorkerReturnOf = %+v, %v; want %+v", got, err, src)
	}
}

// A session no machine made a VM of comes back to this server for good,
// once. One that had a VM never does.
func TestOnlyASessionWithNoVMComesBackToTheServer(t *testing.T) {
	t.Parallel()
	db := openDurableDB(t, templateDBPath(t))
	ctx := t.Context()
	if err := joinHostRow(db, "host-b"); err != nil {
		t.Fatal(err)
	}
	run := machineRun(t, db, "host-b")
	if err := db.AssignRunToWorkers(ctx, run, workerNow); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ReserveWorkerGeneration(ctx, run, 0, workerNow); err != nil {
		t.Fatal(err)
	}
	if err := db.ReturnRunToServer(ctx, run, workerNow); !errors.Is(err, ErrConflict) {
		t.Fatalf("a return while a VM may be made: %v; want ErrConflict", err)
	}
	if err := db.UnplaceRun(ctx, run, 1, "not-made", workerNow); err != nil {
		t.Fatal(err)
	}
	if err := db.ReturnRunToServer(ctx, run, workerNow); err != nil {
		t.Fatal(err)
	}
	row, err := db.GetRun(ctx, run)
	if err != nil || row.Machine != "" || row.ChosenMachine != "" || row.VMGeneration != 0 {
		t.Fatalf("the session's row = %+v, %v; want this server's", row, err)
	}
	if _, err = db.WorkerPlacement(ctx, run); !errors.Is(err, ErrNotFound) {
		t.Fatalf("WorkerPlacement = %v; want ErrNotFound", err)
	}
	made := machineRun(t, db, "host-b")
	if err = db.AssignRunToWorkers(ctx, made, workerNow); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ReserveWorkerGeneration(ctx, made, 0, workerNow); err != nil {
		t.Fatal(err)
	}
	if err = db.PlaceRunOnWorker(ctx, made, 1, "host-b", workerNow); err != nil {
		t.Fatal(err)
	}
	if err = db.UnplaceRun(ctx, made, 1, "test", workerNow); err != nil {
		t.Fatal(err)
	}
	if err = db.ReturnRunToServer(ctx, made, workerNow); !errors.Is(err, ErrConflict) {
		t.Fatalf("a return of a session that had a VM: %v; want ErrConflict", err)
	}
}

func TestConsoleRemovalAndPlacementExcludeOneAnother(t *testing.T) {
	for _, first := range []string{"placement", "removal"} {
		t.Run(first, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			path := templateDBPath(t)
			server, console := openDurableDB(t, path), openDurableDB(t, path)
			const host = "host-a"
			if err := joinHostRow(server, host); err != nil {
				t.Fatal(err)
			}
			run := machineRun(t, server, host)
			if err := server.AssignRunToWorkers(ctx, run, workerNow); err != nil {
				t.Fatal(err)
			}
			if held, err := console.HostSessions(ctx); err != nil || held[host] != 0 {
				t.Fatalf("initial count: %v, %v", held, err)
			}
			if first == "placement" {
				if _, err := server.ReserveWorkerGeneration(ctx, run, 0, workerNow); err != nil {
					t.Fatal(err)
				}
			}
			err := console.RemoveIdleHost(ctx, host, "", workerNow)
			if first == "removal" {
				if err != nil {
					t.Fatal(err)
				}
				if _, err = server.ReserveWorkerGeneration(ctx, run, 0, workerNow); !errors.Is(err, ErrConflict) {
					t.Fatalf("placement after removal: %v", err)
				}
				return
			}
			if !errors.Is(err, ErrConflict) {
				t.Errorf("removal during placement: %v", err)
			}
			if h, readErr := server.GetHost(ctx, host); readErr != nil || h.RemovedAt != nil {
				t.Errorf("host removed during placement or unreadable: %v", readErr)
			}
			if err = server.PlaceRunOnWorker(ctx, run, 1, host, workerNow); err != nil {
				t.Fatalf("finish placement: %v", err)
			}
		})
	}
}

// A member who launched last has their saved environment copied first.
func TestSavedEnvironmentsAreInTheOrderOfTheLastLaunch(t *testing.T) {
	t.Parallel()
	db := openDurableDB(t, templateDBPath(t))
	ctx := t.Context()
	ws := mustCreateWorkspace(t, db).ID
	member := func(image string, launched int) domain.MemberID {
		m := mustCreateMember(t, db)
		if err := db.UpdateMemberImage(ctx, m.ID, image); err != nil {
			t.Fatal(err)
		}
		if launched > 0 {
			r := &domain.Run{WorkspaceID: ws, MemberID: m.ID, Task: "t", Harness: "claude", Branch: "b", Mode: domain.LaunchTUI, Status: domain.RunQueued}
			if err := db.CreateRun(ctx, r); err != nil {
				t.Fatal(err)
			}
			if _, err := db.db.ExecContext(ctx, `UPDATE runs SET created_at = ? WHERE id = ?`, launched, r.ID); err != nil {
				t.Fatal(err)
			}
		}
		return m.ID
	}
	never := member("cloudfield/member-c:1", 0)
	earlier := member("cloudfield/member-a:1", 1000)
	last := member("cloudfield/member-b:1", 2000)
	member("", 3000)
	got, err := db.SavedEnvironments(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := []SavedEnvironment{{last, "cloudfield/member-b:1"}, {earlier, "cloudfield/member-a:1"}, {never, "cloudfield/member-c:1"}}
	if len(got) != len(want) {
		t.Fatalf("%d saved environments, want %d", len(got), len(want))
	}
	for i := range want {
		if *got[i] != want[i] {
			t.Errorf("environment %d = %+v, want %+v", i, *got[i], want[i])
		}
	}
}
