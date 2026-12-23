package store

import (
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
	if err := db.LeaveMachine(ctx, run, "host-a", workerNow); !errors.Is(err, ErrConflict) {
		t.Fatalf("it left a machine nobody removed: %v; want ErrConflict", err)
	}
	if p, err := db.WorkerPlacement(ctx, run); err != nil || p.Worker != "host-a" || p.State != WorkerPlaced {
		t.Fatalf("after the refusal it is %+v, %v", p, err)
	}
	if err := db.RemoveHost(ctx, "host-a", "", workerNow); err != nil {
		t.Fatal(err)
	}
	if err := db.LeaveMachine(ctx, run, "host-a", workerNow); err != nil {
		t.Fatal(err)
	}
	row, err := db.GetRun(ctx, run)
	if err != nil || row.Machine != "" || row.ChosenMachine != "" || row.VMGeneration != 1 {
		t.Fatalf("it is %+v, %v; want it here, at the generation it had", row, err)
	}
	if _, err = db.WorkerPlacement(ctx, run); !errors.Is(err, ErrNotFound) {
		t.Fatalf("its placement: %v; want none", err)
	}
}
