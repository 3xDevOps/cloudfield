package store

import (
	"context"
	"errors"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// placedRun is a session placed on worker-a at generation 1.
func placedRun(t *testing.T, db *DB) domain.RunID {
	t.Helper()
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
	return run
}

// A call answered as interrupted may have run: what the VM became is not
// known. Until the same op, numbered anew, is answered otherwise, the
// generation is open and takes no other op.
func TestAnInterruptedWorkerCallKeepsItsGenerationOpen(t *testing.T) {
	t.Parallel()
	db := openDurableDB(t, templateDBPath(t))
	ctx := context.Background()
	run := placedRun(t, db)
	pause, err := db.NextWorkerCall(ctx, run, 1, 3, "pause", workerNow)
	if err != nil || pause.Seq != 4 {
		t.Fatalf("the first call = %+v, %v; want a pause numbered 4", pause, err)
	}
	if err = db.AnswerWorkerCall(ctx, pause.ID, HostOpInterrupted, "the worker stopped", workerNow); err != nil {
		t.Fatal(err)
	}
	for seq := int64(5); seq <= 6; seq++ {
		if open, openErr := db.WorkerCallOpen(ctx, run, 1); openErr != nil || !open {
			t.Fatalf("WorkerCallOpen after an interrupted call = %v, %v; want true", open, openErr)
		}
		if _, err = db.NextWorkerCall(ctx, run, 1, 3, "resume", workerNow); !errors.Is(err, ErrConflict) {
			t.Fatalf("another op after an interrupted call: %v; want ErrConflict", err)
		}
		again, nextErr := db.NextWorkerCall(ctx, run, 1, 3, "pause", workerNow)
		if nextErr != nil || again.Seq != seq || again.Op != "pause" || again.ID == pause.ID {
			t.Fatalf("the same op after an interrupted call = %+v, %v; want a new pause numbered %d", again, nextErr, seq)
		}
		if same, sameErr := db.NextWorkerCall(ctx, run, 1, 3, "pause", workerNow); sameErr != nil || same != again {
			t.Fatalf("the unanswered call again = %+v, %v; want %+v", same, sameErr, again)
		}
		state := HostOpInterrupted
		if seq == 6 {
			state = HostOpDone
		}
		if err = db.AnswerWorkerCall(ctx, again.ID, state, "", workerNow); err != nil {
			t.Fatal(err)
		}
		pause = again
	}
	if open, openErr := db.WorkerCallOpen(ctx, run, 1); openErr != nil || open {
		t.Fatalf("WorkerCallOpen once the op was done = %v, %v; want false", open, openErr)
	}
	resume, err := db.NextWorkerCall(ctx, run, 1, 3, "resume", workerNow)
	if err != nil || resume.Seq != 7 {
		t.Fatalf("the next op = %+v, %v; want a resume numbered 7", resume, err)
	}
}

// A generation's calls are numbered after its first boot, which is past 3
// once its worker refused one, and after its own last call.
func TestWorkerCallsAreNumberedAfterTheFirstBoot(t *testing.T) {
	t.Parallel()
	db := openDurableDB(t, templateDBPath(t))
	ctx := context.Background()
	run := placedRun(t, db)
	for i, c := range []struct{ after, want int64 }{{0, 4}, {6, 7}, {6, 8}, {3, 9}} {
		call, err := db.NextWorkerCall(ctx, run, 1, c.after, "pause", workerNow)
		if err != nil || call.Seq != c.want {
			t.Fatalf("call %d after a first boot numbered %d = %+v, %v; want number %d", i, c.after, call, err, c.want)
		}
		if err = db.AnswerWorkerCall(ctx, call.ID, HostOpDone, "", workerNow); err != nil {
			t.Fatal(err)
		}
		if last, lastErr := db.LastWorkerCall(ctx, run, 1); lastErr != nil || last != c.want {
			t.Fatalf("LastWorkerCall = %d, %v; want %d", last, lastErr, c.want)
		}
	}
	if last, err := db.LastWorkerCall(ctx, run, 2); err != nil || last != 0 {
		t.Fatalf("LastWorkerCall of a generation with no call = %d, %v; want 0", last, err)
	}
}
