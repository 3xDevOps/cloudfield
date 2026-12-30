package workerlifecycle

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/fleetsession"
	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/workerplacement"
	"github.com/cloudfield-ai/cloudfield/internal/workerrelease"
)

type onePoint artifact.Point

func TestStoppedReleasePreparation(t *testing.T) {
	f, w, kept := newSaving(t)
	w.vms[0].Wake = 2
	staged := errors.New("stage declined")
	stages := 0
	intent := StoppedRelease{
		Worker: "worker-a", Generation: 1, CreateID: "create-1", Epoch: f.life.cfg.Scope.Epoch, Wake: 2, At: kept.point.At,
		Stage: func(context.Context, artifact.Capture) error { stages++; return staged },
		Approve: func(context.Context, workerrelease.Operation, artifact.Point, artifact.Park) (artifact.Digest, error) {
			t.Fatal("premature decision")
			return artifact.Digest{}, nil
		},
	}
	for _, at := range []time.Time{kept.point.At.Add(-time.Second), kept.point.At} {
		intent.At = at
		if _, err := f.life.ReleaseStopped(t.Context(), testRun, intent); !errors.Is(err, ErrState) || len(w.calls) != 0 || stages != 0 {
			t.Fatalf("old intent: %v, %d calls, %d stages", err, len(w.calls), stages)
		}
	}
	intent.At = testNow
	w.onCall = func(op string) {
		if op != "pause" {
			t.Fatalf("first call: %s", op)
		}
		w.vms[0].Paused = true
		w.err = errors.New("pause answer lost")
	}
	if _, err := f.life.ReleaseStopped(t.Context(), testRun, intent); err == nil || len(w.calls) != 1 || stages != 0 {
		t.Fatalf("unanswered pause: %v, %d calls, %d stages", err, len(w.calls), stages)
	}
	w.onCall, w.err = nil, nil
	if _, err := f.life.ReleaseStopped(t.Context(), testRun, intent); !errors.Is(err, staged) || len(w.calls) < 2 || w.calls[1].GetOpId() != w.calls[0].GetOpId() || stages != 1 {
		t.Fatalf("repeat: %v, %d calls, %d stages", err, len(w.calls), stages)
	}
	f.want(t, store.WorkerPlacement{State: store.WorkerPlaced, Worker: "worker-a", Generation: 1})
}

func (p onePoint) StatePoints(context.Context, domain.RunID) ([]artifact.Point, error) {
	return []artifact.Point{artifact.Point(p)}, nil
}

// An end whose answer was lost, also to a restart of this server, is asked
// again as the same release until the machine confirms it.
func TestAnEndGoesOnWithTheSameRelease(t *testing.T) {
	t.Parallel()
	f, op, _ := keptReleaseAs(t, "end-"+string(testRun)+"-1-7", false, false)
	f.life.cfg.Points = onePoint{Capture: artifact.Capture{Run: testRun, Generation: 1, Wake: 7, At: testNow.Add(-time.Minute)}}
	h := Hosts{Life: f.life, Ends: true}
	destroy := &hostpb.CallRequest{OpId: "op-1", RunId: string(testRun), Generation: 1, Op: "destroy"}
	w := f.workers["worker-a"]
	w.release = loseRelease
	if _, err := h.Call(t.Context(), "worker-a", destroy); !errors.Is(err, workerrelease.ErrUnconfirmed) {
		t.Fatalf("an end with no answer: %v; want ErrUnconfirmed", err)
	}
	f.want(t, store.WorkerPlacement{State: store.WorkerReleasing, Worker: "worker-a", Generation: 1})
	w.release = confirmRelease
	for range 2 {
		if reply, err := h.Call(t.Context(), "worker-a", destroy); err != nil || reply.GetStatus() != hostcall.StatusDone {
			t.Fatalf("the end again = %v, %v; want done", reply, err)
		}
	}
	f.want(t, store.WorkerPlacement{State: store.WorkerUnplaced, Generation: 1})
	if len(w.released) != 2 || w.released[0].ID != op.ID || w.released[1].ID != op.ID {
		t.Fatalf("the machine was sent %+v; want the kept release twice", w.released)
	}
}

// A sandbox that was made and never started is discarded, and leaves the
// session free to have its next one made. One the machine does not discard
// stays placed.
func TestAnEndDiscardsASandboxThatNeverStarted(t *testing.T) {
	t.Parallel()
	placed := store.WorkerPlacement{State: store.WorkerPlaced, Worker: "worker-a", Generation: 1}
	f := newFixture(t)
	f.records.placements[testRun], f.records.made = placed, 1
	f.placer.reservation, f.placer.reserved = selected(1), true
	f.placer.reservation.Create.State = hostcall.StatusDone
	f.unstageErr = errors.New("it may have started")
	if err := f.life.End(t.Context(), testRun); !errors.Is(err, f.unstageErr) {
		t.Fatalf("End = %v; want the machine's refusal", err)
	}
	f.want(t, placed)
	f.unstageErr = nil
	if err := f.life.End(t.Context(), testRun); err != nil {
		t.Fatal(err)
	}
	f.want(t, store.WorkerPlacement{State: store.WorkerUnplaced, Generation: 1})
	if f.records.made != 0 {
		t.Fatalf("generation %d is still recorded as made", f.records.made)
	}
}

