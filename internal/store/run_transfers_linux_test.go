package store

import (
	"encoding/json"
	"errors"
	"testing"
)

// A session is this server's again only once a person removed its machine,
// and then nothing of its placement is left.
func TestASessionLeavesARemovedMachineWhole(t *testing.T) {
	t.Parallel()
	db := openDurableDB(t, templateDBPath(t))
	ctx := t.Context()
	if err := joinHostRow(db, "host-a"); err != nil {
		t.Fatal(err)
	}
	run := machineRun(t, db, "host-a")
	if err := db.AssignRunToWorkers(ctx, run, workerNow); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ReserveWorkerGeneration(ctx, run, 0, workerNow); err != nil {
		t.Fatal(err)
	}
	if err := db.PlaceRunOnWorker(ctx, run, 1, "host-a", workerNow); err != nil {
		t.Fatal(err)
	}
	leave := func(generation int64) error {
		return db.BeginRunTransfer(ctx, RunTransfer{Run: run, Machine: "host-a", Generation: generation, Work: json.RawMessage(`{"save":"x"}`)}, false, workerNow)
	}
	if err := leave(1); !errors.Is(err, ErrConflict) {
		t.Fatalf("it left a machine nobody removed: %v; want ErrConflict", err)
	}
	if p, err := db.WorkerPlacement(ctx, run); err != nil || p.Worker != "host-a" || p.State != WorkerPlaced {
		t.Fatalf("after the refusal it is %+v, %v", p, err)
	}
	// An image of an earlier checkout is not restored over the saved work.
	if _, err := db.db.ExecContext(ctx, `INSERT INTO parked_checkouts (run_id, checkout, manifest, park, selected) VALUES (?, ?, ?, '{}', 1)`, run, run, make([]byte, 32)); err != nil {
		t.Fatal(err)
	}
	if err := db.RemoveHost(ctx, "host-a", "", workerNow); err != nil {
		t.Fatal(err)
	}
	if err := leave(2); !errors.Is(err, ErrConflict) {
		t.Fatalf("a move from another generation: %v; want ErrConflict", err)
	}
	if err := leave(1); err != nil {
		t.Fatal(err)
	}
	if err := leave(1); !errors.Is(err, ErrConflict) {
		t.Fatalf("a second move: %v; want ErrConflict", err)
	}
	row, err := db.GetRun(ctx, run)
	if err != nil || row.Machine != "" || row.ChosenMachine != "" || row.VMGeneration != 1 {
		t.Fatalf("it is %+v, %v; want it here, at the generation it had", row, err)
	}
	if _, err = db.WorkerPlacement(ctx, run); !errors.Is(err, ErrNotFound) {
		t.Fatalf("its placement: %v; want none", err)
	}
	if parks, parkErr := db.SelectedParks(ctx, run); parkErr != nil || len(parks) != 0 {
		t.Fatalf("the parked checkouts to restore are %+v, %v; want none", parks, parkErr)
	}
	if leaving, listErr := db.UnpublishedRunTransfers(ctx); listErr != nil || leaving[run] != TransferLeaving {
		t.Fatalf("the moves under way are %v, %v", leaving, listErr)
	}
	if err = db.SetRunTransferStage(ctx, run, TransferRestoring, TransferDone, nil, workerNow); !errors.Is(err, ErrConflict) {
		t.Fatalf("a stage was left out: %v", err)
	}
	if err = db.SetRunTransferStage(ctx, run, TransferLeaving, TransferPublishing, json.RawMessage(`{"save":"x"}`), workerNow); err != nil {
		t.Fatal(err)
	}
	if got, readErr := db.RunTransfer(ctx, run); readErr != nil || got.Stage != TransferPublishing || got.Generation != 1 || string(got.Work) != `{"save":"x"}` {
		t.Fatalf("the move is %+v, %v", got, readErr)
	}
	work := json.RawMessage(`{"save":"x","beside":"private/HEAD"}`)
	if err = db.SetRunTransferStage(ctx, run, TransferPublishing, TransferRestoring, work, workerNow); err != nil {
		t.Fatal(err)
	}
	if got, readErr := db.RunTransfer(ctx, run); readErr != nil || got.Stage != TransferRestoring || string(got.Work) != string(work) {
		t.Fatalf("publication result: %+v, %v", got, readErr)
	}
}
