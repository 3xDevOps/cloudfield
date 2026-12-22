package workerpoint

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/fleetsession"
	"github.com/3xDevOps/cloudfield/internal/workercapture"
	"github.com/3xDevOps/cloudfield/internal/workercheck"
	"github.com/3xDevOps/cloudfield/internal/workerrelease"
	placementv1 "github.com/3xDevOps/cloudfield/wire/placement/v1"
	"github.com/3xDevOps/cloudfield/wire/signed"
)

// releasing is a trial whose session's sandbox is stopped on its worker,
// with what the controller kept of its create and a link that answers
// each operation with its confirmation.
type releasing struct {
	*trial
	stored Stored
	// sent is each operation the link carried, and lose fails the sends
	// it still counts after carrying them.
	sent []workerrelease.Operation
	lose int
}

func newReleasing(t *testing.T) *releasing {
	t.Helper()
	f := &releasing{trial: newTrial(t)}
	f.worker.stopped, f.worker.clean, f.worker.checkout = true, true, "the session's checkout, flattened"
	// The worker keeps the stopped sandbox up for its checkout's work.
	f.worker.lingers = true
	f.s.CreateID = "create0000000001"

	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	issued := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	doc, err := placementv1.SignStatement(key, placementv1.Statement{
		Version: placementv1.Version, Worker: f.s.Worker, Team: f.s.Team, Epoch: 2, Under: placementv1.UnderOrder, Seq: 5,
		Session: string(f.s.Run), Kind: "session", Class: "standard", Generation: f.s.Generation,
		Shape: placementv1.Shape{CPUMillis: 1000, MemoryBytes: 1 << 30}, EndBy: signed.At(issued.Add(time.Hour)),
		CreateID: f.s.CreateID, IssuedAt: signed.At(issued), CreateBy: signed.At(issued.Add(time.Minute)),
	})
	if err != nil {
		t.Fatal(err)
	}
	statement, err := placementv1.OpenStatement(doc, pub)
	if err != nil {
		t.Fatal(err)
	}
	ref := workercheck.Reference("a signed serve order")
	kept, err := workerrelease.OpenDeliveries(t.TempDir(), workerrelease.LocalDisk)
	if err != nil {
		t.Fatal(err)
	}
	f.stored = Stored{
		ID: "release-1", At: time.Unix(900, 0).UTC(), Wake: 2, Readable: true, DB: f.db, Objects: f.objects, Kept: kept,
		Admitted: workercapture.Admitted{
			Statement: statement, OrderRef: ref,
			Admission: workercheck.Admission{
				Under: workercheck.UnderOrder, GrantID: ref, Epoch: statement.Epoch, Seq: statement.Seq,
				CreateID: statement.CreateID, CreatedAt: signed.At(issued.Add(time.Second)),
			},
		},
		Send: func(_ context.Context, op workerrelease.Operation) (workerrelease.Confirmation, error) {
			if f.worker.taking {
				t.Error("an operation was sent while the worker's export was still being taken")
			}
			f.log = append(f.log, "send")
			f.sent = append(f.sent, op)
			if f.lose > 0 {
				f.lose--
				return workerrelease.Confirmation{}, errors.New("the link ended before the answer")
			}
			digest, digestErr := workerrelease.OperationDigest(op)
			return workerrelease.Confirmation{ID: op.ID, OperationDigest: digest}, digestErr
		},
	}
	return f
}

func TestAStoppedSandboxIsStoredInsideItsExportAndReleasedAfterIt(t *testing.T) {
	f := newReleasing(t)
	p := f.points(t)

	confirmation, err := p.Release(t.Context(), f.s, f.stored)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.log, []string{"hold", "export", "send", "release"}) {
		t.Fatalf("the order of a release: %v", f.log)
	}
	if len(f.sent) != 1 {
		t.Fatalf("the link carried %d operations", len(f.sent))
	}
	op := f.sent[0]
	inventory := workerInventory(f.s.Worker, true, 2, f.worker.data, f.s.Run)
	bound, err := workerrelease.InventoryDigest(inventory)
	if err != nil {
		t.Fatal(err)
	}
	if op.ID != "release-1" || op.Epoch != f.s.Epoch || op.Wake != 2 || op.InventoryDigest != bound ||
		op.Request.Run != f.s.Run || op.Request.Generation != f.s.Generation || op.Request.Worker != f.s.Worker ||
		op.Request.CreateID != f.s.CreateID || len(op.Request.Receipts) != 2 {
		t.Fatalf("the operation = %+v", op)
	}
	if want, wantErr := f.stored.Kept.Confirmed(op); wantErr != nil || want != confirmation {
		t.Fatalf("the kept confirmation = %+v, %v; answered %+v", want, wantErr, confirmation)
	}
	if req := f.worker.requests[0]; req.Kind != fleetsession.ExportParked || req.Finish != 2 || req.CreateID != f.s.CreateID || req.Epoch != f.s.Epoch {
		t.Fatalf("the worker was asked %+v", req)
	}
	// The stopped disk is the session's newest point, at the chosen time,
	// and its checkout is the one selected for the next sandbox.
	points, err := f.db.StatePoints(t.Context(), f.s.Run)
	if err != nil || len(points) != 1 || points[0].Live || !points[0].Clean || !points[0].At.Equal(f.stored.At) || points[0].Wake != 2 {
		t.Fatalf("points = %+v, %v", points, err)
	}
	parks, err := f.db.SelectedParks(t.Context(), f.s.Run)
	if err != nil || len(parks) != 1 || !parks[f.s.Run].Readable || parks[f.s.Run].Size != int64(len(f.worker.checkout)) {
		t.Fatalf("selected checkouts = %+v, %v", parks, err)
	}

	// Asked again, the confirmed release sends and reads nothing more.
	f.log = nil
	again, err := p.Release(t.Context(), f.s, f.stored)
	if err != nil || again != confirmation || len(f.sent) != 1 || len(f.worker.requests) != 1 {
		t.Fatalf("a confirmed release again = %+v, %v, after %d sends and %d exports", again, err, len(f.sent), len(f.worker.requests))
	}
}

