package scheduler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/workercapture"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	"github.com/cloudfield-ai/cloudfield/internal/workerrelease"
	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

type workerArchive struct {
	*captureGit
	kept []artifact.Receipt
}

func (a *workerArchive) CaptureWork(ctx context.Context, r *domain.Run, c artifact.Capture) ([]artifact.Receipt, error) {
	receipts, err := a.captureGit.CaptureWork(ctx, r, c)
	a.kept = slices.Clone(receipts)
	return receipts, err
}

func (a *workerArchive) VerifyCaptured(_ context.Context, r *domain.Run, receipts []artifact.Receipt) error {
	if len(receipts) != 2 || receipts[0].Run != r.ID || !slices.Equal(a.kept, receipts) {
		return errors.New("missing archive")
	}
	return nil
}

type workerCaptureFixture struct {
	*capturedFixture
	workerCapture
	frozen  artifact.Capture
	archive *workerArchive
}

func newWorkerCapture(t *testing.T) *workerCaptureFixture {
	t.Helper()
	f := &workerCaptureFixture{capturedFixture: newCapturedFixture(t)}
	ctx, at, run := t.Context(), time.Now().UTC(), f.run.ID
	if err := f.db.AssignRunToWorkers(ctx, run, at); err != nil {
		t.Fatal(err)
	}
	generation, err := f.db.ReserveWorkerGeneration(ctx, run, 0, at)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.db.PlaceRunOnWorker(ctx, run, generation, "worker", at); err != nil {
		t.Fatal(err)
	}
	f.vm.frozen = true
	f.frozen = artifact.Capture{Run: run, Generation: generation, Wake: f.vm.wake, At: at}
	f.archive = &workerArchive{captureGit: f.git}
	f.s, _ = f.scheduler(t)
	f.s.capture = f.archive
	f.eligible = func(context.Context) error { return nil }
	f.at = at
	f.intent = store.WorkerCaptureIntent{
		ID: fmt.Sprintf("stopped-%s-%d-%d", run, generation, f.vm.wake), Team: "team", Controller: "controller",
		Run: run, Generation: generation, Worker: "worker", Epoch: 4, Wake: f.vm.wake, CreateID: "create",
	}
	return f
}

func (f *workerCaptureFixture) export(ctx context.Context) (workerrelease.Operation, workerrelease.Inventory, error) {
	i := f.intent
	f.vm.saved = true
	if err := f.db.BeginWorkerRelease(ctx, i.Run, i.Generation, f.at); err != nil {
		return workerrelease.Operation{}, workerrelease.Inventory{}, err
	}
	admitted := workercapture.Admitted{
		Statement: placementv1.Statement{
			Worker: i.Worker, Team: i.Team, Controller: i.Controller, Session: string(i.Run), Generation: i.Generation,
			Under: workercheck.UnderOrder, Epoch: 3, Seq: 1, CreateID: i.CreateID,
		},
		OrderRef: "order",
		Admission: workercheck.Admission{
			Under: workercheck.UnderOrder, GrantID: "order", Epoch: 3, Seq: 1, CreateID: i.CreateID, CreatedAt: signed.At(f.at),
		},
	}
	const state, checkout = "stopped state", "stopped checkout"
	inv := workerrelease.Inventory{Worker: i.Worker, Booted: true, Stopped: true, Wake: i.Wake, Disk: sha256.Sum256([]byte(state)), Checkouts: []domain.RunID{i.Run}}
	request, err := workercapture.Capture(ctx, f.db, f.objects, admitted, workercapture.Snapshot{
		Inventory: inv, At: f.at, Dirs: []string{"home"}, Clean: true, Readable: true,
		Checkout: sha256.Sum256([]byte(checkout)), CheckoutSize: int64(len(checkout)),
	}, workercapture.Images{State: strings.NewReader(state), Checkout: strings.NewReader(checkout)})
	if err != nil {
		return workerrelease.Operation{}, workerrelease.Inventory{}, err
	}
	op := workerrelease.Operation{
		ID: i.ID, Epoch: i.Epoch, Wake: i.Wake, Request: request,
		Frozen: &workerrelease.Frozen{Instance: "guest", Checkout: sha256.Sum256([]byte(checkout))},
	}
	op.InventoryDigest, err = op.BindInventory(inv)
	return op, inv, err
}