// The release waits for the stopped sandbox to be stored at the wake its
// machine lists after the stop. Until then the session stays placed.
func TestAnEndStoresTheSandboxAtTheWakeItStoppedAt(t *testing.T) {
	t.Parallel()
	placed := store.WorkerPlacement{State: store.WorkerPlaced, Worker: "worker-a", Generation: 1}
	f := newFixture(t)
	f.records.placements[testRun], f.records.made = placed, 1
	f.placer.reservation, f.placer.reserved = selected(1), true
	f.placer.reservation.Create.State, f.placer.reservation.Boot.State = hostcall.StatusDone, hostcall.StatusDone
	f.life.cfg.Points = onePoint{Capture: artifact.Capture{Run: testRun, Generation: 1, Wake: 7, At: testNow.Add(-time.Minute), Live: true}}
	w := f.workers["worker-a"]
	w.vms = []*hostpb.VMState{{RunId: string(testRun), Generation: 1, Booted: true, UnitActive: true, Exited: true, Wake: 8}}
	if err := f.life.End(t.Context(), testRun); err == nil {
		t.Fatal("an end whose sandbox could not be stored succeeded")
	}
	if len(w.exports) != 1 || w.exports[0].Kind != fleetsession.ExportStopped || w.exports[0].Finish != 8 {
		t.Fatalf("the machine was asked for %+v; want the stopped disk at wake 8", w.exports)
	}
	f.want(t, placed)
	if len(w.released) != 0 {
		t.Fatalf("a release was sent: %+v", w.released)
	}
}

func TestAFailedStopKeepsTheLiveSessionsStreams(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	placed := store.WorkerPlacement{State: store.WorkerPlaced, Worker: "worker-a", Generation: 1}
	f.records.placements[testRun], f.records.made = placed, 1
	f.placer.reservation, f.placer.reserved = selected(1), true
	f.placer.reservation.Create.State, f.placer.reservation.Boot.State = hostcall.StatusDone, hostcall.StatusDone
	w := f.workers["worker-a"]
	w.status, w.text = hostcall.StatusFailed, "cannot read the unit state"
	vm := &hostpb.VMState{RunId: string(testRun), Generation: 1, Booted: true, UnitActive: true, Wake: 8}
	w.vms = []*hostpb.VMState{vm}
	if err := f.life.End(t.Context(), testRun); !errors.Is(err, ErrUnsettled) {
		t.Fatalf("End with the sandbox running: %v", err)
	}
	f.want(t, placed)
	if len(f.routes) != 0 || len(w.exports) != 0 {
		t.Fatalf("live sandbox: routes %v, exports %+v", f.routes, w.exports)
	}
	// The worker can refuse a second stop because the sandbox has since exited.
	w.status, w.text, vm.Exited = hostcall.StatusRefused, "already stopped", true
	if err := f.life.End(t.Context(), testRun); err == nil {
		t.Fatal("End succeeded without a stored disk")
	}
	if len(f.routes) != 1 || f.routes[0] != "end "+string(testRun)+" 1" || len(w.exports) != 1 || w.exports[0].Finish != vm.Wake {
		t.Fatalf("stopped sandbox: routes %v, exports %+v", f.routes, w.exports)
	}
}

// A generation that was reserved with no create prepared is given up. One
// with a create that may have left stays as it is.
func TestAnEndGivesUpAGenerationNoCreateWasPreparedFor(t *testing.T) {
	t.Parallel()
	placing := store.WorkerPlacement{State: store.WorkerPlacing, Generation: 1}
	f := newFixture(t)
	f.records.placements[testRun] = placing
	f.placer.reservation, f.placer.reserved = selected(1), true
	f.placer.reservation.Create.State = hostcall.StatusInterrupted
	if err := f.life.End(t.Context(), testRun); !errors.Is(err, ErrUnsettled) {
		t.Fatalf("End with a create that may have left: %v; want ErrUnsettled", err)
	}
	f.want(t, placing)
	f.placer.reservation, f.placer.reserved = workerplacement.Reservation{}, false
	if err := f.life.End(t.Context(), testRun); err != nil {
		t.Fatal(err)
	}
	f.want(t, store.WorkerPlacement{State: store.WorkerUnplaced, Generation: 1})
}

