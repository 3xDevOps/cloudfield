package workerpoint

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/3xDevOps/cloudfield/internal/workerrecovery"
)

// Trigger takes a live point of each awake session at an interval. The
// zero Every takes none: a Trigger does nothing until its owner sets one.
type Trigger struct {
	Points Points
	// Every is the time between two rounds. Zero or less is off.
	Every time.Duration
	// Awake is the sessions whose sandbox runs on a worker now, from the
	// controller's own records.
	Awake func(ctx context.Context) ([]Session, error)
}

// Run takes a live point of every session Awake lists, one at a time,
// each Every, until ctx ends, and then returns nil. With Every unset it
// returns at once and asks nothing. A session whose point is refused or
// fails is left for the next round: the points it has are kept.
func (t Trigger) Run(ctx context.Context) error {
	if t.Every <= 0 {
		return nil
	}
	if t.Awake == nil {
		return errors.New("workerpoint: a trigger lists its sessions")
	}
	if err := t.Points.usable(); err != nil {
		return err
	}
	tick := time.NewTicker(t.Every)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
		sessions, err := t.Awake(ctx)
		if err != nil {
			slog.Warn("workerpoint: list the sessions awake on workers", "error", err)
			continue
		}
		for _, s := range sessions {
			if ctx.Err() != nil {
				return nil
			}
			if _, err = t.Points.Live(ctx, s); err != nil && !errors.Is(err, workerrecovery.ErrTooSoon) && ctx.Err() == nil {
				slog.Warn("workerpoint: take a live point", "session", s.Run, "worker", s.Worker, "error", err)
			}
		}
	}
}
