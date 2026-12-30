package scheduler

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func TestTimedReleaseKeepsWorkerPlacement(t *testing.T) {
	for _, phase := range []string{"before deadline", "during proof", "before park"} {
		t.Run(phase, func(t *testing.T) {
			p := &proofs{}
			e := timedEnv(t, p)
			ctx := t.Context()
			db, openErr := store.OpenDurable(filepath.Join(filepath.Dir(e.cfg.StateDir), "cloudfield.db"))
			if openErr != nil {
				t.Fatal(openErr)
			}
			t.Cleanup(func() { _ = db.Close() })
			run := e.finishedAsleep(t, 2*time.Hour)
			cid := e.cid(t, run)
			place := func() {
				now := time.Now().UTC()
				if err := db.AssignRunToWorkers(ctx, run, now); err != nil {
					t.Error(err)
					return
				}
				generation, err := db.ReserveWorkerGeneration(ctx, run, 0, now)
				if err != nil {
					t.Error(err)
					return
				}
				if err = db.PlaceRunOnWorker(ctx, run, generation, "worker-a", now); err != nil {
					t.Error(err)
				}
			}
			want := 0
			if phase == "before park" {
				p.err = &needsPark{error: errors.New("checkout needs an image")}
				e.sched.images, e.sched.parks = noImages{}, &selectionParks{}
			}
			if phase != "before deadline" {
				p.during = place
				want = 1
			} else {
				place()
			}
			waitFor(t, "worker hold", func() bool {
				e.sched.releaseIdle(ctx)
				return e.timedHold(run) == timedRemoteHold
			})
			entry := e.entryOf(run)
			e.sched.mu.Lock()
			kept := entry.end == nil && entry.containerID == cid && !entry.gone && !entry.asleepSince.IsZero() && entry.timed.Due.Equal(entry.timed.Finished.Add(time.Hour))
			e.sched.mu.Unlock()
			placement, err := db.WorkerPlacement(ctx, run)
			if !kept || p.asked() != want || e.rt.byName(string(run)) == nil || err != nil || placement.Worker != "worker-a" || placement.Generation != 1 {
				t.Fatalf("kept %v, proofs %d, placement %+v, error %v", kept, p.asked(), placement, err)
			}
			sc, err := e.sched.readSidecar(run)
			if err != nil || sc.Ending != nil || want == 1 && sc.Timed.Retry.IsZero() {
				t.Fatalf("release intent or retry incorrect: %v", err)
			}
		})
	}
}
