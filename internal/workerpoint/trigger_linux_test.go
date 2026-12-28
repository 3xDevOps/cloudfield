package workerpoint

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func TestATriggerWithNoIntervalAsksNothing(t *testing.T) {
	trigger := Trigger{Awake: func(context.Context) ([]Awake, error) {
		t.Error("a trigger that is off listed its sessions")
		return nil, nil
	}}
	for _, every := range []time.Duration{0, -time.Second} {
		trigger.Every = every
		if err := trigger.Run(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if err := (Trigger{Every: time.Millisecond}).Run(t.Context()); err == nil {
		t.Fatal("a trigger with an interval and nothing to save with ran")
	}
}

func TestATriggerSavesEachAwakeSessionAndGoesOnPastOneThatFails(t *testing.T) {
	f := newTrial(t)
	p := f.points(t)
	p.KeepLive = true
	gone := f.s
	gone.Worker = "second"
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	// mu is held by each save, and while the clock moves.
	var mu sync.Mutex
	rounds, saved, later := 0, 0, false
	trigger := Trigger{
		Every: 5 * time.Millisecond, AtOnce: 1,
		Awake: func(context.Context) ([]Awake, error) {
			mu.Lock()
			defer mu.Unlock()
			if rounds++; rounds == 1 {
				return nil, errors.New("the records cannot be read")
			}
			if saved == 1 && !later {
				later = true
				f.after(10 * time.Minute)
			}
			if saved >= 2 {
				cancel()
			}
			return []Awake{{Run: "gone", Worker: "second"}, {Run: f.s.Run, Worker: f.s.Worker}}, nil
		},
		Save: func(ctx context.Context, run domain.RunID) error {
			mu.Lock()
			defer mu.Unlock()
			s := f.s
			if run != s.Run {
				s = gone
			}
			_, err := p.Live(ctx, s)
			if err == nil {
				saved++
			}
			return err
		},
	}
	if err := trigger.Run(ctx); err != nil {
		t.Fatal(err)
	}
	// The disk did not change after the first save: the later ones sent none
	// of it and kept the same point.
	points, err := f.db.StatePoints(t.Context(), f.s.Run)
	if err != nil || len(points) != 1 || !points[0].Live || !points[0].At.Equal(time.Unix(600, 0)) {
		t.Fatalf("points = %+v, %v", points, err)
	}
	if f.worker.read != int64(len(f.worker.data)) {
		t.Fatalf("%d saves of one disk of %d bytes read %d", saved, len(f.worker.data), f.worker.read)
	}
}

// Each worker's sessions are saved at that worker's own pace.
func TestATriggerSavesTheSessionsOfEachWorkerApart(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	var slow, quick atomic.Int32
	trigger := Trigger{
		Every: time.Millisecond, AtOnce: 1,
		Awake: func(context.Context) ([]Awake, error) {
			return []Awake{{Run: "slow-1", Worker: "a"}, {Run: "slow-2", Worker: "a"}, {Run: "quick", Worker: "b"}}, nil
		},
		Save: func(ctx context.Context, run domain.RunID) error {
			if run == "quick" {
				if quick.Add(1) == 3 {
					cancel()
				}
				return nil
			}
			slow.Add(1)
			<-ctx.Done()
			return ctx.Err()
		},
	}
	if err := trigger.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if quick.Load() < 3 || slow.Load() > 1 {
		t.Fatalf("worker b's session was saved %d times and %d saves began on worker a; want 3, and one at a time", quick.Load(), slow.Load())
	}
}