func TestAnUnansweredReleaseSendsTheKeptOperationAgainAndReadsNothing(t *testing.T) {
	f := newReleasing(t)
	p := f.points(t)
	f.lose = 1
	if _, err := p.Release(t.Context(), f.s, f.stored); !errors.Is(err, workerrelease.ErrUnconfirmed) {
		t.Fatalf("a release whose answer was lost = %v", err)
	}
	// The worker may have removed the sandbox by now: it has nothing left
	// to export, and is not asked.
	f.worker.refuse = errors.New("no such session")
	confirmation, err := p.Release(t.Context(), f.s, f.stored)
	if err != nil {
		t.Fatal(err)
	}
	first, firstErr := workerrelease.OperationDigest(f.sent[0])
	second, secondErr := workerrelease.OperationDigest(f.sent[1])
	if len(f.sent) != 2 || firstErr != nil || secondErr != nil || first != second || confirmation.OperationDigest != first || len(f.worker.requests) != 1 {
		t.Fatalf("after the retry: %d sends of digests %x and %x, %d exports", len(f.sent), first, second, len(f.worker.requests))
	}
}

func TestAKeptOperationIsSentAgainOnlyForItsOwnSandbox(t *testing.T) {
	f := newReleasing(t)
	f.lose = 1
	if _, err := f.points(t).Release(t.Context(), f.s, f.stored); !errors.Is(err, workerrelease.ErrUnconfirmed) {
		t.Fatalf("a release whose answer was lost = %v", err)
	}

	// Another session's caller, under the same ID and records, sends and
	// reads nothing while the operation waits for its answer.
	g := newReleasing(t)
	g.stored.Kept = f.stored.Kept
	if _, err := g.points(t).Release(t.Context(), g.s, g.stored); err == nil || len(g.sent) != 0 || len(g.worker.requests) != 0 || len(f.sent) != 1 {
		t.Fatalf("a release under another sandbox's waiting ID = %v, after %d sends, %d exports, and %d sends on the first link", err, len(g.sent), len(g.worker.requests), len(f.sent))
	}

	// Nor does a caller of this sandbox whose work was done at another
	// wake.
	later := f.stored
	later.Wake = 3
	if _, err := f.points(t).Release(t.Context(), f.s, later); err == nil || len(f.sent) != 1 || len(f.worker.requests) != 1 {
		t.Fatalf("a release at another wake under the waiting ID = %v, after %d sends and %d exports", err, len(f.sent), len(f.worker.requests))
	}

	// An error of the link is the kept operation's, whatever it wraps:
	// the worker is not read again for it.
	send := f.stored.Send
	f.stored.Send = func(context.Context, workerrelease.Operation) (workerrelease.Confirmation, error) {
		f.sent = append(f.sent, workerrelease.Operation{})
		return workerrelease.Confirmation{}, fmt.Errorf("the link's record of the worker: %w", fs.ErrNotExist)
	}
	if _, err := f.points(t).Release(t.Context(), f.s, f.stored); !errors.Is(err, workerrelease.ErrUnconfirmed) || len(f.worker.requests) != 1 || len(f.sent) != 2 {
		t.Fatalf("a retry whose link failed = %v, after %d exports and %d sends", err, len(f.worker.requests), len(f.sent))
	}

	// The sandbox's own retry sends the kept operation and is confirmed.
	f.stored.Send = send
	confirmation, err := f.points(t).Release(t.Context(), f.s, f.stored)
	first, digestErr := workerrelease.OperationDigest(f.sent[0])
	if err != nil || digestErr != nil || confirmation.OperationDigest != first || len(f.worker.requests) != 1 {
		t.Fatalf("the sandbox's own retry = %+v, %v, after %d exports", confirmation, err, len(f.worker.requests))
	}
	// Confirmed, it is still of that wake alone, and no other sandbox's.
	if _, err = f.points(t).Release(t.Context(), f.s, later); err == nil || len(f.sent) != 3 || len(f.worker.requests) != 1 {
		t.Fatalf("a release at another wake under the confirmed ID = %v, after %d sends and %d exports", err, len(f.sent), len(f.worker.requests))
	}
	if _, err = g.points(t).Release(t.Context(), g.s, g.stored); err == nil || len(g.sent) != 0 || len(g.worker.requests) != 0 {
		t.Fatalf("a release under another sandbox's confirmed ID = %v, after %d sends and %d exports", err, len(g.sent), len(g.worker.requests))
	}
}

