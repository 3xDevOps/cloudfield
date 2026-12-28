package fleetsession

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
)

// Connect makes the one connection d is to the controller at
// target.Address, serves it, and returns once it has ended. It gives
// d.HostKey to the connection's handshake, opens the link with d.Open
// before the connection carries a call, and ends the connection when ctx
// ends. A nil error is a connection that ended with nothing to say.
type Connect func(ctx context.Context, target workercheck.DialTarget, d *Dialed) error

// Refused is a Connect error that dialing again soon would not change: the
// controller, or the worker's checks, refused the link.
type Refused struct{ Reason string }

func (r *Refused) Error() string { return r.Reason }

// keepTimes are how often the orders held are read again, the wait before
// a controller that could not be reached is dialed again, which doubles
// from min to max, and the wait after a refusal.
type keepTimes struct{ poll, min, max, refused time.Duration }

// RefusedRetry is the wait after a refusal on a machine of a fleet.
const RefusedRetry = 5 * time.Minute

// kept is the connections being made, one after another, to one team's
// controller under one order.
type kept struct {
	target workercheck.DialTarget
	cancel context.CancelFunc
	done   chan struct{}
}

// KeepLinks keeps one connection to the controller of each team this
// machine may dial, made with connect, until ctx ends, and returns once
// every connection it made has ended. A connection that ended is made
// again. Each is made under the order held for its team then: when that
// order is replaced or gone, the connection made under it is ended, and
// one is made under the order that took its place. While no link would
// open, no connection is begun and none is ended for it: one that is up
// goes on, as its link does. A controller that refused the link is asked
// again after refused.
func (s *Sessions) KeepLinks(ctx context.Context, connect Connect, refused time.Duration) {
	s.keepLinks(ctx, connect, keepTimes{poll: 2 * time.Second, min: time.Second, max: 30 * time.Second, refused: refused})
}

func (s *Sessions) keepLinks(ctx context.Context, connect Connect, times keepTimes) {
	live := map[teamkey.Key]*kept{}
	defer func() {
		for _, k := range live {
			k.cancel()
		}
		for _, k := range live {
			<-k.done
		}
	}()
	tick := time.NewTicker(times.poll)
	defer tick.Stop()
	for {
		targets, known := s.dialable()
		held := map[teamkey.Key]workercheck.DialTarget{}
		for _, t := range targets {
			held[t.Team] = t
		}
		for team, k := range live {
			select {
			case <-k.done:
				delete(live, team)
			default:
				if known && held[team] != k.target {
					k.cancel()
				}
			}
		}
		for team, target := range held {
			if live[team] != nil {
				continue
			}
			under, cancel := context.WithCancel(ctx)
			k := &kept{target: target, cancel: cancel, done: make(chan struct{})}
			live[team] = k
			go func() {
				defer close(k.done)
				s.keep(under, target, connect, times)
			}()
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// keep makes the connection under target again each time it ended, until
// ctx ends.
func (s *Sessions) keep(ctx context.Context, target workercheck.DialTarget, connect Connect, times keepTimes) {
	var backoff time.Duration
	for {
		began := time.Now()
		err := connect(ctx, target, s.Dial(target))
		if ctx.Err() != nil {
			return
		}
		var wait time.Duration
		var refused *Refused
		if errors.As(err, &refused) {
			wait, backoff = times.refused, 0
		} else {
			if time.Since(began) >= times.max {
				backoff = 0
			}
			backoff = min(max(2*backoff, times.min), times.max)
			wait = backoff/2 + rand.N(backoff/2)
		}
		slog.Warn("fleet sessions: the connection to a team's controller ended", "team", target.Team, "address", target.Address, "error", err, "retry", wait)
		again := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			again.Stop()
			return
		case <-again.C:
		}
	}
}
