package workerlifecycle

import (
	"errors"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/workerplacement"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// A worker's list alone places nothing: a create that left and has no
// answer stored stays placing while nothing of the worker's own record
// says that exactly that create made the sandbox, whole.
func TestReconcilePlacesNothingOnAListAlone(t *testing.T) {
	t.Parallel()
	for name, vm := range map[string]*hostpb.VMState{
		"listed":           {RunId: string(testRun), Generation: 1},
		"listed, not made": {RunId: string(testRun), Generation: 1, Partial: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			placing := store.WorkerPlacement{State: store.WorkerPlacing, Generation: 1}
			f.records.placements[testRun] = placing
			f.placer.reservation, f.placer.reserved = selected(1), true
			f.placer.reservation.Create.State = workerplacement.Sent
			f.workers["worker-a"].vms = []*hostpb.VMState{vm}
			findings, err := f.life.Reconcile(t.Context())
			if err != nil || len(findings) != 1 || findings[0].Now != placing {
				t.Fatalf("Reconcile = %+v, %v; want the session left placing", findings, err)
			}
			f.want(t, placing)
		})
	}
}

// A create that never left before its time to start had passed made
// nothing: once its worker confirmed that it holds nothing staged for it,
// the session is unplaced with the generation used, and the next create
// takes the one after.
func TestAnUnsentCreatePastItsTimeIsDiscardedAndAskedAnew(t *testing.T) {
	t.Parallel()
	end := testNow.Add(time.Hour)
	f := newFixture(t)
	f.placer.reservation, f.placer.reserved = selected(1), true
	f.placer.reservation.Request.CreateBy = signed.At(testNow.Add(-time.Second))
	f.placer.reply, f.placer.err = nil, workerplacement.ErrExpired
	if _, err := f.life.Create(t.Context(), testRun, &hostpb.HostSpec{}, "std", end); !errors.Is(err, workerplacement.ErrExpired) {
		t.Fatalf("Create: %v; want ErrExpired", err)
	}
	f.want(t, store.WorkerPlacement{State: store.WorkerUnplaced, Generation: 1})
	if len(f.unstaged) != 1 || len(f.records.causes) != 1 || f.records.causes[0] != CauseNotMade {
		t.Fatalf("discards %d, unplaced for %v; want one discard and %q", len(f.unstaged), f.records.causes, CauseNotMade)
	}
	f.placer.reply, f.placer.err = &hostpb.CallReply{Status: hostcall.StatusDone}, nil
	f.placer.reservation = selected(2)
	if got, err := f.life.Create(t.Context(), testRun, &hostpb.HostSpec{}, "std", end); err != nil || got.Generation != 2 {
		t.Fatalf("the next Create = %+v, %v; want generation 2", got, err)
	}
}

// A create that left and is asked for again past its time to start is
// sent to nobody. The session is placed on the worker's own record of
// exactly that create, which is stored as the create's answer so that its
// first boot goes out, also under a reservation that was closed since.
func TestALateCreateIsPlacedOnItsWorkersRecord(t *testing.T) {
	t.Parallel()
	placing := store.WorkerPlacement{State: store.WorkerPlacing, Generation: 1}
	placed := store.WorkerPlacement{State: store.WorkerPlaced, Worker: "worker-a", Generation: 1}
	for name, closed := range map[string]bool{"open": false, "closed": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			f.records.placements[testRun] = placing
			f.placer.reservation, f.placer.reserved = selected(1), true
			f.placer.reservation.Request.CreateBy = signed.At(testNow.Add(-time.Second))
			f.placer.reservation.Create.State, f.placer.reservation.Closed = workerplacement.Sent, closed
			f.workers["worker-a"].vms = []*hostpb.VMState{{RunId: string(testRun), Generation: 1}}
			f.madeErr = nil
			got, err := f.life.Create(t.Context(), testRun, &hostpb.HostSpec{}, "std", testNow.Add(time.Hour))
			if err != nil || got != placed {
				t.Fatalf("Create = %+v, %v; want %+v", got, err, placed)
			}
			f.want(t, placed)
			if len(f.placer.created) != 0 || f.placer.settled != 1 || len(f.unstaged) != 0 {
				t.Fatalf("creates %d, settled %d, discards %d; want no create, one settled and no discard", len(f.placer.created), f.placer.settled, len(f.unstaged))
			}
			if err = f.life.FirstBoot(t.Context(), testRun); err != nil || len(f.placer.booted) != 1 {
				t.Fatalf("FirstBoot: %v, booted %v; want generation 1", err, f.placer.booted)
			}
		})
	}
}

