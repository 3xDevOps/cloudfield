package workerpoint

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/workerrecovery"
)

// Trigger saves each awake session at an interval. The zero Every saves
// none: a Trigger does nothing until its owner sets one.
type Trigger struct {
	// Every is the time between two rounds. Zero or less is off.
	Every time.Duration
	// AtOnce is how many sessions are saved at the same time, at least one.
	AtOnce int
	// Awake is the sessions whose sandbox runs on a worker now, from the
	// controller's own records.
	Awake func(ctx context.Context) ([]domain.RunID, error)
	// Save takes the live point of one session (Points.Live) under the
	// hold that excludes every other operation on it.
	Save func(ctx context.Context, run domain.RunID) error
	// Saved is told that everything run's state disk held at at is kept,
	// whether or not the disk had changed since the point before.
	Saved func(run domain.RunID, at time.Time)
	Now   func() time.Time
}

// Run saves every session Awake lists, each Every, until ctx ends, and
// then returns nil. With Every unset it returns at once and asks nothing.
// A session whose save is refused or fails is left for the next round: the
// points it has are kept.
func (t Trigger) Run(ctx context.Context) error {
	if t.Every <= 0 {
		return nil
	}
	if t.Awake == nil || t.Save == nil || t.Saved == nil || t.Now == nil || t.AtOnce < 1 {
		return errors.New("workerpoint: incomplete trigger")
	}
	tick := time.NewTicker(t.Every)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
		runs, err := t.Awake(ctx)
		if err != nil {
			slog.Warn("workerpoint: list the sessions awake on workers", "error", err)
			continue
		}
		t.round(ctx, runs)
	}
}

func (t Trigger) round(ctx context.Context, runs []domain.RunID) {
	var wg sync.WaitGroup
	defer wg.Wait()
	slots := make(chan struct{}, t.AtOnce)
	for _, run := range runs {
		select {
		case <-ctx.Done():
			return
		case slots <- struct{}{}:
		}
		wg.Go(func() {
			defer func() { <-slots }()
			at := t.Now()
			switch err := t.Save(ctx, run); {
			case err == nil:
				t.Saved(run, at)
			case !errors.Is(err, workerrecovery.ErrTooSoon) && ctx.Err() == nil:
				slog.Warn("workerpoint: save a session on a worker", "session", run, "error", err)
			}
		})
	}
}