func (f *workerCaptureFixture) stop(t *testing.T) (workerrelease.Operation, artifact.Point, artifact.Park) {
	t.Helper()
	ctx := t.Context()
	op, _, err := f.export(ctx)
	if err != nil {
		t.Fatal(err)
	}
	head, park, err := workercapture.Stored(ctx, f.db, op)
	if err != nil {
		t.Fatal(err)
	}
	return op, head, park
}

func TestWorkerCaptureSurvivesStopAndReplay(t *testing.T) {
	ctx, f := t.Context(), newWorkerCapture(t)
	if err := f.Stage(ctx, f.frozen); err != nil {
		t.Fatal(err)
	}
	f.reopen(t)
	f.s.cfg.StatePoints = f.db
	f.git.failCapture = true
	if err := f.Stage(ctx, f.frozen); err != nil {
		t.Fatalf("staging retry: %v", err)
	}
	if receipts, err := f.db.CapturedWork(ctx, f.run.ID); err != nil || len(receipts) != 0 {
		t.Fatalf("staging issued %d receipts: %v", len(receipts), err)
	}
	op, point, park := f.stop(t)
	want, err := workerrelease.OperationDigest(op)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if digest, err := f.Approve(ctx, op, point, park); err != nil || digest != want {
			t.Fatalf("approval: digest matches %t, error %v", digest == want, err)
		}
		f.reopen(t)
		f.s.cfg.StatePoints = f.db
		_, _, decision, err := f.db.WorkerCapture(ctx, f.intent)
		if err != nil || decision != want {
			t.Fatalf("decision after restart: %v", err)
		}
		receipts, err := f.db.CapturedWork(ctx, f.run.ID)
		if err != nil || len(receipts) != 3 || !slices.Contains(receipts, op.Request.Receipts[0]) ||
			!slices.Contains(receipts, f.archive.kept[0]) || !slices.Contains(receipts, f.archive.kept[1]) {
			t.Fatalf("stored %d receipts: %v", len(receipts), err)
		}
	}
	if f.vm.boots != 0 || f.vm.thaws != 0 || f.vm.removed || len(f.git.published) != 0 {
		t.Fatal("approval booted, thawed, removed or published the sandbox")
	}
}

func TestWorkerCaptureCanRefreshOnlyBeforeStop(t *testing.T) {
	ctx, f := t.Context(), newWorkerCapture(t)
	older, first := f.workerCapture, f.frozen
	if err := older.Stage(ctx, first); err != nil {
		t.Fatal(err)
	}
	f.at = first.At.Add(time.Second)
	f.frozen.At = f.at
	if err := f.Stage(ctx, f.frozen); err != nil {
		t.Fatal(err)
	}
	if err := older.Stage(ctx, first); err == nil {
		t.Fatal("an older attempt replaced the new capture")
	}
	op, point, park := f.stop(t)
	later, next := f.workerCapture, f.frozen
	later.at = f.at.Add(time.Second)
	next.At = later.at
	if err := later.Stage(ctx, next); err == nil {
		t.Fatal("a later attempt replaced the stopped capture")
	}
	if _, err := f.Approve(ctx, op, point, park); err != nil {
		t.Fatalf("approval lost the last frozen checkout: %v", err)
	}
}

