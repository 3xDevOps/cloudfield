package scheduler

import (
	"context"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// StartBrakeRefusal says a new session did not start because too many began
// in Window, or, with Waiting set, because that many starts wait already.
// With Wait set it waits like a start past the awake limit and
// errors.Is(err, ErrAwakeLimit); without, it is refused until Frees.
type StartBrakeRefusal struct {
	Began, Limit int
	// Window is "minute", "hour" or "day".
	Window  string
	Frees   time.Time
	Wait    bool
	Waiting int
}

func (r *StartBrakeRefusal) Error() string {
	if r.Waiting > 0 {
		return fmt.Sprintf("Waiting for the start limit. %d starts wait already, the most an unattended start may join; it is tried again when one of them starts.", r.Waiting)
	}
	at := r.Frees.Format("15:04:05 MST")
	if r.Wait {
		return fmt.Sprintf("Waiting for the start limit. %d sessions began in the last %s, the limit is %d; the next may begin at %s.", r.Began, r.Window, r.Limit, at)
	}
	return fmt.Sprintf("No session starts before %s: %d sessions began in the last %s, and the limit is %d.", at, r.Began, r.Window, r.Limit)
}

func (r *StartBrakeRefusal) Is(target error) bool { return r.Wait && target == ErrAwakeLimit }

type startBrake struct {
	name   string
	window time.Duration
	limit  int
}

// startBrakes are the limits on new sessions for a server whose awake limit
// is slots and which has that many members who may start a session.
func startBrakes(slots, members int) []startBrake {
	return []startBrake{
		{"minute", time.Minute, max(6, 3*slots)},
		{"hour", time.Hour, max(30, 20*members)},
		{"day", 24 * time.Hour, max(120, 60*members)},
	}
}

// StartLimits are the most new sessions start_brakes lets begin in a
// minute, an hour and a day on a server whose awake limit is slots and
// which has builders members who may start a session.
func StartLimits(slots, builders int) (minute, hour, day int) {
	b := startBrakes(slots, builders)
	return b[0].limit, b[1].limit, b[2].limit
}

// brakes are the start brakes in force, none when the setting is off.
func (s *Scheduler) brakes(ctx context.Context, settings domain.AwakeSettings) ([]startBrake, error) {
	if !settings.StartBrakes {
		return nil, nil
	}
	builders, err := s.cfg.Store.CountBuilders(ctx)
	if err != nil {
		return nil, fmt.Errorf("scheduler: start limits: %w", err)
	}
	return startBrakes(awakeLimit(settings), builders), nil
}

// waitingCapLocked holds an unattended new session that would join
// max(20, 10 x slots) new sessions that wait already: it takes no place in
// the order, and its queue tries it again. A person's start and a wake are
// never held by it. Caller holds g.mu.
func (g *awakeGate) waitingCapLocked(ask domain.StartAsk, slots int, now time.Time, wait time.Duration) *StartBrakeRefusal {
	if !ask.Unattended {
		return nil
	}
	waiting := 0
	for _, other := range g.asksLocked(now, wait) {
		if other.Run != ask.Run && !g.waiting[other.Run].wake {
			waiting++
		}
	}
	if limit := max(20, 10*slots); waiting >= limit {
		return &StartBrakeRefusal{Waiting: waiting, Limit: limit, Wait: true}
	}
	return nil
}

// brakeLocked is the refusal of ask by the brake it meets, nil when it may
// start: an unattended start waits at a limit, a person's passes it up to
// twice over, waits up to four times over and is refused beyond. Caller
// holds g.mu.
func (g *awakeGate) brakeLocked(brakes []startBrake, ask domain.StartAsk, now time.Time) *StartBrakeRefusal {
	if len(brakes) == 0 {
		return nil
	}
	for len(g.starts) > 0 && now.Sub(g.starts[0]) >= 24*time.Hour {
		g.starts = g.starts[1:]
	}
	for _, b := range brakes {
		began := g.starts
		for len(began) > 0 && now.Sub(began[0]) >= b.window {
			began = began[1:]
		}
		pass := b.limit
		if !ask.Unattended {
			pass = 2 * b.limit
		}
		if len(began) < pass {
			continue
		}
		wait := ask.Unattended || len(began) < 4*b.limit
		if !wait {
			pass = 4 * b.limit
		}
		return &StartBrakeRefusal{Began: len(began), Limit: b.limit, Window: b.name, Frees: began[len(began)-pass].Add(b.window), Wait: wait}
	}
	return nil
}