func TestAReleaseCutBeforeItsOperationIsKeptStoresNothingTwice(t *testing.T) {
	f := newReleasing(t)
	p := f.points(t)
	// One live point is kept from while the sandbox ran.
	f.worker.stopped = false
	live, err := p.Live(t.Context(), f.s)
	if err != nil {
		t.Fatal(err)
	}
	f.worker.stopped = true
	f.after(time.Minute)
	cut := errors.New("the link ended after the bytes")
	f.worker.after = cut
	if _, err = p.Release(t.Context(), f.s, f.stored); !errors.Is(err, cut) || len(f.sent) != 0 {
		t.Fatalf("a release whose export failed = %v, after %d sends", err, len(f.sent))
	}
	before, err := f.db.StatePoints(t.Context(), f.s.Run)
	if err != nil || len(before) != 2 || before[1] != live {
		t.Fatalf("points after the cut = %+v, %v", before, err)
	}
	f.worker.after = nil
	f.after(time.Hour)
	if _, err = p.Release(t.Context(), f.s, f.stored); err != nil {
		t.Fatal(err)
	}
	f.kept(t, before...)
	if len(f.sent) != 1 || len(f.worker.requests) != 3 {
		t.Fatalf("the retry made %d sends and %d exports in all", len(f.sent), len(f.worker.requests))
	}
}

func TestAReleaseIsOfTheSessionsOwnSandboxAndCreate(t *testing.T) {
	for name, change := range map[string]func(f *releasing){
		"no operation ID":                         func(f *releasing) { f.stored.ID = "" },
		"no capture time":                         func(f *releasing) { f.stored.At = time.Time{} },
		"no wake the checkout's work was done at": func(f *releasing) { f.stored.Wake = 0 },
		"work done at an earlier wake":            func(f *releasing) { f.stored.Wake = 1 },
		"a worker that answers another wake": func(f *releasing) {
			f.worker.change = func(e *fleetsession.Export) { e.Inventory.Wake = 3 }
		},
		"no records of deliveries":    func(f *releasing) { f.stored.Kept = nil },
		"no link":                     func(f *releasing) { f.stored.Send = nil },
		"another generation's create": func(f *releasing) { f.s.Generation++ },
		"another session's create":    func(f *releasing) { f.s.Run = domain.RunID("run-other") },
		"another worker's create":     func(f *releasing) { f.s.Worker = "second" },
		"another create":              func(f *releasing) { f.s.CreateID = "create0000000002" },
		"a sandbox that still runs":   func(f *releasing) { f.worker.stopped = false },
		"a worker that sent no checkout": func(f *releasing) {
			f.worker.change = func(e *fleetsession.Export) { e.Checkout = nil }
		},
		"another name for the state directory": func(f *releasing) { f.worker.name0 = "var/lib/other" },
	} {
		t.Run(name, func(t *testing.T) {
			f := newReleasing(t)
			change(f)
			confirmation, err := f.points(t).Release(t.Context(), f.s, f.stored)
			if err == nil || confirmation != (workerrelease.Confirmation{}) || len(f.sent) != 0 {
				t.Fatalf("the release = %+v, %v, after %d sends", confirmation, err, len(f.sent))
			}
			f.kept(t)
			if holds, releases := count(f.log, "hold"), count(f.log, "release"); holds != releases {
				t.Fatalf("the session was held %d times and released %d: %v", holds, releases, f.log)
			}
		})
	}

	// A release that names no wake asks nothing of the worker.
	unnamed := newReleasing(t)
	unnamed.stored.Wake = 0
	if _, err := unnamed.points(t).Release(t.Context(), unnamed.s, unnamed.stored); err == nil || len(unnamed.worker.requests) != 0 || count(unnamed.log, "hold") != 0 {
		t.Fatalf("a release at no wake = %v, after %d exports and %v", err, len(unnamed.worker.requests), unnamed.log)
	}

	// An ID that keeps another sandbox's operation releases nothing of
	// this one.
	f := newReleasing(t)
	if _, err := f.points(t).Release(t.Context(), f.s, f.stored); err != nil {
		t.Fatal(err)
	}
	g := newReleasing(t)
	g.stored.Kept = f.stored.Kept
	if _, err := g.points(t).Release(t.Context(), g.s, g.stored); err == nil || len(g.worker.requests) != 0 {
		t.Fatalf("a release under another sandbox's ID = %v, after %d exports", err, len(g.worker.requests))
	}
}
