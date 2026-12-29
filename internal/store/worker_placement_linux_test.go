package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

var workerNow = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

// workerRun is a session with no VM yet, on machine.
func workerRun(t *testing.T, db *DB, machine string) domain.RunID {
	t.Helper()
	r := &domain.Run{WorkspaceID: mustCreateWorkspace(t, db).ID, MemberID: mustCreateMember(t, db).ID, Task: "t", Harness: "claude",
		Branch: "b", Mode: domain.LaunchTUI, Status: domain.RunQueued, Machine: machine}
	if err := db.CreateRun(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	return r.ID
}

func wantPlacement(t *testing.T, db *DB, run domain.RunID, want WorkerPlacement, machine string) {
	t.Helper()
	ctx := context.Background()
	got, err := db.WorkerPlacement(ctx, run)
	if err != nil || got != want {
		t.Fatalf("WorkerPlacement = %+v, %v; want %+v", got, err, want)
	}
	row, err := db.GetRun(ctx, run)
	if err != nil || row.Machine != machine || row.VMGeneration != want.Generation {
		t.Fatalf("the session's row is on %q at generation %d, %v; want %q at %d", row.Machine, row.VMGeneration, err, machine, want.Generation)
	}
}

func joinHostRow(db *DB, id string) error {
	_, err := db.db.Exec(`INSERT INTO hosts (id, name, public_key, joined_at, joined_addr) VALUES (?, ?, ?, 1, '')`, id, id, "key of "+id)
	return err
}

// A database that stopped at the schema before worker placements takes
// them at its next open: a session it already held is still this server's,
// with no placement, and goes on workers through the same writes as one
// made since.
func TestAnEarlierDatabaseTakesWorkerPlacements(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cloudfield.db")
	raw := openLegacy(t, path, 212)
	if _, err := raw.Exec(`
		INSERT INTO members (id, display_name, color, role, created_at) VALUES ('m1', 'Ada', '#e6194b', 'admin', 1);
		INSERT INTO workspaces (id, name, created_at) VALUES ('w1', 'proj', 1);
		INSERT INTO runs (id, workspace_id, member_id, account_member_id, task, harness, mode, status, branch, worktree, created_at)
			VALUES ('run-held', 'w1', 'm1', 'm1', 'task', 'claude', 'tui', 'queued', 'b', '', 1);
	`); err != nil {
		t.Fatalf("seed the earlier database: %v", err)
	}
	var tables int
	if err := raw.QueryRow(`SELECT count(*) FROM sqlite_master WHERE name IN ('worker_placements', 'worker_calls', 'worker_returns')`).Scan(&tables); err != nil || tables != 0 {
		t.Fatalf("the earlier database holds %d worker tables, %v; want none", tables, err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}

	db := openDurableDB(t, path)
	ctx := context.Background()
	const run = domain.RunID("run-held")
	row, err := db.GetRun(ctx, run)
	if err != nil {
		t.Fatal(err)
	}
	if row.Machine != "" || row.VMGeneration != 0 {
		t.Fatalf("the held session is on %q at generation %d; want this server's, with no VM", row.Machine, row.VMGeneration)
	}
	if _, err = db.WorkerPlacement(ctx, run); !errors.Is(err, ErrNotFound) {
		t.Fatalf("WorkerPlacement of the held session: %v; want ErrNotFound", err)
	}
	if err = db.AssignRunToWorkers(ctx, run, workerNow); err != nil {
		t.Fatal(err)
	}
	wantPlacement(t, db, run, WorkerPlacement{State: WorkerUnplaced}, WorkersNone)
	generation, err := db.ReserveWorkerGeneration(ctx, run, 0, workerNow)
	if err != nil || generation != 1 {
		t.Fatalf("ReserveWorkerGeneration = %d, %v; want 1", generation, err)
	}
	if err = db.PlaceRunOnWorker(ctx, run, 1, "worker-a", workerNow); err != nil {
		t.Fatal(err)
	}
	wantPlacement(t, db, run, WorkerPlacement{State: WorkerPlaced, Worker: "worker-a", Generation: 1}, "worker-a")
	if made, madeErr := db.WorkerGenerationMade(ctx, run); madeErr != nil || made != 1 {
		t.Fatalf("WorkerGenerationMade = %d, %v; want 1", made, madeErr)
	}
	fresh := workerRun(t, db, "")
	if err = db.AssignRunToWorkers(ctx, fresh, workerNow); err != nil {
		t.Fatal(err)
	}
	wantPlacement(t, db, fresh, WorkerPlacement{State: WorkerUnplaced}, WorkersNone)
}

// A session on workers is never on this server: its row names its worker
// while one holds its VM and WorkersNone while none does, through a
// reserve, a place, a release and the next reserve. Each write is refused
// for a session that is not where the write expects it.
func TestASessionOnWorkersKeepsItsPlacementByGeneration(t *testing.T) {
	t.Parallel()
	db := openDurableDB(t, templateDBPath(t))
	ctx := context.Background()
	run := workerRun(t, db, "")
	if _, err := db.WorkerPlacement(ctx, run); !errors.Is(err, ErrNotFound) {
		t.Fatalf("WorkerPlacement of a session of this server: %v; want ErrNotFound", err)
	}
	if err := db.AssignRunToWorkers(ctx, run, workerNow); err != nil {
		t.Fatal(err)
	}
	wantPlacement(t, db, run, WorkerPlacement{State: WorkerUnplaced}, WorkersNone)
	if err := db.AssignRunToWorkers(ctx, run, workerNow); !errors.Is(err, ErrConflict) {
		t.Fatalf("a second assign: %v; want ErrConflict", err)
	}
	if err := db.PlaceRunOnWorker(ctx, run, 0, "worker-a", workerNow); !errors.Is(err, ErrConflict) {
		t.Fatalf("a place with no generation reserved: %v; want ErrConflict", err)
	}

	generation, err := db.ReserveWorkerGeneration(ctx, run, 0, workerNow)
	if err != nil || generation != 1 {
		t.Fatalf("ReserveWorkerGeneration = %d, %v; want 1", generation, err)
	}
	wantPlacement(t, db, run, WorkerPlacement{State: WorkerPlacing, Generation: 1}, WorkersNone)
	if _, err = db.ReserveWorkerGeneration(ctx, run, 0, workerNow); !errors.Is(err, ErrConflict) {
		t.Fatalf("a second reserve from generation 0: %v; want ErrConflict", err)
	}
	if _, err = db.ReserveWorkerGeneration(ctx, run, 1, workerNow); !errors.Is(err, ErrConflict) {
		t.Fatalf("a reserve of a session that is placing: %v; want ErrConflict", err)
	}
	if err = db.BeginWorkerRelease(ctx, run, 1, workerNow); !errors.Is(err, ErrConflict) {
		t.Fatalf("a release of a session that is placing: %v; want ErrConflict", err)
	}

	if made, madeErr := db.WorkerGenerationMade(ctx, run); madeErr != nil || made != 0 {
		t.Fatalf("WorkerGenerationMade before any worker made a VM = %d, %v; want 0", made, madeErr)
	}
	if err = db.PlaceRunOnWorker(ctx, run, 1, "worker-a", workerNow); err != nil {
		t.Fatal(err)
	}
	placed := WorkerPlacement{State: WorkerPlaced, Worker: "worker-a", Generation: 1}
	wantPlacement(t, db, run, placed, "worker-a")
	if err = db.PlaceRunOnWorker(ctx, run, 1, "worker-a", workerNow); err != nil {
		t.Fatalf("the same place again: %v", err)
	}
	if err = db.PlaceRunOnWorker(ctx, run, 1, "worker-b", workerNow); !errors.Is(err, ErrConflict) {
		t.Fatalf("a place on another worker: %v; want ErrConflict", err)
	}
	wantPlacement(t, db, run, placed, "worker-a")
	listed, err := db.WorkerPlacements(ctx)
	if err != nil || len(listed) != 1 || listed[run] != placed {
		t.Fatalf("WorkerPlacements = %+v, %v; want the one placed session", listed, err)
	}

	if err = db.BeginWorkerRelease(ctx, run, 2, workerNow); !errors.Is(err, ErrConflict) {
		t.Fatalf("a release of another generation: %v; want ErrConflict", err)
	}
	for range 2 {
		if err = db.BeginWorkerRelease(ctx, run, 1, workerNow); err != nil {
			t.Fatal(err)
		}
	}
	wantPlacement(t, db, run, WorkerPlacement{State: WorkerReleasing, Worker: "worker-a", Generation: 1}, "worker-a")
	if err = db.CancelWorkerRelease(ctx, run, 2, workerNow); !errors.Is(err, ErrConflict) {
		t.Fatalf("a cancel of another generation's release: %v; want ErrConflict", err)
	}
	if err = db.CancelWorkerRelease(ctx, run, 1, workerNow); err != nil {
		t.Fatal(err)
	}
	wantPlacement(t, db, run, placed, "worker-a")
	if err = db.CancelWorkerRelease(ctx, run, 1, workerNow); !errors.Is(err, ErrConflict) {
		t.Fatalf("a cancel with no release begun: %v; want ErrConflict", err)
	}
	if err = db.BeginWorkerRelease(ctx, run, 1, workerNow); err != nil {
		t.Fatal(err)
	}
	if err = db.UnplaceRun(ctx, run, 2, "released", workerNow); !errors.Is(err, ErrConflict) {
		t.Fatalf("an unplace of another generation: %v; want ErrConflict", err)
	}
	if err = db.UnplaceRun(ctx, run, 1, "released", workerNow); err != nil {
		t.Fatal(err)
	}
	wantPlacement(t, db, run, WorkerPlacement{State: WorkerUnplaced, Generation: 1}, WorkersNone)
	if listed, err = db.WorkerPlacements(ctx); err != nil || len(listed) != 0 {
		t.Fatalf("WorkerPlacements = %+v, %v; want none once unplaced", listed, err)
	}
	if err = db.UnplaceRun(ctx, run, 1, "released", workerNow); !errors.Is(err, ErrConflict) {
		t.Fatalf("a second unplace: %v; want ErrConflict", err)
	}
	if generation, err = db.ReserveWorkerGeneration(ctx, run, 1, workerNow); err != nil || generation != 2 {
		t.Fatalf("the next reserve = %d, %v; want 2", generation, err)
	}
	if made, madeErr := db.WorkerGenerationMade(ctx, run); madeErr != nil || made != 1 {
		t.Fatalf("WorkerGenerationMade after a release and a reserve = %d, %v; want 1", made, madeErr)
	}
}

// Only a session that never had a VM goes to workers, and only on a
// database that syncs each commit.
func TestOnlyASessionWithNoVMIsAssignedToWorkers(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openDurableDB(t, templateDBPath(t))
	if err := db.AssignRunToWorkers(ctx, workerRun(t, db, "host-a"), workerNow); !errors.Is(err, ErrConflict) {
		t.Fatalf("assign of a session on a machine: %v; want ErrConflict", err)
	}
	if err := db.AssignRunToWorkers(ctx, "run-none", workerNow); !errors.Is(err, ErrNotFound) {
		t.Fatalf("assign of no session: %v; want ErrNotFound", err)
	}

	loose, err := Open(templateDBPath(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = loose.Close() })
	run := workerRun(t, loose, "")
	if err = loose.AssignRunToWorkers(ctx, run, workerNow); err == nil {
		t.Fatal("a database that does not sync each commit assigned a session to workers")
	}
	if row, readErr := loose.GetRun(ctx, run); readErr != nil || row.Machine != "" {
		t.Fatalf("the refused session's row is on %q, %v; want this server", row.Machine, readErr)
	}
}

// A worker's name in a session's row never reads as a joined machine: a
// session is not placed on a name a joined machine has as its ID, and no
// machine joins under a name such a session holds, or under WorkersNone.
func TestAWorkersNameIsNoJoinedMachine(t *testing.T) {
	t.Parallel()
	db := openDurableDB(t, templateDBPath(t))
	ctx := context.Background()
	if err := joinHostRow(db, "host-aaaaaaaaaa"); err != nil {
		t.Fatal(err)
	}
	run := workerRun(t, db, "")
	if err := db.AssignRunToWorkers(ctx, run, workerNow); err != nil {
		t.Fatal(err)
	}
	if err := joinHostRow(db, WorkersNone); err == nil {
		t.Fatalf("a machine joined as %q", WorkersNone)
	}
	if _, err := db.ReserveWorkerGeneration(ctx, run, 0, workerNow); err != nil {
		t.Fatal(err)
	}
	if err := db.PlaceRunOnWorker(ctx, run, 1, "host-aaaaaaaaaa", workerNow); !errors.Is(err, ErrConflict) {
		t.Fatalf("a place on a joined machine's ID: %v; want ErrConflict", err)
	}
	wantPlacement(t, db, run, WorkerPlacement{State: WorkerPlacing, Generation: 1}, WorkersNone)
	if err := db.PlaceRunOnWorker(ctx, run, 1, "worker-a", workerNow); err != nil {
		t.Fatal(err)
	}
	if err := joinHostRow(db, "worker-a"); err == nil {
		t.Fatal("a machine joined under the name of a worker that holds a session")
	}
	if err := joinHostRow(db, "worker-b"); err != nil {
		t.Fatalf("a machine joined under a name no session holds: %v", err)
	}
}

// The calls on a placed generation are numbered from 4, after the three
// of its create. A call with no answer is given again, and no other
// leaves before it is answered.
func TestWorkerCallsAreNumberedAfterTheCreate(t *testing.T) {
	t.Parallel()
	db := openDurableDB(t, templateDBPath(t))
	ctx := context.Background()
	run := workerRun(t, db, "")
	if err := db.AssignRunToWorkers(ctx, run, workerNow); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ReserveWorkerGeneration(ctx, run, 0, workerNow); err != nil {
		t.Fatal(err)
	}
	if _, err := db.NextWorkerCall(ctx, run, 1, 3, "pause", workerNow); !errors.Is(err, ErrConflict) {
		t.Fatalf("a call on a session that is placing: %v; want ErrConflict", err)
	}
	if err := db.PlaceRunOnWorker(ctx, run, 1, "worker-a", workerNow); err != nil {
		t.Fatal(err)
	}
	if _, err := db.NextWorkerCall(ctx, run, 2, 3, "pause", workerNow); !errors.Is(err, ErrConflict) {
		t.Fatalf("a call on another generation: %v; want ErrConflict", err)
	}
	if n, err := db.WorkerCallCount(ctx, run, 1); err != nil || n != 0 {
		t.Fatalf("WorkerCallCount = %d, %v; want 0", n, err)
	}

	pause, err := db.NextWorkerCall(ctx, run, 1, 3, "pause", workerNow)
	if err != nil || pause.Seq != 4 || pause.Op != "pause" || pause.ID == "" {
		t.Fatalf("the first call = %+v, %v; want a pause numbered 4", pause, err)
	}
	again, err := db.NextWorkerCall(ctx, run, 1, 3, "pause", workerNow)
	if err != nil || again != pause {
		t.Fatalf("the unanswered call again = %+v, %v; want %+v", again, err, pause)
	}
	if _, err = db.NextWorkerCall(ctx, run, 1, 3, "resume", workerNow); !errors.Is(err, ErrConflict) {
		t.Fatalf("another call before the answer: %v; want ErrConflict", err)
	}
	open, err := db.WorkerCallOpen(ctx, run, 1)
	if err != nil || !open {
		t.Fatalf("WorkerCallOpen before the answer = %v, %v; want true", open, err)
	}
	if err = db.AnswerWorkerCall(ctx, pause.ID, HostOpDone, "", workerNow); err != nil {
		t.Fatal(err)
	}
	if open, err = db.WorkerCallOpen(ctx, run, 1); err != nil || open {
		t.Fatalf("WorkerCallOpen after the answer = %v, %v; want false", open, err)
	}
	if err = db.AnswerWorkerCall(ctx, pause.ID, HostOpFailed, "late", workerNow); !errors.Is(err, ErrConflict) {
		t.Fatalf("a second answer: %v; want ErrConflict", err)
	}
	resume, err := db.NextWorkerCall(ctx, run, 1, 3, "resume", workerNow)
	if err != nil || resume.Seq != 5 || resume.ID == pause.ID {
		t.Fatalf("the next call = %+v, %v; want a new call numbered 5", resume, err)
	}
	n, err := db.WorkerCallCount(ctx, run, 1)
	if err != nil || n != 2 {
		t.Fatalf("WorkerCallCount = %d, %v; want 2", n, err)
	}
}

// A confirmed release unplaces the session and keeps what its next VM is
// made from in the same write. That source outlives the next reserve and
// a create that made nothing, and a handover counts as a generation made.
func TestAReleasedSessionKeepsWhatItReturnsFrom(t *testing.T) {
	t.Parallel()
	db := openDurableDB(t, templateDBPath(t))
	ctx := context.Background()
	run := workerRun(t, db, "")
	if err := db.AssignRunToWorkers(ctx, run, workerNow); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ReserveWorkerGeneration(ctx, run, 0, workerNow); err != nil {
		t.Fatal(err)
	}
	if err := db.PlaceRunOnWorker(ctx, run, 1, "worker-a", workerNow); err != nil {
		t.Fatal(err)
	}
	src := WorkerReturn{Generation: 1, Worker: "worker-a", Operation: "release-1", Digest: [32]byte{7}, Wake: 3}
	if err := db.UnplaceReleasedRun(ctx, run, src, workerNow); !errors.Is(err, ErrConflict) {
		t.Fatalf("a released unplace of a session that is placed: %v; want ErrConflict", err)
	}
	if _, err := db.WorkerReturnOf(ctx, run); !errors.Is(err, ErrNotFound) {
		t.Fatalf("WorkerReturnOf before a confirmed release: %v; want ErrNotFound", err)
	}
	if err := db.BeginWorkerRelease(ctx, run, 1, workerNow); err != nil {
		t.Fatal(err)
	}
	other := src
	other.Worker = "worker-b"
	if err := db.UnplaceReleasedRun(ctx, run, other, workerNow); !errors.Is(err, ErrConflict) {
		t.Fatalf("a released unplace naming another worker: %v; want ErrConflict", err)
	}
	if err := db.UnplaceReleasedRun(ctx, run, WorkerReturn{Generation: 1, Worker: "worker-a"}, workerNow); err == nil {
		t.Fatal("a released unplace with no operation was kept")
	}
	if err := db.UnplaceReleasedRun(ctx, run, src, workerNow); err != nil {
		t.Fatal(err)
	}
	wantPlacement(t, db, run, WorkerPlacement{State: WorkerUnplaced, Generation: 1}, WorkersNone)

	if _, err := db.ReserveWorkerGeneration(ctx, run, 1, workerNow); err != nil {
		t.Fatal(err)
	}
	if err := db.UnplaceRun(ctx, run, 2, "not-made", workerNow); err != nil {
		t.Fatal(err)
	}
	got, err := db.WorkerReturnOf(ctx, run)
	if err != nil || got != src {
		t.Fatalf("WorkerReturnOf after a reserve and a create that made nothing = %+v, %v; want %+v", got, err, src)
	}
	made, err := db.WorkerGenerationMade(ctx, run)
	if err != nil || made != 1 {
		t.Fatalf("WorkerGenerationMade = %d, %v; want 1", made, err)
	}
}

// A handover of a session on workers is a generation a worker made.
func TestAHandoverCountsAsAGenerationMade(t *testing.T) {
	t.Parallel()
	db := openDurableDB(t, templateDBPath(t))
	ctx := context.Background()
	run := workerRun(t, db, "")
	if err := db.AssignRunToWorkers(ctx, run, workerNow); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ReserveWorkerGeneration(ctx, run, 0, workerNow); err != nil {
		t.Fatal(err)
	}
	if err := db.PlaceRunOnWorker(ctx, run, 1, "host-a", workerNow); err != nil {
		t.Fatal(err)
	}
	if err := db.HandOverRun(ctx, handoverOf(run)); err != nil {
		t.Fatal(err)
	}
	wantPlacement(t, db, run, WorkerPlacement{State: WorkerPlaced, Worker: "host-b", Generation: 2}, "host-b")
	if made, err := db.WorkerGenerationMade(ctx, run); err != nil || made != 2 {
		t.Fatalf("WorkerGenerationMade after a handover = %d, %v; want 2", made, err)
	}
	if _, err := db.LastRunHandover(ctx, "run-none"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("LastRunHandover of no session: %v; want ErrNotFound", err)
	}
	if last, err := db.LastRunHandover(ctx, run); err != nil || !last.same(handoverOf(run)) {
		t.Fatalf("LastRunHandover = %+v, %v; want the recorded handover", last, err)
	}
}
