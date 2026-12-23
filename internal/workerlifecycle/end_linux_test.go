package workerlifecycle

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/artifact"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/hostcall"
	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/workerrelease"
)

type onePoint artifact.Point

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
