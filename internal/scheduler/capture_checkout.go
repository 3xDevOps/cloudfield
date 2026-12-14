package scheduler

import (
	"context"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
)

type checkoutObserver interface {
	ObserveRun(ctx context.Context, run domain.RunID) (gitengine.CheckoutObservation, error)
}

// observeTimeout bounds one read of a checkout around a screenshot.
const observeTimeout = 2 * time.Second

// checkoutSeen is the checkout a screenshot was taken at: Head with Dirty
// set when both reads around it succeeded at the same HEAD, else unknown.
type checkoutSeen struct {
	head  string
	dirty *bool
}

// observeAround starts reading id's checkout as a screenshot starts; the
// function it returns reads it again once the screenshot is taken and
// returns what both reads saw. Neither read runs under a shared lock.
func (s *Scheduler) observeAround(ctx context.Context, id domain.RunID) func() checkoutSeen {
	observer, ok := s.cfg.Git.(checkoutObserver)
	if !ok {
		return func() checkoutSeen { return checkoutSeen{} }
	}
	read := func() (gitengine.CheckoutObservation, error) {
		bounded, cancel := context.WithTimeout(ctx, observeTimeout)
		defer cancel()
		return observer.ObserveRun(bounded, id)
	}
	type result struct {
		seen gitengine.CheckoutObservation
		err  error
	}
	before := make(chan result, 1)
	go func() {
		seen, err := read()
		before <- result{seen, err}
	}()
	return func() checkoutSeen {
		after, err := read()
		first := <-before
		if err != nil || first.err != nil || first.seen.Head != after.Head {
			return checkoutSeen{}
		}
		dirty := !first.seen.Clean || !after.Clean
		return checkoutSeen{head: after.Head, dirty: &dirty}
	}
}
