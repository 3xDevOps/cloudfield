package workerpoint

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

func TestATriggerWithNoIntervalAsksNothing(t *testing.T) {
	trigger := Trigger{Awake: func(context.Context) ([]domain.RunID, error) {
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
	gone := f.s
	gone.Worker = "second"
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	rounds := 0
	var saved []time.Time
	trigger := Trigger{
		Every: 5 * time.Millisecond, AtOnce: 1, Now: func() time.Time { return f.now },
		Awake: func(context.Context) ([]domain.RunID, error) {
			rounds++
			switch rounds {
			case 1:
				return nil, errors.New("the records cannot be read")
			case 2:
				return []domain.RunID{"gone", f.s.Run}, nil
			}
			f.after(10 * time.Minute)
			if rounds == 4 {
				cancel()
			}
			return []domain.RunID{f.s.Run}, nil
		},
		Save: func(ctx context.Context, run domain.RunID) error {
			s := f.s
			if run != s.Run {
				s = gone
			}
			_, err := p.Live(ctx, s)
			return err
		},
		Saved: func(run domain.RunID, at time.Time) {
			if run != f.s.Run {
				t.Errorf("session %s, which was not saved, is told as saved", run)
			}
			saved = append(saved, at)
		},
	}
	if err := trigger.Run(ctx); err != nil {
		t.Fatal(err)
	}
	// The disk did not change after the first save: the second sent none of
	// it, kept the same point, and still moved the time of the last save.
	points, err := f.db.StatePoints(t.Context(), f.s.Run)
	if err != nil || len(points) != 1 || !points[0].Live || !points[0].At.Equal(time.Unix(600, 0)) {
		t.Fatalf("points = %+v, %v", points, err)
	}
	if want := []time.Time{time.Unix(600, 0).UTC(), time.Unix(1200, 0).UTC()}; !slices.Equal(saved, want) {
		t.Fatalf("saved at %v, want %v", saved, want)
	}
	if f.worker.read != int64(len(f.worker.data)) {
		t.Fatalf("two saves of one disk of %d bytes read %d", len(f.worker.data), f.worker.read)
	}
}