func TestWorkerCaptureRejectsChangesBeforeDecision(t *testing.T) {
	ctx, f := t.Context(), newWorkerCapture(t)
	for _, change := range []string{"wake", "generation", "time", "live", "activity"} {
		w, c := f.workerCapture, f.frozen
		switch change {
		case "wake":
			c.Wake++
		case "generation":
			c.Generation++
		case "time":
			c.At = c.At.Add(time.Second)
		case "live":
			c.Live = true
		case "activity":
			w.eligible = refuseSecondRead()
		}
		if err := w.Stage(ctx, c); err == nil {
			t.Fatalf("staged after changed %s", change)
		}
	}
	if _, _, _, err := f.db.WorkerCapture(ctx, f.intent); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("stage was kept: %v", err)
	}
	if err := f.Stage(ctx, f.frozen); err != nil {
		t.Fatal(err)
	}
	op, point, park := f.stop(t)
	for _, change := range []string{"operation", "instance", "checkout", "epoch", "team", "controller", "create", "admission", "inventory", "receipt", "point", "park", "unreadable", "activity"} {
		w, altered, p, k := f.workerCapture, op, point, park
		altered.Request.Receipts = slices.Clone(op.Request.Receipts)
		switch change {
		case "operation":
			altered.ID += "-other"
		case "instance":
			altered.Frozen = nil
			altered.InventoryDigest, _ = workerrelease.InventoryDigest(workerrelease.Inventory{
				Worker: f.intent.Worker, Booted: true, Stopped: true, Wake: f.intent.Wake, Disk: p.Disk, Checkouts: []domain.RunID{p.Run},
			})
		case "checkout":
			altered.Frozen = &workerrelease.Frozen{Instance: "guest", Checkout: p.Disk}
		case "epoch":
			altered.Epoch++
		case "team":
			altered.Request.Team += "-other"
		case "controller":
			altered.Request.Controller += "-other"
		case "create":
			altered.Request.CreateID += "-other"
			altered.Request.Admission.CreateID = altered.Request.CreateID
		case "admission":
			altered.Request.Admission.GrantID = ""
		case "inventory":
			altered.InventoryDigest[0] ^= 1
		case "receipt":
			altered.Request.Receipts[0].Manifest[0] ^= 1
		case "point":
			p.Disk[0] ^= 1
		case "park":
			k.Disk[0] ^= 1
		case "unreadable":
			k.Readable = false
		case "activity":
			w.eligible = refuseSecondRead()
		}
		if digest, err := w.Approve(ctx, altered, p, k); err == nil || digest != (artifact.Digest{}) {
			t.Fatalf("approved after changed %s: %v", change, err)
		}
	}
	if _, _, decision, err := f.db.WorkerCapture(ctx, f.intent); err != nil || decision != (artifact.Digest{}) {
		t.Fatalf("unexpected decision: %v", err)
	}
}

func refuseSecondRead() func(context.Context) error {
	checked := false
	return func(context.Context) error {
		if checked {
			return errors.New("the session received work")
		}
		checked = true
		return nil
	}
}

func TestWorkerCaptureRechecksEvidenceOnReplay(t *testing.T) {
	for _, change := range []string{"archive", "state", "checkout", "placement", "admission"} {
		t.Run(change, func(t *testing.T) {
			ctx, f := t.Context(), newWorkerCapture(t)
			if err := f.Stage(ctx, f.frozen); err != nil {
				t.Fatal(err)
			}
			op, point, park := f.stop(t)
			if _, err := f.Approve(ctx, op, point, park); err != nil {
				t.Fatal(err)
			}
			switch change {
			case "archive":
				f.archive.kept = nil
			case "state", "checkout":
				id := point.Disk
				if change == "checkout" {
					id = park.Disk
				}
				paths, err := filepath.Glob(filepath.Join(f.data, "artifacts", "*", hex.EncodeToString(id[:])+"*"))
				if err != nil || len(paths) != 1 {
					t.Fatalf("find %s block: %v", change, err)
				}
				if err = os.WriteFile(paths[0], []byte("damaged"), 0o600); err != nil {
					t.Fatal(err)
				}
			case "placement":
				if err := f.db.CancelWorkerRelease(ctx, f.run.ID, f.intent.Generation, f.at); err != nil {
					t.Fatal(err)
				}
			case "admission":
				op.Request.Admission.Seq++
			}
			if digest, err := f.Approve(ctx, op, point, park); err == nil || digest != (artifact.Digest{}) {
				t.Fatalf("approved after changed %s: %v", change, err)
			}
		})
	}
}
