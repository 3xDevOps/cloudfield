package workerlifecycle

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/workercapture"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	"github.com/cloudfield-ai/cloudfield/internal/workerrelease"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// keptRelease is a fixture whose session is releasing generation 1 on
// worker-a at wake 7, with the operation "release-1" kept for it and
// sent once: its answer was kept where confirmed, and lost otherwise. The
// worker has removed the sandbox since: nothing answers for its create,
// and admits counts each ask.
func keptRelease(t *testing.T, earlier, confirmed bool) (f *fixture, op workerrelease.Operation, admits *int) {
	t.Helper()
	return keptReleaseAs(t, "release-1", earlier, confirmed)
}

func keptReleaseAs(t *testing.T, id string, earlier, confirmed bool) (f *fixture, op workerrelease.Operation, admits *int) {
	t.Helper()
	f = newFixture(t)
	f.records.placements[testRun] = store.WorkerPlacement{State: store.WorkerReleasing, Worker: "worker-a", Generation: 1}
	f.placer.reservation, f.placer.reserved, f.placer.earlier = selected(1), true, earlier
	f.placer.reservation.Request.Controller = f.life.cfg.Scope.Controller
	kept, err := workerrelease.OpenDeliveries(t.TempDir(), workerrelease.LocalDisk)
	if err != nil {
		t.Fatal(err)
	}
	admits = new(int)
	f.life.cfg.Kept = kept
	f.life.cfg.Admitted = func(context.Context, domain.RunID, int64) (workercapture.Admitted, error) {
		*admits++
		return workercapture.Admitted{}, errors.New("no such session")
	}

	at := testNow.Add(-time.Minute)
	disk := artifact.Digest{9}
	inventory := workerrelease.Inventory{Worker: "worker-a", Booted: true, Stopped: true, Wake: 7, Disk: disk, Checkouts: []domain.RunID{testRun}}
	bound, err := workerrelease.InventoryDigest(inventory)
	if err != nil {
		t.Fatal(err)
	}
	op = workerrelease.Operation{
		ID: id, Epoch: 1, Wake: 7, InventoryDigest: bound,
		Request: workerrelease.Request{
			Worker: "worker-a", Team: "tlocal", Controller: "c", CreateID: "create-1", Run: testRun, Generation: 1,
			Admission: workercheck.Admission{
				Under: workercheck.UnderOrder, GrantID: "order-ref", Epoch: 1, Seq: 5, CreateID: "create-1",
				CreatedAt: signed.At(testNow.Add(-time.Hour)),
			},
			Receipts: []artifact.Receipt{
				{Run: testRun, Generation: 1, Wake: 7, Kind: "state", Manifest: artifact.Digest{1}, Size: 100, At: at, Clean: true, Disk: disk},
				{Run: testRun, Generation: 1, Wake: 7, Checkout: testRun, Kind: "park", Manifest: artifact.Digest{2}, Size: 50, At: at},
			},
		},
	}
	_, err = kept.Deliver(t.Context(), op, inventory, func(_ context.Context, sent workerrelease.Operation) (workerrelease.Confirmation, error) {
		if confirmed {
			return confirmRelease(sent)
		}
		return loseRelease(sent)
	})
	if (err == nil) != confirmed {
		t.Fatalf("the first delivery: %v", err)
	}
	return f, op, admits
}

func confirmRelease(op workerrelease.Operation) (workerrelease.Confirmation, error) {
	digest, err := workerrelease.OperationDigest(op)
	return workerrelease.Confirmation{ID: op.ID, OperationDigest: digest}, err
}

func loseRelease(workerrelease.Operation) (workerrelease.Confirmation, error) {
	return workerrelease.Confirmation{}, errors.New("the link ended before the answer")
}

