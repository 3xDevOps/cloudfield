package workerlifecycle

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/workerrecovery"
	"github.com/cloudfield-ai/cloudfield/internal/workerrelease"
)

func TestReplacementDuringAndAfterARelease(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f, op, _ := keptRelease(t, false, false)
	f.lost = func(context.Context, workerrecovery.Session) (time.Time, error) {
		return testNow, nil
	}
	held := store.WorkerPlacement{State: store.WorkerReleasing, Worker: "worker-a", Generation: 1}
	src := workerrecovery.Session{Team: "tlocal", Run: testRun, Worker: held.Worker, Generation: held.Generation}
	checkReplacement := func(busy bool) {
		t.Helper()
		if f.life.Busy(testRun) != busy {
			t.Fatalf("Busy before Replace: want %t", busy)
		}
		if _, err := f.life.Replace(ctx, testRun); !errors.Is(err, ErrState) || f.asked != 0 {
			t.Fatalf("Replace = %v, requests = %d; want ErrState and no requests", err, f.asked)
		}
		if _, err := f.life.ReplaceExact(ctx, src); !errors.Is(err, ErrState) || f.asked != 0 {
			t.Fatalf("ReplaceExact = %v, requests = %d", err, f.asked)
		}
		f.want(t, held)
	}
	w := f.workers[held.Worker]
	w.release = func(sent workerrelease.Operation) (workerrelease.Confirmation, error) {
		delete(f.workers, held.Worker)
		checkReplacement(true)
		return loseRelease(sent)
	}
	work := Work{ID: op.ID, At: testNow, Wake: op.Wake, Readable: true}
	if _, err := f.life.Release(ctx, testRun, work); !errors.Is(err, workerrelease.ErrUnconfirmed) {
		t.Fatalf("Release = %v; want ErrUnconfirmed", err)
	}
	findings, err := f.life.Reconcile(ctx)
	if err != nil || len(findings) != 1 || findings[0].Now != held {
		t.Fatalf("Reconcile = %+v, %v; want the releasing generation", findings, err)
	}
	checkReplacement(false)
	runs, err := (Hosts{Life: f.life}).Runs(ctx)
	if err != nil || len(runs) != 1 || runs[0].Run != string(testRun) || runs[0].Host != "worker-a" || runs[0].Generation != 1 {
		t.Fatalf("Runs = %+v, %v; want the original sandbox", runs, err)
	}
	f.workers[held.Worker] = w
	w.release = confirmRelease
	want, err := confirmRelease(op)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := f.life.Release(ctx, testRun, work); err != nil || got != want || len(w.released) != 2 {
		t.Fatalf("Release = %+v, %v after %d sends; want %+v after two sends", got, err, len(w.released), want)
	}
	f.want(t, store.WorkerPlacement{State: store.WorkerUnplaced, Generation: 1})
}
