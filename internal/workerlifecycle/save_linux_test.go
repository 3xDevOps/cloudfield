package workerlifecycle

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/artifact"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/fleetsession"
	"github.com/3xDevOps/cloudfield/internal/hostcall"
	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/workerrecovery"
	"github.com/3xDevOps/cloudfield/internal/workerrelease"
)

// heldPoint keeps one point, holds back a running sandbox's and takes a
// paused one's.
type heldPoint struct {
	noPoints
	point artifact.Point
}

func (p heldPoint) SaveState(_ context.Context, _ workerrecovery.Session, state workerrecovery.State) (artifact.Point, error) {
	if state.Capture.Live {
		return artifact.Point{}, workerrecovery.ErrTooSoon
	}
	return artifact.Point{Capture: state.Capture}, nil
}

func (p heldPoint) StatePoints(context.Context, domain.RunID) ([]artifact.Point, error) {
	return []artifact.Point{p.point}, nil
}

// newSaving is a session that runs on worker-a, which lists it and sends
// its state disk, with one point kept a minute ago.
func newSaving(t *testing.T) (*fixture, *worker, heldPoint) {
	t.Helper()
	f := newFixture(t)
	f.records.placements[testRun] = store.WorkerPlacement{State: store.WorkerPlaced, Worker: "worker-a", Generation: 1}
	f.placer.reservation, f.placer.reserved = selected(1), true
	kept := heldPoint{point: artifact.Point{Capture: artifact.Capture{Run: testRun, Generation: 1, Wake: 2, At: testNow.Add(-time.Minute), Live: true}}}
	f.life.cfg.Points, f.life.points.Recovery, f.life.points.Records = kept, kept, kept
	w := f.workers["worker-a"]
	w.vms = []*hostpb.VMState{{RunId: string(testRun), Generation: 1, Booted: true, UnitActive: true}}
	w.export = func(_ context.Context, take func(fleetsession.Export) error) error {
		kind := fleetsession.ExportLive
		if w.vms[0].GetPaused() {
			kind = fleetsession.ExportFrozen
		}
		return take(fleetsession.Export{
			Kind: kind, Instance: "vm", StateName: "state", StateTarget: "/state", Size: 1, State: strings.NewReader("x"),
			Inventory: workerrelease.Inventory{Worker: "worker-a", Booted: true, Wake: 2, Disk: artifact.Digest{1}},
		})
	}
	return f, w, kept
}

func TestACallEndsASaveThatIsUnderWay(t *testing.T) {
	t.Parallel()
	f, w, _ := newSaving(t)
	started := make(chan struct{})
	w.export = func(ctx context.Context, _ func(fleetsession.Export) error) error {
		close(started)
		<-ctx.Done()
		if _, err := f.life.Save(t.Context(), testRun, nil); !errors.Is(err, ErrState) {
			t.Errorf("a second save of a held session: %v; want ErrState", err)
		}
		return ctx.Err()
	}
	saved := make(chan error, 1)
	go func() {
		_, err := f.life.Save(t.Context(), testRun, nil)
		saved <- err
	}()
	<-started
	if err := f.life.Resume(t.Context(), testRun); err != nil {
		t.Fatalf("a call during a save: %v", err)
	}
	if err := <-saved; !errors.Is(err, context.Canceled) {
		t.Fatalf("the save a call ended: %v; want it canceled", err)
	}
}

