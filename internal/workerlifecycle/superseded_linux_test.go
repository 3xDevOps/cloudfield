package workerlifecycle

import (
	"errors"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/workerplacement"
)

// A first create whose generation the team's controller reserved at an
// earlier epoch is never asked for under that reservation. The session is
// held at its generation while nothing shows that the earlier create left
// nothing, and resumes at the next generation once that is shown: the
// earlier reservation is neither selected, staged, sent, closed, settled
// nor discarded, and stays as it was stored.
func TestAFirstCreateOfAnEarlierEpochResumesOnlyOnProof(t *testing.T) {
	t.Parallel()
	end := testNow.Add(time.Hour)
	for name, start := range map[string]store.WorkerPlacement{
		"before its generation was recorded": {State: store.WorkerUnplaced},
		"while placing":                      {State: store.WorkerPlacing, Generation: 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			f.records.placements[testRun] = start
			old := selected(1)
			old.Create.State = workerplacement.Sent
			f.placer.reservation, f.placer.reserved, f.placer.earlier = old, true, true
			f.leftErr = errors.New("its worker is not confirmed lost")

			for range 2 {
				_, err := f.life.Create(t.Context(), testRun, &hostpb.HostSpec{}, "std", end)
				if !errors.Is(err, ErrUnsettled) || !errors.Is(err, workerplacement.ErrSuperseded) {
					t.Fatalf("Create with nothing shown of the earlier create: %v; want ErrUnsettled of ErrSuperseded", err)
				}
			}
			f.want(t, store.WorkerPlacement{State: store.WorkerPlacing, Generation: 1})
			if len(f.left) != 2 || f.left[0] != old || f.left[1] != old || len(f.records.causes) != 0 {
				t.Fatalf("asked of %+v and unplaced for %v; want the earlier reservation asked of twice and no unplace", f.left, f.records.causes)
			}

			f.leftErr = nil
			_, err := f.life.Create(t.Context(), testRun, &hostpb.HostSpec{}, "std", end)
			if errors.Is(err, ErrUnsettled) || !errors.Is(err, workerplacement.ErrSuperseded) {
				t.Fatalf("Create once the earlier create is shown to have left nothing: %v; want ErrSuperseded, settled", err)
			}
			f.want(t, store.WorkerPlacement{State: store.WorkerUnplaced, Generation: 1})
			if len(f.records.causes) != 1 || f.records.causes[0] != CauseNotMade {
				t.Fatalf("unplaced for %v; want %q", f.records.causes, CauseNotMade)
			}
			p := f.placer
			if p.reservation != old || p.selects != 0 || len(p.created) != 0 || p.settled != 0 || len(f.staged) != 0 || len(f.unstaged) != 0 {
				t.Fatalf("under the earlier reservation, now %+v: %d selections, creates %+v, %d settled, %d staged, %d discarded; want none", p.reservation, p.selects, p.created, p.settled, len(f.staged), len(f.unstaged))
			}

			// The next generation is this controller's own.
			p.reservation, p.earlier = selected(2), false
			got, err := f.life.Create(t.Context(), testRun, &hostpb.HostSpec{}, "std", end)
			if err != nil || got != (store.WorkerPlacement{State: store.WorkerPlaced, Worker: "worker-a", Generation: 2}) {
				t.Fatalf("the next Create = %+v, %v; want placed at generation 2", got, err)
			}
			if len(p.created) != 1 || p.created[0].Generation != 2 || len(f.left) != 3 {
				t.Fatalf("creates %+v after %d asks of the earlier one; want one create, of generation 2", p.created, len(f.left))
			}
		})
	}
}

// A sandbox this controller's record has placed is not unplaced because
// its reservation is of an earlier epoch: nothing here reads that it left
// nothing, and its first boot is refused as the placer refuses it.
func TestAPlacedSandboxOfAnEarlierEpochStaysPlaced(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	placed := store.WorkerPlacement{State: store.WorkerPlaced, Worker: "worker-a", Generation: 1}
	f.records.placements[testRun] = placed
	f.placer.reservation, f.placer.reserved, f.placer.earlier = selected(1), true, true
	f.placer.reply, f.placer.err = nil, workerplacement.ErrSuperseded
	if got, err := f.life.Create(t.Context(), testRun, &hostpb.HostSpec{}, "std", testNow.Add(time.Hour)); err != nil || got != placed {
		t.Fatalf("Create of a placed session = %+v, %v; want it as it is", got, err)
	}
	if err := f.life.FirstBoot(t.Context(), testRun); !errors.Is(err, ErrUnsettled) || !errors.Is(err, workerplacement.ErrSuperseded) {
		t.Fatalf("FirstBoot under an earlier epoch's reservation: %v; want ErrUnsettled of ErrSuperseded", err)
	}
	f.want(t, placed)
	if len(f.left) != 0 || len(f.records.causes) != 0 {
		t.Fatalf("asked of %+v and unplaced for %v; want neither", f.left, f.records.causes)
	}
}

