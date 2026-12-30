package workerpoint

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/fleetsession"
	"github.com/cloudfield-ai/cloudfield/internal/workercapture"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	"github.com/cloudfield-ai/cloudfield/internal/workerrecovery"
	"github.com/cloudfield-ai/cloudfield/internal/workerrelease"
	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// releasing is a trial whose session's sandbox is stopped on its worker,
// with what the controller kept of its create and a link that answers
// each operation with its confirmation.
type releasing struct {
	*trial
	stored Stored
	// live is the point taken while the sandbox ran, before its stop.
	live artifact.Point
	// sent is each operation the link carried, and lose fails the sends
	// it still counts after carrying them.
	sent []workerrelease.Operation
	lose int
}

func newReleasing(t *testing.T) *releasing {
	t.Helper()
	f := &releasing{trial: newTrial(t)}
	f.s.CreateID = "create0000000001"
	// The controller took a point while the sandbox ran, at wake 2. The
	// sandbox then stopped, and its worker keeps it up for the work on
	// its checkout.
	live, err := f.points(t).Live(t.Context(), f.s)
	if err != nil {
		t.Fatal(err)
	}
	f.live, f.log, f.worker.requests = live, nil, nil
	f.worker.stopped, f.worker.clean, f.worker.lingers, f.worker.checkout = true, true, true, "the session's checkout, flattened"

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
	if err != nil || len(points) != 2 || points[0].Live || !points[0].Clean || !points[0].At.Equal(f.stored.At) || points[0].Wake != 2 || points[1] != f.live {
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
	cut := errors.New("the link ended after the bytes")
	f.worker.after = cut
	_, err := p.Release(t.Context(), f.s, f.stored)
	if !errors.Is(err, cut) || len(f.sent) != 0 {
		t.Fatalf("a release whose export failed = %v, after %d sends", err, len(f.sent))
	}
	before, err := f.db.StatePoints(t.Context(), f.s.Run)
	if err != nil || len(before) != 2 || before[1] != f.live {
		t.Fatalf("points after the cut = %+v, %v", before, err)
	}
	f.worker.after = nil
	f.after(time.Hour)
	if _, err = p.Release(t.Context(), f.s, f.stored); err != nil {
		t.Fatal(err)
	}
	f.kept(t, before...)
	if len(f.sent) != 1 || len(f.worker.requests) != 2 {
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
			run := f.s.Run
			change(f)
			confirmation, err := f.points(t).Release(t.Context(), f.s, f.stored)
			if err == nil || confirmation != (workerrelease.Confirmation{}) || len(f.sent) != 0 {
				t.Fatalf("the release = %+v, %v, after %d sends", confirmation, err, len(f.sent))
			}
			if points, readErr := f.db.StatePoints(t.Context(), run); readErr != nil || len(points) != 1 || points[0] != f.live {
				t.Fatalf("points = %+v, %v, want the one taken while the sandbox ran", points, readErr)
			}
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

// failing is Records whose read fails once fail is set, and answers
// newest in place of the newest point once that is set.
type failing struct {
	Records
	fail   error
	newest *artifact.Point
}

func (r *failing) StatePoints(ctx context.Context, run domain.RunID) ([]artifact.Point, error) {
	if r.fail != nil {
		return nil, r.fail
	}
	points, err := r.Records.StatePoints(ctx, run)
	if err == nil && r.newest != nil && len(points) > 0 {
		points[0] = *r.newest
	}
	return points, err
}

// A release that keeps no operation yet is bound to the session's newest
// kept point: the wake it names is the wake a worker held when that
// point was read, or nothing is asked of the worker.
func TestAFreshReleaseIsOfTheWakeOfTheSessionsNewestPoint(t *testing.T) {
	refused := func(t *testing.T, f *releasing, p Points, why string) {
		t.Helper()
		if _, err := p.Release(t.Context(), f.s, f.stored); err == nil || len(f.worker.requests) != 0 || len(f.sent) != 0 {
			t.Fatalf("a release with %s = %v, after %d exports and %d sends", why, err, len(f.worker.requests), len(f.sent))
		}
		if holds, releases := count(f.log, "hold"), count(f.log, "release"); holds != 1 || releases != 1 {
			t.Fatalf("a release with %s held the session %d times and released it %d", why, holds, releases)
		}
	}

	// No point was ever taken of the session.
	none := &releasing{trial: newTrial(t)}
	none.s.CreateID = "create0000000001"
	with := newReleasing(t)
	none.stored = with.stored
	none.stored.DB, none.stored.Objects = none.db, none.objects
	none.stored.Admitted.Statement.Session = string(none.s.Run)
	none.worker.stopped, none.worker.checkout = true, "flattened"
	refused(t, none, none.points(t), "no point of the session")

	// The newest point is of another wake than the caller names.
	wrong := newReleasing(t)
	wrong.stored.Wake = 3
	refused(t, wrong, wrong.points(t), "a point of another wake")

	// The points cannot be read: that is the release's error.
	unread := newReleasing(t)
	closed := errors.New("the database is closed")
	p := unread.points(t)
	p.Records = &failing{Records: unread.db, fail: closed}
	if _, err := p.Release(t.Context(), unread.s, unread.stored); !errors.Is(err, closed) || len(unread.worker.requests) != 0 || len(unread.sent) != 0 {
		t.Fatalf("a release with points that cannot be read = %v, after %d exports and %d sends", err, len(unread.worker.requests), len(unread.sent))
	}

	// The newest point is of an earlier generation, or of another
	// session, at the wake the caller names.
	for why, change := range map[string]func(p *artifact.Point){
		"a point of an earlier generation": func(p *artifact.Point) { p.Generation-- },
		"a point of another session":       func(p *artifact.Point) { p.Run = "run-other" },
	} {
		stale := newReleasing(t)
		newest := stale.live
		change(&newest)
		p = stale.points(t)
		p.Records = &failing{Records: stale.db, newest: &newest}
		refused(t, stale, p, why)
	}

	// A live point that was held back stored nothing: the newest point
	// is still the earlier one, at its wake, and the release is of it.
	early := newReleasing(t)
	early.worker.stopped, early.worker.lingers = false, false
	early.after(time.Minute)
	disk := early.worker.data
	early.worker.data = "agent database, a minute later"
	if _, err := early.points(t).Live(t.Context(), early.s); !errors.Is(err, workerrecovery.ErrTooSoon) {
		t.Fatalf("a live point a minute after another = %v", err)
	}
	early.worker.data = disk
	early.kept(t, early.live)
	early.worker.stopped, early.worker.lingers, early.worker.requests, early.log = true, true, nil, nil
	if _, err := early.points(t).Release(t.Context(), early.s, early.stored); err != nil || early.worker.requests[0].Finish != early.live.Wake {
		t.Fatalf("a release at the wake of the point that was kept = %v, asked with %+v", err, early.worker.requests)
	}

	// A kept operation is sent again without a point being read.
	kept := newReleasing(t)
	kept.lose = 1
	if _, err := kept.points(t).Release(t.Context(), kept.s, kept.stored); !errors.Is(err, workerrelease.ErrUnconfirmed) {
		t.Fatalf("a release whose answer was lost = %v", err)
	}
	p = kept.points(t)
	p.Records = &failing{Records: kept.db, fail: errors.New("the database is closed")}
	if _, err := p.Release(t.Context(), kept.s, kept.stored); err != nil || len(kept.sent) != 2 || len(kept.worker.requests) != 1 {
		t.Fatalf("a kept release with points that cannot be read = %v, after %d sends and %d exports", err, len(kept.sent), len(kept.worker.requests))
	}
	if _, err := p.Release(t.Context(), kept.s, kept.stored); err != nil || len(kept.sent) != 2 {
		t.Fatalf("a confirmed release with points that cannot be read = %v, after %d sends", err, len(kept.sent))
	}
}

// One hold of the session covers the point, the stop, the work on the
// checkout and the release: the wake the point returned is the wake the
// release names, and nothing is asked of the worker without the hold.
func TestOneHoldOfTheSessionCoversThePointAndTheRelease(t *testing.T) {
	f := &releasing{trial: newTrial(t)}
	with := newReleasing(t)
	f.s.CreateID = "create0000000001"
	f.stored = with.stored
	f.stored.DB, f.stored.Objects = f.db, f.objects
	f.stored.Admitted.Statement.Session = string(f.s.Run)
	f.worker.checkout = "the session's checkout, flattened"
	sent := 0
	f.stored.Send = func(_ context.Context, op workerrelease.Operation) (workerrelease.Confirmation, error) {
		sent++
		digest, err := workerrelease.OperationDigest(op)
		return workerrelease.Confirmation{ID: op.ID, OperationDigest: digest}, err
	}
	held, asked := false, 0
	p := f.points(t)
	p.Hold = func(context.Context, domain.RunID) (func(), error) {
		asked++
		if !held {
			return nil, errors.New("the session is not held for the sequence")
		}
		return func() {}, nil
	}

	// Outside the hold nothing is asked of the worker.
	if _, err := p.Live(t.Context(), f.s); err == nil || len(f.worker.requests) != 0 {
		t.Fatalf("a point outside the session's hold = %v, after %d exports", err, len(f.worker.requests))
	}

	held = true
	point, err := p.Live(t.Context(), f.s)
	if err != nil {
		t.Fatal(err)
	}
	// The sandbox stops, and the caller finishes its work on the checkout
	// while the worker keeps the sandbox up.
	f.worker.stopped, f.worker.clean, f.worker.lingers = true, true, true
	f.stored.Wake = point.Wake
	confirmation, err := p.Release(t.Context(), f.s, f.stored)
	if err != nil || confirmation.ID != f.stored.ID || sent != 1 {
		t.Fatalf("the release inside the hold = %+v, %v, after %d sends", confirmation, err, sent)
	}
	if last := f.worker.requests[len(f.worker.requests)-1]; last.Finish != point.Wake || last.Kind != fleetsession.ExportParked {
		t.Fatalf("the worker was asked %+v, want the stopped sandbox finished at wake %d", last, point.Wake)
	}
	held = false
	if asked != 3 {
		t.Fatalf("the hold was asked for %d times, want once by each call", asked)
	}
}

// A sandbox that stopped at a later wake than its last live point is stored
// at the wake it stopped at, as a stopped point with a time of its own, and
// is released from that point. A repeat stores nothing more.
func TestAFinishedSandboxIsReleasedFromItsOwnStoppedPoint(t *testing.T) {
	f := newReleasing(t)
	p := f.points(t)
	f.worker.wake = f.live.Wake + 1
	f.after(time.Second)
	if _, err := p.Finished(t.Context(), f.s, f.live.Wake); err == nil || !f.worker.lingers {
		t.Fatalf("a finish at the wake of the live point: %v; want it refused and the sandbox left up", err)
	}
	point, err := p.Finished(t.Context(), f.s, f.worker.wake)
	if err != nil || point.Live || point.Wake != f.worker.wake || !point.At.After(f.live.At) {
		t.Fatalf("Finished = %+v, %v; want a stopped point at wake %d after the live one", point, err, f.worker.wake)
	}
	f.after(time.Hour)
	if again, againErr := p.Finished(t.Context(), f.s, f.worker.wake); againErr != nil || again != point {
		t.Fatalf("Finished again = %+v, %v; want %+v", again, againErr, point)
	}
	f.stored.At, f.stored.Wake = point.At, point.Wake
	if _, err = p.Release(t.Context(), f.s, f.stored); err != nil {
		t.Fatal(err)
	}
	if len(f.sent) != 1 || f.sent[0].Wake != point.Wake {
		t.Fatalf("sent %+v; want one operation at wake %d", f.sent, point.Wake)
	}
}

func TestReleaseChecksStoredBytesBeforeRetry(t *testing.T) {
	for _, kind := range []string{"state", "checkout", "storage", "unselected", "corrupt"} {
		t.Run(kind, func(t *testing.T) {
			f := newReleasing(t)
			p := f.points(t)
			f.lose = 1
			if _, err := p.Release(t.Context(), f.s, f.stored); !errors.Is(err, workerrelease.ErrUnconfirmed) || len(f.sent) != 1 {
				t.Fatalf("first release: %v", err)
			}
			switch kind {
			case "state":
				f.trial.lose(t, f.sent[0].Request.Receipts[0].Manifest)
			case "checkout":
				f.trial.lose(t, sha256.Sum256([]byte(f.worker.checkout)))
			case "corrupt":
				id := sha256.Sum256([]byte(f.worker.checkout))
				if err := os.Truncate(f.objectPath(t, id), 1); err != nil {
					t.Fatal(err)
				}
			case "unselected":
				if err := f.db.UnselectParks(t.Context(), f.s.Run, []domain.RunID{f.s.Run}); err != nil {
					t.Fatal(err)
				}
			case "storage":
				f.stored.Objects = nil
			}
			if _, kept, err := p.Resume(t.Context(), f.s, f.stored); err == nil || !kept || len(f.sent) != 1 || len(f.worker.requests) != 1 {
				t.Fatalf("retry kept=%v err=%v sends=%d exports=%d", kept, err, len(f.sent), len(f.worker.requests))
			}
		})
	}
}

func TestReleaseChecksCheckoutAfterDurabilityMark(t *testing.T) {
	for _, fault := range []string{"missing block", "full disk", "interrupted"} {
		t.Run(fault, func(t *testing.T) {
			f := newReleasing(t)
			marked := false
			kept, err := workerrelease.OpenDeliveries(t.TempDir(), func(context.Context) error {
				marked = true
				switch fault {
				case "full disk":
					return syscall.ENOSPC
				case "interrupted":
					return context.Canceled
				}
				f.trial.lose(t, sha256.Sum256([]byte(f.worker.checkout)))
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			f.stored.Kept = kept
			if _, err := f.points(t).Release(t.Context(), f.s, f.stored); !marked || err == nil || len(f.sent) != 0 {
				t.Fatalf("marked=%v err=%v sends=%d", marked, err, len(f.sent))
			}
		})
	}
}

func TestReleaseRejectsChangedEvidence(t *testing.T) {
	f := newReleasing(t)
	if _, err := f.points(t).Release(t.Context(), f.s, f.stored); err != nil {
		t.Fatal(err)
	}
	for _, change := range []string{"inventory", "state", "checkout", "time", "order"} {
		op := f.sent[0]
		op.Request.Receipts = slices.Clone(op.Request.Receipts)
		switch change {
		case "order":
			slices.Reverse(op.Request.Receipts)
		case "inventory":
			op.InventoryDigest[0] ^= 1
		case "state":
			op.Request.Receipts[0].Manifest[0] ^= 1
		case "checkout":
			op.Request.Receipts[1].Manifest[0] ^= 1
		case "time":
			op.Request.Receipts[1].At = op.Request.Receipts[1].At.Add(time.Second)
		}
		if err := workercapture.VerifyStored(t.Context(), f.db, f.objects, op); err == nil {
			t.Errorf("accepted changed %s", change)
		}
	}
}

func TestReleaseRequiresAReturnableCheckout(t *testing.T) {
	f := newReleasing(t)
	f.stored.Readable = false
	if _, err := f.points(t).Release(t.Context(), f.s, f.stored); err == nil || len(f.sent) != 0 {
		t.Fatalf("release: %v, sends: %d", err, len(f.sent))
	}
}