// A save whose state disk is held back still copies the checkout, under the
// time of the disk that is kept, and says which half is the older. That of
// a paused session keeps both as they are, and names the pause.
func TestASaveCopiesTheCheckoutOfARunningAndOfAPausedSession(t *testing.T) {
	t.Parallel()
	f, w, kept := newSaving(t)
	var copied []artifact.Capture
	work := func(_ context.Context, c artifact.Capture) error {
		copied = append(copied, c)
		return nil
	}
	if pause, err := f.life.Save(t.Context(), testRun, work); pause != (Pause{}) || !errors.Is(err, workerrecovery.ErrTooSoon) {
		t.Fatalf("Save = %+v, %v; want ErrTooSoon", pause, err)
	}
	if len(copied) != 1 || copied[0] != kept.point.Capture {
		t.Fatalf("the checkout was copied under %+v; want once under %+v", copied, kept.point.Capture)
	}
	failed := errors.New("no copy")
	if _, err := f.life.Save(t.Context(), testRun, func(context.Context, artifact.Capture) error { return failed }); !errors.Is(err, failed) || errors.Is(err, workerrecovery.ErrTooSoon) {
		t.Fatalf("Save with no copy = %v; want that error", err)
	}

	// With no point to go with it nothing is copied, which is no save that
	// came too soon.
	none := heldPoint{point: artifact.Point{Capture: artifact.Capture{Run: testRun, Generation: 9}}}
	f.life.cfg.Points = none
	if _, err := f.life.Save(t.Context(), testRun, work); err == nil || errors.Is(err, workerrecovery.ErrTooSoon) || len(copied) != 1 {
		t.Fatalf("Save with no point = %v after %d copies; want an error of its own", err, len(copied))
	}
	f.life.cfg.Points = kept

	w.vms[0].Paused = true
	if pause, err := f.life.Save(t.Context(), testRun, work); pause != (Pause{1, 3}) || err != nil {
		t.Fatalf("Save of a paused session = %+v, %v; want it whole under call 3 of generation 1", pause, err)
	}
	if len(copied) != 2 || !copied[1].At.Equal(testNow) || copied[1].Wake != 2 {
		t.Fatalf("the paused session was copied under %+v", copied[1:])
	}
}

// A held session is paused, saved and kept from every other operation until
// it is let go.
func TestAHeldSessionStandsStillUntilItIsLetGo(t *testing.T) {
	t.Parallel()
	f, w, _ := newSaving(t)
	w.onCall = func(op string) { w.vms[0].Paused = op == "pause" }
	ops := func() string {
		var ops []string
		for _, c := range w.calls {
			ops = append(ops, c.GetOp())
		}
		return strings.Join(ops, " ")
	}
	var told []Pause
	pausing := func(p Pause) error {
		if strings.HasSuffix(ops(), "pause") {
			t.Error("the pause was sent before it was told")
		}
		told = append(told, p)
		return nil
	}
	copyAll := func(context.Context, artifact.Capture) error {
		if !w.vms[0].GetPaused() {
			t.Error("the checkout was copied while the session ran")
		}
		return nil
	}
	let, err := f.life.Hold(t.Context(), testRun, pausing, copyAll)
	if err != nil || ops() != "pause" || len(told) != 1 || told[0] != (Pause{1, w.calls[0].GetSeq()}) {
		t.Fatalf("Hold = %v after %q, told %+v", err, ops(), told)
	}
	if err = f.life.Resume(t.Context(), testRun); !errors.Is(err, ErrState) || !w.vms[0].GetPaused() {
		t.Fatalf("a resume of a held session: %v", err)
	}
	if err = let(t.Context(), true); err != nil || ops() != "pause resume" || f.life.Busy(testRun) {
		t.Fatalf("let go: %v after %q, busy %v", err, ops(), f.life.Busy(testRun))
	}

	// One that was paused by somebody else stays so.
	w.vms[0].Paused = true
	if let, err = f.life.Hold(t.Context(), testRun, pausing, copyAll); err != nil {
		t.Fatal(err)
	}
	if err = let(t.Context(), true); err != nil || ops() != "pause resume" || !w.vms[0].GetPaused() {
		t.Fatalf("a session paused before: %v after %q", err, ops())
	}

	// A pause its worker refused, and a copy that failed, hold nothing.
	w.vms[0].Paused = false
	w.onCall, w.status = nil, hostcall.StatusRefused
	if _, err = f.life.Hold(t.Context(), testRun, pausing, copyAll); !errors.Is(err, ErrRefused) || f.life.Busy(testRun) {
		t.Fatalf("Hold after a refused pause = %v, busy %v", err, f.life.Busy(testRun))
	}
	w.onCall, w.status = func(op string) { w.vms[0].Paused = op == "pause" }, hostcall.StatusDone
	failed := errors.New("no copy")
	if _, err = f.life.Hold(t.Context(), testRun, pausing, func(context.Context, artifact.Capture) error { return failed }); !errors.Is(err, failed) || w.vms[0].GetPaused() || f.life.Busy(testRun) {
		t.Fatalf("Hold with no copy = %v, paused %v, busy %v", err, w.vms[0].GetPaused(), f.life.Busy(testRun))
	}
}