// A started sandbox of an earlier epoch is only taken off its worker. It
// is stopped once the admission kept of exactly its create answers, which
// the caller reads from the worker's own record, and not before. It is
// never paused, resumed or booted under that reservation.
func TestAStartedSandboxOfAnEarlierEpochIsOnlyStopped(t *testing.T) {
	t.Parallel()
	placed := store.WorkerPlacement{State: store.WorkerPlaced, Worker: "worker-a", Generation: 1}
	started := selected(1)
	started.Create.State = hostcall.StatusDone
	started.Boot = workerplacement.Call{ID: "boot-1", Seq: 3, State: hostcall.StatusDone}
	earlier := func(t *testing.T) *fixture {
		f := newFixture(t)
		f.records.placements[testRun] = placed
		f.placer.reservation, f.placer.reserved, f.placer.earlier = started, true, true
		return f
	}
	t.Run("not while its worker's record does not answer", func(t *testing.T) {
		t.Parallel()
		f := earlier(t)
		if _, err := f.life.Stop(t.Context(), testRun); !errors.Is(err, workerplacement.ErrSuperseded) {
			t.Fatalf("Stop with no admission kept: %v; want ErrSuperseded", err)
		}
		if _, err := f.life.Release(t.Context(), testRun, Work{ID: "release-1", At: testNow, Wake: 1}); !errors.Is(err, workerplacement.ErrSuperseded) {
			t.Fatalf("Release with no admission kept: %v; want ErrSuperseded", err)
		}
		if calls := f.workers["worker-a"].calls; len(calls) != 0 || len(f.routes) != 0 {
			t.Fatalf("calls on the worker %v, routes %q; want none", calls, f.routes)
		}
		f.want(t, placed)
	})
	t.Run("once it does, and nothing else", func(t *testing.T) {
		t.Parallel()
		f := earlier(t)
		f.admitErr = nil
		for name, call := range map[string]func() error{
			"Pause":  func() error { _, err := f.life.Pause(t.Context(), testRun); return err },
			"Resume": func() error { return f.life.Resume(t.Context(), testRun) },
			"Boot":   func() error { return f.life.Boot(t.Context(), testRun) },
		} {
			if err := call(); !errors.Is(err, workerplacement.ErrSuperseded) {
				t.Fatalf("%s of a sandbox of an earlier epoch: %v; want ErrSuperseded", name, err)
			}
		}
		if calls := f.workers["worker-a"].calls; len(calls) != 0 {
			t.Fatalf("calls on the worker %v; want none before the stop", calls)
		}
		// The stop is done; the point it owes cannot be stored here.
		_, _ = f.life.Stop(t.Context(), testRun)
		calls := f.workers["worker-a"].calls
		if len(calls) != 1 || calls[0].GetOp() != "stop" || calls[0].GetGeneration() != 1 {
			t.Fatalf("calls on the worker %v; want the one stop of generation 1", calls)
		}
		p := f.placer
		if p.reservation != started || p.selects != 0 || len(p.created) != 0 || len(p.booted) != 0 || p.settled != 0 || len(f.staged) != 0 || len(f.unstaged) != 0 {
			t.Fatalf("under the earlier reservation, now %+v: %d selections, creates %+v, boots %v, %d settled, %d staged, %d discarded; want none", p.reservation, p.selects, p.created, p.booted, p.settled, len(f.staged), len(f.unstaged))
		}
		f.want(t, placed)
	})
}

// Reconcile unplaces a session placing at a generation of an earlier
// epoch only once that create is shown to have left nothing, and says
// what it read until then.
func TestReconcileMovesOnFromAnEarlierEpochOnlyOnProof(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	placing := store.WorkerPlacement{State: store.WorkerPlacing, Generation: 1}
	f.records.placements[testRun] = placing
	old := selected(1)
	old.Create.State = workerplacement.Sent
	f.placer.reservation, f.placer.reserved, f.placer.earlier = old, true, true
	f.leftErr = errors.New("its worker is not confirmed lost")
	findings, err := f.life.Reconcile(t.Context())
	if err != nil || len(findings) != 1 || findings[0].Now != placing || findings[0].Note == "" {
		t.Fatalf("Reconcile with nothing shown = %+v, %v; want one finding that leaves the session placing", findings, err)
	}
	f.want(t, placing)
	f.leftErr = nil
	unplaced := store.WorkerPlacement{State: store.WorkerUnplaced, Generation: 1}
	if findings, err = f.life.Reconcile(t.Context()); err != nil || len(findings) != 1 || findings[0].Was != placing || findings[0].Now != unplaced {
		t.Fatalf("Reconcile once it left nothing = %+v, %v; want the session unplaced at generation 1", findings, err)
	}
	f.want(t, unplaced)
	if p := f.placer; p.reservation != old || p.settled != 0 || len(f.unstaged) != 0 || len(f.records.causes) != 1 || f.records.causes[0] != CauseNotMade {
		t.Fatalf("the earlier reservation is %+v, %d settled, %d discarded, unplaced for %v; want it untouched and one %q", p.reservation, p.settled, len(f.unstaged), f.records.causes, CauseNotMade)
	}
}
