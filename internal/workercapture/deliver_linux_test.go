package workercapture

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/store/storetest"
	"github.com/3xDevOps/cloudfield/internal/workerrelease"
)

// workerEnd stands for the worker's end of the link: it checks each
// operation as a worker does and answers it once it would have removed
// the sandbox. gone is set from then on.
type workerEnd struct {
	f    *fixture
	got  []workerrelease.Operation
	lose bool
	gone bool
}

func (w *workerEnd) send(_ context.Context, op workerrelease.Operation) (workerrelease.Confirmation, error) {
	w.got = append(w.got, op)
	bound, err := workerrelease.InventoryDigest(w.f.snapshot.Inventory)
	if err != nil {
		return workerrelease.Confirmation{}, err
	}
	if !w.gone {
		if bound != op.InventoryDigest || op.Wake != w.f.snapshot.Inventory.Wake {
			return workerrelease.Confirmation{}, errors.New("the operation names another inventory")
		}
		if err = workerrelease.Verify(w.f.record(), op.Request, w.f.snapshot.Inventory); err != nil {
			return workerrelease.Confirmation{}, err
		}
		w.gone = true
	}
	if w.lose {
		return workerrelease.Confirmation{}, errors.New("the link closed")
	}
	digest, err := workerrelease.OperationDigest(op)
	return workerrelease.Confirmation{ID: op.ID, OperationDigest: digest}, err
}

func deliveries(t *testing.T, f *fixture) *workerrelease.Deliveries {
	t.Helper()
	d, err := workerrelease.OpenDeliveries(filepath.Join(f.dir, "deliveries"), workerrelease.LocalDisk)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestDeliverStoresTheSandboxThenSendsItsOneOperation(t *testing.T) {
	ctx := t.Context()
	f := newFixture(t, storetest.OpenDurable, worker)
	w := &workerEnd{f: f}
	in := f.input()
	d := Delivery{ID: "operation-1", Epoch: 4, Records: deliveries(t, f), Send: w.send}

	got, err := Deliver(ctx, f.db, f.objects, in.admitted, in.snapshot, in.images, d)
	if err != nil {
		t.Fatal(err)
	}
	if len(w.got) != 1 {
		t.Fatalf("the worker was sent %d operations", len(w.got))
	}
	op := w.got[0]
	want, err := workerrelease.OperationDigest(op)
	if err != nil || got != (workerrelease.Confirmation{ID: "operation-1", OperationDigest: want}) {
		t.Fatalf("confirmation %+v, %v", got, err)
	}
	if op.ID != "operation-1" || op.Epoch != 4 || op.Wake != 7 || op.Request.Run != f.run || len(op.Request.Receipts) != 2 {
		t.Fatalf("operation %+v", op)
	}
	if n, parked := f.stored(t); n != 1 || !parked {
		t.Fatalf("%d recovery points, parked %v", n, parked)
	}

	// A new process reads the confirmation back and sends nothing.
	f.reopen(t, storetest.OpenDurable)
	records := deliveries(t, f)
	if again, confirmErr := records.Confirmed(op); confirmErr != nil || again != got {
		t.Fatalf("read back: %+v, %v", again, confirmErr)
	}
	kept, again, err := records.Resume(ctx, "operation-1", w.send)
	if err != nil || again != got || len(w.got) != 1 {
		t.Fatalf("resume: %+v, %v, %d sends", again, err, len(w.got))
	}
	if digest, digestErr := workerrelease.OperationDigest(kept); digestErr != nil || digest != want {
		t.Fatalf("resumed another operation than the one sent: %+v, %v", kept, digestErr)
	}
}

func TestDeliverIsFinishedAfterALostAnswerWithoutTheSandboxesImages(t *testing.T) {
	ctx := t.Context()
	f := newFixture(t, storetest.OpenDurable, worker)
	w := &workerEnd{f: f, lose: true}
	in := f.input()
	d := Delivery{ID: "operation-1", Epoch: 4, Records: deliveries(t, f), Send: w.send}
	if got, err := Deliver(ctx, f.db, f.objects, in.admitted, in.snapshot, in.images, d); !errors.Is(err, workerrelease.ErrUnconfirmed) {
		t.Fatalf("a lost answer: %+v, %v", got, err)
	}
	if !w.gone {
		t.Fatal("the worker did not carry the operation out")
	}

	// The controller starts again. The sandbox is gone from the worker, so
	// only the kept operation can be sent.
	f.reopen(t, storetest.OpenDurable)
	records := deliveries(t, f)
	if got, err := records.Confirmed(w.got[0]); !errors.Is(err, workerrelease.ErrUnconfirmed) {
		t.Fatalf("before the answer: %+v, %v", got, err)
	}
	w.lose = false
	kept, got, err := records.Resume(ctx, "operation-1", w.send)
	if err != nil {
		t.Fatal(err)
	}
	if len(w.got) != 2 {
		t.Fatalf("the worker was sent %d operations", len(w.got))
	}
	first, err := workerrelease.OperationDigest(w.got[0])
	if err != nil || got != (workerrelease.Confirmation{ID: "operation-1", OperationDigest: first}) {
		t.Fatalf("the answer %+v is not of the operation first sent: %v", got, err)
	}
	if again, confirmErr := records.Confirmed(kept); confirmErr != nil || again != got {
		t.Fatalf("read back: %+v, %v", again, confirmErr)
	}
}

func TestDeliverSendsNothingItDidNotStore(t *testing.T) {
	ctx := t.Context()
	f := newFixture(t, storetest.OpenDurable, worker)
	w := &workerEnd{f: f}
	in := f.input()
	in.snapshot.Inventory.Booted = false
	d := Delivery{ID: "operation-1", Epoch: 4, Records: deliveries(t, f), Send: w.send}
	if got, err := Deliver(ctx, f.db, f.objects, in.admitted, in.snapshot, in.images, d); err == nil {
		t.Fatalf("a sandbox that never booted: %+v", got)
	}
	in = f.input()
	d.Records = nil
	if got, err := Deliver(ctx, f.db, f.objects, in.admitted, in.snapshot, in.images, d); err == nil {
		t.Fatalf("nothing to keep the delivery: %+v", got)
	}
	if n, parked := f.stored(t); n != 0 || parked || len(w.got) != 0 {
		t.Fatalf("%d recovery points, parked %v, %d sends", n, parked, len(w.got))
	}
}