// A create that left is discarded only where its worker answered a list
// with no sandbox of the session, once no worker within the clock
// tolerance still admits its statement, and only on that worker's
// confirmation. A sandbox that is listed, and a worker that is silent,
// keep the session placing.
func TestALateCreateIsDiscardedOnlyPastEveryWorkersClock(t *testing.T) {
	t.Parallel()
	placing := store.WorkerPlacement{State: store.WorkerPlacing, Generation: 1}
	for name, c := range map[string]struct {
		past       time.Duration
		unstageErr error
		silent     bool
		vms        []*hostpb.VMState
		now        store.WorkerPlacement
		discards   int
	}{
		"within the tolerance":   {past: 2 * signed.ClockTolerance, now: placing},
		"past it":                {past: 2*signed.ClockTolerance + time.Second, now: store.WorkerPlacement{State: store.WorkerUnplaced, Generation: 1}, discards: 1},
		"past it, not confirmed": {past: time.Hour, unstageErr: errors.New("the session's disks are held"), now: placing, discards: 1},
		"past it, worker silent": {past: time.Hour, silent: true, now: placing},
		"past it, listed with no record of the create": {past: time.Hour, vms: []*hostpb.VMState{{RunId: string(testRun), Generation: 1}}, now: placing},
		"past it, listed as not made whole":            {past: time.Hour, vms: []*hostpb.VMState{{RunId: string(testRun), Generation: 1, Partial: true}}, now: placing},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			f.records.placements[testRun] = placing
			f.placer.reservation, f.placer.reserved = selected(1), true
			f.placer.reservation.Request.CreateBy = signed.At(testNow.Add(-c.past))
			f.placer.reservation.Create.State = workerplacement.Sent
			f.unstageErr = c.unstageErr
			f.workers["worker-a"].vms = c.vms
			if c.silent {
				f.workers["worker-a"].err = errors.New("no answer")
			}
			findings, err := f.life.Reconcile(t.Context())
			if err != nil || len(findings) != 1 || findings[0].Now != c.now {
				t.Fatalf("Reconcile = %+v, %v; want %+v", findings, err, c.now)
			}
			f.want(t, c.now)
			if len(f.unstaged) != c.discards || f.placer.settled != 0 || f.placer.reservation.Closed {
				t.Fatalf("discards %d, settled %d, closed %v; want %d discards and the reservation as it was", len(f.unstaged), f.placer.settled, f.placer.reservation.Closed, c.discards)
			}
		})
	}
}

// A held create has no time to start until its window is opened: with no
// worker held yet, and with one held and nothing sent, no clock expires
// it and nothing staged for it is discarded.
func TestAHoldWithNoWindowIsNotExpired(t *testing.T) {
	t.Parallel()
	placing := store.WorkerPlacement{State: store.WorkerPlacing, Generation: 1}
	held := workerplacement.Reservation{Held: true, Request: workerplacement.Request{Session: string(testRun), Generation: 1, CreateID: "create-1"}}
	selectedHold := held
	selectedHold.Worker, selectedHold.HoldID = "worker-a", "hold-1"
	for name, r := range map[string]workerplacement.Reservation{"no worker held": held, "a worker held": selectedHold} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			f.records.placements[testRun] = placing
			f.placer.reservation, f.placer.reserved = r, true
			findings, err := f.life.Reconcile(t.Context())
			if err != nil || len(findings) != 1 || findings[0].Now != placing {
				t.Fatalf("Reconcile = %+v, %v; want the session left placing", findings, err)
			}
			f.want(t, placing)
			if len(f.unstaged) != 0 || f.placer.reservation.Closed {
				t.Fatalf("discards %d, closed %v; want the hold as it was", len(f.unstaged), f.placer.reservation.Closed)
			}
		})
	}
}

// The controller can store a window and stop before the issuer sees it.
// The issuer still has an open-ended hold when the controller's window expires.
func TestAnExpiredUnsentCreateReturnsItsHold(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	placing := store.WorkerPlacement{State: store.WorkerPlacing, Generation: 1}
	f.records.placements[testRun] = placing
	r := selected(1)
	r.Held, r.HoldID = true, "hold-1"
	r.Request.CreateBy = signed.At(testNow.Add(-time.Second))
	f.placer.reservation, f.placer.reserved = r, true
	f.placer.abandonErr = errors.New("cannot persist the release")
	if _, err := f.life.Reconcile(t.Context()); !errors.Is(err, f.placer.abandonErr) {
		t.Fatalf("reconcile with a failed release: %v", err)
	}
	f.want(t, placing)
	f.placer.abandonErr = nil
	if _, err := f.life.Reconcile(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.want(t, store.WorkerPlacement{State: store.WorkerUnplaced, Generation: 1})
	if f.placer.abandoned != 2 || len(f.unstaged) != 1 || !f.unstaged[0].Closed {
		t.Fatalf("release attempts %d, discards %+v", f.placer.abandoned, f.unstaged)
	}
}