// A release whose worker removed the sandbox, with the answer lost or the
// controller stopped before the unplace, is finished by the same Release:
// the kept operation is sent again and answered with its confirmation,
// though the worker no longer answers for the sandbox's create. That holds
// for a sandbox of this epoch and for one an earlier epoch made.
func TestAReleaseGoesOnFromItsKeptOperationAfterTheSandboxIsGone(t *testing.T) {
	t.Parallel()
	work := Work{ID: "release-1", At: testNow, Wake: 7, Readable: true}
	for _, c := range []struct {
		name               string
		earlier, confirmed bool
		sends              int
	}{
		{name: "the answer was lost", sends: 1},
		{name: "the answer was lost, of an earlier epoch", earlier: true, sends: 1},
		{name: "the confirmation was kept and the unplace was not", earlier: true, confirmed: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f, op, admits := keptRelease(t, c.earlier, c.confirmed)
			w := f.workers["worker-a"]
			w.release = confirmRelease
			want, err := confirmRelease(op)
			if err != nil {
				t.Fatal(err)
			}
			got, err := f.life.Release(t.Context(), testRun, work)
			if err != nil || got != want {
				t.Fatalf("Release = %+v, %v; want the kept operation's confirmation %+v", got, err, want)
			}
			f.want(t, store.WorkerPlacement{State: store.WorkerUnplaced, Generation: 1})
			if len(w.released) != c.sends || *admits != 0 {
				t.Fatalf("the worker was sent %d operations and asked %d times for the create; want %d and 0", len(w.released), *admits, c.sends)
			}
			if c.sends == 1 {
				if sent, digestErr := workerrelease.OperationDigest(w.released[0]); digestErr != nil || sent != want.OperationDigest {
					t.Fatalf("the operation sent again is not the kept one: %+v, %v", w.released[0], digestErr)
				}
			}
			src := store.WorkerReturn{Generation: 1, Worker: "worker-a", Operation: "release-1", Digest: want.OperationDigest, Wake: 7}
			if f.records.source == nil || *f.records.source != src {
				t.Fatalf("the recorded release = %+v; want %+v", f.records.source, src)
			}
			if len(f.routes) != 1 || f.routes[0] != "released "+string(testRun)+" 1" {
				t.Fatalf("routes = %v; want the released session's streams ended once", f.routes)
			}
		})
	}
}

// Only the operation kept for exactly this release is gone on with. One
// of another wake or another create is not sent, a worker that still does
// not answer leaves the session releasing, and a release that keeps no
// operation reads the create as before.
func TestAKeptReleaseOfAnotherSandboxIsNotGoneOnWith(t *testing.T) {
	t.Parallel()
	releasing := store.WorkerPlacement{State: store.WorkerReleasing, Worker: "worker-a", Generation: 1}

	f, _, admits := keptRelease(t, true, false)
	w := f.workers["worker-a"]
	w.release = confirmRelease
	if _, err := f.life.Release(t.Context(), testRun, Work{ID: "release-1", At: testNow, Wake: 8}); err == nil {
		t.Fatal("a release at another wake went on from the kept operation")
	}
	f.placer.reservation.Request.Controller = "another"
	if _, err := f.life.Release(t.Context(), testRun, Work{ID: "release-1", At: testNow, Wake: 7}); err == nil {
		t.Fatal("a release made by another controller went on from the kept operation")
	}
	f.placer.reservation.Request.Controller = f.life.cfg.Scope.Controller
	f.placer.reservation.Request.CreateID = "create-2"
	if _, err := f.life.Release(t.Context(), testRun, Work{ID: "release-1", At: testNow, Wake: 7}); err == nil {
		t.Fatal("a release of another create went on from the kept operation")
	}
	f.want(t, releasing)
	if len(w.released) != 0 || *admits != 0 || f.records.source != nil {
		t.Fatalf("sent %d, asked %d, recorded %+v; want nothing", len(w.released), *admits, f.records.source)
	}

	f, _, _ = keptRelease(t, false, false)
	w = f.workers["worker-a"]
	w.release = loseRelease
	if _, err := f.life.Release(t.Context(), testRun, Work{ID: "release-1", At: testNow, Wake: 7}); !errors.Is(err, workerrelease.ErrUnconfirmed) {
		t.Fatalf("Release with the answer lost again: %v; want ErrUnconfirmed", err)
	}
	f.want(t, releasing)
	if len(w.released) != 1 || f.records.source != nil {
		t.Fatalf("sent %d, recorded %+v; want the kept operation sent once and nothing recorded", len(w.released), f.records.source)
	}

	f, _, admits = keptRelease(t, false, false)
	w = f.workers["worker-a"]
	w.release = confirmRelease
	if _, err := f.life.Release(t.Context(), testRun, Work{ID: "release-2", At: testNow, Wake: 7}); err == nil {
		t.Fatal("a release that keeps no operation went on with no create kept")
	}
	f.want(t, releasing)
	if len(w.released) != 0 || *admits != 1 {
		t.Fatalf("sent %d, asked %d times for the create; want 0 and 1", len(w.released), *admits)
	}
}