// A session is given back only while its create has not left. What was
// staged for it is discarded first.
func TestASessionIsGivenBackOnlyBeforeItsCreateLeft(t *testing.T) {
	t.Parallel()
	placing := store.WorkerPlacement{State: store.WorkerPlacing, Generation: 1}
	f := newFixture(t)
	f.records.placements[testRun] = placing
	f.placer.reservation, f.placer.reserved = selected(1), true
	f.placer.reservation.Create.State = hostcall.StatusInterrupted
	if err := f.life.GiveBack(t.Context(), testRun); !errors.Is(err, ErrUnsettled) {
		t.Fatalf("GiveBack once the create left: %v; want ErrUnsettled", err)
	}
	f.want(t, placing)
	f.placer.reservation.Create.State = ""
	if err := f.life.GiveBack(t.Context(), testRun); err != nil {
		t.Fatal(err)
	}
	if _, still := f.records.placements[testRun]; still || len(f.unstaged) != 1 || f.placer.abandoned != 1 || !f.unstaged[0].Closed {
		t.Fatalf("placements %+v, discards %+v, abandoned %d; want none left and one discard of the closed create", f.records.placements, f.unstaged, f.placer.abandoned)
	}
}

// A pause or a resume whose answer was lost is asked again before the stop,
// which the session's record takes only after it.
func TestAnEndFirstSettlesACallWithNoAnswer(t *testing.T) {
	t.Parallel()
	for _, op := range []string{"pause", "resume", "boot"} {
		f := newFixture(t)
		f.records.placements[testRun], f.records.made = store.WorkerPlacement{State: store.WorkerPlaced, Worker: "worker-a", Generation: 1}, 1
		f.placer.reservation, f.placer.reserved = selected(1), true
		f.placer.reservation.Create.State, f.placer.reservation.Boot.State = hostcall.StatusDone, hostcall.StatusDone
		f.records.calls, f.records.open = []store.WorkerCall{{ID: "call-lost", Seq: 4, Op: op}}, true
		w := f.workers["worker-a"]
		w.vms = []*hostpb.VMState{{RunId: string(testRun), Generation: 1, Booted: true, Exited: true, Wake: 3}}
		// The fixture's machine sends no disk: the end gets as far as asking.
		_ = f.life.End(t.Context(), testRun)
		if len(w.calls) != 2 || w.calls[0].GetOpId() != "call-lost" || w.calls[0].GetOp() != op || w.calls[1].GetOp() != "stop" || len(w.exports) != 1 {
			t.Fatalf("%s: calls %v, exports %+v; want the same call again, then the stop, then the disk", op, w.calls, w.exports)
		}
	}
}

func TestAnInterruptedEndGivesBackTheHoldBeforeUnplacing(t *testing.T) {
	for name, worker := range map[string]string{"selected": "worker-a", "no selection stored": ""} {
		for _, retry := range []string{"end", "reconcile", "create"} {
			t.Run(retry+"/"+name, func(t *testing.T) {
				t.Parallel()
				f := newFixture(t)
				placing := store.WorkerPlacement{State: store.WorkerPlacing, Generation: 1}
				f.records.placements[testRun] = placing
				f.placer.reservation = workerplacement.Reservation{
					Held: true, Worker: worker,
					Request: workerplacement.Request{Session: string(testRun), Generation: 1, CreateID: "create-1"},
				}
				f.placer.reserved = true
				f.placer.abandonErr = errors.New("cannot persist the release")
				if err := f.life.End(t.Context(), testRun); !errors.Is(err, f.placer.abandonErr) || !f.placer.reservation.Closed || len(f.unstaged) != 0 {
					t.Fatalf("first End: %v, closed %v, discards %d", err, f.placer.reservation.Closed, len(f.unstaged))
				}
				f.want(t, placing)
				f.placer.abandonErr = nil
				switch retry {
				case "end":
					if err := f.life.End(t.Context(), testRun); err != nil {
						t.Fatal(err)
					}
				case "reconcile":
					if _, err := f.life.Reconcile(t.Context()); err != nil {
						t.Fatal(err)
					}
				case "create":
					f.placer.err = workerplacement.ErrExpired
					if _, err := f.life.Create(t.Context(), testRun, &hostpb.HostSpec{}, "std", testNow.Add(time.Hour)); !errors.Is(err, workerplacement.ErrExpired) {
						t.Fatal(err)
					}
				}
				f.want(t, store.WorkerPlacement{State: store.WorkerUnplaced, Generation: 1})
				if f.placer.abandoned != 2 || (len(f.unstaged) > 0) != (worker != "") || len(f.placer.created) != 0 {
					t.Fatalf("release attempts %d, discards %d, creates %d", f.placer.abandoned, len(f.unstaged), len(f.placer.created))
				}
			})
		}
	}
}
